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

	tests := []struct{ method, target, body string }{
		{http.MethodPost, "/api/coding/consent", `{"agents":["claude_code"]}`},
		{http.MethodPut, "/api/coding/settings", `{"hide_text":true}`},
		{http.MethodDelete, "/api/coding/data", ""},
		{http.MethodGet, "/api/coding/sessions", ""},
		{http.MethodGet, "/api/coding/sessions/s1", ""},
		{http.MethodDelete, "/api/coding/sessions/s1", ""},
		{http.MethodGet, "/api/coding/sessions/s1/steps", ""},
		{http.MethodGet, "/api/coding/sessions/s1/matches?q=a", ""},
		{http.MethodGet, "/api/coding/steps/1-1/text", ""},
		{http.MethodGet, "/api/coding/requests/1-1/text", ""},
		{http.MethodGet, "/api/coding/findings", ""},
		{http.MethodGet, "/api/coding/findings/f1", ""},
		{http.MethodPut, "/api/coding/decisions", `{"ids":["f1"],"state":"applied"}`},
		{http.MethodPut, "/api/coding/findings/f1/review", `{"verdict":"right"}`},
		{http.MethodGet, "/api/coding/findings/f1/drafts/skill", ""},
		{http.MethodGet, "/api/coding/overview", ""},
		{http.MethodGet, "/api/coding/claims", ""},
		{http.MethodGet, "/api/coding/claims/claim_1", ""},
		{http.MethodGet, "/api/coding/extensions", ""},
		{http.MethodGet, "/api/coding/skills", ""},
		{http.MethodGet, "/api/coding/skills/pdf/missed", ""},
		{http.MethodGet, "/api/coding/skill-tests", ""},
		{http.MethodGet, "/api/coding/tools", ""},
		{http.MethodGet, "/api/coding/health", ""},
		{http.MethodGet, "/api/coding/clean-up", ""},
		{http.MethodGet, "/api/coding/changes", ""},
		{http.MethodGet, "/api/coding/changes/change_1/test", ""},
		{http.MethodPut, "/api/coding/clean-up", `{"action":"keep","ids":["setup_1"]}`},
	}
	for _, tt := range tests {
		t.Run(tt.method+tt.target, func(t *testing.T) {
			rec := codingRequestTo(router, tt.method, tt.target, tt.body)
			require.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
			assert.Equal(t, "coding_unavailable", decodeJSONBody[Error](t, rec).Code)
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
