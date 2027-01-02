package calls

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// One SDK executor holds a run at a time. The code of an SDK program is the agent: two passes of
// it that live at the same time would both run every write, and no order of their calls is right.
// (Shims share a run by design: the sessions of one agent, and agents that work side by side.)
//
// Registering takes the run (takeRun), and is refused until the executor before is gone. So the
// holder is the SDK executor of the run that registered last, and it stays the holder until the
// next one takes the run. Each begin and claim checks that its executor still holds the run
// (holdsRun): a pass that lost its attachment, and with it the run, runs nothing any more, also
// when it attaches again.
var (
	// ErrRunBusy reports a run that a live SDK executor holds, or one that can still attach
	// again.
	ErrRunBusy = errors.New("another process works on the run")
	// ErrRunTaken reports an SDK executor whose run a later one took.
	ErrRunTaken = errors.New("a later process took the run over")
	// ErrOtherProgram reports an SDK executor with another name or key than the one before it.
	ErrOtherProgram = errors.New("the run belongs to another name or key")
)

// takeRun makes the SDK executor e the holder of its run, once e is registered.
func takeRun(ctx context.Context, tx *journal.Tx, engine *supervisor.Supervisor, e *journal.Executor) error {
	holder, err := tx.RunHolder(ctx, *e.RunID)
	if errors.Is(err, journal.ErrNotFound) {
		return nil
	}
	if err != nil || holder.ID == e.ID {
		return err
	}
	if was, is := program(&holder), program(e); was != is {
		return fmt.Errorf("run %s is of %q with key %q, and not of %q with key %q: %w",
			e.RunID, was.Name, was.Key, is.Name, is.Key, ErrOtherProgram)
	}
	switch registered, err := tx.Executor(ctx, e.ID); {
	case err == nil && equal(registered.RunID, e.RunID):
		return fmt.Errorf("run %s: %w", e.RunID, ErrRunTaken)
	case err != nil && !errors.Is(err, journal.ErrNotFound):
		return err
	}
	if engine.Liveness(holder.ID) != supervisor.LivenessGone {
		return fmt.Errorf("run %s: %w", e.RunID, ErrRunBusy)
	}
	e.RegisteredAt = tx.Now()
	if !e.RegisteredAt.After(holder.RegisteredAt) { // one transaction, or a clock that went back
		e.RegisteredAt = holder.RegisteredAt.Add(time.Microsecond)
	}
	return nil
}

// program is what an SDK executor runs: the name and key of continua.run.
func program(e *journal.Executor) journal.ClientInfo {
	if e.ClientInfo == nil {
		return journal.ClientInfo{}
	}
	return journal.ClientInfo{Name: e.ClientInfo.Name, Key: e.ClientInfo.Key}
}

// holdsRun fails for an SDK executor that does not hold the run.
func holdsRun(ctx context.Context, tx *journal.Tx, runID uuid.UUID, executorID string) error {
	executor, err := tx.Executor(ctx, executorID)
	if err != nil || executor.Kind != journal.ExecutorKindSDK {
		return err
	}
	holder, err := tx.RunHolder(ctx, runID)
	if err == nil && holder.ID != executorID {
		err = fmt.Errorf("run %s: %w", runID, ErrRunTaken)
	}
	if errors.Is(err, journal.ErrNotFound) {
		return nil // no SDK executor registered with the run
	}
	return err
}

// notAttached is the error for a call of an executor without an attachment. An SDK executor that
// lost its run does not get one again.
func notAttached(ctx context.Context, tx *journal.Tx, executorID string) error {
	executor, err := tx.Executor(ctx, executorID)
	if err == nil && executor.RunID != nil {
		err = holdsRun(ctx, tx, *executor.RunID, executorID)
	}
	if err != nil && !errors.Is(err, journal.ErrNotFound) {
		return err
	}
	return fmt.Errorf("executor %q: %w", executorID, ErrNotAttached)
}
