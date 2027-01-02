package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/llm/llmtest"
	"github.com/aryanvijaywargia/continua/internal/ingest"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
	"github.com/aryanvijaywargia/continua/internal/tools"
)

// tracesOf returns the traces of the project that the runs of the thread left. On a
// shared database other tests leave traces there too.
func tracesOf(t *testing.T, w *world, thread *store.AIThread) []store.TraceRead {
	t.Helper()
	ctx := context.Background()
	project, err := w.store.GetOrCreateProjectByName(ctx, TraceProject)
	require.NoError(t, err)
	traces, err := w.store.ListTraces(ctx, store.BoundScope(project.ID), 1000, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	var own []store.TraceRead
	for i := range traces {
		if traces[i].SessionExternalID != nil && *traces[i].SessionExternalID == thread.ID.String() {
			own = append(own, traces[i])
		}
	}
	return own
}

// A traced run leaves its turns and tool calls, with their tokens and sizes, and none of
// the text that it read or wrote.
func TestATracedRunLeavesATraceWithoutText(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t,
		llmtest.Turn{Usage: llm.Usage{InputTokens: 1200, OutputTokens: 30}, ToolCalls: []llm.ToolCall{
			llmtest.Call("list_spans", fmt.Sprintf(`{"id":%q}`, traceID)),
			llmtest.Call("jane_secret_tool", `{"q":"SECRET-ARGUMENT"}`),
		}},
		llmtest.Turn{Usage: llm.Usage{InputTokens: 1500, OutputTokens: 40}, Text: []string{"SECRET-ANSWER [[span:s1]]."}},
	)
	w.models.model.TraceRuns = true
	run, _ := w.ask(t, fast("SECRET-QUESTION?"))
	w.Stop() // The trace follows the end of the run.

	traces := tracesOf(t, w, &w.thread)
	require.Len(t, traces, 1)
	trace := &traces[0]
	assert.Equal(t, run.ID.String(), trace.TraceID)
	assert.Equal(t, "completed", trace.Status)
	assert.Equal(t, run.StartedAt.UnixMilli(), trace.StartTime.UnixMilli())
	spans, err := w.store.ListSpanSummariesByTrace(ctx, store.BoundScope(trace.ProjectID), trace.ID)
	require.NoError(t, err)

	type row struct {
		name, kind, status, parent string
		input, output              int64
	}
	rows := make([]row, 0, len(spans))
	stored, err := json.Marshal(trace)
	require.NoError(t, err)
	for i := range spans {
		span := &spans[i]
		rows = append(rows, row{
			name: span.Name, kind: span.Type, status: span.Status, parent: deref(span.ParentSpanID),
			input: deref(span.PromptTokens), output: deref(span.CompletionTokens),
		})
		assert.Nil(t, span.TotalCost, "the model APIs report no prices, so the cost is unknown")
		payload, err := w.store.GetSpanPayload(ctx, store.BoundScope(trace.ProjectID), trace.ID, span.ID)
		require.NoError(t, err)
		text, err := json.Marshal([]any{span, string(payload.Input), string(payload.Output), string(payload.Metadata)})
		require.NoError(t, err)
		stored = append(stored, text...)
	}
	assert.ElementsMatch(t, []row{
		{name: "investigate", kind: "agent", status: "completed"},
		{name: "turn 1", kind: "llm", status: "completed", parent: rootSpan, input: 1200, output: 30},
		{name: "list_spans", kind: "tool", status: "completed", parent: rootSpan},
		{name: "unknown tool", kind: "tool", status: "failed", parent: rootSpan},
		{name: "turn 2", kind: "llm", status: "completed", parent: rootSpan, input: 1500, output: 40},
	}, rows)
	for _, text := range []string{"SECRET", "secret", "card declined", "charge"} {
		assert.NotContains(t, string(stored), text)
	}
}

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

func TestRunsThatLeaveNoTrace(t *testing.T) {
	t.Parallel()
	t.Run("the setting is off", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, llmtest.Turn{Text: []string{"Done."}})
		w.ask(t, fast("Why?"))
		w.Stop()
		assert.Empty(t, tracesOf(t, w, &w.thread))
	})
	t.Run("a run about the traces of the runs", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		w := newWorld(t, llmtest.Turn{Text: []string{"Done."}})
		w.models.model.TraceRuns = true
		var err error
		w.project, err = w.store.GetOrCreateProjectByName(ctx, TraceProject)
		require.NoError(t, err)
		w.thread, err = w.CreateThread(ctx, w.project.ID, ScopeProject, uuid.Nil, "")
		require.NoError(t, err)
		w.ask(t, fast("Why?"))
		w.Stop()
		assert.Empty(t, tracesOf(t, w, &w.thread))
	})
}

// A run that failed leaves a failed trace, whose text does not repeat the error.
func TestAFailedRunLeavesAFailedTrace(t *testing.T) {
	t.Parallel()
	w := newWorld(t, llmtest.Turn{Err: &llm.APIError{StatusCode: 400, Message: "bad input: SECRET"}})
	w.models.model.TraceRuns = true
	w.ask(t, fast("Why?"))
	w.Stop()
	traces := tracesOf(t, w, &w.thread)
	require.Len(t, traces, 1)
	assert.Equal(t, "failed", traces[0].Status)
	spans, err := w.store.ListSpanSummariesByTrace(context.Background(), store.BoundScope(traces[0].ProjectID), traces[0].ID)
	require.NoError(t, err)
	require.Len(t, spans, 2)
	for i := range spans {
		assert.Equal(t, "failed", spans[i].Status)
		assert.NotContains(t, deref(spans[i].StatusMessage), "SECRET")
	}
}

// A cancelled run leaves a completed trace, whose cut turn says so.
func TestACancelledRunLeavesACompletedTrace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t, llmtest.Turn{Hold: blocked()})
	w.models.model.TraceRuns = true
	started := w.start(t, fast("Why?"))
	require.Eventually(t, func() bool { return len(w.script.Requests()) == 1 }, 10*time.Second, time.Millisecond)
	_, err := w.Cancel(ctx, w.project.ID, started.ID)
	require.NoError(t, err)
	w.Stop()
	traces := tracesOf(t, w, &w.thread)
	require.Len(t, traces, 1)
	assert.Equal(t, "completed", traces[0].Status)
	spans, err := w.store.ListSpanSummariesByTrace(ctx, store.BoundScope(traces[0].ProjectID), traces[0].ID)
	require.NoError(t, err)
	messages := map[string]string{}
	for i := range spans {
		assert.Equal(t, "completed", spans[i].Status, spans[i].Name)
		messages[spans[i].Name] = deref(spans[i].StatusMessage)
	}
	assert.Equal(t, map[string]string{"investigate": "", "turn 1": "The run was cancelled."}, messages)
}

// brokenProjects is a store that cannot find the project of the traces.
type brokenProjects struct{ store.Store }

func (brokenProjects) GetOrCreateProjectByName(context.Context, string) (store.Project, error) {
	panic("broken")
}

func TestAFailureOfTheTraceIsNotOneOfTheRun(t *testing.T) {
	t.Parallel()
	w := newWorld(t, llmtest.Turn{Text: []string{"Done."}})
	w.models.model.TraceRuns = true
	s := brokenProjects{w.store}
	w.Runner = NewRunner(s, w.models, w.api, ingest.NewService(s, ingest.NewProcessor(s)))
	t.Cleanup(w.Stop)
	run, _ := w.ask(t, fast("Why?"))
	w.Stop()
	assert.Equal(t, statusDone, run.Status)
}

// hangingProjects is a store that does not answer until the context ends.
type hangingProjects struct{ store.Store }

func (hangingProjects) GetOrCreateProjectByName(ctx context.Context, _ string) (store.Project, error) {
	<-ctx.Done()
	return store.Project{}, ctx.Err()
}

// A store that hangs holds the stop of the runner for traceStopWait, not saveTimeout.
func TestAHangingTraceDoesNotHoldTheStop(t *testing.T) {
	t.Parallel()
	w := newWorld(t, llmtest.Turn{Text: []string{"Done."}})
	w.models.model.TraceRuns = true
	s := hangingProjects{w.store}
	w.Runner = NewRunner(s, w.models, w.api, ingest.NewService(s, ingest.NewProcessor(s)))
	t.Cleanup(w.Stop)
	w.ask(t, fast("Why?"))
	start := time.Now()
	w.Stop()
	assert.Less(t, time.Since(start), saveTimeout/2)
}

// The answer can cite the session of the chat, which its narrative does not name.
func TestTheSessionOfTheChatIsEvidence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	session := testutil.UpsertSession(t, w.store, w.project.ID, "checkout-42", store.SessionContextParams{}).ID
	w.script = llmtest.New(llmtest.Turn{Text: []string{"See [[session:" + session.String() + "]]."}})
	w.models.model.Provider = w.script
	w.api.HandleFunc("GET /api/sessions/{id}/narrative", func(rw http.ResponseWriter, _ *http.Request) {
		answer(rw, http.StatusOK, map[string]any{"summary": map[string]any{}, "traces": []any{}})
	})
	var err error
	w.thread, err = w.CreateThread(ctx, w.project.ID, ScopeSession, session, "")
	require.NoError(t, err)
	run, steps := w.ask(t, fast("What happened?"))
	assert.Zero(t, run.BadCitations)
	assert.Equal(t, "See [[session:"+session.String()+"]].", textOf(steps))
	var cited []tools.Ref
	evidence := slices.IndexFunc(steps, func(step store.AIStep) bool { return step.Kind == KindEvidence })
	require.NotEqual(t, -1, evidence)
	require.NoError(t, json.Unmarshal(steps[evidence].EntityIDs, &cited))
	assert.Equal(t, []tools.Ref{{Kind: "session", ID: session.String(), Name: "checkout-42"}}, cited)
}

// The chat keeps the entities that were read or cited last when it has more than a
// follow-up can carry.
func TestTheLatestEntitiesOfALedger(t *testing.T) {
	t.Parallel()
	l := testLedger()
	l.add(l.latest(9)[:1]) // An answer cites the first one again.
	ids := make([]string, 0, 3)
	for _, ref := range l.latest(3) {
		ids = append(ids, ref.ID)
	}
	assert.Equal(t, []string{"to-[EMAIL_1]-x", "task[RETRY_2]", "t1"}, ids)
	assert.Len(t, l.latest(100), 9)
}
