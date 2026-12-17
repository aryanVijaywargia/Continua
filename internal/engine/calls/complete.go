package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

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
	// Undelivered is true when the agent does not get this end of the call, because its MCP
	// session ended first. Nil is for a caller that does not say: then a step that is in doubt
	// because its executor is gone counts as undelivered.
	Undelivered *bool
}

// Complete records the end of a step of the project's run and closes its span. A
// completion that the caller sends again changes nothing. A late one also settles a step
// in doubt: the result shows that the call ran. The executor needs no attachment, and the
// run can have ended: the call went upstream, so what came back belongs in the journal.
//
// A result over journal.MaxPayloadBytes completes the step too. The journal keeps the
// start of it, and no caller runs the call again.
//
// A write whose outcome is unknown becomes in_doubt. Its span stays open, as that of each
// step in doubt, until the step is settled. The pass then counts as denied for the call: when
// the outcome arrives, the next equal call of the pass gets it. An undelivered end does the
// same: the agent can live on, and make the call again in another session.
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
		}
		if st, err = tx.UpdateStep(ctx, &st); err != nil {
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
// The approval of an abandoned call goes back to its gate: that part comes with the
// gates (#588), since no step has one yet.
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
		now := tx.Now()
		st.Status, st.EndedAt = journal.StepStatusAbandoned, &now
		if st, err = tx.UpdateStep(ctx, &st); err != nil {
			return err
		}
		if err := tx.DropPassCall(ctx, &st); err != nil {
			return err
		}
		message := "The call did not go upstream."
		return tx.UpdateStepSpan(ctx, run.TraceID, st.SpanID, &journal.SpanState{
			Status: spanFailed, StatusMessage: &message, StartTime: *st.StartedAt, EndTime: &now,
		})
	})
	return st, err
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
