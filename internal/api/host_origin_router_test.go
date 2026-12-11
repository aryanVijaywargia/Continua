package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

// TestNewRouter_HostOriginGuard drives the production router, so it pins the
// guard ahead of auth, including the loopback project bootstrap that a DNS
// rebinding page could use to create a project and read its API key (#498).
func TestNewRouter_HostOriginGuard(t *testing.T) {
	t.Parallel()

	platformStore := store.New(testutil.TestDB(t))
	cfg := &config.Config{Server: config.ServerConfig{
		Host:         "10.0.0.5",
		AllowedHosts: []string{"continua.example.com"},
	}}
	authenticator, err := middleware.NewAuthenticator(platformStore, cfg)
	require.NoError(t, err)
	router := NewRouter(newConfiguredServer(platformStore, nil, nil, cfg), authenticator)

	const loopbackPeer = "127.0.0.1:50000"
	tests := []struct {
		name        string
		method      string
		path        string
		host        string
		origin      string
		contentType string
		body        string
		peer        string
		want        int
	}{
		{
			name: "rebinding page creates a project", method: http.MethodPost, path: "/api/projects",
			host: "evil.example:8080", origin: "http://evil.example:8080", contentType: "application/json",
			body: `{"name":"rebound"}`, peer: loopbackPeer, want: http.StatusForbidden,
		},
		{
			name: "cross-site post", method: http.MethodPost, path: "/api/projects",
			host: "127.0.0.1:8080", origin: "http://evil.example", contentType: "text/plain",
			body: `{"name":"csrf"}`, peer: loopbackPeer, want: http.StatusForbidden,
		},
		{
			name: "text plain post", method: http.MethodPost, path: "/api/projects",
			host: "127.0.0.1:8080", contentType: "text/plain", body: `{"name":"csrf"}`,
			peer: loopbackPeer, want: http.StatusUnsupportedMediaType,
		},
		{
			name: "same-origin web ui creates a project", method: http.MethodPost, path: "/api/projects",
			host: "localhost:8080", origin: "http://localhost:8080", contentType: "application/json",
			body: `{"name":"ui-` + uuid.NewString() + `"}`, peer: loopbackPeer, want: http.StatusCreated,
		},
		{
			name: "client without origin", method: http.MethodGet, path: "/api/projects",
			host: "127.0.0.1:8080", peer: loopbackPeer, want: http.StatusOK,
		},
		{
			name: "health probe by address", method: http.MethodGet, path: "/api/health",
			host: "10.9.9.9:8080", peer: "10.9.9.1:40000", want: http.StatusOK,
		},
		{
			name: "health head probe by address", method: http.MethodHead, path: "/api/health",
			host: "10.9.9.9:8080", peer: "10.9.9.1:40000", want: http.StatusOK,
		},
		{
			name: "web ui on foreign host", method: http.MethodGet, path: "/",
			host: "evil.example", peer: loopbackPeer, want: http.StatusForbidden,
		},
		{
			name: "bind host reaches auth", method: http.MethodGet, path: "/api/traces",
			host: "10.0.0.5:8080", peer: "10.0.0.9:40000", want: http.StatusUnauthorized,
		},
		{
			name: "allowed host reaches auth", method: http.MethodGet, path: "/api/traces",
			host: "continua.example.com", origin: "https://continua.example.com",
			peer: "10.0.0.9:40000", want: http.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			req.Host = tt.host
			req.RemoteAddr = tt.peer
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			require.Equal(t, tt.want, rec.Code, rec.Body.String())
		})
	}
}
