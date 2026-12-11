package maintenance

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/store"
)

const (
	defaultRetentionBatchSize = 100
	retentionLockKey          = int64(62026040601)
)

// retention purges the runs that completed before the retention windows: the
// projection detail after projectionRetention, then the history too after
// historyRetention. A zero window skips its stage.
type retention struct {
	store               store.Store
	control             *enginecontrol.Service
	projectionRetention time.Duration
	historyRetention    time.Duration
	batchSize           int
}

func newRetention(
	s store.Store,
	control *enginecontrol.Service,
	projectionRetention time.Duration,
	historyRetention time.Duration,
) *retention {
	return &retention{
		store:               s,
		control:             control,
		projectionRetention: projectionRetention,
		historyRetention:    historyRetention,
		batchSize:           defaultRetentionBatchSize,
	}
}

// run purges every run the windows cover, in batches of batchSize. Each purge
// commits on its own and moves its run out of the candidates, so a run that
// stops partway keeps what it purged and the next run purges the rest. A run
// does nothing while another process holds the retention lock.
func (r *retention) run(ctx context.Context) error {
	unlock, locked, err := r.store.TryLock(ctx, retentionLockKey)
	if err != nil {
		return fmt.Errorf("take retention lock: %w", err)
	}
	if !locked {
		return nil
	}
	defer unlock()

	startedAt := time.Now().UTC()
	var projectionCount int
	var historyCount int

	if r.projectionRetention > 0 {
		projectionCount, err = r.purge(ctx, enginecontrol.PurgeModeProjectionOnly, startedAt.Add(-r.projectionRetention))
		if err != nil {
			return err
		}
	}

	if r.historyRetention > 0 {
		historyCount, err = r.purge(ctx, enginecontrol.PurgeModeFull, startedAt.Add(-r.historyRetention))
		if err != nil {
			return err
		}
	}

	slog.Info("engine_retention_completed",
		"projection_count", projectionCount,
		"history_count", historyCount,
		"duration_ms", time.Since(startedAt).Milliseconds(),
	)
	return nil
}

// purge purges with mode the runs that finished before before, a batch at a time,
// until a batch comes back short. It returns how many runs it purged.
func (r *retention) purge(ctx context.Context, mode enginecontrol.PurgeMode, before time.Time) (int, error) {
	purged := 0
	for {
		candidates, err := r.control.ListPurgeCandidates(ctx, mode, before, r.batchSize)
		if err != nil {
			return purged, err
		}
		for _, candidate := range candidates {
			if _, err := r.control.PurgeRun(ctx, candidate.ProjectID, candidate.RunID, mode); err != nil {
				return purged, fmt.Errorf("purge run %s: %w", candidate.RunID, err)
			}
			purged++
		}
		if len(candidates) < r.batchSize {
			return purged, nil
		}
	}
}
