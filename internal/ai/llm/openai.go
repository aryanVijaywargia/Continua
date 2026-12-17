package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// openAIProvider speaks the OpenAI Chat Completions API, which OpenRouter, Ollama,
// llama.cpp server and LM Studio also serve.
type openAIProvider struct {
	cfg Config
	// completionTokens sends the output bound as max_completion_tokens, which OpenAI's
	// reasoning models need. Other servers know max_tokens.
	completionTokens bool
}

func (p *openAIProvider) Capabilities() Caps { return p.cfg.Caps }

// Stream implements Provider. It never forces the model to call a tool.
func (p *openAIProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	header := http.Header{}
	if p.cfg.APIKey != "" {
		header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	}
	resp, err := postStream(ctx, p.cfg.BaseURL+"/chat/completions", header, p.request(req))
	if err != nil {
		return nil, err
	}
	return newEventStream(resp.Body, &openAIDecoder{}), nil
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    *string          `json:"content"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openAIToolCall struct {
	// Index is set only in stream deltas; requests leave it out.
	Index    *int   `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openAITool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

func (p *openAIProvider) request(req *Request) map[string]any {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = DefaultMaxTokens
	}
	body := map[string]any{
		"model":          p.cfg.Model,
		"stream":         true,
		"stream_options": map[string]bool{"include_usage": true},
		"messages":       openAIMessages(req.System, req.Messages),
	}
	if p.completionTokens {
		body["max_completion_tokens"] = maxTokens
	} else {
		body["max_tokens"] = maxTokens
	}
	if len(req.Tools) > 0 {
		tools := make([]openAITool, len(req.Tools))
		for i, tool := range req.Tools {
			tools[i].Type = "function"
			tools[i].Function.Name = tool.Name
			tools[i].Function.Description = tool.Description
			tools[i].Function.Parameters = tool.InputSchema
		}
		body["tools"] = tools
		if req.NoToolCalls {
			// Ollama ignores tool_choice, so its model can still call a tool.
			body["tool_choice"] = "none"
		}
	}
	return body
}

// openAIMessages maps the conversation to Chat Completions messages. Each tool result
// becomes its own "tool" message, placed before any text of the same user message,
// because the results must follow the assistant message that made the calls.
// Reasoning parts are left out.
func openAIMessages(system string, messages []Message) []openAIMessage {
	out := make([]openAIMessage, 0, len(messages)+1)
	if system != "" {
		out = append(out, openAIMessage{Role: "system", Content: &system})
	}
	for _, message := range messages {
		var text strings.Builder
		var calls []openAIToolCall
		for _, part := range message.Parts {
			switch part := part.(type) {
			case Text:
				text.WriteString(part.Text)
			case ToolCall:
				var call openAIToolCall
				call.ID, call.Type = part.ID, "function"
				call.Function.Name, call.Function.Arguments = part.Name, string(part.Input)
				calls = append(calls, call)
			case ToolResult:
				content := part.Content
				out = append(out, openAIMessage{Role: "tool", Content: &content, ToolCallID: part.CallID})
			}
		}
		next := openAIMessage{Role: string(message.Role), ToolCalls: calls}
		if content := text.String(); strings.TrimSpace(content) != "" {
			next.Content = &content
		} else if len(calls) == 0 {
			continue
		}
		// The chat templates of some local models refuse two user messages in a row, which
		// an empty answer between them leaves.
		if n := len(out); n > 0 && message.Role == RoleUser && out[n-1].Role == next.Role {
			*out[n-1].Content += "\n\n" + *next.Content
			continue
		}
		out = append(out, next)
	}
	return out
}

// openAIDecoder builds the turn from the chunks of a Chat Completions stream. A tool
// call can arrive in pieces, keyed by index, as OpenAI and llama.cpp send it, or whole
// in one chunk, as Ollama sends it. The calls are complete when finish_reason arrives.
// With stream_options.include_usage the usage comes in a last chunk with no choices,
// before data: [DONE].
type openAIDecoder struct {
	text  strings.Builder
	calls []openAIToolCall
	// sent reports that the tool call events went out.
	sent  bool
	stop  string
	usage Usage
}

type openAIChunk struct {
	Choices []struct {
		Delta struct {
			Content   string           `json:"content"`
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

func (d *openAIDecoder) decode(_ string, data []byte) ([]Event, bool, error) {
	if string(data) == "[DONE]" {
		return append(d.callEvents(), Event{Type: EventDone, Turn: d.turn()}), true, nil
	}
	var chunk openAIChunk
	if err := json.Unmarshal(data, &chunk); err != nil {
		return nil, false, fmt.Errorf("decode a stream chunk: %w", err)
	}
	if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
		return nil, false, &APIError{Message: errorMessage(data)}
	}
	if chunk.Usage != nil {
		d.usage = Usage{
			InputTokens:     chunk.Usage.PromptTokens,
			CacheReadTokens: chunk.Usage.PromptTokensDetails.CachedTokens,
			OutputTokens:    chunk.Usage.CompletionTokens,
		}
	}
	var events []Event
	for _, choice := range chunk.Choices {
		if choice.Delta.Content != "" {
			d.text.WriteString(choice.Delta.Content)
			events = append(events, Event{Type: EventText, Text: choice.Delta.Content})
		}
		for _, delta := range choice.Delta.ToolCalls {
			d.addCallDelta(delta)
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			d.stop = *choice.FinishReason
			events = append(events, d.callEvents()...)
		}
	}
	return events, false, nil
}

// addCallDelta adds a piece of a tool call. A delta without an index continues the last
// call, unless it names a new call id.
func (d *openAIDecoder) addCallDelta(delta openAIToolCall) {
	// A delta continues the latest call at its index, or the latest call when it has
	// no index.
	var call *openAIToolCall
	for i := len(d.calls) - 1; i >= 0 && call == nil; i-- {
		if delta.Index == nil || (d.calls[i].Index != nil && *d.calls[i].Index == *delta.Index) {
			call = &d.calls[i]
		}
	}
	// Another id starts a new call, even at the same index: Ollama sends each whole call
	// at index 0.
	if call != nil && delta.ID != "" && call.ID != "" && delta.ID != call.ID {
		call = nil
	}
	if call == nil {
		d.calls = append(d.calls, openAIToolCall{Index: delta.Index})
		call = &d.calls[len(d.calls)-1]
	}
	if delta.ID != "" {
		call.ID = delta.ID
	}
	call.Function.Name += delta.Function.Name
	call.Function.Arguments += delta.Function.Arguments
}

// callEvents returns the tool call events once: at finish_reason, or at [DONE] from a
// server that sent no finish_reason.
func (d *openAIDecoder) callEvents() []Event {
	if d.sent {
		return nil
	}
	d.sent = true
	calls := d.toolCalls()
	events := make([]Event, len(calls))
	for i, call := range calls {
		events[i] = Event{Type: EventToolCall, ToolCall: call}
	}
	return events
}

func (d *openAIDecoder) toolCalls() []ToolCall {
	calls := make([]ToolCall, len(d.calls))
	for i, call := range d.calls {
		input := json.RawMessage(call.Function.Arguments)
		if len(input) == 0 {
			input = json.RawMessage("{}")
		}
		calls[i] = ToolCall{ID: call.ID, Name: call.Function.Name, Input: input}
	}
	return calls
}

func (d *openAIDecoder) turn() Turn {
	calls := d.toolCalls()
	parts := make([]Part, 0, len(calls)+1)
	if d.text.Len() > 0 {
		parts = append(parts, Text{Text: d.text.String()})
	}
	for _, call := range calls {
		parts = append(parts, call)
	}
	stop := openAIStop(d.stop)
	// Some servers finish a turn with tool calls as "stop".
	if len(calls) > 0 {
		stop = StopToolUse
	}
	return Turn{Message: Message{Role: RoleAssistant, Parts: parts}, Stop: stop, Usage: d.usage}
}

func openAIStop(reason string) StopReason {
	switch reason {
	case "stop":
		return StopEnd
	case "tool_calls", "function_call":
		return StopToolUse
	case "length":
		return StopMaxTokens
	case "content_filter":
		return StopRefusal
	}
	return StopReason(reason)
}
