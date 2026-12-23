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
	t.changedUndo = true
	err := t.q.PutUndoItem(ctx, enginesqlite.PutUndoItemParams{
		RunID: item.RunID, Seq: item.Seq, Plan: item.Plan, Outcome: optionalText(item.Outcome), Note: item.Note,
		RequestedAt: item.RequestedAt.UnixMicro(), EndedAt: microsPtr(item.EndedAt),
	})
	if err != nil {
		return fmt.Errorf("store the undo of %s: %w", stepName(item.RunID, item.Seq), err)
	}
	return nil
}

// ChangedUndo reports whether this Tx changed the undo of a run, or a step that an undo waits for: a
// compensation can be ready to run after it commits.
func (t *Tx) ChangedUndo() bool {
	return t.changedUndo
}

// UndoChanged says that the Tx changed a step that an undo waits for.
func (t *Tx) UndoChanged() {
	t.changedUndo = true
}

const (
	// maxUndoAttempts is how often a compensation that is safe to send again runs before the user
	// has to look at it.
	maxUndoAttempts = 3
	// undoGateTimeout is how long the gate of a compensation in doubt waits for a decision. The
	// user can still settle the item after it.
	undoGateTimeout = 24 * time.Hour
)

// LoseCompensation handles a compensation that ran, or may have run, and whose outcome is lost. It
// waits for an executor again when its policy says that the call is safe to send again, up to
// maxUndoAttempts times. Otherwise it is in doubt, with a gate for the user. In both cases it keeps
// the call id of the attempt, whose result can still come.
func (t *Tx) LoseCompensation(ctx context.Context, st *Step) error {
	original, err := t.Step(ctx, st.RunID, *st.CompensatesSeq)
	if err != nil {
		return err
	}
	if original.UndoSpec.Idempotent && st.Attempt < maxUndoAttempts {
		st.Status, st.ExecutorID, st.Error = StepStatusPending, nil, nil
		_, err = t.UpdateStep(ctx, st)
		return err
	}
	run, err := t.Run(ctx, st.RunID)
	if err != nil {
		return err
	}
	gate, err := t.InsertGate(ctx, &Gate{
		ProjectID: run.ProjectID, Kind: GateKindInDoubt, Status: GateStatusPending, RunID: st.RunID, Seq: st.Seq,
		OriginRunID: st.RunID, Server: st.Server, Tool: st.Tool, Input: st.Input,
		PolicyVersion: st.PolicyVersion, PolicyRule: st.PolicyRule,
		OnTimeout: GateTimeoutDeny, ExpiresAt: t.Now().Add(undoGateTimeout),
	})
	if err != nil {
		return err
	}
	st.Status, st.GateID = StepStatusInDoubt, &gate.ID
	_, err = t.UpdateStep(ctx, st)
	return err
}

// LoseCompensations is LoseCompensation for each one of an executor that is gone, after
// MarkInDoubt.
func (t *Tx) LoseCompensations(ctx context.Context, executorID string) error {
	rows, err := t.q.ListLostCompensations(ctx, &executorID)
	if err != nil {
		return fmt.Errorf("list the lost compensations of executor %q: %w", executorID, err)
	}
	steps, err := stepsFromRows(rows)
	if err != nil {
		return err
	}
	for i := range steps {
		if err := t.LoseCompensation(ctx, &steps[i]); err != nil {
			return err
		}
	}
	return nil
}

// RunningCompensation returns the compensation that the executor runs.
func (r reader) RunningCompensation(ctx context.Context, executorID string) (Step, error) {
	row, err := r.q.GetRunningCompensation(ctx, &executorID)
	if err != nil {
		return Step{}, rowErr(err, fmt.Sprintf("running compensation of executor %q", executorID))
	}
	return stepFromRow(&row)
}

// CompensationRuns returns the runs with a compensation that waits for an executor, or that the
// executor runs already, the oldest first.
func (r reader) CompensationRuns(ctx context.Context, executorID string) ([]uuid.UUID, error) {
	ids, err := r.q.ListCompensationRuns(ctx, &executorID)
	if err != nil {
		return nil, fmt.Errorf("list the runs with a waiting compensation: %w", err)
	}
	return ids, nil
}

// CompensationRuns returns the runs with a compensation that waits for an executor, or that the
// executor runs already, the oldest first.
func (s *Store) CompensationRuns(ctx context.Context, executorID string) ([]uuid.UUID, error) {
	return read(ctx, s, nil, func(r reader) ([]uuid.UUID, error) { return r.CompensationRuns(ctx, executorID) })
}

// SealUpstreams replaces each upstream hash that an older continua stored as it came by what seal
// makes of it. It returns how many there were.
func (t *Tx) SealUpstreams(ctx context.Context, seal func(hash string) string) (int, error) {
	rows, err := t.q.ListPlainUpstreams(ctx)
	if err != nil {
		return 0, fmt.Errorf("list the upstream hashes: %w", err)
	}
	for i := range rows {
		sealed := seal(*rows[i].UpstreamSha256)
		err := t.q.SetUpstreamHash(ctx, enginesqlite.SetUpstreamHashParams{ExecutorID: rows[i].ExecutorID, UpstreamSha256: &sealed})
		if err != nil {
			return 0, fmt.Errorf("seal the upstream hash of executor %q: %w", rows[i].ExecutorID, err)
		}
	}
	return len(rows), nil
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
func (r reader) RunExecutors(ctx context.Context, runID uuid.UUID) ([]Executor, error) {
	rows, err := r.q.ListRunExecutors(ctx, &runID)
	if err != nil {
		return nil, fmt.Errorf("list the executors of run %s: %w", runID, err)
	}
	return executorsFromRows(rows)
}

// RunExecutors returns the executors that the run is bound to or that ran a step of it, the
// first registered first.
func (s *Store) RunExecutors(ctx context.Context, runID uuid.UUID) ([]Executor, error) {
	return read(ctx, s, nil, func(r reader) ([]Executor, error) { return r.RunExecutors(ctx, runID) })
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
