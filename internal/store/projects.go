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

// ErrProjectNameTaken reports that another project already has the name.
var ErrProjectNameTaken = errors.New("store: another project has this name")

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
func (s *Store) GetProject(ctx context.Context, id uuid.UUID) (Project, error) {
	project, err := s.q.GetProject(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	return projectOrErr(project, err)
}

// GetOrCreateProjectByName returns the project named name, and creates it when no
// project has that name. Concurrent calls for one new name create one row. The read
// comes first because every request resolves its project: an upsert per request
// would write and lock the project row each time.
func (s *Store) GetOrCreateProjectByName(ctx context.Context, name string) (Project, error) {
	project, err := s.q.GetProjectByName(ctx, name)
	if !errors.Is(err, pgx.ErrNoRows) {
		return projectOrErr(project, err)
	}
	return projectOrErr(s.q.GetOrCreateProjectByName(ctx, name))
}

// ListProjects returns projects in descending creation order.
func (s *Store) ListProjects(ctx context.Context, limit, offset int32) ([]Project, error) {
	rows, err := s.q.ListProjects(ctx, platform.ListProjectsParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return nil, err
	}
	projects := make([]Project, len(rows))
	for i := range rows {
		projects[i] = Project(rows[i])
	}
	return projects, nil
}

// CountProjects returns the total number of configured projects.
func (s *Store) CountProjects(ctx context.Context) (int64, error) {
	return s.q.CountProjects(ctx)
}

// CreateProject inserts a new project row. A name another project has fails with
// ErrProjectNameTaken.
func (s *Store) CreateProject(ctx context.Context, name string) (Project, error) {
	return projectOrErr(s.q.CreateProject(ctx, name))
}

// UpdateProject renames a project. Returns ErrNotFound if no row matches id, and
// ErrProjectNameTaken if another project has the name.
func (s *Store) UpdateProject(ctx context.Context, id uuid.UUID, name string) (Project, error) {
	project, err := s.q.UpdateProject(ctx, platform.UpdateProjectParams{
		ID:   id,
		Name: name,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	return projectOrErr(project, err)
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

// projectOrErr converts a projects row. The row and Project have the same fields, so a
// type conversion copies them. A unique violation can only come from the name, so it
// becomes ErrProjectNameTaken. It takes the row by value so that a sqlc call's two
// results pass straight in.
//
//nolint:gocritic // hugeParam: see above.
func projectOrErr(row platform.Project, err error) (Project, error) {
	if sqlState(err) == sqlStateUniqueViolation {
		return Project{}, ErrProjectNameTaken
	}
	if err != nil {
		return Project{}, err
	}
	return Project(row), nil
}
