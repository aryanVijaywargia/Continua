package llm_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

// chunks returns a Chat Completions stream with a chunk for each delta, then usage in the
// chunk with the finish_reason.
func chunks(finish string, deltas ...string) string {
	var b strings.Builder
	for _, delta := range deltas {
		b.WriteString(`data: {"object":"chat.completion.chunk","choices":[{"index":0,"delta":` + delta + `,"finish_reason":null}],"usage":null}` + "\n\n")
	}
	b.WriteString(`data: {"object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"` + finish +
		`"}],"usage":{"prompt_tokens":90,"completion_tokens":20,"total_tokens":110}}` + "\n\ndata: [DONE]\n\n")
	return b.String()
}

// scriptServer answers each request with the next stream, and sends the request to the
// returned channel.
func scriptServer(t *testing.T, streams ...string) (*httptest.Server, <-chan request) {
	t.Helper()
	got := make(chan request, len(streams))
	next := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		got <- request{path: r.URL.Path, header: r.Header.Clone(), body: string(body)}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, streams[next])
		next++
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

// ask sends messages with the digest tool, and returns the turn and what the server got.
func ask(t *testing.T, p llm.Provider, got <-chan request, messages ...llm.Message) (llm.Turn, request) {
	t.Helper()
	stream, err := p.Stream(context.Background(), &llm.Request{Messages: messages, Tools: []llm.Tool{digestTool}, MaxTokens: 512})
	require.NoError(t, err)
	events, err := collect(t, stream)
	require.NoError(t, err)
	_, _, turn := texts(events)
	return turn, <-got
}

func toolResult(callID string) llm.Message {
	return llm.Message{Role: llm.RoleUser, Parts: []llm.Part{llm.ToolResult{CallID: callID, Content: "digest"}}}
}

const (
	callDelta = `{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_trace_digest","arguments":"{\"trace_id\":\"4f2a9c\"}"}}]}`
	callSent  = `"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_trace_digest","arguments":"{\"trace_id\":\"4f2a9c\"}"}}]`
	plainSent = `{"role":"assistant","content":null,` + callSent + `}`
)

// Each provider gets its request in the form that its docs give, and gets the turn with the
// tool call back as the docs ask: with the reasoning, or without.
func TestProvidersMakeAToolCallRoundTrip(t *testing.T) {
	t.Parallel()
	thinking := `{"role":"assistant","content":null,"reasoning_content":"I need the digest."}`
	tests := []struct {
		provider string
		// path is the path of the base URL of a provider without a default one.
		path string
		// header is the header with the key; "" means a bearer token.
		header string
		// limit is the field with the output bound.
		limit string
		// noStreamOptions is set for an API that does not document stream_options.
		noStreamOptions bool
		// deltas is the first turn.
		deltas []string
		// want is that turn in the second request.
		want string
	}{
		{
			provider: "gemini", limit: "max_tokens",
			deltas: []string{`{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","extra_content":{"google":{"thought_signature":"CtQB"}},` +
				`"function":{"name":"get_trace_digest","arguments":"{\"trace_id\":\"4f2a9c\"}"}}]}`},
			want: `{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","extra_content":{"google":{"thought_signature":"CtQB"}},` +
				`"function":{"name":"get_trace_digest","arguments":"{\"trace_id\":\"4f2a9c\"}"}}]}`,
		},
		{
			provider: "mistral", limit: "max_tokens", noStreamOptions: true,
			deltas: []string{
				`{"role":"assistant","content":""}`,
				`{"content":[{"type":"thinking","thinking":[{"type":"text","text":"I need "}]}]}`,
				`{"content":[{"type":"thinking","thinking":[{"type":"text","text":"the digest."}]},{"type":"text","text":"Reading"}]}`,
				`{"content":" it."}`, callDelta,
			},
			want: `{"role":"assistant","content":[{"type":"thinking","thinking":[{"type":"text","text":"I need the digest."}]},` +
				`{"type":"text","text":"Reading it."}],` + callSent + `}`,
		},
		{provider: "xai", limit: "max_completion_tokens", deltas: []string{thinking, callDelta}, want: plainSent},
		{
			provider: "deepseek", limit: "max_tokens",
			deltas: []string{`{"role":"assistant","content":null,"reasoning_content":""}`, `{"reasoning_content":"I need "}`, `{"reasoning_content":"the digest."}`, callDelta},
			want:   `{"role":"assistant","content":null,"reasoning_content":"I need the digest.",` + callSent + `}`,
		},
		{
			provider: "groq", limit: "max_completion_tokens",
			deltas: []string{`{"role":"assistant","reasoning":"I need the digest."}`, callDelta}, want: plainSent,
		},
		{
			provider: "together", limit: "max_tokens", noStreamOptions: true,
			deltas: []string{`{"role":"assistant","reasoning":"I need the digest."}`, callDelta},
			want:   `{"role":"assistant","content":null,"reasoning":"I need the digest.",` + callSent + `}`,
		},
		{
			provider: "fireworks", limit: "max_tokens", deltas: []string{thinking, callDelta},
			want: `{"role":"assistant","content":null,"reasoning_content":"I need the digest.",` + callSent + `}`,
		},
		{
			provider: "cerebras", limit: "max_completion_tokens", noStreamOptions: true,
			deltas: []string{`{"role":"assistant","reasoning":"I need the digest."}`, callDelta},
			want:   `{"role":"assistant","content":null,"reasoning":"I need the digest.",` + callSent + `}`,
		},
		{
			provider: "moonshot", limit: "max_completion_tokens", deltas: []string{thinking, callDelta},
			want: `{"role":"assistant","content":null,"reasoning_content":"I need the digest.",` + callSent + `}`,
		},
		{
			provider: "vercel", limit: "max_tokens",
			deltas: []string{
				`{"role":"assistant","reasoning":"I need ","reasoning_details":[{"type":"reasoning.text","text":"I need ","format":"anthropic-claude-v1","index":0}]}`,
				`{"reasoning":"the digest.","reasoning_details":[{"type":"reasoning.text","text":"the digest.","format":"anthropic-claude-v1","index":0}]}`,
				`{"reasoning_details":[{"type":"reasoning.text","signature":"EqQB","format":"anthropic-claude-v1","index":0}]}`,
				`{"reasoning_details":[{"type":"reasoning.encrypted","data":"c2VjcmV0","format":"anthropic-claude-v1","index":1}]}`,
				callDelta,
			},
			want: `{"role":"assistant","content":null,"reasoning":"I need the digest.","reasoning_details":[` +
				`{"type":"reasoning.text","text":"I need the digest.","signature":"EqQB","format":"anthropic-claude-v1","index":0},` +
				`{"type":"reasoning.encrypted","data":"c2VjcmV0","format":"anthropic-claude-v1","index":1}],` + callSent + `}`,
		},
		{provider: "huggingface", limit: "max_tokens", deltas: []string{callDelta}, want: plainSent},
		{provider: "azure", path: "/openai/v1", header: "api-key", limit: "max_completion_tokens", deltas: []string{callDelta}, want: plainSent},
		{provider: "bedrock", path: "/openai/v1", limit: "max_completion_tokens", deltas: []string{callDelta}, want: plainSent},
		{
			provider: "custom-openai", path: "/v1", limit: "max_tokens", deltas: []string{thinking, callDelta},
			want: `{"role":"assistant","content":null,"reasoning_content":"I need the digest.",` + callSent + `}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.provider, func(t *testing.T) {
			t.Parallel()
			spec, err := llm.LookupSpec(tt.provider)
			require.NoError(t, err)
			base, err := url.Parse(spec.BaseURL)
			require.NoError(t, err)
			path := base.Path + tt.path
			srv, got := scriptServer(t, chunks("tool_calls", tt.deltas...), chunks("stop", `{"content":"It timed out."}`))
			p := newProvider(t, tt.provider, srv.URL+path)
			question := userText("Why did trace 4f2a9c fail?")

			turn, first := ask(t, p, got, question)
			assert.Equal(t, path+"/chat/completions", first.path)
			if tt.header == "" {
				assert.Equal(t, "Bearer test-key", first.header.Get("Authorization"))
			} else {
				assert.Equal(t, "test-key", first.header.Get(tt.header))
				assert.Empty(t, first.header.Get("Authorization"))
			}
			options := `"stream_options": {"include_usage": true},`
			if tt.noStreamOptions {
				options = ""
			}
			assert.JSONEq(t, `{"model": "test-model", "stream": true, `+options+` "`+tt.limit+`": 512,
				"messages": [{"role": "user", "content": "Why did trace 4f2a9c fail?"}],
				"tools": [{"type": "function", "function": {"name": "get_trace_digest", "description": "Summarize a trace.",
					"parameters": {"type":"object","properties":{"trace_id":{"type":"string"}}}}}]
			}`, first.body)
			assert.Equal(t, llm.StopToolUse, turn.Stop)
			assert.Equal(t, llm.Usage{InputTokens: 90, OutputTokens: 20}, turn.Usage)

			answer, second := ask(t, p, got, question, turn.Message, toolResult("call_1"))
			var body struct {
				Messages []json.RawMessage `json:"messages"`
			}
			require.NoError(t, json.Unmarshal([]byte(second.body), &body))
			require.Len(t, body.Messages, 3)
			assert.JSONEq(t, tt.want, string(body.Messages[1]))
			assert.JSONEq(t, `{"role":"tool","tool_call_id":"call_1","content":"digest"}`, string(body.Messages[2]))
			assert.Equal(t, llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{llm.Text{Text: "It timed out."}}}, answer.Message)
		})
	}
}

// A custom server of the Messages API works without a key.
func TestCustomAnthropicNeedsNoKey(t *testing.T) {
	t.Parallel()
	srv, got := replayServer(t, http.StatusOK, "anthropic_tool_calls.sse")
	p, err := llm.New(&llm.Config{Provider: "custom-anthropic", BaseURL: srv.URL + "/anthropic", Model: "m"})
	require.NoError(t, err)

	turn, first := ask(t, p, got, userText("Why?"))
	assert.Equal(t, "/anthropic/v1/messages", first.path)
	assert.NotContains(t, first.header, "X-Api-Key")

	_, second := ask(t, p, got, userText("Why?"), turn.Message, toolResult("toolu_01A09q90qw90lq917835lq9"))
	assert.Contains(t, second.body, `"signature":"EqQBCgIYAhIM1gbcDa9GJwZA2b3hGgxQ"`)
	assert.Contains(t, second.body, `"tool_use_id":"toolu_01A09q90qw90lq917835lq9"`)
}

// The reasoning of a model stays with that model: another model, another endpoint and
// another provider get the text and the calls without it.
func TestReasoningNeverGoesToAnotherModel(t *testing.T) {
	t.Parallel()
	signed := strings.Replace(callDelta, `"type":"function"`, `"type":"function","extra_content":{"google":{"thought_signature":"SECRET"}}`, 1)
	stream := chunks("tool_calls", `{"content":"Reading.","reasoning_content":"SECRET","reasoning":"SECRET"}`, signed)
	writer, wrote := scriptServer(t, stream, stream)
	turn, _ := ask(t, newProvider(t, "deepseek", writer.URL), wrote, userText("Why?"))
	require.Contains(t, string(turn.Message.Parts[0].(llm.Reasoning).Data), "SECRET")

	tests := []struct{ name, provider, model, want string }{
		{"another model of the same server", "deepseek", "other-model", `{"role":"assistant","content":"Reading.","reasoning_content":" ",` + callSent + `}`},
		{"another endpoint", "deepseek", "test-model", `{"role":"assistant","content":"Reading.","reasoning_content":" ",` + callSent + `}`},
		{"another provider", "gemini", "test-model", `{"role":"assistant","content":"Reading.",` + callSent + `}`},
		{"a provider of the other API", "anthropic", "test-model", `{"role":"assistant","content":[{"type":"text","text":"Reading."},
			{"type":"tool_use","id":"call_1","name":"get_trace_digest","input":{"trace_id":"4f2a9c"}}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv, got := writer, wrote
			if tt.model == "test-model" {
				srv, got = replayServer(t, http.StatusOK, "ollama_tool_call.sse")
			}
			p, err := llm.New(&llm.Config{Provider: tt.provider, BaseURL: srv.URL, APIKey: "test-key", Model: tt.model})
			require.NoError(t, err)
			stream, err := p.Stream(context.Background(), &llm.Request{Messages: []llm.Message{userText("Why?"), turn.Message, toolResult("call_1")}})
			require.NoError(t, err)
			require.NoError(t, stream.Close())

			var body struct {
				Messages []json.RawMessage `json:"messages"`
			}
			sent := (<-got).body
			assert.NotContains(t, sent, "SECRET")
			require.NoError(t, json.Unmarshal([]byte(sent), &body))
			assert.JSONEq(t, tt.want, string(body.Messages[1]))
		})
	}
}

// A Mistral model can think in references only, or give a signature without a text. The API
// refuses a text chunk without its text.
func TestMistralThinkingWithoutAText(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, delta, want string }{
		{"empty", `{"content":[{"type":"thinking","thinking":[]}]}`, plainSent},
		{"references", `{"content":[{"type":"thinking","thinking":[{"type":"reference","reference_ids":[1]}]}]}`, plainSent},
		{"a signature", `{"content":[{"type":"thinking","thinking":[],"signature":"EqQB"}]}`,
			`{"role":"assistant","content":[{"type":"thinking","thinking":[{"type":"text","text":""}],"signature":"EqQB"}],` + callSent + `}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv, got := scriptServer(t, chunks("tool_calls", tt.delta, callDelta), chunks("stop", `{"content":"Done."}`))
			p := newProvider(t, "mistral", srv.URL+"/v1")
			turn, _ := ask(t, p, got, userText("Why?"))
			_, sent := ask(t, p, got, userText("Why?"), turn.Message, toolResult("call_1"))
			var body struct {
				Messages []json.RawMessage `json:"messages"`
			}
			require.NoError(t, json.Unmarshal([]byte(sent.body), &body))
			assert.JSONEq(t, tt.want, string(body.Messages[1]))
		})
	}
}

// Reasoning in a form that Continua does not know never stops the answer.
func TestUnreadableReasoningIsIgnored(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"ollama", "custom-openai"} {
		for _, reasoning := range []string{
			`"reasoning":{"text":"hm"}`, `"reasoning_content":["hm"]`, `"reasoning_details":"hm"`,
			`"reasoning_details":[{"type":"reasoning.summary","summary":[{"text":"hm"}]}]`,
		} {
			t.Run(provider+" "+reasoning, func(t *testing.T) {
				t.Parallel()
				srv, got := scriptServer(t, chunks("stop", `{"content":"It timed out.",`+reasoning+`}`))
				turn, _ := ask(t, newProvider(t, provider, srv.URL+"/v1"), got, userText("Why?"))
				assert.Equal(t, []llm.Part{llm.Text{Text: "It timed out."}}, turn.Message.Parts)
			})
		}
	}
}

// Mistral refuses a user message right after a tool result, which the last turn of a run
// has.
func TestMistralGetsAnAnswerBetweenAResultAndAQuestion(t *testing.T) {
	t.Parallel()
	srv, got := scriptServer(t, chunks("stop", `{"content":"Done."}`))
	result := toolResult("call_1")
	result.Parts = append(result.Parts, llm.Text{Text: "Answer now."})
	_, sent := ask(t, newProvider(t, "mistral", srv.URL+"/v1"), got, userText("Why?"),
		llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{llm.ToolCall{ID: "call_1", Name: "get_trace_digest", Input: json.RawMessage(`{}`)}}},
		result)
	assert.Contains(t, sent.body, `{"role":"tool","content":"digest","tool_call_id":"call_1"},`+
		`{"role":"assistant","content":" "},{"role":"user","content":"Answer now."}`)
}
