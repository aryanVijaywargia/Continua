package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
)

// beginning is one begin in its transaction.
type beginning struct {
	tx       *journal.Tx
	liveness func(executorID string) supervisor.Liveness
	run      *journal.Run
	call     *newCall
}

// answer finds or makes the step of the call, and answers for it.
func (b *beginning) answer(ctx context.Context) (Answer, error) {
	if a, found, err := b.repeated(ctx); found || err != nil {
		return a, err
	}
	if err := b.tx.TouchRun(ctx, b.run.ID); err != nil {
		return Answer{}, err
	}
	if a, found, err := b.resumed(ctx); found || err != nil {
		return a, err
	}
	if a, found, err := b.heldUp(ctx); found || err != nil {
		return a, err
	}
	return b.begun(ctx)
}

// repeated answers a begin that the caller sent before, for the step as it is. It changes
// nothing and takes no decision: only a claim does (#588).
func (b *beginning) repeated(ctx context.Context) (a Answer, found bool, err error) {
	st, err := b.tx.TakenStep(ctx, b.run.ID, b.call.ClientCallID)
	if err == nil {
		return deny(&st, "A later pass of the run took this call over."), true, nil
	}
	if !errors.Is(err, journal.ErrNotFound) {
		return Answer{}, false, err
	}
	st, err = b.tx.StepByClientCallID(ctx, b.run.ID, b.call.ClientCallID)
	if errors.Is(err, journal.ErrNotFound) {
		return Answer{}, false, nil
	}
	if err != nil {
		return Answer{}, false, err
	}
	// Another call with this id would get the answer of this one.
	if !equal(st.ExecutorID, &b.call.ExecutorID) || !equal(st.PassID, &b.call.PassID) ||
		!equal(st.Occurrence, &b.call.Occurrence) || !equal(st.ArgsHash, &b.call.argsHash) || !b.sameCallee(&st) {
		return Answer{}, false, fmt.Errorf("%s of run %s: %w", b.call.ClientCallID, b.run.ID, ErrCallIDReused)
	}
	a, err = b.answerFor(ctx, &st)
	return a, true, err
}

// resumed gives the call the step that an earlier pass left for it: the first one with its
// call key and occurrence whose executor is gone.
func (b *beginning) resumed(ctx context.Context) (a Answer, found bool, err error) {
	steps, err := b.tx.StepsByOccurrence(ctx, b.run.ID, b.call.key, b.call.Occurrence)
	if err != nil {
		return Answer{}, false, err
	}
	for i := range steps {
		st := &steps[i]
		if st.ExecutorID == nil || !b.sameCallee(st) {
			continue
		}
		switch b.liveness(*st.ExecutorID) {
		case supervisor.LivenessLive:
			continue
		case supervisor.LivenessUnknown:
			return Answer{}, false, undecidedError{executorID: *st.ExecutorID}
		case supervisor.LivenessGone:
		}
		switch st.Status {
		case journal.StepStatusCompleted, journal.StepStatusReplayed:
			st.Resumed = true
			a, err := b.take(ctx, st)
			return a, true, err
		case journal.StepStatusRunning:
			if st.Effect != journal.StepEffectRead {
				// A gone executor has no running write: the supervisor marked it.
				return Answer{}, false, fmt.Errorf("step %d of run %s runs without an executor", st.Seq, st.RunID)
			}
			now := b.tx.Now()
			st.Attempt++
			st.StartedAt = &now
			a, err := b.take(ctx, st)
			if err != nil {
				return Answer{}, false, err
			}
			err = b.tx.UpdateStepSpan(ctx, b.run.TraceID, st.SpanID, &journal.SpanState{Status: spanRunning, StartTime: now})
			return a, true, err
		case journal.StepStatusFailed:
			a, err := b.take(ctx, st)
			return a, true, err
		case journal.StepStatusInDoubt:
			// The step stays with its call, whose late result can still settle it.
			a, err := b.answerFor(ctx, st)
			return a, true, err
		case journal.StepStatusAwaitingGate, journal.StepStatusPending, journal.StepStatusAbandoned,
			journal.StepStatusSuperseded:
			// The call did not go upstream. A call that takes its gate over is #588.
		}
	}
	return Answer{}, false, nil
}

// take gives the step to the call, so no other pass resumes it.
func (b *beginning) take(ctx context.Context, st *journal.Step) (Answer, error) {
	if err := b.tx.TakeCall(ctx, st); err != nil {
		return Answer{}, err
	}
	st.ClientCallID, st.ExecutorID, st.PassID = &b.call.ClientCallID, &b.call.ExecutorID, &b.call.PassID
	st.JSONRPCID = b.call.JSONRPCID
	updated, err := b.tx.UpdateStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &updated)
}

// heldUp denies a write while an identical call is in doubt: one of a dead pass, or one
// whose answer a live pass lost.
func (b *beginning) heldUp(ctx context.Context) (a Answer, found bool, err error) {
	if b.call.effect() != journal.StepEffectWrite {
		return Answer{}, false, nil
	}
	steps, err := b.tx.StepsInDoubt(ctx, b.run.ID, b.call.key)
	if err != nil {
		return Answer{}, false, err
	}
	for i := range steps {
		st := &steps[i]
		if !b.sameCallee(st) {
			continue
		}
		if st.ExecutorID != nil {
			switch b.liveness(*st.ExecutorID) {
			case supervisor.LivenessLive:
				if st.Error == nil {
					// It attached again and reports the result itself.
					continue
				}
				// It reported that it lost the answer (Completion.OutcomeUnknown).
			case supervisor.LivenessUnknown:
				return Answer{}, false, undecidedError{executorID: *st.ExecutorID}
			case supervisor.LivenessGone:
			}
		}
		a, err := b.answerFor(ctx, st)
		return a, true, err
	}
	return Answer{}, false, nil
}

// sameCallee reports whether the step called the same server and tool, or SDK step. Two
// of them can have one call key, because a name can have the separators of the key.
func (b *beginning) sameCallee(st *journal.Step) bool {
	c := b.call
	return st.Kind == c.Kind && equal(st.Server, c.Server) && equal(st.Tool, c.Tool) && equal(st.StepName, c.StepName)
}

func equal[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// begun makes a new step for the call. Each call runs: the verdict of the policy (#595),
// an approval gate (#588) and the recorded step of a replay run (#590) belong here, before
// the step begins to run.
func (b *beginning) begun(ctx context.Context) (Answer, error) {
	c := b.call
	key, err := b.tx.NextStepKey(ctx, b.run.ID, c.key)
	if err != nil {
		return Answer{}, err
	}
	input, err := b.tx.PutPayload(ctx, c.input)
	if err != nil {
		return Answer{}, err
	}
	now := b.tx.Now()
	st, err := b.tx.InsertStep(ctx, &journal.Step{
		RunID: b.run.ID, StepKey: key, PassID: &c.PassID, Occurrence: &c.Occurrence,
		Kind: c.Kind, Server: c.Server, Tool: c.Tool, StepName: c.StepName, ArgsHash: &c.argsHash,
		Effect: c.effect(), Status: journal.StepStatusRunning, Input: &input, Attempt: 1,
		ClientCallID: &c.ClientCallID, JSONRPCID: c.JSONRPCID, ExecutorID: &c.ExecutorID,
		UndoState: journal.UndoStateNone, SpanID: newSpanID(), StartedAt: &now,
	})
	if err != nil {
		return Answer{}, err
	}
	if err := b.openSpan(ctx, &st, now); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &st)
}

// The statuses of a step's span.
const (
	spanRunning   = "running"
	spanCompleted = "completed"
	spanFailed    = "failed"
)

// openSpan shows the step in the run's trace: a call of a tool as a tool span, of a model
// as an llm span.
func (b *beginning) openSpan(ctx context.Context, st *journal.Step, now time.Time) error {
	type engineStep struct {
		RunID   string             `json:"run_id"`
		Seq     int64              `json:"seq"`
		StepKey string             `json:"step_key"`
		Kind    journal.StepKind   `json:"kind"`
		Effect  journal.StepEffect `json:"effect"`
	}
	metadata, err := json.Marshal(map[string]engineStep{
		"engine": {RunID: st.RunID.String(), Seq: st.Seq, StepKey: st.StepKey, Kind: st.Kind, Effect: st.Effect},
	})
	if err != nil {
		return fmt.Errorf("encode the metadata of span %s: %w", st.SpanID, err)
	}
	c := b.call
	name := string(c.Kind)
	switch {
	case c.StepName != nil:
		name = *c.StepName
	case c.Tool != nil && c.Server != nil:
		name = *c.Server + "/" + *c.Tool
	case c.Tool != nil:
		name = *c.Tool
	}
	spanType := "default"
	switch c.Kind {
	case journal.StepKindMCP, journal.StepKindTool:
		spanType = "tool"
	case journal.StepKindModel:
		spanType = "llm"
	case journal.StepKindStep, journal.StepKindUndo:
	}
	parentTrace, parentSpan := c.Trace.parent()
	return b.tx.InsertStepSpan(ctx, &journal.StepSpan{
		ProjectID: b.run.ProjectID, TraceID: b.run.TraceID, SpanID: st.SpanID,
		ParentTraceID: parentTrace, ParentSpanID: parentSpan, Name: name, Type: spanType,
		Input: c.span, Metadata: metadata, Sequence: st.Seq,
		SpanState: journal.SpanState{Status: spanRunning, StartTime: now},
	})
}

// answerFor answers for a step as it is.
func (b *beginning) answerFor(ctx context.Context, st *journal.Step) (Answer, error) {
	switch st.Status {
	case journal.StepStatusRunning:
		return Answer{Step: *st, Action: ActionExecute}, nil
	case journal.StepStatusCompleted, journal.StepStatusReplayed:
		return Answer{Step: *st, Action: ActionReplay}, nil
	case journal.StepStatusAwaitingGate:
		gate, err := b.tx.Gate(ctx, *st.GateID)
		return Answer{Step: *st, Action: ActionWait, Gate: &gate}, err
	case journal.StepStatusFailed:
		reason := "The call failed."
		if st.Error != nil {
			reason = *st.Error
		}
		return deny(st, reason), nil
	case journal.StepStatusInDoubt:
		return deny(st, "This call may have run, but its result was lost. It does not run again. "+
			"Check whether it took effect."), nil
	case journal.StepStatusAbandoned:
		return deny(st, "The caller gave this call up before it ran."), nil
	case journal.StepStatusSuperseded:
		return deny(st, "A later call took over the approval of this one."), nil
	case journal.StepStatusPending:
	}
	return Answer{}, fmt.Errorf("step %d of run %s has no answer for a caller: it is %s", st.Seq, st.RunID, st.Status)
}

func deny(st *journal.Step, reason string) Answer {
	return Answer{Step: *st, Action: ActionDeny, Reason: reason}
}
