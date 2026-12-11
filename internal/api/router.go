package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/web"
)

// NewRouter creates the main HTTP router with all handlers mounted.
// Health endpoint is public (no auth), all OpenAPI endpoints are protected.
// The SPA is served at "/" for production builds.
func NewRouter(server *Server, auth *middleware.Authenticator) http.Handler {
	r := chi.NewRouter()

	// Global middleware
	r.Use(chimiddleware.RequestID)
	// CaptureTransportPeer must stay ahead of RealIP: RealIP overwrites
	// RemoteAddr with X-Forwarded-For, which any client can set, so the real
	// peer address has to be recorded before that happens.
	r.Use(middleware.CaptureTransportPeer)
	r.Use(chimiddleware.RealIP)
	r.Use(chimiddleware.Logger)
	r.Use(chimiddleware.Recoverer)
	// The guard runs ahead of the route gates and of auth, which trusts a
	// loopback peer: it keeps cross-site and DNS rebinding pages out.
	r.Use(middleware.HostOriginGuard(server.allowedHosts))
	// The OTLP gate runs at the root because the metrics and logs paths it rejects are
	// not mounted; group middleware would never see them.
	r.Use(otlpRouteAvailabilityMiddleware(server))

	// Public: health endpoint (NOT in OpenAPI - routed directly)
	r.Get("/api/health", server.HealthCheck)
	r.Head("/api/health", server.HealthCheck)

	// Protected: all OpenAPI routes
	r.Group(func(r chi.Router) {
		r.Use(engineRouteAvailabilityMiddleware(server))
		r.Use(auth.Middleware())
		r.Use(engineSchemaMiddleware(server.engineSchema))
		r.Use(enginePreviewHeaderMiddleware())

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
