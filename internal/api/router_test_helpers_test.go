package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/store"
)

func newAuthenticatedRouter(t *testing.T, server *Server, platformStore *store.Store) http.Handler {
	t.Helper()

	authenticator, err := middleware.NewAuthenticator(platformStore, nil)
	require.NoError(t, err)

	return newTestRouter(server, authenticator)
}

// newTestRouter builds the production router for requests from
// httptest.NewRequest, whose Host is example.com when the target is a bare
// path. The server answers that host, as CONTINUA_ALLOWED_HOSTS would make it.
func newTestRouter(server *Server, auth *middleware.Authenticator) http.Handler {
	server.allowedHosts = []string{"example.com"}
	return NewRouter(server, auth)
}
