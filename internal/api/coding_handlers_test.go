package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api/middleware"
)

// Every coding route reaches its own handler. Without the section, on Postgres, only the status
// answers.
func TestCodingRoutes_WithoutTheSection(t *testing.T) {
	router, _ := newIngestRouter(t, "")

	tests := []struct{ method, target, body, code string }{
		{http.MethodPost, "/api/coding/consent", `{"agents":["claude_code"]}`, "coding_unavailable"},
		{http.MethodPut, "/api/coding/settings", `{"hide_text":true}`, "coding_unavailable"},
		{http.MethodDelete, "/api/coding/data", "", "coding_unavailable"},
		{http.MethodGet, "/api/coding/sessions", "", "coding_unavailable"},
		{http.MethodGet, "/api/coding/sessions/s1", "", "coding_unavailable"},
		{http.MethodDelete, "/api/coding/sessions/s1", "", "coding_unavailable"},
		{http.MethodGet, "/api/coding/sessions/s1/steps", "", "coding_unavailable"},
		{http.MethodGet, "/api/coding/steps/1-1/text", "", "coding_unavailable"},
		{http.MethodGet, "/api/coding/requests/1-1/text", "", "coding_unavailable"},
		{http.MethodGet, "/api/coding/findings", "", errNotImplemented},
		{http.MethodGet, "/api/coding/findings/f1", "", errNotImplemented},
		{http.MethodPut, "/api/coding/findings/f1/decision", `{"state":"applied"}`, errNotImplemented},
		{http.MethodPut, "/api/coding/findings/f1/review", `{"verdict":"right"}`, errNotImplemented},
		{http.MethodGet, "/api/coding/findings/f1/drafts/skill", "", errNotImplemented},
		{http.MethodGet, "/api/coding/extensions", "", "coding_unavailable"},
		{http.MethodGet, "/api/coding/health", "", "coding_unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.method+tt.target, func(t *testing.T) {
			rec := codingRequestTo(router, tt.method, tt.target, tt.body)
			require.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
			assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code)
		})
	}

	rec := codingRequestTo(router, http.MethodGet, "/api/coding/status", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	status := decodeJSONBody[CodingStatus](t, rec)
	assert.Equal(t, CodingStatusStateUnavailable, status.State)
	assert.NotNil(t, status.Message)
}

func codingRequestTo(router http.Handler, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// The coding agents section belongs to no project: a request for it that names a project
// is neither rejected nor allowed to create that project.
func TestCodingRoutes_ResolveNoProject(t *testing.T) {
	router, platformStore := newIngestRouter(t, "")
	before, err := platformStore.ListProjects(t.Context(), 100, 0)
	require.NoError(t, err)

	for _, target := range []string{
		"/api/coding/status",
		"/api/coding/status?project_id=" + uuid.NewString(),
		"/api/coding/status?project_id=not-a-uuid",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set(middleware.ProjectHeader, "a-new-project")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "%s: %s", target, rec.Body.String())
	}

	after, err := platformStore.ListProjects(t.Context(), 100, 0)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// The guards of the other API routes hold for the coding routes too.
func TestCodingRoutes_KeepTheGuards(t *testing.T) {
	router, _ := newIngestRouter(t, "secret")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/coding/status", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	router, _ = newIngestRouter(t, "")
	foreign := httptest.NewRequest(http.MethodDelete, "/api/coding/data", nil)
	foreign.Header.Set("Origin", "http://evil.example")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, foreign)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	plain := httptest.NewRequest(http.MethodPost, "/api/coding/consent", strings.NewReader(`{"agents":["codex"]}`))
	plain.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, plain)
	assert.Equal(t, http.StatusUnsupportedMediaType, rec.Code)
}
