package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	plans "github.com/aryanvijaywargia/continua/internal/engine/undo"
)

// Completion is how a call that went upstream ended, or that its agent does not get the end.
type Completion struct {
	ClientCallID string
	// Result is the upstream result, any JSON value. It is nil for a call without one,
	// which has an Error. With neither, and with Undelivered, the call has no end yet, or continua has
	// it already.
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
	// AnswerFollows is true when the caller gives the end to its agent only after this, and says
	// with another completion that the agent has it (#903). The end of a write is unread until then.
	AnswerFollows bool
}

// Complete records the end of a step of the project's run and closes its span. A
// completion that the caller sends again changes nothing. A late one also settles a step
// in doubt: the result shows that the call ran, and the pending in_doubt gate of the step is
// cancelled (settleGate). The executor needs no attachment, and the run can have ended: the
// call went upstream, so what came back belongs in the journal. Only a read that ended as lost,
// because its agent and its run ended, stays failed.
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
// A caller whose agent cancelled a call that still runs says so at once: a completion that is
// undelivered and has no result and no error. The step keeps its status, and an equal write of
// another session of the agent waits for the end (cancelled).
//
// A write that completes also stores how to undo it, as the policy version of its run says
// (prepareUndo). What goes wrong there never fails the completion. The end of a compensation
// settles the undo of its step instead (plans.Finish).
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
	noEnd := c.Result == nil && c.Error == nil
	if noEnd && c.Undelivered == nil || c.Result != nil && c.Error != nil {
		return journal.Step{}, fmt.Errorf("%w: a completion has either a result or an error, or neither and undelivered", ErrInvalidCall)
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
		before := errors.Is(err, ErrNotHeld) && plans.WasAttempt(&held, c.ClientCallID)
		if err != nil && !before {
			return err
		}
		st = held
		if st.Kind == journal.StepKindUndo {
			st, err = plans.Finish(ctx, tx, &run, &held, &plans.End{
				Output: output, IsError: c.IsError, Error: c.Error, OutcomeUnknown: c.OutcomeUnknown,
			}, before)
			return err
		}
		open := st.Status == journal.StepStatusRunning || st.Status == journal.StepStatusInDoubt
		if !open && !hasOutcome(&st) {
			return fmt.Errorf("step %d of run %s is %s: %w", seq, runID, st.Status, ErrNotHeld)
		}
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
			if c.AnswerFollows {
				return nil // the caller sends it again, and the word about the agent comes after it
			}
			if undelivered {
				return nil // DenyCall gave it back
			}
			return tx.ReadAnswer(ctx, &st, c.ClientCallID)
		}
		if noEnd {
			// The agent of a write in doubt has the error that says so.
			if !undelivered && st.Error == nil {
				return fmt.Errorf("%w: step %d of run %s has no end that the agent can have", ErrInvalidCall, seq, runID)
			}
			return nil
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
		if err := plans.Ended(ctx, tx, &st); err != nil {
			return err
		}
		if err := settleGate(ctx, tx, &st); err != nil {
			return err
		}
		if c.AnswerFollows && !undelivered && st.Effect == journal.StepEffectWrite {
			if err := tx.KeepUnreadAnswer(ctx, &st, c.ClientCallID, *st.ExecutorID); err != nil {
				return err
			}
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
// The caller of a step that waits on a gate gives up the wait, not the gate: a user can still
// decide, and the next equal call takes the gate over (adoptedOf). A decision that the caller
// claimed is there for the next equal call again (giveGateBack).
//
// A write that would have run again is not abandoned but in doubt again: this attempt did not
// run, and an earlier one may have. Its next call waits for a decision, also when the abandoned
// one had an approval, because a claim uses that up. A compensation has its own rules
// (plans.NotSent), and reason is only for one.
func Abandon(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, seq int64, clientCallID string, reason *string,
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
		if st.Kind == journal.StepKindUndo {
			st, err = plans.NotSent(ctx, tx, &run, &st, reason)
			return err
		}
		switch st.Status {
		case journal.StepStatusRunning, journal.StepStatusInDoubt, journal.StepStatusAwaitingGate:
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

// abandon makes a running, waiting or in_doubt step abandoned, and closes its span as completed:
// the call did not run, and nothing failed (#710). The digest knows the span by its message. A write
// that an earlier attempt may have run stays in doubt, and its pass is owed the outcome.
func abandon(ctx context.Context, tx *journal.Tx, run *journal.Run, st *journal.Step) (journal.Step, error) {
	if st.Effect == journal.StepEffectWrite && st.Attempt > 1 {
		st.Status = journal.StepStatusInDoubt
		st.DropAttempt()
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
	if err := giveGateBack(ctx, tx, &updated); err != nil {
		return journal.Step{}, err
	}
	if err := plans.Ended(ctx, tx, &updated); err != nil {
		return journal.Step{}, err
	}
	message := NotUpstream
	return updated, tx.UpdateStepSpan(ctx, run.TraceID, updated.SpanID, &journal.SpanState{
		Status: spanCompleted, StatusMessage: &message, StartTime: *updated.StartedAt, EndTime: &now,
	})
}

// NotUpstream is the status message of the span of an abandoned or superseded step.
const NotUpstream = "The call did not go upstream."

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

// giveGateBack undoes the claim of the abandoned step on its gate: the call did not run, so the
// approval is still for one call. A gate that allowed the call on timeout has no decision and is
// expired again. An SDK program gives a call up when it cannot take the arguments that the user
// edited: that decision stays used up, so that its next call asks again.
func giveGateBack(ctx context.Context, tx *journal.Tx, st *journal.Step) error {
	if st.GateID == nil {
		return nil
	}
	gate, err := tx.Gate(ctx, *st.GateID)
	if err != nil || gate.Status != journal.GateStatusConsumed || gate.Kind == journal.GateKindInDoubt {
		return err
	}
	if gate.Decision != nil && gate.Decision.EditedInput != nil && st.Kind != journal.StepKindMCP {
		return nil
	}
	_, err = tx.UpdateGate(ctx, gate.ID, journal.GateStatusConsumed, func(g *journal.Gate) {
		g.Status, g.ConsumedRunID, g.ConsumedSeq = journal.GateStatusApproved, nil, nil
		if g.Decision == nil {
			g.Status = journal.GateStatusExpired
		}
	})
	return err
}

// Withdraw records that the agent does not get the answer to the begin of the call with this
// id, whatever that answer is, and that the call does not go upstream. The executor lost that
// answer, its MCP session ended first, or the agent does not wait for the decision on a gate any
// longer. A step that the call holds without an outcome is abandoned, or stays in doubt (Abandon).
// A recorded result that the call got goes back to its pass, which counts as denied for it, as
// after an undelivered end: the next equal call of the pass gets it. A denial already makes the
// pass owed. A call without a step, or one that another pass took over, leaves nothing to do. A
// repeated request changes nothing.
//
// The begin or a claim can still be on its way, also while the executor holds its attachment. It
// gets ErrWithdrawn then, so it cannot take what the withdrawal gave back.
//
// The executor can end right after the request, so the end of ctx does not stop the withdrawal.
func Withdraw(ctx context.Context, engine *supervisor.Supervisor, projectID uuid.UUID, executorID, clientCallID string) error {
	if executorID == "" || clientCallID == "" {
		return fmt.Errorf("%w: executor_id and client_call_id are required", ErrInvalidCall)
	}
	return engine.WithTx(context.WithoutCancel(ctx), func(ctx context.Context, tx *journal.Tx) error {
		if err := tx.WithdrawCall(ctx, executorID, clientCallID); err != nil {
			return err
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
}

// withdraw gives back the outcome of a step that the call holds, or abandons the step.
func withdraw(ctx context.Context, tx *journal.Tx, projectID uuid.UUID, st *journal.Step, clientCallID string) error {
	run, err := projectRun(ctx, tx, projectID, st.RunID)
	if err != nil {
		return err
	}
	switch {
	case st.Kind == journal.StepKindUndo:
		return nil // no pass is owed its outcome
	case hasOutcome(st):
		return tx.DenyCall(ctx, st, clientCallID, *st.PassID)
	case st.Status == journal.StepStatusAwaitingGate,
		(st.Status == journal.StepStatusRunning || st.Status == journal.StepStatusInDoubt) && st.Error == nil:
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
		return run, st, fmt.Errorf("step %d of run %s: %w", seq, runID, ErrNotHeld)
	}
	return run, st, nil
}
