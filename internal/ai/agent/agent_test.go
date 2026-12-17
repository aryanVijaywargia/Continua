package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/ai/llm/llmtest"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
	"github.com/continua-ai/continua/internal/tools"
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

// models gives out one model.
type models struct {
	model ai.Model
}

func (m *models) Model(context.Context, uuid.UUID, bool) (ai.Model, error) { return m.model, nil }

// world is a runner with a scripted model, a real store and a fake API for the tools.
type world struct {
	*Runner
	script  *llmtest.Provider
	models  *models
	api     *http.ServeMux
	project store.Project
	thread  store.AIThread
}

func newWorld(t *testing.T, turns ...llmtest.Turn) *world {
	t.Helper()
	s := testutil.NewStore(t)
	w := &world{
		script:  llmtest.New(turns...),
		api:     http.NewServeMux(),
		project: testutil.CreateProject(t, s),
	}
	// The name keeps the usage of one test apart from the others on a shared database.
	w.models = &models{model: ai.Model{Provider: w.script, ProviderName: "fake", Name: t.Name(), Remote: true}}
	w.Runner = NewRunner(s, w.models, w.api)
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
	assert.Equal(t, details{Mode: ModeFast, Provider: "fake", Model: t.Name(), Limits: &limits{4, 6, 40_000, 60}}, opened)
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
			llmtest.Call("list_spans", `{"id":"4f2`),
		}},
		llmtest.Turn{Text: []string{"I could not find it."}},
	)
	w.toolTimeout = 20 * time.Millisecond
	w.api.HandleFunc("GET /api/sessions", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	run, steps := w.ask(t, fast("Where is it?"))

	assert.Equal(t, statusDone, run.Status)
	assert.Equal(t, int64(4), run.ToolCalls)
	requests := w.script.Requests()
	require.Len(t, requests, 2)
	results := toolResults(&requests[1])
	require.Len(t, results, 5)
	for i, want := range []string{"Trace not found", "no tool has this name", "invalid tool arguments", "no answer in 20ms", "not a JSON object"} {
		assert.True(t, results[i].IsError)
		assert.Contains(t, results[i].Content, want)
	}
	calls := callsOf(&requests[1].Messages[1])
	assert.JSONEq(t, `{}`, string(calls[4].Input), "the cut arguments are replaced, so the request encodes")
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
// forbids their use.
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
		{name: "input tokens", reason: reasonInputTokens, limits: limits{100, 100, 50_000, 60}, calls: 1, input: 20_000, turns: 2},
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
				assert.NotEmpty(t, requests[i].Tools)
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
	w.limits[ModeFast] = limits{4, 6, 40_000, 0}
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
	used, err := w.store.AITokensOn(context.Background(), today())
	require.NoError(t, err)
	w.models.model.DailyTokenCap = used + 1_000_000

	run, steps := w.ask(t, fast("Why?"))
	assert.Equal(t, statusBudget, run.Status)
	assert.Equal(t, reasonDailyTokens, dataOf(t, &steps[len(steps)-1]).Reason)
	assert.Len(t, w.script.Requests(), 1)

	_, err = w.Start(context.Background(), w.project.ID, w.thread.ID, fast("And now?"))
	require.ErrorIs(t, err, ErrDailyCap)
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

// Past 60% of the window the results that the model has seen become stubs, and the
// reasoning goes with them.
func TestElisionReplacesSeenResults(t *testing.T) {
	t.Parallel()
	call := llmtest.Call("list_sessions", `{}`)
	w := newWorld(t,
		llmtest.Turn{ToolCalls: []llm.ToolCall{call}},
		llmtest.Turn{ToolCalls: []llm.ToolCall{call}},
		llmtest.Turn{Text: []string{"Done."}},
	)
	session := uuid.New()
	w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusOK, map[string]any{"sessions": []any{map[string]any{"id": session, "metadata": strings.Repeat("m", 14_000)}}})
	})
	w.script.Caps.ContextWindow = promptBytes()/bytesPerToken + 3000
	w.limits[ModeFast] = limits{4, 6, 1 << 40, 60}
	run, _ := w.ask(t, fast("Why?"))

	require.Equal(t, statusDone, run.Status, run.Error)
	requests := w.script.Requests()
	require.Len(t, requests, 3)
	assert.NotContains(t, allText(&requests[1]), `"elided":true`)
	var seen []llm.ToolResult
	for _, message := range requests[2].Messages[:len(requests[2].Messages)-1] {
		for _, part := range message.Parts {
			if result, ok := part.(llm.ToolResult); ok {
				seen = append(seen, result)
			}
		}
	}
	require.Len(t, seen, 1)
	var stub struct {
		Elided   bool
		Tool     string
		Entities []tools.Ref
	}
	require.NoError(t, json.Unmarshal([]byte(seen[0].Content), &stub), seen[0].Content)
	assert.True(t, stub.Elided)
	assert.Equal(t, "list_sessions", stub.Tool)
	assert.Equal(t, session.String(), stub.Entities[0].ID)
	assert.NotContains(t, toolResults(&requests[2])[0].Content, `"elided":true`, "the model has not seen the last result")
}

func TestElideDropsEveryReasoningPart(t *testing.T) {
	t.Parallel()
	thinking := llm.Reasoning{Data: json.RawMessage(`{"type":"thinking"}`)}
	before := []llm.Message{
		{Role: llm.RoleUser, Parts: []llm.Part{llm.Text{Text: "Why?"}}},
		{Role: llm.RoleAssistant, Parts: []llm.Part{thinking, llm.ToolCall{ID: "a"}}},
		{Role: llm.RoleUser, Parts: []llm.Part{llm.ToolResult{CallID: "a", Content: strings.Repeat("x", 3000)}}},
		{Role: llm.RoleAssistant, Parts: []llm.Part{thinking, llm.ToolCall{ID: "b"}}},
		{Role: llm.RoleUser, Parts: []llm.Part{llm.ToolResult{CallID: "b", Content: strings.Repeat("y", 3000)}}},
	}
	r := &run{
		model:         ai.Model{Provider: &llmtest.Provider{Caps: llm.Caps{ContextWindow: 1000}}},
		messages:      before,
		sent:          3,
		tokensPerByte: 1,
		past:          map[string]pastCall{"a": {tool: "get_trace"}, "b": {tool: "get_trace"}},
	}
	r.elide()
	for _, message := range r.messages {
		for _, part := range message.Parts {
			_, reasoning := part.(llm.Reasoning)
			assert.False(t, reasoning)
		}
	}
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
		answer(rw, http.StatusOK, map[string]any{"sessions": []any{map[string]any{"id": uuid.New(), "user_id": email}}})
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
	w.models.model.Remote = false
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
	set := toolset()
	require.NotEmpty(t, set)
	for _, tool := range set {
		known, ok := tools.Lookup(tool.Name)
		require.True(t, ok)
		assert.True(t, known.ReadOnly)
	}
	t.Logf("the system prompt and the tools block have %d bytes", promptBytes())
}

// A run can end while a client starts to watch it. The channel of a run that was active
// must still close, or the client's stream stays open after the last event.
func TestWatchSeesTheEndOfARun(t *testing.T) {
	runner := NewRunner(nil, nil, nil)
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
