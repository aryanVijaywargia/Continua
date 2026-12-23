package journal

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/enginesqlite"
)

// UndoOutcome is how an item of an undo plan ended.
type UndoOutcome string

// The outcomes. UndoOutcomeCannot is for a step that nothing can undo: it is on the list of the
// plan, and the plan does not wait for it.
const (
	UndoOutcomeDone    UndoOutcome = "done"
	UndoOutcomeSkipped UndoOutcome = "skipped"
	UndoOutcomeCannot  UndoOutcome = "cannot_undo"
)

// UndoItem is one original step in an undo plan of its run (#602).
type UndoItem struct {
	RunID uuid.UUID
	// Seq is the original step.
	Seq int64
	// Plan is the number of the plan in the run, from 1.
	Plan int64
	// Outcome is nil while the plan waits for the item.
	Outcome *UndoOutcome
	// Note is what the user wrote with the outcome.
	Note        *string
	RequestedAt time.Time
	EndedAt     *time.Time
}

// UndoRecord is what the journal knows about the undo of a run.
type UndoRecord struct {
	// Writes are the write steps of the run that can have an effect to undo, in seq order.
	Writes []Step
	// Compensations are the undo steps by the seq of the step that they compensate.
	Compensations map[int64]Step
	// Items are the items of every plan by the seq of their original step.
	Items map[int64]UndoItem
}

// UndoRecord returns the writes, the compensations and the undo items of the run.
func (r reader) UndoRecord(ctx context.Context, runID uuid.UUID) (UndoRecord, error) {
	rows, err := r.q.ListUndoSteps(ctx, runID)
	if err != nil {
		return UndoRecord{}, fmt.Errorf("list the writes of run %s: %w", runID, err)
	}
	steps, err := stepsFromRows(rows)
	if err != nil {
		return UndoRecord{}, err
	}
	items, err := r.q.ListUndoItems(ctx, runID)
	if err != nil {
		return UndoRecord{}, fmt.Errorf("list the undo items of run %s: %w", runID, err)
	}
	record := UndoRecord{Compensations: map[int64]Step{}, Items: make(map[int64]UndoItem, len(items))}
	for i := range steps {
		switch st := &steps[i]; {
		case st.Kind != StepKindUndo:
			record.Writes = append(record.Writes, *st)
		case st.CompensatesSeq != nil:
			record.Compensations[*st.CompensatesSeq] = *st
		}
	}
	for i := range items {
		record.Items[items[i].Seq] = undoItemFromRow(&items[i])
	}
	return record, nil
}

// UndoRecord returns the writes, the compensations and the undo items of the project's run.
func (s *Store) UndoRecord(ctx context.Context, projectID, runID uuid.UUID) (UndoRecord, error) {
	return read(ctx, s, fmt.Errorf("run %s: %w", runID, ErrNotFound), func(r reader) (UndoRecord, error) {
		if _, err := r.q.GetProjectRun(ctx, enginesqlite.GetProjectRunParams{ID: runID, ProjectID: projectID}); err != nil {
			return UndoRecord{}, rowErr(err, "run "+runID.String())
		}
		return r.UndoRecord(ctx, runID)
	})
}

// UndoItem returns the item of the run's step, in the plan that it is in.
func (r reader) UndoItem(ctx context.Context, runID uuid.UUID, seq int64) (UndoItem, error) {
	row, err := r.q.GetUndoItem(ctx, enginesqlite.GetUndoItemParams{RunID: runID, Seq: seq})
	if err != nil {
		return UndoItem{}, rowErr(err, "undo of "+stepName(runID, seq))
	}
	return undoItemFromRow(&row), nil
}

func undoItemFromRow(row *enginesqlite.EngineUndoItem) UndoItem {
	return UndoItem{
		RunID: row.RunID, Seq: row.Seq, Plan: row.Plan, Outcome: (*UndoOutcome)(row.Outcome), Note: row.Note,
		RequestedAt: fromMicros(row.RequestedAt), EndedAt: fromMicrosPtr(row.EndedAt),
	}
}

// PutUndoItem stores the item, or replaces that of the same step.
func (t *Tx) PutUndoItem(ctx context.Context, item *UndoItem) error {
	err := t.q.PutUndoItem(ctx, enginesqlite.PutUndoItemParams{
		RunID: item.RunID, Seq: item.Seq, Plan: item.Plan, Outcome: optionalText(item.Outcome), Note: item.Note,
		RequestedAt: item.RequestedAt.UnixMicro(), EndedAt: microsPtr(item.EndedAt),
	})
	if err != nil {
		return fmt.Errorf("store the undo of %s: %w", stepName(item.RunID, item.Seq), err)
	}
	return nil
}

// Executors returns the executors with these ids, in no order. An unknown id has none.
func (s *Store) Executors(ctx context.Context, ids []string) ([]Executor, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return read(ctx, s, nil, func(r reader) ([]Executor, error) {
		rows, err := r.q.ListExecutors(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("list %d executors: %w", len(ids), err)
		}
		return executorsFromRows(rows)
	})
}

// RunExecutors returns the executors that the run is bound to or that ran a step of it, the
// first registered first.
func (s *Store) RunExecutors(ctx context.Context, runID uuid.UUID) ([]Executor, error) {
	return read(ctx, s, nil, func(r reader) ([]Executor, error) {
		rows, err := r.q.ListRunExecutors(ctx, &runID)
		if err != nil {
			return nil, fmt.Errorf("list the executors of run %s: %w", runID, err)
		}
		return executorsFromRows(rows)
	})
}

func executorsFromRows(rows []enginesqlite.EngineExecutor) ([]Executor, error) {
	executors := make([]Executor, 0, len(rows))
	for i := range rows {
		e, err := executorFromRow(&rows[i])
		if err != nil {
			return nil, err
		}
		executors = append(executors, e)
	}
	return executors, nil
}
