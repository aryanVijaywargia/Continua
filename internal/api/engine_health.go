package api

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/continua-ai/continua/internal/store/pg"
)

func (s *Server) GetEngineHealth(w http.ResponseWriter, r *http.Request) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}

	// The web shell polls this route on every page load, so it must not count as
	// engine use: without an engine schema it reports an empty snapshot. A schema
	// that an earlier process created is brought up to date first.
	ctx := r.Context()
	if !s.engineSchema.ready.Load() {
		exists, err := s.engineControl.platform.EngineSchemaExists(ctx)
		if err != nil {
			slog.Error("engine schema check failed", "err", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to get engine health")
			return
		}
		if !exists {
			writeJSON(w, http.StatusOK, engineHealthToAPI(&pg.EngineHealthSnapshot{}))
			return
		}
		if err := s.engineSchema.ensure(ctx); err != nil {
			slog.Error("engine schema migration failed", "err", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create the engine schema")
			return
		}
	}

	snapshot, err := s.engineControl.platform.GetEngineHealth(ctx, scope)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to get engine health")
		return
	}

	writeJSON(w, http.StatusOK, engineHealthToAPI(&snapshot))
}

func engineHealthToAPI(snapshot *pg.EngineHealthSnapshot) EngineHealthResponse {
	workers := make([]EngineWorkerHealth, len(snapshot.Workers))
	for i, worker := range snapshot.Workers {
		workers[i] = EngineWorkerHealth{
			ActiveLeases:  worker.ActiveLeases,
			ExpiredLeases: worker.ExpiredLeases,
			Id:            worker.ID,
			LastClaimAt:   worker.LastClaimAt,
			Status:        EngineWorkerHealthStatus(worker.Status),
		}
	}

	response := EngineHealthResponse{
		GeneratedAt: time.Now().UTC(),
		Workers:     workers,
	}
	response.Projector.LagRows = snapshot.ProjectorLagRows
	response.Projector.RunsCatchingUp = snapshot.RunsCatchingUp
	response.Queues.RunsReady = snapshot.RunsReady
	response.Queues.ActivityTasksPending = snapshot.ActivityTasksPending
	response.Queues.InboxPending = snapshot.InboxPending
	response.Retention.SummaryOnlyRuns = snapshot.SummaryOnlyRuns
	response.Retention.JournalExpiredRuns = snapshot.JournalExpiredRuns
	return response
}
