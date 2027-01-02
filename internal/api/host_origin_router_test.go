package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// TestNewRouter_HostOriginGuard drives the production router, so it pins the
// guard ahead of the bearer token check: a DNS rebinding page or a cross-site
// form gets 403 whether or not it carries a credential (#498).
func TestNewRouter_HostOriginGuard(t *testing.T) {
	t.Parallel()

	const token = "host-origin-token"
	platformStore := testutil.NewStore(t)
	cfg := &config.Config{Server: config.ServerConfig{
		Host:         "10.0.0.5",
		AllowedHosts: []string{"continua.example.com"},
		AuthToken:    token,
	}}
	router := NewRouter(newConfiguredServer(serverParams{Store: platformStore, Config: cfg}),
		middleware.NewLocalProjectResolver(platformStore))

	tests := []struct {
		name        string
		method      string
		path        string
		host        string
		origin      string
		contentType string
		body        string
		bearer      bool
		want        int
	}{
		{
			name: "rebinding page creates a project", method: http.MethodPost, path: "/api/projects",
			host: "evil.example:8080", origin: "http://evil.example:8080", contentType: "application/json",
			body: `{"name":"rebound"}`, want: http.StatusForbidden,
		},
		{
			name: "cross-site post with the token", method: http.MethodPost, path: "/api/projects",
			host: "10.0.0.5:8080", origin: "http://evil.example", contentType: "text/plain",
			body: `{"name":"csrf"}`, bearer: true, want: http.StatusForbidden,
		},
		{
			name: "text plain post", method: http.MethodPost, path: "/api/projects",
			host: "10.0.0.5:8080", contentType: "text/plain", body: `{"name":"csrf"}`,
			bearer: true, want: http.StatusUnsupportedMediaType,
		},
		{
			name: "same-origin web ui creates a project", method: http.MethodPost, path: "/api/projects",
			host: "continua.example.com", origin: "https://continua.example.com", contentType: "application/json",
			body: `{"name":"ui-` + uuid.NewString() + `"}`, bearer: true, want: http.StatusCreated,
		},
		{
			name: "client without origin", method: http.MethodGet, path: "/api/projects",
			host: "10.0.0.5:8080", bearer: true, want: http.StatusOK,
		},
		{
			name: "health probe by address", method: http.MethodGet, path: "/api/health",
			host: "10.9.9.9:8080", want: http.StatusOK,
		},
		{
			name: "health head probe by address", method: http.MethodHead, path: "/api/health",
			host: "10.9.9.9:8080", want: http.StatusOK,
		},
		{
			name: "web ui on foreign host", method: http.MethodGet, path: "/",
			host: "evil.example", bearer: true, want: http.StatusForbidden,
		},
		{
			name: "bind host reaches the token check", method: http.MethodGet, path: "/api/traces",
			host: "10.0.0.5:8080", want: http.StatusUnauthorized,
		},
		{
			name: "allowed host reaches the token check", method: http.MethodGet, path: "/api/traces",
			host: "continua.example.com", origin: "https://continua.example.com", want: http.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			req.Host = tt.host
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			if tt.bearer {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			require.Equal(t, tt.want, rec.Code, rec.Body.String())
		})
	}
}

// Every AI route and the MCP endpoint sit behind the guard: a DNS rebinding page or a
// page of another site cannot read the AI settings, start a run that sends recorded data
// to the model, or call a tool (#625).
func TestNewRouter_HostOriginGuardsEveryAIRoute(t *testing.T) {
	router := newAIRouter(t, testutil.NewStore(t), config.AIConfig{Enabled: true}, "")
	routes, ok := router.(chi.Routes)
	require.True(t, ok)
	param := regexp.MustCompile(`\{[^}]+\}`)
	var checked []string
	err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/ai/") && route != mcpPath {
			return nil
		}
		checked = append(checked, method+" "+route)
		path := param.ReplaceAllString(route, uuid.NewString())
		for _, page := range []struct{ host, origin, code string }{
			{host: "evil.example", code: "host_not_allowed"},
			{host: "example.com", origin: "http://evil.example", code: "origin_not_allowed"},
		} {
			rec := serveAI(t, router, method, path, `{}`, func(r *http.Request) {
				r.Host = page.host
				if page.origin != "" {
					r.Header.Set("Origin", page.origin)
				}
			})
			assert.Equal(t, http.StatusForbidden, rec.Code, "%s %s from %+v", method, route, page)
			assert.Contains(t, rec.Body.String(), page.code, "%s %s", method, route)
		}
		return nil
	})
	require.NoError(t, err)
	assert.Contains(t, checked, http.MethodPost+" /api/ai/threads/{id}/runs")
	assert.Contains(t, checked, http.MethodPut+" /api/ai/providers/{provider}/key")
	assert.Contains(t, checked, http.MethodPost+" /api/ai/providers/{provider}/sign-in")
	assert.Contains(t, checked, http.MethodDelete+" /api/ai/providers/{provider}/sign-in")
	assert.Contains(t, checked, http.MethodPost+" /api/ai/providers/{provider}/sign-out")
	assert.Contains(t, checked, http.MethodPost+" /api/ai/providers/{provider}/models")
	assert.Contains(t, checked, http.MethodPost+" "+mcpPath)
}
