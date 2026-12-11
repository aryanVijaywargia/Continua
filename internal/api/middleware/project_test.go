package middleware_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestLocalProjectResolver(t *testing.T) {
	ctx := context.Background()
	s := pg.New(testutil.TestDB(t))
	resolver := middleware.NewLocalProjectResolver(s)
	defaultProject, err := s.GetOrCreateProjectByName(ctx, middleware.DefaultProjectName)
	require.NoError(t, err)
	existing, err := s.CreateProject(ctx, testutil.UniqueID("resolver-existing"))
	require.NoError(t, err)
	newName := testutil.UniqueID("resolver-new")

	resolve := func(target, header string) (uuid.UUID, error) {
		req := httptest.NewRequest(http.MethodGet, target, http.NoBody)
		if header != "" {
			req.Header.Set(middleware.ProjectHeader, header)
		}
		return resolver.ResolveProject(req)
	}

	t.Run("no project named uses default", func(t *testing.T) {
		id, err := resolve("/api/traces", "")
		require.NoError(t, err)
		assert.Equal(t, defaultProject.ID, id)
	})
	t.Run("blank header uses default", func(t *testing.T) {
		id, err := resolve("/api/traces", "   ")
		require.NoError(t, err)
		assert.Equal(t, defaultProject.ID, id)
	})
	t.Run("header names an existing project", func(t *testing.T) {
		id, err := resolve("/v1/ingest", existing.Name)
		require.NoError(t, err)
		assert.Equal(t, existing.ID, id)
	})
	t.Run("header with a new name creates the project", func(t *testing.T) {
		id, err := resolve("/v1/ingest", " "+newName+" ")
		require.NoError(t, err)
		created, err := s.GetOrCreateProjectByName(ctx, newName)
		require.NoError(t, err)
		assert.Equal(t, created.ID, id)

		again, err := resolve("/api/traces", newName)
		require.NoError(t, err)
		assert.Equal(t, id, again)
	})
	t.Run("project_id selects a project and wins over the header", func(t *testing.T) {
		id, err := resolve("/api/traces?project_id="+existing.ID.String(), newName)
		require.NoError(t, err)
		assert.Equal(t, existing.ID, id)
	})
	t.Run("unknown project_id", func(t *testing.T) {
		_, err := resolve("/api/traces?project_id="+uuid.NewString(), "")
		assert.ErrorIs(t, err, middleware.ErrProjectNotFound)
	})
	t.Run("malformed project_id", func(t *testing.T) {
		_, err := resolve("/api/traces?project_id=not-a-uuid", "")
		assert.ErrorIs(t, err, middleware.ErrInvalidProjectID)
	})
	t.Run("empty project_id", func(t *testing.T) {
		_, err := resolve("/api/traces?project_id=", "")
		assert.ErrorIs(t, err, middleware.ErrInvalidProjectID)
	})
	for _, header := range []struct{ name, value string }{
		{name: "over the limit in characters", value: strings.Repeat("é", store.MaxProjectNameLength+1)},
		{name: "invalid UTF-8", value: "agent\xff"},
		{name: "NUL", value: "a\x00b"},
		{name: "tab", value: "a\tb"},
	} {
		t.Run("header name "+header.name, func(t *testing.T) {
			_, err := resolve("/api/traces", header.value)
			assert.ErrorIs(t, err, store.ErrInvalidProjectName)
		})
	}
}

type resolverFunc func(*http.Request) (uuid.UUID, error)

func (f resolverFunc) ResolveProject(r *http.Request) (uuid.UUID, error) { return f(r) }

func TestResolveProjectMiddleware(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	tests := []struct {
		name       string
		resolveErr error
		wantStatus int
		wantCode   string
	}{
		{name: "resolved project reaches the handler", wantStatus: http.StatusNoContent},
		{name: "malformed project_id", resolveErr: middleware.ErrInvalidProjectID,
			wantStatus: http.StatusBadRequest, wantCode: "invalid_project_id"},
		{name: "invalid project name", resolveErr: store.ErrInvalidProjectName,
			wantStatus: http.StatusBadRequest, wantCode: "invalid_project_name"},
		{name: "unknown project_id", resolveErr: middleware.ErrProjectNotFound,
			wantStatus: http.StatusNotFound, wantCode: "project_not_found"},
		{name: "store failure", resolveErr: errors.New("connection refused"),
			wantStatus: http.StatusInternalServerError, wantCode: "internal_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resolver := resolverFunc(func(*http.Request) (uuid.UUID, error) {
				if tt.resolveErr != nil {
					return uuid.Nil, tt.resolveErr
				}
				return projectID, nil
			})
			handler := middleware.ResolveProject(resolver)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got, ok := middleware.GetProjectID(r.Context())
				assert.True(t, ok)
				assert.Equal(t, projectID, got)
				w.WriteHeader(http.StatusNoContent)
			}))
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/traces", http.NoBody))

			assert.Equal(t, tt.wantStatus, rec.Code)
			if tt.wantCode != "" {
				assert.Contains(t, rec.Body.String(), `"code":"`+tt.wantCode+`"`)
			}
		})
	}
}
