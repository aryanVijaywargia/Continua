package undo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
)

// Current returns the undo plan of the project's run: the one in progress, or the last one. It
// has no items when nobody undid a step of the run.
func Current(ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID) (Plan, error) {
	b, err := load(ctx, engine, projectID, runID)
	if err != nil {
		return Plan{}, err
	}
	return withDetails(ctx, engine, projectID, b.current())
}

// Preview returns the plan that Start would make for the steps. It writes nothing.
func Preview(ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, sel *Selection) (Plan, error) {
	b, err := load(ctx, engine, projectID, runID)
	if err != nil {
		return Plan{}, err
	}
	steps, err := b.selected(sel)
	if err != nil {
		return Plan{}, err
	}
	return withDetails(ctx, engine, projectID, b.preview(steps))
}

func load(ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID) (*book, error) {
	reads, err := engine.Journal(ctx)
	if err != nil {
		return nil, err
	}
	record, err := reads.UndoRecord(ctx, projectID, runID)
	if err != nil {
		return nil, err
	}
	return newBook(runID, &record), nil
}

// Start plans the undo of the steps and queues their compensations. It returns the plan of the
// run. The steps join a plan that is in progress. A step that has an item keeps it as it is,
// unless it was skipped in a plan that ended, so the same request again changes nothing.
//
// Without acknowledged, it queues nothing when a new step cannot be undone, and returns the
// preview. So it does when there is nothing to undo in the new steps.
func Start(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, sel *Selection, acknowledged bool,
) (plan Plan, err error) {
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		b, err := loadTx(ctx, tx, projectID, runID)
		if err != nil {
			return err
		}
		steps, err := b.selected(sel)
		if err != nil {
			return err
		}
		fresh := b.preview(slices.DeleteFunc(slices.Clone(steps), func(st *journal.Step) bool { return !b.fresh(st) }))
		cannot := slices.ContainsFunc(fresh.Items, func(i Item) bool { return i.State == StateCannot })
		switch {
		case len(fresh.Items) == 0:
			plan = b.current()
			return nil
		case !fresh.Open(), cannot && !acknowledged:
			plan = b.preview(steps)
			return nil
		}
		if !b.open {
			b.plan++
		}
		for i := range fresh.Items {
			if err := b.add(ctx, tx, &fresh.Items[i]); err != nil {
				return err
			}
		}
		plan, err = current(ctx, tx, runID)
		return err
	})
	if err != nil {
		return Plan{}, err
	}
	return withDetails(ctx, engine, projectID, plan)
}

// add puts a new item in the plan and queues its compensation.
func (b *book) add(ctx context.Context, tx *journal.Tx, item *Item) error {
	now := tx.Now()
	stored := journal.UndoItem{RunID: b.runID, Seq: item.Step.Seq, Plan: b.plan, RequestedAt: now}
	if item.State == StateCannot {
		outcome := journal.UndoOutcomeCannot
		stored.Outcome, stored.EndedAt = &outcome, &now
	}
	if err := tx.PutUndoItem(ctx, &stored); err != nil {
		return err
	}
	return queue(ctx, tx, &item.Step, b.compensation(item.Step.Seq))
}

// Settled returns ErrNotEnded when a write of the run after the step `after` still has an effect
// that somebody can undo, or can have one: nobody asked for its undo, or the undo did not end. A
// step that the user skipped, one that nothing can undo, and one that did not run are settled. A call
// that waits for a decision can still run while its caller is there: an approval would run it after
// the undo. Nobody runs the call of a cancelled run, or of a caller that is gone. An equal call of
// the fork can take the gate of the second one over. A step in doubt with an open gate waits too,
// also when the user undid it: an approval of its gate runs the write again. The step does not name
// the calls that wait on that gate, so it waits until the decision, whoever is there.
func Settled(ctx context.Context, engine *supervisor.Supervisor, tx *journal.Tx, run *journal.Run, after int64) error {
	record, err := tx.UndoRecord(ctx, run.ID)
	if err != nil {
		return err
	}
	waits := func(st *journal.Step) (bool, error) {
		switch {
		case st.Status == journal.StepStatusAwaitingGate:
			return run.Status != journal.RunStatusCancelled && st.ExecutorID != nil && !engine.Lost(*st.ExecutorID), nil
		case st.Status == journal.StepStatusInDoubt && st.GateID != nil:
			gate, err := tx.Gate(ctx, *st.GateID)
			open := gate.Status == journal.GateStatusPending && !gate.Expired(tx.Now()) || gate.Status == journal.GateStatusApproved
			return open, err
		default:
			return false, nil
		}
	}
	b := newBook(run.ID, &record)
	for i := range b.Writes {
		st := &b.Writes[i]
		if st.Seq <= after {
			continue
		}
		undecided, err := waits(st)
		switch {
		case err != nil:
			return err
		case undecided:
			return fmt.Errorf("%w: step %d of run %s waits for your decision and can still run: decide on it first",
				ErrNotEnded, st.Seq, run.ID)
		case !b.settled(st):
			return fmt.Errorf("%w: undo or skip step %d of run %s first", ErrNotEnded, st.Seq, run.ID)
		}
	}
	return nil
}

func loadTx(ctx context.Context, tx *journal.Tx, projectID, runID uuid.UUID) (*book, error) {
	run, err := tx.Run(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run.ProjectID != projectID {
		return nil, fmt.Errorf("run %s: %w", runID, journal.ErrNotFound)
	}
	record, err := tx.UndoRecord(ctx, runID)
	if err != nil {
		return nil, err
	}
	return newBook(runID, &record), nil
}

// current reads the plan of the run after a change.
func current(ctx context.Context, tx *journal.Tx, runID uuid.UUID) (Plan, error) {
	record, err := tx.UndoRecord(ctx, runID)
	if err != nil {
		return Plan{}, err
	}
	return newBook(runID, &record).current(), nil
}

// queue makes the compensation of the step wait for an executor. A compensation that failed, or
// that the user skipped, starts again as the same step, so it keeps its idempotency key. A step
// without a call that undoes it has none.
func queue(ctx context.Context, tx *journal.Tx, st, compensation *journal.Step) error {
	if st.UndoSpec == nil || st.UndoSpec.Args == nil {
		return nil
	}
	if compensation == nil {
		spec := st.UndoSpec
		_, err := tx.InsertStep(ctx, &journal.Step{
			RunID: st.RunID, StepKey: "undo:" + strconv.FormatInt(st.Seq, 10), Kind: journal.StepKindUndo,
			Server: &spec.Server, Tool: &spec.Tool, Effect: journal.StepEffectWrite, Status: journal.StepStatusPending,
			Input: spec.Args, CompensatesSeq: &st.Seq, UndoState: journal.UndoStateNone,
			PolicyVersion: &spec.PolicyVersion, PolicyRule: &spec.PolicyRule, SpanID: newSpanID(),
		})
		if err != nil {
			return err
		}
	} else {
		// It keeps the call id and the start of the last attempt, whose result can still come (Finish).
		c := *compensation
		c.Status, c.Attempt, c.ExecutorID, c.GateID = journal.StepStatusPending, 0, nil, nil
		c.Output, c.IsError, c.Error, c.CompletionOrder, c.EndedAt = nil, false, nil, nil, nil
		if _, err := tx.UpdateStep(ctx, &c); err != nil {
			return err
		}
	}
	return setUndoState(ctx, tx, st, journal.UndoStateQueued)
}

// Ended keeps the plan of the run up to date with the write st, which ends in this transaction. When
// its undo was planned before, it was in doubt then. Ended queues the compensation of a call that
// completed, or keeps that the user undid the step by hand already. A call that ran again after
// that is not undone, and waits for a new request. The caller stored st with its undo.
func Ended(ctx context.Context, tx *journal.Tx, st *journal.Step) error {
	if st.Effect != journal.StepEffectWrite {
		return nil
	}
	item, err := tx.UndoItem(ctx, st.RunID, st.Seq)
	switch {
	case errors.Is(err, journal.ErrNotFound):
		return nil
	case err != nil:
		return err
	}
	tx.UndoChanged() // the items after this one can have waited for it
	switch {
	case item.Outcome == nil:
		return queue(ctx, tx, st, nil)
	case st.UndoSpec == nil:
		return nil
	case *item.Outcome == journal.UndoOutcomeDone && !ranAgain(st, &item):
		return setUndoState(ctx, tx, st, journal.UndoStateDone)
	}
	return nil
}

func setUndoState(ctx context.Context, tx *journal.Tx, st *journal.Step, state journal.UndoState) error {
	st.UndoState = state
	updated, err := tx.UpdateStep(ctx, st)
	if err == nil {
		*st = updated
	}
	return err
}

// newSpanID returns a random W3C span id.
func newSpanID() string {
	var id [8]byte
	_, _ = rand.Read(id[:]) // it never fails
	return hex.EncodeToString(id[:])
}
