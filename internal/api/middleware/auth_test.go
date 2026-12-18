package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBearerToken(t *testing.T) {
	t.Parallel()

	const token = "s3cret-token"
	tests := []struct {
		name       string
		token      string
		method     string
		path       string
		header     map[string]string
		wantStatus int
	}{
		{name: "no token checks nothing", method: http.MethodPost, path: "/v1/ingest", wantStatus: http.StatusNoContent},
		{name: "missing header", token: token, method: http.MethodGet, path: "/api/traces", wantStatus: http.StatusUnauthorized},
		{name: "wrong token", token: token, method: http.MethodGet, path: "/api/traces",
			header: map[string]string{"Authorization": "Bearer wrong"}, wantStatus: http.StatusUnauthorized},
		{name: "token prefix", token: token, method: http.MethodGet, path: "/api/traces",
			header: map[string]string{"Authorization": "Bearer s3cret"}, wantStatus: http.StatusUnauthorized},
		{name: "right token", token: token, method: http.MethodGet, path: "/api/traces",
			header: map[string]string{"Authorization": "Bearer " + token}, wantStatus: http.StatusNoContent},
		{name: "scheme is case-insensitive", token: token, method: http.MethodPost, path: "/v1/traces",
			header: map[string]string{"Authorization": "bearer " + token}, wantStatus: http.StatusNoContent},
		{name: "other scheme", token: token, method: http.MethodGet, path: "/api/traces",
			header: map[string]string{"Authorization": "Basic " + token}, wantStatus: http.StatusUnauthorized},
		{name: "token without scheme", token: token, method: http.MethodGet, path: "/api/traces",
			header: map[string]string{"Authorization": token}, wantStatus: http.StatusUnauthorized},
		{name: "api key header is not a credential", token: token, method: http.MethodPost, path: "/v1/ingest",
			header: map[string]string{"X-API-Key": token}, wantStatus: http.StatusUnauthorized},
		{name: "console page read stays open", token: token, method: http.MethodGet, path: "/", wantStatus: http.StatusNoContent},
		{name: "console deep link stays open", token: token, method: http.MethodGet, path: "/traces/abc", wantStatus: http.StatusNoContent},
		{name: "console asset head stays open", token: token, method: http.MethodHead, path: "/assets/index.js", wantStatus: http.StatusNoContent},
		{name: "page write needs the token", token: token, method: http.MethodPost, path: "/traces", wantStatus: http.StatusUnauthorized},
		{name: "page options needs the token", token: token, method: http.MethodOptions, path: "/", wantStatus: http.StatusUnauthorized},
		{name: "api read needs the token", token: token, method: http.MethodGet, path: "/api/projects", wantStatus: http.StatusUnauthorized},
		{name: "unknown api path needs the token", token: token, method: http.MethodGet, path: "/api/unknown", wantStatus: http.StatusUnauthorized},
		{name: "v1 read needs the token", token: token, method: http.MethodGet, path: "/v1/engine/health", wantStatus: http.StatusUnauthorized},
		{name: "mcp front stream needs the token", token: token, method: http.MethodGet, path: "/mcp/files", wantStatus: http.StatusUnauthorized},
		{name: "escaped api path needs the token", token: token, method: http.MethodGet, path: "/%61pi/traces", wantStatus: http.StatusUnauthorized},
		{name: "health probe stays open", token: token, method: http.MethodGet, path: "/api/health", wantStatus: http.StatusNoContent},
		{name: "health head probe stays open", token: token, method: http.MethodHead, path: "/api/health", wantStatus: http.StatusNoContent},
		{name: "health write needs the token", token: token, method: http.MethodPost, path: "/api/health", wantStatus: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			handler := BearerToken(tt.token)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(tt.method, tt.path, http.NoBody)
			for key, value := range tt.header {
				req.Header.Set(key, value)
			}
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			assert.Equal(t, tt.wantStatus, rec.Code)
			if tt.wantStatus == http.StatusUnauthorized {
				assert.Equal(t, "Bearer", rec.Header().Get("WWW-Authenticate"))
				assert.JSONEq(t, `{"code":"unauthorized","message":"A valid bearer token is required"}`, rec.Body.String())
			}
		})
	}
}
