package journal

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/enginesqlite"
)

// StepKind is the kind of call that a step journals, or undo for a compensation.
type StepKind string

// The step kinds.
const (
	StepKindMCP   StepKind = "mcp"
	StepKindTool  StepKind = "tool"
	StepKindModel StepKind = "model"
	StepKindStep  StepKind = "step"
	StepKindUndo  StepKind = "undo"
)

// StepEffect is whether a call can change the world. An unknown effect counts as write.
type StepEffect string

// The step effects.
const (
	StepEffectRead  StepEffect = "read"
	StepEffectWrite StepEffect = "write"
)

// StepStatus is where a step is in its life.
type StepStatus string

// The step statuses.
const (
	StepStatusAwaitingGate StepStatus = "awaiting_gate"
	StepStatusRunning      StepStatus = "running"
	StepStatusCompleted    StepStatus = "completed"
	StepStatusFailed       StepStatus = "failed"
	// StepStatusInDoubt is a call that may have run, with no result.
	StepStatusInDoubt StepStatus = "in_doubt"
	// StepStatusReplayed is a step that served a recorded result.
	StepStatusReplayed StepStatus = "replayed"
	// StepStatusPending is a compensation that waits for an executor.
	StepStatusPending StepStatus = "pending"
	// StepStatusAbandoned is a call that its caller gave up before it went upstream.
	StepStatusAbandoned StepStatus = "abandoned"
	// StepStatusSuperseded is a step whose gate a retried call took over.
	StepStatusSuperseded StepStatus = "superseded"
)

// UndoState is where a step's compensation is.
type UndoState string

// The undo states.
const (
	UndoStateNone         UndoState = "none"
	UndoStateAvailable    UndoState = "available"
	UndoStateManual       UndoState = "manual"
	UndoStateIrreversible UndoState = "irreversible"
	UndoStateQueued       UndoState = "queued"
	UndoStateDone         UndoState = "done"
	UndoStateFailed       UndoState = "failed"
)

// Step is one journaled call of a run.
type Step struct {
	RunID uuid.UUID
	// Seq is the order of begin in the run, from 1.
	Seq int64
	// StepKey is "{server}/{tool}:{args_hash[0:16]}#{occurrence}" or
	// "{step_name}#{occurrence}", unique in the run.
	StepKey string
	// PassID is the caller's pass over the run that last took the step, and Occurrence
	// the number it counted. A compensation has neither.
	PassID     *string
	Occurrence *int64
	Kind       StepKind
	Server     *string
	Tool       *string
	StepName   *string
	ArgsHash   *string
	Effect     StepEffect
	Status     StepStatus
	Input      *PayloadRef
	// EffectiveInput is the arguments that went upstream, when a human edited them at a
	// gate.
	EffectiveInput *PayloadRef
	Output         *PayloadRef
	IsError        bool
	Error          *string
	Attempt        int64
	ClientCallID   *string
	JSONRPCID      *string
	ExecutorID     *string
	// SourceRunID and SourceSeq name the recorded step whose result a replayed step
	// served.
	SourceRunID *uuid.UUID
	SourceSeq   *int64
	// Resumed is true when a new pass of the run got this step's recorded result.
	Resumed bool
	// Diverged is true for a model step whose call differed from the recorded one.
	Diverged bool
	GateID   *uuid.UUID
	// CompensatesSeq is, for an undo step, the step that it compensates.
	CompensatesSeq *int64
	// CompletionOrder is the order in which the run's steps completed, from 1. Undo runs
	// in reverse of it.
	CompletionOrder *int64
	UndoState       UndoState
	// UndoSpec is the compensator call, resolved when the step completes.
	UndoSpec      json.RawMessage
	PolicyVersion *int64
	PolicyRule    *string
	// SpanID is the external id of the step's span.
	SpanID    string
	StartedAt *time.Time
	EndedAt   *time.Time
}

// InsertStep inserts st as its run's next step: it sets Seq to the run's next seq, and
// gives a completed step the run's next completion order.
func (t *Tx) InsertStep(ctx context.Context, st *Step) (Step, error) {
	seq, err := t.q.NextStepSeq(ctx, st.RunID)
	if err != nil {
		return Step{}, fmt.Errorf("next step seq of run %s: %w", st.RunID, err)
	}
	completionOrder, err := t.completionOrder(ctx, st)
	if err != nil {
		return Step{}, err
	}
	var c codec
	params := enginesqlite.InsertStepParams{
		RunID:             st.RunID,
		Seq:               seq,
		StepKey:           st.StepKey,
		PassID:            st.PassID,
		Occurrence:        st.Occurrence,
		Kind:              string(st.Kind),
		Server:            st.Server,
		Tool:              st.Tool,
		StepName:          st.StepName,
		ArgsHash:          st.ArgsHash,
		Effect:            string(st.Effect),
		Status:            string(st.Status),
		InputRef:          c.encode(st.Input),
		EffectiveInputRef: c.encode(st.EffectiveInput),
		OutputRef:         c.encode(st.Output),
		IsError:           flag(st.IsError),
		Error:             st.Error,
		Attempt:           st.Attempt,
		ClientCallID:      st.ClientCallID,
		JsonrpcID:         st.JSONRPCID,
		ExecutorID:        st.ExecutorID,
		SourceRunID:       st.SourceRunID,
		SourceSeq:         st.SourceSeq,
		Resumed:           flag(st.Resumed),
		Diverged:          flag(st.Diverged),
		GateID:            st.GateID,
		CompensatesSeq:    st.CompensatesSeq,
		CompletionOrder:   completionOrder,
		UndoState:         string(st.UndoState),
		UndoSpec:          c.encode(st.UndoSpec),
		PolicyVersion:     st.PolicyVersion,
		PolicyRule:        st.PolicyRule,
		SpanID:            st.SpanID,
		StartedAt:         microsPtr(st.StartedAt),
		EndedAt:           microsPtr(st.EndedAt),
	}
	if c.err != nil {
		return Step{}, fmt.Errorf("encode step %q of run %s: %w", st.StepKey, st.RunID, c.err)
	}
	row, err := t.q.InsertStep(ctx, params)
	if err != nil {
		return Step{}, fmt.Errorf("insert step %q of run %s: %w", st.StepKey, st.RunID, err)
	}
	return stepFromRow(&row)
}

// UpdateStep writes the fields of st that change after a step begins: PassID,
// Occurrence, Status, EffectiveInput, Output, IsError, Error, Attempt, ClientCallID,
// JSONRPCID, ExecutorID, SourceRunID, SourceSeq, Resumed, Diverged, GateID,
// CompletionOrder, UndoState, UndoSpec, PolicyVersion, PolicyRule, StartedAt and
// EndedAt. A completed step without a completion order gets the run's next one.
func (t *Tx) UpdateStep(ctx context.Context, st *Step) (Step, error) {
	completionOrder, err := t.completionOrder(ctx, st)
	if err != nil {
		return Step{}, err
	}
	var c codec
	params := enginesqlite.UpdateStepParams{
		RunID:             st.RunID,
		Seq:               st.Seq,
		PassID:            st.PassID,
		Occurrence:        st.Occurrence,
		Status:            string(st.Status),
		EffectiveInputRef: c.encode(st.EffectiveInput),
		OutputRef:         c.encode(st.Output),
		IsError:           flag(st.IsError),
		Error:             st.Error,
		Attempt:           st.Attempt,
		ClientCallID:      st.ClientCallID,
		JsonrpcID:         st.JSONRPCID,
		ExecutorID:        st.ExecutorID,
		SourceRunID:       st.SourceRunID,
		SourceSeq:         st.SourceSeq,
		Resumed:           flag(st.Resumed),
		Diverged:          flag(st.Diverged),
		GateID:            st.GateID,
		CompletionOrder:   completionOrder,
		UndoState:         string(st.UndoState),
		UndoSpec:          c.encode(st.UndoSpec),
		PolicyVersion:     st.PolicyVersion,
		PolicyRule:        st.PolicyRule,
		StartedAt:         microsPtr(st.StartedAt),
		EndedAt:           microsPtr(st.EndedAt),
	}
	if c.err != nil {
		return Step{}, fmt.Errorf("encode step %d of run %s: %w", st.Seq, st.RunID, c.err)
	}
	row, err := t.q.UpdateStep(ctx, params)
	if err != nil {
		return Step{}, rowErr(err, stepName(st.RunID, st.Seq))
	}
	return stepFromRow(&row)
}

// completionOrder returns the completion order to store for st: the one that it has, or
// the run's next one when it completes.
func (t *Tx) completionOrder(ctx context.Context, st *Step) (*int64, error) {
	if st.Status != StepStatusCompleted || st.CompletionOrder != nil {
		return st.CompletionOrder, nil
	}
	next, err := t.q.NextCompletionOrder(ctx, st.RunID)
	if err != nil {
		return nil, fmt.Errorf("next completion order of run %s: %w", st.RunID, err)
	}
	return &next, nil
}

// Step returns the run's step with this seq.
func (r reader) Step(ctx context.Context, runID uuid.UUID, seq int64) (Step, error) {
	row, err := r.q.GetStep(ctx, enginesqlite.GetStepParams{RunID: runID, Seq: seq})
	if err != nil {
		return Step{}, rowErr(err, stepName(runID, seq))
	}
	return stepFromRow(&row)
}

// StepByClientCallID returns the run's step that the caller's call with this id began
// or took over.
func (r reader) StepByClientCallID(ctx context.Context, runID uuid.UUID, clientCallID string) (Step, error) {
	row, err := r.q.GetStepByClientCallID(ctx, enginesqlite.GetStepByClientCallIDParams{
		RunID: runID, ClientCallID: &clientCallID,
	})
	if err != nil {
		return Step{}, rowErr(err, fmt.Sprintf("step of run %s for call %q", runID, clientCallID))
	}
	return stepFromRow(&row)
}

// StepByKey returns the run's step with this step key.
func (r reader) StepByKey(ctx context.Context, runID uuid.UUID, stepKey string) (Step, error) {
	row, err := r.q.GetStepByKey(ctx, enginesqlite.GetStepByKeyParams{RunID: runID, StepKey: stepKey})
	if err != nil {
		return Step{}, rowErr(err, fmt.Sprintf("step %q of run %s", stepKey, runID))
	}
	return stepFromRow(&row)
}

// NextStepKey returns the run's next free step key for a call key: calls with the same
// key get the numbers 1, 2, 3 in the order in which their steps begin.
func (r reader) NextStepKey(ctx context.Context, runID uuid.UUID, callKey string) (string, error) {
	from, to := stepKeys(callKey)
	n, err := r.q.CountStepsInKeyRange(ctx, enginesqlite.CountStepsInKeyRangeParams{RunID: runID, FromKey: from, ToKey: to})
	if err != nil {
		return "", fmt.Errorf("count the steps %q of run %s: %w", callKey, runID, err)
	}
	return from + strconv.FormatInt(n+1, 10), nil
}

// StepsByOccurrence returns the run's steps with this call key and occurrence, in seq
// order: the same call in the passes of the run.
func (r reader) StepsByOccurrence(ctx context.Context, runID uuid.UUID, callKey string, occurrence int64) ([]Step, error) {
	from, to := stepKeys(callKey)
	rows, err := r.q.ListStepsByOccurrence(ctx, enginesqlite.ListStepsByOccurrenceParams{
		RunID: runID, Occurrence: &occurrence, FromKey: from, ToKey: to,
	})
	if err != nil {
		return nil, fmt.Errorf("list call %d of %q in run %s: %w", occurrence, callKey, runID, err)
	}
	return stepsWithCallKey(rows, callKey)
}

// StepsInDoubt returns the run's in_doubt steps with this call key, in seq order.
func (r reader) StepsInDoubt(ctx context.Context, runID uuid.UUID, callKey string) ([]Step, error) {
	from, to := stepKeys(callKey)
	rows, err := r.q.ListStepsInDoubt(ctx, enginesqlite.ListStepsInDoubtParams{RunID: runID, FromKey: from, ToKey: to})
	if err != nil {
		return nil, fmt.Errorf("list the steps %q of run %s in doubt: %w", callKey, runID, err)
	}
	return stepsWithCallKey(rows, callKey)
}

// stepKeys returns the range [from, to) that holds the step keys of a call key. It also
// holds those of a longer call key, because the name of an SDK step can have a "#":
// stepsWithCallKey drops them.
func stepKeys(callKey string) (from, to string) {
	return callKey + "#", callKey + "$" // "$" follows "#"
}

func stepsWithCallKey(rows []enginesqlite.EngineStep, callKey string) ([]Step, error) {
	rows = slices.DeleteFunc(rows, func(row enginesqlite.EngineStep) bool {
		return strings.LastIndexByte(row.StepKey, '#') != len(callKey)
	})
	return stepsFromRows(rows)
}

// TakeCall records that a later pass takes the step over from the call that holds it, so
// TakenStep still finds it for that call. The caller then gives the step to the new call
// with UpdateStep.
func (t *Tx) TakeCall(ctx context.Context, st *Step) error {
	if err := t.q.InsertTakenCall(ctx, enginesqlite.InsertTakenCallParams{
		RunID: st.RunID, ClientCallID: *st.ClientCallID, Seq: st.Seq,
	}); err != nil {
		return fmt.Errorf("take %s from call %q: %w", stepName(st.RunID, st.Seq), *st.ClientCallID, err)
	}
	return nil
}

// TakenStep returns the run's step that the call with this id had until a later pass took
// it over.
func (r reader) TakenStep(ctx context.Context, runID uuid.UUID, clientCallID string) (Step, error) {
	row, err := r.q.GetTakenStep(ctx, enginesqlite.GetTakenStepParams{RunID: runID, ClientCallID: clientCallID})
	if err != nil {
		return Step{}, rowErr(err, fmt.Sprintf("step of run %s that call %q had", runID, clientCallID))
	}
	return stepFromRow(&row)
}

// RunningExecutors returns the executors that have a running write step.
func (t *Tx) RunningExecutors(ctx context.Context) ([]string, error) {
	ids, err := t.q.ListRunningExecutors(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the executors with running steps: %w", err)
	}
	return ids, nil
}

// MarkInDoubt marks the running write steps of an executor that is gone in_doubt, and
// returns their number: each call may have run, and its result is lost. A nil executorID
// selects the steps that no executor ran, the calls that the server itself sent
// upstream. Running read steps stay running: a read that runs again does no harm, so it
// needs no decision (#591).
func (t *Tx) MarkInDoubt(ctx context.Context, executorID *string) (int64, error) {
	marked, err := t.q.MarkStepsInDoubt(ctx, executorID)
	if err != nil {
		return 0, fmt.Errorf("mark the running steps of a gone executor in doubt: %w", err)
	}
	return marked, nil
}

// StepCounts is the number of a run's steps.
type StepCounts struct {
	Total int
	// Failed counts the steps that failed or returned an error result.
	Failed  int
	InDoubt int
}

// countSteps returns the step counts of each of the runs that has a step.
func (r reader) countSteps(ctx context.Context, runIDs []uuid.UUID) (map[uuid.UUID]StepCounts, error) {
	rows, err := r.q.CountRunSteps(ctx, runIDs)
	if err != nil {
		return nil, fmt.Errorf("count the steps of %d runs: %w", len(runIDs), err)
	}
	counts := make(map[uuid.UUID]StepCounts, len(rows))
	for _, row := range rows {
		counts[row.RunID] = StepCounts{Total: int(row.Total), Failed: int(row.Failed), InDoubt: int(row.InDoubt)}
	}
	return counts, nil
}

// runSteps returns the run's steps in seq order.
func (r reader) runSteps(ctx context.Context, runID uuid.UUID) ([]Step, error) {
	rows, err := r.q.ListRunSteps(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("list the steps of run %s: %w", runID, err)
	}
	return stepsFromRows(rows)
}

func stepsFromRows(rows []enginesqlite.EngineStep) ([]Step, error) {
	steps := make([]Step, 0, len(rows))
	for i := range rows {
		st, err := stepFromRow(&rows[i])
		if err != nil {
			return nil, err
		}
		steps = append(steps, st)
	}
	return steps, nil
}

func stepFromRow(row *enginesqlite.EngineStep) (Step, error) {
	st := Step{
		RunID:           row.RunID,
		Seq:             row.Seq,
		StepKey:         row.StepKey,
		PassID:          row.PassID,
		Occurrence:      row.Occurrence,
		Kind:            StepKind(row.Kind),
		Server:          row.Server,
		Tool:            row.Tool,
		StepName:        row.StepName,
		ArgsHash:        row.ArgsHash,
		Effect:          StepEffect(row.Effect),
		Status:          StepStatus(row.Status),
		IsError:         row.IsError != 0,
		Error:           row.Error,
		Attempt:         row.Attempt,
		ClientCallID:    row.ClientCallID,
		JSONRPCID:       row.JsonrpcID,
		ExecutorID:      row.ExecutorID,
		SourceRunID:     row.SourceRunID,
		SourceSeq:       row.SourceSeq,
		Resumed:         row.Resumed != 0,
		Diverged:        row.Diverged != 0,
		GateID:          row.GateID,
		CompensatesSeq:  row.CompensatesSeq,
		CompletionOrder: row.CompletionOrder,
		UndoState:       UndoState(row.UndoState),
		PolicyVersion:   row.PolicyVersion,
		PolicyRule:      row.PolicyRule,
		SpanID:          row.SpanID,
		StartedAt:       fromMicrosPtr(row.StartedAt),
		EndedAt:         fromMicrosPtr(row.EndedAt),
	}
	var c codec
	c.decode(row.InputRef, &st.Input)
	c.decode(row.EffectiveInputRef, &st.EffectiveInput)
	c.decode(row.OutputRef, &st.Output)
	c.decode(row.UndoSpec, &st.UndoSpec)
	if c.err != nil {
		return Step{}, fmt.Errorf("decode %s: %w", stepName(row.RunID, row.Seq), c.err)
	}
	return st, nil
}

func stepName(runID uuid.UUID, seq int64) string {
	return "step " + strconv.FormatInt(seq, 10) + " of run " + runID.String()
}
