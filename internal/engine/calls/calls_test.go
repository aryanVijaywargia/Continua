package calls_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// shortGrace is the start grace of a test in which no executor has to attach again.
const shortGrace = time.Millisecond

// leaveWait is how long a write waits for another live pass that made the same call.
const leaveWait = 250 * time.Millisecond

// schema is a SQLite file with the platform and the engine schemas, which TestMain makes once.
// Each fixture starts from a copy: a migration of each new file took most of the time of a small
// test under -race.
var schema []byte

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "calls-schema")
	if err == nil {
		schema, err = migrated(filepath.Join(dir, "continua.db"))
	}
	code := 1
	if err == nil {
		code = m.Run()
	} else {
		fmt.Fprintln(os.Stderr, "make the schema of the fixtures:", err)
	}
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// migrated returns the content of a new SQLite file at path with both schemas.
func migrated(path string) ([]byte, error) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	err = journal.New(db).Migrate(ctx)
	if err == nil {
		// The content is in the file, and none is left in the write-ahead log.
		_, err = db.WriteDB().ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	}
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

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
	require.NoError(t, os.WriteFile(path, schema, 0o600))
	f := &fixture{path: path, db: openStore(t, path)}
	project, err := f.db.GetOrCreateProjectByName(ctx, "engine")
	require.NoError(t, err)
	f.project = project.ID
	f.engine = supervisor.New(f.db, grace)
	t.Cleanup(f.engine.Close)
	f.run, err = calls.CreateRun(ctx, f.engine, f.newRun(), nil)
	require.NoError(t, err)
	// The end of an attachment marks no step during the start grace, so a test begins after it.
	liveness, err := f.engine.AwaitLiveness(ctx, "nobody")
	require.NoError(t, err)
	require.Equal(t, supervisor.LivenessGone, liveness)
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

// stepCall returns the agent's next call of the SDK step with this name, a write.
func (a *agent) stepCall(name, args string) *calls.Call {
	c := a.mergeCall(args)
	a.occurrence[args]--
	a.occurrence[name]++
	c.Kind, c.Server, c.Tool, c.StepName = journal.StepKindStep, nil, nil, &name
	c.Occurrence = a.occurrence[name]
	return c
}

func (f *fixture) begin(t *testing.T, c *calls.Call) calls.Answer {
	t.Helper()
	answer, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, c)
	require.NoError(t, err)
	return answer
}

// assertInDoubt checks that the call waits on the pending in_doubt gate of the step with this
// seq: an equal write may have run, and a user decides (#591).
func assertInDoubt(t *testing.T, answer *calls.Answer, seq int64) {
	t.Helper()
	assert.Equal(t, calls.ActionWait, answer.Action)
	assert.Equal(t, seq, answer.Step.Seq)
	if assert.NotNil(t, answer.Gate) {
		assert.Equal(t, journal.GateKindInDoubt, answer.Gate.Kind)
		assert.Equal(t, journal.GateStatusPending, answer.Gate.Status)
		assert.Equal(t, seq, answer.Gate.Seq)
		assert.Equal(t, answer.Gate.ID, *answer.Step.GateID)
	}
}

func (f *fixture) complete(t *testing.T, answer *calls.Answer, clientCallID, result string) journal.Step {
	t.Helper()
	step, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
		&calls.Completion{ClientCallID: clientCallID, Result: json.RawMessage(result)})
	require.NoError(t, err)
	return step
}

// abandon begins a call that does not go upstream, and returns its step.
func (f *fixture) abandon(t *testing.T, c *calls.Call) journal.Step {
	t.Helper()
	answer := f.begin(t, c)
	require.Equal(t, calls.ActionExecute, answer.Action)
	step, err := calls.Abandon(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq, c.ClientCallID, nil)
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

// The keyword search finds what the journal writes: the trace of a run and the spans of its
// steps (#614).
func TestSearchFindsTheStepsOfARun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	answer := f.begin(t, f.attach(t, "shim").mergeCall(`{}`))

	scope := store.BoundScope(f.project)
	spans, err := f.db.SearchSpans(ctx, store.SpanSearch{Scope: scope, Query: "merge", Limit: 10})
	require.NoError(t, err)
	require.Len(t, spans, 1)
	assert.Equal(t, answer.Step.SpanID, spans[0].SpanID)
	traces, err := f.db.ListTracesFiltered(ctx, store.TraceFilter{Scope: scope, Query: "agent", ByRank: true, Limit: 10})
	require.NoError(t, err)
	require.Len(t, traces.Traces, 1)
	assert.Equal(t, f.run.TraceID, traces.Traces[0].ID)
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
		// noGate is true for a step that no gate holds.
		noGate bool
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
		{status: journal.StepStatusInDoubt, want: calls.ActionWait},
		{status: journal.StepStatusInDoubt, noGate: true, want: calls.ActionDeny, reason: "may have run"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s, no gate %t", tt.status, tt.noGate), func(t *testing.T) {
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
				if tt.noGate {
					st.GateID = nil
				}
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

// A repeated begin shows the gate of its step as every read does: expired once its time
// passed, also before a write records it. A gate that denies on timeout holds nothing any
// more, so the call is denied, with a reason for its kind of gate.
func TestRepeatedBeginAfterTheGateExpired(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		kind      journal.GateKind
		status    journal.StepStatus
		onTimeout journal.GateTimeoutAction
		want      calls.Action
		reason    string
	}{
		{
			name: "an approval that denies", kind: journal.GateKindApproval, status: journal.StepStatusAwaitingGate,
			onTimeout: journal.GateTimeoutDeny, want: calls.ActionDeny, reason: "nobody approved it in time",
		},
		{
			name: "an approval that allows", kind: journal.GateKindApproval, status: journal.StepStatusAwaitingGate,
			onTimeout: journal.GateTimeoutAllow, want: calls.ActionWait,
		},
		{
			name: "a divergence", kind: journal.GateKindDivergence, status: journal.StepStatusAwaitingGate,
			onTimeout: journal.GateTimeoutDeny, want: calls.ActionDeny, reason: "differs from the recorded run",
		},
		{
			name: "a write in doubt", kind: journal.GateKindInDoubt, status: journal.StepStatusInDoubt,
			onTimeout: journal.GateTimeoutDeny, want: calls.ActionDeny, reason: "may have run before",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, shortGrace)
			c := f.attach(t, "shim").mergeCall(`{}`)
			first := f.begin(t, c)
			require.NoError(t, f.engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
				gate, err := tx.InsertGate(ctx, &journal.Gate{
					ProjectID: f.project, Kind: tt.kind, Status: journal.GateStatusPending,
					RunID: f.run.ID, Seq: first.Step.Seq, OriginRunID: f.run.ID, OnTimeout: tt.onTimeout,
					ExpiresAt: tx.Now(),
				})
				if err != nil {
					return err
				}
				st := first.Step
				st.Status, st.GateID = tt.status, &gate.ID
				_, err = tx.UpdateStep(ctx, &st)
				return err
			}))

			answer := f.begin(t, c)
			assert.Equal(t, tt.want, answer.Action)
			assert.Contains(t, answer.Reason, tt.reason)
			if tt.want == calls.ActionWait {
				assert.Equal(t, journal.GateStatusExpired, answer.Gate.Status)
			}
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

// A pass that ran a call itself is past what the passes before it left, so a result that a
// parallel pass leaves later is not its own: each further call of the pass runs.
func TestAPassThatRanACallGetsNoResultOfAParallelPass(t *testing.T) {
	t.Parallel()
	merge := func(a *agent) *calls.Call { return a.mergeCall(`{"msg":"ping"}`) }
	users := func(a *agent) *calls.Call {
		return a.stepCall("charge", fmt.Sprintf(`{"user":"%s-%d"}`, a.id, a.calls))
	}
	for _, tt := range []struct {
		name string
		call func(*agent) *calls.Call
		// parallel is how many calls the other pass makes before it ends.
		parallel int
	}{
		{"a write", merge, 1},
		{"a write with the same number", merge, 3},
		{"a read", func(a *agent) *calls.Call { return a.readCall(`{"status":"ci"}`) }, 3},
		{"steps with one name and other arguments", users, 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				var up upstream
				first, second := f.attach(t, "shim-1"), f.attach(t, "shim-2")
				for range tt.parallel {
					require.Equal(t, calls.ActionExecute, up.run(t, f, tt.call(first)).Action)
				}
				require.Equal(t, calls.ActionExecute, up.run(t, f, tt.call(second)).Action)
				first.die()
				for range 3 {
					assert.Equal(t, calls.ActionExecute, up.run(t, f, tt.call(second)).Action)
				}
				assert.Equal(t, tt.parallel+4, up.calls)
			})
		})
	}

	t.Run("a later pass took its step over", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		var up upstream
		first := f.attach(t, "shim-1")
		up.run(t, f, merge(first))
		first.die() // the connection broke, the process did not die
		second := f.attach(t, "shim-2")
		require.Equal(t, calls.ActionReplay, up.run(t, f, merge(second)).Action)
		require.Equal(t, calls.ActionExecute, up.run(t, f, merge(second)).Action)
		second.die()
		f.attach(t, "shim-1")
		assert.Equal(t, calls.ActionExecute, up.run(t, f, merge(first)).Action)
	})
}

// The server learns that a pass died when its attachment ends, and the next pass can begin
// a call before that. A write that would run beside an equal one of the other pass waits for
// it a moment, and then gets what that pass left. Every other call is answered at once.
func TestAWriteWaitsForAPassThatLeaves(t *testing.T) {
	t.Parallel()
	const leaves = 40 * time.Millisecond
	merge := func(a *agent) *calls.Call { return a.mergeCall(`{}`) }
	second := func(a *agent) *calls.Call { merge(a); return merge(a) }
	read := func(a *agent) *calls.Call { return a.readCall(`{}`) }
	for _, tt := range []struct {
		name string
		// before is the call of the first pass, which got a result unless it is running.
		before    func(*agent) *calls.Call
		running   bool
		next      func(*agent) *calls.Call
		stays     bool
		want      calls.Action
		wantAfter time.Duration
	}{
		{name: "result", before: merge, next: merge, want: calls.ActionReplay, wantAfter: leaves},
		{name: "result of another occurrence", before: second, next: merge, want: calls.ActionReplay, wantAfter: leaves},
		{name: "no result", before: merge, running: true, next: merge, want: calls.ActionWait, wantAfter: leaves},
		{name: "no result of another occurrence", before: second, running: true, next: merge, want: calls.ActionWait, wantAfter: leaves},
		{
			name: "step with other arguments", before: func(a *agent) *calls.Call { return a.stepCall("charge", `{"at":1}`) },
			next: func(a *agent) *calls.Call { return a.stepCall("charge", `{"at":2}`) }, want: calls.ActionReplay, wantAfter: leaves,
		},
		{name: "the other pass lives on", before: merge, next: merge, stays: true, want: calls.ActionExecute, wantAfter: leaveWait},
		{name: "another call", before: merge, next: func(a *agent) *calls.Call { return a.mergeCall(`{"pr":2}`) }, want: calls.ActionExecute},
		{name: "a read", before: read, next: read, want: calls.ActionExecute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				first, next := f.attach(t, "shim-1"), f.attach(t, "shim-2")
				c := tt.before(first)
				if began := f.begin(t, c); !tt.running {
					f.complete(t, &began, c.ClientCallID, `"done"`)
				}
				if !tt.stays {
					time.AfterFunc(leaves, first.die)
				}
				start := time.Now()
				answer := f.begin(t, tt.next(next))
				assert.Equal(t, tt.want, answer.Action)
				assert.Equal(t, tt.wantAfter, time.Since(start))
				time.Sleep(leaves)
			})
		})
	}
}

// Two new passes wait for one that leaves. One gets its result and is now itself a live pass
// with the same call, for which the other waits only the rest of its time.
func TestTwoWritesWaitForOnePass(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const leaves = 40 * time.Millisecond
		f := newFixture(t, shortGrace)
		first := f.attach(t, "shim-1")
		c := first.mergeCall(`{}`)
		began := f.begin(t, c)
		f.complete(t, &began, c.ClientCallID, `"done"`)
		time.AfterFunc(leaves, first.die)

		start := time.Now()
		var mu sync.Mutex
		after := make(map[calls.Action]time.Duration)
		var wg sync.WaitGroup
		for _, next := range []*agent{f.attach(t, "shim-2"), f.attach(t, "shim-3")} {
			wg.Go(func() {
				answer := f.begin(t, next.mergeCall(`{}`))
				mu.Lock()
				defer mu.Unlock()
				after[answer.Action] = time.Since(start)
			})
		}
		wg.Wait()
		assert.Equal(t, map[calls.Action]time.Duration{calls.ActionReplay: leaves, calls.ActionExecute: leaveWait}, after)
	})
}

// The wait for another pass ends with the request, and when the server stops. No step
// begins then.
func TestTheWaitForAnotherPassEnds(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		end  func(f *fixture, cancel func())
		want error
	}{
		{"the caller leaves", func(_ *fixture, cancel func()) { cancel() }, context.Canceled},
		{"the server stops", func(f *fixture, _ func()) { f.engine.Stop() }, supervisor.ErrStopping},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				first, second := f.attach(t, "shim-1"), f.attach(t, "shim-2")
				f.begin(t, first.mergeCall(`{}`))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				time.AfterFunc(time.Millisecond, func() { tt.end(f, cancel) })
				start := time.Now()
				_, err := calls.Begin(ctx, f.engine, f.project, f.run.ID, second.mergeCall(`{}`))
				require.ErrorIs(t, err, tt.want)
				assert.Equal(t, time.Millisecond, time.Since(start))
				assert.Len(t, f.detail(t).Steps, 1)
			})
		})
	}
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
// however often an agent repeats it, until its result is known: each call waits on the one
// in_doubt gate of the step, and the late result cancels it (#591).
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
			assertInDoubt(t, &answer, began.Step.Seq)
		}
	}
	assert.Equal(t, calls.ActionExecute, f.begin(t, second.mergeCall(`{"pr":2}`)).Action, "another call runs")
	detail := f.detail(t)
	assert.Equal(t, journal.StepStatusInDoubt, detail.Steps[0].Status)
	require.Len(t, detail.Gates, 1)
	gate := detail.Gates[0]
	assert.Equal(t, journal.GateKindInDoubt, gate.Kind)
	assert.Equal(t, journal.GateStatusPending, gate.Status)
	assert.Equal(t, began.Step.Seq, gate.Seq)
	assert.Equal(t, began.Step.Input, gate.Input)
	assert.Equal(t, journal.GateTimeoutDeny, gate.OnTimeout)
	assert.Equal(t, &gate.ID, detail.Steps[0].GateID)

	// The result arrives late, over a new connection: the step is no longer in doubt.
	step := f.complete(t, &began, lost.ClientCallID, `{"merged":true}`)
	assert.Equal(t, journal.StepStatusCompleted, step.Status)
	assert.Equal(t, journal.GateStatusCancelled, f.detail(t).Gates[0].Status, "nobody has to decide")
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
		assertInDoubt(t, &answer, began.Step.Seq)
		assert.Equal(t, calls.ActionExecute, f.begin(t, pass.mergeCall(`{"pr":2}`)).Action, "another call runs")
	}
	step = f.complete(t, &began, write.ClientCallID, `{"merged":true}`)
	assert.Equal(t, journal.StepStatusCompleted, step.Status)
	assert.Nil(t, step.Error)
	assert.Equal(t, "completed", f.spans(t)[0].Status)
	assert.Equal(t, calls.ActionReplay, f.begin(t, shim.mergeCall(`{"pr":1}`)).Action, "the call was denied")
	assert.Equal(t, calls.ActionExecute, f.begin(t, shim.mergeCall(`{"pr":1}`)).Action)
}

// A call in doubt may have run. A read, and a write that the run's policy marks idempotent,
// run again as the same step, with the same idempotency key and no gate. Every other write
// waits on an in_doubt gate (design 3.4, #591).
func TestACallInDoubtRunsAgainOnlyWhenItIsSafe(t *testing.T) {
	t.Parallel()
	write := journal.StepEffectWrite
	charge := func(a *agent) *calls.Call {
		c := a.readCall(`{"amount":5}`)
		tool := "charge"
		c.Tool, c.EffectHint = &tool, &write
		return c
	}
	merge := func(a *agent) *calls.Call { return a.mergeCall(`{"pr":1}`) }
	tests := []struct {
		name   string
		policy string
		first  func(*agent) *calls.Call
		// next is the call of the next pass, or the first call again.
		next func(*agent) *calls.Call
		// unknown loses the answer of the first call in its own pass, which makes it again.
		unknown bool
		wantRun bool
	}{
		{name: "a read", first: func(a *agent) *calls.Call { return a.readCall(`{}`) }, wantRun: true},
		{name: "a write", first: merge},
		{name: "a write whose answer is lost", first: merge, unknown: true},
		{
			name: "an idempotent MCP tool", first: merge, wantRun: true,
			policy: `{"servers": {"github": {"tools": [{"match": "merge", "idempotent": true}]}}}`,
		},
		{
			name: "an idempotent MCP tool whose answer is lost", first: merge, unknown: true, wantRun: true,
			policy: `{"servers": {"github": {"tools": [{"match": "merge", "idempotent": true}]}}}`,
		},
		{
			name: "an idempotent SDK tool", first: charge, wantRun: true,
			policy: `{"servers": {"sdk": {"tools": [{"match": "charge", "idempotent": true}]}}}`,
		},
		{
			name: "an SDK tool under its MCP name", first: charge,
			policy: `{"servers": {"github": {"tools": [{"match": "charge", "idempotent": true}]}}}`,
		},
		{
			name: "a rule that only the policy can check", first: merge,
			policy: `{"servers": {"github": {"tools": [{"match": "merge", "idempotent": true, "when": {"path": "$.pr", "op": "==", "value": 1}}]}}}`,
		},
		{
			name: "a rule with a when of null", first: merge, wantRun: true,
			policy: `{"servers": {"github": {"tools": [{"match": "merge", "idempotent": true, "when": null}]}}}`,
		},
		{
			name: "a rule before the idempotent one", first: merge,
			policy: `{"servers": {"github": {"tools": [{"match": "merge"}, {"match": "*", "idempotent": true}]}}}`,
		},
		{
			name: "an idempotent step with other arguments", policy: `{"servers": {"sdk": {"tools": [{"match": "charge", "idempotent": true}]}}}`,
			first: func(a *agent) *calls.Call { return a.stepCall("charge", `{"at":1}`) },
			next:  func(a *agent) *calls.Call { return a.stepCall("charge", `{"at":2}`) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			if tt.policy != "" {
				f.usePolicy(t, tt.policy)
			}
			next := tt.next
			if next == nil {
				next = tt.first
			}
			first := f.attach(t, "shim-1")
			c := tt.first(first)
			began := f.begin(t, c)
			require.Equal(t, calls.ActionExecute, began.Action)
			again := first
			if tt.unknown {
				broke := "the stream broke"
				_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, began.Step.Seq,
					&calls.Completion{ClientCallID: c.ClientCallID, Error: &broke, OutcomeUnknown: true})
				require.NoError(t, err)
			} else {
				first.die()
				again = f.attach(t, "shim-2")
			}

			answer := f.begin(t, next(again))
			if !tt.wantRun {
				assertInDoubt(t, &answer, began.Step.Seq)
				assert.Equal(t, journal.StepStatusInDoubt, f.detail(t).Steps[0].Status)
				return
			}
			assert.Equal(t, calls.ActionExecute, answer.Action)
			assert.Equal(t, began.Step.Seq, answer.Step.Seq)
			assert.Equal(t, int64(2), answer.Step.Attempt)
			assert.Equal(t, calls.IdempotencyKey(&began.Step), calls.IdempotencyKey(&answer.Step))
			assert.Equal(t, journal.StepStatusRunning, answer.Step.Status)
			assert.Nil(t, answer.Step.Error)
			assert.Empty(t, f.detail(t).Gates)
			step := f.complete(t, &answer, *answer.Step.ClientCallID, `"done"`)
			assert.Equal(t, journal.StepStatusCompleted, step.Status)
			require.Len(t, f.spans(t), 1)
			assert.Equal(t, "completed", f.spans(t)[0].Status)
		})
	}
}

// The agent of a call with an unknown outcome saw an error. When the outcome arrives before
// the agent makes the call again, the call gets it and does not run twice.
func TestAnUnknownOutcomeThatArrivesBeforeTheRetry(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim-1")
	c, broke := shim.mergeCall(`{}`), "the stream broke"
	began := f.begin(t, c)
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, began.Step.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &broke, OutcomeUnknown: true})
	require.NoError(t, err)
	f.complete(t, &began, c.ClientCallID, `"done"`)

	again := shim.mergeCall(`{}`)
	answer := f.begin(t, again)
	assert.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, began.Step.Seq, answer.Step.Seq)
	assert.Equal(t, json.RawMessage(`"done"`), answer.Value)
	for _, repeated := range []*calls.Call{c, again} {
		assert.Equal(t, calls.ActionReplay, f.begin(t, repeated).Action, "the begin, sent again")
	}
	assert.Equal(t, calls.ActionExecute, f.begin(t, shim.mergeCall(`{}`)).Action, "a further call is wanted")
}

// A call that its caller did not send upstream did not run, also when the caller lost its
// attachment in the meantime: the next pass runs it.
func TestAbandon(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim-1")
	abandon := func(answer *calls.Answer, clientCallID string) (journal.Step, error) {
		return calls.Abandon(ctx, f.engine, f.project, f.run.ID, answer.Step.Seq, clientCallID, nil)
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
	assert.Equal(t, "completed", f.spans(t)[2].Status, "nothing failed")
	assert.Zero(t, *f.trace(t).ErrorCount)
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

// A completion of an abandoned step shows that the call went upstream after all. The step
// stays as it is, and the server warns about it. This test does not run beside others: it
// reads the log of the process.
func TestACompletionOfAnAbandonedStepIsLogged(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	f := newFixture(t, shortGrace)
	shim := f.attach(t, "shim-1")
	abandoned, held := shim.mergeCall(`{"pr":1}`), shim.mergeCall(`{"pr":2}`)
	f.abandon(t, abandoned)
	f.begin(t, held)
	complete := func(seq int64, clientCallID string) error {
		_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, seq,
			&calls.Completion{ClientCallID: clientCallID, Result: json.RawMessage(`1`)})
		return err
	}

	require.ErrorIs(t, complete(2, abandoned.ClientCallID), calls.ErrNotHeld)
	require.ErrorIs(t, complete(1, held.ClientCallID), calls.ErrNotHeld)
	assert.Empty(t, log.String(), "a caller that never held the step says nothing about it")
	require.ErrorIs(t, complete(1, abandoned.ClientCallID), calls.ErrNotHeld)
	assert.Contains(t, log.String(), fmt.Sprintf("level=WARN msg=engine_abandoned_step_went_upstream run_id=%s seq=1 effect=write", f.run.ID))
	assert.Equal(t, journal.StepStatusAbandoned, f.detail(t).Steps[0].Status)
}

// The snapshots of a run have one entry for each server, and the last one of a server
// stays. They are no part of another project's run.
func TestToolCatalogs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	get := func(server string) (string, error) {
		catalog, err := calls.ToolCatalog(ctx, f.engine, f.project, f.run.ID, server, false)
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
	_, err = calls.ToolCatalog(ctx, f.engine, uuid.New(), f.run.ID, "github", false)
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
	var up upstream
	first := f.attach(t, "sdk-1")
	up.run(t, f, first.stepCall("charge#1", `{"n":1}`))
	up.run(t, f, first.stepCall("charge", `{"n":2}`))
	first.die()
	assert.Equal(t, []string{"charge#1#1", "charge#2"}, f.stepKeys(t))

	second := f.attach(t, "sdk-2")
	answer := up.run(t, f, second.stepCall("charge", `{"n":3}`))
	assert.Equal(t, calls.ActionReplay, answer.Action)
	assert.JSONEq(t, `{"call":2}`, string(answer.Value))
	assert.Equal(t, 2, up.calls)
}

// A call that was denied because an equal write was in doubt does not run later, when the
// result of that write is known: the agent that tries again gets the result. It does so
// whether the pass that made the write stays away or attaches again (#455).
func TestARetryAfterADenialNeverRuns(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                        string
		backBefore, backAfterResult bool
	}{
		{name: "the first pass stays away"},
		{name: "the first pass is back before its result", backBefore: true},
		{name: "the first pass is back after its result", backAfterResult: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			first := f.attach(t, "shim-1")
			lost := first.mergeCall(`{"pr":1}`)
			began := f.begin(t, lost)
			require.Equal(t, calls.ActionExecute, began.Action)
			first.die()

			second := f.attach(t, "shim-2")
			denied := second.mergeCall(`{"pr":1}`)
			require.Equal(t, calls.ActionWait, f.begin(t, denied).Action)
			if tt.backBefore {
				f.attach(t, "shim-1")
			}
			for _, c := range []*calls.Call{denied, second.mergeCall(`{"pr":1}`)} {
				answer := f.begin(t, c)
				assertInDoubt(t, &answer, began.Step.Seq)
			}

			done := f.complete(t, &began, lost.ClientCallID, `{"merged":true}`)
			if tt.backAfterResult {
				f.attach(t, "shim-1")
			}
			assert.Equal(t, calls.ActionDeny, f.begin(t, denied).Action, "a denied call stays denied")
			retry := second.mergeCall(`{"pr":1}`)
			for range 2 {
				answer := f.begin(t, retry)
				assert.Equal(t, calls.ActionReplay, answer.Action)
				assert.JSONEq(t, `{"merged":true}`, string(answer.Value))
				assert.Equal(t, began.Step.Seq, answer.Step.Seq)
				assert.True(t, answer.Step.Resumed)
			}
			assert.Contains(t, f.begin(t, denied).Reason, "Make the call again")

			// The first pass does not lose its result to the second.
			again := f.complete(t, &began, lost.ClientCallID, `{"merged":true}`)
			assert.Equal(t, done.Output, again.Output)
			if tt.backBefore || tt.backAfterResult {
				assert.Equal(t, calls.ActionReplay, f.begin(t, lost).Action)
			}
			assert.Equal(t, calls.ActionExecute, f.begin(t, second.mergeCall(`{"pr":1}`)).Action, "a further call is new")
		})
	}
}

// The late error of a write in doubt is its outcome too: the pass that was denied gets it
// once, and its agent then decides with it.
func TestALateErrorAfterADenial(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	first := f.attach(t, "shim-1")
	lost := first.mergeCall(`{}`)
	began := f.begin(t, lost)
	first.die()
	second := f.attach(t, "shim-2")
	require.Equal(t, calls.ActionWait, f.begin(t, second.mergeCall(`{}`)).Action)

	f.attach(t, "shim-1")
	refused := "connection refused"
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, began.Step.Seq,
		&calls.Completion{ClientCallID: lost.ClientCallID, Error: &refused})
	require.NoError(t, err)
	c := second.mergeCall(`{}`)
	for range 2 {
		answer := f.begin(t, c)
		assert.Equal(t, calls.ActionDeny, answer.Action)
		assert.Equal(t, "This call did not run. This is the recorded error of an earlier equal call: "+refused, answer.Reason)
	}
	assert.Equal(t, calls.ActionExecute, f.begin(t, second.mergeCall(`{}`)).Action)
}

// A new pass gets every result that the dead passes left for a call, also when denials
// moved their numbers: the occurrence of a step is then not the number that the new pass
// counts.
func TestANewPassGetsResultsOfOtherOccurrences(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	first := f.attach(t, "shim-1")
	lost := first.mergeCall(`{}`)
	began := f.begin(t, lost)
	first.die()
	second := f.attach(t, "shim-2")
	for range 2 {
		require.Equal(t, calls.ActionWait, f.begin(t, second.mergeCall(`{}`)).Action)
	}
	f.complete(t, &began, lost.ClientCallID, `"first"`)
	require.Equal(t, calls.ActionReplay, f.begin(t, second.mergeCall(`{}`)).Action)
	c := second.mergeCall(`{}`)
	answer := f.begin(t, c)
	require.Equal(t, calls.ActionExecute, answer.Action)
	require.Equal(t, int64(4), *answer.Step.Occurrence)
	f.complete(t, &answer, c.ClientCallID, `"second"`)
	second.die()

	third := f.attach(t, "shim-3")
	for _, want := range []string{`"first"`, `"second"`} {
		c := third.mergeCall(`{}`)
		for range 2 {
			answer := f.begin(t, c)
			assert.Equal(t, calls.ActionReplay, answer.Action)
			assert.Equal(t, want, string(answer.Value))
		}
	}
	assert.Equal(t, calls.ActionExecute, f.begin(t, third.mergeCall(`{}`)).Action)
}

// A pass whose connection broke had the result of its own call. It does not get it as the
// result of its next one when the pass that took the step over dies.
func TestAPassDoesNotGetAStepTwice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	var up upstream
	first := f.attach(t, "shim-1")
	up.run(t, f, first.mergeCall(`{}`))
	first.die()
	second := f.attach(t, "shim-2")
	require.Equal(t, calls.ActionReplay, up.run(t, f, second.mergeCall(`{}`)).Action)
	f.attach(t, "shim-1")
	second.die()
	assert.Equal(t, calls.ActionExecute, up.run(t, f, first.mergeCall(`{}`)).Action)
}

// Both passes live, and one waits for the result of its write that a broken connection put
// in doubt: the other pass does not run the same write beside it.
func TestAWriteInDoubtOfALivePass(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	first := f.attach(t, "shim-1")
	c := first.mergeCall(`{}`)
	began := f.begin(t, c)
	first.die()
	f.attach(t, "shim-1")

	second := f.attach(t, "shim-2")
	for _, other := range []*calls.Call{second.mergeCall(`{}`), first.mergeCall(`{}`)} {
		answer := f.begin(t, other)
		assertInDoubt(t, &answer, began.Step.Seq)
	}
	f.complete(t, &began, c.ClientCallID, `"done"`)
	// Each denied pass gets the result once, also the one whose step it is: its agent saw
	// only the denial, or an error, when the result came from somebody else.
	for _, pass := range []*agent{first, second} {
		answer := f.begin(t, pass.mergeCall(`{}`))
		assert.Equal(t, calls.ActionReplay, answer.Action)
		assert.Equal(t, began.Step.Seq, answer.Step.Seq)
	}
	for _, pass := range []*agent{first, second} {
		assert.Equal(t, calls.ActionExecute, f.begin(t, pass.mergeCall(`{}`)).Action)
	}
}

// A call that its caller abandoned did not run, and does not count as an occurrence: the
// agent makes it again with the same number. Only the one that ran has a result for later
// passes, also when a caller counted both.
func TestAbandonedCalls(t *testing.T) {
	t.Parallel()
	for _, occurrence := range []int64{1, 2} {
		t.Run(fmt.Sprintf("the call after it has occurrence %d", occurrence), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			first := f.attach(t, "shim-1")
			f.abandon(t, first.mergeCall(`{}`))
			c := first.mergeCall(`{}`)
			c.Occurrence = occurrence
			ran := f.begin(t, c)
			require.Equal(t, calls.ActionExecute, ran.Action)
			f.complete(t, &ran, c.ClientCallID, `"done"`)
			first.die()

			second := f.attach(t, "shim-2")
			answer := f.begin(t, second.mergeCall(`{}`))
			assert.Equal(t, calls.ActionReplay, answer.Action)
			assert.Equal(t, ran.Step.Seq, answer.Step.Seq)
			assert.Equal(t, calls.ActionExecute, f.begin(t, second.mergeCall(`{}`)).Action)
		})
	}

	t.Run("its pass lives", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			f.abandon(t, f.attach(t, "shim-1").mergeCall(`{}`))
			start := time.Now()
			assert.Equal(t, calls.ActionExecute, f.begin(t, f.attach(t, "shim-2").mergeCall(`{}`)).Action)
			assert.Zero(t, time.Since(start), "no wait for a pass that did not make the call")
		})
	})

	t.Run("a pass was denied for it", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		first := f.attach(t, "shim-1")
		c := first.mergeCall(`{}`)
		f.begin(t, c)
		first.die()
		second := f.attach(t, "shim-2")
		denied := second.mergeCall(`{}`)
		require.Equal(t, calls.ActionWait, f.begin(t, denied).Action)
		_, err := calls.Abandon(context.Background(), f.engine, f.project, f.run.ID, 1, c.ClientCallID, nil)
		require.NoError(t, err)

		answer := f.begin(t, denied)
		assert.Equal(t, calls.ActionDeny, answer.Action)
		assert.Contains(t, answer.Reason, "did not run after all. "+calls.MakeAgain)
		again := second.mergeCall(`{}`)
		ran := f.begin(t, again)
		require.Equal(t, calls.ActionExecute, ran.Action)
		f.complete(t, &ran, again.ClientCallID, `"done"`)
		second.die()
		answer = f.begin(t, f.attach(t, "shim-3").mergeCall(`{}`))
		assert.Equal(t, calls.ActionReplay, answer.Action)
		assert.Equal(t, ran.Step.Seq, answer.Step.Seq)
	})
}

// A pass that abandoned its call did not run it. So it is not past what the passes before it
// left: when one of them dies late, the agent that makes the call again gets its outcome.
func TestAPassThatAbandonedItsCallGetsTheOutcomeOfAnother(t *testing.T) {
	t.Parallel()
	merge := func(a *agent) *calls.Call { return a.mergeCall(`{}`) }
	charge := func(a *agent) *calls.Call { return a.stepCall("charge", fmt.Sprintf(`{"at":"%s-%d"}`, a.id, a.calls)) }
	for _, tt := range []struct {
		name string
		call func(*agent) *calls.Call
		// ran is true for a pass that also ran the call, beside the one that it abandoned.
		ran, ranFirst bool
		want          calls.Action
	}{
		{name: "a write", call: merge, want: calls.ActionReplay},
		{name: "a step with other arguments", call: charge, want: calls.ActionReplay},
		{name: "a write that also ran before", call: merge, ran: true, ranFirst: true, want: calls.ActionExecute},
		{name: "a write that also ran after", call: merge, ran: true, want: calls.ActionExecute},
		{name: "a step that also ran", call: charge, ran: true, want: calls.ActionExecute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				var up upstream
				first, second := f.attach(t, "shim-1"), f.attach(t, "shim-2")
				up.run(t, f, tt.call(first))
				if tt.ranFirst {
					require.Equal(t, calls.ActionExecute, up.run(t, f, tt.call(second)).Action)
				}
				unused := tt.call(second)
				began := f.begin(t, unused)
				require.Equal(t, calls.ActionExecute, began.Action)
				if tt.ran && !tt.ranFirst {
					require.Equal(t, calls.ActionExecute, up.run(t, f, tt.call(second)).Action)
				}
				_, err := calls.Abandon(context.Background(), f.engine, f.project, f.run.ID, began.Step.Seq, unused.ClientCallID, nil)
				require.NoError(t, err)
				first.die()

				again := tt.call(second)
				again.Occurrence = unused.Occurrence // an abandoned call does not count
				assert.Equal(t, tt.want, up.run(t, f, again).Action)
				assert.Equal(t, calls.ActionExecute, up.run(t, f, tt.call(second)).Action, "each further call is wanted")
			})
		})
	}
}

// The step key holds 64 bits of the hash of the arguments. Calls with other arguments that
// share them are other calls.
func TestCallsWhoseStepKeysCollide(t *testing.T) {
	t.Parallel()
	for _, status := range []journal.StepStatus{journal.StepStatusCompleted, journal.StepStatusInDoubt} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			first := f.attach(t, "shim-1")
			c := first.mergeCall(`{"pr":1}`)
			began := f.begin(t, c)
			if status == journal.StepStatusCompleted {
				f.complete(t, &began, c.ClientCallID, `{}`)
			}
			first.die()
			require.Equal(t, status, f.detail(t).Steps[0].Status)
			f.exec(t, `UPDATE engine_steps SET args_hash = substr(args_hash, 1, 16) || printf('%048d', 0)`)

			answer := f.begin(t, f.attach(t, "shim-2").mergeCall(`{"pr":1}`))
			assert.Equal(t, calls.ActionExecute, answer.Action)
			assert.Equal(t, strings.TrimSuffix(began.Step.StepKey, "1")+"2", answer.Step.StepKey)
		})
	}
}

// An SDK step is its name and number, so a new pass that calls it with other arguments
// gets its recorded result, and the step shows that they differed.
func TestANamedStepWithOtherArguments(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	var up upstream
	first := f.attach(t, "sdk-1")
	up.run(t, f, first.stepCall("charge", `{"at":1}`))
	first.die()

	for i, tt := range []struct {
		args     string
		diverged bool
	}{{`{"at":2}`, true}, {`{"at":1}`, false}} {
		pass := f.attach(t, fmt.Sprintf("sdk-%d", i+2))
		c := pass.stepCall("charge", tt.args)
		for range 2 {
			answer := up.run(t, f, c)
			assert.Equal(t, calls.ActionReplay, answer.Action)
			assert.JSONEq(t, `{"call":1}`, string(answer.Value))
			assert.Equal(t, tt.diverged, answer.Step.Diverged)
			assert.JSONEq(t, `{"at":1}`, string(answer.Step.Input.Value), "the arguments that gave the result")
		}
		pass.die()
	}
	assert.Equal(t, 1, up.calls)
}

// A new pass can call steps with one name in another order, as a program does that starts
// them at the same time. Each call gets the outcome for its own arguments. A call whose
// outcome another one got does not run again: nothing else tells its caller that it ran.
func TestNamedStepsInAnotherOrder(t *testing.T) {
	t.Parallel()
	const refused = "refused" // the outcome of a user whose name starts with it
	for _, tt := range []struct {
		name          string
		first, second []string
		want          []string
	}{
		{"one is done", []string{"anna"}, []string{"bob", "anna", "anna"}, []string{"anna, diverged", "deny", "deny"}},
		{"both are done", []string{"anna", "bob"}, []string{"bob", "anna", "carol"}, []string{"bob", "anna", "execute"}},
		{"a new one in between", []string{"anna", "bob"}, []string{"bob", "carol", "anna"}, []string{"bob", "execute", "anna"}},
		{"one failed", []string{"anna", "refused-bob"}, []string{"refused-bob", "anna"}, []string{refused, "anna"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, shortGrace)
			sent := make(map[string]int)
			charge := func(pass *agent, user string) string {
				c := pass.stepCall("charge", fmt.Sprintf(`{"user":%q}`, user))
				answer := f.begin(t, c)
				again := f.begin(t, c)
				assert.Equal(t, []any{answer.Action, answer.Reason}, []any{again.Action, again.Reason}, "the begin, sent again")
				switch answer.Action {
				case calls.ActionExecute:
					sent[user]++
					done := &calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(fmt.Sprintf("%q", user))}
					if reason, failed := refused, strings.HasPrefix(user, refused); failed {
						done.Result, done.Error = nil, &reason
					}
					_, err := calls.Complete(ctx, f.engine, f.project, f.run.ID, answer.Step.Seq, done)
					require.NoError(t, err)
				case calls.ActionReplay:
					got := strings.Trim(string(answer.Value), `"`)
					if answer.Step.Diverged {
						got += ", diverged"
					}
					return got
				case calls.ActionDeny:
					if answer.Reason == refused {
						return refused
					}
					assert.Contains(t, answer.Reason, "does not run")
				case calls.ActionWait:
				}
				return string(answer.Action)
			}
			first := f.attach(t, "sdk-1")
			for _, user := range tt.first {
				require.Equal(t, "execute", charge(first, user))
			}
			first.die()
			second := f.attach(t, "sdk-2")
			got := make([]string, 0, len(tt.second))
			for _, user := range tt.second {
				got = append(got, charge(second, user))
			}
			assert.Equal(t, tt.want, got)
			second.die()

			// In the first order again, every step has its own outcome, or runs now.
			third := f.attach(t, "sdk-3")
			for _, user := range tt.first {
				assert.Contains(t, []string{user, refused}, charge(third, user))
			}
			for _, user := range tt.second {
				if sent[user] == 0 {
					assert.Equal(t, "execute", charge(third, user))
				}
				assert.Equal(t, 1, sent[user], user)
			}
		})
	}
}

// A live pass that got the outcome of a step for a call with other arguments does not keep
// it from the call that ran.
func TestANamedStepWhoseOutcomeALivePassGot(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	var up upstream
	first := f.attach(t, "sdk-1")
	up.run(t, f, first.stepCall("charge", `{"user":"anna"}`))
	first.die()
	require.True(t, up.run(t, f, f.attach(t, "sdk-2").stepCall("charge", `{"user":"bob"}`)).Step.Diverged)

	answer := up.run(t, f, f.attach(t, "sdk-3").stepCall("charge", `{"user":"anna"}`))
	assert.Equal(t, calls.ActionReplay, answer.Action)
	assert.False(t, answer.Step.Diverged)
	assert.Equal(t, 1, up.calls)
}

// A named read that runs again runs with the arguments of the call that runs it, and the
// journal and the span show those.
func TestANamedReadRunsAgainWithItsNewArguments(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	read, write := journal.StepEffectRead, journal.StepEffectWrite
	first := f.attach(t, "sdk-1")
	c := first.stepCall("fetch", `{"at":1}`)
	c.EffectHint = &read
	began := f.begin(t, c)
	first.die()

	second := f.attach(t, "sdk-2")
	c = second.stepCall("fetch", `{"at":2}`)
	c.EffectHint = &write
	for range 2 {
		answer := f.begin(t, c)
		assert.Equal(t, calls.ActionExecute, answer.Action)
		assert.JSONEq(t, `{"at":2}`, string(answer.Value))
		assert.Equal(t, began.Step.Seq, answer.Step.Seq)
		assert.True(t, answer.Step.Diverged)
	}
	span, err := f.db.GetSpanPayload(context.Background(), store.BoundScope(f.project), f.run.TraceID, f.spans(t)[0].ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"at":2}`, string(span.Input))
	assert.Contains(t, string(span.Metadata), `"effect":"write"`)

	// The new pass said that the step writes, so it is in doubt when that pass dies.
	second.die()
	assert.Equal(t, calls.ActionWait, f.begin(t, f.attach(t, "sdk-3").stepCall("fetch", `{"at":2}`)).Action)
}

// A read of an SDK step that ended gives its result only to an equal read: one with other arguments
// runs, and the journal gets its result (#803). A write with a name gets the recorded result.
func TestANamedReadWithOtherArgumentsRuns(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	var up upstream
	read := journal.StepEffectRead
	fetch := func(pass *agent, args string) calls.Answer {
		c := pass.stepCall("fetch", args)
		c.EffectHint = &read
		return up.run(t, f, c)
	}
	first := f.attach(t, "sdk-1")
	fetch(first, `{"at":1}`)
	fetch(first, `{"at":2}`)
	first.die()

	second := f.attach(t, "sdk-2")
	other := fetch(second, `{"at":3}`)
	assert.Equal(t, calls.ActionExecute, other.Action)
	assert.Equal(t, int64(3), other.Step.Seq, "a step of its own")
	assert.Equal(t, calls.ActionReplay, fetch(second, `{"at":2}`).Action)
	assert.Equal(t, calls.ActionReplay, fetch(second, `{"at":1}`).Action)
	second.die()

	third := f.attach(t, "sdk-3")
	again := fetch(third, `{"at":3}`)
	assert.Equal(t, calls.ActionReplay, again.Action)
	assert.JSONEq(t, `{"call":3}`, string(again.Value))
	assert.False(t, again.Step.Diverged)
	assert.Equal(t, 3, up.calls)
}

// The step that a live pass ran again with its own arguments is its own: an equal call of
// another pass runs too.
func TestALivePassKeepsAStepThatItRanAgain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		read, write := journal.StepEffectRead, journal.StepEffectWrite
		var up upstream
		first := f.attach(t, "sdk-1")
		c := first.stepCall("sync", `{"at":1}`)
		c.EffectHint = &read
		f.begin(t, c)
		first.die()
		for _, id := range []string{"sdk-2", "sdk-3"} {
			c := f.attach(t, id).stepCall("sync", `{"at":2}`)
			c.EffectHint = &write
			assert.Equal(t, calls.ActionExecute, up.run(t, f, c).Action)
		}
	})
}

// A read that the new pass calls a write does not run again beside an equal write in doubt.
func TestAReadDoesNotRunAgainAsAWriteInDoubt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	first := f.attach(t, "sdk-1")
	f.begin(t, first.stepCall("sync", `{}`))
	c := first.stepCall("sync", `{}`)
	read := journal.StepEffectRead
	c.EffectHint = &read
	f.begin(t, c)
	first.die()

	second := f.attach(t, "sdk-2")
	for range 2 {
		answer := f.begin(t, second.stepCall("sync", `{}`))
		assertInDoubt(t, &answer, 1)
	}
}

// After a pass was denied for a step name, it counted one call more than the earlier pass,
// so the number of a call says nothing: the pass gets recorded outcomes for equal arguments
// only, and no other write with the name runs in it. The next pass counts from 1 again.
func TestANamedWriteAfterADenial(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	first := f.attach(t, "sdk-1")
	lost := first.stepCall("charge", `{"user":1}`)
	began := f.begin(t, lost)
	other := first.stepCall("charge", `{"user":2,"at":1}`)
	answer := f.begin(t, other)
	f.complete(t, &answer, other.ClientCallID, `"charged 2"`)
	first.die()

	second := f.attach(t, "sdk-2")
	user1, user2 := `{"user":1}`, `{"user":2,"at":2}`
	for _, args := range []string{user1, user1, user2} {
		answer := f.begin(t, second.stepCall("charge", args))
		assertInDoubt(t, &answer, began.Step.Seq)
	}
	f.complete(t, &began, lost.ClientCallID, `"charged 1"`)
	for _, tt := range []struct {
		args string
		want calls.Action
	}{{user2, calls.ActionDeny}, {user1, calls.ActionReplay}, {user2, calls.ActionDeny}} {
		c := second.stepCall("charge", tt.args)
		for range 2 {
			answer := f.begin(t, c)
			assert.Equal(t, tt.want, answer.Action)
			if tt.want == calls.ActionReplay {
				assert.Equal(t, `"charged 1"`, string(answer.Value))
			} else {
				assert.Contains(t, answer.Reason, "no longer be told apart")
			}
		}
	}
	second.die()

	third := f.attach(t, "sdk-3")
	for _, tt := range []struct{ args, want string }{{user1, `"charged 1"`}, {user2, `"charged 2"`}} {
		answer := f.begin(t, third.stepCall("charge", tt.args))
		assert.Equal(t, calls.ActionReplay, answer.Action)
		assert.Equal(t, tt.want, string(answer.Value))
	}
	assert.Equal(t, calls.ActionExecute, f.begin(t, third.stepCall("charge", `{"user":3}`)).Action)
}

// The server runs a call only for an executor that is attached in the transaction that
// writes the step: the marking of its steps runs once, when the attachment ends, so a
// step that begins to run after it would run forever (#455).
func TestAnExecutorThatDiesWhileItsCallWaits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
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
					want = time.Second + leaveWait
				}
				assert.Equal(t, want, time.Since(start))
			})
		})
	}
}

// During the start grace, a write of the old pass still runs for all that the journal knows.
// An equal write of the new pass waits until it is in doubt or its pass is back, whatever
// occurrence the passes counted.
func TestAnEqualWriteDuringTheStartGrace(t *testing.T) {
	t.Parallel()
	for _, comesBack := range []bool{false, true} {
		t.Run(fmt.Sprintf("the old pass comes back %v", comesBack), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				const grace = 3 * time.Second
				f := newFixture(t, grace)
				running := f.attach(t, "shim-1").mergeCall(`{}`)
				running.Occurrence = 2
				require.Equal(t, calls.ActionExecute, f.begin(t, running).Action)

				f.engine.Close()
				f.engine = supervisor.New(f.db, grace)
				defer f.engine.Close()
				second := f.attach(t, "shim-2")
				want := calls.ActionWait
				var wg sync.WaitGroup
				defer wg.Wait()
				if comesBack {
					want = calls.ActionExecute
					wg.Go(func() {
						time.Sleep(time.Second)
						f.attach(t, "shim-1")
					})
				}
				assert.Equal(t, want, f.begin(t, second.mergeCall(`{}`)).Action)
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

// A read whose agent is gone when its run ends, or goes later, ends too: no pass runs it again.
// While the run is open, or the agent lives, it stays open.
func TestTheEndOfARunEndsItsLostReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tt := range []struct {
		name string
		// The order of the end of the agent, of the run, and of a restart of the server.
		agentFirst, restart bool
	}{{name: "the agent first", agentFirst: true}, {name: "the run first"}, {name: "the server restarts", restart: true}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			agent, other := f.attach(t, "agent"), f.attach(t, "other")
			f.begin(t, agent.readCall(`{}`))
			c := other.readCall(`{"other":1}`)
			live := f.begin(t, c)
			end := func() {
				_, err := calls.EndRun(ctx, f.engine, f.project, f.run.ID, &calls.RunEnd{Status: journal.RunStatusCompleted})
				require.NoError(t, err)
			}
			if tt.agentFirst {
				agent.die()
				assert.Equal(t, journal.StepStatusRunning, f.detail(t).Steps[0].Status, "a new pass can run it")
				end()
			} else {
				end()
				assert.Equal(t, journal.StepStatusRunning, f.detail(t).Steps[0].Status, "its result can come")
				if tt.restart {
					f.engine.Close()
					f.engine = supervisor.New(f.db, shortGrace)
					t.Cleanup(f.engine.Close)
					detach, err := f.engine.Attach(ctx, "other")
					require.NoError(t, err)
					t.Cleanup(detach)
				} else {
					agent.die()
				}
			}
			require.Eventually(t, func() bool { return f.detail(t).Steps[0].Status == journal.StepStatusFailed }, 5*time.Second, 5*time.Millisecond)
			step := f.detail(t).Steps[0]
			assert.Equal(t, "The agent ended before it had the answer of this call.", *step.Error)
			assert.NotNil(t, step.EndedAt)
			span := f.spans(t)[0]
			assert.Equal(t, "failed", span.Status)
			assert.NotNil(t, span.EndTime)
			assert.Equal(t, journal.StepStatusCompleted, f.complete(t, &live, c.ClientCallID, `{}`).Status, "the read of the live agent")
			assert.Equal(t, "completed", f.trace(t).Status)
		})
	}
}

// The run ends while the end of the agent waits for the write connection, or right after it: then
// the marking of the agent's steps still sees an open run.
func TestTheEndOfARunAtTheEndOfItsAgent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	agent := f.attach(t, "agent")
	f.begin(t, agent.readCall(`{}`))

	held, release := make(chan struct{}), make(chan struct{})
	var writes sync.WaitGroup
	writes.Go(func() {
		assert.NoError(t, f.engine.WithTx(ctx, func(context.Context, *journal.Tx) error {
			close(held)
			<-release
			return nil
		}))
	})
	<-held
	writes.Go(agent.die)
	require.Eventually(t, func() bool { return f.engine.Liveness("agent") != supervisor.LivenessLive }, 5*time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond) // the marking waits for the connection now
	writes.Go(func() {
		_, err := calls.EndRun(ctx, f.engine, f.project, f.run.ID, &calls.RunEnd{Status: journal.RunStatusFailed})
		assert.NoError(t, err)
	})
	time.Sleep(20 * time.Millisecond)
	close(release)
	writes.Wait()
	assert.Equal(t, journal.StepStatusFailed, f.detail(t).Steps[0].Status)
}

// The delete of a project removes the spans of a run before the run, and can stop in between.
// A read without its span does not keep the writes of the gone agents from being marked.
func TestALostReadWithoutItsSpan(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	agent := f.attach(t, "agent")
	read := f.begin(t, agent.readCall(`{}`))
	_, err := calls.EndRun(context.Background(), f.engine, f.project, f.run.ID, &calls.RunEnd{Status: journal.RunStatusFailed})
	require.NoError(t, err)
	f.exec(t, fmt.Sprintf(`DELETE FROM spans WHERE span_id = '%s'`, read.Step.SpanID))
	ended := f.run
	f.run, err = calls.CreateRun(context.Background(), f.engine, f.newRun(), nil)
	require.NoError(t, err)
	f.begin(t, agent.mergeCall(`{}`))

	died := make(chan struct{})
	go func() { agent.die(); close(died) }()
	select {
	case <-died:
	case <-time.After(5 * time.Second):
		t.Fatal("the engine does not mark the steps of the agent")
	}
	assert.Equal(t, journal.StepStatusInDoubt, f.detail(t).Steps[0].Status)
	f.run = ended
	assert.Equal(t, journal.StepStatusFailed, f.detail(t).Steps[0].Status)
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
