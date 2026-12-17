package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/testutil"
)

// routeParam matches a path parameter of a chi route pattern, such as {run_id}.
var routeParam = regexp.MustCompile(`\{[^}]+\}`)

// A server without the engine control plane, as on SQLite (no DATABASE_URL), answers
// every /v1/engine route of the contract with 501 engine_unavailable. It answers before
// it resolves the project, so a request that names a new project creates none (#453).
func TestEngineRoutesWithoutTheEngineAnswerUnavailable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	platformStore := testutil.NewStore(t)
	router := newProjectRouter(NewServer(platformStore, nil), platformStore)
	const projectName = "engine-unavailable"

	routes := chi.NewRouter()
	HandlerWithOptions(&Server{}, ChiServerOptions{BaseRouter: routes})
	engineRoutes := 0
	require.NoError(t, chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/v1/engine") {
			return nil
		}
		engineRoutes++
		req := httptest.NewRequest(method, routeParam.ReplaceAllString(route, uuid.NewString()), strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(middleware.ProjectHeader, projectName)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusNotImplemented, rec.Code, "%s %s", method, route)
		body := decodeJSONBody[Error](t, rec)
		assert.Equal(t, errEngineUnavailable, body.Code, "%s %s", method, route)
		assert.Contains(t, body.Message, "Go workflows need Postgres", "%s %s", method, route)
		return nil
	}))
	assert.Positive(t, engineRoutes)

	projects, err := platformStore.ListProjects(ctx, 100, 0)
	require.NoError(t, err)
	for _, project := range projects {
		assert.NotEqual(t, projectName, project.Name)
	}
}
