package middleware

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

// BearerToken requires `Authorization: Bearer <token>` on every request when
// token is set, and answers 401 otherwise. Two kinds of read stay open:
//
//   - GET and HEAD /api/health, so liveness probes need no secret; the answer
//     holds nothing but liveness.
//   - Page reads (see isPageRead), because a browser cannot add a header to a
//     page load. They get the console's static build, the same for every
//     server and holding no data. The console asks for the token on the first
//     401 and sends it on each API call.
//
// An empty token checks nothing. The server is then open to anyone who can
// reach it, so config.Load allows an empty token only on a loopback bind.
func BearerToken(token string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if token == "" {
			return next
		}
		want := []byte(token)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isHealthProbe(r) || isPageRead(r) || subtle.ConstantTimeCompare([]byte(bearerToken(r)), want) == 1 {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized", "A valid bearer token is required")
		})
	}
}

// bearerToken returns the credential of an `Authorization: Bearer` header, or
// "" when the request has none. The scheme name is case-insensitive.
func bearerToken(r *http.Request) string {
	scheme, credential, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(credential)
}

func isHealthProbe(r *http.Request) bool {
	return isRead(r) && r.URL.Path == "/api/health"
}

// isPageRead reports a GET or HEAD outside the /api/, /v1/ and /mcp/ namespaces.
// Every API route lives in those namespaces (/mcp/ is the MCP front of engine v2,
// #585), so only the embedded console answers such a request (internal/web.Handler,
// which serves no data).
func isPageRead(r *http.Request) bool {
	return isRead(r) && !slices.ContainsFunc([]string{"/api/", "/v1/", "/mcp/"}, func(namespace string) bool {
		return strings.HasPrefix(r.URL.Path, namespace)
	})
}

func isRead(r *http.Request) bool {
	return r.Method == http.MethodGet || r.Method == http.MethodHead
}

// writeError writes a JSON error response in the API's {code, message} shape.
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":    code,
		"message": message,
	})
}
