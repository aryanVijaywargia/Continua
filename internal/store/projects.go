package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/continua-ai/continua/db/gen/go/platform"
)

// MaxProjectNameLength is the longest project name, in characters.
const MaxProjectNameLength = 100

// ErrInvalidProjectName wraps every reason NormalizeProjectName rejects a name.
var ErrInvalidProjectName = errors.New("invalid project name")

// NormalizeProjectName trims surrounding space from raw and returns the project
// name. The name must not be empty, must be valid UTF-8 without control
// characters, and must have at most MaxProjectNameLength characters.
func NormalizeProjectName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	switch {
	case name == "":
		return "", fmt.Errorf("%w: the name is empty", ErrInvalidProjectName)
	case !utf8.ValidString(name):
		return "", fmt.Errorf("%w: the name is not valid UTF-8", ErrInvalidProjectName)
	case strings.ContainsFunc(name, unicode.IsControl):
		return "", fmt.Errorf("%w: the name contains a control character", ErrInvalidProjectName)
	case utf8.RuneCountInString(name) > MaxProjectNameLength:
		return "", fmt.Errorf("%w: the name has more than %d characters", ErrInvalidProjectName, MaxProjectNameLength)
	}
	return name, nil
}

// GetProject retrieves a project by ID.
func (s *Store) GetProject(ctx context.Context, id uuid.UUID) (platform.Project, error) {
	project, err := s.q.GetProject(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return platform.Project{}, ErrNotFound
	}
	return project, err
}

// GetOrCreateProjectByName returns the project named name, and creates it when no
// project has that name. Concurrent calls for one new name create one row. The read
// comes first because every request resolves its project: an upsert per request
// would write and lock the project row each time.
func (s *Store) GetOrCreateProjectByName(ctx context.Context, name string) (platform.Project, error) {
	project, err := s.q.GetProjectByName(ctx, name)
	if !errors.Is(err, pgx.ErrNoRows) {
		return project, err
	}
	return s.q.GetOrCreateProjectByName(ctx, name)
}

// ListProjects returns projects in descending creation order.
func (s *Store) ListProjects(ctx context.Context, limit, offset int32) ([]platform.Project, error) {
	return s.q.ListProjects(ctx, platform.ListProjectsParams{
		Limit:  limit,
		Offset: offset,
	})
}

// CountProjects returns the total number of configured projects.
func (s *Store) CountProjects(ctx context.Context) (int64, error) {
	return s.q.CountProjects(ctx)
}

// CreateProject inserts a new project row. A name another project has fails with a
// unique violation.
func (s *Store) CreateProject(ctx context.Context, name string) (platform.Project, error) {
	return s.q.CreateProject(ctx, name)
}

// UpdateProject renames a project. Returns ErrNotFound if no row matches id.
func (s *Store) UpdateProject(ctx context.Context, id uuid.UUID, name string) (platform.Project, error) {
	project, err := s.q.UpdateProject(ctx, platform.UpdateProjectParams{
		ID:   id,
		Name: name,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return platform.Project{}, ErrNotFound
	}
	return project, err
}

// DeleteProject removes a project. Returns ErrNotFound if no row was deleted.
// Associated data (traces, sessions, spans, payloads) cascades via foreign keys.
func (s *Store) DeleteProject(ctx context.Context, id uuid.UUID) error {
	rows, err := s.q.DeleteProject(ctx, id)
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}
