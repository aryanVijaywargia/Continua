package mcpserver_test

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

	"github.com/continua-ai/continua/internal/ai/redact"
	"github.com/continua-ai/continua/internal/ai/redact/redacttest"
	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/mcpserver"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
	"github.com/continua-ai/continua/internal/tools"
)

const (
	// cutStep is the distance between the cuts of a secret. With it, one of them leaves 8
	// characters or more of a longer secret.
	cutStep = 4
	// mark is the word that find and the searches look for.
	mark = "MARK"
)

// filler returns n characters that end in a space, with i short words at the start, so a
// cut that counts words moves too.
func filler(n, i int) string {
	words := strings.Repeat("w ", min(i, max(n-1, 0)/2))
	if n <= len(words) {
		return words
	}
	return words + strings.Repeat("x", n-len(words)-1) + " "
}

// seedCuts returns a session of two failed traces for the case. Each span moves the secret by
// cutStep, across the place where a tool cuts its name, its error message, and the text
// before and after mark in its payloads.
func seedCuts(c *redacttest.Case, t0 time.Time) *ingest.IngestRequest {
	batch := &ingest.IngestRequest{BatchKey: c.Name}
	session := c.Name + " " + c.In
	for _, id := range []string{"a", "b"} {
		id += " " + c.Name
		batch.Traces = append(batch.Traces, ingest.TraceInput{
			TraceID: id, SessionID: &session, Name: testutil.StrPtr(mark + " " + c.In), UserID: &c.In, Tags: []string{c.In},
			SessionContext: ingest.SessionContextInput{Metadata: map[string]any{"text": c.In}},
			Input:          c.In, Output: map[string]any{"text": c.In}, Metadata: map[string]any{c.In: c.In},
			Status: testutil.StrPtr("failed"), StartTime: &t0, EndTime: testutil.Ptr(t0.Add(time.Second)),
		})
		for i := 0; i*cutStep <= len(c.In); i++ {
			shown := i * cutStep
			span := ingest.SpanInput{
				TraceID: id, SpanID: fmt.Sprint(id, i), Type: testutil.StrPtr("tool"), Status: testutil.StrPtr("failed"), StartTime: t0,
				// The first spans to fail are the ones that the digest shows.
				EndTime:       testutil.Ptr(t0.Add(time.Duration(i) * time.Millisecond)),
				Name:          filler(97-shown, i%12) + c.In,
				StatusMessage: testutil.StrPtr(mark + " " + filler(112-shown, i%12) + c.In),
				Input:         mark + " " + filler(79-shown, 0) + c.In,
				Output:        c.In + " " + filler(79-len(c.In)+shown, 0) + mark,
			}
			if json.Valid([]byte(c.In)) {
				span.Metadata = map[string]any{"doc": json.RawMessage(c.In)}
			}
			batch.Spans = append(batch.Spans, span)
			batch.Events = append(batch.Events, ingest.EventInput{
				TraceID: id, SpanID: span.SpanID, EventType: testutil.StrPtr("decision"), EventTs: &t0,
				Message: &c.In, Payload: map[string]any{"text": c.In},
			})
		}
	}
	return batch
}

// cutRun returns a failed run of the case, which moves the secret as seedCuts does. The
// digest shows the last 6 steps and the first ones to fail.
func cutRun(c *redacttest.Case) (*journal.Run, []journal.Step) {
	var steps []journal.Step
	for shown := 0; shown <= len(c.In); shown += cutStep {
		steps = append(steps, journal.Step{
			Kind: journal.StepKindTool, Tool: testutil.StrPtr(filler(97-shown, 0) + c.In), Effect: journal.StepEffectRead,
			Status: journal.StepStatusFailed, Error: testutil.StrPtr(filler(117-shown, 0) + c.In), Attempt: 1,
			UndoState: journal.UndoStateNone, SpanID: fmt.Sprint("step ", shown),
		})
	}
	return &journal.Run{
		Origin: journal.RunOriginSDK, Name: filler(90, 0) + c.In, Status: journal.RunStatusFailed, Mode: journal.RunModeLive,
		Error: testutil.StrPtr(filler(110, 0) + c.In),
	}, steps
}

// decoded returns the text of every string in a result, as the model reads it, after the
// result itself.
func decoded(t *testing.T, result string) string {
	t.Helper()
	var root any
	require.NoError(t, json.Unmarshal([]byte(result), &root))
	texts := []string{result}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			texts = append(texts, x)
		case []any:
			for _, item := range x {
				walk(item)
			}
		case map[string]any:
			for key, item := range x {
				texts = append(texts, key)
				walk(item)
			}
		}
	}
	walk(root)
	return strings.Join(texts, "\x00")
}

// No tool shows a part of a secret, wherever the tool cuts or marks the text around it: the
// secret goes before the cut (#698). A new tool of the registry runs here without a change.
func TestNoCutShowsAPartOfASecret(t *testing.T) {
	s := testutil.NewStore(t)
	service := ingest.NewService(s, ingest.NewProcessor(s))
	runs := testutil.Journal(s)
	router := api.NewInProcessRouter(api.NewReadServer(s, runs), middleware.NewLocalProjectResolver(s))
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i := range redacttest.Corpus {
		c := &redacttest.Corpus[i]
		if c.Part(redact.New().Redact("text "+c.In)) != "" {
			continue // Only a whole JSON document shows that this value is a secret.
		}
		t.Run(c.Name, func(t *testing.T) {
			ctx := context.Background()
			project := testutil.CreateProject(t, s)
			resp, err := service.Ingest(ctx, project.ID, seedCuts(c, t0))
			require.NoError(t, err)
			require.Empty(t, resp.Errors)
			first := testutil.TraceByExternalID(t, s, project.ID, "a "+c.Name)
			spans, err := s.ListSpanSummariesByTrace(ctx, store.BoundScope(project.ID), first.ID)
			require.NoError(t, err)
			runID := uuid.Nil
			if runs != nil {
				run, steps := cutRun(c)
				run.ProjectID, run.TraceID = project.ID, first.ID
				runID = testutil.CreateRun(t, runs, run, steps...).ID
			}
			w := &world{
				runs:   runs,
				source: mcpserver.Source{Router: router, ProjectID: project.ID, Redact: true},
				args: map[string]any{
					"/api/traces/": first.ID, "/api/sessions/": *first.SessionID, "/v1/runs/": runID, "span_uuid": spans[0].ID,
					"baseline_trace_id": first.ID, "candidate_trace_id": testutil.TraceByExternalID(t, s, project.ID, "b "+c.Name).ID,
					"pattern": mark, "query": mark,
					"entity": "spans", "measures": []string{"count"}, "start_time_from": t0, "start_time_to": t0.Add(time.Hour),
				},
			}
			client := w.connect(t, mcpserver.Options{})
			dispatcher := tools.NewDispatcher(router, tools.Redact(redact.New().Redact))
			run := func(tool *tools.Tool, args map[string]any) string {
				t.Helper()
				raw, err := json.Marshal(args)
				require.NoError(t, err)
				direct, err := dispatcher.Call(ctx, project.ID, tool.Name, raw)
				require.NoError(t, err)
				assert.Empty(t, c.Part(decoded(t, string(direct))), "%s %v: %s", tool.Name, args, direct)

				text, isError := call(t, client, tool.Name, args)
				require.False(t, isError, text)
				assert.Empty(t, c.Part(decoded(t, text)), "%s %v over MCP: %s", tool.Name, args, text)
				if len(tool.Untrusted) > 0 {
					text, isError = call(t, client, tool.Name, with(args, "include_payload", true))
					require.False(t, isError, text)
					assert.Empty(t, c.Part(decoded(t, text)), "%s %v with payloads: %s", tool.Name, args, text)
				}
				return text
			}
			for _, served := range w.tools() {
				tool := &served
				args := w.argsFor(t, tool)
				if tool.Name == "aggregate" {
					args["group_by"] = []string{"name"}
				}
				text := run(tool, args)
				if tool.Name == "find_in_trace" || tool.Name == "search_spans" || tool.Name == "search_traces" {
					assert.Contains(t, text, mark, tool.Name)
				}
			}

			getSpan, _ := tools.Lookup("get_span")
			args := func(offset any, maxChars int) map[string]any {
				return map[string]any{"id": first.ID, "span_uuid": spans[len(spans)/2].ID, "offset": offset, "max_chars": maxChars}
			}
			window := func(offset any, maxChars int) (text string, next any) {
				t.Helper()
				var result map[string]any
				require.NoError(t, json.Unmarshal([]byte(run(getSpan, args(offset, maxChars))), &result))
				return result["text"].(map[string]any)["text"].(string), result["next_offset"]
			}
			whole, _ := window(0, 10000)
			const size = 5 * cutStep
			for start := 0; start < size; start += cutStep {
				head, next := window(0, max(start, 1))
				var read strings.Builder
				read.WriteString(head)
				for next != nil {
					var text string
					text, next = window(next, size)
					read.WriteString(text)
				}
				assert.Equal(t, whole, read.String(), "the windows give the text once")
			}
		})
	}
}

// A rate whose digits pass for a card number stays, as a number and in text.
func TestRedactionKeepsRates(t *testing.T) {
	s := testutil.NewStore(t)
	project := testutil.CreateProject(t, s)
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	const rate, average = 6.0 / 11, 512.6722222222222
	_, err := ingest.NewService(s, ingest.NewProcessor(s)).Ingest(context.Background(), project.ID, &ingest.IngestRequest{
		BatchKey: "rates", Traces: []ingest.TraceInput{{TraceID: "t", StartTime: &start}},
		Spans: []ingest.SpanInput{{
			TraceID: "t", SpanID: "s", Name: "rates", StartTime: start, Input: map[string]any{"rate": rate, "average": average},
			Output: fmt.Sprintf("rate %v, average %v, card 4111111111111111", rate, average),
		}},
	})
	require.NoError(t, err)
	w := &world{source: mcpserver.Source{
		Router: api.NewInProcessRouter(api.NewServer(s, nil), middleware.NewLocalProjectResolver(s)), ProjectID: project.ID, Redact: true,
	}}
	trace := testutil.TraceByExternalID(t, s, project.ID, "t")
	spans, err := s.ListSpanSummariesByTrace(context.Background(), store.BoundScope(project.ID), trace.ID)
	require.NoError(t, err)
	text, isError := call(t, w.connect(t, mcpserver.Options{}), "get_span", map[string]any{
		"id": trace.ID, "span_uuid": spans[0].ID, "include_payload": true,
	})
	require.False(t, isError, text)
	assert.Equal(t, 2, strings.Count(text, fmt.Sprint(rate)), text)
	assert.Equal(t, 2, strings.Count(text, fmt.Sprint(average)), text)
	assert.Contains(t, text, "card [CARD_1]")
}
