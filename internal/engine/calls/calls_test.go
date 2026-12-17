package calls_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/calls"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// shortGrace is the start grace of a test in which no executor has to attach again.
const shortGrace = time.Millisecond

// fixture is an engine with one open run.
type fixture struct {
	db      *sqlite.Store
	engine  *supervisor.Supervisor
	path    string
	project uuid.UUID
	run     journal.Run
}

func newFixture(t *testing.T, grace time.Duration) *fixture {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	f := &fixture{path: path, db: openStore(t, path)}
	project, err := f.db.GetOrCreateProjectByName(ctx, "engine")
	require.NoError(t, err)
	f.project = project.ID
	f.engine = supervisor.New(f.db, grace)
	t.Cleanup(f.engine.Close)
	f.run, err = calls.CreateRun(ctx, f.engine, f.newRun(), nil)
	require.NoError(t, err)
	return f
}

func openStore(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	db, err := sqlite.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	return db
}

func (f *fixture) newRun() *journal.Run {
	return &journal.Run{ProjectID: f.project, Origin: journal.RunOriginGateway, Name: "agent"}
}

// agent is one pass over the run: an executor with its attachment, which counts its calls
// as the contract tells a caller to.
type agent struct {
	f          *fixture
	id         string
	occurrence map[string]int64
	calls      int
	// die ends the attachment, as the death of the process does.
	die func()
}

func (f *fixture) attach(t *testing.T, id string) *agent {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.RegisterExecutor(ctx, &journal.Executor{ID: id, Kind: journal.ExecutorKindShim, Cwd: "/work"})
		return err
	}))
	detach, err := f.engine.Attach(ctx, id)
	require.NoError(t, err)
	t.Cleanup(detach)
	return &agent{f: f, id: id, occurrence: make(map[string]int64), die: detach}
}

// mergeCall returns the agent's next call of the tool github/merge, a write.
func (a *agent) mergeCall(args string) *calls.Call {
	a.calls++
	a.occurrence[args]++
	server, tool := "github", "merge"
	return &calls.Call{
		ClientCallID: fmt.Sprintf("%s-%d", a.id, a.calls), ExecutorID: a.id, PassID: "pass-" + a.id,
		Occurrence: a.occurrence[args], Kind: journal.StepKindMCP, Server: &server, Tool: &tool,
		Args: json.RawMessage(args),
	}
}

// readCall is mergeCall for a tool of the SDK that only reads.
func (a *agent) readCall(args string) *calls.Call {
	c := a.mergeCall(args)
	read, tool := journal.StepEffectRead, "search"
	c.Kind, c.Server, c.Tool, c.EffectHint = journal.StepKindTool, nil, &tool, &read
	return c
}

func (f *fixture) begin(t *testing.T, c *calls.Call) calls.Answer {
	t.Helper()
	answer, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, c)
	require.NoError(t, err)
	return answer
}

func (f *fixture) complete(t *testing.T, answer *calls.Answer, clientCallID, result string) journal.Step {
	t.Helper()
	step, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
		&calls.Completion{ClientCallID: clientCallID, Result: json.RawMessage(result)})
	require.NoError(t, err)
	return step
}

func (f *fixture) detail(t *testing.T) journal.RunDetail {
	t.Helper()
	reads, err := f.engine.Journal(context.Background())
	require.NoError(t, err)
	detail, err := reads.GetRun(context.Background(), f.project, f.run.ID)
	require.NoError(t, err)
	return detail
}

func (f *fixture) stepKeys(t *testing.T) []string {
	t.Helper()
	steps := f.detail(t).Steps
	keys := make([]string, 0, len(steps))
	for _, st := range steps {
		keys = append(keys, st.StepKey)
	}
	return keys
}

func (f *fixture) spans(t *testing.T) []store.SpanSummary {
	t.Helper()
	spans, err := f.db.ListSpanSummariesByTrace(context.Background(), store.BoundScope(f.project), f.run.TraceID)
	require.NoError(t, err)
	return spans
}

func (f *fixture) trace(t *testing.T) store.TraceRead {
	t.Helper()
	trace, err := f.db.GetTrace(context.Background(), store.BoundScope(f.project), f.run.TraceID)
	require.NoError(t, err)
	return trace
}

func (f *fixture) exec(t *testing.T, statements string) {
	t.Helper()
	_, err := f.db.WriteDB().ExecContext(context.Background(), statements)
	require.NoError(t, err)
}

func TestACallAndItsSpan(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim")
	c := shim.mergeCall(`{ "pr": 9007199254740993 }`)

	answer := f.begin(t, c)
	assert.Equal(t, calls.ActionExecute, answer.Action)
	assert.JSONEq(t, `{"pr":9007199254740993}`, string(answer.Value))
	assert.Contains(t, string(answer.Value), "9007199254740993")
	assert.Regexp(t, `^github/merge:[0-9a-f]{16}#1$`, answer.Step.StepKey)
	assert.Equal(t, f.run.ID.String()+":"+answer.Step.StepKey, calls.IdempotencyKey(&answer.Step))
	assert.Equal(t, journal.StepStatusRunning, answer.Step.Status)
	assert.Equal(t, journal.StepEffectWrite, answer.Step.Effect)

	spans := f.spans(t)
	require.Len(t, spans, 1)
	assert.Equal(t, "github/merge", spans[0].Name)
	assert.Equal(t, "tool", spans[0].Type)
	assert.Equal(t, "running", spans[0].Status)
	assert.Equal(t, answer.Step.SpanID, spans[0].SpanID)
	assert.Nil(t, spans[0].EndTime)
	assert.Equal(t, "running", f.trace(t).Status)
	assert.Equal(t, f.run.ID, *f.trace(t).EngineRunID)

	step := f.complete(t, &answer, c.ClientCallID, `{"merged":true}`)
	assert.Equal(t, journal.StepStatusCompleted, step.Status)
	assert.Equal(t, int64(1), *step.CompletionOrder)
	spans = f.spans(t)
	require.Len(t, spans, 1)
	assert.Equal(t, "completed", spans[0].Status)
	assert.Equal(t, *step.EndedAt, *spans[0].EndTime)
	assert.True(t, spans[0].HasOutput)
	assert.NotNil(t, f.detail(t).LastCallAt)
}

// A call that fails counts as a failed span of the trace, with a result or without one.
func TestCompletionsThatFail(t *testing.T) {
	t.Parallel()
	refused := "connection refused"
	tests := []struct {
		name        string
		completion  calls.Completion
		wantStatus  journal.StepStatus
		wantMessage *string
	}{
		{"an error result", calls.Completion{Result: json.RawMessage(`{"content":[]}`), IsError: true}, journal.StepStatusCompleted, nil},
		{"no result", calls.Completion{Error: &refused}, journal.StepStatusFailed, &refused},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			c := f.attach(t, "shim").mergeCall(`{}`)
			answer := f.begin(t, c)
			tt.completion.ClientCallID = c.ClientCallID

			step, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq, &tt.completion)
			require.NoError(t, err)
			assert.Equal(t, tt.wantStatus, step.Status)
			assert.Equal(t, tt.wantMessage, step.Error)
			span := f.spans(t)[0]
			assert.Equal(t, "failed", span.Status)
			assert.Equal(t, tt.wantMessage, span.StatusMessage)
			assert.Equal(t, int32(1), *f.trace(t).ErrorCount)
		})
	}
}

// A begin that the caller sends again makes no step, changes no row, takes no gate's
// decision, and answers for the step as it is (#455).
func TestRepeatedBegin(t *testing.T) {
	t.Parallel()
	failure := "the policy refuses this tool"
	tests := []struct {
		status journal.StepStatus
		errMsg *string
		want   calls.Action
		reason string
	}{
		{status: journal.StepStatusRunning, want: calls.ActionExecute},
		{status: journal.StepStatusCompleted, want: calls.ActionReplay},
		{status: journal.StepStatusReplayed, want: calls.ActionReplay},
		{status: journal.StepStatusAwaitingGate, want: calls.ActionWait},
		{status: journal.StepStatusFailed, errMsg: &failure, want: calls.ActionDeny, reason: failure},
		{status: journal.StepStatusSuperseded, want: calls.ActionDeny, reason: "took over the approval"},
		{status: journal.StepStatusAbandoned, want: calls.ActionDeny, reason: "gave this call up"},
		{status: journal.StepStatusInDoubt, want: calls.ActionDeny, reason: "may have run"},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, shortGrace)
			c := f.attach(t, "shim").mergeCall(`{}`)
			first := f.begin(t, c)
			var gate journal.Gate
			require.NoError(t, f.engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) (err error) {
				// The gate has its decision already, and no claim took it.
				gate, err = tx.InsertGate(ctx, &journal.Gate{
					ProjectID: f.project, Kind: journal.GateKindApproval, Status: journal.GateStatusApproved,
					RunID: f.run.ID, Seq: first.Step.Seq, OriginRunID: f.run.ID, OnTimeout: journal.GateTimeoutDeny,
					ExpiresAt: tx.Now().Add(time.Hour),
				})
				if err != nil {
					return err
				}
				st := first.Step
				st.Status, st.Error, st.GateID = tt.status, tt.errMsg, &gate.ID
				st.Output = &journal.PayloadRef{Value: json.RawMessage(`{"merged":true}`), Size: 15}
				_, err = tx.UpdateStep(ctx, &st)
				return err
			}))
			before := f.detail(t)

			answer := f.begin(t, c)
			assert.Equal(t, tt.want, answer.Action)
			assert.Contains(t, answer.Reason, tt.reason)
			if tt.want == calls.ActionReplay {
				assert.JSONEq(t, `{"merged":true}`, string(answer.Value))
				assert.False(t, answer.Step.Resumed)
			}
			if tt.want == calls.ActionWait {
				assert.Equal(t, gate, *answer.Gate)
			}
			assert.Equal(t, before, f.detail(t))
		})
	}
}

// A client call id belongs to one call. Another call with it would get an answer that is
// not its own, so it gets none.
func TestReusedClientCallID(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.attach(t, "other")
	shim := f.attach(t, "shim")
	first := shim.mergeCall(`{"pr":1}`)
	f.begin(t, first)
	tests := map[string]func(*calls.Call){
		"other arguments":  func(c *calls.Call) { c.Args = json.RawMessage(`{"pr":2}`) },
		"other tool":       func(c *calls.Call) { tool := "close"; c.Tool = &tool },
		"other occurrence": func(c *calls.Call) { c.Occurrence = 2 },
		"other pass":       func(c *calls.Call) { c.PassID = "pass-2" },
		"other executor":   func(c *calls.Call) { c.ExecutorID = "other" },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			c := *first
			change(&c)
			_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, &c)
			require.ErrorIs(t, err, calls.ErrCallIDReused)
			assert.Len(t, f.detail(t).Steps, 1)
		})
	}
}

func TestInvalidCalls(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim")
	empty := ""
	tests := map[string]func(*calls.Call){
		"client_call_id": func(c *calls.Call) { c.ClientCallID = "" },
		"executor_id":    func(c *calls.Call) { c.ExecutorID = "" },
		"pass_id":        func(c *calls.Call) { c.PassID = "" },
		"occurrence":     func(c *calls.Call) { c.Occurrence = 0 },
		"args":           func(c *calls.Call) { c.Args = nil },
		"server":         func(c *calls.Call) { c.Server = nil },
		"tool":           func(c *calls.Call) { c.Tool = &empty },
		"step_name":      func(c *calls.Call) { c.Kind = journal.StepKindStep },
	}
	for field, change := range tests {
		t.Run(field, func(t *testing.T) {
			c := shim.mergeCall(`{}`)
			change(c)
			_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, c)
			require.ErrorIs(t, err, calls.ErrInvalidCall)
			assert.ErrorContains(t, err, field)
		})
	}
	assert.Empty(t, f.detail(t).Steps)
}

// upstream counts the calls that went upstream.
type upstream struct{ calls int }

// run does what a shim does with a call: it sends it upstream only for execute.
func (u *upstream) run(t *testing.T, f *fixture, c *calls.Call) calls.Answer {
	t.Helper()
	answer := f.begin(t, c)
	if answer.Action == calls.ActionExecute {
		u.calls++
		f.complete(t, &answer, c.ClientCallID, fmt.Sprintf(`{"call":%d}`, u.calls))
	}
	return answer
}

// A new pass that makes the calls of a dead one again gets the recorded results, also
// when it dies in turn. What the dead pass did not call runs (#455).
func TestANewPassGetsTheRecordedResults(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	var up upstream
	first := f.attach(t, "shim-1")
	up.run(t, f, first.mergeCall(`{"pr":1}`))
	up.run(t, f, first.mergeCall(`{"pr":1}`))
	require.Equal(t, 2, up.calls)
	first.die()

	for _, id := range []string{"shim-2", "shim-3"} {
		pass := f.attach(t, id)
		for want := 1; want <= 2; want++ {
			c := pass.mergeCall(`{"pr":1}`)
			answer := up.run(t, f, c)
			assert.Equal(t, calls.ActionReplay, answer.Action)
			assert.JSONEq(t, fmt.Sprintf(`{"call":%d}`, want), string(answer.Value))
			assert.Equal(t, int64(want), answer.Step.Seq)
			assert.True(t, answer.Step.Resumed)
			assert.Equal(t, id, *answer.Step.ExecutorID)
			assert.Equal(t, calls.ActionReplay, f.begin(t, c).Action, "the begin, sent again")
		}
		assert.Equal(t, 2, up.calls)
		pass.die()
	}

	last := f.attach(t, "shim-4")
	for range 2 {
		up.run(t, f, last.mergeCall(`{"pr":1}`))
	}
	assert.Equal(t, calls.ActionExecute, up.run(t, f, last.mergeCall(`{"pr":1}`)).Action, "a third call is new")
	assert.Equal(t, 3, up.calls)
	assert.Len(t, f.spans(t), 3)
}

// Two live shims of one server in one run make the same call: each call runs (#455).
func TestTwoLivePassesBothRunTheirCalls(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	var up upstream
	a, b := f.attach(t, "shim-a"), f.attach(t, "shim-b")
	up.run(t, f, a.mergeCall(`{}`))
	up.run(t, f, b.mergeCall(`{}`))
	assert.Equal(t, 2, up.calls)
	keys := f.stepKeys(t)
	require.Len(t, keys, 2)
	callKey := strings.TrimSuffix(keys[0], "#1")
	assert.Equal(t, []string{callKey + "#1", callKey + "#2"}, keys)

	// Two new passes share the steps that the dead ones left.
	a.die()
	b.die()
	c, d := f.attach(t, "shim-c"), f.attach(t, "shim-d")
	assert.Equal(t, int64(1), up.run(t, f, c.mergeCall(`{}`)).Step.Seq)
	assert.Equal(t, int64(2), up.run(t, f, d.mergeCall(`{}`)).Step.Seq)
	assert.Equal(t, 2, up.calls)
}

// After a new pass took a step over, the caller that had it neither runs it again with a
// late begin nor changes it with a late result (#455).
func TestALateCallerOfATakenStep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	first := f.attach(t, "shim-1")
	late := first.readCall(`{"q":"x"}`)
	began := f.begin(t, late)
	require.Equal(t, calls.ActionExecute, began.Action)
	first.die()

	second := f.attach(t, "shim-2")
	c := second.readCall(`{"q":"x"}`)
	took := f.begin(t, c)
	require.Equal(t, calls.ActionExecute, took.Action, "a read that ran may run again")
	assert.Equal(t, began.Step.Seq, took.Step.Seq)
	assert.Equal(t, int64(2), took.Step.Attempt)
	assert.Equal(t, calls.IdempotencyKey(&began.Step), calls.IdempotencyKey(&took.Step))

	_, err := calls.Begin(ctx, f.engine, f.project, f.run.ID, late)
	require.ErrorIs(t, err, calls.ErrNotAttached)
	f.attach(t, "shim-1") // the connection broke, the process did not die
	answer := f.begin(t, late)
	assert.Equal(t, calls.ActionDeny, answer.Action)
	assert.Contains(t, answer.Reason, "later pass")

	_, err = calls.Complete(ctx, f.engine, f.project, f.run.ID, began.Step.Seq,
		&calls.Completion{ClientCallID: late.ClientCallID, Result: json.RawMessage(`"late"`)})
	require.ErrorIs(t, err, calls.ErrNotHeld)
	step := f.complete(t, &took, c.ClientCallID, `"new"`)
	assert.JSONEq(t, `"new"`, string(step.Output.Value))
	require.Len(t, f.spans(t), 1)
	assert.Equal(t, "completed", f.spans(t)[0].Status)
}

// A write that ran when its executor died may have taken effect. No pass runs it again,
// however often an agent repeats it, until its result is known.
func TestAWriteInDoubtNeverRunsAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	first := f.attach(t, "shim-1")
	lost := first.mergeCall(`{"pr":1}`)
	began := f.begin(t, lost)
	first.die()

	second := f.attach(t, "shim-2")
	for range 3 {
		c := second.mergeCall(`{"pr":1}`)
		for range 2 {
			answer := f.begin(t, c)
			assert.Equal(t, calls.ActionDeny, answer.Action)
			assert.Contains(t, answer.Reason, "may have run")
			assert.Equal(t, began.Step.Seq, answer.Step.Seq)
		}
	}
	assert.Equal(t, calls.ActionExecute, f.begin(t, second.mergeCall(`{"pr":2}`)).Action, "another call runs")
	assert.Equal(t, journal.StepStatusInDoubt, f.detail(t).Steps[0].Status)

	// The result arrives late, over a new connection: the step is no longer in doubt.
	step := f.complete(t, &began, lost.ClientCallID, `{"merged":true}`)
	assert.Equal(t, journal.StepStatusCompleted, step.Status)
	third := f.attach(t, "shim-3")
	answer := f.begin(t, third.mergeCall(`{"pr":1}`))
	assert.Equal(t, calls.ActionReplay, answer.Action)
	assert.JSONEq(t, `{"merged":true}`, string(answer.Value))
}

// A live pass that lost the answer of a write holds each identical call up, its own too,
// until the result is known. A read whose answer is lost failed: it changed nothing.
func TestAnUnknownOutcome(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim-1")
	write, read := shim.mergeCall(`{"pr":1}`), shim.readCall(`{}`)
	broke := "the stream broke"
	lose := func(c *calls.Call) (began calls.Answer, st journal.Step) {
		began = f.begin(t, c)
		for range 2 { // the caller sends a completion again when it lost the answer
			var err error
			st, err = calls.Complete(ctx, f.engine, f.project, f.run.ID, began.Step.Seq,
				&calls.Completion{ClientCallID: c.ClientCallID, Error: &broke, OutcomeUnknown: true})
			require.NoError(t, err)
		}
		return began, st
	}

	began, step := lose(write)
	assert.Equal(t, journal.StepStatusInDoubt, step.Status)
	assert.Equal(t, broke, *step.Error)
	assert.Nil(t, step.EndedAt)
	assert.Equal(t, "running", f.spans(t)[0].Status)
	_, step = lose(read)
	assert.Equal(t, journal.StepStatusFailed, step.Status)

	for _, pass := range []*agent{shim, f.attach(t, "shim-2")} {
		answer := f.begin(t, pass.mergeCall(`{"pr":1}`))
		assert.Equal(t, calls.ActionDeny, answer.Action, pass.id)
		assert.Contains(t, answer.Reason, "may have run")
		assert.Equal(t, calls.ActionExecute, f.begin(t, pass.mergeCall(`{"pr":2}`)).Action, "another call runs")
	}
	step = f.complete(t, &began, write.ClientCallID, `{"merged":true}`)
	assert.Equal(t, journal.StepStatusCompleted, step.Status)
	assert.Nil(t, step.Error)
	assert.Equal(t, "completed", f.spans(t)[0].Status)
	assert.Equal(t, calls.ActionExecute, f.begin(t, shim.mergeCall(`{"pr":1}`)).Action)
}

// A call that its caller did not send upstream did not run, also when the caller lost its
// attachment in the meantime: the next pass runs it.
func TestAbandon(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim-1")
	abandon := func(answer *calls.Answer, clientCallID string) (journal.Step, error) {
		return calls.Abandon(ctx, f.engine, f.project, f.run.ID, answer.Step.Seq, clientCallID)
	}

	done := shim.mergeCall(`{"pr":1}`)
	completed := f.begin(t, done)
	f.complete(t, &completed, done.ClientCallID, `1`)
	_, err := abandon(&completed, done.ClientCallID)
	require.ErrorIs(t, err, calls.ErrNotHeld, "it ran")

	lost := shim.mergeCall(`{"pr":3}`)
	upstream, text := f.begin(t, lost), "the MCP server ended"
	_, err = calls.Complete(ctx, f.engine, f.project, f.run.ID, upstream.Step.Seq,
		&calls.Completion{ClientCallID: lost.ClientCallID, Error: &text, OutcomeUnknown: true})
	require.NoError(t, err)
	_, err = abandon(&upstream, lost.ClientCallID)
	require.ErrorIs(t, err, calls.ErrNotHeld, "it went upstream")

	c := shim.mergeCall(`{"pr":2}`)
	began := f.begin(t, c)
	_, err = abandon(&began, "")
	require.ErrorIs(t, err, calls.ErrInvalidCall)
	_, err = abandon(&began, "other")
	require.ErrorIs(t, err, calls.ErrNotHeld)
	shim.die()
	require.Equal(t, journal.StepStatusInDoubt, f.detail(t).Steps[2].Status)
	step, err := abandon(&began, c.ClientCallID)
	require.NoError(t, err)
	assert.Equal(t, journal.StepStatusAbandoned, step.Status)
	assert.NotNil(t, step.EndedAt)
	assert.Equal(t, "failed", f.spans(t)[2].Status)
	again, err := abandon(&began, c.ClientCallID)
	require.NoError(t, err)
	assert.Equal(t, step, again)
	_, err = calls.Complete(ctx, f.engine, f.project, f.run.ID, began.Step.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(`1`)})
	require.ErrorIs(t, err, calls.ErrNotHeld)

	next := f.attach(t, "shim-2")
	c = next.mergeCall(`{"pr":2}`)
	answer := f.begin(t, c)
	assert.Equal(t, calls.ActionExecute, answer.Action)
	assert.NotEqual(t, began.Step.Seq, answer.Step.Seq)

	// The next pass makes the call once, and finds the step that ran, not the abandoned one.
	f.complete(t, &answer, c.ClientCallID, `2`)
	next.die()
	answer = f.begin(t, f.attach(t, "shim-3").mergeCall(`{"pr":2}`))
	assert.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, json.RawMessage(`2`), answer.Value)
}

// The snapshots of a run have one entry for each server, and the last one of a server
// stays. They are no part of another project's run.
func TestToolCatalogs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	get := func(server string) (string, error) {
		catalog, err := calls.ToolCatalog(ctx, f.engine, f.project, f.run.ID, server)
		return string(catalog), err
	}
	_, err := get("github")
	require.ErrorIs(t, err, journal.ErrNotFound)

	large := `{"tools":[{"name":"merge","description":"` + strings.Repeat("<m>", journal.InlineLimit) + `"}]}`
	for _, put := range [][2]string{{"github", `{"tools":[]}`}, {"slack", `{"tools":[1]}`}, {"github", large}} {
		require.NoError(t, calls.PutToolCatalog(ctx, f.engine, f.project, f.run.ID, put[0], json.RawMessage(put[1])))
	}
	for server, want := range map[string]string{"github": large, "slack": `{"tools":[1]}`} {
		catalog, err := get(server)
		require.NoError(t, err)
		assert.Equal(t, want, catalog)
	}

	tooLarge := json.RawMessage(`"` + strings.Repeat("x", journal.MaxPayloadBytes) + `"`)
	require.ErrorIs(t, calls.PutToolCatalog(ctx, f.engine, f.project, f.run.ID, "github", tooLarge), journal.ErrPayloadTooLarge)
	require.ErrorIs(t, calls.PutToolCatalog(ctx, f.engine, uuid.New(), f.run.ID, "github", json.RawMessage(`1`)),
		journal.ErrNotFound, "another project")
	_, err = calls.ToolCatalog(ctx, f.engine, uuid.New(), f.run.ID, "github")
	require.ErrorIs(t, err, journal.ErrNotFound, "another project")
}

// The error of a call without a result is its outcome: a new pass gets the same one.
func TestANewPassGetsTheRecordedError(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	first := f.attach(t, "shim-1")
	c := first.mergeCall(`{}`)
	began := f.begin(t, c)
	refused := "connection refused"
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, began.Step.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &refused})
	require.NoError(t, err)
	first.die()

	second := f.attach(t, "shim-2")
	answer := f.begin(t, second.mergeCall(`{}`))
	assert.Equal(t, calls.ActionDeny, answer.Action)
	assert.Equal(t, refused, answer.Reason)
	assert.Equal(t, calls.ActionExecute, f.begin(t, second.mergeCall(`{}`)).Action, "the agent tries again")
}

// An SDK step is its name: the arguments are no part of its key, and a name with the
// separators of a key is not taken for another step.
func TestStepsWithNames(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	named := func(a *agent, name, args string) *calls.Call {
		c := a.mergeCall(args)
		c.Kind, c.Server, c.Tool, c.StepName, c.Occurrence = journal.StepKindStep, nil, nil, &name, 1
		return c
	}
	var up upstream
	first := f.attach(t, "sdk-1")
	up.run(t, f, named(first, "charge#1", `{"n":1}`))
	up.run(t, f, named(first, "charge", `{"n":2}`))
	first.die()
	assert.Equal(t, []string{"charge#1#1", "charge#2"}, f.stepKeys(t))

	second := f.attach(t, "sdk-2")
	answer := up.run(t, f, named(second, "charge", `{"n":3}`))
	assert.Equal(t, calls.ActionReplay, answer.Action)
	assert.JSONEq(t, `{"call":2}`, string(answer.Value))
	assert.Equal(t, 2, up.calls)
}

// The server runs a call only for an executor that is attached in the transaction that
// writes the step: the marking of its steps runs once, when the attachment ends, so a
// step that begins to run after it would run forever (#455).
func TestAnExecutorThatDiesWhileItsCallWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		time.Sleep(2 * shortGrace)
		shim := f.attach(t, "shim")

		// Every write waits, as behind a large ingest batch.
		free, held := make(chan struct{}), make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			assert.NoError(t, f.db.WithTx(context.Background(), func(store.Tx) error {
				close(held)
				<-free
				return nil
			}))
		})
		<-held
		wg.Go(func() {
			answer, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, shim.mergeCall(`{}`))
			assert.ErrorIs(t, err, calls.ErrNotAttached)
			assert.Empty(t, answer.Action)
		})
		synctest.Wait()
		wg.Go(shim.die)
		synctest.Wait()
		close(free)
		wg.Wait()
		assert.Empty(t, f.detail(t).Steps)
		assert.Empty(t, f.spans(t))
	})
}

// After a restart of the server, nobody knows for the start grace which passes live. The
// call of a new pass waits for that, and then depends on it.
func TestANewPassDuringTheStartGrace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		comesBack  bool
		wantAction calls.Action
		wantSeq    int64
	}{
		{name: "the old pass is dead", wantAction: calls.ActionReplay, wantSeq: 1},
		{name: "the old pass attaches again", comesBack: true, wantAction: calls.ActionExecute, wantSeq: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				const grace = 3 * time.Second
				f := newFixture(t, grace)
				var up upstream
				up.run(t, f, f.attach(t, "shim-1").mergeCall(`{}`))

				// The next server on the same file.
				f.engine.Close()
				f.engine = supervisor.New(f.db, grace)
				defer f.engine.Close()
				second := f.attach(t, "shim-2")
				start := time.Now()
				if tt.comesBack {
					go func() {
						time.Sleep(time.Second)
						f.attach(t, "shim-1")
					}()
				}
				answer := f.begin(t, second.mergeCall(`{}`))
				assert.Equal(t, tt.wantAction, answer.Action)
				assert.Equal(t, tt.wantSeq, answer.Step.Seq)
				want := grace
				if tt.comesBack {
					want = time.Second
				}
				assert.Equal(t, want, time.Since(start))
			})
		})
	}
}

// When the commit of a group fails, no caller in it is told to execute its call, and no
// step stays behind (#455).
func TestAFailedGroupCommitAnswersNobody(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		time.Sleep(2 * shortGrace)
		shim := f.attach(t, "shim")
		// SQLite checks this foreign key at the commit, and its parent never exists.
		f.exec(t, `
			CREATE TABLE commit_parent (id INTEGER PRIMARY KEY);
			CREATE TABLE commit_child (parent INTEGER REFERENCES commit_parent (id) DEFERRABLE INITIALLY DEFERRED);
			CREATE TRIGGER fail_commit AFTER INSERT ON engine_steps WHEN NEW.seq = 3
				BEGIN INSERT INTO commit_child VALUES (1); END;`)
		free, held := make(chan struct{}), make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			assert.NoError(t, f.db.WithTx(context.Background(), func(store.Tx) error {
				close(held)
				<-free
				return nil
			}))
		})
		<-held
		for range 8 {
			c := shim.mergeCall(`{}`)
			wg.Go(func() {
				answer, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, c)
				assert.ErrorContains(t, err, "FOREIGN KEY")
				assert.Empty(t, answer.Action)
			})
		}
		synctest.Wait()
		close(free)
		wg.Wait()
		assert.Empty(t, f.detail(t).Steps)
		assert.Empty(t, f.spans(t))
	})
}

// A result over the limit of the journal completes its step with the start of the result
// and a marker, and the call never runs again (#455).
func TestAResultOverTheLimit(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim-1")
	c := shim.mergeCall(`{}`)
	began := f.begin(t, c)
	// Three bytes for each character: the cut falls in the middle of one.
	result := `"` + strings.Repeat("€", journal.MaxPayloadBytes/3+1) + `"`

	step := f.complete(t, &began, c.ClientCallID, result)
	assert.Equal(t, journal.StepStatusCompleted, step.Status)
	assert.True(t, step.Output.Truncated)
	span := f.spans(t)[0]
	assert.Equal(t, "completed", span.Status)
	assert.True(t, *span.OutputTruncated)
	assert.Equal(t, int64(len(result)), *span.OutputOriginalSizeBytes)

	again := f.begin(t, c)
	shim.die()
	resumed := f.begin(t, f.attach(t, "shim-2").mergeCall(`{}`))
	for _, answer := range []calls.Answer{again, resumed} {
		assert.Equal(t, calls.ActionReplay, answer.Action)
		assert.True(t, answer.Step.Output.Truncated)
		var marker struct {
			Truncated bool   `json:"_truncated"`
			Original  int    `json:"original_size_bytes"`
			Preview   string `json:"preview"`
		}
		require.NoError(t, json.Unmarshal(answer.Value, &marker))
		assert.True(t, marker.Truncated)
		assert.Equal(t, len(result), marker.Original)
		assert.True(t, strings.HasPrefix(result, marker.Preview))
		assert.Greater(t, len(marker.Preview), 1<<19)
	}
}

// Arguments over the limit get no step, so the caller does not send the call.
func TestArgumentsOverTheLimit(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	c := f.attach(t, "shim").mergeCall(`"` + strings.Repeat("x", journal.MaxPayloadBytes) + `"`)
	_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, c)
	require.ErrorIs(t, err, journal.ErrPayloadTooLarge)
	assert.Empty(t, f.detail(t).Steps)
}

// Large values are stored by hash, and the caller still gets them in full.
func TestLargeValues(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim")
	args, result := `"`+strings.Repeat("a", 1<<20)+`"`, `"`+strings.Repeat("r", 1<<20)+`"`
	c := shim.mergeCall(args)
	for range 2 {
		answer := f.begin(t, c)
		assert.Equal(t, args, string(answer.Value))
		assert.NotEmpty(t, answer.Step.Input.SHA256)
	}
	answer := f.begin(t, c)
	f.complete(t, &answer, c.ClientCallID, result)
	assert.Equal(t, result, string(f.begin(t, c).Value))
}

func TestComplete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim")
	c := shim.mergeCall(`{}`)
	answer := f.begin(t, c)
	lost := "the stream broke"
	complete := func(completion *calls.Completion) (journal.Step, error) {
		return calls.Complete(ctx, f.engine, f.project, f.run.ID, answer.Step.Seq, completion)
	}

	for _, invalid := range []calls.Completion{
		{ClientCallID: c.ClientCallID},
		{ClientCallID: c.ClientCallID, Result: json.RawMessage(`1`), Error: &lost},
		{Result: json.RawMessage(`1`)},
		{ClientCallID: c.ClientCallID, Result: json.RawMessage(`1`), OutcomeUnknown: true},
	} {
		_, err := complete(&invalid)
		require.ErrorIs(t, err, calls.ErrInvalidCall)
	}
	_, err := complete(&calls.Completion{ClientCallID: "other", Result: json.RawMessage(`1`)})
	require.ErrorIs(t, err, calls.ErrNotHeld)
	_, err = calls.Complete(ctx, f.engine, f.project, f.run.ID, 7, &calls.Completion{ClientCallID: c.ClientCallID, Error: &lost})
	require.ErrorIs(t, err, journal.ErrNotFound)
	_, err = calls.Complete(ctx, f.engine, uuid.New(), f.run.ID, answer.Step.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &lost})
	require.ErrorIs(t, err, journal.ErrNotFound, "another project")

	// JSON null is a result.
	done, err := complete(&calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(`null`)})
	require.NoError(t, err)
	assert.Equal(t, journal.StepStatusCompleted, done.Status)
	assert.Equal(t, "null", string(f.begin(t, c).Value))
	again, err := complete(&calls.Completion{ClientCallID: c.ClientCallID, Error: &lost})
	require.NoError(t, err)
	assert.Equal(t, done, again, "the first end of a call stays")
}

func TestEndRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	failure := "exit status 1"
	tests := []struct {
		end        calls.RunEnd
		wantGate   journal.GateStatus
		wantErrors int32
	}{
		{end: calls.RunEnd{Status: journal.RunStatusCompleted, Output: json.RawMessage(`{"ok":true}`)}, wantGate: journal.GateStatusPending},
		{end: calls.RunEnd{Status: journal.RunStatusFailed, Error: &failure}, wantGate: journal.GateStatusPending, wantErrors: 1},
		{end: calls.RunEnd{Status: journal.RunStatusCancelled}, wantGate: journal.GateStatusCancelled, wantErrors: 1},
	}
	for _, tt := range tests {
		t.Run(string(tt.end.Status), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			shim := f.attach(t, "shim")
			c := shim.mergeCall(`{}`)
			running := f.begin(t, c)
			var gate journal.Gate
			require.NoError(t, f.engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) (err error) {
				gate, err = tx.InsertGate(ctx, &journal.Gate{
					ProjectID: f.project, Kind: journal.GateKindApproval, Status: journal.GateStatusPending,
					RunID: f.run.ID, Seq: running.Step.Seq, OriginRunID: f.run.ID, OnTimeout: journal.GateTimeoutDeny,
					ExpiresAt: tx.Now().Add(time.Hour),
				})
				return err
			}))

			run, err := calls.EndRun(ctx, f.engine, f.project, f.run.ID, &tt.end)
			require.NoError(t, err)
			assert.Equal(t, tt.end.Status, run.Status)
			assert.Equal(t, tt.end.Error, run.Error)
			trace := f.trace(t)
			assert.Equal(t, string(tt.end.Status), trace.Status)
			assert.Equal(t, *run.EndedAt, *trace.EndTime)
			assert.Equal(t, tt.wantErrors, *trace.ErrorCount)
			assert.Equal(t, tt.wantGate, f.detail(t).Gates[0].Status)
			assert.Equal(t, gate.ID, f.detail(t).Gates[0].ID)

			again, err := calls.EndRun(ctx, f.engine, f.project, f.run.ID, &tt.end)
			require.NoError(t, err)
			assert.Equal(t, run, again)
			other := journal.RunStatusCompleted
			if tt.end.Status == other {
				other = journal.RunStatusFailed
			}
			_, err = calls.EndRun(ctx, f.engine, f.project, f.run.ID, &calls.RunEnd{Status: other})
			require.ErrorIs(t, err, calls.ErrRunEnded)

			// No call begins on the run, not even one that was sent before. The result of
			// the call that still runs is not lost.
			for _, late := range []*calls.Call{c, shim.mergeCall(`{}`)} {
				_, err = calls.Begin(ctx, f.engine, f.project, f.run.ID, late)
				require.ErrorIs(t, err, calls.ErrRunEnded)
			}
			assert.Equal(t, journal.StepStatusCompleted, f.complete(t, &running, c.ClientCallID, `{}`).Status)
			assert.Equal(t, string(tt.end.Status), f.trace(t).Status)
		})
	}
}

func TestCreateRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	key := "nightly"
	keyed := f.newRun()
	keyed.RunKey = &key
	first, err := calls.CreateRun(ctx, f.engine, keyed, nil)
	require.NoError(t, err)
	again := f.newRun()
	again.RunKey = &key
	second, err := calls.CreateRun(ctx, f.engine, again, nil)
	require.NoError(t, err)
	assert.Equal(t, first, second)

	// A run joins the trace that its caller works in, which can have spans already.
	var ingested store.Trace
	const external = "4bf92f3577b34da6a3ce929d0e0e4736"
	require.NoError(t, f.db.WithTx(ctx, func(tx store.Tx) (err error) {
		ingested, err = tx.UpsertTrace(ctx, &store.UpsertTraceParams{ProjectID: f.project, TraceID: external, Status: "completed"})
		return err
	}))
	tc := &calls.TraceContext{Traceparent: "00-" + external + "-00f067aa0ba902b7-01"}
	joined, err := calls.CreateRun(ctx, f.engine, f.newRun(), tc)
	require.NoError(t, err)
	assert.Equal(t, ingested.ID, joined.TraceID)
	f.run = joined
	assert.Equal(t, "running", f.trace(t).Status)
	_, err = calls.CreateRun(ctx, f.engine, f.newRun(), tc)
	require.ErrorIs(t, err, journal.ErrTraceHasRun)

	// The step is a child of the caller's span when both are in the run's trace.
	shim := f.attach(t, "shim")
	inside, outside := shim.mergeCall(`{}`), shim.mergeCall(`{}`)
	inside.Trace = tc
	outside.Trace = &calls.TraceContext{Traceparent: "00-" + strings.Repeat("a", 32) + "-00f067aa0ba902b7-01"}
	f.begin(t, inside)
	f.begin(t, outside)
	spans := f.spans(t)
	require.Len(t, spans, 2)
	assert.Equal(t, "00f067aa0ba902b7", *spans[0].ParentSpanID)
	assert.Nil(t, spans[1].ParentSpanID)
}

// A call without a run id joins the run of its baggage, of its trace or of its executor,
// in that order, or opens one.
func TestResolve(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim")
	resolve := func(tc *calls.TraceContext) (journal.Run, error) {
		c := shim.mergeCall(`{}`)
		c.Trace = tc
		answer, err := calls.Resolve(ctx, f.engine, f.project, c)
		if err != nil {
			return journal.Run{}, err
		}
		assert.Equal(t, calls.ActionExecute, answer.Action)
		reads, err := f.engine.Journal(ctx)
		require.NoError(t, err)
		detail, err := reads.GetRun(ctx, f.project, answer.Step.RunID)
		return detail.Run, err
	}
	traced := &calls.TraceContext{Traceparent: "00-" + strings.Repeat("b", 32) + "-00f067aa0ba902b7-01"}

	bound, err := resolve(nil)
	require.NoError(t, err)
	assert.Equal(t, "shim", bound.Name)
	assert.NotEqual(t, f.run.ID, bound.ID)
	same, err := resolve(nil)
	require.NoError(t, err)
	assert.Equal(t, bound.ID, same.ID)

	onTrace, err := resolve(traced)
	require.NoError(t, err)
	assert.NotEqual(t, bound.ID, onTrace.ID)
	same, err = resolve(traced)
	require.NoError(t, err)
	assert.Equal(t, onTrace.ID, same.ID)

	named, err := resolve(&calls.TraceContext{Traceparent: traced.Traceparent, Baggage: "continua.run=" + f.run.ID.String()})
	require.NoError(t, err)
	assert.Equal(t, f.run.ID, named.ID)
	_, err = resolve(&calls.TraceContext{Baggage: "continua.run=" + uuid.NewString()})
	require.ErrorIs(t, err, journal.ErrNotFound)

	_, err = calls.EndRun(ctx, f.engine, f.project, bound.ID, &calls.RunEnd{Status: journal.RunStatusCompleted})
	require.NoError(t, err)
	next, err := resolve(nil)
	require.NoError(t, err)
	assert.NotEqual(t, bound.ID, next.ID, "the run of the executor has ended")
}

// The first calls of an executor arrive together, and make one run.
func TestResolveAtTheSameMoment(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim")
	runs := make(chan uuid.UUID, 8)
	var wg sync.WaitGroup
	for range cap(runs) {
		c := shim.mergeCall(`{}`)
		wg.Go(func() {
			answer, err := calls.Resolve(context.Background(), f.engine, f.project, c)
			assert.NoError(t, err)
			runs <- answer.Step.RunID
		})
	}
	wg.Wait()
	first := <-runs
	for len(runs) > 0 {
		assert.Equal(t, first, <-runs)
	}
}
