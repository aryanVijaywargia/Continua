package middleware

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
)

// BearerToken requires `Authorization: Bearer <token>` on every request when
// token is set, and answers 401 otherwise. GET and HEAD /api/health stay open,
// so liveness probes need no secret; the answer holds nothing but liveness.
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
			if isHealthProbe(r) || subtle.ConstantTimeCompare([]byte(bearerToken(r)), want) == 1 {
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
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path == "/api/health"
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
