package calls

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// A call that waits as an MCP task (#598). Its agent does not wait for the answer: it has a handle,
// and asks for the state of the call when it likes. Each time, a shim claims the call with its pass
// (Claimant.PassID). So the journal is the state of the task, and the handle is good after a restart
// of the server, and in another shim than the one that made the call.
//
// An approval still runs nothing by itself. The shim that asks for an approved call gets it, in the
// transaction that uses the approval up, and is then the executor of the step. A task that nobody
// asks for runs nothing, and leaves its gate to the next equal call, as each caller that is gone does.
var (
	// ErrCallRunning reports a claim of a call that another executor claimed, and that has no
	// outcome yet.
	ErrCallRunning = errors.New("another executor runs this call")
)

// The reasons to deny a call that will never run, and that nobody decided about.
const (
	// GaveUp is for a step that its caller abandoned, or whose task was cancelled.
	GaveUp = "The caller gave this call up before it ran."
	// TakenOver is for a superseded step.
	TakenOver = "A later call took over the approval of this one."
	// ClaimLost is for a call of a task whose executor claimed it before, and was away since. The
	// executor knows whether it got that answer. When it did not, it cancels the task (CancelTask).
	ClaimLost = "This call was approved, and Continua cannot tell whether it ran."
)

// lostRead is for a read whose executor died. It never is in doubt, and nobody waits for it.
const lostRead = "The result of this call was lost, and the call only reads. " + MakeAgain

// taskCall returns the pass that the step st knows the call of a task by. A call that does not hold
// the step was denied for it, or held it before.
func taskCall(ctx context.Context, tx *journal.Tx, st *journal.Step, c Claimant) (passID string, err error) {
	passID, seq, err := tx.DeniedCall(ctx, st.RunID, c.ClientCallID)
	if err == nil && seq == st.Seq {
		return passID, nil
	}
	if err != nil && !errors.Is(err, journal.ErrNotFound) {
		return "", err
	}
	taken, err := tx.TakenStep(ctx, st.RunID, c.ClientCallID)
	if errors.Is(err, journal.ErrNotFound) || err == nil && taken.Seq != st.Seq {
		return "", fmt.Errorf("step %d of run %s: %w", st.Seq, st.RunID, ErrNotHeld)
	}
	return c.PassID, err
}

// ofTask answers the claim of a task whose call waits for no decision any more. It returns false for
// one that can still get a decision (decided, settled).
//
// The claim can come from another executor than the one that began the call, so it never gets execute
// for a step that runs: only the executor that got it first knows whether it sent the call. A write
// in doubt also ends the task. The next equal call asks a user about it (inDoubt).
func (b *beginning) ofTask(ctx context.Context, st *journal.Step, holds bool) (a Answer, found bool, err error) {
	if err := b.ofServer(ctx, st, holds); err != nil {
		return Answer{}, false, err
	}
	if ended(b.run) && !hasOutcome(st) {
		return Answer{}, false, runEnded(b.run)
	}
	if !holds {
		taken, err := b.tx.TakenStep(ctx, st.RunID, b.call.ClientCallID)
		if err == nil && taken.Seq == st.Seq {
			a, err := b.answerFormerHolder(ctx, st) // an equal call got the outcome
			return a, true, err
		}
		if err != nil && !errors.Is(err, journal.ErrNotFound) {
			return Answer{}, false, err
		}
		withdrawn, err := b.tx.WithdrawnByAny(ctx, b.call.ClientCallID)
		if err == nil && withdrawn {
			err = fmt.Errorf("call %q: %w", b.call.ClientCallID, ErrWithdrawn)
		}
		return Answer{}, false, err
	}
	switch {
	case hasOutcome(st):
		// The agent gets the outcome now, so its pass is owed nothing more for the step.
		if err := b.tx.DropDeniedCall(ctx, st.RunID, b.call.ClientCallID); err != nil {
			return Answer{}, false, err
		}
		a, err = b.answerFor(ctx, st)
	case st.Status == journal.StepStatusInDoubt:
		a = deny(st, inDoubtReason)
		if st.Error != nil {
			a.Reason = *st.Error // what the shim knows of the end
		} else if equal(st.ExecutorID, &b.call.ExecutorID) {
			a.Reason = ClaimLost
		}
	case st.Status == journal.StepStatusRunning && !equal(st.ExecutorID, &b.call.ExecutorID):
		if st.Effect != journal.StepEffectRead || b.engine.Liveness(*st.ExecutorID) != supervisor.LivenessGone {
			return Answer{}, false, fmt.Errorf("step %d of run %s: %w", st.Seq, st.RunID, ErrCallRunning)
		}
		a = deny(st, lostRead)
	default:
		return Answer{}, false, nil
	}
	return a, true, err
}

// ofServer fails for an executor that is not in front of the MCP server of the step: it would send
// the call to another one, or show the result of one server to the agent of another. A call that waits on
// the write in doubt of another executor (holds is false) is not compared with that one for its own pass,
// which waits there whatever its server is (inDoubt).
func (b *beginning) ofServer(ctx context.Context, st *journal.Step, holds bool) error {
	executor, err := b.tx.Executor(ctx, b.call.ExecutorID)
	if err != nil {
		return err
	}
	same := st.Kind == journal.StepKindMCP && equal(executor.Server, st.Server)
	if same && (holds || b.lookup.PassID != b.call.PassID) {
		if same, err = b.sameUpstream(ctx, *st.ExecutorID); err != nil {
			return err
		}
	}
	if !same {
		return fmt.Errorf("step %d of run %s is of another MCP server: %w", st.Seq, st.RunID, ErrNotHeld)
	}
	return nil
}

// CancelTask ends the wait of a call that is an MCP task, for any executor in front of its server. A
// step that waits is abandoned, and its gate is left to the next equal call (Abandon). So is a step
// that the executor claimed and did not send. Nothing changes for a call that another executor
// claimed, or that has an outcome: a task that ended stays as it ended.
func CancelTask(ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, c Claimant) error {
	if c.ClientCallID == "" || c.ExecutorID == "" {
		return fmt.Errorf("%w: executor_id and client_call_id are required", ErrInvalidCall)
	}
	return engine.WithTx(context.WithoutCancel(ctx), func(ctx context.Context, tx *journal.Tx) error {
		run, err := projectRun(ctx, tx, projectID, runID)
		if err != nil {
			return err
		}
		st, err := tx.StepByClientCallID(ctx, runID, c.ClientCallID)
		holds := err == nil
		if errors.Is(err, journal.ErrNotFound) {
			// It waits on the gate of another call, which stays in doubt.
			if st, err = tx.DeniedStep(ctx, runID, c.ClientCallID); errors.Is(err, journal.ErrNotFound) {
				st, err = tx.TakenStep(ctx, runID, c.ClientCallID)
			}
		}
		if err != nil {
			return err
		}
		b := newBeginning(tx, engine, &run, &newCall{Call: &Call{ExecutorID: c.ExecutorID, Kind: st.Kind}}, true)
		if err := b.ofServer(ctx, &st, holds); err != nil {
			return err
		}
		claimed := (st.Status == journal.StepStatusRunning || st.Status == journal.StepStatusInDoubt) &&
			equal(st.ExecutorID, &c.ExecutorID) && st.Error == nil
		switch {
		case hasOutcome(&st), holds && st.Status != journal.StepStatusAwaitingGate && !claimed:
			return nil
		case holds:
			if _, err := abandon(ctx, tx, &run, &st); err != nil {
				return err
			}
		}
		return tx.WithdrawCall(ctx, c.ExecutorID, c.ClientCallID)
	})
}
