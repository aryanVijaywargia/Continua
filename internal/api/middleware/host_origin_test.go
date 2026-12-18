package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostOriginGuard(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		method      string
		path        string
		host        string
		origin      string
		contentType string
		body        string
		wantStatus  int
		wantCode    string
	}{
		// Host rule.
		{name: "localhost with port", method: http.MethodGet, path: "/api/traces", host: "localhost:8080", wantStatus: http.StatusNoContent},
		{name: "localhost upper case", method: http.MethodGet, path: "/api/traces", host: "LOCALHOST:8080", wantStatus: http.StatusNoContent},
		{name: "ipv4 loopback", method: http.MethodGet, path: "/api/traces", host: "127.0.0.1:8080", wantStatus: http.StatusNoContent},
		{name: "ipv4 loopback without port", method: http.MethodGet, path: "/api/traces", host: "127.0.0.1", wantStatus: http.StatusNoContent},
		{name: "ipv6 loopback", method: http.MethodGet, path: "/api/traces", host: "[::1]:8080", wantStatus: http.StatusNoContent},
		{name: "configured host", method: http.MethodGet, path: "/api/traces", host: "continua.example.com", wantStatus: http.StatusNoContent},
		{name: "configured host with port and case", method: http.MethodGet, path: "/api/traces", host: "Continua.Example.com:443", wantStatus: http.StatusNoContent},
		{name: "configured ipv6 host", method: http.MethodGet, path: "/api/traces", host: "[fd00::5]:8080", wantStatus: http.StatusNoContent},
		{name: "foreign host read", method: http.MethodGet, path: "/api/traces", host: "evil.example:8080", wantStatus: http.StatusForbidden, wantCode: "host_not_allowed"},
		{name: "foreign host write", method: http.MethodPost, path: "/api/projects", host: "evil.example", contentType: "application/json", body: `{"name":"x"}`, wantStatus: http.StatusForbidden, wantCode: "host_not_allowed"},
		{name: "foreign host on web ui", method: http.MethodGet, path: "/", host: "evil.example", wantStatus: http.StatusForbidden, wantCode: "host_not_allowed"},
		{name: "loopback subdomain", method: http.MethodGet, path: "/api/traces", host: "localhost.evil.example", wantStatus: http.StatusForbidden, wantCode: "host_not_allowed"},
		{name: "empty host", method: http.MethodGet, path: "/api/traces", host: "", wantStatus: http.StatusForbidden, wantCode: "host_not_allowed"},
		{name: "wildcard ipv4 bind host", method: http.MethodGet, path: "/api/traces", host: "0.0.0.0:8080", wantStatus: http.StatusForbidden, wantCode: "host_not_allowed"},
		{name: "wildcard ipv6 bind host", method: http.MethodGet, path: "/api/traces", host: "[::]:8080", wantStatus: http.StatusForbidden, wantCode: "host_not_allowed"},
		{name: "health check exempt", method: http.MethodGet, path: "/api/health", host: "10.1.2.3:8080", wantStatus: http.StatusNoContent},
		{name: "health head exempt", method: http.MethodHead, path: "/api/health", host: "10.1.2.3:8080", wantStatus: http.StatusNoContent},

		// Origin rule.
		{name: "same origin ui write", method: http.MethodPost, path: "/api/projects", host: "localhost:8080", origin: "http://localhost:8080", contentType: "application/json", body: `{}`, wantStatus: http.StatusNoContent},
		{name: "vite dev server origin", method: http.MethodPost, path: "/v1/engine/runs/r/cancel", host: "127.0.0.1:8080", origin: "http://localhost:3000", wantStatus: http.StatusNoContent},
		{name: "configured origin", method: http.MethodGet, path: "/api/traces", host: "continua.example.com", origin: "https://continua.example.com", wantStatus: http.StatusNoContent},
		{name: "foreign origin read", method: http.MethodGet, path: "/api/traces", host: "localhost:8080", origin: "http://evil.example", wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},
		{name: "foreign origin write", method: http.MethodPost, path: "/api/projects", host: "127.0.0.1:8080", origin: "http://evil.example", contentType: "application/json", body: `{"name":"x"}`, wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},
		{name: "wildcard bind origin", method: http.MethodPost, path: "/api/projects", host: "127.0.0.1:8080", origin: "http://0.0.0.0:8080", contentType: "application/json", body: `{}`, wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},
		{name: "opaque origin", method: http.MethodPost, path: "/api/projects", host: "127.0.0.1:8080", origin: "null", contentType: "application/json", body: `{}`, wantStatus: http.StatusForbidden, wantCode: "origin_not_allowed"},

		// Content-Type rule.
		{name: "json with charset", method: http.MethodPost, path: "/api/projects", host: "localhost", contentType: "application/json; charset=utf-8", body: `{}`, wantStatus: http.StatusNoContent},
		{name: "text plain post", method: http.MethodPost, path: "/api/projects", host: "localhost", contentType: "text/plain", body: `{"name":"x"}`, wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "form post to engine", method: http.MethodPost, path: "/v1/engine/runs", host: "localhost", contentType: "application/x-www-form-urlencoded", body: "a=b", wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "text plain mcp front", method: http.MethodPost, path: "/mcp/r/key/files", host: "localhost", contentType: "text/plain", body: `{}`, wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "text plain executor", method: http.MethodPost, path: "/v1/executors", host: "localhost", contentType: "text/plain", body: `{}`, wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "policy without content type", method: http.MethodPut, path: "/v1/policy", host: "localhost", body: `{}`, wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "json executor", method: http.MethodPost, path: "/v1/executors", host: "localhost", contentType: "application/json", body: `{}`, wantStatus: http.StatusNoContent},
		{name: "ingest without content type", method: http.MethodPost, path: "/v1/ingest", host: "localhost", body: `{}`, wantStatus: http.StatusNoContent},
		{name: "multipart patch", method: http.MethodPatch, path: "/api/projects/p", host: "localhost", contentType: "multipart/form-data; boundary=x", body: "--x--", wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "text plain delete without body", method: http.MethodDelete, path: "/api/projects/p", host: "localhost", contentType: "text/plain", wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "body without content type", method: http.MethodPut, path: "/api/projects/p", host: "localhost", body: `{}`, wantStatus: http.StatusUnsupportedMediaType, wantCode: "unsupported_media_type"},
		{name: "bodiless engine control", method: http.MethodPost, path: "/v1/engine/runs/r/terminate", host: "localhost", wantStatus: http.StatusNoContent},
		{name: "read ignores content type", method: http.MethodGet, path: "/api/traces", host: "localhost", contentType: "text/plain", wantStatus: http.StatusNoContent},
		{name: "otlp protobuf export", method: http.MethodPost, path: "/v1/traces", host: "localhost", contentType: "application/x-protobuf", body: "\x0a\x00", wantStatus: http.StatusNoContent},
	}

	// "", 0.0.0.0 and :: stand for a HOST bind value that names no host.
	guard := HostOriginGuard([]string{"continua.example.com", "[fd00::5]", "", "0.0.0.0", "::"})
	handler := guard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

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
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			require.Equal(t, tt.wantStatus, rec.Code)
			assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
			if tt.wantCode != "" {
				var body map[string]string
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				assert.Equal(t, tt.wantCode, body["code"])
			}
		})
	}
}
