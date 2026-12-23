package undo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
)

// Work is a compensation for an executor to run.
type Work struct {
	// Step is the compensation, which runs for the executor now.
	Step journal.Step
	Run  journal.Run
	Args json.RawMessage
}

// IdempotencyKey is the key that the executor sends upstream with the compensation. It is the same
// each time that the compensation runs.
func (w *Work) IdempotencyKey() string {
	return "undo:" + w.Step.RunID.String() + ":" + strconv.FormatInt(*w.Step.CompensatesSeq, 10)
}

// Poll waits until there is a compensation for the executor, and starts it. It returns nil when
// wait passes first, or the server stops. The executor asks again when the compensation has ended:
// until then it gets the same one, because the answer before can be lost.
//
// An executor gets a compensation only for one of these servers, and with the exact upstream and
// working directory that the run used (target). It can be of another project than the executor.
func Poll(
	ctx context.Context, engine *supervisor.Supervisor, executorID string, servers []string, wait time.Duration,
) (*Work, error) {
	reads, err := engine.Journal(ctx)
	if err != nil {
		return nil, err
	}
	executor, err := reads.Executor(ctx, executorID)
	if err != nil {
		return nil, err
	}
	if !engine.Polls(executorID) {
		return nil, fmt.Errorf("executor %q: %w", executorID, ErrNotAttached)
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		changes := engine.UndoChanges()
		runs, err := reads.CompensationRuns(ctx, executorID)
		if err != nil {
			return nil, err
		}
		if len(runs) > 0 {
			if work, err := take(ctx, engine, &executor, servers); work != nil || err != nil {
				return work, err
			}
		}
		select {
		case <-changes:
		case <-deadline.C:
			return nil, nil
		case <-engine.Stopping():
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// take starts the first compensation that the executor can run now.
func take(ctx context.Context, engine *supervisor.Supervisor, executor *journal.Executor, servers []string) (work *Work, err error) {
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		work = nil
		// In the transaction, as in a begin: a compensation of an executor that is gone would run forever.
		if engine.Liveness(executor.ID) != supervisor.LivenessLive {
			return fmt.Errorf("executor %q: %w", executor.ID, ErrNotAttached)
		}
		st, err := tx.RunningCompensation(ctx, executor.ID)
		if err == nil {
			work, err = workOf(ctx, tx, &st)
			return err
		}
		if !errors.Is(err, journal.ErrNotFound) {
			return err
		}
		runs, err := tx.CompensationRuns(ctx, executor.ID)
		if err != nil {
			return err
		}
		for _, id := range runs {
			if work, err = takeOf(ctx, tx, id, executor, servers); work != nil || err != nil {
				return err
			}
		}
		return nil
	})
	return work, err
}

// callIDs is the start of the call id of each attempt of the compensation.
func callIDs(st *journal.Step) string {
	return "undo:" + st.RunID.String() + ":" + strconv.FormatInt(st.Seq, 10) + ":"
}

// WasAttempt reports whether the call id is of an attempt of the compensation st before the last.
// While the last one runs, nothing of one before it counts.
func WasAttempt(st *journal.Step, clientCallID string) bool {
	return st.Kind == journal.StepKindUndo && st.ClientCallID != nil && st.Status != journal.StepStatusRunning && strings.HasPrefix(clientCallID, callIDs(st))
}

// takeOf starts the compensation of the first item that the plan of the run waits for, when the
// executor can run it.
func takeOf(ctx context.Context, tx *journal.Tx, runID uuid.UUID, executor *journal.Executor, servers []string) (*Work, error) {
	plan, err := current(ctx, tx, runID)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(plan.Items, func(i Item) bool { return i.State == StateRunning }) {
		return nil, nil // a later request can put items before the one that runs
	}
	i := slices.IndexFunc(plan.Items, func(i Item) bool { return i.open() })
	if i < 0 || plan.Items[i].State != StateQueued || plan.Items[i].Compensation == nil {
		return nil, nil
	}
	item := &plan.Items[i]
	ofRun, err := tx.RunExecutors(ctx, runID)
	if err != nil {
		return nil, err
	}
	want := target(ofRun, &item.Step)
	if want == nil || !want.fits(executor) || !slices.Contains(servers, item.Step.UndoSpec.Server) {
		return nil, nil
	}
	st := item.Compensation
	now, call := tx.Now(), callIDs(st)+uuid.NewString()
	st.Status, st.Attempt, st.StartedAt = journal.StepStatusRunning, st.Attempt+1, &now
	st.ClientCallID, st.ExecutorID, st.GateID = &call, &executor.ID, nil
	if *st, err = tx.UpdateStep(ctx, st); err != nil {
		return nil, err
	}
	work, err := workOf(ctx, tx, st)
	if err != nil {
		return nil, err
	}
	return work, openSpan(ctx, tx, item, work)
}

func workOf(ctx context.Context, tx *journal.Tx, st *journal.Step) (*Work, error) {
	run, err := tx.Run(ctx, st.RunID)
	if err != nil {
		return nil, err
	}
	args, err := tx.Value(ctx, *st.Input)
	if err != nil {
		return nil, err
	}
	return &Work{Step: *st, Run: run, Args: args}, nil
}

// End is how a compensation ended.
type End struct {
	// Output is the result, or nil for a call with an Error.
	Output  *journal.PreparedPayload
	IsError bool
	Error   *string
	// OutcomeUnknown is true for an Error that does not say whether the call ran.
	OutcomeUnknown bool
}

// Finish records the end of an attempt of the compensation st: of the last one, or, with before, of
// one before it, of which only a success counts. An End without an output and an error, and one for
// a compensation that has its result, changes nothing. A late one settles a compensation in
// doubt. When the user, or continua, went on without it, only a success still settles the item: the
// step is undone, so the compensation does not run again.
func Finish(ctx context.Context, tx *journal.Tx, run *journal.Run, st *journal.Step, end *End, before bool) (journal.Step, error) {
	if before && (end.Output == nil || end.IsError) {
		return *st, nil
	}
	switch st.Status {
	case journal.StepStatusCompleted:
		if !before || !st.IsError {
			return *st, nil
		}
	case journal.StepStatusRunning, journal.StepStatusInDoubt:
		if end.Output == nil && end.Error == nil {
			return *st, nil
		}
	case journal.StepStatusPending, journal.StepStatusFailed, journal.StepStatusAbandoned:
		if end.Output == nil || end.IsError {
			if end.OutcomeUnknown || end.Output == nil && end.Error == nil || !lastAttemptOpen(st) {
				return *st, nil
			}
			return dropAttempt(ctx, tx, st)
		}
		if err := dropSkip(ctx, tx, st); err != nil {
			return *st, err
		}
	}
	if end.OutcomeUnknown {
		if st.Status == journal.StepStatusInDoubt {
			return *st, nil // the caller sends it again
		}
		st.Error = end.Error
		err := tx.LoseCompensation(ctx, st)
		return *st, err
	}
	original, err := tx.Step(ctx, st.RunID, *st.CompensatesSeq)
	if err != nil {
		return journal.Step{}, err
	}
	now := tx.Now()
	st.Status, st.Error, st.IsError, st.EndedAt = journal.StepStatusFailed, end.Error, end.IsError, &now
	state := journal.UndoStateFailed
	var output journal.SpanPayload
	if end.Output != nil {
		ref, err := tx.PutPayload(ctx, end.Output)
		if err != nil {
			return journal.Step{}, err
		}
		st.Status, st.Output, output = journal.StepStatusCompleted, &ref, end.Output.SpanPayload()
		if !end.IsError {
			state = journal.UndoStateDone
		}
	}
	if state == journal.UndoStateFailed {
		st.DropAttempt() // it is known how this one ended
	}
	return settled(ctx, tx, run, &original, st, state, output)
}

// dropSkip takes back that the user skipped the undo of the step: it ran.
func dropSkip(ctx context.Context, tx *journal.Tx, st *journal.Step) error {
	item, err := tx.UndoItem(ctx, st.RunID, *st.CompensatesSeq)
	if err != nil || item.Outcome == nil || *item.Outcome != journal.UndoOutcomeSkipped {
		return err
	}
	item.Outcome, item.EndedAt = nil, nil
	return tx.PutUndoItem(ctx, &item)
}

// notSent is the error of a compensation that did not go upstream.
const notSent = "The undo did not run: it did not reach the MCP server."

// notSentAgain is the error of one in doubt whose last attempt did not go upstream.
const notSentAgain = "Nobody knows whether an earlier attempt of this undo ran. The last one did not reach the MCP server."

// NotSent records that the last attempt of the compensation st did not go upstream. That is a
// failure, unless an earlier attempt may have run: then the outcome is still unknown. The same
// request again changes nothing. reason is why it did not, or nil.
func NotSent(ctx context.Context, tx *journal.Tx, run *journal.Run, st *journal.Step, reason *string) (journal.Step, error) {
	if !lastAttemptOpen(st) || st.Status == journal.StepStatusInDoubt && st.Error != nil {
		return *st, nil // known already, or the executor said before that it was sent
	}
	switch st.Status {
	case journal.StepStatusRunning, journal.StepStatusInDoubt:
	default: // the user, or continua, went on without it
		return dropAttempt(ctx, tx, st)
	}
	st.DropAttempt()
	if st.RanAt != nil {
		message := notSentAgain
		st.Error = &message
		if st.Status == journal.StepStatusInDoubt {
			return tx.UpdateStep(ctx, st)
		}
		err := tx.LoseCompensation(ctx, st)
		return *st, err
	}
	original, err := tx.Step(ctx, st.RunID, *st.CompensatesSeq)
	if err != nil {
		return journal.Step{}, err
	}
	now, message := tx.Now(), notSent
	if reason != nil {
		message += " " + *reason
	}
	st.Status, st.Error, st.EndedAt = journal.StepStatusFailed, &message, &now
	return settled(ctx, tx, run, &original, st, journal.UndoStateFailed, journal.SpanPayload{})
}

// lastAttemptOpen reports whether nobody knows how the last attempt of the compensation ended.
func lastAttemptOpen(st *journal.Step) bool {
	return st.RanAt != nil && st.StartedAt != nil && st.RanAt.Equal(*st.StartedAt)
}

// dropAttempt records that the last attempt had no effect, and leaves the compensation as it is.
func dropAttempt(ctx context.Context, tx *journal.Tx, st *journal.Step) (journal.Step, error) {
	st.DropAttempt()
	return tx.UpdateStep(ctx, st)
}

// settled stores a compensation that ended, and what that makes of the undo of its step.
func settled(
	ctx context.Context, tx *journal.Tx, run *journal.Run, original, st *journal.Step, state journal.UndoState, output journal.SpanPayload,
) (journal.Step, error) {
	updated, err := tx.UpdateStep(ctx, st)
	if err != nil {
		return journal.Step{}, err
	}
	if err := cancelGate(ctx, tx, &updated); err != nil {
		return journal.Step{}, err
	}
	if err := setUndoState(ctx, tx, original, state); err != nil {
		return journal.Step{}, err
	}
	if err := closeSpan(ctx, tx, run, &updated, output); err != nil {
		return journal.Step{}, err
	}
	return updated, nil
}

// rejected is the error of a compensation in doubt whose gate a user rejected.
const rejected = "Nobody knows whether this undo ran, and it was rejected in Continua to run it again."

// Decided applies the decision on the gate of a compensation in doubt, and returns the gate. A gate
// of any other step comes back as it is: the call that waits on it claims the decision. An approval
// runs the compensation again, a supplied result says that it ran, and a rejection leaves the item
// for the user to settle.
func Decided(ctx context.Context, tx *journal.Tx, gate *journal.Gate) (journal.Gate, error) {
	st, err := tx.Step(ctx, gate.RunID, gate.Seq)
	if err != nil || st.Kind != journal.StepKindUndo {
		return *gate, err
	}
	if st.Status != journal.StepStatusInDoubt || st.GateID == nil || *st.GateID != gate.ID {
		return *gate, nil // the user settled the item, or its result came
	}
	original, err := tx.Step(ctx, st.RunID, *st.CompensatesSeq)
	if err != nil {
		return journal.Gate{}, err
	}
	if gate.Decision.Verdict == journal.GateVerdictApprove {
		err = queue(ctx, tx, &original, &st)
	} else {
		err = endDecided(ctx, tx, &original, &st, gate.Decision)
	}
	if err != nil || gate.Status == journal.GateStatusRejected {
		return *gate, err
	}
	return tx.UpdateGate(ctx, gate.ID, gate.Status, func(g *journal.Gate) {
		g.Status, g.ConsumedRunID, g.ConsumedSeq = journal.GateStatusConsumed, &st.RunID, &st.Seq
	})
}

func endDecided(ctx context.Context, tx *journal.Tx, original, st *journal.Step, d *journal.GateDecision) error {
	run, err := tx.Run(ctx, st.RunID)
	if err != nil {
		return err
	}
	now := tx.Now()
	st.EndedAt = &now
	if d.Verdict == journal.GateVerdictReject {
		message := rejected
		st.Status, st.Error = journal.StepStatusFailed, &message
		_, err = settled(ctx, tx, &run, original, st, journal.UndoStateFailed, journal.SpanPayload{})
		return err
	}
	value, err := tx.Value(ctx, *d.SuppliedOutput)
	if err != nil {
		return err
	}
	output, err := journal.PreparePayload(value)
	if err != nil {
		return err
	}
	st.Status, st.Output, st.Error = journal.StepStatusCompleted, d.SuppliedOutput, nil
	_, err = settled(ctx, tx, &run, original, st, journal.UndoStateDone, output.SpanPayload())
	return err
}

// The span statuses.
const (
	spanRunning   = "running"
	spanCompleted = "completed"
	spanFailed    = "failed"
)

// openSpan shows the compensation in the run's trace, under the span of the step that it undoes.
func openSpan(ctx context.Context, tx *journal.Tx, item *Item, work *Work) error {
	st, run := &work.Step, &work.Run
	input, err := journal.PreparePayload(work.Args)
	if err != nil {
		return err
	}
	metadata, err := json.Marshal(map[string]any{"engine": map[string]any{
		"run_id": st.RunID.String(), "seq": st.Seq, "step_key": st.StepKey, "kind": st.Kind, "effect": st.Effect,
		"compensates_seq": st.CompensatesSeq,
	}})
	if err != nil {
		return fmt.Errorf("encode the metadata of span %s: %w", st.SpanID, err)
	}
	state := journal.SpanState{Status: spanRunning, StartTime: *st.StartedAt}
	if err := tx.OpenStepSpan(ctx, &journal.StepSpan{
		ProjectID: run.ProjectID, TraceID: run.TraceID, SpanID: st.SpanID, ParentSpanID: &item.Step.SpanID,
		Name: *st.Server + "/" + *st.Tool, Type: "tool", Input: input.SpanPayload(), Metadata: metadata,
		Sequence: st.Seq, SpanState: state,
	}); err != nil {
		return err
	}
	// The span of an earlier attempt that failed has an end.
	return tx.UpdateStepSpan(ctx, run.TraceID, st.SpanID, &state)
}

func closeSpan(ctx context.Context, tx *journal.Tx, run *journal.Run, st *journal.Step, output journal.SpanPayload) error {
	span := journal.SpanState{
		Status: spanCompleted, StatusMessage: st.Error, StartTime: *st.StartedAt, EndTime: st.EndedAt, Output: output,
	}
	if st.IsError || st.Status == journal.StepStatusFailed {
		span.Status = spanFailed
	}
	return tx.UpdateStepSpan(ctx, run.TraceID, st.SpanID, &span)
}
