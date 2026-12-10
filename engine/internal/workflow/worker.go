package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/continua-ai/continua/engine/internal/store"
)

// maxFailedActivations is how many claims of a run in a row may end in an
// activation error before the run is quarantined. A failed activation keeps
// its claim, so the lease TTL is the delay between attempts. runs.attempt_count
// counts the claims and resets when an activation commits a wait.
const maxFailedActivations = 5

type Worker struct {
	store       *store.Store
	activator   *Activator
	runLeaseTTL time.Duration
	logger      *slog.Logger
}

func NewWorker(engineStore *store.Store, definitions *Registry, runLeaseTTL time.Duration, logger *slog.Logger) *Worker {
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		store:       engineStore,
		activator:   NewActivator(engineStore, definitions),
		runLeaseTTL: runLeaseTTL,
		logger:      logger,
	}
}

func (w *Worker) WithDepthLimits(limits DepthLimits) *Worker {
	w.activator.withDepthLimits(limits)
	return w
}

// PollOnce claims and activates at most one ready run and reports whether it claimed one.
func (w *Worker) PollOnce(ctx context.Context, workerID string) (bool, error) {
	metrics := w.store.Metrics()
	run, err := w.store.ClaimNextRun(ctx, workerID, w.runLeaseTTL)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			metrics.IncClaim("run", "empty")
			return false, nil
		}
		return false, err
	}
	metrics.IncClaim("run", "claimed")
	if err := applyTestClaimHook(ctx); err != nil {
		return true, err
	}

	if err := w.activator.Activate(ctx, &run); err != nil {
		if errors.Is(err, store.ErrStaleClaim) {
			metrics.IncClaim("run", "stale")
			w.logger.Warn("workflow worker stale claim",
				"worker", "workflow",
				"worker_id", workerID,
				"project_id", run.ProjectID,
				"run_id", run.ID,
				"event", "stale_claim",
			)
			return true, nil
		}
		if run.AttemptCount < maxFailedActivations {
			return true, err
		}
		if quarantineErr := w.activator.quarantineFailedActivation(ctx, &run, err); quarantineErr != nil {
			return true, errors.Join(err, fmt.Errorf("quarantine run after failed activations: %w", quarantineErr))
		}
		return true, fmt.Errorf("run quarantined after %d failed activations: %w", run.AttemptCount, err)
	}

	return true, nil
}
