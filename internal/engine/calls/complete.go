package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
)

// Completion is how a call that went upstream ended.
type Completion struct {
	ClientCallID string
	// Result is the upstream result, any JSON value. It is nil for a call without one,
	// which has an Error.
	Result json.RawMessage
	// IsError is the error flag of the result.
	IsError bool
	Error   *string
	// OutcomeUnknown is true for an Error that does not say whether the call ran: the
	// upstream died before it answered, or the connection broke.
	OutcomeUnknown bool
	// Undelivered is true when the agent does not get this end of the call, because it
	// cancelled the call or its MCP session ended first. Nil is for a caller that does not say:
	// then a step that is in doubt because its executor is gone counts as undelivered.
	Undelivered *bool
}

// Complete records the end of a step of the project's run and closes its span. A
// completion that the caller sends again changes nothing. A late one also settles a step
// in doubt: the result shows that the call ran, and the pending in_doubt gate of the step is
// cancelled (settleGate). The executor needs no attachment, and the run can have ended: the
// call went upstream, so what came back belongs in the journal.
//
// A result over journal.MaxPayloadBytes completes the step too. The journal keeps the
// start of it, and no caller runs the call again.
//
// A write whose outcome is unknown becomes in_doubt, not failed. Its span stays open, as that
// of each step in doubt, until the step is settled. An equal call waits on an in_doubt gate
// meanwhile, unless the policy marks the tool idempotent (inDoubt). The pass counts as denied
// for the call: when the outcome arrives, the next equal call of the pass gets it. An
// undelivered end does the same: the agent can live on, and make the call again in another
// session.
//
// A write that completes also stores how to undo it, as the policy version of its run says
// (prepareUndo). What goes wrong there never fails the completion.
//
// A caller that abandoned the step and then completes it contradicts itself. The step stays
// abandoned, and Complete logs a warning: the call went upstream, and the journal says that
// it did not.
func Complete(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, seq int64, c *Completion,
) (st journal.Step, err error) {
	if c.ClientCallID == "" {
		return journal.Step{}, fmt.Errorf("%w: client_call_id is required", ErrInvalidCall)
	}
	if (c.Result == nil) == (c.Error == nil) {
		return journal.Step{}, fmt.Errorf("%w: a completion has either a result or an error", ErrInvalidCall)
	}
	if c.OutcomeUnknown && c.Error == nil {
		return journal.Step{}, fmt.Errorf("%w: outcome_unknown goes with an error", ErrInvalidCall)
	}
	var output *journal.PreparedPayload
	span := journal.SpanState{Status: spanCompleted, StatusMessage: c.Error}
	if c.Result != nil {
		if output, err = journal.PrepareTruncated(c.Result); err != nil {
			return journal.Step{}, err
		}
		span.Output = output.SpanPayload()
	}
	if c.IsError || c.Error != nil {
		span.Status = spanFailed
	}
	undo := prepareUndo(ctx, engine, runID, seq, c)
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		run, held, err := heldStep(ctx, tx, projectID, runID, seq, c.ClientCallID)
		if errors.Is(err, ErrNotHeld) && hasOutcome(&held) {
			taken, lookup := tx.TakenStep(ctx, runID, c.ClientCallID)
			if lookup == nil && taken.Seq == seq {
				st = taken
				return nil // a later pass took the outcome, which stays
			}
			if lookup != nil && !errors.Is(lookup, journal.ErrNotFound) {
				return lookup
			}
		}
		if err != nil {
			return err
		}
		st = held
		undelivered := st.Status == journal.StepStatusInDoubt && engine.Liveness(*st.ExecutorID) != supervisor.LivenessLive
		if c.Undelivered != nil {
			undelivered = *c.Undelivered
		}
		if undelivered {
			if err := tx.DenyCall(ctx, &st, c.ClientCallID, *st.PassID); err != nil {
				return err
			}
		}
		if hasOutcome(&st) {
			return nil
		}
		if st.Status != journal.StepStatusRunning && st.Status != journal.StepStatusInDoubt {
			return fmt.Errorf("step %d of run %s is %s: %w", seq, runID, st.Status, ErrNotHeld)
		}
		if c.OutcomeUnknown && st.Effect == journal.StepEffectWrite {
			if st.Error != nil {
				return nil // the caller sends it again
			}
			st.Status, st.Error = journal.StepStatusInDoubt, c.Error
			if st, err = tx.UpdateStep(ctx, &st); err != nil {
				return err
			}
			// The agent gets an error, as after a denial, and can make the call again.
			return tx.DenyCall(ctx, &st, c.ClientCallID, *st.PassID)
		}
		now := tx.Now()
		st.Status, st.Error, st.IsError, st.EndedAt = journal.StepStatusFailed, c.Error, c.IsError, &now
		if c.Result != nil {
			ref, err := tx.PutPayload(ctx, output)
			if err != nil {
				return err
			}
			st.Status, st.Output = journal.StepStatusCompleted, &ref
			if err := undo.record(ctx, tx, &run, &st); err != nil {
				return err
			}
		}
		if st, err = tx.UpdateStep(ctx, &st); err != nil {
			return err
		}
		if err := settleGate(ctx, tx, &st); err != nil {
			return err
		}
		span.StartTime, span.EndTime = *st.StartedAt, &now
		return tx.UpdateStepSpan(ctx, run.TraceID, st.SpanID, &span)
	})
	if errors.Is(err, ErrNotHeld) && st.Status == journal.StepStatusAbandoned {
		slog.WarnContext(ctx, "engine_abandoned_step_went_upstream", "run_id", runID, "seq", seq, "effect", st.Effect)
	}
	return st, err
}

// Abandon records that the call that holds a step of the project's run did not go
// upstream, and closes its span. A call that makes it again gets a new step, or what an
// earlier pass left for it. A repeated request changes nothing. The executor needs no
// attachment, and the run can have ended.
//
// A write that would have run again is not abandoned but in doubt again: this attempt did not
// run, and an earlier one may have. Its next call waits for a decision, also when the abandoned
// one had an approval, because a claim uses that up.
func Abandon(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, seq int64, clientCallID string,
) (st journal.Step, err error) {
	if clientCallID == "" {
		return journal.Step{}, fmt.Errorf("%w: client_call_id is required", ErrInvalidCall)
	}
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		run, held, err := heldStep(ctx, tx, projectID, runID, seq, clientCallID)
		if err != nil {
			return err
		}
		st = held
		switch st.Status {
		case journal.StepStatusRunning, journal.StepStatusInDoubt:
		case journal.StepStatusAbandoned:
			return nil
		default:
			return fmt.Errorf("step %d of run %s is %s: %w", seq, runID, st.Status, ErrNotHeld)
		}
		if st.Error != nil {
			// The caller completed the step with an unknown outcome, so it sent the call.
			return fmt.Errorf("step %d of run %s went upstream: %w", seq, runID, ErrNotHeld)
		}
		st, err = abandon(ctx, tx, &run, &st)
		return err
	})
	return st, err
}

// abandon makes a running or in_doubt step abandoned, and closes its span. A write that an
// earlier attempt may have run stays in doubt, and its pass is owed the outcome.
func abandon(ctx context.Context, tx *journal.Tx, run *journal.Run, st *journal.Step) (journal.Step, error) {
	if st.Effect == journal.StepEffectWrite && st.Attempt > 1 {
		st.Status = journal.StepStatusInDoubt
		updated, err := tx.UpdateStep(ctx, st)
		if err != nil {
			return journal.Step{}, err
		}
		err = tx.DenyCall(ctx, &updated, *updated.ClientCallID, *updated.PassID)
		return updated, err
	}
	now := tx.Now()
	st.Status, st.EndedAt = journal.StepStatusAbandoned, &now
	updated, err := tx.UpdateStep(ctx, st)
	if err != nil {
		return journal.Step{}, err
	}
	if err := tx.DropPassCall(ctx, *updated.PassID, &updated, true); err != nil {
		return journal.Step{}, err
	}
	if err := settleGate(ctx, tx, &updated); err != nil {
		return journal.Step{}, err
	}
	message := "The call did not go upstream."
	return updated, tx.UpdateStepSpan(ctx, run.TraceID, updated.SpanID, &journal.SpanState{
		Status: spanFailed, StatusMessage: &message, StartTime: *updated.StartedAt, EndTime: &now,
	})
}

// settleGate cancels the in_doubt gate of a step that is no longer in doubt: its outcome
// arrived, or it did not go upstream. Nobody has to check the target system any more. Only a
// pending gate is cancelled: a decided or expired one stays as it is, for its claim (Claim).
func settleGate(ctx context.Context, tx *journal.Tx, st *journal.Step) error {
	if st.GateID == nil {
		return nil
	}
	gate, err := tx.Gate(ctx, *st.GateID)
	if err != nil || gate.Kind != journal.GateKindInDoubt || gate.Status != journal.GateStatusPending || gate.Expired(tx.Now()) {
		return err
	}
	_, err = tx.UpdateGate(ctx, gate.ID, journal.GateStatusPending, func(g *journal.Gate) {
		g.Status = journal.GateStatusCancelled
	})
	return err
}

// withdrawWait is how long Withdraw waits for the end of the attachment of the executor. The
// executor ends it before it withdraws a call, and the server sees that end a little later, as
// for leaveWait.
const withdrawWait = time.Second

// Withdraw records that the agent did not get the answer to the begin of the call with this
// id, whatever that answer was, and that the call did not go upstream. The executor lost
// that answer, or it came after the end of the MCP session, and the executor has no
// attachment to send the begin again. A step that the call holds without an outcome is
// abandoned, or stays in doubt (Abandon). A recorded result that the call got goes back to its
// pass, which counts as denied for it, as after an undelivered end: the next equal call of the
// pass gets it. A denial already makes the pass owed. A call without a step, or one that another
// pass took over, leaves nothing to do. A repeated request changes nothing.
//
// The executor must hold no attachment. While it does, a begin of the call can still come, and
// take what the withdrawal gave back. After the end of the attachment the server answers no
// begin of the executor, so what it answered before is final. Withdraw waits for that end up
// to withdrawWait, and during the start grace.
func Withdraw(ctx context.Context, engine *supervisor.Supervisor, projectID uuid.UUID, executorID, clientCallID string) error {
	if executorID == "" || clientCallID == "" {
		return fmt.Errorf("%w: executor_id and client_call_id are required", ErrInvalidCall)
	}
	until := time.Now().Add(withdrawWait)
	for {
		liveness, err := engine.AwaitLiveness(ctx, executorID)
		if err != nil {
			return err
		}
		if liveness == supervisor.LivenessLive {
			if detached, err := engine.AwaitDetach(ctx, []string{executorID}, until); err != nil {
				return err
			} else if !detached {
				return fmt.Errorf("executor %q: %w", executorID, ErrAttached)
			}
			continue // and wait for the marking of its steps
		}
		gone := false
		err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
			// In the transaction, as in begin: no begin of the executor comes after this.
			if gone = engine.Liveness(executorID) == supervisor.LivenessGone; !gone {
				return nil
			}
			held, err := tx.StepsOfCall(ctx, executorID, clientCallID)
			if err != nil {
				return err
			}
			for i := range held {
				if err := withdraw(ctx, tx, projectID, &held[i], clientCallID); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil || gone {
			return err
		}
	}
}

// withdraw gives back the outcome of a step that the call holds, or abandons the step.
func withdraw(ctx context.Context, tx *journal.Tx, projectID uuid.UUID, st *journal.Step, clientCallID string) error {
	run, err := projectRun(ctx, tx, projectID, st.RunID)
	if err != nil {
		return err
	}
	switch {
	case hasOutcome(st):
		return tx.DenyCall(ctx, st, clientCallID, *st.PassID)
	case (st.Status == journal.StepStatusRunning || st.Status == journal.StepStatusInDoubt) && st.Error == nil:
		_, err := abandon(ctx, tx, &run, st)
		return err
	}
	return nil // abandoned, or completed with an unknown outcome: it went upstream
}

// heldStep returns the step of the project's run that the call with this id holds. With
// ErrNotHeld it returns the step that another call holds.
func heldStep(
	ctx context.Context, tx *journal.Tx, projectID, runID uuid.UUID, seq int64, clientCallID string,
) (journal.Run, journal.Step, error) {
	run, err := projectRun(ctx, tx, projectID, runID)
	if err != nil {
		return journal.Run{}, journal.Step{}, err
	}
	st, err := tx.Step(ctx, runID, seq)
	if err != nil {
		return journal.Run{}, journal.Step{}, err
	}
	if st.ClientCallID == nil || *st.ClientCallID != clientCallID {
		return journal.Run{}, st, fmt.Errorf("step %d of run %s: %w", seq, runID, ErrNotHeld)
	}
	return run, st, nil
}
