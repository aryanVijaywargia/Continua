package api

import (
	"net/http"
	"strings"
)

// codingPathPrefix is the start of every route of the coding agents section.
const codingPathPrefix = "/api/coding/"

// skipForCoding runs mw for every route but those of the coding agents section. That
// section has a file of its own and belongs to no project, so its routes must not reach
// the project resolver, which rejects an unknown project_id and creates a project for a
// new X-Continua-Project name.
func skipForCoding(mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		wrapped := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, codingPathPrefix) {
				next.ServeHTTP(w, r)
				return
			}
			wrapped.ServeHTTP(w, r)
		})
	}
}
