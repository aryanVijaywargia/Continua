package llm_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

// A turn with thinking, text and two parallel tool calls streams the text, then each
// call as its block ends, then the whole turn. The request caches after the tools, after
// the system prompt and at the end of the conversation, and forces no tool.
func TestAnthropicStreamsATurnWithParallelToolCalls(t *testing.T) {
	t.Parallel()
	srv, got := replayServer(t, http.StatusOK, "anthropic_tool_calls.sse")
	p := newProvider(t, "anthropic", srv.URL)

	stream, err := p.Stream(context.Background(), &llm.Request{
		System:   "You debug traces.",
		Messages: []llm.Message{userText("Why did trace 4f2a9c fail?")},
		Tools:    []llm.Tool{digestTool, spansTool},
	})
	require.NoError(t, err)
	events, err := collect(t, stream)
	require.NoError(t, err)

	req := <-got
	assert.Equal(t, "/v1/messages", req.path)
	assert.Equal(t, "test-key", req.header.Get("x-api-key"))
	assert.Equal(t, "2023-06-01", req.header.Get("anthropic-version"))
	assert.JSONEq(t, `{
		"model": "test-model",
		"max_tokens": 16000,
		"stream": true,
		"system": [{"type": "text", "text": "You debug traces.", "cache_control": {"type": "ephemeral"}}],
		"tools": [
			{"name": "get_trace_digest", "description": "Summarize a trace.",
			 "input_schema": {"type":"object","properties":{"trace_id":{"type":"string"}}}},
			{"name": "list_spans", "description": "List the spans of a trace.",
			 "input_schema": {"type":"object","properties":{"trace_id":{"type":"string"}}},
			 "cache_control": {"type": "ephemeral"}}
		],
		"messages": [{"role": "user", "content": [
			{"type": "text", "text": "Why did trace 4f2a9c fail?", "cache_control": {"type": "ephemeral"}}
		]}]
	}`, req.body)

	deltas, calls, turn := texts(events)
	assert.Equal(t, []string{"I'll read the digest", " and the spans."}, deltas)
	digestCall := llm.ToolCall{ID: "toolu_01A09q90qw90lq917835lq9", Name: "get_trace_digest", Input: json.RawMessage(`{"trace_id": "4f2a9c"}`)}
	spansCall := llm.ToolCall{ID: "toolu_01B7xq3Lk2rq8Hc6d0fVnPz4", Name: "list_spans", Input: json.RawMessage(`{"trace_id": "4f2a9c"}`)}
	assert.Equal(t, []llm.ToolCall{digestCall, spansCall}, calls)
	assert.Equal(t, llm.EventDone, events[len(events)-1].Type)
	assert.Equal(t, llm.Turn{
		Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
			llm.Reasoning{Source: "anthropic " + srv.URL + " test-model", Data: json.RawMessage(`{"signature":"EqQBCgIYAhIM1gbcDa9GJwZA2b3hGgxQ","thinking":"","type":"thinking"}`)},
			llm.Text{Text: "I'll read the digest and the spans."},
			digestCall,
			spansCall,
		}},
		Stop:  llm.StopToolUse,
		Usage: llm.Usage{InputTokens: 2212, CacheWriteTokens: 1800, OutputTokens: 96},
	}, turn)
}

// The next request sends the assistant turn back as it came, thinking block first, and
// the tool results as tool_result blocks.
func TestAnthropicSendsTheTurnBackInOrder(t *testing.T) {
	t.Parallel()
	srv, got := replayServer(t, http.StatusOK, "anthropic_tool_calls.sse")
	p := newProvider(t, "anthropic", srv.URL)
	thinking := llm.Reasoning{
		Source: "anthropic " + srv.URL + " test-model",
		Data:   json.RawMessage(`{"type":"thinking","thinking":"","signature":"EqQB"}`),
	}

	stream, err := p.Stream(context.Background(), &llm.Request{Messages: []llm.Message{
		userText("Why did trace 4f2a9c fail?"),
		{Role: llm.RoleAssistant, Parts: []llm.Part{
			thinking,
			llm.Text{Text: "Reading the digest."},
			llm.ToolCall{ID: "toolu_1", Name: "get_trace_digest", Input: json.RawMessage(`{"trace_id":"4f2a9c"}`)},
		}},
		{Role: llm.RoleUser, Parts: []llm.Part{
			llm.ToolResult{CallID: "toolu_1", Content: `{"status":"error"}`},
			llm.Text{Text: ""},
		}},
		{Role: llm.RoleAssistant, Parts: []llm.Part{llm.Text{Text: " \n"}, thinking}},
		userText("Go on."),
	}})
	require.NoError(t, err)
	_, err = collect(t, stream)
	require.NoError(t, err)

	var body struct {
		Messages json.RawMessage `json:"messages"`
	}
	require.NoError(t, json.Unmarshal([]byte((<-got).body), &body))
	assert.JSONEq(t, `[
		{"role": "user", "content": [{"type": "text", "text": "Why did trace 4f2a9c fail?"}]},
		{"role": "assistant", "content": [
			{"type": "thinking", "thinking": "", "signature": "EqQB"},
			{"type": "text", "text": "Reading the digest."},
			{"type": "tool_use", "id": "toolu_1", "name": "get_trace_digest", "input": {"trace_id": "4f2a9c"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_1", "content": "{\"status\":\"error\"}", "is_error": false},
			{"type": "text", "text": "Go on.", "cache_control": {"type": "ephemeral"}}
		]}
	]`, string(body.Messages))
}

func TestAnthropicReportsErrors(t *testing.T) {
	t.Parallel()
	request := &llm.Request{Messages: []llm.Message{userText("hi")}}

	t.Run("a rejected key fails the request", func(t *testing.T) {
		t.Parallel()
		srv, _ := replayServer(t, http.StatusUnauthorized, "anthropic_unauthorized.json")
		_, err := newProvider(t, "anthropic", srv.URL).Stream(context.Background(), request)
		var apiErr *llm.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, &llm.APIError{StatusCode: http.StatusUnauthorized, Message: "invalid x-api-key"}, apiErr)
	})

	t.Run("an error event ends the stream", func(t *testing.T) {
		t.Parallel()
		srv, _ := replayServer(t, http.StatusOK, "anthropic_overloaded.sse")
		stream, err := newProvider(t, "anthropic", srv.URL).Stream(context.Background(), request)
		require.NoError(t, err)
		events, err := collect(t, stream)
		assert.Equal(t, []llm.Event{{Type: llm.EventText, Text: "The"}}, events)
		var apiErr *llm.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, "overloaded_error: Overloaded", apiErr.Message)
	})

	t.Run("a stream cut before message_stop fails", func(t *testing.T) {
		t.Parallel()
		srv, _ := replayServer(t, http.StatusOK, "anthropic_cut.sse")
		stream, err := newProvider(t, "anthropic", srv.URL).Stream(context.Background(), request)
		require.NoError(t, err)
		_, err = collect(t, stream)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	})
}

// A turn without tool calls keeps the tools in the request, so the conversation stays
// valid and cached, and forbids their use.
func TestAnthropicForbidsToolCalls(t *testing.T) {
	t.Parallel()
	srv, got := replayServer(t, http.StatusOK, "anthropic_tool_calls.sse")
	stream, err := newProvider(t, "anthropic", srv.URL).Stream(context.Background(), &llm.Request{
		Messages: []llm.Message{userText("Answer now.")}, Tools: []llm.Tool{digestTool}, NoToolCalls: true,
	})
	require.NoError(t, err)
	require.NoError(t, stream.Close())

	var body struct {
		ToolChoice json.RawMessage   `json:"tool_choice"`
		Tools      []json.RawMessage `json:"tools"`
	}
	require.NoError(t, json.Unmarshal([]byte((<-got).body), &body))
	assert.JSONEq(t, `{"type": "none"}`, string(body.ToolChoice))
	assert.Len(t, body.Tools, 1)
}
