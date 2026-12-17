package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/store"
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

// DeleteProject implements store.Store. The project's rows go with it: the write
// connection enforces the foreign keys and their ON DELETE CASCADE.
func (s *Store) DeleteProject(ctx context.Context, id uuid.UUID) error {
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
