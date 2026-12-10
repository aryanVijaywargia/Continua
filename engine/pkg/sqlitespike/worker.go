package sqlitespike

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Waker fans one notification out to every subscribed loop (the in-process
// side of the plan's Waker interface).
type Waker struct {
	mu   sync.Mutex
	subs []chan struct{}
}

// Subscribe returns a channel that receives at most one pending notification.
func (w *Waker) Subscribe() <-chan struct{} {
	ch := make(chan struct{}, 1)
	w.mu.Lock()
	w.subs = append(w.subs, ch)
	w.mu.Unlock()
	return ch
}

// Notify wakes every subscriber.
func (w *Waker) Notify() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, ch := range w.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// WatchDataVersion polls PRAGMA data_version on one dedicated read connection
// and notifies when it changes, which happens when any other connection, in
// this process or another, commits. onChange (optional) gets the detect time.
func (w *Waker) WatchDataVersion(ctx context.Context, db *DB, every time.Duration, onChange func(time.Time)) error {
	conn, err := db.R.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var last int64
	if err := conn.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&last); err != nil {
		return db.Note(err)
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		var v int64
		if err := conn.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&v); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return db.Note(err)
		}
		if v != last {
			last = v
			if onChange != nil {
				onChange(time.Now())
			}
			w.Notify()
		}
	}
}

// Loops runs the workflow and activity loops of one worker until ctx ends.
// Each loop drains its queue, then sleeps until a wake or the fallback poll.
type Loops struct {
	Engine   *Engine
	WorkerID string
	Fallback time.Duration
	Logger   *slog.Logger
	// ActivityConcurrency is the number of activity loops.
	ActivityConcurrency int
}

// wait sleeps until a wake, the earliest lease expiry, or the fallback poll.
func (l *Loops) wait(ctx context.Context, wake <-chan struct{}, runs bool) bool {
	sleep := l.Fallback
	if at, ok, err := l.Engine.NextLeaseExpiry(ctx, runs); err == nil && ok {
		sleep = max(time.Millisecond, min(sleep, time.Until(at)+time.Millisecond))
	}
	timer := time.NewTimer(sleep)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
	case <-timer.C:
	}
	return true
}

// Run starts the loops and blocks until ctx ends. It returns the first
// unexpected error.
func (l *Loops) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, 1+l.ActivityConcurrency)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); errs <- l.workflowLoop(ctx) }()
	for range max(1, l.ActivityConcurrency) {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- l.activityLoop(ctx) }()
	}
	err := <-errs
	cancel()
	wg.Wait()
	return err
}

func (l *Loops) workflowLoop(ctx context.Context) error {
	wake := l.Engine.Waker.Subscribe()
	for {
		run, err := l.Engine.ClaimRun(ctx, l.WorkerID)
		switch {
		case err == nil:
			claimedAt := time.Now()
			if err := l.Engine.Activate(ctx, &run, claimedAt); err != nil && !errors.Is(err, ErrStaleClaim) {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
			continue
		case errors.Is(err, sql.ErrNoRows):
		case ctx.Err() != nil:
			return nil
		default:
			return err
		}
		if !l.wait(ctx, wake, true) {
			return nil
		}
	}
}

func (l *Loops) activityLoop(ctx context.Context) error {
	wake := l.Engine.Waker.Subscribe()
	for {
		task, err := l.Engine.ClaimActivity(ctx, l.WorkerID)
		switch {
		case err == nil:
			if err := l.Engine.RunActivity(ctx, &task, l.WorkerID); err != nil && !errors.Is(err, ErrStaleClaim) {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
			continue
		case errors.Is(err, sql.ErrNoRows):
		case ctx.Err() != nil:
			return nil
		default:
			return err
		}
		if !l.wait(ctx, wake, false) {
			return nil
		}
	}
}

// TimerLoop is the supervisor's timer service: it sleeps until the earliest
// pending timer of a waiting run is due (or a wake, or the fallback), then
// fires due timers. A wake only re-reads the next due time; it writes nothing.
func TimerLoop(ctx context.Context, e *Engine, fallback time.Duration) error {
	wake := e.Waker.Subscribe()
	for {
		due, ok, err := e.NextTimerDue(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if ok && !due.After(time.Now()) {
			if _, err := e.FireDueTimers(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
			continue
		}
		sleep := fallback
		if ok {
			sleep = min(fallback, time.Until(due))
		}
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}
