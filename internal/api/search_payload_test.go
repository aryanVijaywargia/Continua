package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

// The tests of the search of payload text (#624).

// seedPayload adds a trace with a span that has the input and output.
func (w *semanticWorld) seedPayload(t *testing.T, name, input, output string) {
	t.Helper()
	trace := testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: w.project, TraceID: "t-" + name, Name: &name})
	testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
		ProjectID: w.project, TraceID: trace.ID, SpanID: "s-" + name, Name: name, Type: "llm", Status: "completed",
		Level: "default", StartTime: trace.ServerReceivedAt, Input: json.RawMessage(input), Output: json.RawMessage(output),
	})
}

// payloadHits returns the names and snippets of the hits of a search of payload text.
func (w *semanticWorld) payloadHits(t *testing.T, query string) (hits map[string]string, coverage float64) {
	t.Helper()
	resp := searched[SpanSearchResponse](t, w, "/api/spans/search", `{"query":"`+query+`","in_payloads":true}`)
	require.NotNil(t, resp.IndexCoverage)
	hits = map[string]string{}
	for i := range resp.Spans {
		hits[resp.Spans[i].Name] = deref(resp.Spans[i].Snippet)
	}
	return hits, *resp.IndexCoverage
}

// The search finds words of the input and output, and only there. A project that redacts
// has its redacted text in the index, and one that stops redacting gets an index of the
// whole text.
func TestPayloadSearch(t *testing.T) {
	w := newSemanticWorld(t)
	w.seedPayload(t, "charge", `{"prompt":"refund the order of ann@example.com\nSecond line \u003cb\u003ebold"}`, `"the bank declined"`)
	w.seedPayload(t, "lookup", `"find the order"`, `"none"`)

	hits, coverage := w.payloadHits(t, "refund")
	assert.Equal(t, map[string]string{
		"charge": "prompt\n«refund» the order of [EMAIL_1]\nSecond line <b>bold\nthe bank…",
	}, hits, "the words of the JSON document, with its escapes decoded")
	assert.Equal(t, 1.0, coverage)
	for _, word := range []string{"second", "bold", "prompt"} {
		hits, _ = w.payloadHits(t, word)
		assert.Contains(t, hits, "charge", word)
	}
	hits, _ = w.payloadHits(t, "email")
	assert.Empty(t, hits, "a placeholder has no words")
	hits, _ = w.payloadHits(t, "order")
	assert.Len(t, hits, 2)
	hits, _ = w.payloadHits(t, "declined bank")
	assert.Contains(t, hits, "charge", "the output counts, and every word must match")
	hits, _ = w.payloadHits(t, "ann")
	assert.Empty(t, hits, "the index holds the redacted text")
	hits, _ = w.payloadHits(t, "charge")
	assert.Empty(t, hits, "the name is not payload text")

	status, answer := w.call(t, http.MethodPut, "/api/ai/settings", `{"redact":false}`, nil)
	require.Equal(t, http.StatusOK, status, answer)
	hits, coverage = w.payloadHits(t, "ann")
	assert.Equal(t, 1.0, coverage)
	assert.Contains(t, hits["charge"], "«ann»@example.com")
}

func TestPayloadSearchErrors(t *testing.T) {
	w := newSemanticWorld(t)
	w.seedPayload(t, "charge", `"refund"`, `"declined"`)
	expect := func(status int, code, body string) {
		t.Helper()
		got, answer := w.call(t, http.MethodPost, "/api/spans/search", body, nil)
		assert.Equal(t, status, got, answer)
		assert.Contains(t, answer, `"`+code+`"`)
	}
	expect(http.StatusBadRequest, "invalid_request", `{"query":"refund","in_payloads":true,"mode":"semantic"}`)
	expect(http.StatusBadRequest, "invalid_request", `{"query":" ","in_payloads":true}`)

	// A store without a payload index, as the Postgres store is.
	w.url = startAIServer(t, struct{ store.Store }{w.store})
	expect(http.StatusNotImplemented, "payload_search_unsupported", `{"query":"refund","in_payloads":true}`)
	expect(http.StatusOK, "spans", `{"query":"charge"}`)
}

// An MCP client gets redacted snippets when it asks for payload text, and cannot search for
// a secret.
func TestPayloadSearchOverMCP(t *testing.T) {
	w := newSemanticWorld(t)
	w.seedPayload(t, "charge", `"refund for ann@example.com"`, `"declined"`)
	client := connectMCP(t, w.url+"/v1/mcp?project_id="+w.project.String(), withHeaders{})
	call := func(query string, withPayloads bool) (string, bool) {
		result, err := client.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "search_spans", Arguments: map[string]any{"query": query, "in_payloads": true, "include_payload": withPayloads},
		})
		require.NoError(t, err)
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
	text, failed := call("refund", false)
	require.False(t, failed, text)
	assert.Contains(t, text, `"name":"charge"`)
	assert.Contains(t, text, `"omitted_payloads":["span.snippet"]`)
	assert.Contains(t, text, `"index_coverage":1`)
	text, failed = call("refund", true)
	require.False(t, failed, text)
	assert.Contains(t, text, "«refund» for [EMAIL_1]")
	text, failed = call("ann@example.com", true)
	assert.True(t, failed)
	assert.Contains(t, text, "secret or personal data")
}
