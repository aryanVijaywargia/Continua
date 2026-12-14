package journal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/store"
)

// Module provides the journal and mounts its hand-written routes (no OpenAPI for the
// prototype).
var Module = fx.Module("journal",
	fx.Provide(New),
	fx.Provide(fx.Annotate(
		func(s *Service) api.RouteMount { return s.Mount },
		fx.ResultTags(`group:"route_mounts"`),
	)),
	fx.Invoke(func(lc fx.Lifecycle, s *Service) {
		ctx, cancel := context.WithCancel(context.Background())
		lc.Append(fx.Hook{
			OnStart: func(context.Context) error { go s.SweepAfterStart(ctx); return nil },
			OnStop:  func(context.Context) error { cancel(); return nil },
		})
	}),
)

const maxBody = 16 << 20

// Mount adds the journal routes.
func (s *Service) Mount(r chi.Router) {
	r.Post("/v1/runs", s.handle(func(r *http.Request) (any, error) {
		var req CreateRunRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return s.CreateRun(r.Context(), req)
	}))
	r.Get("/v1/runs/{id}", s.handle(func(r *http.Request) (any, error) {
		return s.GetRun(r.Context(), chi.URLParam(r, "id"))
	}))
	r.Post("/v1/runs/{id}/calls:begin", s.handle(func(r *http.Request) (any, error) {
		var req BeginRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return s.Begin(r.Context(), chi.URLParam(r, "id"), req)
	}))
	r.Post("/v1/runs/{id}/calls/{seq}:complete", s.handle(func(r *http.Request) (any, error) {
		seq, err := strconv.ParseInt(chi.URLParam(r, "seq"), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: seq", ErrBadRequest)
		}
		var req CompleteRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return s.Complete(r.Context(), chi.URLParam(r, "id"), seq, req)
	}))
	r.Post("/v1/runs/{id}/calls/{seq}:abandon", s.handle(func(r *http.Request) (any, error) {
		seq, err := strconv.ParseInt(chi.URLParam(r, "seq"), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: seq", ErrBadRequest)
		}
		var req CompleteRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return map[string]bool{"abandoned": true}, s.Abandon(r.Context(), chi.URLParam(r, "id"), seq, req.ClientCallID)
	}))
	r.Post("/v1/runs/{id}/undo", s.handle(func(r *http.Request) (any, error) {
		var req UndoRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		plan, err := s.Undo(r.Context(), chi.URLParam(r, "id"), req)
		return map[string]any{"plan": plan}, err
	}))
	r.Get("/v1/gates", s.handle(func(r *http.Request) (any, error) {
		return s.ListGates(r.Context(), r.URL.Query().Get("status"))
	}))
	r.Get("/v1/gates/{id}/wait", s.waitGate)
	r.Post("/v1/gates/{id}/decision", s.handle(func(r *http.Request) (any, error) {
		var req DecisionRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return s.Decide(r.Context(), chi.URLParam(r, "id"), req)
	}))
	r.Post("/v1/executors/poll", s.poll)
	r.Get("/v1/executors/{id}/attach", s.attach)
	r.Put("/v1/policy", s.handle(func(r *http.Request) (any, error) {
		var doc json.RawMessage
		if err := decode(r, &doc); err != nil {
			return nil, err
		}
		version, err := s.PutPolicy(r.Context(), doc)
		return map[string]int64{"version": version}, err
	}))
}

func (s *Service) handle(fn func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := fn(r)
		if err != nil {
			writeError(w, r, err, out)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// waitGate long-polls a gate: 200 with the gate once it is decided, else 204.
func (s *Service) waitGate(w http.ResponseWriter, r *http.Request) {
	waitMS, _ := strconv.ParseInt(r.URL.Query().Get("wait_ms"), 10, 64)
	waitMS = min(max(waitMS, 0), 55_000)
	g, decided, err := s.WaitGate(r.Context(), chi.URLParam(r, "id"), time.Duration(waitMS)*time.Millisecond)
	switch {
	case err != nil:
		writeError(w, r, err, nil)
	case !decided:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusOK, g)
	}
}

func (s *Service) poll(w http.ResponseWriter, r *http.Request) {
	var req PollRequest
	if err := decode(r, &req); err != nil {
		writeError(w, r, err, nil)
		return
	}
	req.WaitMS = min(max(req.WaitMS, 0), 55_000)
	work, err := s.Poll(r.Context(), req)
	switch {
	case err != nil:
		writeError(w, r, err, nil)
	case work == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusOK, work)
	}
}

// attach holds an executor's attachment open until the executor's connection closes.
// A process that dies closes it at once, so the server knows the executor is gone.
func (s *Service) attach(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	s.attachStart(id)
	defer s.attachEnd(id)
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := w.Write([]byte("\n")); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody)).Decode(v); err != nil {
		return fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, r *http.Request, err error, current any) {
	status := http.StatusInternalServerError
	code := "internal"
	var conflict *store.ConflictError
	switch {
	case errors.Is(err, ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, ErrBadRequest):
		status, code = http.StatusBadRequest, "bad_request"
	case errors.Is(err, ErrConflict):
		status, code = http.StatusConflict, "conflict"
	case errors.As(err, &conflict):
		status, code = http.StatusServiceUnavailable, conflict.Code
	}
	if status >= 500 {
		slog.Error("journal_request_failed", "path", r.URL.Path, "code", code, "err", err)
	}
	writeJSON(w, status, map[string]any{"error": code, "message": err.Error(), "current": current})
}
