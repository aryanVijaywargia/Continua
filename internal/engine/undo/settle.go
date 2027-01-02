package undo

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// Outcome is what the user says about one item of a plan.
type Outcome string

// The outcomes. OutcomeDone is for a step that the user undid by hand, OutcomeSkipped leaves the
// step as it is, and OutcomeRetry runs a failed compensation again.
const (
	OutcomeDone    Outcome = "done"
	OutcomeSkipped Outcome = "skipped"
	OutcomeRetry   Outcome = "retry"
)

// leftOpen is the error of a compensation in doubt that the user skipped.
const leftOpen = "Nobody knows whether this undo ran, and the user skipped it."

// Settle records what the user says about the item of the step, and returns the plan. The same
// outcome again changes nothing.
func Settle(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, seq int64, outcome Outcome, note *string,
) (plan Plan, err error) {
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		b, err := loadTx(ctx, tx, projectID, runID)
		if err != nil {
			return err
		}
		st, err := b.planned(ctx, tx, seq)
		if err != nil {
			return err
		}
		item := b.item(st)
		if err := settle(ctx, tx, b, &item, outcome, note); err != nil {
			return err
		}
		plan, err = current(ctx, tx, runID)
		return err
	})
	if err != nil {
		return Plan{}, err
	}
	return withDetails(ctx, engine, projectID, plan)
}

// planned returns the step with this seq of the current plan.
func (b *book) planned(ctx context.Context, tx *journal.Tx, seq int64) (*journal.Step, error) {
	if item, ok := b.Items[seq]; ok && item.Plan == b.plan {
		for i := range b.Writes {
			if b.Writes[i].Seq == seq {
				return &b.Writes[i], nil
			}
		}
	}
	if _, err := tx.Step(ctx, b.runID, seq); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: step %d is not in the undo plan of the run", ErrConflict, seq)
}

func settle(ctx context.Context, tx *journal.Tx, b *book, item *Item, outcome Outcome, note *string) error {
	conflict := fmt.Errorf("%w: the undo of step %d is %s", ErrConflict, item.Step.Seq, item.State)
	compensation := item.Compensation
	switch {
	case item.State == StateRunning && outcome == OutcomeRetry:
		return nil // the retry of an earlier request
	case item.State == StateRunning:
		return fmt.Errorf("the undo of step %d: %w", item.Step.Seq, ErrRunning)
	case item.Step.Status == journal.StepStatusRunning && outcome == OutcomeDone && item.State == StateInDoubt:
		return fmt.Errorf("step %d has not ended, so nobody can have undone it: %w", item.Step.Seq, ErrRunning)
	}
	switch outcome {
	case OutcomeRetry:
		switch {
		case item.State == StateQueued:
			return nil
		case item.State == StateFailed, item.State == StateInDoubt && compensation != nil:
			if err := cancelGate(ctx, tx, compensation); err != nil {
				return err
			}
			return queue(ctx, tx, &item.Step, compensation)
		}
		return conflict
	case OutcomeDone, OutcomeSkipped:
		if string(item.State) == string(outcome) {
			return nil
		}
		if !item.open() {
			return conflict
		}
	default:
		return fmt.Errorf("%w: the outcome is done, skipped or retry", ErrInvalidRequest)
	}
	ended := journal.UndoOutcome(outcome)
	now := tx.Now()
	stored := b.Items[item.Step.Seq]
	stored.Outcome, stored.Note, stored.EndedAt = &ended, note, &now
	if err := tx.PutUndoItem(ctx, &stored); err != nil {
		return err
	}
	if compensation != nil {
		if err := endByHand(ctx, tx, b.runID, compensation, outcome); err != nil {
			return err
		}
	}
	switch st := &item.Step; {
	case st.UndoSpec == nil: // a step in doubt
		return nil
	case outcome == OutcomeDone:
		return setUndoState(ctx, tx, st, journal.UndoStateDone)
	case item.State == StateFailed:
		return setUndoState(ctx, tx, st, journal.UndoStateFailed)
	case st.UndoState == journal.UndoStateQueued:
		return setUndoState(ctx, tx, st, journal.UndoStateAvailable)
	}
	return nil
}

// endByHand ends a compensation that the user settled. One that may have run did so when the user
// says that the step is undone. One that waits for its first attempt did not run. One that failed
// stays failed.
func endByHand(ctx context.Context, tx *journal.Tx, runID uuid.UUID, compensation *journal.Step, outcome Outcome) error {
	now := tx.Now()
	c := *compensation
	mayHaveRun := c.Status == journal.StepStatusInDoubt || c.Status == journal.StepStatusPending && c.RanAt != nil
	switch {
	case mayHaveRun && outcome == OutcomeDone:
		c.Status = journal.StepStatusCompleted
	case mayHaveRun:
		message := leftOpen
		c.Status, c.Error = journal.StepStatusFailed, &message
	case c.Status == journal.StepStatusPending:
		c.Status = journal.StepStatusAbandoned
	default:
		return nil
	}
	c.EndedAt = &now
	if _, err := tx.UpdateStep(ctx, &c); err != nil || !mayHaveRun {
		return err
	}
	if err := cancelGate(ctx, tx, &c); err != nil {
		return err
	}
	run, err := tx.Run(ctx, runID)
	if err != nil {
		return err
	}
	return closeSpan(ctx, tx, &run, &c, journal.SpanPayload{})
}

// cancelGate cancels the gate of a compensation that is no longer in doubt, when nobody decided it.
func cancelGate(ctx context.Context, tx *journal.Tx, compensation *journal.Step) error {
	if compensation.GateID == nil {
		return nil
	}
	gate, err := tx.Gate(ctx, *compensation.GateID)
	if err != nil || gate.Status != journal.GateStatusPending || gate.Expired(tx.Now()) {
		return err
	}
	_, err = tx.UpdateGate(ctx, gate.ID, journal.GateStatusPending, func(g *journal.Gate) {
		g.Status = journal.GateStatusCancelled
	})
	return err
}
