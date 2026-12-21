package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/store"
)

const (
	// projectDeleteBatch is how many spans, and how many rows of each other kind, one
	// transaction of DeleteProject deletes at most. One of 1,000 held the write lock twice
	// as long, and the whole delete took as long.
	projectDeleteBatch = 500
	// projectDeleteSessions is the same for sessions. No index starts with
	// traces.session_id, so for each deleted session SQLite can read an index entry of
	// every trace in the file.
	projectDeleteSessions = 20
)

// GetProject implements store.Store.
func (s *Store) GetProject(ctx context.Context, id uuid.UUID) (store.Project, error) {
	return projectOrErr(s.q.GetProject(ctx, id))
}

// GetProjectByName implements store.Store.
func (s *Store) GetProjectByName(ctx context.Context, name string) (store.Project, error) {
	return projectOrErr(s.q.GetProjectByName(ctx, name))
}

// GetOrCreateProjectByName implements store.Store. The read comes first, on the read
// pool, because every request resolves its project: an upsert per request would take
// the write lock each time.
func (s *Store) GetOrCreateProjectByName(ctx context.Context, name string) (store.Project, error) {
	project, err := s.q.GetProjectByName(ctx, name)
	if !errors.Is(err, sql.ErrNoRows) {
		return projectOrErr(project, err)
	}
	err = s.writeTx(ctx, func(tx *Tx) (err error) {
		project, err = tx.q.GetOrCreateProjectByName(ctx, platformsqlite.GetOrCreateProjectByNameParams{
			ID: newID(), Name: name, Now: tx.now,
		})
		return err
	})
	return projectOrErr(project, err)
}

// ListProjects implements store.Store.
func (s *Store) ListProjects(ctx context.Context, limit, offset int32) ([]store.Project, error) {
	rows, err := s.q.ListProjects(ctx, platformsqlite.ListProjectsParams{Limit: int64(limit), Offset: int64(offset)})
	if err != nil {
		return nil, err
	}
	projects := make([]store.Project, len(rows))
	for i := range rows {
		row := &rows[i]
		projects[i] = store.Project{
			ID: row.ID, Name: row.Name, CreatedAt: fromMicros(row.CreatedAt), UpdatedAt: fromMicros(row.UpdatedAt),
			LastTraceAt: store.LastTraceAt(fromMicros(row.LastTraceAt)),
		}
	}
	return projects, nil
}

// CreateProject implements store.Store.
func (s *Store) CreateProject(ctx context.Context, name string) (store.Project, error) {
	var project platformsqlite.Project
	err := s.writeTx(ctx, func(tx *Tx) (err error) {
		project, err = tx.q.CreateProject(ctx, platformsqlite.CreateProjectParams{ID: newID(), Name: name, Now: tx.now})
		return err
	})
	return projectOrErr(project, err)
}

// UpdateProject implements store.Store.
func (s *Store) UpdateProject(ctx context.Context, id uuid.UUID, name string) (store.Project, error) {
	var project platformsqlite.Project
	err := s.writeTx(ctx, func(tx *Tx) (err error) {
		project, err = tx.q.UpdateProject(ctx, platformsqlite.UpdateProjectParams{Name: name, UpdatedAt: tx.now, ID: id})
		return err
	})
	return projectOrErr(project, err)
}

// DeleteProject implements store.Store. It deletes what the project holds at the call in
// batches, each in its own transaction, so that other writes go on: one that waits gets
// the write lock before the next batch. The last transaction deletes the project itself,
// and with it, through the foreign keys, what the project got since the call. Until then
// the project exists, with fewer and fewer rows, also after a delete that ended early:
// another call deletes the rest.
func (s *Store) DeleteProject(ctx context.Context, id uuid.UUID) error {
	before := time.Now().UnixMicro()
	for done := false; !done; {
		err := s.writeTx(ctx, func(tx *Tx) (err error) {
			done, err = tx.deleteProjectBatch(ctx, id, before)
			return err
		})
		if err != nil {
			return fmt.Errorf("delete a batch of project %s: %w", id, err)
		}
	}
	return s.writeTx(ctx, func(tx *Tx) error {
		rows, err := tx.q.DeleteProject(ctx, id)
		if err != nil {
			return err
		}
		if rows == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// deleteProjectBatch deletes one batch of the rows that the project had before the time,
// and reports whether it found none. The rows that reference a trace go with it: its
// engine run, and the AI threads that read it.
func (t *Tx) deleteProjectBatch(ctx context.Context, id uuid.UUID, before int64) (bool, error) {
	batch := platformsqlite.DeleteOldSpansParams{ProjectID: id, Before: before, LimitCount: projectDeleteBatch}
	spans, err := t.q.DeleteOldSpans(ctx, batch)
	if err != nil {
		return false, fmt.Errorf("delete spans: %w", err)
	}
	events, err := t.q.DeleteOldSpanEvents(ctx, platformsqlite.DeleteOldSpanEventsParams(batch))
	if err != nil {
		return false, fmt.Errorf("delete span events: %w", err)
	}
	traces, err := t.q.DeleteOldEmptyTraces(ctx, platformsqlite.DeleteOldEmptyTracesParams(batch))
	if err != nil {
		return false, fmt.Errorf("delete traces: %w", err)
	}
	if spans+events+traces > 0 {
		return false, nil
	}
	sessions, err := t.q.DeleteOldSessions(ctx, platformsqlite.DeleteOldSessionsParams{
		ProjectID: id, Before: before, LimitCount: projectDeleteSessions,
	})
	if err != nil {
		return false, fmt.Errorf("delete sessions: %w", err)
	}
	claims, err := t.q.DeleteOldBatches(ctx, platformsqlite.DeleteOldBatchesParams(batch))
	if err != nil {
		return false, fmt.Errorf("delete ingest batches: %w", err)
	}
	return sessions+claims == 0, nil
}

func projectFromRow(row *platformsqlite.Project) store.Project {
	return store.Project{
		ID:        row.ID,
		Name:      row.Name,
		CreatedAt: fromMicros(row.CreatedAt),
		UpdatedAt: fromMicros(row.UpdatedAt),
	}
}

// projectOrErr converts a projects row. No row is store.ErrNotFound, and a unique
// violation, which only the name can cause, is store.ErrProjectNameTaken. It takes the
// row by value so that a sqlc call's two results pass straight in.
func projectOrErr(row platformsqlite.Project, err error) (store.Project, error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return store.Project{}, store.ErrNotFound
	case IsUniqueViolation(err):
		return store.Project{}, store.ErrProjectNameTaken
	case err != nil:
		return store.Project{}, err
	}
	return projectFromRow(&row), nil
}
