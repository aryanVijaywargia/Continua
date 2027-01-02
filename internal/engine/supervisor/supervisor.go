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
// by kill -9, so the next engine request of any process takes the engine over. Start then
// reads the version of the engine tables again: an older continua does not write to tables
// that a newer owner migrated. The lock is on the open lock file, so nobody may delete
// that file while a server runs: the next process would lock a new one and own the engine
// too.
//
// Liveness. An executor (an MCP shim, a CLI undo run, an SDK process) holds an attachment
// for its whole life. When its last attachment drops, its running write steps become
// in_doubt. For the start grace after Start nothing becomes in_doubt, because the
// executors of the last owner need time to attach again; when it ends, the running write
// steps of every executor without an attachment become in_doubt. Steps without an
// executor ran in the last owner itself, which is gone, so Start marks them at once. An
// executor id belongs to one process: a new process that took the id of a dead one would
// keep the steps of the dead one running.
//
// A step must become running, by a begin or by a claim, only for an executor that is live
// in the same transaction: after the grace, only the end of an attachment marks steps. If
// the attachment ends while that transaction is open, the marking waits for it and finds
// the step.
//
// Undo (#603). An executor that asks for compensations (Polls) can run the undo of a call. When it
// is lost while it runs one, the compensation waits for the next executor, or opens a gate
// (journal.Tx.LoseCompensation).
//
// Payload retention. A payload row stays when the runs that used it go, so the owner
// deletes each one that no run, step or gate references: when the engine starts, and then
// every 24 hours (#684). A server that never starts the engine deletes nothing.
//
// Gate expiry. A read computes whether a gate expired, and needs no write for it. The span of the
// gate needs one (#599), so the owner records each expiry when it is due, and those of the time
// without an owner when the engine starts. Without a pending gate it does nothing.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// The keys of the supervisor's locks on the SQLite file (sqlite.Store.Lock). They are the
// same in every version of continua, because two versions can run on one file.
const (
	// ownerLockKey is the lock that the owner of the engine holds until it stops.
	ownerLockKey = int64(62026121601)
	// turnLockKey is the lock that a process holds while it tries to become the owner, or
	// owns the engine only to migrate its tables before a read. Who holds it and cannot
	// take the owner lock knows that another process owns the engine for longer.
	turnLockKey = int64(62026121602)
)

// markRetryInterval is how long the supervisor waits after a marking transaction failed,
// for example because another program holds the file's write lock.
const markRetryInterval = time.Second

// payloadRetentionInterval is how often the owner of the engine deletes the payloads that
// no row references.
const payloadRetentionInterval = 24 * time.Hour

// maxExpiryWait is the longest wait for the next expiry of a gate while one is pending. A timer
// stops while the computer sleeps, and a gate expires by the clock.
const maxExpiryWait = 10 * time.Minute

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

	// starting holds one value while Start, Close or the migration before a read runs: a
	// mutex whose wait ends with the request. It guards unlock, which releases the owner
	// lock and is nil while this process does not own the engine, and startErr.
	starting chan struct{}
	unlock   func()
	// failedStarts counts the starts that failed, and startErr is the error of the last.
	failedStarts atomic.Uint64
	startErr     error

	// mu guards the fields below. No database call runs under it.
	mu sync.Mutex
	// graceOver is true from the end of the start grace on: a drop then marks its steps
	// itself. settled is true once the steps of the grace are marked too.
	graceOver, settled bool
	// attached counts the attachments of each executor that has one, and marking the
	// drops of each executor whose steps are not marked yet.
	attached, marking map[string]int
	// groups has the capture group of each executor with an attachment and a group.
	groups map[string]string
	// changed is closed, and replaced, when the liveness of an executor may have changed.
	changed chan struct{}
	// polling has the executors with an attachment that asked for a compensation.
	polling map[string]bool
	// gates is closed, and replaced, when a transaction that opened or changed a gate commits,
	// and undo when one changed the undo of a run.
	gates, undo chan struct{}
	// upstreamKey seals the hashes of the upstreams (SealUpstream). It is set once the engine
	// started.
	upstreamKey []byte
}

// New returns the supervisor of the journal in db. It starts nothing. grace is the start
// grace. Close releases the engine.
func New(db *sqlite.Store, grace time.Duration) *Supervisor {
	s := &Supervisor{
		db:       db,
		journal:  journal.New(db),
		grace:    grace,
		starting: make(chan struct{}, 1),
		attached: make(map[string]int),
		marking:  make(map[string]int),
		groups:   make(map[string]string),
		changed:  make(chan struct{}),
		polling:  make(map[string]bool),
		gates:    make(chan struct{}),
		undo:     make(chan struct{}),
	}
	s.stopping, s.stop = context.WithCancel(context.Background())
	s.journal.SetConnected(s.connected)
	return s
}

// connected returns the executors with an attachment, for the status of the open runs. Before the end of
// the start grace the agents are still coming back, and a process that is not the owner has none.
func (s *Supervisor) connected() (executorIDs []string, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Collect(maps.Keys(s.attached)), s.settled
}

// Start makes this process the owner of the engine and starts the engine, once: later
// calls do nothing. It fails with ErrOwnedElsewhere while another process owns the
// engine, and a later call tries again. It fails with journal.ErrSchemaTooNew on engine
// tables that a newer continua migrated.
//
// The calls that wait while one call starts the engine fail with it when it fails, at
// once: while another program locks the file, each waiting request would otherwise wait
// for the lock in turn (#688). A start that its caller's context ended answers only that
// caller. A wait ends when Stop runs, with ErrStopping.
func (s *Supervisor) Start(ctx context.Context) error {
	return s.untilStop(ctx, s.start)
}

func (s *Supervisor) start(ctx context.Context) (err error) {
	failed := s.failedStarts.Load()
	if err := s.lockStarting(ctx); err != nil {
		return err
	}
	defer s.unlockStarting()
	switch {
	case s.unlock != nil:
		return nil
	case s.stopping.Err() != nil:
		return ErrStopping
	case s.failedStarts.Load() != failed:
		return s.startErr
	}
	defer func() {
		if err != nil && ctx.Err() == nil {
			s.startErr = err
			s.failedStarts.Add(1)
		}
	}()
	endTurn, err := s.db.Lock(ctx, turnLockKey)
	if err != nil {
		return fmt.Errorf("wait to own the engine: %w", err)
	}
	defer endTurn()
	unlock, err := s.own(ctx)
	if err != nil {
		return err
	}
	marked, err := s.prepare(ctx)
	if err != nil {
		unlock()
		return fmt.Errorf("start the engine: %w", err)
	}
	s.unlock = unlock
	s.background.Go(s.endGrace)
	s.background.Go(s.deletePayloads)
	s.background.Go(s.expireGates)
	slog.Info("engine_started", "start_grace", s.grace, "steps_in_doubt", marked)
	return nil
}

// prepare migrates the engine tables, seals the upstream hashes that an older continua stored, and
// marks the steps without an executor in_doubt.
func (s *Supervisor) prepare(ctx context.Context) (marked int64, err error) {
	if err := s.journal.Migrate(ctx); err != nil {
		return 0, err
	}
	if s.upstreamKey, err = readUpstreamKey(s.db); err != nil {
		return 0, err
	}
	if err := s.journal.SealUpstreams(ctx, s.seal); err != nil {
		return 0, err
	}
	err = s.journal.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) (err error) {
		marked, err = tx.MarkInDoubt(ctx, nil)
		return err
	})
	return marked, err
}

// own takes the owner lock. The caller holds the turn lock.
func (s *Supervisor) own(ctx context.Context) (unlock func(), err error) {
	unlock, ok, err := s.db.TryLock(ctx, ownerLockKey)
	if err != nil {
		return nil, fmt.Errorf("take the engine's owner lock: %w", err)
	}
	if !ok {
		return nil, ErrOwnedElsewhere
	}
	return unlock, nil
}

// untilStop runs fn with ctx, which then also ends when Stop runs: a start or a migration
// that waits for another process must not hold up the stop of the server (#688). fn then
// fails with ErrStopping. A wait for SQLite's write lock ends only after busy_timeout.
func (s *Supervisor) untilStop(ctx context.Context, fn func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.stopping, cancel)()
	err := fn(ctx)
	if err != nil && s.stopping.Err() != nil && !errors.Is(err, ErrStopping) {
		return fmt.Errorf("%w: %w", ErrStopping, err)
	}
	return err
}

func (s *Supervisor) lockStarting(ctx context.Context) error {
	select {
	case s.starting <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for the engine to start: %w", ctx.Err())
	}
}

func (s *Supervisor) unlockStarting() {
	<-s.starting
}

// WithTx runs fn in a write transaction of the journal (journal.Store.WithTx). It starts
// the engine first, so only the owner writes. When fn opened or changed a gate, or changed an
// undo, it closes the channel of GateChanges or UndoChanges once the change commits.
func (s *Supervisor) WithTx(ctx context.Context, fn func(context.Context, *journal.Tx) error) error {
	if err := s.Start(ctx); err != nil {
		return err
	}
	return s.commit(ctx, fn)
}

// commit is WithTx on an engine that started.
func (s *Supervisor) commit(ctx context.Context, fn func(context.Context, *journal.Tx) error) error {
	var changedGates, changedUndo bool
	err := s.journal.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		err := fn(ctx, tx)
		changedGates, changedUndo = tx.ChangedGates(), tx.ChangedUndo()
		return err
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if changedGates {
		close(s.gates)
		s.gates = make(chan struct{})
	}
	if changedUndo {
		close(s.undo)
		s.undo = make(chan struct{})
	}
	return nil
}

// GateChanges returns a channel that is closed when the next write transaction that opens or
// changes a gate commits. A caller that waits for a gate takes the channel before it reads
// the gate, so that it misses no change.
func (s *Supervisor) GateChanges() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gates
}

// UndoChanges returns a channel that is closed when the next write transaction that changes the
// undo of a run commits. A caller that waits for a compensation takes the channel before it looks
// for one, so that it misses no change.
func (s *Supervisor) UndoChanges() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.undo
}

// Journal returns the journal to read from; writes go through WithTx. It does not start
// the engine. When an older continua left the engine tables, it migrates them first, so a
// read after an upgrade works. It owns the engine for that moment: while another process
// is the owner, it fails with both ErrSchemaOutdated and ErrOwnedElsewhere.
func (s *Supervisor) Journal(ctx context.Context) (*journal.Store, error) {
	err := s.journal.CheckSchema(ctx)
	if errors.Is(err, journal.ErrSchemaOutdated) {
		err = s.untilStop(ctx, s.migrate)
	}
	if err != nil {
		return nil, err
	}
	return s.journal, nil
}

// migrate migrates the engine tables of an older continua before a read.
func (s *Supervisor) migrate(ctx context.Context) error {
	if err := s.lockStarting(ctx); err != nil {
		return err
	}
	defer s.unlockStarting()
	if s.unlock != nil {
		return s.journal.Migrate(ctx)
	}
	endTurn, err := s.db.Lock(ctx, turnLockKey)
	if err != nil {
		return fmt.Errorf("wait to migrate the engine tables: %w", err)
	}
	defer endTurn()
	// The process that had the turn before this one can have migrated them.
	outdated := s.journal.CheckSchema(ctx)
	if !errors.Is(outdated, journal.ErrSchemaOutdated) {
		return outdated
	}
	unlock, err := s.own(ctx)
	if err != nil {
		return fmt.Errorf("%w, and this process cannot migrate them: %w", outdated, err)
	}
	defer unlock()
	return s.journal.Migrate(ctx)
}

// Attach records that a registered executor is alive, until the caller calls detach. It
// starts the engine. For an executor that is not registered it fails with
// journal.ErrNotFound and starts nothing.
//
// When detach ends the executor's last attachment, it marks the executor's running write
// steps in_doubt before it returns, however long the database takes. It marks nothing
// during the start grace, whose end looks at every executor, and nothing once the server
// stops: the executor is alive then, and attaches to the next owner.
func (s *Supervisor) Attach(ctx context.Context, executorID string) (detach func(), err error) {
	reads, err := s.Journal(ctx)
	if err != nil {
		return nil, err
	}
	executor, err := reads.Executor(ctx, executorID)
	if err != nil {
		return nil, err
	}
	if err := s.Start(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attached[executorID]++
	if executor.CaptureGroup != nil {
		s.groups[executorID] = *executor.CaptureGroup
	}
	s.broadcast()
	return sync.OnceFunc(func() { s.detach(executorID) }), nil
}

func (s *Supervisor) detach(executorID string) {
	s.mu.Lock()
	decrement(s.attached, executorID)
	if s.attached[executorID] == 0 {
		delete(s.groups, executorID)
		delete(s.polling, executorID)
	}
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

// deletePayloads deletes the payloads that no row references, when the engine starts and
// then every payloadRetentionInterval, until the server stops. Only the owner writes the
// journal, so only the owner deletes them.
func (s *Supervisor) deletePayloads() {
	for {
		deleted, err := s.journal.DeleteUnreferencedPayloads(s.stopping)
		if err != nil && s.stopping.Err() == nil {
			slog.Error("engine_payload_retention_failed", "deleted", deleted, "err", err)
		} else if deleted > 0 {
			slog.Info("engine_payloads_deleted", "deleted", deleted)
		}
		select {
		case <-time.After(payloadRetentionInterval):
		case <-s.stopping.Done():
			return
		}
	}
}

// expireGates records the expiry of each pending gate when it is due, until the server stops. An
// expiry wakes nobody else: a caller that waits for a gate has a timer for it (gates.Wait).
func (s *Supervisor) expireGates() {
	for {
		changes := s.GateChanges()
		next, err := s.expireDueGates()
		var due <-chan time.Time // never, without a pending gate
		switch {
		case err != nil:
			if s.stopping.Err() == nil {
				slog.Error("engine_gate_expiry_failed", "err", err)
			}
			due = time.After(markRetryInterval)
		case next != nil:
			due = time.After(min(time.Until(*next), maxExpiryWait))
		}
		select {
		case <-due:
		case <-changes:
		case <-s.stopping.Done():
			return
		}
	}
}

// expireDueGates records expiries that are due, in one short transaction, and returns when the next
// one is: a time in the past while more are due.
func (s *Supervisor) expireDueGates() (next *time.Time, err error) {
	next, err = s.journal.NextGateExpiry(s.stopping)
	if err != nil || next == nil || next.After(time.Now()) {
		return next, err
	}
	err = s.journal.WithTx(s.stopping, func(ctx context.Context, tx *journal.Tx) error {
		return tx.ExpireGates(ctx)
	})
	if err != nil {
		return nil, err
	}
	return s.journal.NextGateExpiry(s.stopping)
}

// markInDoubt marks the running write steps of executorID, or with "" those of every
// executor, in_doubt in one transaction, except while the executor holds an attachment. It also
// ends its running reads in the runs that ended (EndLostReads), and gives its compensations back or
// asks the user about them (LoseCompensations).
// This is where a step loses its executor; the gate on such a step is #591.
//
// It tries until the transaction commits, so that no step of a gone executor stays
// running. It returns false when the server stops first: the next owner marks the steps.
func (s *Supervisor) markInDoubt(executorID string) bool {
	for {
		marked := make(map[string]int64)
		err := s.commit(s.stopping, func(ctx context.Context, tx *journal.Tx) error {
			executors := []string{executorID}
			if executorID == "" {
				var err error
				if executors, err = tx.RunningExecutors(ctx); err != nil {
					return err
				}
			}
			for _, id := range executors {
				// An executor that attached again can have begun new steps.
				if s.Liveness(id) == LivenessLive {
					continue
				}
				steps, err := tx.MarkInDoubt(ctx, &id)
				if err != nil {
					return err
				}
				marked[id] = steps
				if err := tx.EndLostReads(ctx, id); err != nil {
					return err
				}
				if err := tx.LoseCompensations(ctx, id); err != nil {
					return err
				}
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

// Lost reports whether the executor holds no attachment after the start grace. It says so
// before Liveness does, which is unknown until the steps of the executor are marked: a
// transaction that ends a run between the two must end the reads itself, because the marking
// found the run open.
func (s *Supervisor) Lost(executorID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.graceOver && s.attached[executorID] == 0
}

// LiveInGroup returns the executors of the capture group that hold an attachment.
func (s *Supervisor) LiveInGroup(group string) (executorIDs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, g := range s.groups {
		if g == group {
			executorIDs = append(executorIDs, id)
		}
	}
	return executorIDs
}

// Polls records that the executor asks for compensations, until its last attachment drops. It
// returns false for one that holds no attachment.
func (s *Supervisor) Polls(executorID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attached[executorID] == 0 {
		return false
	}
	s.polling[executorID] = true
	return true
}

// Compensators returns the executors that can run a compensation now, in no order: those that
// hold an attachment and asked for one. A shim of an older continua never asks.
func (s *Supervisor) Compensators() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Collect(maps.Keys(s.polling))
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

// AwaitDetach waits until one of the executors holds no attachment, and at most until this
// time: it reports which came first. Do not call it inside WithTx.
func (s *Supervisor) AwaitDetach(ctx context.Context, executorIDs []string, until time.Time) (detached bool, err error) {
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	for {
		s.mu.Lock()
		detached = slices.ContainsFunc(executorIDs, func(id string) bool { return s.attached[id] == 0 })
		changed := s.changed
		s.mu.Unlock()
		if detached {
			return true, nil
		}
		select {
		case <-changed:
		case <-timer.C:
			return false, nil
		case <-ctx.Done():
			return false, ctx.Err()
		case <-s.stopping.Done():
			return false, ErrStopping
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
	s.starting <- struct{}{}
	defer s.unlockStarting()
	s.background.Wait()
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
}

// broadcast wakes every AwaitLiveness and AwaitDetach. The caller holds mu.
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
