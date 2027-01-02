package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/llm/llmtest"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// counted is a scripted model that reports its input tokens as a real one does: one for 4
// bytes of the prompt, and one for dataBytes bytes of the messages.
type counted struct {
	*llmtest.Provider
	dataBytes float64
}

func (c *counted) tokens(req *llm.Request) int {
	p := prompt{system: req.System, tools: req.Tools}
	return p.size()/4 + int(float64(sizeOf(req.Messages))/c.dataBytes)
}

func (c *counted) Stream(ctx context.Context, req *llm.Request) (llm.Stream, error) {
	stream, err := c.Provider.Stream(ctx, req)
	return &countedStream{Stream: stream, tokens: c.tokens(req)}, err
}

type countedStream struct {
	llm.Stream
	tokens int
}

func (s *countedStream) Event() llm.Event {
	event := s.Stream.Event()
	if event.Type == llm.EventDone {
		event.Turn.Usage.InputTokens = s.tokens
	}
	return event
}

// large answers each tool of one trace with more than a small window has room for.
func large(w *world) {
	w.api = http.NewServeMux()
	w.router = w.api
	spans := make([]any, 100)
	for i := range spans {
		spans[i] = map[string]any{
			"id": uuid.New(), "trace_id": traceID, "span_id": fmt.Sprintf("s%d", i), "span_uuid": uuid.New(), "name": "charge", "snippet": "card declined",
		}
	}
	for route, body := range map[string]any{
		"GET /api/traces/{id}/digest":                    map[string]any{"trace": map[string]any{"id": traceID}, "failing_spans": spans},
		"GET /api/traces/{id}/spans":                     map[string]any{"spans": spans},
		"GET /api/traces/{id}/find":                      map[string]any{"matches": spans},
		"GET /api/traces/{id}/spans/{span_uuid}/payload": map[string]any{"text": strings.Repeat("card 4f1d declined; ", 2000)},
	} {
		w.api.HandleFunc(route, func(rw http.ResponseWriter, _ *http.Request) { answer(rw, http.StatusOK, body) })
	}
}

// looks are turns that search the trace and read a payload, one call at a time.
func looks(n int) []llmtest.Turn {
	turns := make([]llmtest.Turn, n)
	for i := range turns {
		call := llmtest.Call("find_in_trace", fmt.Sprintf(`{"id":%q,"pattern":"declined"}`, traceID))
		if i%2 == 1 {
			call = llmtest.Call("get_span", fmt.Sprintf(`{"id":%q,"span_uuid":%q}`, traceID, uuid.New()))
		}
		turns[i] = llmtest.Turn{Text: []string{"The card was declined."}, ToolCalls: []llm.ToolCall{call}}
	}
	return turns
}

// A run about a trace has tool calls with results of use, and room for the answer, also in
// the context window of a local model and with data that has many tokens for its size.
func TestARunHasRoomForToolCalls(t *testing.T) {
	t.Parallel()
	for _, window := range []int{smallWindow, 16_384, 32_768, 200_000} {
		for _, mode := range []string{ModeFast, ModePro} {
			for _, dataBytes := range []float64{1.6, 2.5} {
				t.Run(fmt.Sprintf("%s in %d tokens, %.1f bytes to a token", mode, window, dataBytes), func(t *testing.T) {
					t.Parallel()
					w := newWorld(t, looks(30)...)
					large(w)
					w.script.Caps.ContextWindow = window
					model := &counted{w.script, dataBytes}
					w.models.model.Provider = model
					run, _ := w.ask(t, &Request{Message: "Why did it fail?", Mode: mode, Focus: Focus{TraceID: traceID}})

					requests := w.script.Requests()
					var results []int
					for i := range requests {
						request := &requests[i]
						assert.LessOrEqual(t, model.tokens(request)+request.MaxTokens, window)
						assert.GreaterOrEqual(t, request.MaxTokens, 1000)
						assert.Equal(t, requests[0].Tools, request.Tools, "the tools stay the same")
						for _, result := range toolResults(request) {
							require.False(t, result.IsError, result.Content)
							results = append(results, len(result.Content))
						}
					}
					last := requests[len(requests)-1]
					assert.True(t, last.NoToolCalls)
					assert.LessOrEqual(t, run.InputTokens, w.limits[mode].InputTokens)
					useful := len(slices.DeleteFunc(slices.Clone(results), func(size int) bool { return size < 1000 }))
					if window < 32_768 || mode == ModePro {
						assert.GreaterOrEqual(t, useful, 2)
					} else {
						assert.Positive(t, useful, "large results can use up the input tokens of a fast run")
					}
					p := prompt{system: last.System, tools: last.Tools}
					t.Logf("%d tools, prompt %d bytes, %d calls with results of %v bytes, %d input tokens, %d tokens for the answer",
						len(last.Tools), p.size(), run.ToolCalls, results, run.InputTokens, last.MaxTokens)
				})
			}
		}
	}
}

// A small window has no room for everything that the user looks at. The first request fits
// all the same, with dense data, and keeps the selected span.
func TestAWideFocusFitsASmallWindow(t *testing.T) {
	t.Parallel()
	for _, window := range []int{4096, 6000, smallWindow, 12_000, 16_384} {
		t.Run(fmt.Sprintf("%d tokens", window), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, looks(6)...)
			large(w)
			w.api.HandleFunc("GET /api/sessions/{id}/narrative", func(rw http.ResponseWriter, _ *http.Request) {
				answer(rw, http.StatusOK, map[string]any{"session": strings.Repeat("7f", 5000)})
			})
			trace := testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: w.project.ID, TraceID: testutil.UniqueID("trace")})
			testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
				ProjectID: w.project.ID, TraceID: trace.ID, SpanID: "s1", Name: "charge", Type: "tool", Status: "failed", Level: "default", StartTime: time.Now(),
			})
			w.script.Caps.ContextWindow = window
			model := &counted{w.script, 1.55}
			w.models.model.Provider = model
			run, _ := w.ask(t, &Request{
				Message: strings.Repeat("7f", 200), Mode: ModeFast, Focus: Focus{TraceID: trace.ID, SpanID: "s1", SessionID: uuid.New()},
			})
			assert.Empty(t, run.Error)
			requests := w.script.Requests()
			for i := range requests {
				assert.LessOrEqual(t, model.tokens(&requests[i])+requests[i].MaxTokens, window)
			}
			assert.Contains(t, allText(&requests[0]), "That is the selected span")
		})
	}
}

// New results can have twice as many tokens for their size as all before them. A fast run
// still keeps its input token limit, whatever the size of the results.
func TestDenseResultsKeepTheInputTokenLimit(t *testing.T) {
	t.Parallel()
	for size := 2000; size <= 24_000; size += 2000 {
		t.Run(fmt.Sprintf("%d bytes", size), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, looks(6)...)
			large(w)
			w.router = http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				answer(rw, http.StatusOK, map[string]any{"text": strings.Repeat("7", size)})
			})
			w.models.model.Provider = &counted{w.script, 1.6}
			run, _ := w.ask(t, fast(strings.Repeat("Why did the card fail? ", size/100)))
			assert.Empty(t, run.Error)
			assert.Positive(t, run.ToolCalls)
			assert.LessOrEqual(t, run.InputTokens, w.limits[ModeFast].InputTokens)
		})
	}
}

// A small context window gets a few tools, by what the user looks at. The semantic search,
// which adds an argument to tools that only a large window has, does not change them.
func TestPromptFor(t *testing.T) {
	t.Parallel()
	names := func(p prompt) []string {
		out := make([]string, len(p.tools))
		for i, tool := range p.tools {
			out[i] = tool.Name
		}
		return out
	}
	trace, session, engineRun := Focus{TraceID: uuid.New()}, Focus{SessionID: uuid.New()}, Focus{RunID: uuid.New()}
	for _, tc := range []struct {
		name  string
		caps  llm.Caps
		focus Focus
		tools []string
	}{
		{"a trace", llm.Caps{Tools: true, ContextWindow: smallWindow}, trace, []string{"find_in_trace", "get_span", "list_spans"}},
		{"a session", llm.Caps{Tools: true, ContextWindow: smallWindow}, session, []string{"find_in_trace", "get_span", "get_trace_digest", "list_spans", "list_traces"}},
		{"an engine run", llm.Caps{Tools: true, ContextWindow: smallWindow}, engineRun, []string{"find_in_trace", "get_span", "get_trace_digest", "list_spans"}},
		{"a trace and its engine run", llm.Caps{Tools: true, ContextWindow: smallWindow}, Focus{TraceID: uuid.New(), RunID: uuid.New()}, []string{"find_in_trace", "get_span", "get_trace_digest", "list_spans"}},
		{"the project", llm.Caps{Tools: true, ContextWindow: 16_384}, Focus{}, []string{"find_in_trace", "get_span", "get_trace_digest", "list_spans", "list_traces"}},
		{"no tools", llm.Caps{ContextWindow: smallWindow}, trace, []string{}},
		{"a large window", llm.Caps{Tools: true, ContextWindow: 32_768}, trace, names(fullPrompt())},
	} {
		p := promptFor(tc.caps, tc.focus, false)
		assert.Equal(t, tc.tools, names(p), tc.name)
		assert.Equal(t, tc.caps.ContextWindow < 32_768, p.system == compactSystemPrompt, tc.name)
		if tc.caps.ContextWindow == smallWindow {
			assert.Less(t, p.size(), 7500, tc.name)
		}
		semantic := promptFor(tc.caps, tc.focus, true)
		if tc.caps.ContextWindow < 32_768 {
			assert.Equal(t, p, semantic, tc.name)
		} else {
			assert.Equal(t, semanticPrompt(), semantic, tc.name)
		}
	}

	p := promptFor(llm.Caps{Tools: true, ContextWindow: smallWindow}, Focus{}, false)
	var schema struct {
		Type       string
		Properties map[string]json.RawMessage
	}
	require.NoError(t, json.Unmarshal(p.tools[4].InputSchema, &schema))
	assert.Equal(t, "object", schema.Type)
	assert.Len(t, schema.Properties, len(listTracesArgs))
}
