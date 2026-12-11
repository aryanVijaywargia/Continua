// Package maintenance runs the server's periodic database work in one
// goroutine: engine retention, once at start and then every Interval. With
// engine retention not configured it starts nothing.
package maintenance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/store"
)

const (
	// Interval is the time between two maintenance runs.
	Interval = 24 * time.Hour
	// runTimeout ends a run that hangs, so that the next tick can run again.
	runTimeout = 5 * time.Minute
)

// Module starts the maintenance timer.
var Module = fx.Module("maintenance", fx.Invoke(startTimer))

// startTimer starts the maintenance goroutine when engine retention is
// configured. Without it there is no work, so the server sends no maintenance
// SQL. Stop cancels the run in progress and waits for the goroutine to end.
func startTimer(lc fx.Lifecycle, cfg *config.Config, s *store.Store, control *enginecontrol.Service) {
	if !cfg.Engine.RetentionEnabled() {
		return
	}
	retention := newRetention(s, control, cfg.Engine.ProjectionRetentionAfter, cfg.Engine.HistoryRetentionAfter)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			ticker := time.NewTicker(Interval)
			go func() {
				defer close(done)
				defer ticker.Stop()
				runEvery(ctx, ticker.C, retention.run)
			}()
			return nil
		},
		OnStop: func(stopCtx context.Context) error {
			cancel()
			select {
			case <-done:
				return nil
			case <-stopCtx.Done():
				return fmt.Errorf("stop maintenance: %w", stopCtx.Err())
			}
		},
	})
}

// runEvery calls run at once, then again on each tick, until ctx ends. A run
// that fails is logged, and the next tick runs again from what the database
// holds.
func runEvery(ctx context.Context, ticks <-chan time.Time, run func(context.Context) error) {
	for {
		runCtx, cancel := context.WithTimeout(ctx, runTimeout)
		err := run(runCtx)
		cancel()
		switch {
		case err == nil || ctx.Err() != nil:
		case errors.Is(err, context.DeadlineExceeded):
			// The work done so far is committed; the next run continues it.
			slog.Warn("maintenance_run_timed_out", "timeout", runTimeout, "err", err)
		default:
			slog.Error("maintenance_run_failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}
