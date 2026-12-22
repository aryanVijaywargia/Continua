package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLogRequests(t *testing.T) {
	t.Parallel()
	for target, want := range map[string]string{
		"/api/coding/sessions?q=secret":           "/api/coding/sessions HTTP/1.1",
		"/api/coding/sessions/a/matches?q=secret": "/api/coding/sessions/a/matches HTTP/1.1",
		"//api/coding//sessions?q=secret":         "//api/coding//sessions HTTP/1.1",
		"/api/traces?limit=5":                     "/api/traces?limit=5 HTTP/1.1",
	} {
		var lines strings.Builder
		var query string
		handler := logRequests(&lines)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { query = r.URL.RawQuery }))
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, http.NoBody))
		assert.Contains(t, lines.String(), want)
		assert.NotContains(t, lines.String(), "secret")
		assert.NotEmpty(t, query, "the handler gets it")
	}
}
