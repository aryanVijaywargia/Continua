package worker

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/continua-ai/continua/engine/internal/store"
	publicprojection "github.com/continua-ai/continua/engine/pkg/projection"
)

type MaintenanceWorker struct {
	store      *store.Store
	timerWaker func(time.Duration)
}

func NewMaintenanceWorker(engineStore *store.Store) *MaintenanceWorker {
	return &MaintenanceWorker{store: engineStore}
}

// WithTimerWaker sets a callback that PollOnce calls with the wait until the
// next pending timer is due, so the runtime can poll again at that moment
// instead of at the next poll interval.
func (w *MaintenanceWorker) WithTimerWaker(waker func(time.Duration)) *MaintenanceWorker {
	w.timerWaker = waker
	return w
}

func (w *MaintenanceWorker) PollOnce(ctx context.Context, _ string) error {
	runIDs, err := w.store.ListDueTimerRunIDs(ctx)
	if err != nil {
		return err
	}

	for _, runID := range runIDs {
		tx, err := w.store.BeginTx(ctx, pgx.TxOptions{})
		if err != nil {
			return err
		}

		wake, wakeErr := tx.WakeWaitingRun(ctx, runID)
		if wakeErr != nil && !errors.Is(wakeErr, store.ErrNotFound) {
			_ = tx.Rollback(ctx)
			return wakeErr
		}
		if wakeErr == nil {
			if err := publicprojection.NewWriter(tx.Tx()).SyncRunSummary(ctx, &wake.Run); err != nil {
				_ = tx.Rollback(ctx)
				return err
			}
		}
		if err := tx.Commit(ctx); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
	}

	if w.timerWaker != nil {
		delay, err := w.store.NextTimerDelay(ctx)
		switch {
		case err == nil:
			w.timerWaker(delay)
		case !errors.Is(err, store.ErrNotFound):
			return err
		}
	}

	if _, err = w.store.ExpireRequestDedupe(ctx); err != nil {
		return err
	}
	return nil
}

// PollMetricsOnce samples queue depths and projector lag independently from
// timer maintenance.
func (w *MaintenanceWorker) PollMetricsOnce(ctx context.Context, _ string) error {
	metrics := w.store.Metrics()
	if metrics == nil {
		return nil
	}
	snapshot, err := w.store.SampleRuntimeMetrics(ctx)
	if err != nil {
		return err
	}
	metrics.SetQueueDepth("runs_ready", snapshot.RunsReady)
	metrics.SetQueueDepth("activity_tasks_pending", snapshot.ActivityTasksPending)
	metrics.SetQueueDepth("inbox_pending", snapshot.InboxPending)
	metrics.SetProjectorLagRows(snapshot.ProjectorLagRows)
	return nil
}
