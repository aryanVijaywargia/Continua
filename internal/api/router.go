package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/web"
)

// NewRouter creates the main HTTP router with all handlers mounted. With
// CONTINUA_AUTH_TOKEN set, every API route but the health probe needs the
// bearer token; API routes live under /api/ and /v1/. Every OpenAPI route runs
// for the project that resolver picks. The SPA is served at "/" for
// production builds, and its pages load without the token.
func NewRouter(server *Server, resolver middleware.ProjectResolver) http.Handler {
	return newRouter(server, resolver, true)
}

// NewInProcessRouter returns NewRouter's router without the request log, for a
// command that serves the API in-process only, such as `continua tools`: the request
// log goes to standard output, which carries the command's answers.
func NewInProcessRouter(server *Server, resolver middleware.ProjectResolver) http.Handler {
	return newRouter(server, resolver, false)
}

func newRouter(server *Server, resolver middleware.ProjectResolver, logRequests bool) http.Handler {
	r := chi.NewRouter()

	// Global middleware
	r.Use(chimiddleware.RequestID)
	r.Use(chimiddleware.RealIP)
	if logRequests {
		r.Use(chimiddleware.Logger)
	}
	r.Use(chimiddleware.Recoverer)
	// The guard runs ahead of auth: a loopback bind needs no credential, so
	// the guard is what keeps cross-site and DNS rebinding pages out.
	r.Use(middleware.HostOriginGuard(server.allowedHosts))
	r.Use(middleware.BearerToken(server.authToken))
	// This runs at the root because the metrics and logs paths it rejects are not
	// mounted; group middleware would never see them.
	r.Use(otlpUnsupportedSignalsMiddleware)

	// Health endpoint (NOT in OpenAPI - routed directly), open even with a token
	r.Get("/api/health", server.HealthCheck)
	r.Head("/api/health", server.HealthCheck)

	// All OpenAPI routes run for one project
	r.Group(func(r chi.Router) {
		r.Use(engineMiddleware(server))
		r.Use(middleware.ResolveProject(resolver))

		// Mount OpenAPI handlers
		HandlerWithOptions(server, ChiServerOptions{
			BaseRouter: r,
		})
	})

	// SPA: serve embedded web UI at root for production
	// In development, Vite serves the UI directly
	r.Handle("/*", web.Handler())

	return r
}
