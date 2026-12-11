package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

var discardLogger = slog.New(slog.DiscardHandler)

func TestRunLoopSuppressesIterationErrorAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	iterationErr := errors.New("write failed after cancellation")

	err := RunLoop(ctx, discardLogger, time.Hour, "test:fixed", func(context.Context, string) (bool, error) {
		cancel()
		return false, iterationErr
	})
	if err != nil {
		t.Fatalf("RunLoop() error = %v, want nil", err)
	}
}

func TestLoopsKeepPollingAfterIterationError(t *testing.T) {
	t.Parallel()
	loops := map[string]func(context.Context, IterationFunc) error{
		"RunLoop": func(ctx context.Context, fn IterationFunc) error {
			return RunLoop(ctx, discardLogger, time.Millisecond, "error-test", fn)
		},
		"RunLoopWithWake": func(ctx context.Context, fn IterationFunc) error {
			return RunLoopWithWake(ctx, discardLogger, time.Millisecond, time.Hour, func() bool { return true }, nil, "error-test", fn)
		},
	}
	for name, runLoop := range loops {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var polls atomic.Int64
			recovered := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- runLoop(ctx, func(context.Context, string) (bool, error) {
					switch polls.Add(1) {
					case 1, 2:
						return false, errors.New("database unavailable")
					case 3:
						close(recovered)
					}
					return false, nil
				})
			}()

			select {
			case <-recovered:
			case err := <-done:
				t.Fatalf("loop stopped after a failed poll with error = %v, want it to keep polling", err)
			case <-time.After(2 * time.Second):
				t.Fatalf("loop polled %d times within 2s, want a third poll after two failures", polls.Load())
			}
			cancel()
			assertLoopStopsNil(t, done)
		})
	}
}

func TestNextErrorBackoff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		previous time.Duration
		base     time.Duration
		want     time.Duration
	}{
		{name: "first failure waits the base interval", previous: 0, base: time.Second, want: time.Second},
		{name: "consecutive failures double the wait", previous: 4 * time.Second, base: time.Second, want: 8 * time.Second},
		{name: "the wait is capped", previous: 20 * time.Second, base: time.Second, want: maxErrorBackoff},
		{name: "a poll interval above the cap is kept", previous: time.Minute, base: time.Minute, want: time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := nextErrorBackoff(tt.previous, tt.base); got != tt.want {
				t.Fatalf("nextErrorBackoff(%s, %s) = %s, want %s", tt.previous, tt.base, got, tt.want)
			}
		})
	}
}

func TestRunLoopUsesStableWorkerID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	const workerID = "test:fixed"
	iterations := 0

	err := RunLoop(ctx, discardLogger, time.Millisecond, workerID, func(_ context.Context, got string) (bool, error) {
		iterations++
		if got != workerID {
			t.Fatalf("iteration worker ID = %q, want %q", got, workerID)
		}
		if iterations == 2 {
			cancel()
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("RunLoop() error = %v, want nil", err)
	}
}

var drainLoops = map[string]func(context.Context, IterationFunc) error{
	"RunLoop": func(ctx context.Context, fn IterationFunc) error {
		return RunLoop(ctx, discardLogger, time.Hour, "drain-test", fn)
	},
	"RunLoopWithWake": func(ctx context.Context, fn IterationFunc) error {
		return RunLoopWithWake(ctx, discardLogger, time.Hour, time.Hour, func() bool { return true }, nil, "drain-test", fn)
	},
}

func TestLoopsDrainClaimedWorkBeforeWaiting(t *testing.T) {
	t.Parallel()
	for name, runLoop := range drainLoops {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			backlog := 100
			idle := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- runLoop(ctx, func(context.Context, string) (bool, error) {
					if backlog == 0 {
						close(idle)
						return false, nil
					}
					backlog--
					return true, nil
				})
			}()

			select {
			case <-idle:
			case <-time.After(2 * time.Second):
				t.Fatal("loop did not drain a 100-item backlog within 2s")
			}
			cancel()
			assertLoopStopsNil(t, done)
		})
	}
}

func TestLoopsStopDrainingAfterCancellation(t *testing.T) {
	t.Parallel()
	for name, runLoop := range drainLoops {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			claims := 0
			done := make(chan error, 1)
			go func() {
				done <- runLoop(ctx, func(context.Context, string) (bool, error) {
					claims++
					if claims == 3 {
						cancel()
					}
					return true, nil
				})
			}()
			assertLoopStopsNil(t, done)
			if claims != 3 {
				t.Fatalf("claims = %d, want 3: the loop must not claim after cancellation", claims)
			}
		})
	}
}

// A run whose activation fails stays claimed until its lease expires, so the loop must go
// on to the other ready work instead of backing off (E5). Only a poll that claimed
// nothing and failed backs off.
func TestLoopsKeepDrainingAfterClaimedWorkFails(t *testing.T) {
	t.Parallel()
	for name, runLoop := range drainLoops {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var polls atomic.Int64
			idle := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- runLoop(ctx, func(context.Context, string) (bool, error) {
					switch polls.Add(1) {
					case 1:
						return true, errors.New("activation failed")
					case 2:
						return true, nil
					case 3:
						close(idle)
					}
					return false, nil
				})
			}()

			select {
			case <-idle:
			case <-time.After(2 * time.Second):
				t.Fatalf("loop polled %d times within 2s, want the healthy work after a failed activation without a backoff", polls.Load())
			}
			cancel()
			assertLoopStopsNil(t, done)
		})
	}
}
