package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/llm/llmtest"
	"github.com/aryanvijaywargia/continua/internal/ingest"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
	"github.com/aryanvijaywargia/continua/internal/tools"
)

// TestMain fails when a goroutine of a run outlives the tests.
func TestMain(m *testing.M) {
	code := m.Run()
	left := runStacks()
	for range 100 {
		if left == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
		left = runStacks()
	}
	if code == 0 && left != "" {
		fmt.Fprintf(os.Stderr, "a run goroutine is left:\n%s\n", left)
		code = 1
	}
	os.Exit(code)
}

// runStacks returns the stacks of all goroutines when one of them belongs to a run.
func runStacks() string {
	stacks := make([]byte, 1<<20)
	all := string(stacks[:runtime.Stack(stacks, true)])
	if !strings.Contains(all, "agent.(*run)") {
		return ""
	}
	return all
}

// traceID is the one trace of the fake API.
var traceID = uuid.MustParse("0192f3a1-7c00-7000-8000-000000000001")

// models gives out one model. recheck is what Recheck returns, nil for no error.
type models struct {
	model   ai.Model
	recheck func() error
}

func (m *models) Model(context.Context, uuid.UUID, bool) (ai.Model, error) { return m.model, nil }

func (m *models) Recheck(context.Context, uuid.UUID, *ai.Model) error {
	if m.recheck == nil {
		return nil
	}
	return m.recheck()
}

// world is a runner with a scripted model, a real store and a fake API for the tools.
type world struct {
	*Runner
	script  *llmtest.Provider
	models  *models
	api     *http.ServeMux
	project store.Project
	thread  store.AIThread
	exec    func(query string, args ...any)
}

func newWorld(t *testing.T, turns ...llmtest.Turn) *world {
	t.Helper()
	s, exec := testutil.NewStoreAndExec(t)
	w := &world{
		exec:    exec,
		script:  llmtest.New(turns...),
		api:     http.NewServeMux(),
		project: testutil.CreateProject(t, s),
	}
	// The name keeps the usage of one test apart from the others on a shared database.
	w.models = &models{model: ai.Model{Provider: w.script, ProviderName: "fake", Name: t.Name(), RemoteHost: "api.example.com"}}
	w.Runner = NewRunner(s, w.models, w.api, ingest.NewService(s, ingest.NewProcessor(s)))
	t.Cleanup(w.Stop)
	trace := map[string]any{"id": traceID, "name": "checkout", "status": "failed"}
	for route, body := range map[string]any{
		"GET /api/traces/{id}": trace,
		"GET /api/traces/{id}/digest": map[string]any{"trace": trace, "failing_spans": []any{
			map[string]any{"trace_id": traceID, "span_id": "s1", "span_uuid": uuid.New(), "name": "charge", "status": "failed", "error_preview": "card declined"},
		}},
	} {
		w.api.HandleFunc(route, func(rw http.ResponseWriter, r *http.Request) {
			if r.PathValue("id") != traceID.String() {
				answer(rw, http.StatusNotFound, map[string]any{"code": "not_found", "message": "Trace not found"})
				return
			}
			answer(rw, http.StatusOK, body)
		})
	}
	w.api.HandleFunc("GET /api/traces/{id}/spans", func(rw http.ResponseWriter, r *http.Request) {
		answer(rw, http.StatusOK, map[string]any{"spans": []any{
			map[string]any{"id": uuid.New(), "trace_id": r.PathValue("id"), "span_id": "s1", "name": "charge", "status": "failed"},
		}})
	})
	var err error
	w.thread, err = w.CreateThread(context.Background(), w.project.ID, ScopeProject, uuid.Nil, "")
	require.NoError(t, err)
	return w
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (w *world) start(t *testing.T, req *Request) store.AIRun {
	t.Helper()
	run, err := w.Start(context.Background(), w.project.ID, w.thread.ID, req)
	require.NoError(t, err)
	return run
}

// end waits for the end of the run and returns it with its steps.
func (w *world) end(t *testing.T, id uuid.UUID) (store.AIRun, []store.AIStep) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, active := w.Watch(id)
		return !active
	}, 10*time.Second, time.Millisecond)
	run, err := w.store.GetAIRun(context.Background(), store.BoundScope(w.project.ID), id)
	require.NoError(t, err)
	steps, err := w.store.ListAIStepsAfter(context.Background(), id, 0, 1000)
	require.NoError(t, err)
	for i := range steps {
		assert.Equal(t, int64(i+1), steps[i].Seq, "the steps count from 1 without a gap")
	}
	require.NotEmpty(t, steps)
	last := steps[len(steps)-1]
	assert.Equal(t, KindFinish, last.Kind)
	assert.Equal(t, run.Status, dataOf(t, &last).Status)
	assert.NotNil(t, run.FinishedAt)
	return run, steps
}

// ask runs one question to its end.
func (w *world) ask(t *testing.T, req *Request) (store.AIRun, []store.AIStep) {
	t.Helper()
	return w.end(t, w.start(t, req).ID)
}

func dataOf(t *testing.T, step *store.AIStep) details {
	t.Helper()
	var data details
	if step.Data != nil {
		require.NoError(t, json.Unmarshal(step.Data, &data))
	}
	return data
}

func kinds(steps []store.AIStep) []string {
	out := make([]string, len(steps))
	for i := range steps {
		out[i] = steps[i].Kind
	}
	return out
}

func ofKind(steps []store.AIStep, kind string) []store.AIStep {
	var out []store.AIStep
	for i := range steps {
		if steps[i].Kind == kind {
			out = append(out, steps[i])
		}
	}
	return out
}

func textOf(steps []store.AIStep) string {
	var b strings.Builder
	for _, step := range ofKind(steps, KindText) {
		b.WriteString(step.Summary)
	}
	return b.String()
}

// toolResults returns the tool results of the last message of a request.
func toolResults(req *llm.Request) []llm.ToolResult {
	var out []llm.ToolResult
	for _, part := range req.Messages[len(req.Messages)-1].Parts {
		if result, ok := part.(llm.ToolResult); ok {
			out = append(out, result)
		}
	}
	return out
}

// allText returns every text and tool result of a request.
func allText(req *llm.Request) string {
	var b strings.Builder
	for _, message := range req.Messages {
		for _, part := range message.Parts {
			switch part := part.(type) {
			case llm.Text:
				b.WriteString(part.Text + "\n")
			case llm.ToolResult:
				b.WriteString(part.Content + "\n")
			}
		}
	}
	return b.String()
}

// smallWindow is the default context window of a local model.
const smallWindow = 8192

// sizeOfRequest returns the bytes of the request.
func sizeOfRequest(req *llm.Request) int {
	p := prompt{system: req.System, tools: req.Tools}
	return p.size() + sizeOf(req.Messages)
}

// listSessions returns a turn with text and calls of list_sessions.
func listSessions(calls int) llmtest.Turn {
	turn := llmtest.Turn{Text: []string{"What I know so far."}}
	for range calls {
		turn.ToolCalls = append(turn.ToolCalls, llmtest.Call("list_sessions", fmt.Sprintf(`{"user_id":%q}`, uuid.New())))
	}
	return turn
}

func fast(message string) *Request { return &Request{Message: message, Mode: ModeFast} }

// blocked is a Turn.Hold that nothing releases: only the end of the run stops the turn.
func blocked() <-chan struct{} { return make(chan struct{}) }

// A run loads the trace that the user looks at, makes the model's calls, and stores the
// answer with its evidence, its usage and the bytes it sent.
func TestRunAnswersFromEvidence(t *testing.T) {
	t.Parallel()
	w := newWorld(t,
		llmtest.Turn{Text: []string{"I will read the spans."}, Usage: llm.Usage{InputTokens: 3000, OutputTokens: 40},
			ToolCalls: []llm.ToolCall{llmtest.Call("list_spans", fmt.Sprintf(`{"id":%q}`, traceID))}},
		llmtest.Turn{Text: []string{"The charge failed [[span:", traceID.String(), "/s1]]", " in [[trace:nope]]."},
			Usage: llm.Usage{InputTokens: 4000, OutputTokens: 60}},
	)
	run, steps := w.ask(t, &Request{Message: "Why did this fail?", Mode: ModeFast, Focus: Focus{TraceID: traceID}})

	assert.Equal(t, []string{
		KindUser, KindToolStart, KindTool, KindText, KindUsage, KindToolStart, KindTool, KindEvidence, KindText, KindUsage, KindFinish,
	}, kinds(steps))
	assert.Equal(t, "I will read the spans.The charge failed [[span:"+traceID.String()+"/s1]] in [[unverified:trace:nope]].", textOf(steps))
	assert.Equal(t, statusDone, run.Status)
	assert.Equal(t, int64(7000), run.InputTokens)
	assert.Equal(t, int64(100), run.OutputTokens)
	assert.Equal(t, int64(1), run.ToolCalls, "the call that loads the trace does not count")
	assert.Equal(t, int64(1), run.BadCitations)

	opened := dataOf(t, &steps[0])
	assert.Equal(t, details{Mode: ModeFast, Provider: "fake", Model: t.Name(), Limits: &limits{4, 6, 60_000, 60}}, opened)
	assert.Equal(t, "get_trace_digest", steps[2].Tool)
	assert.True(t, dataOf(t, &steps[2]).Context)
	assert.Equal(t, "1 span", steps[6].Summary)
	assert.Equal(t, int64(6), dataOf(t, &steps[6]).ToolSeq)
	assert.NotNil(t, steps[6].DurationMS)
	var cited []tools.Ref
	require.NoError(t, json.Unmarshal(steps[7].EntityIDs, &cited))
	assert.Equal(t, []tools.Ref{{Kind: "span", TraceID: traceID.String(), ID: "s1", Name: "charge", Status: "failed"}}, cited)

	requests := w.script.Requests()
	require.Len(t, requests, 2)
	assert.Equal(t, systemPrompt, requests[0].System)
	assert.Equal(t, requests[0].Tools, requests[1].Tools)
	assert.Contains(t, allText(&requests[0]), `"untrusted":true`)
	assert.Contains(t, allText(&requests[0]), "Why did this fail?")
	require.Len(t, toolResults(&requests[1]), 1)
	assert.Contains(t, toolResults(&requests[1])[0].Content, `"span_id":"s1"`)
	first := requests[1].Messages[:1]
	assert.Equal(t, int64(sizeOf(first)+len(toolResults(&requests[1])[0].Content)), run.EgressBytes)

	thread, err := w.store.GetAIThread(context.Background(), store.BoundScope(w.project.ID), w.thread.ID)
	require.NoError(t, err)
	assert.Equal(t, "Why did this fail?", thread.Title)
}

// The model reads what went wrong with a call, and the run goes on.
func TestToolErrorsGoToTheModel(t *testing.T) {
	t.Parallel()
	w := newWorld(t,
		llmtest.Turn{ToolCalls: []llm.ToolCall{
			llmtest.Call("get_trace", fmt.Sprintf(`{"id":%q}`, uuid.New())),
			llmtest.Call("drop_tables", `{}`),
			llmtest.Call("get_trace", `{"trace":"t1"}`),
			llmtest.Call("list_sessions", `{}`),
			llmtest.Call("search_spans", `{"query":"a"}`),
			llmtest.Call("list_spans", `{"id":"4f2`),
		}},
		llmtest.Turn{Text: []string{"I could not find it."}},
	)
	w.toolTimeout = 20 * time.Millisecond
	w.api.HandleFunc("GET /api/sessions", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	w.api.HandleFunc("POST /api/spans/search", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusUnprocessableEntity, map[string]any{"code": "search_too_broad", "message": "Use rarer words."})
	})
	run, steps := w.ask(t, fast("Where is it?"))

	assert.Equal(t, statusDone, run.Status)
	assert.Equal(t, int64(5), run.ToolCalls)
	requests := w.script.Requests()
	require.Len(t, requests, 2)
	results := toolResults(&requests[1])
	require.Len(t, results, 6)
	for i, want := range []string{
		"Trace not found", "no tool has this name", "invalid tool arguments", "no answer in 20ms", "Use rarer words.", "not a JSON object",
	} {
		assert.True(t, results[i].IsError)
		assert.Contains(t, results[i].Content, want)
	}
	calls := callsOf(&requests[1].Messages[1])
	assert.JSONEq(t, `{}`, string(calls[5].Input), "the cut arguments are replaced, so the request encodes")
	for _, step := range ofKind(steps, KindTool) {
		assert.True(t, dataOf(t, &step).Failed)
	}
}

// At most 4 calls run at the same time, and the model gets the results in the order of
// its calls.
func TestToolCallsRunInParallel(t *testing.T) {
	t.Parallel()
	calls := make([]llm.ToolCall, 6)
	for i := range calls {
		calls[i] = llmtest.Call("list_sessions", fmt.Sprintf(`{"offset":%d}`, i))
	}
	w := newWorld(t, llmtest.Turn{ToolCalls: calls}, llmtest.Turn{Text: []string{"Done."}})
	var mu sync.Mutex
	active, most := 0, 0
	full := make(chan struct{})
	w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		active++
		if most = max(most, active); active == maxParallel && most == maxParallel {
			select {
			case <-full:
			default:
				close(full)
			}
		}
		mu.Unlock()
		// The first calls wait until as many run as can.
		select {
		case <-full:
		case <-r.Context().Done():
		}
		mu.Lock()
		active--
		mu.Unlock()
		answer(rw, http.StatusOK, map[string]any{"sessions": []any{}, "offset": r.URL.Query().Get("offset")})
	})
	run, _ := w.ask(t, fast("Which sessions are there?"))

	assert.Equal(t, int64(6), run.ToolCalls)
	assert.Equal(t, maxParallel, most)
	requests := w.script.Requests()
	for i, result := range toolResults(&requests[1]) {
		assert.Contains(t, result.Content, fmt.Sprintf(`"offset":"%d"`, i))
	}
}

// Some work does not stop with its context. The run goes on at the timeout, and the late
// result changes nothing.
func TestAToolThatIgnoresItsTimeoutDoesNotHoldTheRun(t *testing.T) {
	t.Parallel()
	w := newWorld(t,
		llmtest.Turn{ToolCalls: []llm.ToolCall{llmtest.Call("list_sessions", `{}`)}},
		llmtest.Turn{Text: []string{"The list did not load."}},
	)
	w.toolTimeout = 20 * time.Millisecond
	release, late := make(chan struct{}), make(chan struct{})
	w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, _ *http.Request) {
		defer close(late)
		<-release
		answer(rw, http.StatusOK, map[string]any{"sessions": []any{map[string]any{"id": uuid.New(), "name": "too late"}}})
	})
	run, steps := w.ask(t, fast("Which sessions are there?"))
	close(release)
	<-late

	assert.Equal(t, statusDone, run.Status)
	calls := ofKind(steps, KindTool)
	require.Len(t, calls, 1)
	assert.Equal(t, "tool list_sessions: no answer in 20ms", calls[0].Summary)
	requests := w.script.Requests()
	assert.NotContains(t, allText(&requests[1]), "too late")
}

// panicky is a model whose Stream panics, or whose stream does.
type panicky struct {
	*llmtest.Provider
	inStream bool
}

func (p *panicky) Stream(context.Context, *llm.Request) (llm.Stream, error) {
	if p.inStream {
		return panickyStream{}, nil
	}
	panic("boom")
}

type panickyStream struct{ llm.Stream }

func (panickyStream) Next() bool   { panic("boom") }
func (panickyStream) Err() error   { return nil }
func (panickyStream) Close() error { return nil }

// panickyStore panics when a run stores a step.
type panickyStore struct{ store.Store }

func (panickyStore) SaveAIRun(context.Context, *store.AIRun, *store.AIUsage, ...store.AIStep) error {
	panic("boom")
}

// pickyStore refuses a run with an error of the provider.
type pickyStore struct{ store.Store }

func (s pickyStore) SaveAIRun(ctx context.Context, run *store.AIRun, usage *store.AIUsage, steps ...store.AIStep) error {
	if strings.Contains(run.Error, "model API") {
		return errors.New("invalid text")
	}
	return s.Store.SaveAIRun(ctx, run, usage, steps...)
}

func TestARunEndsWhenItsErrorCannotBeStored(t *testing.T) {
	t.Parallel()
	w := newWorld(t, llmtest.Turn{Err: &llm.APIError{StatusCode: 500, Message: "overloaded"}})
	w.store = pickyStore{w.store}
	run, steps := w.ask(t, fast("Why?"))
	assert.Equal(t, statusFailed, run.Status)
	assert.Contains(t, run.Error, "see the server log")
	assert.Equal(t, []string{KindUser, KindError, KindFinish}, kinds(steps))
}

// No panic of a run reaches the process, which also takes the ingest. The text of the
// panic stays in the log: it can hold recorded data.
func TestPanicsStayInTheRun(t *testing.T) {
	t.Parallel()
	t.Run("in a tool", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t,
			llmtest.Turn{ToolCalls: []llm.ToolCall{llmtest.Call("list_sessions", `{}`)}},
			llmtest.Turn{Text: []string{"The list did not load."}},
		)
		w.api.HandleFunc("GET /api/sessions", func(http.ResponseWriter, *http.Request) { panic("boom") })
		run, steps := w.ask(t, fast("Which sessions are there?"))
		assert.Equal(t, statusDone, run.Status)
		calls := ofKind(steps, KindTool)
		require.Len(t, calls, 1)
		assert.True(t, dataOf(t, &calls[0]).Failed)
		requests := w.script.Requests()
		results := toolResults(&requests[1])
		require.Len(t, results, 1)
		assert.True(t, results[0].IsError)
		assert.JSONEq(t, `{"error":"internal error: see the server log"}`, results[0].Content)
	})
	for name, inStream := range map[string]bool{"in the run": false, "in the stream": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.models.model.Provider = &panicky{Provider: w.script, inStream: inStream}
			run, _ := w.ask(t, fast("Why?"))
			assert.Equal(t, statusFailed, run.Status)
			assert.Contains(t, run.Error, "internal error: see the server log")
			assert.NotContains(t, run.Error, "boom")
		})
	}
	t.Run("in the store", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{Text: []string{"Done."}})
		w.store = panickyStore{w.store}
		run := w.start(t, fast("Why?"))
		require.Eventually(t, func() bool {
			_, active := w.Watch(run.ID)
			return !active
		}, 10*time.Second, time.Millisecond)
	})
}

func TestProviderErrorsFailTheRun(t *testing.T) {
	t.Parallel()
	t.Run("before the stream", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{Err: &llm.APIError{StatusCode: 401, Message: "invalid x-api-key"}})
		run, steps := w.ask(t, fast("Why?"))
		assert.Equal(t, statusFailed, run.Status)
		assert.Contains(t, run.Error, "invalid x-api-key")
		assert.Equal(t, []string{KindUser, KindError, KindFinish}, kinds(steps))
		assert.Zero(t, run.InputTokens)
	})
	t.Run("during the stream", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{Text: []string{"The span", " timed"}, StreamErr: &llm.APIError{Message: "overloaded"}})
		run, steps := w.ask(t, fast("Why?"))
		assert.Equal(t, statusFailed, run.Status)
		assert.Equal(t, "The span timed", textOf(steps), "the text before the error stays")
		assert.Equal(t, []string{KindUser, KindText, KindUsage, KindError, KindFinish}, kinds(steps))
		assert.Positive(t, run.InputTokens, "the tokens of a broken turn are estimated")
	})
	t.Run("a plan without room", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{Text: []string{"Partial."}, StreamErr: ai.ErrPlanLimit})
		run, steps := w.ask(t, fast("Why?"))
		assert.Equal(t, statusBudget, run.Status)
		assert.Empty(t, run.Error)
		assert.Equal(t, reasonPlanLimit, dataOf(t, &steps[len(steps)-1]).Reason)
		assert.Equal(t, "Partial.", textOf(steps))
	})
	t.Run("a refusal", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{Stop: llm.StopRefusal})
		run, _ := w.ask(t, fast("Why?"))
		assert.Equal(t, statusFailed, run.Status)
		assert.Contains(t, run.Error, "declined")
	})
	t.Run("an empty answer", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{})
		run, _ := w.ask(t, fast("Why?"))
		assert.Equal(t, statusFailed, run.Status)
		assert.Contains(t, run.Error, "empty answer")
	})
}

// At each limit the model gets one last turn, which keeps the tools in the request and
// forbids their use. A first turn that is also the last one has no tools.
func TestLimitsEndTheRunWithOneLastTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason string
		limits       limits
		calls        int
		input        int
		turns        int
	}{
		{name: "turns", reason: reasonTurns, limits: limits{2, 100, 1 << 40, 60}, calls: 1, turns: 2},
		{name: "tool calls", reason: reasonToolCalls, limits: limits{100, 3, 1 << 40, 60}, calls: 2, turns: 2},
		{name: "input tokens", reason: reasonInputTokens, limits: limits{100, 100, 50_000, 60}, calls: 1, input: 15_000, turns: 2},
		{name: "time", reason: reasonTime, limits: limits{100, 100, 1 << 40, 0}, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			turns := make([]llmtest.Turn, tc.turns+1)
			for i := range tc.turns {
				turns[i].Usage.InputTokens = tc.input
				for range tc.calls {
					turns[i].ToolCalls = append(turns[i].ToolCalls, llmtest.Call("list_spans", fmt.Sprintf(`{"id":%q}`, uuid.New())))
				}
			}
			turns[tc.turns].Text = []string{"What I know so far."}
			w := newWorld(t, turns...)
			w.limits[ModeFast] = tc.limits
			run, steps := w.ask(t, fast("Why?"))

			assert.Equal(t, statusBudget, run.Status)
			assert.Equal(t, tc.reason, dataOf(t, &steps[len(steps)-1]).Reason)
			assert.Equal(t, "What I know so far.", textOf(steps))
			assert.LessOrEqual(t, run.ToolCalls, tc.limits.ToolCalls)
			requests := w.script.Requests()
			require.Len(t, requests, tc.turns+1)
			for i := range requests {
				assert.Equal(t, i == tc.turns, requests[i].NoToolCalls)
				assert.Equal(t, tc.turns > 0, len(requests[i].Tools) > 0, "only a run of one turn has no tools")
			}
			assert.Contains(t, allText(&requests[tc.turns]), lastTurnRequest)
			if tc.name == "tool calls" {
				results := toolResults(&requests[2])
				assert.False(t, results[0].IsError)
				assert.Contains(t, results[1].Content, "the limit of this run is reached")
			}
		})
	}
}

// A run that its time limit finds inside a turn has the grace to end it, and no more.
func TestTheGraceBoundsTheLastTurn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, llmtest.Turn{Hold: blocked()})
	w.limits[ModeFast] = limits{4, 6, 60_000, 0}
	w.grace = 50 * time.Millisecond
	run, steps := w.ask(t, fast("Why?"))
	assert.Equal(t, statusBudget, run.Status)
	assert.Equal(t, reasonTime, dataOf(t, &steps[len(steps)-1]).Reason)
	assert.Empty(t, run.Error)
}

// An answer that the output limit cuts is no complete one.
func TestACutAnswerEndsAtTheOutputLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t, llmtest.Turn{Text: []string{"The first of many"}, Stop: llm.StopMaxTokens})
	run, steps := w.ask(t, fast("Why?"))
	assert.Equal(t, statusBudget, run.Status)
	assert.Equal(t, reasonOutputTokens, dataOf(t, &steps[len(steps)-1]).Reason)
}

// The daily cap stops a run before its next turn, and then every new run.
func TestDailyTokenCap(t *testing.T) {
	w := newWorld(t, llmtest.Turn{
		ToolCalls: []llm.ToolCall{llmtest.Call("list_spans", fmt.Sprintf(`{"id":%q}`, uuid.New()))},
		Usage:     llm.Usage{InputTokens: 900_000, OutputTokens: 200_000},
	})
	used, err := w.store.AITokensOn(context.Background(), ai.Today())
	require.NoError(t, err)
	w.models.model.DailyTokenCap = used + 1_000_000

	run, steps := w.ask(t, fast("Why?"))
	assert.Equal(t, statusBudget, run.Status)
	assert.Equal(t, reasonDailyTokens, dataOf(t, &steps[len(steps)-1]).Reason)
	assert.Len(t, w.script.Requests(), 1)

	_, err = w.Start(context.Background(), w.project.ID, w.thread.ID, fast("And now?"))
	require.ErrorIs(t, err, ai.ErrDailyCap)
}

func TestCancelStopsARun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("in a turn", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{Hold: blocked()})
		started := w.start(t, fast("Why?"))
		run, err := w.Cancel(ctx, w.project.ID, started.ID)
		require.NoError(t, err)
		assert.Equal(t, statusCancelled, run.Status)
		run, err = w.Cancel(ctx, w.project.ID, started.ID)
		require.NoError(t, err, "a second cancel changes nothing")
		assert.Equal(t, statusCancelled, run.Status)
		w.end(t, started.ID)
	})
	t.Run("in a tool call", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{ToolCalls: []llm.ToolCall{llmtest.Call("list_sessions", `{}`)}})
		called := make(chan struct{})
		w.api.HandleFunc("GET /api/sessions", func(_ http.ResponseWriter, r *http.Request) {
			close(called)
			<-r.Context().Done()
		})
		started := w.start(t, fast("Why?"))
		<-called
		run, err := w.Cancel(ctx, w.project.ID, started.ID)
		require.NoError(t, err)
		assert.Equal(t, statusCancelled, run.Status)
		_, steps := w.end(t, started.ID)
		assert.Len(t, ofKind(steps, KindTool), 1, "the call that started also ends")
	})
	t.Run("by deleting the thread", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{Hold: blocked()})
		started := w.start(t, fast("Why?"))
		require.NoError(t, w.DeleteThread(ctx, w.project.ID, w.thread.ID))
		_, err := w.store.GetAIRun(ctx, store.BoundScope(w.project.ID), started.ID)
		require.ErrorIs(t, err, store.ErrNotFound)
		_, active := w.Watch(started.ID)
		assert.False(t, active)
	})
}

// A thread has one active run and a server two. A shutdown interrupts them.
func TestActiveRunsAreLimited(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t, llmtest.Turn{Hold: blocked()}, llmtest.Turn{Hold: blocked()})
	first := w.start(t, fast("One?"))
	_, err := w.Start(ctx, w.project.ID, w.thread.ID, fast("Two?"))
	require.ErrorIs(t, err, ErrRunActive)

	threads := make([]store.AIThread, 2)
	for i := range threads {
		threads[i], err = w.CreateThread(ctx, w.project.ID, ScopeProject, uuid.Nil, "")
		require.NoError(t, err)
	}
	second, err := w.Start(ctx, w.project.ID, threads[0].ID, fast("Two?"))
	require.NoError(t, err)
	_, err = w.Start(ctx, w.project.ID, threads[1].ID, fast("Three?"))
	require.ErrorIs(t, err, ErrTooManyRuns)

	w.Stop()
	for _, run := range []store.AIRun{first, second} {
		ended, _ := w.end(t, run.ID)
		assert.Equal(t, statusInterrupted, ended.Status)
	}
	_, err = w.Start(ctx, w.project.ID, threads[1].ID, fast("Three?"))
	require.ErrorIs(t, err, ErrStopping)
}

// A run that a dead server left running is interrupted when the next server first uses
// the project, and it stays so.
func TestRecoverInterruptsTheRunsOfADeadServer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t, llmtest.Turn{Text: []string{"Hello."}})
	left := store.AIRun{ID: uuid.New(), ThreadID: w.thread.ID, Mode: ModeFast, Status: statusRunning, StartedAt: time.Now().UTC()}
	require.NoError(t, w.store.CreateAIRun(ctx, &left, "", &store.AIStep{
		RunID: left.ID, Seq: 1, ThreadID: w.thread.ID, Kind: KindUser, Summary: "Why?", CreatedAt: left.StartedAt,
	}))

	require.NoError(t, w.Recover(ctx, w.project.ID))
	run, steps := w.end(t, left.ID)
	assert.Equal(t, statusInterrupted, run.Status)
	assert.Equal(t, []string{KindUser, KindFinish}, kinds(steps))
	assert.Empty(t, w.script.Requests(), "the run does not resume")

	started := w.start(t, fast("Again?"))
	require.NoError(t, w.Recover(ctx, w.project.ID))
	run, _ = w.end(t, started.ID)
	assert.Equal(t, statusDone, run.Status, "a later Recover leaves the runs of this server alone")
}

// However many large results a turn asks for, no request passes the context window, the
// run stays under its input token limit, and each call has its result.
func TestResultsOfATurnShareTheRoom(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode          string
		calls, window int
	}{
		{ModeFast, 6, 200_000}, {ModePro, 20, 200_000}, {ModePro, 60, 200_000},
		{ModeFast, 6, smallWindow}, {ModePro, 20, 16_384}, {ModePro, 60, 16_384},
	} {
		t.Run(fmt.Sprintf("%d calls in %d tokens", tc.calls, tc.window), func(t *testing.T) {
			t.Parallel()
			turns := []llmtest.Turn{listSessions(tc.calls), {Text: []string{"Done."}}}
			if tc.mode == ModePro {
				turns = append([]llmtest.Turn{{Text: []string{"1. Read."}}}, turns...)
			}
			w := newWorld(t, turns...)
			w.script.Caps.ContextWindow = tc.window
			sessions := make([]any, 400)
			for i := range sessions {
				sessions[i] = map[string]any{"id": uuid.New(), "name": "checkout"}
			}
			w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, _ *http.Request) {
				answer(rw, http.StatusOK, map[string]any{"sessions": sessions})
			})
			run, _ := w.ask(t, &Request{Message: "Why?", Mode: tc.mode})

			assert.Empty(t, run.Error)
			assert.LessOrEqual(t, run.InputTokens, w.limits[tc.mode].InputTokens)
			requests := w.script.Requests()
			require.Len(t, requests, len(turns))
			for i := range requests {
				size := sizeOfRequest(&requests[i]) / bytesPerToken
				assert.LessOrEqual(t, size+requests[i].MaxTokens, tc.window)
				assert.GreaterOrEqual(t, requests[i].MaxTokens, 1000)
			}
			last := requests[len(requests)-1]
			calls, results := callsOf(&last.Messages[len(last.Messages)-2]), toolResults(&last)
			require.Len(t, results, tc.calls)
			var made int64
			for i, result := range results {
				assert.Equal(t, calls[i].ID, result.CallID)
				if result.IsError {
					assert.Contains(t, result.Content, "ask for fewer calls")
					continue
				}
				made++
				assert.Contains(t, result.Content, `"name":"checkout"`)
			}
			assert.Equal(t, run.ToolCalls, made, "a refused call does not count")
			if tc.window == 200_000 {
				assert.Equal(t, int64(tc.calls), made)
			}
		})
	}
}

// A full context window ends the run with one last turn, also when the model goes on to
// ask for too much.
func TestRequestsFitWithoutGoodUsage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// reported is what the provider reports as input tokens.
		reported int
		// messageBytes is the true number of bytes to a token of the messages.
		messageBytes int
	}{
		{"no usage, dense data", 0, 2},
		{"usage without the cached tokens", 100, bytesPerToken},
	} {
		for _, window := range []int{32_768, 200_000} {
			t.Run(fmt.Sprintf("%s in %d tokens", tc.name, window), func(t *testing.T) {
				t.Parallel()
				asks := listSessions(6)
				asks.Usage.InputTokens = tc.reported
				w := newWorld(t, slices.Repeat([]llmtest.Turn{asks}, 30)...)
				w.script.Caps.ContextWindow = window
				w.limits[ModePro] = limits{30, 100, 1 << 40, 60}
				w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, _ *http.Request) {
					answer(rw, http.StatusOK, map[string]any{"sessions": []any{map[string]any{"id": uuid.New(), "name": strings.Repeat("n", 30_000)}}})
				})
				w.ask(t, &Request{Message: "Why?", Mode: ModePro})
				for i, request := range w.script.Requests() {
					messages := sizeOf(request.Messages)
					tokens := (sizeOfRequest(&request)-messages)/bytesPerToken + messages/tc.messageBytes
					assert.LessOrEqual(t, tokens+request.MaxTokens, window, "request %d", i)
				}
			})
		}
	}
}

func TestAFullWindowEndsTheRun(t *testing.T) {
	t.Parallel()
	for _, calls := range []int{1, 20, 60} {
		t.Run(fmt.Sprintf("%d calls", calls), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, slices.Repeat([]llmtest.Turn{listSessions(calls)}, 30)...)
			w.script.Caps.ContextWindow = smallWindow
			w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, _ *http.Request) {
				answer(rw, http.StatusOK, map[string]any{"sessions": []any{map[string]any{"id": uuid.New(), "name": strings.Repeat("n", 9000)}}})
			})
			run, steps := w.ask(t, &Request{Message: "Why?", Mode: ModePro, Focus: Focus{TraceID: traceID}})
			assert.Equal(t, statusBudget, run.Status, run.Error)
			assert.Equal(t, reasonContextWindow, dataOf(t, &steps[len(steps)-1]).Reason)
			requests := w.script.Requests()
			last := requests[len(requests)-1]
			assert.True(t, last.NoToolCalls)
			assert.GreaterOrEqual(t, last.MaxTokens, 1000)
			if calls == 1 {
				assert.Contains(t, allText(&last), "nnnn", "the answer needs the results, not their stubs")
			}
		})
	}
}

// What the user looks at, the earlier conversation and its entities also leave room for
// tool calls and the answer in a small context window. A long question leaves none for a
// tool call, so its one request has no tools. One that does not fit fails the run.
func TestTheFirstRequestFitsASmallWindow(t *testing.T) {
	t.Parallel()
	call := llmtest.Call("list_spans", fmt.Sprintf(`{"id":%q}`, traceID))
	answered := llmtest.Turn{Text: []string{strings.Repeat("It failed. ", 100)}}
	again := llmtest.Turn{Text: []string{"It failed."}}
	w := newWorld(t, llmtest.Turn{ToolCalls: []llm.ToolCall{call}}, answered, again, again, again, again)
	large(w)
	w.ask(t, fast("Why did it fail?"))
	w.script.Caps.ContextWindow = smallWindow
	about := Focus{TraceID: traceID}
	for _, mode := range []string{ModeFast, ModePro} {
		run, _ := w.ask(t, &Request{Message: "Are you sure?", Mode: mode, Focus: about})
		assert.Equal(t, statusDone, run.Status, run.Error)
	}
	run, steps := w.ask(t, &Request{Message: strings.Repeat("What is this? ", 1000), Mode: ModePro, Focus: about})
	assert.Equal(t, statusBudget, run.Status, run.Error)
	assert.Equal(t, reasonContextWindow, dataOf(t, &steps[len(steps)-1]).Reason)
	assert.Empty(t, ofKind(steps, KindPlan), "the only turn is the answer")

	requests := w.script.Requests()
	require.Len(t, requests, 6)
	for i, request := range requests[2:] {
		assert.LessOrEqual(t, sizeOfRequest(&request)/bytesPerToken+request.MaxTokens, smallWindow)
		assert.Contains(t, allText(&request), `"failing_spans":[{`)
		assert.Equal(t, i == 3, len(request.Tools) == 0)
	}
	assert.Contains(t, allText(&requests[5]), lastTurnRequest)

	run, _ = w.ask(t, fast(strings.Repeat("What is this? ", 2300)))
	assert.Equal(t, statusFailed, run.Status)
	assert.Contains(t, run.Error, "does not fit in the context window")
	assert.Len(t, w.script.Requests(), 6)
}

// Some local servers count the calls of each turn from 0. Each call still has its own
// result, also when an earlier one with its id was invalid or is elided.
func TestCallIDsCanRepeat(t *testing.T) {
	t.Parallel()
	call := func(name, args string) llmtest.Turn {
		return llmtest.Turn{ToolCalls: []llm.ToolCall{{ID: "call_0", Name: name, Input: json.RawMessage(args)}}}
	}
	w := newWorld(t,
		call("list_spans", `{"id":`), call("list_spans", `null`),
		call("list_spans", fmt.Sprintf(`{"id":%q}`, traceID)), call("get_trace", fmt.Sprintf(`{"id":%q}`, traceID)),
		llmtest.Turn{Text: []string{"It failed."}},
	)
	w.limits[ModeFast] = limits{5, 6, 1 << 40, 60}
	run, _ := w.ask(t, fast("Why?"))

	assert.Equal(t, statusDone, run.Status)
	assert.Equal(t, int64(2), run.ToolCalls)
	requests := w.script.Requests()
	require.Len(t, requests, 5)
	messages := requests[4].Messages
	require.Len(t, messages, 9)
	seen := map[string]bool{}
	for i, want := range []string{"not a JSON object", "not a JSON object", `"span_id":"s1"`, `"name":"checkout"`} {
		call, result := callsOf(&messages[2*i+1])[0], messages[2*i+2].Parts[0].(llm.ToolResult)
		assert.Equal(t, call.ID, result.CallID)
		assert.Contains(t, result.Content, want)
		assert.Equal(t, i < 2, result.IsError)
		assert.False(t, seen[call.ID], "the id of a call names it in the whole conversation")
		seen[call.ID] = true
	}
}

// A run is done when its last turn answers. Text before a tool call is no answer.
func TestAnEmptyLastTurnIsNoAnswer(t *testing.T) {
	t.Parallel()
	for name, last := range map[string]llmtest.Turn{"no text": {}, "blank text": {Text: []string{" \n"}}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t,
				llmtest.Turn{Text: []string{"Let me look."}, ToolCalls: []llm.ToolCall{llmtest.Call("list_spans", fmt.Sprintf(`{"id":%q}`, traceID))}},
				last,
			)
			run, _ := w.ask(t, fast("Why?"))
			assert.Equal(t, statusFailed, run.Status)
			assert.Equal(t, "the model returned an empty answer", run.Error)
		})
	}
}

// JSON can carry a NUL character in a question, a title, the text of a model and the
// arguments of a call.
func TestInvalidTextIsReplaced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t,
		llmtest.Turn{ToolCalls: []llm.ToolCall{llmtest.Call("list_\x00", `{}`), llmtest.Call("list_sessions", `{"user_id":"\\u0000\u0000\u0000"}`)}},
		llmtest.Turn{Text: []string{"It \x00failed."}},
	)
	var user string
	w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, r *http.Request) {
		user = r.URL.Query().Get("user_id")
		answer(rw, http.StatusOK, map[string]any{"sessions": []any{}})
	})
	run, steps := w.ask(t, fast("Why\x00?"))
	assert.Equal(t, statusDone, run.Status, run.Error)
	assert.Equal(t, "Why\uFFFD?", steps[0].Summary)
	assert.Equal(t, "It \uFFFDfailed.", textOf(steps))
	assert.Equal(t, `\u0000`+"\uFFFD\uFFFD", user, "an escaped backslash is no NUL")

	thread, err := w.CreateThread(ctx, w.project.ID, ScopeProject, uuid.Nil, "a\x00b")
	require.NoError(t, err)
	assert.Equal(t, "a\uFFFDb", thread.Title)

	w.script = llmtest.New(llmtest.Turn{Err: &llm.APIError{StatusCode: 500, Message: "a\x00b \xe9chec"}})
	w.models.model.Provider = w.script
	run, _ = w.ask(t, fast("Why?"))
	assert.Contains(t, run.Error, "a\uFFFDb \uFFFDchec")
}

// A run asks before each request if the user still agrees to send data to the provider.
func TestWithdrawnConsentStopsARun(t *testing.T) {
	t.Parallel()
	call := llmtest.Turn{ToolCalls: []llm.ToolCall{llmtest.Call("list_spans", fmt.Sprintf(`{"id":%q}`, traceID))}}
	for allowed := range 3 {
		t.Run(fmt.Sprintf("after %d requests", allowed), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, llmtest.Turn{Text: []string{"1. Read."}}, call, call)
			w.models.recheck = func() error {
				if len(w.script.Requests()) == allowed {
					return &ai.ConsentError{Host: "api.example.com"}
				}
				return nil
			}
			run, _ := w.ask(t, &Request{Message: "Why?", Mode: ModePro})
			assert.Equal(t, statusFailed, run.Status)
			assert.Contains(t, run.Error, "has not agreed to send data to api.example.com")
			assert.Len(t, w.script.Requests(), allowed)
		})
	}
}

// Past 60% of the window the results that the model has seen become stubs, and the
// reasoning goes with them.
func TestElisionReplacesSeenResults(t *testing.T) {
	t.Parallel()
	call := llmtest.Call("list_sessions", `{}`)
	w := newWorld(t,
		llmtest.Turn{ToolCalls: []llm.ToolCall{call}},
		llmtest.Turn{ToolCalls: []llm.ToolCall{call}},
		llmtest.Turn{ToolCalls: []llm.ToolCall{call}},
		llmtest.Turn{Text: []string{"Done."}},
	)
	session := uuid.New()
	w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusOK, map[string]any{"sessions": []any{map[string]any{"id": session, "metadata": strings.Repeat("m", 14_000)}}})
	})
	w.script.Caps.ContextWindow = smallWindow
	w.limits[ModeFast] = limits{4, 6, 1 << 40, 60}
	run, _ := w.ask(t, fast("Why?"))

	require.Equal(t, statusDone, run.Status, run.Error)
	requests := w.script.Requests()
	require.Len(t, requests, 4)
	assert.NotContains(t, allText(&requests[1]), `"elided":true`)
	var seen []llm.ToolResult
	for _, message := range requests[3].Messages[:len(requests[3].Messages)-1] {
		for _, part := range message.Parts {
			if result, ok := part.(llm.ToolResult); ok {
				seen = append(seen, result)
			}
		}
	}
	require.Len(t, seen, 2)
	var stub struct {
		Elided   bool
		Tool     string
		Entities []tools.Ref
	}
	require.NoError(t, json.Unmarshal([]byte(seen[0].Content), &stub), seen[0].Content)
	assert.True(t, stub.Elided)
	assert.Equal(t, "list_sessions", stub.Tool)
	assert.Equal(t, session.String(), stub.Entities[0].ID)
	assert.NotContains(t, toolResults(&requests[3])[0].Content, `"elided":true`, "the model has not seen the last result")
}

func TestElideDropsEveryReasoningPart(t *testing.T) {
	t.Parallel()
	thinking := llm.Reasoning{Data: json.RawMessage(`{"type":"thinking"}`)}
	signed := llm.ToolCall{ID: "a", Reasoning: llm.Reasoning{Data: json.RawMessage(`{"google":{}}`)}}
	before := []llm.Message{
		{Role: llm.RoleUser, Parts: []llm.Part{llm.Text{Text: "Why?"}}},
		{Role: llm.RoleAssistant, Parts: []llm.Part{thinking, signed}},
		{Role: llm.RoleUser, Parts: []llm.Part{llm.ToolResult{CallID: "a", Content: strings.Repeat("x", 3000)}}},
		{Role: llm.RoleAssistant, Parts: []llm.Part{thinking, llm.ToolCall{ID: "b"}}},
		{Role: llm.RoleUser, Parts: []llm.Part{llm.ToolResult{CallID: "b", Content: strings.Repeat("y", 3000)}}},
	}
	r := &run{
		model:         ai.Model{Provider: &llmtest.Provider{Caps: llm.Caps{ContextWindow: 1000}}},
		messages:      before,
		sent:          3,
		tokensPerByte: 1, resultTokensPerByte: 1,
		past: map[string]pastCall{"a": {tool: "get_trace"}, "b": {tool: "get_trace"}},
	}
	r.elide()
	for _, message := range r.messages {
		for _, part := range message.Parts {
			_, reasoning := part.(llm.Reasoning)
			assert.False(t, reasoning)
		}
	}
	assert.Equal(t, []llm.Part{signed}, r.messages[1].Parts, "Gemini refuses a call without its signature")
	assert.Contains(t, r.messages[2].Parts[0].(llm.ToolResult).Content, `"elided":true`)
	assert.Equal(t, before[4], r.messages[4])
	assert.Len(t, before[1].Parts, 2, "the request that went out keeps its messages")
}

// A follow-up carries the text of the thread and the entities it read, not the old
// results, and can cite those entities.
func TestFollowUpCarriesTextAndEntities(t *testing.T) {
	t.Parallel()
	w := newWorld(t,
		llmtest.Turn{Text: []string{"Let me look."}, ToolCalls: []llm.ToolCall{llmtest.Call("list_spans", fmt.Sprintf(`{"id":%q}`, traceID))}},
		llmtest.Turn{Text: []string{"The charge failed."}},
		llmtest.Turn{Err: &llm.APIError{StatusCode: 529, Message: "overloaded"}},
		llmtest.Turn{Text: []string{"It was [[span:s1]]."}},
	)
	w.ask(t, fast("Why did it fail?"))
	w.ask(t, fast("Are you sure?"))
	run, steps := w.ask(t, fast("Which span?"))

	assert.Equal(t, "It was [[span:"+traceID.String()+"/s1]].", textOf(steps))
	assert.Zero(t, run.BadCitations)
	requests := w.script.Requests()
	last := requests[len(requests)-1]
	require.Len(t, last.Messages, 5)
	for i, want := range []string{"Why did it fail?", "Let me look.\n\nThe charge failed.", "Are you sure?", "ended without an answer"} {
		assert.Contains(t, last.Messages[i].Parts[0].(llm.Text).Text, want)
	}
	question := last.Messages[4].Parts[0].(llm.Text).Text
	assert.Contains(t, question, `"entities":[{"kind":"span","trace_id":"`+traceID.String()+`","id":"s1"`)
	assert.Contains(t, question, "Which span?")
	assert.Equal(t, int64(sizeOf(last.Messages)), run.EgressBytes, "the earlier answers leave the machine again")
	assert.NotContains(t, allText(&last), "spans", "the old result is gone")
}

// Everything that goes to the provider passes one redactor, so a value has the same
// placeholder in the question, the context and a tool result. The store keeps the
// question as the user wrote it.
func TestRedactionCoversEveryText(t *testing.T) {
	t.Parallel()
	const email = "jane.doe@example.com"
	w := newWorld(t,
		llmtest.Turn{ToolCalls: []llm.ToolCall{llmtest.Call("list_sessions", `{}`)}},
		llmtest.Turn{Text: []string{"[EMAIL_1] paid twice."}},
	)
	w.models.model.Redact = true
	w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusOK, map[string]any{"sessions": []any{map[string]any{"id": uuid.New(), "user_id": email, "name": email}}})
	})
	run, steps := w.ask(t, fast("What did "+email+" do?"))

	require.Equal(t, statusDone, run.Status)
	assert.Equal(t, "What did "+email+" do?", steps[0].Summary)
	for _, request := range w.script.Requests() {
		assert.NotContains(t, allText(&request), email)
		assert.Contains(t, allText(&request), "What did [EMAIL_1] do?")
	}
	requests := w.script.Requests()
	assert.Contains(t, toolResults(&requests[1])[0].Content, `"user_id":"[EMAIL_1]"`)
	read := ofKind(steps, KindTool)[0]
	assert.NotContains(t, string(read.Result)+string(read.EntityIDs), email)
}

// Pro writes a plan in a turn of its own, without tool calls, before it works.
func TestProPlansFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t,
		llmtest.Turn{Text: []string{"1. Read ", "the trace."}},
		llmtest.Turn{Text: []string{"It timed out."}},
	)
	run, steps := w.ask(t, &Request{Message: "Why?", Mode: ModePro})
	assert.Equal(t, statusDone, run.Status)
	assert.Equal(t, []string{KindUser, KindPlan, KindUsage, KindText, KindUsage, KindFinish}, kinds(steps))
	assert.Equal(t, "1. Read the trace.", steps[1].Summary)
	requests := w.script.Requests()
	assert.True(t, requests[0].NoToolCalls)
	assert.Contains(t, allText(&requests[0]), planRequest)
	assert.False(t, requests[1].NoToolCalls)
	assert.Contains(t, allText(&requests[1]), planStart)
}

// A model without tool calls answers from the trace that the user looks at, in fast mode.
func TestAModelWithoutToolsAnswersFromTheContext(t *testing.T) {
	t.Parallel()
	w := newWorld(t, llmtest.Turn{Text: []string{"It failed."}})
	w.script.Caps = llm.Caps{ContextWindow: 8192}
	w.models.model.RemoteHost = ""
	for _, req := range []*Request{fast("Why?"), {Message: "Why?", Mode: ModePro, Focus: Focus{TraceID: traceID}}} {
		_, err := w.Start(context.Background(), w.project.ID, w.thread.ID, req)
		require.ErrorIs(t, err, ErrNeedsTools)
	}
	run, _ := w.ask(t, &Request{Message: "Why?", Mode: ModeFast, Focus: Focus{TraceID: traceID}})
	assert.Equal(t, statusDone, run.Status)
	assert.Zero(t, run.EgressBytes, "nothing leaves the machine")
	requests := w.script.Requests()
	require.Len(t, requests, 1)
	assert.Nil(t, requests[0].Tools)
	assert.Contains(t, allText(&requests[0]), "card declined")
	assert.Contains(t, allText(&requests[0]), noToolsNotice)
}

// The thread's scope is the focus when the user names none, and a trace that is gone
// fails the run with a reason.
func TestScopeOfTheThreadIsTheFocus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t, llmtest.Turn{Text: []string{"It failed."}})
	for trace, status := range map[uuid.UUID]string{traceID: statusDone, uuid.New(): statusFailed} {
		thread, err := w.CreateThread(ctx, w.project.ID, ScopeTrace, trace, "")
		require.NoError(t, err)
		started, err := w.Start(ctx, w.project.ID, thread.ID, fast("Why?"))
		require.NoError(t, err)
		run, _ := w.end(t, started.ID)
		assert.Equal(t, status, run.Status)
		if status == statusFailed {
			assert.Contains(t, run.Error, "Trace not found")
		}
	}
}

// A run that looks at an engine run has its digest in the context, and can cite it. The
// thread is about it or the user names it.
func TestTheDigestOfAnEngineRunIsTheContext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	runID := uuid.New()
	cited := "The merge failed [[run:" + runID.String() + "]]."
	for _, window := range []int{smallWindow, 200_000} {
		w := newWorld(t, llmtest.Turn{Text: []string{cited}}, llmtest.Turn{Text: []string{cited}})
		w.script.Caps.ContextWindow = window
		w.api.HandleFunc("GET /v1/runs/{id}/digest", func(rw http.ResponseWriter, r *http.Request) {
			answer(rw, http.StatusOK, map[string]any{
				"run":   map[string]any{"id": r.PathValue("id"), "trace_id": traceID, "name": "release", "status": "failed"},
				"calls": []any{map[string]any{"trace_id": traceID, "span_id": "s1", "name": "github/merge", "status": "failed"}},
			})
		})
		about, err := w.CreateThread(ctx, w.project.ID, ScopeRun, runID, "")
		require.NoError(t, err)
		named := fast("Why?")
		named.Focus.RunID = runID
		for _, ask := range []struct {
			thread uuid.UUID
			req    *Request
		}{{about.ID, fast("Why?")}, {w.thread.ID, named}} {
			started, err := w.Start(ctx, w.project.ID, ask.thread, ask.req)
			require.NoError(t, err)
			run, steps := w.end(t, started.ID)
			assert.Empty(t, run.Error)
			assert.Equal(t, cited, textOf(steps), "the citation is of an entity that the run read")
		}
		for _, request := range w.script.Requests() {
			assert.Contains(t, allText(&request), "get_run_digest")
			assert.Contains(t, allText(&request), "github/merge")
		}
	}
}

func TestInvalidRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	for _, req := range []*Request{
		{Message: " \n", Mode: ModeFast},
		{Message: strings.Repeat("x", maxMessage+1), Mode: ModeFast},
		{Message: "Why?", Mode: "turbo"},
		{Message: "Why?", Mode: ModeFast, Focus: Focus{SpanID: "s1"}},
	} {
		_, err := w.Start(ctx, w.project.ID, w.thread.ID, req)
		require.ErrorIs(t, err, ErrInvalidRequest)
	}
	for _, create := range []struct {
		scope string
		id    uuid.UUID
		title string
	}{
		{scope: ScopeTrace}, {scope: ScopeProject, id: uuid.New()}, {scope: "galaxy"}, {scope: ScopeProject, title: "two\nlines"},
	} {
		_, err := w.CreateThread(ctx, w.project.ID, create.scope, create.id, create.title)
		require.ErrorIs(t, err, ErrInvalidRequest)
	}
	_, err := w.Start(ctx, w.project.ID, uuid.New(), fast("Why?"))
	require.ErrorIs(t, err, store.ErrNotFound)
}

// The tools block holds every read-only tool and no other, and is the same each time.
func TestToolsetIsReadOnlyAndStable(t *testing.T) {
	t.Parallel()
	set := fullPrompt().tools
	require.NotEmpty(t, set)
	for _, tool := range set {
		known, ok := tools.Lookup(tool.Name)
		require.True(t, ok)
		assert.True(t, known.ReadOnly)
	}
	p := fullPrompt()
	t.Logf("the system prompt and the tools block have %d bytes", p.size())
}

// The model gets the argument mode only while the semantic search is on: without it, a call
// with mode fails, and the argument takes room in a small context window.
func TestTheSearchModeNeedsTheSemanticSearch(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{false, true} {
		w := newWorld(t, llmtest.Turn{Text: []string{"It failed."}})
		w.models.model.Semantic = on
		w.ask(t, fast("Why did it fail?"))

		withMode := []string{}
		for _, tool := range w.script.Requests()[0].Tools {
			var schema struct{ Properties map[string]any }
			require.NoError(t, json.Unmarshal(tool.InputSchema, &schema))
			if _, ok := schema.Properties["mode"]; ok {
				withMode = append(withMode, tool.Name)
			}
		}
		want := []string{}
		if on {
			want = []string{"search_spans", "search_traces"}
		}
		assert.ElementsMatch(t, want, withMode)
	}
}

// A run can end while a client starts to watch it. The channel of a run that was active
// must still close, or the client's stream stays open after the last event.
func TestWatchSeesTheEndOfARun(t *testing.T) {
	runner := NewRunner(nil, nil, nil, nil)
	for range 20_000 {
		job := &run{record: store.AIRun{ID: uuid.New(), ThreadID: uuid.New()}, changed: make(chan struct{}), done: make(chan struct{})}
		require.NoError(t, runner.admit(job))
		go runner.release(job)
		changed, active := runner.Watch(job.record.ID)
		<-job.done
		if !active {
			continue
		}
		select {
		case <-changed:
		default:
			t.Fatal("the run ended and its channel is open")
		}
	}
}

// A thread keeps text of each trace that its tools read. It goes with the first of them
// that is deleted, also when the result names no trace.
func TestAThreadGoesWithATraceThatItRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	trace := testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: w.project.ID, TraceID: testutil.UniqueID("trace")})
	call := llmtest.Call("get_span", fmt.Sprintf(`{"id":%q,"span_uuid":%q}`, trace.ID, uuid.New()))
	w.script = llmtest.New(llmtest.Turn{ToolCalls: []llm.ToolCall{call}}, llmtest.Turn{Text: []string{"It holds a card."}})
	w.models.model.Provider = w.script
	w.api.HandleFunc("GET /api/traces/{id}/spans/{span_uuid}/payload", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusOK, map[string]any{"text": "card 4f1d"})
	})
	_, steps := w.ask(t, fast("What is in the span?"))
	require.Len(t, ofKind(steps, KindTool), 1)

	w.exec("DELETE FROM traces WHERE id = $1", trace.ID.String())
	_, err := w.store.GetAIThread(context.Background(), store.BoundScope(w.project.ID), w.thread.ID)
	assert.ErrorIs(t, err, store.ErrNotFound)
}

// A run whose thread went with a trace keeps its place among the active runs. The user can
// still end it, and nobody can from another project.
func TestARunWithoutAThreadEnds(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*world, uuid.UUID, uuid.UUID) error{
		"cancel": func(w *world, project, run uuid.UUID) error {
			_, err := w.Cancel(context.Background(), project, run)
			return err
		},
		"delete the thread": func(w *world, project, _ uuid.UUID) error {
			return w.DeleteThread(context.Background(), project, w.thread.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, llmtest.Turn{Text: []string{"It failed."}, Hold: make(chan struct{})})
			run := w.start(t, fast("Why?"))
			require.Eventually(t, func() bool { return len(w.script.Requests()) == 1 }, 10*time.Second, time.Millisecond)
			w.exec("DELETE FROM ai_threads WHERE id = $1", w.thread.ID.String())

			require.ErrorIs(t, end(w, uuid.New(), run.ID), store.ErrNotFound)
			_, active := w.Watch(run.ID)
			assert.True(t, active)
			require.ErrorIs(t, end(w, w.project.ID, run.ID), store.ErrNotFound)
			_, active = w.Watch(run.ID)
			assert.False(t, active)
		})
	}
}

func TestSourcesOf(t *testing.T) {
	t.Parallel()
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	refs := []tools.Ref{
		{Kind: "trace", ID: a.String()}, {Kind: "span", TraceID: a.String(), ID: "s1"},
		{Kind: "run", TraceID: b.String(), ID: uuid.NewString()}, {Kind: "session", ID: c.String()},
	}
	args := fmt.Sprintf(`{"id":%q,"limit":3,"q":"card"}`, d)
	assert.Equal(t, []uuid.UUID{a, b, c, d}, sourcesOf(json.RawMessage(args), refs))
	assert.Empty(t, sourcesOf(json.RawMessage(`[]`), nil))
}
