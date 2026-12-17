package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/ai/llm"
)

// wireCall and wireTurn are what the model server answers.
type wireCall struct{ id, name, args string }

type wireTurn struct {
	thinks bool
	text   string
	calls  []wireCall
	stop   string
}

// wire is a model server that checks each request against the rules of its API. One run at
// a time uses it.
type wire struct {
	turns    []wireTurn
	requests int
	// thoughts maps the signature of a thinking block to the conversation it belongs to.
	thoughts map[string]string
	problems []string
	elided   bool
	full     bool
}

func (w *wire) problem(format string, args ...any) {
	w.problems = append(w.problems, fmt.Sprintf("request %d: ", w.requests)+fmt.Sprintf(format, args...))
}

// next decodes a request and returns the turn that answers it.
func (w *wire) next(r *http.Request, body any) wireTurn {
	if err := json.NewDecoder(r.Body).Decode(body); err != nil {
		w.problem("%v", err)
	}
	turn := w.turns[min(w.requests, len(w.turns)-1)]
	w.requests++
	return turn
}

type anthropicBody struct {
	Messages []struct {
		Role    string
		Content []struct {
			Type      string
			Text      string `json:",omitempty"`
			ID        string `json:",omitempty"`
			Name      string `json:",omitempty"`
			Input     any    `json:",omitempty"`
			ToolUseID string `json:"tool_use_id,omitempty"`
			Content   string `json:",omitempty"`
			Signature string `json:",omitempty"`
		}
	}
}

// before encodes the first n messages without their thinking.
func (b *anthropicBody) before(n int) string {
	var text strings.Builder
	for _, message := range b.Messages[:n] {
		for i := range message.Content {
			if message.Content[i].Type != "thinking" {
				text.Write(encode(message.Content[i]))
			}
		}
	}
	return text.String()
}

func (w *wire) anthropic(rw http.ResponseWriter, r *http.Request) {
	var body anthropicBody
	turn := w.next(r, &body)
	role := "assistant"
	var open []string
	for i, message := range body.Messages {
		if message.Role == role {
			w.problem("message %d is a second one of the %s", i, role)
		}
		role = message.Role
		var results, calls []string
		last := ""
		for j := range message.Content {
			block := &message.Content[j]
			switch block.Type {
			case "text":
				if strings.TrimSpace(block.Text) == "" {
					w.problem("message %d has the blank text %q", i, block.Text)
				}
				w.full = w.full || block.Text == callsDropped
			case "tool_use":
				calls = append(calls, block.ID)
				if _, ok := block.Input.(map[string]any); !ok {
					w.problem("message %d has the input %v", i, block.Input)
				}
			case "tool_result":
				results = append(results, block.ToolUseID)
				w.elided = w.elided || strings.Contains(block.Content, `"elided":true`)
				if last == "text" {
					w.problem("message %d has a result after text", i)
				}
			case "thinking":
				if w.thoughts[block.Signature] != body.before(i) {
					w.problem("message %d has thinking of another conversation", i)
				}
			}
			last = block.Type
		}
		if last == "" || last == "thinking" {
			w.problem("message %d ends with %q", i, last)
		}
		if fmt.Sprint(results) != fmt.Sprint(open) {
			w.problem("message %d has the results %v for the calls %v", i, results, open)
		}
		open = calls
	}
	if role != "user" {
		w.problem("the last message is of the %s", role)
	}

	rw.Header().Set("Content-Type", "text/event-stream")
	type object = map[string]any
	send := func(event object) { fmt.Fprintf(rw, "data: %s\n\n", encode(event)) }
	send(object{"type": "message_start", "message": object{"usage": object{"input_tokens": 0}}})
	index := 0
	block := func(start, delta object) {
		send(object{"type": "content_block_start", "index": index, "content_block": start})
		send(object{"type": "content_block_delta", "index": index, "delta": delta})
		send(object{"type": "content_block_stop", "index": index})
		index++
	}
	if turn.thinks {
		signature := fmt.Sprintf("signature-%d", w.requests)
		w.thoughts[signature] = body.before(len(body.Messages))
		block(object{"type": "thinking", "thinking": "", "signature": ""}, object{"type": "signature_delta", "signature": signature})
	}
	if turn.text != "" {
		block(object{"type": "text", "text": ""}, object{"type": "text_delta", "text": turn.text})
	}
	for _, call := range turn.calls {
		block(object{"type": "tool_use", "id": call.id, "name": call.name, "input": object{}},
			object{"type": "input_json_delta", "partial_json": call.args})
	}
	stop := turn.stop
	if stop == "" {
		stop = "end_turn"
	}
	send(object{"type": "message_delta", "delta": object{"stop_reason": stop}, "usage": object{"output_tokens": 10}})
	send(object{"type": "message_stop"})
}

func (w *wire) openAI(rw http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct {
			Role       string
			Content    string
			ToolCallID string `json:"tool_call_id"`
			ToolCalls  []struct {
				ID       string
				Function struct{ Arguments string }
			} `json:"tool_calls"`
		}
	}
	turn := w.next(r, &body)
	role := ""
	var open []string
	for i := range body.Messages {
		message := &body.Messages[i]
		if message.Role == "tool" {
			if len(open) == 0 || open[0] != message.ToolCallID {
				w.problem("message %d is the result %s for the calls %v", i, message.ToolCallID, open)
				continue
			}
			open = open[1:]
			w.elided = w.elided || strings.Contains(message.Content, `"elided":true`)
			role = ""
			continue
		}
		if message.Role == role {
			w.problem("message %d is a second one of the %s", i, role)
		}
		role = message.Role
		if len(open) > 0 {
			w.problem("message %d comes before the results of %v", i, open)
		}
		if strings.TrimSpace(message.Content) == "" && len(message.ToolCalls) == 0 {
			w.problem("message %d is empty", i)
		}
		w.full = w.full || message.Content == callsDropped
		for _, call := range message.ToolCalls {
			open = append(open, call.ID)
			var args map[string]any
			if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil || args == nil {
				w.problem("message %d has the arguments %s", i, call.Function.Arguments)
			}
		}
	}

	rw.Header().Set("Content-Type", "text/event-stream")
	type object = map[string]any
	send := func(choice object) { fmt.Fprintf(rw, "data: %s\n\n", encode(object{"choices": []any{choice}})) }
	if turn.text != "" {
		send(object{"delta": object{"content": turn.text}})
	}
	for i, call := range turn.calls {
		send(object{"delta": object{"tool_calls": []any{object{
			"index": i, "id": call.id, "type": "function", "function": object{"name": call.name, "arguments": call.args},
		}}}})
	}
	stop := "stop"
	if turn.stop == "max_tokens" {
		stop = "length"
	}
	send(object{"delta": object{}, "finish_reason": stop})
	fmt.Fprint(rw, "data: [DONE]\n\n")
}

// Whatever the model answers, the next request of the run and of a follow-up keeps the
// rules of the API: blocks with content, results right after their calls, roles that
// alternate, and thinking only in the conversation that it belongs to.
func TestRequestsKeepTheRulesOfTheAPI(t *testing.T) {
	t.Parallel()
	spans := fmt.Sprintf(`{"id":%q}`, traceID)
	sessions := func(id string) wireTurn {
		return wireTurn{thinks: true, calls: []wireCall{{id, "list_sessions", `{}`}}}
	}
	for name, tc := range map[string]struct {
		mode   string
		window int
		turns  []wireTurn
		elides bool
	}{
		"parallel, invalid, then a limit": {ModeFast, 200_000, []wireTurn{
			{thinks: true, text: "Looking.", calls: []wireCall{{"a1", "list_spans", spans}, {"a2", "get_trace", `{"id":`}, {"a3", "nope", `{}`}}},
			{thinks: true, calls: []wireCall{{"b1", "list_spans", spans}, {"b2", "list_spans", spans}, {"b3", "list_spans", spans}, {"b4", "list_spans", spans}, {"b5", "list_spans", spans}}},
			{thinks: true, text: "Answer.", calls: []wireCall{{"c1", "list_spans", spans}}},
		}, false},
		"elision": {ModePro, 16_000, []wireTurn{
			{thinks: true, text: "1. Read."}, sessions("a"), sessions("b"), sessions("c"), sessions("d"), {thinks: true, text: "Answer."},
		}, true},
		"a plan with only thinking, then elision": {ModePro, 16_000, []wireTurn{
			{thinks: true, stop: "max_tokens"}, sessions("a"), sessions("b"), sessions("c"), sessions("d"), {text: "Answer."},
		}, true},
		"a full window": {ModePro, smallWindow(), []wireTurn{
			{thinks: true, text: "1. Read."}, {thinks: true, text: "So far.", calls: []wireCall{{"a", "list_sessions", `{}`}}},
		}, true},
		"a plan that calls a tool": {ModePro, 200_000, []wireTurn{
			{thinks: true, calls: []wireCall{{"a", "list_spans", spans}}}, {text: "Answer."},
		}, false},
		"blank text": {ModePro, 200_000, []wireTurn{
			{text: " \n"}, {text: "\n\n", calls: []wireCall{{"a", "list_spans", spans}}}, {text: "Answer."},
		}, false},
		"a cut call": {ModeFast, 200_000, []wireTurn{
			{thinks: true, calls: []wireCall{{"a", "list_spans", `{"id":"01`}}, stop: "max_tokens"}, {text: "Answer."},
		}, false},
		"null arguments": {ModeFast, 200_000, []wireTurn{
			{calls: []wireCall{{"a", "list_sessions", `null`}}}, {text: "Answer."},
		}, false},
		"ids that repeat": {ModeFast, 200_000, []wireTurn{
			{calls: []wireCall{{"call_0", "list_spans", `{`}}}, {calls: []wireCall{{"call_0", "list_spans", spans}}}, {text: "Answer."},
		}, false},
	} {
		for _, provider := range []string{"anthropic", "openai"} {
			t.Run(name+"/"+provider, func(t *testing.T) {
				t.Parallel()
				server := &wire{turns: tc.turns, thoughts: map[string]string{}}
				handler := server.anthropic
				if provider == "openai" {
					handler = server.openAI
				}
				listener := httptest.NewServer(http.HandlerFunc(handler))
				t.Cleanup(listener.Close)
				model, err := llm.New(&llm.Config{
					Provider: provider, BaseURL: listener.URL, APIKey: "test", Model: "m", Caps: llm.Caps{Tools: true, ContextWindow: tc.window},
				})
				require.NoError(t, err)
				w := newWorld(t)
				w.models.model = ai.Model{Provider: model, ProviderName: provider, Name: t.Name(), Redact: true}
				w.api.HandleFunc("GET /api/sessions", func(rw http.ResponseWriter, _ *http.Request) {
					answer(rw, http.StatusOK, map[string]any{"sessions": []any{map[string]any{"id": uuid.New(), "metadata": strings.Repeat("m", 8000)}}})
				})

				for _, req := range []*Request{{Message: "Why?", Mode: tc.mode}, fast("Are you sure?")} {
					run, _ := w.ask(t, req)
					assert.Empty(t, run.Error)
				}
				assert.Empty(t, server.problems)
				assert.Equal(t, tc.elides, server.elided)
				assert.Equal(t, name == "a full window", server.full)
				assert.Greater(t, server.requests, len(tc.turns))
			})
		}
	}
}
