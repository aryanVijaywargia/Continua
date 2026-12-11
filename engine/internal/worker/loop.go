package worker

import (
	"context"
	"log/slog"
	"time"
)

// maxErrorBackoff caps the wait after consecutive failed polls, unless the poll
// interval itself is longer.
const maxErrorBackoff = 30 * time.Second

// IterationFunc runs one poll. claimed reports that the poll took queued work,
// so the loop polls again at once instead of waiting for the next interval.
type IterationFunc func(ctx context.Context, workerID string) (claimed bool, err error)

// Idle adapts a poll that never reports claimed work, so the loop always waits between polls.
func Idle(fn func(context.Context, string) error) IterationFunc {
	return func(ctx context.Context, workerID string) (bool, error) {
		return false, fn(ctx, workerID)
	}
}

// drain polls until fn claims nothing or ctx is done, and returns the error of that last
// poll. A poll that claimed work and then failed is logged and draining goes on: the work
// stays claimed until its lease expires and is retried then, so one failing run does not
// put the loop into error backoff and hold back the other ready work.
func drain(ctx context.Context, logger *slog.Logger, workerID string, fn IterationFunc) error {
	for {
		claimed, err := fn(ctx, workerID)
		if !claimed || ctx.Err() != nil {
			return err
		}
		if err != nil {
			logger.Error("worker iteration failed",
				"event", "worker_iteration_failed",
				"worker_id", workerID,
				"err", err,
			)
		}
	}
}

// RunLoop polls fn every pollInterval until ctx is done. Failed polls are
// handled as in RunLoopWithWake.
func RunLoop(ctx context.Context, logger *slog.Logger, pollInterval time.Duration, workerID string, fn IterationFunc) error {
	return RunLoopWithWake(ctx, logger, pollInterval, pollInterval, func() bool { return false }, nil, workerID, fn)
}

// RunLoopWithWake polls fn until ctx is done. Between polls it waits
// baseInterval, or fallbackInterval while healthy reports true, and a value on
// wake starts the next poll at once.
//
// A failed poll does not stop the loop. A poll that claimed work and then
// failed is logged and the drain goes on (see drain). A poll that failed
// without a claim, such as during a database outage, is logged and the loop
// waits an error backoff, which starts at baseInterval and doubles after each
// consecutive failure up to maxErrorBackoff. Wakes do not cut the backoff
// short. The loop returns nil once ctx is done.
func RunLoopWithWake(
	ctx context.Context,
	logger *slog.Logger,
	baseInterval time.Duration,
	fallbackInterval time.Duration,
	healthy func() bool,
	wake <-chan struct{},
	workerID string,
	fn IterationFunc,
) error {
	var errorBackoff time.Duration
	for {
		err := drain(ctx, logger, workerID, fn)
		if ctx.Err() != nil {
			return nil
		}

		interval := baseInterval
		if healthy() {
			interval = fallbackInterval
		}
		pollWake := wake
		if err != nil {
			errorBackoff = nextErrorBackoff(errorBackoff, baseInterval)
			interval = errorBackoff
			pollWake = nil
			logger.Error("worker poll failed",
				"event", "worker_poll_failed",
				"worker_id", workerID,
				"retry_in", errorBackoff,
				"err", err,
			)
		} else {
			errorBackoff = 0
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		case _, ok := <-pollWake:
			timer.Stop()
			if !ok {
				wake = nil
			}
		}
	}
}

// nextErrorBackoff returns the wait after a failed poll: base after the first
// failure, then double the previous wait, capped at maxErrorBackoff or base,
// whichever is longer.
func nextErrorBackoff(previous, base time.Duration) time.Duration {
	if previous == 0 {
		return base
	}
	return min(2*previous, max(base, maxErrorBackoff))
}
