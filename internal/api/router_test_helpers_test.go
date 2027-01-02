package api

import (
	"net/http"

	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// newProjectRouter builds the production router with the local project
// resolver over platformStore.
func newProjectRouter(server *Server, platformStore store.Store) http.Handler {
	return newTestRouter(server, middleware.NewLocalProjectResolver(platformStore))
}

// newTestRouter builds the production router for requests from
// httptest.NewRequest, whose Host is example.com when the target is a bare
// path. The server answers that host, as CONTINUA_ALLOWED_HOSTS would make it.
func newTestRouter(server *Server, resolver middleware.ProjectResolver) http.Handler {
	server.allowedHosts = []string{"example.com"}
	return NewRouter(server, resolver)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func derefInt64(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}
