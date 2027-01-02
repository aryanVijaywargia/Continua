package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// projectDeleteBatch is how many spans, and how many rows of each other kind, one
// transaction of DeleteProject deletes at most. One of 1,000 held the write lock twice as
// long, and the whole delete took as long.
const projectDeleteBatch = 500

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
// the write lock before the next batch. The last step deletes the project itself, and with
// it what the project got since the call. Until then the project exists, with fewer and
// fewer rows, also after a delete that ended early: another call deletes the rest.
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
	return s.withWriteConn(ctx, func(conn *sql.Conn) error {
		for {
			if err := inWriteTx(ctx, conn, s.writeQ, func(tx *Tx) error { return tx.deleteProjectRows(ctx, id) }); err != nil {
				return fmt.Errorf("delete the last rows of project %s: %w", id, err)
			}
			empty, err := s.deleteEmptyProject(ctx, conn, id)
			if err != nil || empty {
				return err
			}
		}
	})
}

// deleteProjectRows deletes every row that references the project, with an index each.
func (t *Tx) deleteProjectRows(ctx context.Context, id uuid.UUID) error {
	tables, err := t.projectTables(ctx)
	if err != nil {
		return err
	}
	for _, table := range tables {
		if _, err := t.sql.ExecContext(ctx, "DELETE FROM "+table+" WHERE project_id = ?", id); err != nil {
			return fmt.Errorf("delete the %s: %w", table, err)
		}
	}
	return nil
}

// deleteEmptyProject deletes the project's own row, and reports false when a row still
// references it: a writer outside the write gate can add one. SQLite has no index to find
// the spans and events of a project, so with foreign_keys=ON it reads every one of the file
// for this delete (#770). It runs without them. Each span and event has a trace of its
// project, and no trace is left.
//
// It ignores the cancel of ctx. database/sql rolls a cancelled transaction back in the
// background, so the pragma that turns the foreign keys on again could run inside it, where
// it has no effect and gives no error.
func (s *Store) deleteEmptyProject(ctx context.Context, conn *sql.Conn, id uuid.UUID) (empty bool, err error) {
	ctx = context.WithoutCancel(ctx)
	// The pragma has no effect inside a transaction.
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return false, fmt.Errorf("turn foreign keys off: %w", err)
	}
	defer func() {
		if onErr := turnForeignKeysOn(ctx, conn); onErr != nil {
			// Discard the connection: the next one opens with foreign_keys=ON.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, onErr)
		}
	}()
	err = inWriteTx(ctx, conn, s.writeQ, func(tx *Tx) error {
		tables, err := tx.projectTables(ctx)
		if err != nil {
			return err
		}
		for _, table := range tables {
			var left bool
			if err := tx.sql.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+table+" WHERE project_id = ?)", id).Scan(&left); err != nil {
				return fmt.Errorf("look for the %s: %w", table, err)
			}
			if left {
				return nil
			}
		}
		rows, err := tx.q.DeleteProject(ctx, id)
		if err != nil {
			return err
		}
		if rows == 0 {
			return store.ErrNotFound
		}
		empty = true
		return nil
	})
	return empty, err
}

// turnForeignKeysOn fails when they stay off, as the pragma does without an error inside a
// transaction.
func turnForeignKeysOn(ctx context.Context, conn *sql.Conn) error {
	var on bool
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		return fmt.Errorf("turn foreign keys on: %w", err)
	}
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on); err != nil {
		return fmt.Errorf("read foreign_keys: %w", err)
	}
	if !on {
		return errors.New("foreign keys stay off")
	}
	return nil
}

// projectTables returns the tables with a foreign key to projects, those of the engine
// too when the file has them. It leaves out spans and span_events, which go with their
// traces. The traces come first: the delete of a session reads each trace that is left.
func (t *Tx) projectTables(ctx context.Context) ([]string, error) {
	rows, err := t.sql.QueryContext(ctx, `
		SELECT m.name FROM sqlite_schema m JOIN pragma_foreign_key_list(m.name) f
		WHERE m.type = 'table' AND f."table" = 'projects' AND m.name NOT IN ('spans', 'span_events')
		ORDER BY m.name <> 'traces', m.name`)
	if err != nil {
		return nil, fmt.Errorf("list the tables of a project: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return nil, fmt.Errorf("read a table of a project: %w", err)
		}
		tables = append(tables, table)
	}
	return tables, rows.Err()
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
	sessions, err := t.q.DeleteOldSessions(ctx, platformsqlite.DeleteOldSessionsParams(batch))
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
