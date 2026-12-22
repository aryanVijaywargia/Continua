package api

import (
	"context"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/web"
)

// NewRouter creates the main HTTP router with all handlers mounted. With
// CONTINUA_AUTH_TOKEN set, every API route but the health probe needs the
// bearer token; API routes live under /api/ and /v1/. Every OpenAPI route runs
// for the project that resolver picks, but for those under /api/coding/, which
// belong to no project. The SPA is served at "/" for production builds, and its
// pages load without the token.
func NewRouter(server *Server, resolver middleware.ProjectResolver) http.Handler {
	return newRouter(server, resolver, false)
}

// NewInProcessRouter returns NewRouter's router for calls from this process, such as
// those of `continua tools` and of the MCP server. It has no request log, which goes to
// standard output, where a command writes its answers. It asks for no bearer token and
// serves no MCP: its caller has checked the client.
func NewInProcessRouter(server *Server, resolver middleware.ProjectResolver) http.Handler {
	router := newRouter(server, resolver, true)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A call made while the server handles a request has the route of that request in
		// its context, and chi would continue that route.
		router.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, nil)))
	})
}

func newRouter(server *Server, resolver middleware.ProjectResolver, inProcess bool) http.Handler {
	r := chi.NewRouter()

	// Global middleware
	r.Use(chimiddleware.RequestID)
	r.Use(chimiddleware.RealIP)
	if !inProcess {
		r.Use(logRequests(os.Stdout))
	}
	r.Use(chimiddleware.Recoverer)
	// The guard runs ahead of auth: a loopback bind needs no credential, so
	// the guard is what keeps cross-site and DNS rebinding pages out.
	r.Use(middleware.HostOriginGuard(server.allowedHosts))
	if !inProcess {
		r.Use(middleware.BearerToken(server.authToken))
		r.Use(markRemoteClient(server))
	}
	// This runs at the root because the metrics and logs paths it rejects are not
	// mounted; group middleware would never see them.
	r.Use(otlpUnsupportedSignalsMiddleware)

	// Health endpoint (NOT in OpenAPI - routed directly), open even with a token
	r.Get("/api/health", server.HealthCheck)
	r.Head("/api/health", server.HealthCheck)

	// All OpenAPI routes run for one project, but for those of the coding agents section
	r.Group(func(r chi.Router) {
		r.Use(engineMiddleware(server))
		r.Use(aiMiddleware(server))
		r.Use(skipForCoding(middleware.ResolveProject(resolver)))

		// Mount OpenAPI handlers
		HandlerWithOptions(server, ChiServerOptions{
			BaseRouter:       r,
			ErrorHandlerFunc: writeParamError,
		})
	})

	// MCP is JSON-RPC, so the endpoint is not in OpenAPI.
	if !inProcess && server.aiService != nil {
		r.With(middleware.ResolveProject(resolver)).Handle(mcpPath, newMCPHandler(server, resolver))
	}

	// The MCP front of engine v2 (#585) is JSON-RPC too. The client of a call is never this
	// process: the front sends its own requests to the router of NewInProcessRouter.
	if !inProcess {
		front := r.With(middleware.ResolveProject(resolver))
		front.HandleFunc(mcpFrontPath, server.serveMCPFront(resolver))
		front.HandleFunc(mcpFrontKeyedPath, server.serveMCPFront(resolver))
	}

	// An API path that no route takes fails as an API error, never as the SPA page.
	for _, pattern := range apiFallbackPatterns {
		r.Handle(pattern, http.HandlerFunc(writeNoAPIRoute))
	}

	// SPA: serve embedded web UI at root for production
	// In development, Vite serves the UI directly
	r.Handle("/*", web.Handler())

	return r
}

// apiFallbackPatterns take every path under /api/, /v1/ and /mcp/ that no API route takes.
var apiFallbackPatterns = []string{"/api/*", "/v1/*", "/mcp/*"}

// writeNoAPIRoute answers a path under /api/, /v1/ or /mcp/ that no route takes with the
// JSON error: 405 with an Allow header when a route takes the path with another
// method, else 404. Both had a text/plain body (#382).
func writeNoAPIRoute(w http.ResponseWriter, r *http.Request) {
	routes := chi.RouteContext(r.Context()).Routes
	var allowed []string
	for _, method := range []string{
		http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete,
	} {
		rctx := chi.NewRouteContext()
		if routes.Match(rctx, method, r.URL.Path) && !slices.Contains(apiFallbackPatterns, rctx.RoutePattern()) {
			allowed = append(allowed, method)
		}
	}
	route := r.Method + " " + r.URL.Path
	if len(allowed) == 0 {
		writeError(w, http.StatusNotFound, "not_found", "no API route answers "+route)
		return
	}
	for _, method := range allowed {
		w.Header().Add("Allow", method)
	}
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed",
		route+" is not allowed; the route takes "+strings.Join(allowed, ", "))
}
