package pg

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// GetProject retrieves a project by ID.
func (s *Store) GetProject(ctx context.Context, id uuid.UUID) (store.Project, error) {
	project, err := s.q.GetProject(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, store.ErrNotFound
	}
	return projectOrErr(project, err)
}

// GetProjectByName implements store.Store.
func (s *Store) GetProjectByName(ctx context.Context, name string) (store.Project, error) {
	project, err := s.q.GetProjectByName(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, store.ErrNotFound
	}
	return projectOrErr(project, err)
}

// GetOrCreateProjectByName implements store.Store. The read comes first because every
// request resolves its project: an upsert per request would write and lock the project
// row each time.
func (s *Store) GetOrCreateProjectByName(ctx context.Context, name string) (store.Project, error) {
	project, err := s.q.GetProjectByName(ctx, name)
	if !errors.Is(err, pgx.ErrNoRows) {
		return projectOrErr(project, err)
	}
	return projectOrErr(s.q.GetOrCreateProjectByName(ctx, name))
}

// ListProjects returns projects in descending creation order.
func (s *Store) ListProjects(ctx context.Context, limit, offset int32) ([]store.Project, error) {
	rows, err := s.q.ListProjects(ctx, platform.ListProjectsParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return nil, err
	}
	projects := make([]store.Project, len(rows))
	for i := range rows {
		row := &rows[i]
		projects[i] = store.Project{
			ID: row.ID, Name: row.Name, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
			LastTraceAt: store.LastTraceAt(row.LastTraceAt),
		}
	}
	return projects, nil
}

// CreateProject inserts a new project row. A name another project has fails with
// store.ErrProjectNameTaken.
func (s *Store) CreateProject(ctx context.Context, name string) (store.Project, error) {
	return projectOrErr(s.q.CreateProject(ctx, name))
}

// UpdateProject renames a project. Returns store.ErrNotFound if no row matches id, and
// store.ErrProjectNameTaken if another project has the name.
func (s *Store) UpdateProject(ctx context.Context, id uuid.UUID, name string) (store.Project, error) {
	project, err := s.q.UpdateProject(ctx, platform.UpdateProjectParams{
		ID:   id,
		Name: name,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Project{}, store.ErrNotFound
	}
	return projectOrErr(project, err)
}

// DeleteProject removes a project. Returns store.ErrNotFound if no row was deleted.
// Associated data (traces, sessions, spans, payloads) cascades via foreign keys.
func (s *Store) DeleteProject(ctx context.Context, id uuid.UUID) error {
	rows, err := s.q.DeleteProject(ctx, id)
	if err != nil {
		return err
	}
	if rows == 0 {
		return store.ErrNotFound
	}
	return nil
}

// projectOrErr converts a projects row. The row and store.Project have the same fields,
// so a type conversion copies them. A unique violation can only come from the name, so
// it becomes store.ErrProjectNameTaken. It takes the row by value so that a sqlc call's
// two results pass straight in.
//
//nolint:gocritic // hugeParam: see above.
func projectOrErr(row platform.Project, err error) (store.Project, error) {
	if sqlState(err) == sqlStateUniqueViolation {
		return store.Project{}, store.ErrProjectNameTaken
	}
	if err != nil {
		return store.Project{}, err
	}
	return store.Project{ID: row.ID, Name: row.Name, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, nil
}
