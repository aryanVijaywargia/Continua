package llm_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

// OpenAI sends each tool call in pieces keyed by index. The calls go out when
// finish_reason arrives, and the usage of the last chunk lands in the turn.
func TestOpenAIStreamsATurnWithParallelToolCalls(t *testing.T) {
	t.Parallel()
	srv, got := replayServer(t, http.StatusOK, "openai_tool_calls.sse")
	p := newProvider(t, "openai", srv.URL+"/v1")

	stream, err := p.Stream(context.Background(), &llm.Request{
		System:    "You debug traces.",
		Messages:  []llm.Message{userText("Why did trace 4f2a9c fail?")},
		Tools:     []llm.Tool{digestTool},
		MaxTokens: 512,
	})
	require.NoError(t, err)
	events, err := collect(t, stream)
	require.NoError(t, err)

	req := <-got
	assert.Equal(t, "/v1/chat/completions", req.path)
	assert.Equal(t, "Bearer test-key", req.header.Get("Authorization"))
	assert.JSONEq(t, `{
		"model": "test-model",
		"stream": true,
		"stream_options": {"include_usage": true},
		"max_completion_tokens": 512,
		"messages": [
			{"role": "system", "content": "You debug traces."},
			{"role": "user", "content": "Why did trace 4f2a9c fail?"}
		],
		"tools": [{"type": "function", "function": {"name": "get_trace_digest", "description": "Summarize a trace.",
			"parameters": {"type":"object","properties":{"trace_id":{"type":"string"}}}}}]
	}`, req.body)

	deltas, calls, turn := texts(events)
	assert.Equal(t, []string{"Checking the", " trace."}, deltas)
	digestCall := llm.ToolCall{ID: "call_DdmO9pD3xa9XTPNJ32zg2hcA", Name: "get_trace_digest", Input: json.RawMessage(`{"trace_id":"4f2a9c"}`)}
	spansCall := llm.ToolCall{ID: "call_ABJ8yLwPq4jX4wR2mG7cF1sT", Name: "list_spans", Input: json.RawMessage(`{"trace_id":"4f2a9c"}`)}
	assert.Equal(t, []llm.ToolCall{digestCall, spansCall}, calls)
	assert.Equal(t, llm.Turn{
		Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{llm.Text{Text: "Checking the trace."}, digestCall, spansCall}},
		Stop:    llm.StopToolUse,
		Usage:   llm.Usage{InputTokens: 2212, CacheReadTokens: 1792, OutputTokens: 61},
	}, turn)
}

// Ollama sends a whole tool call in one chunk and may finish the turn as "stop". A
// local server gets max_tokens and no Authorization header without a key.
func TestOpenAIReadsAnOllamaToolCall(t *testing.T) {
	t.Parallel()
	srv, got := replayServer(t, http.StatusOK, "ollama_tool_call.sse")
	p, err := llm.New(&llm.Config{Provider: "ollama", BaseURL: srv.URL + "/v1", Model: "qwen3:8b"})
	require.NoError(t, err)

	stream, err := p.Stream(context.Background(), &llm.Request{Messages: []llm.Message{userText("Digest 4f2a9c.")}, MaxTokens: 256})
	require.NoError(t, err)
	events, err := collect(t, stream)
	require.NoError(t, err)

	req := <-got
	assert.Empty(t, req.header.Get("Authorization"))
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(req.body), &body))
	assert.InDelta(t, 256, body["max_tokens"], 0)
	assert.NotContains(t, body, "tools")

	_, calls, turn := texts(events)
	call := llm.ToolCall{ID: "call_9vk3c2rx", Name: "get_trace_digest", Input: json.RawMessage(`{"trace_id":"4f2a9c"}`)}
	assert.Equal(t, []llm.ToolCall{call}, calls)
	assert.Equal(t, llm.Turn{
		Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{call}},
		Stop:    llm.StopToolUse,
		Usage:   llm.Usage{InputTokens: 318, OutputTokens: 24},
	}, turn)
}

// Tool results become "tool" messages right after the assistant message that made the
// calls, and reasoning stays out.
func TestOpenAISendsToolResultsAsToolMessages(t *testing.T) {
	t.Parallel()
	srv, got := replayServer(t, http.StatusOK, "ollama_tool_call.sse")
	p := newProvider(t, "openrouter", srv.URL+"/api/v1")

	stream, err := p.Stream(context.Background(), &llm.Request{Messages: []llm.Message{
		userText("Why did trace 4f2a9c fail?"),
		{Role: llm.RoleAssistant, Parts: []llm.Part{
			llm.Reasoning{Data: json.RawMessage(`{"type":"thinking","thinking":"","signature":"x"}`)},
			llm.ToolCall{ID: "call_1", Name: "get_trace_digest", Input: json.RawMessage(`{"trace_id":"4f2a9c"}`)},
			llm.ToolCall{ID: "call_2", Name: "list_spans", Input: json.RawMessage(`{}`)},
		}},
		{Role: llm.RoleUser, Parts: []llm.Part{
			llm.ToolResult{CallID: "call_1", Content: "digest"},
			llm.ToolResult{CallID: "call_2", Content: "no such trace", IsError: true},
			llm.Text{Text: "Be brief."},
		}},
		{Role: llm.RoleAssistant, Parts: []llm.Part{llm.Text{Text: " \n"}}},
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
		{"role": "user", "content": "Why did trace 4f2a9c fail?"},
		{"role": "assistant", "content": null, "tool_calls": [
			{"id": "call_1", "type": "function", "function": {"name": "get_trace_digest", "arguments": "{\"trace_id\":\"4f2a9c\"}"}},
			{"id": "call_2", "type": "function", "function": {"name": "list_spans", "arguments": "{}"}}
		]},
		{"role": "tool", "tool_call_id": "call_1", "content": "digest"},
		{"role": "tool", "tool_call_id": "call_2", "content": "no such trace"},
		{"role": "user", "content": "Be brief.\n\nGo on."}
	]`, string(body.Messages))
}

func TestOpenAIForbidsToolCalls(t *testing.T) {
	t.Parallel()
	srv, got := replayServer(t, http.StatusOK, "ollama_tool_call.sse")
	stream, err := newProvider(t, "ollama", srv.URL).Stream(context.Background(), &llm.Request{
		Messages: []llm.Message{userText("Answer now.")}, Tools: []llm.Tool{digestTool}, NoToolCalls: true,
	})
	require.NoError(t, err)
	require.NoError(t, stream.Close())

	var body struct {
		ToolChoice string            `json:"tool_choice"`
		Tools      []json.RawMessage `json:"tools"`
	}
	require.NoError(t, json.Unmarshal([]byte((<-got).body), &body))
	assert.Equal(t, "none", body.ToolChoice)
	assert.Len(t, body.Tools, 1)
}

func TestOpenAIReportsErrors(t *testing.T) {
	t.Parallel()
	request := &llm.Request{Messages: []llm.Message{userText("hi")}}

	t.Run("an unknown model fails the request", func(t *testing.T) {
		t.Parallel()
		srv, _ := replayServer(t, http.StatusNotFound, "ollama_not_found.json")
		_, err := newProvider(t, "ollama", srv.URL+"/v1").Stream(context.Background(), request)
		var apiErr *llm.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, &llm.APIError{StatusCode: http.StatusNotFound, Message: `model "qwen3:32b" not found, try pulling it first`}, apiErr)
	})

	t.Run("a long page is cut between two characters", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "x"+strings.Repeat("é", 400))
		}))
		t.Cleanup(srv.Close)
		_, err := newProvider(t, "ollama", srv.URL+"/v1").Stream(context.Background(), request)
		var apiErr *llm.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, "x"+strings.Repeat("é", 149), apiErr.Message)
	})

	t.Run("an error chunk ends the stream", func(t *testing.T) {
		t.Parallel()
		srv, _ := replayServer(t, http.StatusOK, "openai_error_chunk.sse")
		stream, err := newProvider(t, "openrouter", srv.URL+"/api/v1").Stream(context.Background(), request)
		require.NoError(t, err)
		events, err := collect(t, stream)
		assert.Equal(t, []llm.Event{{Type: llm.EventText, Text: "Look"}}, events)
		var apiErr *llm.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, "Provider returned error", apiErr.Message)
	})
}

// Ollama sends each of several calls whole at index 0: a new id starts a new call.
func TestOpenAISplitsCallsByID(t *testing.T) {
	t.Parallel()
	srv, _ := replayServer(t, http.StatusOK, "ollama_calls_at_index_0.sse")
	stream, err := newProvider(t, "ollama", srv.URL+"/v1").Stream(context.Background(), &llm.Request{Messages: []llm.Message{userText("ping")}})
	require.NoError(t, err)
	events, err := collect(t, stream)
	require.NoError(t, err)

	_, calls, turn := texts(events)
	assert.Equal(t, []llm.ToolCall{
		{ID: "call_a1", Name: "ping", Input: json.RawMessage(`{"n":1}`)},
		{ID: "call_b2", Name: "ping", Input: json.RawMessage(`{"n":2}`)},
	}, calls)
	assert.Equal(t, llm.StopToolUse, turn.Stop)
}

// A server may end the body right after data: [DONE], with no blank line; a line that
// the end of the body cuts off is lost.
func TestOpenAIStreamAtTheEndOfTheBody(t *testing.T) {
	t.Parallel()
	srv, _ := replayServer(t, http.StatusOK, "llamacpp_done_without_blank_line.sse")
	stream, err := newProvider(t, "llamacpp", srv.URL+"/v1").Stream(context.Background(), &llm.Request{Messages: []llm.Message{userText("ping")}})
	require.NoError(t, err)
	events, err := collect(t, stream)
	require.NoError(t, err)
	deltas, _, turn := texts(events)
	assert.Equal(t, []string{"pong"}, deltas)
	assert.Equal(t, llm.StopEnd, turn.Stop)

	srv, _ = replayServer(t, http.StatusOK, "llamacpp_cut_line.sse")
	stream, err = newProvider(t, "llamacpp", srv.URL+"/v1").Stream(context.Background(), &llm.Request{Messages: []llm.Message{userText("ping")}})
	require.NoError(t, err)
	_, err = collect(t, stream)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
}
