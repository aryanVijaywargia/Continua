package middleware

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/store"
)

// ProjectHeader names the project a request reads and writes. A name that no
// project has yet creates that project.
const ProjectHeader = "X-Continua-Project"

// DefaultProjectName is the project of a request that names none. The server
// creates it at start.
const DefaultProjectName = "default"

// Errors a ProjectResolver returns for a request the client must fix. A name
// in ProjectHeader that store.NormalizeProjectName rejects is a third such
// error: it wraps store.ErrInvalidProjectName.
var (
	ErrInvalidProjectID = errors.New("project_id must be a valid UUID")
	ErrProjectNotFound  = errors.New("no project has this project_id")
)

type contextKey string

// ProjectIDKey is the context key of the project a request reads and writes.
const ProjectIDKey contextKey = "project_id"

// GetProjectID returns the project that ResolveProject stored in ctx.
func GetProjectID(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(ProjectIDKey).(uuid.UUID)
	return id, ok
}

// ProjectResolver picks the project a request reads and writes. Handlers read
// the result from the request context, so another resolver, such as one that
// maps a credential to a project, can replace LocalProjectResolver without
// changes to them.
type ProjectResolver interface {
	ResolveProject(r *http.Request) (uuid.UUID, error)
}

// LocalProjectResolver serves the one local user, who may use every project:
//
//   - the project_id query parameter selects an existing project by id;
//   - otherwise the X-Continua-Project header names the project, and a new
//     name creates it;
//   - otherwise the project is DefaultProjectName.
type LocalProjectResolver struct {
	store store.Store
}

// NewLocalProjectResolver returns the resolver for the single-user local server.
func NewLocalProjectResolver(s store.Store) *LocalProjectResolver {
	return &LocalProjectResolver{store: s}
}

// ResolveProject implements ProjectResolver.
func (l *LocalProjectResolver) ResolveProject(r *http.Request) (uuid.UUID, error) {
	if values, ok := r.URL.Query()["project_id"]; ok {
		id, err := uuid.Parse(strings.TrimSpace(values[0]))
		if err != nil {
			return uuid.Nil, ErrInvalidProjectID
		}
		project, err := l.store.GetProject(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			return uuid.Nil, ErrProjectNotFound
		}
		if err != nil {
			return uuid.Nil, fmt.Errorf("get project %s: %w", id, err)
		}
		return project.ID, nil
	}

	name := DefaultProjectName
	if header := r.Header.Get(ProjectHeader); strings.TrimSpace(header) != "" {
		var err error
		if name, err = store.NormalizeProjectName(header); err != nil {
			return uuid.Nil, fmt.Errorf("%s: %w", ProjectHeader, err)
		}
	}
	project, err := l.store.GetOrCreateProjectByName(r.Context(), name)
	if err != nil {
		return uuid.Nil, fmt.Errorf("get or create project %q: %w", name, err)
	}
	return project.ID, nil
}

// ResolveProject stores the project that resolver picks for each request in
// the request context, where GetProjectID reads it.
func ResolveProject(resolver ProjectResolver) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			projectID, err := resolver.ResolveProject(r)
			switch {
			case errors.Is(err, ErrInvalidProjectID):
				writeError(w, http.StatusBadRequest, "invalid_project_id", err.Error())
			case errors.Is(err, store.ErrInvalidProjectName):
				writeError(w, http.StatusBadRequest, "invalid_project_name", err.Error())
			case errors.Is(err, ErrProjectNotFound):
				writeError(w, http.StatusNotFound, "project_not_found", err.Error())
			case err != nil:
				slog.ErrorContext(r.Context(), "resolve request project", "err", err)
				writeError(w, http.StatusInternalServerError, "internal_error", "Failed to resolve the project")
			default:
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ProjectIDKey, projectID)))
			}
		})
	}
}
