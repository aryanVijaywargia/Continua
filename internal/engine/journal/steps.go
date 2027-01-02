package journal

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

// UndoSpec is how to undo a completed write, with all that its undo needs without the policy.
type UndoSpec struct {
	// Server and Tool name the compensator call. They are also there when its arguments could
	// not be filled. Without them, Instruction, Reason or UndoStateIrreversible says it all.
	Server string `json:"server,omitempty"`
	Tool   string `json:"tool,omitempty"`
	// Args are the arguments of the compensator, for UndoStateAvailable.
	Args *PayloadRef `json:"args,omitempty"`
	// Idempotent is true when the policy says that the compensator is safe to send again.
	Idempotent bool `json:"idempotent"`
	// Instruction is the text of the policy for the user who undoes the call by hand.
	Instruction string `json:"instruction,omitempty"`
	// Reason is why Continua cannot undo the call itself, although the policy can say how.
	Reason string `json:"reason,omitempty"`
	// PolicyVersion and PolicyRule say where the undo comes from. PolicyRule is "" when no
	// single rule could be found.
	PolicyVersion int64  `json:"policy_version"`
	PolicyRule    string `json:"policy_rule,omitempty"`
}

// Step is one journaled call of a run.
type Step struct {
	RunID uuid.UUID
	// Seq is the order of begin in the run, from 1.
	Seq int64
	// StepKey is "{server}/{tool}:{args_hash[0:16]}#{occurrence}" or
	// "{step_name}#{occurrence}", unique in the run.
	StepKey string
	// PassID is the pass over the run that last took the step, which is one life of an agent,
	// and Occurrence the number that the caller counted. A compensation has neither.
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
	// ExecutorID is the executor that has the step: the one that runs it, or that got its result
	// last.
	ExecutorID *string
	// RanExecutorID and RanAt are the executor and the start of the last attempt that can have
	// run. InsertStep and UpdateStep set them for a step that starts to run, and DropAttempt goes
	// back to the attempt before.
	RanExecutorID *string
	RanAt         *time.Time
	ranBefore     attempt
	// SourceRunID and SourceSeq name the recorded step whose result a replayed step
	// served, or that a use_recorded decision on the step's gate chose. The step consumes it.
	SourceRunID *uuid.UUID
	SourceSeq   *int64
	// Resumed is true when a new pass of the run got this step's recorded result.
	Resumed bool
	// Diverged is true for a model step whose call differed from the recorded one, and for
	// a step with a name that a new pass called with other arguments.
	Diverged bool
	GateID   *uuid.UUID
	// CompensatesSeq is, for an undo step, the step that it compensates.
	CompensatesSeq *int64
	// CompletionOrder is the order in which the run's steps completed, from 1. Undo runs
	// in reverse of it.
	CompletionOrder *int64
	UndoState       UndoState
	// UndoSpec is how to undo the step, or nil for UndoStateNone. It is fixed when the step
	// completes: a later policy does not change it.
	UndoSpec      *UndoSpec
	PolicyVersion *int64
	PolicyRule    *string
	// SpanID is the external id of the step's span.
	SpanID    string
	StartedAt *time.Time
	EndedAt   *time.Time
}

// CallName returns the name of the step's call, which its span has too.
func (st *Step) CallName() string {
	switch {
	case st.StepName != nil:
		return *st.StepName
	case st.Server != nil && st.Tool != nil:
		return *st.Server + "/" + *st.Tool
	case st.Tool != nil:
		return *st.Tool
	}
	return string(st.Kind)
}

// attempt is one time that a step ran, or can have run.
type attempt struct {
	executorID *string
	at         *time.Time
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
	ran, before := st.attempts()
	params := enginesqlite.InsertStepParams{
		RunID:               st.RunID,
		Seq:                 seq,
		StepKey:             st.StepKey,
		PassID:              st.PassID,
		Occurrence:          st.Occurrence,
		Kind:                string(st.Kind),
		Server:              st.Server,
		Tool:                st.Tool,
		StepName:            st.StepName,
		ArgsHash:            st.ArgsHash,
		Effect:              string(st.Effect),
		Status:              string(st.Status),
		InputRef:            c.encode(st.Input),
		EffectiveInputRef:   c.encode(st.EffectiveInput),
		OutputRef:           c.encode(st.Output),
		IsError:             flag(st.IsError),
		Error:               st.Error,
		Attempt:             st.Attempt,
		ClientCallID:        st.ClientCallID,
		JsonrpcID:           st.JSONRPCID,
		ExecutorID:          st.ExecutorID,
		SourceRunID:         st.SourceRunID,
		SourceSeq:           st.SourceSeq,
		Resumed:             flag(st.Resumed),
		Diverged:            flag(st.Diverged),
		GateID:              st.GateID,
		CompensatesSeq:      st.CompensatesSeq,
		CompletionOrder:     completionOrder,
		UndoState:           string(st.UndoState),
		UndoSpec:            c.encode(st.UndoSpec),
		PolicyVersion:       st.PolicyVersion,
		PolicyRule:          st.PolicyRule,
		SpanID:              st.SpanID,
		StartedAt:           microsPtr(st.StartedAt),
		EndedAt:             microsPtr(st.EndedAt),
		RanExecutorID:       ran.executorID,
		RanAt:               microsPtr(ran.at),
		RanBeforeExecutorID: before.executorID,
		RanBeforeAt:         microsPtr(before.at),
	}
	if c.err != nil {
		return Step{}, fmt.Errorf("encode step %q of run %s: %w", st.StepKey, st.RunID, c.err)
	}
	t.changedUndo = t.changedUndo || st.Kind == StepKindUndo
	if err := t.q.InsertStep(ctx, params); err != nil {
		return Step{}, fmt.Errorf("insert step %q of run %s: %w", st.StepKey, st.RunID, err)
	}
	// The row is what the query bound. To read its 40 columns back costs as much as some of the
	// lookups of a call.
	row := enginesqlite.EngineStep(params)
	return stepFromRow(&row)
}

// UpdateStep writes the fields of st that change after a step begins: PassID,
// Occurrence, ArgsHash, Effect, Status, Input, EffectiveInput, Output, IsError, Error,
// Attempt, ClientCallID, JSONRPCID, ExecutorID, SourceRunID, SourceSeq, Resumed,
// Diverged, GateID, CompletionOrder, UndoState, UndoSpec, PolicyVersion, PolicyRule,
// StartedAt and EndedAt. A completed step without a completion order gets the run's next
// one.
func (t *Tx) UpdateStep(ctx context.Context, st *Step) (Step, error) {
	completionOrder, err := t.completionOrder(ctx, st)
	if err != nil {
		return Step{}, err
	}
	var c codec
	ran, before := st.attempts()
	params := enginesqlite.UpdateStepParams{
		RunID:               st.RunID,
		Seq:                 st.Seq,
		PassID:              st.PassID,
		Occurrence:          st.Occurrence,
		ArgsHash:            st.ArgsHash,
		Effect:              string(st.Effect),
		Status:              string(st.Status),
		InputRef:            c.encode(st.Input),
		EffectiveInputRef:   c.encode(st.EffectiveInput),
		OutputRef:           c.encode(st.Output),
		IsError:             flag(st.IsError),
		Error:               st.Error,
		Attempt:             st.Attempt,
		ClientCallID:        st.ClientCallID,
		JsonrpcID:           st.JSONRPCID,
		ExecutorID:          st.ExecutorID,
		SourceRunID:         st.SourceRunID,
		SourceSeq:           st.SourceSeq,
		Resumed:             flag(st.Resumed),
		Diverged:            flag(st.Diverged),
		GateID:              st.GateID,
		CompletionOrder:     completionOrder,
		UndoState:           string(st.UndoState),
		UndoSpec:            c.encode(st.UndoSpec),
		PolicyVersion:       st.PolicyVersion,
		PolicyRule:          st.PolicyRule,
		StartedAt:           microsPtr(st.StartedAt),
		EndedAt:             microsPtr(st.EndedAt),
		RanExecutorID:       ran.executorID,
		RanAt:               microsPtr(ran.at),
		RanBeforeExecutorID: before.executorID,
		RanBeforeAt:         microsPtr(before.at),
	}
	if c.err != nil {
		return Step{}, fmt.Errorf("encode step %d of run %s: %w", st.Seq, st.RunID, c.err)
	}
	t.changedUndo = t.changedUndo || st.Kind == StepKindUndo
	row, err := t.q.UpdateStep(ctx, params)
	if err != nil {
		return Step{}, rowErr(err, stepName(st.RunID, st.Seq))
	}
	return stepFromRow(&row)
}

// EndStep stores the end of a call that went upstream: the status, the output, the error, the undo
// and the end time of st. st is otherwise as this transaction read it, because EndStep does not
// store its other fields, and it is no compensation (UpdateStep).
func (t *Tx) EndStep(ctx context.Context, st *Step) (Step, error) {
	completionOrder, err := t.completionOrder(ctx, st)
	if err != nil {
		return Step{}, err
	}
	var c codec
	params := enginesqlite.EndStepParams{
		RunID:           st.RunID,
		Seq:             st.Seq,
		Status:          string(st.Status),
		OutputRef:       c.encode(st.Output),
		IsError:         flag(st.IsError),
		Error:           st.Error,
		CompletionOrder: completionOrder,
		UndoState:       string(st.UndoState),
		UndoSpec:        c.encode(st.UndoSpec),
		EndedAt:         microsPtr(st.EndedAt),
	}
	if c.err != nil {
		return Step{}, fmt.Errorf("encode the end of step %d of run %s: %w", st.Seq, st.RunID, c.err)
	}
	updated, err := t.q.EndStep(ctx, params)
	if err != nil {
		return Step{}, rowErr(err, stepName(st.RunID, st.Seq))
	}
	if updated == 0 {
		return Step{}, fmt.Errorf("%s: %w", stepName(st.RunID, st.Seq), ErrNotFound)
	}
	stored := *st
	stored.CompletionOrder = completionOrder
	return stored, nil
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

// Step returns the run's step with this seq.
func (s *Store) Step(ctx context.Context, runID uuid.UUID, seq int64) (Step, error) {
	return read(ctx, s, fmt.Errorf("%s: %w", stepName(runID, seq), ErrNotFound), func(r reader) (Step, error) {
		return r.Step(ctx, runID, seq)
	})
}

// ProjectStep returns the step with this seq of the project's run.
func (s *Store) ProjectStep(ctx context.Context, projectID, runID uuid.UUID, seq int64) (Step, error) {
	return read(ctx, s, fmt.Errorf("%s: %w", stepName(runID, seq), ErrNotFound), func(r reader) (Step, error) {
		if _, err := r.q.GetProjectRun(ctx, enginesqlite.GetProjectRunParams{ID: runID, ProjectID: projectID}); err != nil {
			return Step{}, rowErr(err, "run "+runID.String())
		}
		return r.Step(ctx, runID, seq)
	})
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

// StepsOfCall returns the steps that the call with this id of the executor holds, in any run.
func (r reader) StepsOfCall(ctx context.Context, executorID, clientCallID string) ([]Step, error) {
	rows, err := r.q.ListStepsOfCall(ctx, enginesqlite.ListStepsOfCallParams{
		ClientCallID: &clientCallID, ExecutorID: &executorID,
	})
	if err != nil {
		return nil, fmt.Errorf("list the steps of call %q of executor %q: %w", clientCallID, executorID, err)
	}
	return stepsFromRows(rows)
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

// PassCall is a call of a pass, for which the journal looks up the steps of earlier passes.
type PassCall struct {
	RunID  uuid.UUID
	PassID string
	// Key is the call key: a step key without its number.
	Key      string
	Kind     StepKind
	Server   *string
	Tool     *string
	StepName *string
	ArgsHash string
}

// StepsByOccurrence returns the steps with the key of the call and this occurrence, in seq
// order: the same call in the other passes of the run. It leaves out the steps that the
// pass had before.
func (r reader) StepsByOccurrence(ctx context.Context, c *PassCall, occurrence int64) ([]Step, error) {
	from, to := stepKeys(c.Key)
	rows, err := r.q.ListStepsByOccurrence(ctx, enginesqlite.ListStepsByOccurrenceParams{
		RunID: c.RunID, Occurrence: &occurrence, FromKey: from, ToKey: to, PassID: &c.PassID,
	})
	if err != nil {
		return nil, fmt.Errorf("list call %d of %q in run %s: %w", occurrence, c.Key, c.RunID, err)
	}
	return stepsWithCallKey(rows, c.Key)
}

// NextPassWithOutcomes returns the first pass after this one, in the order of their ids, that
// has a step of the run with a result or an error. It returns ErrNotFound after the last.
func (r reader) NextPassWithOutcomes(ctx context.Context, runID uuid.UUID, after string) (string, error) {
	id, err := r.q.NextPassWithOutcomes(ctx, enginesqlite.NextPassWithOutcomesParams{RunID: runID, AfterPassID: &after})
	if err != nil {
		return "", rowErr(err, fmt.Sprintf("pass with outcomes of run %s after %q", runID, after))
	}
	return id, nil
}

// OldestOutcome returns the oldest step with a result or an error for the call that another
// pass left, at any occurrence and with the same arguments. It leaves out the steps that the
// pass of the call had before.
func (r reader) OldestOutcome(ctx context.Context, c *PassCall, passID string) (Step, error) {
	row, err := r.q.GetOldestOutcome(ctx, enginesqlite.GetOldestOutcomeParams{
		RunID: c.RunID, FromPassID: &passID, Kind: string(c.Kind),
		Server: c.Server, Tool: c.Tool, StepName: c.StepName, ArgsHash: &c.ArgsHash, PassID: c.PassID,
	})
	if err != nil {
		return Step{}, rowErr(err, fmt.Sprintf("outcome for %q of pass %q in run %s", c.Key, passID, c.RunID))
	}
	return stepFromRow(&row)
}

// called is what the call names, without its arguments. Unlike a call key, no two calls
// share it.
func (c *PassCall) called() (string, error) {
	called, err := json.Marshal([]any{c.Kind, c.Server, c.Tool, c.StepName})
	if err != nil {
		return "", fmt.Errorf("encode what %q calls: %w", c.Key, err)
	}
	return string(called), nil
}

// KeepPassCall records for Began that the pass began the step itself, or for GivenAway that
// its call got the outcome of the step, which has other arguments, or waits for it.
func (t *Tx) KeepPassCall(ctx context.Context, c *PassCall, st *Step, began bool) error {
	called, err := c.called()
	if err != nil {
		return err
	}
	err = t.q.InsertPassCall(ctx, enginesqlite.InsertPassCallParams{
		RunID: c.RunID, PassID: c.PassID, Called: called, Began: flag(began), ArgsHash: *st.ArgsHash, Seq: st.Seq,
	})
	if err != nil {
		return fmt.Errorf("keep %s for pass %q: %w", stepName(st.RunID, st.Seq), c.PassID, err)
	}
	return nil
}

// Keying is what decides which arguments the call keys of a run leave out: its policy version, and
// for MCP calls Run.MCPIgnoreArgs, with false for nil. Hashes of calls can be compared only when both
// left out the same ones.
type Keying struct {
	PolicyVersion int64 // 0 without a policy
	MCP           bool
}

// Keying returns the one of the run.
func (r *Run) Keying() Keying {
	k := Keying{MCP: r.MCPIgnoreArgs != nil && *r.MCPIgnoreArgs}
	if r.PolicyVersion != nil {
		k.PolicyVersion = *r.PolicyVersion
	}
	return k
}

// OtherKeyings returns those of the other runs in which the pass began a call of the same tool or
// name as c, with any arguments.
func (r reader) OtherKeyings(ctx context.Context, c *PassCall) ([]Keying, error) {
	called, err := c.called()
	if err != nil {
		return nil, err
	}
	rows, err := r.q.ListOtherKeyingsOfPass(ctx, enginesqlite.ListOtherKeyingsOfPassParams{
		PassID: c.PassID, Called: called, RunID: c.RunID,
	})
	if err != nil {
		return nil, fmt.Errorf("list the keyings of the other runs of pass %q: %w", c.PassID, err)
	}
	var keyings []Keying
	for _, row := range rows {
		// Two different rows can be one keying: a run without an MCP call has none yet.
		keying := (&Run{PolicyVersion: row.PolicyVersion, MCPIgnoreArgs: boolPtr(row.McpIgnoreArgs)}).Keying()
		if !slices.Contains(keyings, keying) {
			keyings = append(keyings, keying)
		}
	}
	return keyings, nil
}

// OtherRunsOfCall returns the newest runs, of any project and without the run of the call, in which
// the pass began an equal call.
func (r reader) OtherRunsOfCall(ctx context.Context, c *PassCall) ([]uuid.UUID, error) {
	called, err := c.called()
	if err != nil {
		return nil, err
	}
	runs, err := r.q.ListOtherRunsOfCall(ctx, enginesqlite.ListOtherRunsOfCallParams{
		RunID: c.RunID, PassID: c.PassID, Called: called, ArgsHash: c.ArgsHash,
	})
	if err != nil {
		return nil, fmt.Errorf("list the other runs of %q of pass %q: %w", c.Key, c.PassID, err)
	}
	return runs, nil
}

// DropPassCall takes back what KeepPassCall recorded for the pass: for began, of a step that it
// began and then abandoned, and otherwise of a step whose own call came after all. It changes
// nothing when there is no such record.
func (t *Tx) DropPassCall(ctx context.Context, passID string, st *Step, began bool) error {
	c := &PassCall{Kind: st.Kind, Server: st.Server, Tool: st.Tool, StepName: st.StepName}
	called, err := c.called()
	if err != nil {
		return err
	}
	err = t.q.DeletePassCall(ctx, enginesqlite.DeletePassCallParams{
		RunID: st.RunID, PassID: passID, Called: called, Began: flag(began), ArgsHash: *st.ArgsHash, Seq: st.Seq,
	})
	if err != nil {
		return fmt.Errorf("drop %s for pass %q: %w", stepName(st.RunID, st.Seq), passID, err)
	}
	return nil
}

// Began reports whether the pass began a step for the call itself and did not abandon it, or
// with anyArgs for the call with any arguments.
func (r reader) Began(ctx context.Context, c *PassCall, anyArgs bool) (bool, error) {
	called, err := c.called()
	if err != nil {
		return false, err
	}
	if anyArgs {
		_, err = r.q.GetPassCallWithAnyArgs(ctx, enginesqlite.GetPassCallWithAnyArgsParams{
			RunID: c.RunID, PassID: c.PassID, Called: called, Began: 1,
		})
	} else {
		_, err = r.q.GetPassCall(ctx, enginesqlite.GetPassCallParams{
			RunID: c.RunID, PassID: c.PassID, Called: called, Began: 1, ArgsHash: c.ArgsHash,
		})
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("whether pass %q of run %s began %q: %w", c.PassID, c.RunID, c.Key, err)
	}
	return true, nil
}

// GivenAway returns the step with the arguments of the call whose outcome the pass got, or waits
// for, with a call that has other arguments.
func (r reader) GivenAway(ctx context.Context, c *PassCall) (Step, error) {
	called, err := c.called()
	if err != nil {
		return Step{}, err
	}
	seq, err := r.q.GetPassCall(ctx, enginesqlite.GetPassCallParams{
		RunID: c.RunID, PassID: c.PassID, Called: called, Began: 0, ArgsHash: c.ArgsHash,
	})
	if err != nil {
		return Step{}, rowErr(err, fmt.Sprintf("step for %q of run %s that pass %q gave away", c.Key, c.RunID, c.PassID))
	}
	return r.Step(ctx, c.RunID, seq)
}

// OpenWrites returns the run's write steps with the key of the call that run or are in
// doubt, in seq order.
func (r reader) OpenWrites(ctx context.Context, c *PassCall) ([]Step, error) {
	from, to := stepKeys(c.Key)
	rows, err := r.q.ListOpenWrites(ctx, enginesqlite.ListOpenWritesParams{RunID: c.RunID, FromKey: from, ToKey: to})
	if err != nil {
		return nil, fmt.Errorf("list the open writes %q of run %s: %w", c.Key, c.RunID, err)
	}
	return stepsWithCallKey(rows, c.Key)
}

// StepsDenied returns the steps with the key of the call for which DenyCall denied a call
// of the pass, in seq order.
func (r reader) StepsDenied(ctx context.Context, c *PassCall) ([]Step, error) {
	from, to := stepKeys(c.Key)
	rows, err := r.q.ListStepsDenied(ctx, enginesqlite.ListStepsDeniedParams{
		RunID: c.RunID, PassID: c.PassID, FromKey: from, ToKey: to,
	})
	if err != nil {
		return nil, fmt.Errorf("list the steps %q of run %s that denied pass %q: %w", c.Key, c.RunID, c.PassID, err)
	}
	return stepsWithCallKey(rows, c.Key)
}

// StepsOwed returns those of StepsDenied whose outcome the pass is owed: no call of the
// pass got it, or took the step over to run it again, after the denial.
func (r reader) StepsOwed(ctx context.Context, c *PassCall) ([]Step, error) {
	from, to := stepKeys(c.Key)
	rows, err := r.q.ListStepsOwed(ctx, enginesqlite.ListStepsOwedParams{
		RunID: c.RunID, PassID: c.PassID, FromKey: from, ToKey: to,
	})
	if err != nil {
		return nil, fmt.Errorf("list the steps %q of run %s owed to pass %q: %w", c.Key, c.RunID, c.PassID, err)
	}
	return stepsWithCallKey(rows, c.Key)
}

// LastOutcomes returns the pass's own steps with the arguments of the call that got their outcome
// after the time, of the last 200 with an outcome. They can be of another server.
func (r reader) LastOutcomes(ctx context.Context, c *PassCall, after time.Time) ([]Step, error) {
	rows, err := r.q.ListLastOutcomes(ctx, enginesqlite.ListLastOutcomesParams{
		RunID: c.RunID, EndedAfter: microsPtr(&after), PassID: &c.PassID, ArgsHash: &c.ArgsHash, Tool: c.Tool, StepName: c.StepName,
	})
	if err != nil {
		return nil, fmt.Errorf("list the last outcomes of %q of pass %q in run %s: %w", c.Key, c.PassID, c.RunID, err)
	}
	return stepsFromRows(rows)
}

// HasEachStep reports whether the pass has the outcome of each step with the name of the call that
// ran or can run, with the numbers from 1 to the one before occurrence.
func (r reader) HasEachStep(ctx context.Context, c *PassCall, occurrence int64) (bool, error) {
	from, to := stepKeys(c.Key)
	row, err := r.q.CountStepsOfName(ctx, enginesqlite.CountStepsOfNameParams{
		RunID: c.RunID, PassID: &c.PassID, Occurrence: &occurrence, Kind: string(c.Kind), StepName: c.StepName, FromKey: from, ToKey: to,
	})
	if err != nil {
		return false, fmt.Errorf("count the steps %q of run %s: %w", c.Key, c.RunID, err)
	}
	return row.Steps == occurrence-1 && row.Numbers == occurrence-1, nil
}

// UnsettledCall is a step of a pass whose outcome the pass does not know (UnsettledCalls).
type UnsettledCall struct {
	RunID   uuid.UUID
	stepKey string
}

// HasKey reports whether the step has the call key.
func (u *UnsettledCall) HasKey(callKey string) bool {
	return strings.HasPrefix(u.stepKey, callKey) && hasCallKey(u.stepKey, callKey)
}

// UnsettledCalls returns the steps of all runs, those of the newest run first, whose outcome the pass
// does not know: a write that is in doubt, or a step that StepsOwed returns and that ran or may have
// run. Their step keys start with prefix, which ends in the separator after a tool or a step name.
func (r reader) UnsettledCalls(ctx context.Context, passID, prefix string) ([]UnsettledCall, error) {
	last := len(prefix) - 1
	rows, err := r.q.ListUnsettledCalls(ctx, enginesqlite.ListUnsettledCallsParams{
		PassID: &passID, FromKey: prefix, ToKey: prefix[:last] + string(prefix[last]+1),
	})
	if err != nil {
		return nil, fmt.Errorf("list the unsettled calls %q of pass %q: %w", prefix, passID, err)
	}
	unsettled := make([]UnsettledCall, len(rows))
	for i, row := range rows {
		unsettled[i] = UnsettledCall{RunID: row.RunID, stepKey: row.StepKey}
	}
	return unsettled, nil
}

// KnowsCall reports whether a begin with this client call id got an answer in the run: its
// step, or a denial.
func (r reader) KnowsCall(ctx context.Context, runID uuid.UUID, clientCallID string) (bool, error) {
	n, err := r.q.CountCallsWithID(ctx, enginesqlite.CountCallsWithIDParams{RunID: runID, ClientCallID: &clientCallID})
	if err != nil {
		return false, fmt.Errorf("look for call %q in run %s: %w", clientCallID, runID, err)
	}
	return n > 0, nil
}

// LastStepEnd returns when the last call of the run ended, or the zero time.
func (r reader) LastStepEnd(ctx context.Context, runID uuid.UUID) (time.Time, error) {
	end, err := r.q.GetLastStepEnd(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("find the last end of a call of run %s: %w", runID, err)
	}
	return fromMicros(*end), nil
}

// stepKeys returns the range [from, to) that holds the step keys of a call key. It also
// holds those of a longer call key, because the name of an SDK step can have a "#":
// hasCallKey tells them apart.
func stepKeys(callKey string) (from, to string) {
	return callKey + "#", callKey + "$" // "$" follows "#"
}

func stepsWithCallKey(rows []enginesqlite.EngineStep, callKey string) ([]Step, error) {
	rows = slices.DeleteFunc(rows, func(row enginesqlite.EngineStep) bool {
		return !hasCallKey(row.StepKey, callKey)
	})
	return stepsFromRows(rows)
}

// hasCallKey reports whether a step key in the range of stepKeys is the call key with a number.
func hasCallKey(stepKey, callKey string) bool {
	return strings.LastIndexByte(stepKey, '#') == len(callKey)
}

// TakeCall records that a later pass takes the step over from the call that holds it, so
// TakenStep still finds it for that call. The caller then gives the step to the new call
// with UpdateStep.
func (t *Tx) TakeCall(ctx context.Context, st *Step) error {
	err := t.q.InsertTakenCall(ctx, enginesqlite.InsertTakenCallParams{
		RunID: st.RunID, ClientCallID: *st.ClientCallID, PassID: *st.PassID, Seq: st.Seq,
	})
	if err != nil {
		return fmt.Errorf("take %s from call %q: %w", stepName(st.RunID, st.Seq), *st.ClientCallID, err)
	}
	return nil
}

// TakenStep returns the run's step that the call with this id had until a later pass took
// it over.
func (r reader) TakenStep(ctx context.Context, runID uuid.UUID, clientCallID string) (Step, error) {
	call, err := r.q.GetTakenCall(ctx, enginesqlite.GetTakenCallParams{RunID: runID, ClientCallID: clientCallID})
	if err != nil {
		return Step{}, rowErr(err, fmt.Sprintf("step of run %s that call %q had", runID, clientCallID))
	}
	return r.Step(ctx, runID, call.Seq)
}

// DenyCall records that the call of the pass did not get the outcome of the step: it was
// denied, or its answer is lost. The pass is owed the outcome then (StepsOwed).
func (t *Tx) DenyCall(ctx context.Context, st *Step, clientCallID, passID string) error {
	err := t.q.InsertDeniedCall(ctx, enginesqlite.InsertDeniedCallParams{
		RunID: st.RunID, ClientCallID: clientCallID, PassID: passID, Seq: st.Seq,
	})
	if err != nil {
		return fmt.Errorf("deny call %q for %s: %w", clientCallID, stepName(st.RunID, st.Seq), err)
	}
	return t.DropUnreadAnswer(ctx, st, clientCallID)
}

// KeepUnreadAnswer records that the executor got the outcome of the step for the call, and that
// nobody knows yet whether its agent did.
func (t *Tx) KeepUnreadAnswer(ctx context.Context, st *Step, clientCallID, executorID string) error {
	err := t.q.UpsertUnreadAnswer(ctx, enginesqlite.UpsertUnreadAnswerParams{
		RunID: st.RunID, Seq: st.Seq, ClientCallID: clientCallID, ExecutorID: &executorID,
	})
	if err != nil {
		return fmt.Errorf("keep the unread answer of call %q for %s: %w", clientCallID, stepName(st.RunID, st.Seq), err)
	}
	return nil
}

// DropUnreadAnswer takes back KeepUnreadAnswer: it is known whether the agent of the call has
// the outcome of the step. It changes nothing for another call.
func (t *Tx) DropUnreadAnswer(ctx context.Context, st *Step, clientCallID string) error {
	err := t.q.DeleteUnreadAnswer(ctx, enginesqlite.DeleteUnreadAnswerParams{
		RunID: st.RunID, Seq: st.Seq, ClientCallID: clientCallID,
	})
	if err != nil {
		return fmt.Errorf("drop the unread answer of call %q for %s: %w", clientCallID, stepName(st.RunID, st.Seq), err)
	}
	return nil
}

// readAnswersFor is how long the journal knows at least when an agent got an answer.
const readAnswersFor = 10 * time.Second

// ReadAnswer records that the agent of the call has the outcome of the step (KeepUnreadAnswer). It
// changes nothing for another call.
func (t *Tx) ReadAnswer(ctx context.Context, st *Step, clientCallID string) error {
	now := t.Now()
	readAt := now.UnixMicro()
	err := t.q.SetAnswerRead(ctx, enginesqlite.SetAnswerReadParams{
		ReadAt: &readAt, RunID: st.RunID, Seq: st.Seq, ClientCallID: clientCallID,
	})
	if err != nil {
		return fmt.Errorf("record that the agent has the answer of call %q for %s: %w", clientCallID, stepName(st.RunID, st.Seq), err)
	}
	until := now.Add(-readAnswersFor).UnixMicro()
	if err := t.q.DeleteReadAnswers(ctx, &until); err != nil {
		return fmt.Errorf("delete the answers that agents have: %w", err)
	}
	return nil
}

// UnreadStep is a step whose recorded outcome an executor has, and maybe its agent does not.
type UnreadStep struct {
	Step
	// HeldBy is that executor. The one of the step can be another, when an MCP task was polled.
	HeldBy string
	// ReadAt is when that executor said that its agent has the outcome, or nil (ReadSteps).
	ReadAt *time.Time
}

// UnreadSteps returns the steps of the run whose recorded outcome a call of the pass got
// (KeepUnreadAnswer), in seq order.
func (r reader) UnreadSteps(ctx context.Context, runID uuid.UUID, passID string) ([]UnreadStep, error) {
	rows, err := r.q.ListUnreadSteps(ctx, enginesqlite.ListUnreadStepsParams{RunID: runID, PassID: &passID})
	if err != nil {
		return nil, fmt.Errorf("list the unread answers of pass %q in run %s: %w", passID, runID, err)
	}
	steps := make([]UnreadStep, len(rows))
	for i := range rows {
		if steps[i], err = unreadFromRow(&rows[i].EngineStep, rows[i].ExecutorID); err != nil {
			return nil, err
		}
	}
	return steps, nil
}

// ReadSteps returns the steps of the run whose outcome a call of the pass got and its agent has, since
// a time after this one, in seq order. The journal forgets that after readAnswersFor.
func (r reader) ReadSteps(ctx context.Context, runID uuid.UUID, passID string, after time.Time) ([]UnreadStep, error) {
	rows, err := r.q.ListReadSteps(ctx, enginesqlite.ListReadStepsParams{RunID: runID, PassID: &passID, ReadAfter: microsPtr(&after)})
	if err != nil {
		return nil, fmt.Errorf("list the read answers of pass %q in run %s: %w", passID, runID, err)
	}
	steps := make([]UnreadStep, len(rows))
	for i := range rows {
		if steps[i], err = unreadFromRow(&rows[i].EngineStep, rows[i].ExecutorID); err != nil {
			return nil, err
		}
		readAt := time.UnixMicro(*rows[i].ReadAt)
		steps[i].ReadAt = &readAt
	}
	return steps, nil
}

// unreadFromRow makes an UnreadStep. A row of a version before #907 has no executor of its own.
func unreadFromRow(row *enginesqlite.EngineStep, executorID *string) (UnreadStep, error) {
	st, err := stepFromRow(row)
	if err != nil {
		return UnreadStep{}, err
	}
	if executorID == nil {
		executorID = st.ExecutorID
	}
	return UnreadStep{Step: st, HeldBy: *executorID}, nil
}

// UnreadStepsOfOtherRuns is UnreadSteps for the other runs, those of other projects too.
func (r reader) UnreadStepsOfOtherRuns(ctx context.Context, runID uuid.UUID, passID string) ([]UnreadStep, error) {
	rows, err := r.q.ListUnreadStepsOfOtherRuns(ctx, enginesqlite.ListUnreadStepsOfOtherRunsParams{
		RunID: runID, PassID: &passID,
	})
	if err != nil {
		return nil, fmt.Errorf("list the unread answers of pass %q outside of run %s: %w", passID, runID, err)
	}
	steps := make([]UnreadStep, len(rows))
	for i := range rows {
		if steps[i], err = unreadFromRow(&rows[i].EngineStep, rows[i].ExecutorID); err != nil {
			return nil, err
		}
	}
	return steps, nil
}

// WithdrawCall records that the call of the executor is withdrawn. It changes nothing for an
// executor that the journal does not have.
func (t *Tx) WithdrawCall(ctx context.Context, executorID, clientCallID string) error {
	err := t.q.InsertWithdrawnCall(ctx, enginesqlite.InsertWithdrawnCallParams{ExecutorID: executorID, ClientCallID: clientCallID})
	if err != nil {
		return fmt.Errorf("withdraw call %q of executor %q: %w", clientCallID, executorID, err)
	}
	return nil
}

// Withdrawn reports whether the call of the executor is withdrawn (WithdrawCall).
func (r reader) Withdrawn(ctx context.Context, executorID, clientCallID string) (bool, error) {
	n, err := r.q.CountWithdrawnCall(ctx, enginesqlite.CountWithdrawnCallParams{ExecutorID: executorID, ClientCallID: clientCallID})
	if err != nil {
		return false, fmt.Errorf("look up the withdrawal of call %q of executor %q: %w", clientCallID, executorID, err)
	}
	return n > 0, nil
}

// WithdrawnByAny reports whether some executor withdrew the call with this id, which is one of a shim
// and so unique.
func (r reader) WithdrawnByAny(ctx context.Context, clientCallID string) (bool, error) {
	n, err := r.q.CountWithdrawals(ctx, clientCallID)
	if err != nil {
		return false, fmt.Errorf("look up the withdrawals of call %q: %w", clientCallID, err)
	}
	return n > 0, nil
}

// DeniedStep returns the run's step for which the call with this id was denied.
func (r reader) DeniedStep(ctx context.Context, runID uuid.UUID, clientCallID string) (Step, error) {
	call, err := r.q.GetDeniedCall(ctx, enginesqlite.GetDeniedCallParams{RunID: runID, ClientCallID: clientCallID})
	if err != nil {
		return Step{}, rowErr(err, fmt.Sprintf("step of run %s that denied call %q", runID, clientCallID))
	}
	return r.Step(ctx, runID, call.Seq)
}

// DeniedCall returns the pass of the call with this id, and the seq of the run's step for which
// it was denied.
func (r reader) DeniedCall(ctx context.Context, runID uuid.UUID, clientCallID string) (passID string, seq int64, err error) {
	call, err := r.q.GetDeniedCall(ctx, enginesqlite.GetDeniedCallParams{RunID: runID, ClientCallID: clientCallID})
	if err != nil {
		return "", 0, rowErr(err, fmt.Sprintf("denied call %q of run %s", clientCallID, runID))
	}
	return call.PassID, call.Seq, nil
}

// DropDeniedCall takes back DenyCall for a call that got the outcome of the step after all, or
// the step itself. It changes nothing for a call that was not denied.
func (t *Tx) DropDeniedCall(ctx context.Context, runID uuid.UUID, clientCallID string) error {
	err := t.q.DeleteDeniedCall(ctx, enginesqlite.DeleteDeniedCallParams{RunID: runID, ClientCallID: clientCallID})
	if err != nil {
		return fmt.Errorf("drop the denial of call %q of run %s: %w", clientCallID, runID, err)
	}
	return nil
}

// RunningExecutors returns the executors that have a running step.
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
// needs no decision (#591). EndLostReads ends those of a run that ended.
func (t *Tx) MarkInDoubt(ctx context.Context, executorID *string) (int64, error) {
	marked, err := t.q.MarkStepsInDoubt(ctx, executorID)
	if err != nil {
		return 0, fmt.Errorf("mark the running steps of a gone executor in doubt: %w", err)
	}
	return marked, nil
}

// lostRead is the error of a read whose executor and run are gone, so that no pass runs it again.
const lostRead = "The agent ended before it had the answer of this call."

// ReadingExecutors returns the executors that have a running read in the run.
func (t *Tx) ReadingExecutors(ctx context.Context, runID uuid.UUID) ([]string, error) {
	ids, err := t.q.ListRunningExecutorsOfRun(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("list the executors with running reads of run %s: %w", runID, err)
	}
	return ids, nil
}

// EndLostReads marks the running reads of an executor that is gone failed, in the runs that ended,
// and closes their spans. In a run that is open, the next pass can run them again.
func (t *Tx) EndLostReads(ctx context.Context, executorID string) error {
	rows, err := t.q.ListRunningReads(ctx, &executorID)
	if err != nil {
		return fmt.Errorf("list the running reads of executor %q: %w", executorID, err)
	}
	steps, err := stepsFromRows(rows)
	if err != nil {
		return err
	}
	for i := range steps {
		st, message := &steps[i], lostRead
		run, err := t.Run(ctx, st.RunID)
		if err != nil {
			return err
		}
		now := t.Now()
		st.Status, st.Error, st.EndedAt = StepStatusFailed, &message, &now
		if _, err := t.UpdateStep(ctx, st); err != nil {
			return err
		}
		// The delete of a project removes the spans before the runs, in several transactions. An
		// error here would keep the engine from marking any write of a gone executor.
		if err := t.UpdateStepSpan(ctx, run.TraceID, st.SpanID, &SpanState{
			Status: string(StepStatusFailed), StatusMessage: &message, StartTime: *st.StartedAt, EndTime: &now,
		}); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return nil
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

// WaitingProgramSteps returns the calls of an SDK program in the run that wait for a decision, or did
// not take theirs yet, in seq order.
func (r reader) WaitingProgramSteps(ctx context.Context, runID uuid.UUID) ([]Step, error) {
	rows, err := r.q.ListWaitingProgramSteps(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("list the waiting steps of the program in run %s: %w", runID, err)
	}
	return stepsFromRows(rows)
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

// attempts returns the last attempt of the step that can have run and the one before it, once st
// is stored: a step that starts to run is a new attempt.
func (st *Step) attempts() (ran, before attempt) {
	ran, before = attempt{st.RanExecutorID, st.RanAt}, st.ranBefore
	if st.Status == StepStatusRunning && st.StartedAt != nil && (ran.at == nil || !ran.at.Equal(*st.StartedAt)) {
		return attempt{st.ExecutorID, st.StartedAt}, ran
	}
	return ran, before
}

// DropAttempt takes back the last attempt of the step, which did not go upstream: the one before
// it is the last that can have run.
func (st *Step) DropAttempt() {
	st.RanExecutorID, st.RanAt, st.ranBefore = st.ranBefore.executorID, st.ranBefore.at, attempt{}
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
		RanExecutorID:   row.RanExecutorID,
		RanAt:           fromMicrosPtr(row.RanAt),
		ranBefore:       attempt{row.RanBeforeExecutorID, fromMicrosPtr(row.RanBeforeAt)},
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
