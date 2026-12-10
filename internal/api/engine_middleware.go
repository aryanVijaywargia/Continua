package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
)

const enginePreviewHeader = "X-Continua-Engine-Preview"

func engineRouteAvailabilityMiddleware(server *Server) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/v1/engine") {
				next.ServeHTTP(w, r)
				return
			}

			if !server.enginePublicAPIEnabled {
				http.NotFound(w, r)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// engineSchema applies the engine migrations on the first /v1/engine request,
// so a server that never uses the engine has no engine schema. A failed
// attempt is retried on the next request.
type engineSchema struct {
	mu      sync.Mutex
	ready   bool
	migrate func(context.Context) error
}

func (e *engineSchema) ensure(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.ready {
		return nil
	}
	if err := e.migrate(ctx); err != nil {
		return err
	}
	e.ready = true
	return nil
}

// engineSchemaMiddleware runs after auth, so a rejected request never
// creates the engine schema.
func engineSchemaMiddleware(schema *engineSchema) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/v1/engine") {
				next.ServeHTTP(w, r)
				return
			}

			if err := schema.ensure(r.Context()); err != nil {
				slog.Error("engine schema migration failed", "err", err)
				writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create the engine schema")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func enginePreviewHeaderMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/v1/engine") {
				next.ServeHTTP(w, r)
				return
			}

			if r.Method == http.MethodPost && len(r.Header.Values(enginePreviewHeader)) == 0 {
				slog.Warn(enginePreviewHeader+" requirement is deprecated and removed during the sunset window", "path", r.URL.Path)
			}

			next.ServeHTTP(w, r)
		})
	}
}
