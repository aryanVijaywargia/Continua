// Package supervisor runs the engine v2 journal in one server process (#460): it starts
// the engine on the first request that needs it, makes one process its owner, and tracks
// which executors are alive.
//
// Lazy start. New runs nothing and queries nothing. The first engine write or executor
// attachment starts the engine (Start). A read starts nothing and creates no table. No
// scan at boot looks for open runs: a step that a crash left running stays running until
// an engine request starts the engine again.
//
// One owner. Start takes a file lock next to the SQLite file and keeps it until Close.
// While another process holds it, every engine write of this one fails with
// ErrOwnedElsewhere, and its reads work. The OS drops the lock when its holder dies, also
// by kill -9, so the next engine request of any process takes the engine over.
//
// Liveness. An executor (an MCP shim, a CLI undo run, an SDK process) holds an attachment
// for its whole life. When its last attachment drops, its running write steps become
// in_doubt. For the start grace after Start nothing becomes in_doubt, because the
// executors of the last owner need time to attach again; when it ends, the running write
// steps of every executor without an attachment become in_doubt. Steps without an
// executor ran in the last owner itself, which is gone, so Start marks them at once.
//
// A step must begin only for an executor that is live in the same transaction: after the
// grace, only the end of an attachment marks steps. If the attachment ends while that
// transaction is open, the marking waits for it and finds the step.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// ownerLockKey names the owner lock for sqlite.Store.TryLock.
const ownerLockKey = int64(62026121601)

// markRetryInterval is how long the supervisor waits after a marking transaction failed,
// for example because another program holds the file's write lock.
const markRetryInterval = time.Second

// ErrOwnedElsewhere reports an engine write in a process that does not own the engine.
var ErrOwnedElsewhere = errors.New("another continua process owns the engine of this home")

// ErrStopping reports a start of the engine, or a wait on it, in a server that stops.
var ErrStopping = errors.New("the server is stopping")

// Liveness is whether an executor is alive, as far as the owner of the engine knows.
type Liveness int

const (
	// LivenessUnknown is an executor with no attachment during the start grace, or one
	// whose last attachment just dropped and whose steps are not marked yet.
	LivenessUnknown Liveness = iota
	// LivenessLive is an executor that holds an attachment.
	LivenessLive
	// LivenessGone is an executor with no attachment after the start grace. Its write
	// steps that were running are in_doubt.
	LivenessGone
)

// Supervisor runs the journal on one SQLite store.
type Supervisor struct {
	db      *sqlite.Store
	journal *journal.Store
	grace   time.Duration

	// stopping ends when Stop runs.
	stopping context.Context
	stop     context.CancelFunc
	// background is the goroutine that ends the start grace.
	background sync.WaitGroup

	// startMu orders Start, Close and the migration before a read. unlock releases the
	// owner lock; it is nil while this process does not own the engine.
	startMu sync.Mutex
	unlock  func()

	// mu guards the fields below. No database call runs under it.
	mu sync.Mutex
	// graceOver is true from the end of the start grace on: a drop then marks its steps
	// itself. settled is true once the steps of the grace are marked too.
	graceOver, settled bool
	// attached counts the attachments of each executor that has one, and marking the
	// drops of each executor whose steps are not marked yet.
	attached, marking map[string]int
	// changed is closed, and replaced, when the liveness of an executor may have changed.
	changed chan struct{}
}

// New returns the supervisor of the journal in db. It starts nothing. grace is the start
// grace. Close releases the engine.
func New(db *sqlite.Store, grace time.Duration) *Supervisor {
	s := &Supervisor{
		db:       db,
		journal:  journal.New(db),
		grace:    grace,
		attached: make(map[string]int),
		marking:  make(map[string]int),
		changed:  make(chan struct{}),
	}
	s.stopping, s.stop = context.WithCancel(context.Background())
	return s
}

// Start makes this process the owner of the engine and starts the engine, once: later
// calls do nothing. It fails with ErrOwnedElsewhere while another process owns the
// engine, and a later call tries again.
func (s *Supervisor) Start(ctx context.Context) error {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.unlock != nil {
		return nil
	}
	if s.stopping.Err() != nil {
		return ErrStopping
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	var marked int64
	if err := s.journal.WithTx(ctx, func(tx *journal.Tx) (err error) {
		marked, err = tx.MarkInDoubt(ctx, nil)
		return err
	}); err != nil {
		unlock()
		return fmt.Errorf("start the engine: %w", err)
	}
	s.unlock = unlock
	s.background.Go(s.endGrace)
	slog.Info("engine_started", "start_grace", s.grace, "steps_in_doubt", marked)
	return nil
}

// lock takes the owner lock, without waiting for another holder.
func (s *Supervisor) lock(ctx context.Context) (unlock func(), err error) {
	unlock, ok, err := s.db.TryLock(ctx, ownerLockKey)
	if err != nil {
		return nil, fmt.Errorf("take the engine's owner lock: %w", err)
	}
	if !ok {
		return nil, ErrOwnedElsewhere
	}
	return unlock, nil
}

// WithTx runs fn in one write transaction of the journal. It starts the engine first, so
// only the owner writes.
func (s *Supervisor) WithTx(ctx context.Context, fn func(*journal.Tx) error) error {
	if err := s.Start(ctx); err != nil {
		return err
	}
	return s.journal.WithTx(ctx, fn)
}

// Journal returns the journal to read from; writes go through WithTx. It does not start
// the engine. When an older continua left the engine tables, it migrates them first, so a
// read after an upgrade works. It owns the engine for that moment: while another process
// is the owner, it fails with both ErrSchemaOutdated and ErrOwnedElsewhere.
func (s *Supervisor) Journal(ctx context.Context) (*journal.Store, error) {
	outdated := s.journal.CheckSchema(ctx)
	if outdated == nil {
		return s.journal, nil
	}
	if !errors.Is(outdated, journal.ErrSchemaOutdated) {
		return nil, outdated
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.unlock == nil {
		unlock, err := s.lock(ctx)
		if err != nil {
			return nil, fmt.Errorf("%w, and this process cannot migrate them: %w", outdated, err)
		}
		defer unlock()
	}
	if err := s.journal.Migrate(ctx); err != nil {
		return nil, err
	}
	return s.journal, nil
}

// Attach records that a registered executor is alive, until the caller calls detach. It
// starts the engine, and fails with journal.ErrNotFound for an executor that is not
// registered.
//
// When detach ends the executor's last attachment, it marks the executor's running write
// steps in_doubt before it returns, however long the database takes. It marks nothing
// during the start grace, whose end looks at every executor, and nothing once the server
// stops: the executor is alive then, and attaches to the next owner.
func (s *Supervisor) Attach(ctx context.Context, executorID string) (detach func(), err error) {
	if err := s.Start(ctx); err != nil {
		return nil, err
	}
	if _, err := s.journal.Executor(ctx, executorID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attached[executorID]++
	s.broadcast()
	return sync.OnceFunc(func() { s.detach(executorID) }), nil
}

func (s *Supervisor) detach(executorID string) {
	s.mu.Lock()
	decrement(s.attached, executorID)
	mark := s.attached[executorID] == 0 && s.graceOver
	if mark {
		s.marking[executorID]++
	}
	s.broadcast()
	s.mu.Unlock()
	if !mark || !s.markInDoubt(executorID) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	decrement(s.marking, executorID)
	s.broadcast()
}

// endGrace waits for the end of the start grace and then marks the steps of the executors
// that did not attach.
func (s *Supervisor) endGrace() {
	select {
	case <-time.After(s.grace):
	case <-s.stopping.Done():
		return
	}
	// From here on a drop marks its own steps: the transaction below may have looked at
	// its executor before the drop.
	s.mu.Lock()
	s.graceOver = true
	s.mu.Unlock()
	if !s.markInDoubt("") {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settled = true
	s.broadcast()
}

// markInDoubt marks the running write steps of executorID, or with "" those of every
// executor, in_doubt in one transaction, except while the executor holds an attachment.
// This is where a step loses its executor; the gate on such a step is #591.
//
// It tries until the transaction commits, so that no step of a gone executor stays
// running. It returns false when the server stops first: the next owner marks the steps.
func (s *Supervisor) markInDoubt(executorID string) bool {
	for {
		marked := make(map[string]int64)
		err := s.journal.WithTx(s.stopping, func(tx *journal.Tx) error {
			executors := []string{executorID}
			if executorID == "" {
				var err error
				if executors, err = tx.RunningExecutors(s.stopping); err != nil {
					return err
				}
			}
			for _, id := range executors {
				// An executor that attached again can have begun new steps.
				if s.Liveness(id) == LivenessLive {
					continue
				}
				steps, err := tx.MarkInDoubt(s.stopping, &id)
				if err != nil {
					return err
				}
				marked[id] = steps
			}
			return nil
		})
		if err == nil {
			for id, steps := range marked {
				if steps > 0 {
					slog.Warn("engine_steps_in_doubt", "executor_id", id, "steps", steps)
				}
			}
			return true
		}
		if s.stopping.Err() == nil {
			slog.Error("engine_mark_in_doubt_failed", "executor_id", executorID, "err", err)
		}
		select {
		case <-time.After(markRetryInterval):
		case <-s.stopping.Done():
			return false
		}
	}
}

// Liveness returns what this process knows about the executor now. It is always unknown
// in a process that does not own the engine.
func (s *Supervisor) Liveness(executorID string) Liveness {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveness(executorID)
}

func (s *Supervisor) liveness(executorID string) Liveness {
	switch {
	case s.attached[executorID] > 0:
		return LivenessLive
	case !s.settled || s.marking[executorID] > 0:
		return LivenessUnknown
	default:
		return LivenessGone
	}
}

// AwaitLiveness starts the engine and waits until it knows whether the executor is live
// or gone: at most the start grace, unless the database refuses writes. Do not call it
// inside WithTx: the marking that it waits for needs the write connection. A transaction
// that depends on the answer checks Liveness again.
func (s *Supervisor) AwaitLiveness(ctx context.Context, executorID string) (Liveness, error) {
	if err := s.Start(ctx); err != nil {
		return LivenessUnknown, err
	}
	for {
		s.mu.Lock()
		liveness, changed := s.liveness(executorID), s.changed
		s.mu.Unlock()
		if liveness != LivenessUnknown {
			return liveness, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return LivenessUnknown, ctx.Err()
		case <-s.stopping.Done():
			return LivenessUnknown, ErrStopping
		}
	}
}

// Stopping is closed once Stop runs. A request that the server holds open, such as an
// attachment, ends then.
func (s *Supervisor) Stopping() <-chan struct{} {
	return s.stopping.Done()
}

// Stop ends the requests that wait on the supervisor, so that they do not hold up a
// graceful stop of the HTTP server. From here on no step becomes in_doubt. Requests that
// write can still finish.
func (s *Supervisor) Stop() {
	s.stop()
}

// Close stops the supervisor and gives the engine up. Call it after the last request
// ended and before the store closes.
func (s *Supervisor) Close() {
	s.Stop()
	s.startMu.Lock()
	defer s.startMu.Unlock()
	s.background.Wait()
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
}

// broadcast wakes every AwaitLiveness. The caller holds mu.
func (s *Supervisor) broadcast() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func decrement(counts map[string]int, executorID string) {
	counts[executorID]--
	if counts[executorID] == 0 {
		delete(counts, executorID)
	}
}
