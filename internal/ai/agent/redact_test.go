package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/agent"
	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/llm/llmtest"
	"github.com/aryanvijaywargia/continua/internal/ai/redact/redacttest"
	"github.com/aryanvijaywargia/continua/internal/api"
	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/ingest"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// redacting gives out one model that gets redacted data.
type redacting struct{ model ai.Model }

func (m redacting) Model(context.Context, uuid.UUID, bool) (ai.Model, error) { return m.model, nil }
func (m redacting) Recheck(context.Context, uuid.UUID, *ai.Model) error      { return nil }

// The tools of a run redact the text before the API cuts it: no request to the provider has
// a part of a secret, and the windows of a text join to the whole.
func TestRunShowsNoPartOfASecret(t *testing.T) {
	s := testutil.NewStore(t)
	service := ingest.NewService(s, ingest.NewProcessor(s))
	router := api.NewInProcessRouter(api.NewServer(s, nil), middleware.NewLocalProjectResolver(s))
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, c := range redacttest.Corpus {
		if c.Name != "Stripe key" && c.Name != "Amex" && c.Name != "email after a JSON escape" {
			continue // TestNoCutShowsAPartOfASecret runs the whole corpus through the dispatcher.
		}
		t.Run(c.Name, func(t *testing.T) {
			ctx := context.Background()
			project := testutil.CreateProject(t, s)
			message := strings.Repeat("x", 95) + " " + c.In
			_, err := service.Ingest(ctx, project.ID, &ingest.IngestRequest{
				BatchKey: c.Name, Traces: []ingest.TraceInput{{TraceID: "t", StartTime: &start}},
				Spans: []ingest.SpanInput{{
					TraceID: "t", SpanID: "s", Name: "call", Status: testutil.StrPtr("failed"), StatusMessage: &message, StartTime: start,
					Input: c.In + " " + strings.Repeat("x", 60) + " MARK " + strings.Repeat("x", 60) + " " + c.In,
				}},
			})
			require.NoError(t, err)
			trace := testutil.TraceByExternalID(t, s, project.ID, "t")
			spans, err := s.ListSpanSummariesByTrace(ctx, store.BoundScope(project.ID), trace.ID)
			require.NoError(t, err)

			calls := []llm.ToolCall{
				llmtest.Call("find_in_trace", fmt.Sprintf(`{"id":%q,"pattern":"MARK"}`, trace.ID)),
				llmtest.Call("search_spans", `{"query":"call"}`),
				llmtest.Call("get_trace_digest", fmt.Sprintf(`{"id":%q}`, trace.ID)),
			}
			for offset := 0; offset < 220; offset += 11 {
				calls = append(calls, llmtest.Call("get_span", fmt.Sprintf(`{"id":%q,"span_uuid":%q,"json_path":"input","offset":%d,"max_chars":11}`,
					trace.ID, spans[0].ID, offset)))
			}
			turns := make([]llmtest.Turn, 0, len(calls)+1)
			for _, call := range calls {
				turns = append(turns, llmtest.Turn{ToolCalls: []llm.ToolCall{call}})
			}
			script := llmtest.New(append(turns, llmtest.Turn{Text: []string{"Done."}})...)
			runner := agent.NewRunner(s, redacting{ai.Model{Provider: script, ProviderName: "fake", Name: t.Name(), Redact: true}}, router, service)
			t.Cleanup(runner.Stop)
			thread, err := runner.CreateThread(ctx, project.ID, agent.ScopeProject, uuid.Nil, "")
			require.NoError(t, err)
			run, err := runner.Start(ctx, project.ID, thread.ID, &agent.Request{Message: "Why?", Mode: agent.ModePro})
			require.NoError(t, err)
			require.Eventually(t, func() bool { _, active := runner.Watch(run.ID); return !active }, 10*time.Second, time.Millisecond)

			var windows strings.Builder
			requests := script.Requests()
			for _, message := range requests[len(requests)-1].Messages {
				for _, part := range message.Parts {
					result, ok := part.(llm.ToolResult)
					if !ok {
						continue
					}
					assert.Empty(t, c.Part(result.Content), result.Content)
					var window struct {
						Text struct{ Text string }
					}
					if json.Unmarshal([]byte(result.Content), &window) == nil {
						windows.WriteString(window.Text.Text)
					}
				}
			}
			assert.Equal(t, 1, strings.Count(windows.String(), "MARK"), windows.String())
		})
	}
}
