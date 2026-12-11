package maintenance

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/store"
)

const (
	defaultRetentionBatchSize = 100
	retentionAdvisoryLockKey  = int64(62026040601)
)

// retention purges the runs that completed before the retention windows: the
// projection detail after projectionRetention, then the history too after
// historyRetention. A zero window skips its stage.
type retention struct {
	store               *store.Store
	control             *enginecontrol.Service
	projectionRetention time.Duration
	historyRetention    time.Duration
	batchSize           int
}

func newRetention(
	s *store.Store,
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
	lockConn, err := r.store.Pool().Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire retention lock connection: %w", err)
	}
	defer lockConn.Release()

	locked, err := r.tryAdvisoryLock(ctx, lockConn)
	if err != nil {
		return err
	}
	if !locked {
		return nil
	}
	defer r.unlockAdvisoryLock(context.Background(), lockConn)

	startedAt := time.Now().UTC()
	var projectionCount int
	var historyCount int

	if r.projectionRetention > 0 {
		projectionCount, err = r.purge(
			ctx,
			r.store.ListProjectionRetentionCandidates,
			startedAt.Add(-r.projectionRetention),
			enginecontrol.PurgeModeProjectionOnly,
		)
		if err != nil {
			return err
		}
	}

	if r.historyRetention > 0 {
		historyCount, err = r.purge(
			ctx,
			r.store.ListHistoryRetentionCandidates,
			startedAt.Add(-r.historyRetention),
			enginecontrol.PurgeModeFull,
		)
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

// purge purges the candidates that list returns with mode, a batch at a time,
// until a batch comes back short. It returns how many runs it purged.
func (r *retention) purge(
	ctx context.Context,
	list func(context.Context, time.Time, int) ([]store.EngineRetentionCandidate, error),
	before time.Time,
	mode enginecontrol.PurgeMode,
) (int, error) {
	purged := 0
	for {
		candidates, err := list(ctx, before, r.batchSize)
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

// tryAdvisoryLock takes the process-wide retention advisory lock on the given
// session. conn must be a connection returned by Pool().Acquire and held for
// the duration of the run, and the caller must release the lock explicitly.
func (r *retention) tryAdvisoryLock(ctx context.Context, conn *pgxpool.Conn) (bool, error) {
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", retentionAdvisoryLockKey).Scan(&locked); err != nil {
		return false, fmt.Errorf("take retention lock: %w", err)
	}
	return locked, nil
}

// Postgres binds advisory locks to the session that took them, so releasing
// must happen on the same connection. A session-level lock lives until
// pg_advisory_unlock runs or the session ends. Returning the connection to the
// pool does not end the session, so skipping this call would leave the lock
// held and hand it to whichever caller borrows that connection next.
func (r *retention) unlockAdvisoryLock(ctx context.Context, conn *pgxpool.Conn) {
	var unlocked bool
	if err := conn.QueryRow(ctx, "SELECT pg_advisory_unlock($1)", retentionAdvisoryLockKey).Scan(&unlocked); err != nil {
		slog.Warn("engine_retention_unlock_failed", "err", err)
	}
}
