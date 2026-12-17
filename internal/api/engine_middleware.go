package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
)

// engineSchema applies the engine migrations on the first /v1/engine request
// other than the health poll, so a server that never uses the engine has no
// engine schema. A failed attempt is retried on the next request.
type engineSchema struct {
	ready atomic.Bool
	// turn holds one token. The request that holds it runs the migration.
	turn    chan struct{}
	migrate func(context.Context) error
}

func newEngineSchema(migrate func(context.Context) error) *engineSchema {
	return &engineSchema{turn: make(chan struct{}, 1), migrate: migrate}
}

func (e *engineSchema) ensure(ctx context.Context) error {
	if e.ready.Load() {
		return nil
	}

	select {
	case e.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-e.turn }()

	if e.ready.Load() {
		return nil
	}
	if err := e.migrate(ctx); err != nil {
		return err
	}
	e.ready.Store(true)
	return nil
}

// errEngineUnavailable is the code of the 501 that every /v1/engine request gets
// from a server without the control plane of Go workflows: one that stores its
// data in SQLite (no DATABASE_URL). Go workflows need Postgres. The journal of
// engine v2 is in the SQLite file and has its own routes.
const errEngineUnavailable = "engine_unavailable"

// engineHealthPath is the route that the web shell polls on every page load.
const engineHealthPath = "/v1/engine/health"

// engineMiddleware guards the /v1/engine routes. Without the engine control
// plane it answers each with 501 engine_unavailable; with it, the first request
// applies the engine migrations. GetEngineHealth handles the schema itself,
// because the health poll must not create it. The middleware runs after the
// token check, so a request without the token never creates the engine schema,
// and before the project resolver, so a request that cannot run creates no
// project.
func engineMiddleware(server *Server) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/v1/engine") {
				next.ServeHTTP(w, r)
				return
			}
			if server.engineControl == nil {
				writeError(w, http.StatusNotImplemented, errEngineUnavailable,
					"This server stores its data in SQLite, and Go workflows need Postgres. To run them, "+
						"start the server with DATABASE_URL set to a Postgres database.")
				return
			}

			if r.URL.Path == engineHealthPath {
				next.ServeHTTP(w, r)
				return
			}
			if err := server.engineSchema.ensure(r.Context()); err != nil {
				slog.Error("engine schema migration failed", "err", err)
				writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create the engine schema")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
