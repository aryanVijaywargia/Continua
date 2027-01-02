package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/proc"
	"github.com/aryanvijaywargia/continua/internal/ingest"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// callsFixture is a server with engine v2, whose executor shim-1 is attached.
type callsFixture struct {
	server *Server
	router http.Handler
	path   string
}

func newCallsFixture(t *testing.T) *callsFixture { return newCallsFixtureWithGrace(t, time.Hour) }

func newCallsFixtureWithGrace(t *testing.T, grace time.Duration) *callsFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "continua.db")
	server, router := newEngineServerWithGrace(t, path, grace)
	server.ingestService = ingest.NewService(server.store, ingest.NewProcessor(server.store))
	f := &callsFixture{server: server, router: router, path: path}
	postOK[Executor](t, f, "/v1/executors", `{"executor_id":"shim-1","kind":"shim","cwd":"/work","pid_chain":[],"server":"github"}`)
	detach, err := server.engine.Attach(context.Background(), "shim-1")
	require.NoError(t, err)
	t.Cleanup(detach)
	return f
}

func postOK[T any](t *testing.T, f *callsFixture, path, body string) T {
	t.Helper()
	rec := call(f.router, http.MethodPost, path, body)
	require.Equal(t, http.StatusOK, rec.Code, "%s: %.500s", path, rec.Body.String())
	return decodeJSONBody[T](t, rec)
}

func getOK[T any](t *testing.T, f *callsFixture, path string) T {
	t.Helper()
	rec := call(f.router, http.MethodGet, path, "")
	require.Equal(t, http.StatusOK, rec.Code, "%s: %.500s", path, rec.Body.String())
	return decodeJSONBody[T](t, rec)
}

// beginBody is a begin of the write tool github/merge by shim-1.
func beginBody(clientCallID, args string) string {
	return fmt.Sprintf(`{"client_call_id":%q,"executor_id":"shim-1","pass_id":"p1","occurrence":1,"kind":"mcp",
		"server":"github","tool":"merge","args":%s}`, clientCallID, args)
}

// A run, its call and its end, as a caller and the trace UI see them.
func TestRunsAndCalls(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"release agent","run_key":"r1","capture_group":"pid:7",
		"launch":{"argv":["claude","-p"],"cwd":"/work"},"process":{"pid":7,"start_time":1700000000000}}`)
	assert.Equal(t, RunStatusOpen, run.Status)
	assert.Equal(t, RunModeLive, run.Mode)
	assert.Equal(t, RunLaunch{Argv: []string{"claude", "-p"}, Cwd: "/work"}, *run.Launch)
	assert.Equal(t, run, postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"release agent","run_key":"r1"}`))

	runPath := "/v1/runs/" + run.Id.String()
	begun := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{"pr":9007199254740993}`))
	assert.Equal(t, CallActionExecute, begun.Action)
	assert.Equal(t, run.Id.String()+":"+begun.StepKey, *begun.IdempotencyKey)
	raw := call(f.router, http.MethodPost, runPath+"/calls:begin", beginBody("c1", `{"pr":9007199254740993}`))
	assert.Contains(t, raw.Body.String(), `"effective_args":{"pr":9007199254740993}`)

	// Over the inline limit, so the journal stores it by hash.
	result := `{"text":"` + strings.Repeat("<m>", 10<<10) + `"}`
	step := postOK[RunStep](t, f, runPath+"/calls/1:complete", `{"client_call_id":"c1","result":`+result+`,"is_error":true}`)
	assert.Equal(t, StepStatusCompleted, step.Status)
	assert.True(t, step.IsError)
	rec := call(f.router, http.MethodGet, "/v1/payloads/"+*step.Output.Sha256, "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, result, rec.Body.String())
	replayed := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{"pr":9007199254740993}`))
	assert.Equal(t, CallActionReplay, replayed.Action)
	assert.Equal(t, StepRef{RunId: run.Id, Seq: 1}, *replayed.Source)
	assert.True(t, *replayed.IsError)
	assert.False(t, *replayed.Resumed)

	finished := postOK[Run](t, f, runPath+"/finish", `{"status":"completed","output":{"id":9007199254740993}}`)
	assert.Equal(t, RunStatusCompleted, finished.Status)
	rec = call(f.router, http.MethodGet, runPath, "")
	assert.Contains(t, rec.Body.String(), `"value":{"id":9007199254740993}`)
	detail := decodeJSONBody[RunDetail](t, rec)
	require.Len(t, detail.Steps, 1)
	assert.Equal(t, step, detail.Steps[0])
	assert.Empty(t, detail.Gates)

	list := getOK[RunList](t, f, "/v1/runs?status=completed&origin=gateway&name=release%20agent")
	assert.Equal(t, 1, list.Total)
	finished.StepCounts = &RunStepCounts{Total: 1, Failed: 1}
	assert.Equal(t, []Run{finished}, list.Runs)
	assert.Zero(t, getOK[RunList](t, f, "/v1/runs?status=failed").Total)

	trace := getOK[TraceDetail](t, f, "/api/traces/"+run.TraceId.String())
	assert.Equal(t, "release agent", trace.Name)
	assert.Equal(t, TraceDetailStatus("COMPLETED"), trace.Status)
	assert.Equal(t, run.Id, *trace.RunId)
	assert.Equal(t, 1, *trace.ErrorCount)
	spans := getOK[SpanList](t, f, "/api/traces/"+run.TraceId.String()+"/spans").Spans
	require.Len(t, spans, 1)
	assert.Equal(t, "github/merge", spans[0].Name)
	assert.Equal(t, SpanKind("TOOL"), spans[0].Kind)
	assert.Equal(t, SpanStatus("FAILED"), spans[0].Status)
	assert.Equal(t, begun.SpanId, spans[0].SpanId)
	assert.NotNil(t, spans[0].EndedAt)

	cancelled := postOK[Run](t, f, "/v1/runs", `{"origin":"sdk","name":"other"}`)
	cancelled = postOK[Run](t, f, "/v1/runs/"+cancelled.Id.String()+"/cancel", ``)
	assert.Equal(t, RunStatusCancelled, cancelled.Status)
}

// A trace runs until the end of its run. While it does, it says that its run waits for a decision or has
// no agent (#910).
func TestARunningTraceHasTheStatusOfItsRun(t *testing.T) {
	t.Parallel()
	f := newCallsFixtureWithGrace(t, time.Millisecond)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	check := func(want *RunStatus) {
		t.Helper()
		assert.Equal(t, want, getOK[TraceDetail](t, f, "/api/traces/"+run.TraceId.String()).RunStatus)
		traces := getOK[TraceList](t, f, "/api/traces").Traces
		require.Len(t, traces, 1)
		assert.Equal(t, want, traces[0].RunStatus)
	}
	open, inactive := RunStatusOpen, RunStatusInactive
	postOK[CallBeginResponse](t, f, "/v1/runs/"+run.Id.String()+"/calls:begin", beginBody("c1", `{"pr":1}`))
	check(&open)
	postOK[RunStep](t, f, "/v1/runs/"+run.Id.String()+"/calls/1:complete", `{"client_call_id":"c1","result":1}`)
	require.Eventually(t, func() bool {
		return getOK[RunList](t, f, "/v1/runs?status=inactive").Total == 1
	}, 10*time.Second, 10*time.Millisecond, "shim-1 is not bound to the run")
	check(&inactive)
	postOK[Run](t, f, "/v1/runs/"+run.Id.String()+"/finish", `{"status":"completed"}`)
	check(nil)
}

// An agent whose session ended before the answer gets the result with its next equal call, and
// hears that this one did not run (#584).
func TestAnUndeliveredResult(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"release agent"}`)
	runPath := "/v1/runs/" + run.Id.String()
	postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{}`))
	for _, undelivered := range []string{"false", "true"} {
		postOK[RunStep](t, f, runPath+"/calls/1:complete", `{"client_call_id":"c1","result":"merged","undelivered":`+undelivered+`}`)
	}
	answer := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c2", `{}`))
	assert.Equal(t, CallActionReplay, answer.Action)
	assert.Equal(t, "merged", answer.Result)
	require.NotNil(t, answer.Reason)
	assert.Contains(t, *answer.Reason, "did not run")
	answer = postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c3", `{}`))
	assert.Equal(t, CallActionExecute, answer.Action)
	assert.Nil(t, answer.Reason)
}

// An agent that also exports its own trace can send a span with the id of a step's span,
// and an end of the trace while the run goes on. The journal's span and the status of the
// run's trace stay as they are (#455).
func TestIngestDoesNotChangeAJournalSpan(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	const external = "4bf92f3577b34da6a3ce929d0e0e4736"
	run := postOK[Run](t, f, "/v1/runs",
		`{"origin":"sdk","name":"agent","trace_context":{"traceparent":"00-`+external+`-00f067aa0ba902b7-01"}}`)
	runPath, tracePath := "/v1/runs/"+run.Id.String(), "/api/traces/"+run.TraceId.String()
	begun := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{"pr":1}`))
	journalSpan := func() Span {
		for _, span := range getOK[SpanList](t, f, tracePath+"/spans").Spans {
			if span.SpanId == begun.SpanId {
				return span
			}
		}
		t.Fatal("the trace has no span of the step")
		return Span{}
	}
	ingestAll := func(batchKey string) {
		t.Helper()
		postOK[IngestResponse](t, f, "/v1/ingest", fmt.Sprintf(`{"batch_key":%q,
			"traces":[{"trace_id":%q,"name":"from the agent","status":"completed"}],
			"spans":[
				{"trace_id":%[2]q,"span_id":%[3]q,"name":"mine","type":"llm","status":"failed","status_message":"broken",
				 "start_time":"2026-01-01T00:00:00Z","end_time":"2026-01-01T00:00:01Z",
				 "input":{"theirs":1},"output":{"theirs":2},"prompt_tokens":60,"completion_tokens":40,"total_tokens":100,"total_cost":5,"metadata":{"theirs":3}},
				{"trace_id":%[2]q,"span_id":"00f067aa0ba902b7","name":"agent turn","status":"completed",
				 "start_time":"2026-01-01T00:00:00Z","end_time":"2026-01-01T00:00:01Z"}]}`,
			batchKey, external, begun.SpanId))
	}
	payload := func() string {
		return call(f.router, http.MethodGet, tracePath+"/spans/"+journalSpan().Id.String()+"/payload", "").Body.String()
	}

	open, openPayload := journalSpan(), payload()
	ingestAll("b1")
	assert.Equal(t, open, journalSpan())
	assert.Equal(t, openPayload, payload())
	trace := getOK[TraceDetail](t, f, tracePath)
	assert.Equal(t, TraceDetailStatus("RUNNING"), trace.Status)
	assert.Equal(t, "from the agent", trace.Name)
	assert.Zero(t, *trace.ErrorCount)
	assert.Len(t, getOK[SpanList](t, f, tracePath+"/spans").Spans, 2, "the agent's own span is stored")

	postOK[RunStep](t, f, runPath+"/calls/1:complete", `{"client_call_id":"c1","result":{"merged":true}}`)
	postOK[Run](t, f, runPath+"/finish", `{"status":"failed","error":"exit status 1"}`)
	closed, closedPayload := journalSpan(), payload()
	assert.Contains(t, closedPayload, "merged")
	ingestAll("b2")
	assert.Equal(t, closed, journalSpan())
	assert.Equal(t, closedPayload, payload())
	assert.Equal(t, TraceDetailStatus("FAILED"), getOK[TraceDetail](t, f, tracePath).Status)
}

// The first two runs of a home arrive at the same moment, and the engine tables are
// created once (#455).
func TestFirstRunsAtTheSameMoment(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "continua.db")
	_, router := newEngineServer(t, path)
	recs := make([]*httptest.ResponseRecorder, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range recs {
		wg.Go(func() {
			<-start
			recs[i] = call(router, http.MethodPost, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
		})
	}
	close(start)
	wg.Wait()
	for _, rec := range recs {
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	assert.Equal(t, 2, decodeJSONBody[RunList](t, call(router, http.MethodGet, "/v1/runs", "")).Total)
	versions, err := sqlite.SchemaVersions(context.Background(), path)
	require.NoError(t, err)
	assert.Contains(t, versions, "engine")
}

// Reads on a home without runs answer, and create no engine table.
func TestRunReadsOnAFreshHome(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "continua.db")
	_, router := newEngineServer(t, path)
	rec := call(router, http.MethodGet, "/v1/runs", "")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"runs":[],"total":0}`, rec.Body.String())
	assert.Equal(t, http.StatusNotFound, call(router, http.MethodGet, "/v1/runs/"+uuid.NewString(), "").Code)
	assert.Equal(t, http.StatusNotFound, call(router, http.MethodGet, "/v1/payloads/"+strings.Repeat("ab", 32), "").Code)
	versions, err := sqlite.SchemaVersions(context.Background(), path)
	require.NoError(t, err)
	assert.NotContains(t, versions, "engine")
}

// An MCP server says itself that its tool only reads. That counts when the policy trusts the
// server, and else the call is a write. The hint of an SDK counts.
func TestEffectHints(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy",
		`{"base_version": 0, "doc": {"servers": {"trusted": {"trust_annotations": true}}}}`).Code)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"sdk","name":"agent"}`)
	for i, tt := range []struct {
		kind   CallKind
		server string
		want   StepEffect
	}{
		{CallKindMcp, "s", StepEffectWrite},
		{CallKindMcp, "trusted", StepEffectRead},
		{CallKindTool, "sdk", StepEffectRead},
	} {
		answer := postOK[CallBeginResponse](t, f, "/v1/runs/"+run.Id.String()+"/calls:begin", fmt.Sprintf(`{"client_call_id":"c%d",
			"executor_id":"shim-1","pass_id":"p1","occurrence":1,"kind":%q,"server":%q,"tool":"t","args":{},"effect_hint":"read"}`,
			i, tt.kind, tt.server))
		assert.Equal(t, tt.want, answer.Effect, "%s %s", tt.kind, tt.server)
		assert.Equal(t, tt.want, getOK[RunStep](t, f, fmt.Sprintf("/v1/runs/%s/steps/%d", run.Id, answer.Seq)).Effect)
	}
}

// A policy denies a call or asks for an approval of it. The step has the version and the rule.
func TestVerdictsOnTheWire(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": {"servers": {"github": {
		"tools": [{"match": "*", "verdict": "deny", "when": {"path": "$.pr", "op": "==", "value": 1}},
			{"match": "*", "verdict": "require_approval", "gate_timeout": "1h"}]}}}}`).Code)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	begin := func(id, args string) (CallBeginResponse, RunStep) {
		answer := postOK[CallBeginResponse](t, f, "/v1/runs/"+run.Id.String()+"/calls:begin", beginBody(id, args))
		return answer, getOK[RunStep](t, f, fmt.Sprintf("/v1/runs/%s/steps/%d", run.Id, answer.Seq))
	}

	denied, step := begin("c1", `{"pr":1}`)
	assert.Equal(t, CallActionDeny, denied.Action)
	assert.Contains(t, *denied.Reason, "the policy in Continua denies it (servers.github.tools[0], version 1)")
	assert.Equal(t, StepStatusFailed, step.Status)
	assert.Equal(t, int64(1), *step.PolicyVersion)
	assert.Equal(t, "servers.github.tools[0]", *step.PolicyRule)

	held, step := begin("c2", `{"pr":2}`)
	assert.Equal(t, CallActionWait, held.Action)
	assert.Equal(t, GateKindApproval, held.Gate.Kind)
	assert.Equal(t, GateTimeoutActionDeny, held.Gate.OnTimeout)
	assert.Equal(t, time.Hour, held.Gate.ExpiresAt.Sub(held.Gate.RequestedAt))
	assert.Equal(t, StepStatusAwaitingGate, step.Status)
	assert.Equal(t, "servers.github.tools[1]", *step.PolicyRule)
}

// resolveCall finds the run of the executor, and opens it for the first call.
func TestResolveCall(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	first := postOK[CallBeginResponse](t, f, "/v1/calls:resolve", beginBody("c1", `{}`))
	assert.Equal(t, CallActionExecute, first.Action)
	second := postOK[CallBeginResponse](t, f, "/v1/calls:resolve", beginBody("c2", `{"pr":2}`))
	assert.Equal(t, first.RunId, second.RunId)
	assert.Equal(t, int64(2), second.Seq)
	run := getOK[RunDetail](t, f, "/v1/runs/"+first.RunId.String())
	assert.Equal(t, "github", run.Name)
	assert.Equal(t, first.RunId, *getOK[Executor](t, f, "/v1/executors/shim-1").RunId)

	named := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"named"}`)
	body := strings.TrimSuffix(beginBody("c3", `{}`), "}") +
		`,"trace_context":{"traceparent":"","baggage":"continua.run=` + named.Id.String() + `"}}`
	assert.Equal(t, named.Id, postOK[CallBeginResponse](t, f, "/v1/calls:resolve", body).RunId)
}

// A call that its caller counted for another run makes no step, and the answer names the run.
func TestResolveCallOfAnotherRun(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	first := postOK[CallBeginResponse](t, f, "/v1/calls:resolve", beginBody("c1", `{}`))
	postOK[Run](t, f, "/v1/runs/"+first.RunId.String()+"/cancel", "")
	counted := func(run uuid.UUID) string {
		return strings.TrimSuffix(beginBody("c2", `{}`), "}") + `,"occurrence_run_id":"` + run.String() + `"}`
	}
	rec := call(f.router, http.MethodPost, "/v1/calls:resolve", counted(first.RunId))
	require.Equal(t, http.StatusConflict, rec.Code)
	changed := decodeJSONBody[EngineConflictError](t, rec)
	assert.Equal(t, "run_changed", changed.Code)
	assert.NotEqual(t, first.RunId, *changed.RunId)
	assert.Empty(t, getOK[RunDetail](t, f, "/v1/runs/"+changed.RunId.String()).Steps)

	begun := postOK[CallBeginResponse](t, f, "/v1/calls:resolve", counted(*changed.RunId))
	assert.Equal(t, *changed.RunId, begun.RunId)
	assert.Equal(t, int64(1), begun.Seq)
}

// A call that its caller keyed by other arguments than its run makes no step, and the answer has the
// ones that the run ignores. A caller that says none of its own is refused (#753).
func TestABeginWithTheIgnoredArgumentsOfItsRun(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy", `{"base_version":0,"doc":{"servers":{"github":{
		"tools": [{"match": "*", "ignore_args": ["$.request_id", "$[\"a b\"]"]}]}}}}`).Code)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	begin := func(id, args, ignored string) *httptest.ResponseRecorder {
		return call(f.router, http.MethodPost, "/v1/runs/"+run.Id.String()+"/calls:begin", strings.TrimSuffix(beginBody(id, args), "}")+ignored+"}")
	}
	rec := begin("c1", `{"request_id":"a"}`, `,"ignore_args":[]`)
	require.Equal(t, http.StatusConflict, rec.Code)
	changed := decodeJSONBody[EngineConflictError](t, rec)
	assert.Equal(t, "run_changed", changed.Code)
	assert.Equal(t, run.Id, *changed.RunId)
	require.NotNil(t, changed.IgnoreArgs)
	assert.Empty(t, getOK[RunDetail](t, f, "/v1/runs/"+run.Id.String()).Steps)

	paths, err := json.Marshal(*changed.IgnoreArgs)
	require.NoError(t, err)
	rec = begin("c1", `{"request_id":"a"}`, `,"ignore_args":`+string(paths))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = begin("c2", `{"request_id":"b"}`, "")
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "ignore_args_required", decodeJSONBody[Error](t, rec).Code)
	rec = begin("c2", `{"request_id":"b"}`, `,"ignore_args":["request_id"]`)
	assert.Equal(t, http.StatusConflict, rec.Code, "a path that is none is not the one of the run")
}

// The processes of a client say which run it is in only when they are on this machine: a
// process of another one can have the same pid and start time.
func TestProcessesOfAnotherMachine(t *testing.T) {
	t.Parallel()
	const (
		local     = "127.0.0.1:52100"
		remote    = "192.0.2.1:52100"
		process   = `{"pid":41,"start_time":1700000000000}`
		createRun = `{"origin":"gateway","name":"agent","process":` + process + `}`
		register  = `{"executor_id":"shim-2","kind":"shim","cwd":"/work","pid_chain":[` + process + `]}`
	)
	for _, tt := range []struct {
		name            string
		creator, client string
		forwarded       bool
		bound           bool
	}{
		{name: "both here", creator: local, client: local, bound: true},
		{name: "the run elsewhere", creator: remote, client: local},
		{name: "the client elsewhere", creator: local, client: remote},
		{name: "a proxy", creator: local, client: local, forwarded: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newCallsFixture(t)
			send := func(from, path, body string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.RemoteAddr = from
				if tt.forwarded {
					req.Header.Set("X-Forwarded-For", "127.0.0.1")
				}
				rec := httptest.NewRecorder()
				f.router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				return rec
			}
			run := decodeJSONBody[Run](t, send(tt.creator, "/v1/runs", createRun))
			executor := decodeJSONBody[Executor](t, send(tt.client, "/v1/executors", register))
			if tt.bound {
				assert.Equal(t, &run.Id, executor.RunId)
				return
			}
			assert.Nil(t, executor.RunId)
		})
	}
}

func TestCallsThatAreRefused(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	runPath := "/v1/runs/" + run.Id.String()
	postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{}`))
	ended := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"ended"}`)
	endedPath := "/v1/runs/" + ended.Id.String()
	postOK[Run](t, f, endedPath+"/cancel", "")
	large := `"` + strings.Repeat("x", journal.MaxPayloadBytes) + `"`
	deep := nestedArrays(maxPayloadLevels + 1)

	for _, tt := range []struct {
		name, path, body string
		status           int
		code             string
	}{
		{"run without a name", "/v1/runs", `{"origin":"gateway"}`, http.StatusBadRequest, "invalid_request"},
		{"run with an empty key", "/v1/runs", `{"origin":"gateway","name":"a","run_key":""}`, http.StatusBadRequest, "invalid_request"},
		{"run of an unknown origin", "/v1/runs", `{"origin":"web","name":"a"}`, http.StatusBadRequest, "invalid_request"},
		{"finish as cancelled", runPath + "/finish", `{"status":"cancelled"}`, http.StatusBadRequest, "invalid_request"},
		{"finish of a cancelled run", endedPath + "/finish", `{"status":"completed"}`, http.StatusConflict, "run_ended"},
		{"call on a run that ended", endedPath + "/calls:begin", beginBody("c1", `{}`), http.StatusConflict, "run_ended"},
		{"call on no run", "/v1/runs/" + uuid.NewString() + "/calls:begin", beginBody("c1", `{}`), http.StatusNotFound, "not_found"},
		{"call without arguments", runPath + "/calls:begin", strings.Replace(beginBody("c2", `{}`), `"args"`, `"arg"`, 1), http.StatusBadRequest, "invalid_request"},
		{"call of an unknown kind", runPath + "/calls:begin", strings.Replace(beginBody("c2", `{}`), `"mcp"`, `"undo"`, 1), http.StatusBadRequest, "invalid_request"},
		{"call id of another call", runPath + "/calls:begin", beginBody("c1", `{"pr":2}`), http.StatusConflict, "client_call_id_reused"},
		{"arguments over 8 MiB", runPath + "/calls:begin", beginBody("c2", large), http.StatusRequestEntityTooLarge, "payload_too_large"},
		{"arguments nested too deep", runPath + "/calls:begin", beginBody("c2", deep), http.StatusBadRequest, "invalid_json"},
		{"not JSON", runPath + "/calls:begin", `{`, http.StatusBadRequest, "invalid_json"},
		{"result from another caller", runPath + "/calls/1:complete", `{"client_call_id":"c9","result":1}`, http.StatusConflict, "call_not_held"},
		{"neither result nor error", runPath + "/calls/1:complete", `{"client_call_id":"c1"}`, http.StatusBadRequest, "invalid_request"},
		{"both result and error", runPath + "/calls/1:complete", `{"client_call_id":"c1","result":1,"error":"lost"}`, http.StatusBadRequest, "invalid_request"},
		{"result nested too deep", runPath + "/calls/1:complete", `{"client_call_id":"c1","result":` + deep + `}`, http.StatusBadRequest, "invalid_json"},
		{"result of no step", runPath + "/calls/9:complete", `{"client_call_id":"c1","result":1}`, http.StatusNotFound, "not_found"},
	} {
		rec := call(f.router, http.MethodPost, tt.path, tt.body)
		assert.Equal(t, tt.status, rec.Code, tt.name)
		assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code, tt.name)
	}
	for _, query := range []string{"status=done", "origin=web", "source_run_id=1"} {
		assert.Equal(t, http.StatusBadRequest, call(f.router, http.MethodGet, "/v1/runs?"+query, "").Code, query)
	}
	assert.Len(t, getOK[RunDetail](t, f, runPath).Steps, 1)

	// A run belongs to its project.
	other := httptest.NewRequest(http.MethodGet, runPath, http.NoBody)
	other.Header.Set("X-Continua-Project", "other")
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, other)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// maxPayloadLevels is the deepest nesting of a payload that the contract allows.
const maxPayloadLevels = 9999

func nestedArrays(levels int) string {
	return strings.Repeat("[", levels) + strings.Repeat("]", levels)
}

// A client that writes each field of a request sends "result": null with an error. Alone,
// null is a result.
func TestCompletionsOnTheWire(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	for _, tt := range []struct {
		name, body string
		status     StepStatus
		errMsg     *string
	}{
		{"an error with a null result", `"result":null,"error":"boom"`, StepStatusFailed, stringPtr("boom")},
		{"a null result", `"result":null,"error":null`, StepStatusCompleted, nil},
		{"the deepest result", `"result":` + nestedArrays(maxPayloadLevels), StepStatusCompleted, nil},
	} {
		run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
		runPath := "/v1/runs/" + run.Id.String()
		postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", nestedArrays(maxPayloadLevels)))
		step := postOK[RunStep](t, f, runPath+"/calls/1:complete", `{"client_call_id":"c1",`+tt.body+`}`)
		assert.Equal(t, tt.status, step.Status, tt.name)
		assert.Equal(t, tt.errMsg, step.Error, tt.name)
	}
}

// A new pass gets the result of a step with a name also with other arguments. The answer says so.
// A step that differs from the source of a replay is another case: a user decided on it.
func TestAnswerWithOtherArguments(t *testing.T) {
	t.Parallel()
	for _, resumed := range []bool{true, false} {
		answer := answerToAPI(&calls.Answer{Action: calls.ActionReplay, Step: journal.Step{
			Resumed: resumed, Diverged: true, Output: &journal.PayloadRef{},
		}})
		assert.Equal(t, resumed, *answer.Diverged)
	}
}

// The call of an executor that does not hold its attachment does not run.
func TestCallWithoutAnAttachment(t *testing.T) {
	t.Parallel()
	server, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	f := &callsFixture{server: server, router: router}
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	// The server waits for the attachment during the start grace, and stops then.
	answered := make(chan *httptest.ResponseRecorder)
	go func() {
		answered <- call(router, http.MethodPost, "/v1/runs/"+run.Id.String()+"/calls:begin", beginBody("c1", `{}`))
	}()
	server.engine.Stop()
	rec := <-answered
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "server_stopping", decodeJSONBody[Error](t, rec).Code)
	assert.Empty(t, getOK[RunDetail](t, f, "/v1/runs/"+run.Id.String()).Steps)
}

// A result over 8 MiB completes its step with a marker. A request over 64 MiB is refused
// and leaves the step to its caller, which completes it with an error (#455).
func TestCompleteCallWithALargeResult(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	runPath := "/v1/runs/" + run.Id.String()
	complete := func(seq int, clientCallID string, size int) *httptest.ResponseRecorder {
		var body bytes.Buffer
		fmt.Fprintf(&body, `{"client_call_id":%q,"result":"`, clientCallID)
		body.Write(bytes.Repeat([]byte("x"), size))
		body.WriteString(`"}`)
		return call(f.router, http.MethodPost, fmt.Sprintf("%s/calls/%d:complete", runPath, seq), body.String())
	}

	postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{}`))
	rec := complete(1, "c1", journal.MaxPayloadBytes)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, *decodeJSONBody[RunStep](t, rec).Output.Truncated)
	again := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{}`))
	assert.Equal(t, CallActionReplay, again.Action)
	assert.True(t, *again.Truncated)
	marker, err := json.Marshal(again.Result)
	require.NoError(t, err)
	assert.Contains(t, string(marker[:100]), `"_truncated":true`)

	postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c2", `{"pr":2}`))
	rec = complete(2, "c2", maxEngineRequestBytes)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.Equal(t, "request_too_large", decodeJSONBody[Error](t, rec).Code)
	step := postOK[RunStep](t, f, runPath+"/calls/2:complete", `{"client_call_id":"c2","error":"the result is over 64 MiB"}`)
	assert.Equal(t, StepStatusFailed, step.Status)
	denied := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c2", `{"pr":2}`))
	assert.Equal(t, CallActionDeny, denied.Action)
	assert.Equal(t, "the result is over 64 MiB", *denied.Reason)
}

// A client that polls a run can leave out the values, and gets those of one step or one
// payload when it needs them.
func TestValuesOfARun(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	runPath := "/v1/runs/" + run.Id.String()
	const small = `{"id":9007199254740993}`
	large := `"` + strings.Repeat("x", journal.InlineLimit) + `"`
	for i, result := range []string{small, large, "null"} {
		id := fmt.Sprintf("c%d", i+1)
		postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody(id, fmt.Sprintf(`{"pr":%d}`, i)))
		postOK[RunStep](t, f, fmt.Sprintf("%s/calls/%d:complete", runPath, i+1),
			fmt.Sprintf(`{"client_call_id":%q,"result":%s}`, id, result))
	}
	postOK[Run](t, f, runPath+"/finish", `{"status":"completed","output":"done"}`)

	full := call(f.router, http.MethodGet, runPath, "").Body.String()
	assert.Contains(t, full, small)
	assert.Contains(t, full, `{"size_bytes":4,"value":null}`)
	assert.Contains(t, full, `"done"`)
	outline := call(f.router, http.MethodGet, runPath+"?include_values=false", "").Body.String()
	assert.NotContains(t, outline, `"value"`)
	var detail RunDetail
	require.NoError(t, json.Unmarshal([]byte(outline), &detail))
	require.Len(t, detail.Steps, 3)
	assert.EqualValues(t, len(small), detail.Steps[0].Output.SizeBytes)
	hash := detail.Steps[1].Output.Sha256
	require.NotNil(t, hash)

	step := call(f.router, http.MethodGet, runPath+"/steps/1", "")
	require.Equal(t, http.StatusOK, step.Code)
	assert.Contains(t, step.Body.String(), small)
	assert.Equal(t, http.StatusNotFound, call(f.router, http.MethodGet, runPath+"/steps/4", "").Code)
	other := testutil.CreateProject(t, f.server.store)
	assert.Equal(t, http.StatusNotFound,
		call(f.router, http.MethodGet, runPath+"/steps/1?project_id="+other.ID.String(), "").Code)

	payload := "/v1/payloads/" + *hash
	assert.Equal(t, large, call(f.router, http.MethodGet, payload, "").Body.String())
	require.NoError(t, f.server.store.(*sqlite.Store).WithEngineTx(context.Background(), func(tx *sql.Tx, _ store.Tx) error {
		_, err := tx.Exec(`UPDATE engine_payloads SET body = CAST(replace(body, 'xx', 'xy') AS BLOB) WHERE sha256 = ?`, *hash)
		return err
	}))
	rec := call(f.router, http.MethodGet, payload, "")
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "payload_damaged", decodeJSONBody[Error](t, rec).Code)

	span := getOK[SpanList](t, f, "/api/traces/"+run.TraceId.String()+"/spans").Spans[0]
	assert.Contains(t, call(f.router, http.MethodGet,
		"/api/traces/"+run.TraceId.String()+"/spans/"+span.Id.String()+"/payload", "").Body.String(), small)
}

// The catalogs of many runs are one payload. A damaged one does not stop a shim that lists the
// tools of its server again.
func TestADamagedToolCatalog(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	catalogPath := "/v1/runs/" + run.Id.String() + "/tool-catalogs/github"
	catalog := `{"tools":["` + strings.Repeat("x", journal.InlineLimit) + `"]}`
	require.Equal(t, http.StatusNoContent, call(f.router, http.MethodPut, catalogPath, catalog).Code)
	require.NoError(t, f.server.store.(*sqlite.Store).WithEngineTx(context.Background(), func(tx *sql.Tx, _ store.Tx) error {
		_, err := tx.Exec(`UPDATE engine_payloads SET body = CAST(replace(body, 'xx', 'xy') AS BLOB)`)
		return err
	}))
	require.Equal(t, http.StatusInternalServerError, call(f.router, http.MethodGet, catalogPath, "").Code)

	require.Equal(t, http.StatusNoContent, call(f.router, http.MethodPut, catalogPath, catalog).Code)
	assert.Equal(t, catalog, call(f.router, http.MethodGet, catalogPath, "").Body.String())
}

// A lost answer, a call that did not go upstream and the catalog of the tools, over HTTP.
func TestOutcomesAndToolCatalogs(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	runPath := "/v1/runs/" + run.Id.String()
	postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{"pr":1}`))
	step := postOK[RunStep](t, f, runPath+"/calls/1:complete",
		`{"client_call_id":"c1","error":"the stream broke","outcome_unknown":true}`)
	assert.Equal(t, StepStatusInDoubt, step.Status)
	assert.Equal(t, "the stream broke", *step.Error)
	held := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c2", `{"pr":1}`))
	assert.Equal(t, CallActionWait, held.Action)
	require.NotNil(t, held.Gate)
	assert.Equal(t, GateKindInDoubt, held.Gate.Kind)
	assert.Equal(t, GateStatusPending, held.Gate.Status)

	postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c3", `{"pr":2}`))
	rec := call(f.router, http.MethodPost, runPath+"/calls/2:abandon", `{"client_call_id":"c1"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "call_not_held", decodeJSONBody[Error](t, rec).Code)
	step = postOK[RunStep](t, f, runPath+"/calls/2:abandon", `{"client_call_id":"c3"}`)
	assert.Equal(t, StepStatusAbandoned, step.Status)
	rec = call(f.router, http.MethodPost, "/v1/calls:withdraw", `{"client_call_id":"c4"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = call(f.router, http.MethodPost, "/v1/calls:withdraw", `{"executor_id":"shim-1","client_call_id":"c4"}`)
	assert.Equal(t, http.StatusNoContent, rec.Code, "also before the begin comes, and while the executor is attached")
	rec = call(f.router, http.MethodPost, runPath+"/calls:begin", beginBody("c4", `{"pr":3}`))
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "call_withdrawn", decodeJSONBody[Error](t, rec).Code)

	// The name of a server can have a character that a path escapes.
	catalogPath := runPath + "/tool-catalogs/my%2Fserver"
	assert.Equal(t, http.StatusNotFound, call(f.router, http.MethodGet, catalogPath, "").Code)
	assert.Equal(t, http.StatusBadRequest, call(f.router, http.MethodPut, catalogPath, `{"tools":`).Code)
	const catalog = `{"tools":[{"name":"merge","annotations":{"readOnlyHint":false}}]}`
	assert.Equal(t, http.StatusNoContent, call(f.router, http.MethodPut, catalogPath, catalog).Code)
	rec = call(f.router, http.MethodGet, catalogPath, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, catalog, rec.Body.String())
	rec = call(f.router, http.MethodGet, catalogPath+"?replay=true", "")
	assert.Equal(t, http.StatusNotFound, rec.Code, "a live run has no recorded tools")
	ref := getOK[RunDetail](t, f, runPath).ToolCatalogRef
	assert.Equal(t, map[string]any{"my/server": map[string]any{"tools": []any{
		map[string]any{"name": "merge", "annotations": map[string]any{"readOnlyHint": false}},
	}}}, ref.Value)
}

// A fork on the wire: the armed run, its overrides with their digits, the launch command, and
// the release (#592).
func TestForkReleaseAndBind(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	source := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"release agent",
		"launch":{"argv":["claude","-p","it's done"],"cwd":"/my work"}}`)
	sourcePath := "/v1/runs/" + source.Id.String()
	for i, args := range []string{`{"pr":1}`, `{"pr":2}`} {
		begun := postOK[CallBeginResponse](t, f, sourcePath+"/calls:begin", beginBody(fmt.Sprintf("c%d", i), args))
		postOK[RunStep](t, f, fmt.Sprintf("%s/calls/%d:complete", sourcePath, begun.Seq),
			fmt.Sprintf(`{"client_call_id":"c%d","result":{"merged":%d}}`, i, i+1))
	}

	rec := call(f.router, http.MethodPost, sourcePath+"/fork",
		`{"through_seq":1,"overrides":[{"seq":1,"output":{"id":9007199254740993}}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"value":{"id":9007199254740993}`)
	forked := decodeJSONBody[ForkRunResponse](t, rec)
	fork := forked.Run
	assert.Equal(t, RunStatusArmed, fork.Status)
	assert.Equal(t, RunModeReplay, fork.Mode)
	assert.Equal(t, source.Id, *fork.SourceRunId)
	assert.Equal(t, int64(1), *fork.ReplayThroughSeq)
	assert.Equal(t, "release agent", fork.Name)
	require.Len(t, *fork.Overrides, 1)
	assert.Equal(t, `cd '/my work' && continua run --fork `+fork.Id.String()+` -- claude -p 'it'\''s done'`,
		*forked.LaunchCommand)

	forkPath := "/v1/runs/" + fork.Id.String()
	rec = call(f.router, http.MethodPost, forkPath+"/calls:begin",
		`{"client_call_id":"f1","executor_id":"shim-1","pass_id":"p2","occurrence":1,"kind":"mcp","server":"github","tool":"merge","args":{"pr":1}}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"result":{"id":9007199254740993}`)
	begun := decodeJSONBody[CallBeginResponse](t, rec)
	assert.Equal(t, CallActionReplay, begun.Action)
	assert.Equal(t, StepRef{RunId: source.Id, Seq: 1}, *begun.Source)
	assert.Equal(t, RunStatusOpen, getOK[RunDetail](t, f, forkPath).Status)

	// The compare view reads the forks of the run, and the cost of a replayed step from its span.
	forks := getOK[RunList](t, f, "/v1/runs?source_run_id="+source.Id.String())
	require.Equal(t, 1, forks.Total)
	assert.Equal(t, fork.Id, forks.Runs[0].Id)
	assert.Zero(t, getOK[RunList](t, f, "/v1/runs?source_run_id="+fork.Id.String()).Total)
	spans := getOK[SpanList](t, f, "/api/traces/"+fork.TraceId.String()+"/spans").Spans
	require.Len(t, spans, 1)
	require.NotNil(t, spans[0].CostUsd)
	assert.Zero(t, *spans[0].CostUsd)

	released := postOK[Run](t, f, forkPath+"/release", ``)
	assert.True(t, released.ReplayReleased)
	assert.Equal(t, released, postOK[Run](t, f, forkPath+"/release", ``))

	armed := postOK[ForkRunResponse](t, f, sourcePath+"/fork", `{}`).Run
	self, err := proc.Read(os.Getpid())
	require.NoError(t, err)
	bound := postOK[Run](t, f, "/v1/runs/"+armed.Id.String()+"/bind",
		fmt.Sprintf(`{"process":{"pid":%d,"start_time":%d}}`, os.Getpid(), self.Start))
	assert.Equal(t, RunStatusArmed, bound.Status, "a shim binds it, not the process")

	for _, tt := range []struct {
		path, body, code string
		status           int
	}{
		{sourcePath + "/fork", `{"through_seq":1,"overrides":[{"seq":2,"output":{}}]}`, "invalid_request", http.StatusBadRequest},
		{sourcePath + "/fork", `{"overrides":[{"seq":9,"output":{}}]}`, "invalid_request", http.StatusBadRequest},
		{"/v1/runs/" + uuid.NewString() + "/fork", `{}`, "not_found", http.StatusNotFound},
		{sourcePath + "/release", ``, "run_not_replay", http.StatusConflict},
		{sourcePath + "/bind", `{"process":{"pid":7,"start_time":1}}`, "run_not_armed", http.StatusConflict},
		{"/v1/runs/" + armed.Id.String() + "/bind", `{"process":{"pid":8,"start_time":1}}`, "run_not_armed", http.StatusConflict}, // its process lives
	} {
		rec := call(f.router, http.MethodPost, tt.path, tt.body)
		assert.Equal(t, tt.status, rec.Code, "%s %s: %s", tt.path, tt.body, rec.Body.String())
		assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code, tt.path)
	}
}

// A launch command runs as it is: it has a cd only with a working directory, and there is none
// for a launch with an argument that the run did not record.
func TestLaunchCommand(t *testing.T) {
	t.Parallel()
	run := &journal.Run{ID: uuid.New()}
	assert.Nil(t, launchCommand(run), "no launch")
	run.Launch = &journal.Launch{Argv: []string{"claude", "-p", "hi"}}
	assert.Equal(t, "continua run --fork "+run.ID.String()+" -- claude -p hi", *launchCommand(run))
	run.Launch.Argv = []string{"claude", "--api-key=[HIDDEN]"}
	assert.Nil(t, launchCommand(run), "an argument that was not recorded")
}
