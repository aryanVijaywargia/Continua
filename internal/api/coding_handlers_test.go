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

// Every coding route reaches its own handler, which says that it is not built yet.
func TestCodingRoutes_AnswerNotImplemented(t *testing.T) {
	router, _ := newIngestRouter(t, "")

	tests := []struct{ method, target, body, operationID string }{
		{http.MethodGet, "/api/coding/status", "", "getCodingStatus"},
		{http.MethodPost, "/api/coding/consent", `{"agents":["claude_code"]}`, "giveCodingConsent"},
		{http.MethodPut, "/api/coding/settings", `{"hide_text":true}`, "updateCodingSettings"},
		{http.MethodDelete, "/api/coding/data", "", "deleteCodingData"},
		{http.MethodGet, "/api/coding/sessions", "", "listCodingSessions"},
		{http.MethodGet, "/api/coding/sessions/s1", "", "getCodingSession"},
		{http.MethodDelete, "/api/coding/sessions/s1", "", "deleteCodingSession"},
		{http.MethodGet, "/api/coding/sessions/s1/steps", "", "listCodingSteps"},
		{http.MethodGet, "/api/coding/steps/s1.1/text", "", "getCodingStepText"},
		{http.MethodGet, "/api/coding/requests/s1.1/text", "", "getCodingRequestText"},
		{http.MethodGet, "/api/coding/findings", "", "listCodingFindings"},
		{http.MethodGet, "/api/coding/findings/f1", "", "getCodingFinding"},
		{http.MethodPut, "/api/coding/findings/f1/decision", `{"state":"applied"}`, "decideCodingFinding"},
		{http.MethodPut, "/api/coding/findings/f1/review", `{"verdict":"right"}`, "reviewCodingFinding"},
		{http.MethodGet, "/api/coding/findings/f1/drafts/skill", "", "getCodingDraft"},
		{http.MethodGet, "/api/coding/extensions", "", "listCodingExtensions"},
		{http.MethodGet, "/api/coding/health", "", "getCodingHealth"},
	}
	for _, tt := range tests {
		t.Run(tt.operationID, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.target, strings.NewReader(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusNotImplemented, rec.Code, rec.Body.String())
			body := decodeJSONBody[Error](t, rec)
			assert.Equal(t, errNotImplemented, body.Code)
			assert.Contains(t, body.Message, tt.operationID)
		})
	}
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
		assert.Equal(t, http.StatusNotImplemented, rec.Code, "%s: %s", target, rec.Body.String())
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
