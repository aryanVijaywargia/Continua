package llm

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// openAIProvider speaks the OpenAI Chat Completions API, which most providers and local
// servers also serve.
type openAIProvider struct {
	cfg  Config
	chat ChatSpec
}

func (p *openAIProvider) Capabilities() Caps { return p.cfg.Caps }

// Stream implements Provider. It never forces the model to call a tool.
func (p *openAIProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	body, err := p.request(req)
	if err != nil {
		return nil, err
	}
	resp, err := postStream(ctx, p.cfg.BaseURL+"/chat/completions", keyHeader(p.chat.KeyHeader, p.cfg.APIKey), body)
	if err != nil {
		return nil, err
	}
	decoder := &openAIDecoder{}
	if p.chat.ReplaysReasoning {
		decoder.source = p.cfg.source()
	}
	return newEventStream(resp.Body, decoder), nil
}

// keyHeader returns the header with the API key: name, or a bearer token when name is "".
func keyHeader(name, key string) http.Header {
	header := http.Header{}
	switch {
	case key == "":
	case name == "":
		header.Set("Authorization", "Bearer "+key)
	default:
		header.Set(name, key)
	}
	return header
}

type openAIMessage struct {
	Role    string        `json:"role"`
	Content openAIContent `json:"content"`
	openAIReasoning
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

// openAIReasoning is the model's reasoning beside the content of a message. The API has no
// field for it, so each server that shows it picked one of these.
type openAIReasoning struct {
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	Reasoning        string         `json:"reasoning,omitempty"`
	ReasoningDetails []openAIDetail `json:"reasoning_details,omitempty"`
}

// openAIDetail is one block of the reasoning as a gateway such as the Vercel AI Gateway
// shows it: a text with a signature, a summary, or encrypted data.
type openAIDetail struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	Index     json.RawMessage `json:"index,omitempty"`
	Format    string          `json:"format,omitempty"`
	Text      string          `json:"text,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Summary   string          `json:"summary,omitempty"`
	Data      string          `json:"data,omitempty"`
}

// openAIRecord is the Reasoning.Data of an assistant message.
type openAIRecord struct {
	openAIReasoning
	// Thinking and Signature are the reasoning of a Mistral model, which is a chunk of the
	// content.
	Thinking  string `json:"thinking,omitempty"`
	Signature string `json:"signature,omitempty"`
}

// openAIPart is one part of a content that is a list: a text, or the thinking of a
// Mistral model, which is a list of texts itself.
type openAIPart struct {
	Type      string       `json:"type"`
	Text      string       `json:"text,omitempty"`
	Thinking  []openAIPart `json:"thinking,omitempty"`
	Signature string       `json:"signature,omitempty"`
}

// MarshalJSON writes the text of a text part also when it is empty: Mistral requires it.
func (p openAIPart) MarshalJSON() ([]byte, error) {
	if p.Type == "text" {
		return json.Marshal(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{p.Type, p.Text})
	}
	type part openAIPart
	return json.Marshal(part(p))
}

// openAIContent is the content of a message. One text is a string in JSON, and no content is
// null.
type openAIContent []openAIPart

func textContent(text string) openAIContent { return openAIContent{{Type: "text", Text: text}} }

func (c openAIContent) MarshalJSON() ([]byte, error) {
	if len(c) == 1 && c[0].Type == "text" {
		return json.Marshal(c[0].Text)
	}
	return json.Marshal([]openAIPart(c))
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
	// ExtraContent holds the thought signature of a Gemini model.
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
}

type openAITool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

func (p *openAIProvider) request(req *Request) (map[string]any, error) {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = DefaultMaxTokens
	}
	messages, err := p.messages(req)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"model": p.cfg.Model, "stream": true, "messages": messages}
	if !p.chat.NoStreamOptions {
		body["stream_options"] = map[string]bool{"include_usage": true}
	}
	if p.chat.CompletionTokens {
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
	return body, nil
}

// messages maps the conversation to Chat Completions messages. Each tool result becomes
// its own "tool" message, placed before any text of the same user message, because the
// results must follow the assistant message that made the calls.
func (p *openAIProvider) messages(req *Request) ([]openAIMessage, error) {
	out := make([]openAIMessage, 0, len(req.Messages)+1)
	if req.System != "" {
		out = append(out, openAIMessage{Role: "system", Content: textContent(req.System)})
	}
	for _, message := range req.Messages {
		if message.Role == RoleAssistant {
			next, err := p.assistantMessage(message.Parts)
			if err != nil {
				return nil, err
			}
			if next.Content != nil || len(next.ToolCalls) > 0 {
				out = append(out, next)
			}
			continue
		}
		var text strings.Builder
		for _, part := range message.Parts {
			switch part := part.(type) {
			case Text:
				text.WriteString(part.Text)
			case ToolResult:
				out = append(out, openAIMessage{Role: "tool", Content: textContent(part.Content), ToolCallID: part.CallID})
			}
		}
		content := text.String()
		if strings.TrimSpace(content) == "" {
			continue
		}
		if n := len(out); n > 0 {
			switch {
			case out[n-1].Role == "user":
				// The chat templates of some local models refuse two user messages in a row,
				// which an empty answer between them leaves.
				out[n-1].Content[0].Text += "\n\n" + content
				continue
			case out[n-1].Role == "tool" && p.chat.NoUserAfterTool:
				out = append(out, openAIMessage{Role: "assistant", Content: textContent(" ")})
			}
		}
		out = append(out, openAIMessage{Role: "user", Content: textContent(content)})
	}
	return out, nil
}

// assistantMessage maps an assistant message. It has no content and no calls when parts
// have no text and no calls.
func (p *openAIProvider) assistantMessage(parts []Part) (openAIMessage, error) {
	message := openAIMessage{Role: "assistant"}
	source := p.cfg.source()
	var text strings.Builder
	var record openAIRecord
	for _, part := range parts {
		switch part := part.(type) {
		case Text:
			text.WriteString(part.Text)
		case ToolCall:
			call := openAIToolCall{ID: part.ID, Type: "function"}
			call.Function.Name, call.Function.Arguments = part.Name, string(part.Input)
			if part.Reasoning.Source == source {
				call.ExtraContent = part.Reasoning.Data
			}
			message.ToolCalls = append(message.ToolCalls, call)
		case Reasoning:
			if part.Source != source {
				continue
			}
			if err := json.Unmarshal(part.Data, &record); err != nil {
				return openAIMessage{}, fmt.Errorf("read the model's reasoning: %w", err)
			}
		}
	}
	if strings.TrimSpace(text.String()) != "" {
		message.Content = textContent(text.String())
	} else if len(message.ToolCalls) == 0 {
		return message, nil
	}
	message.openAIReasoning = record.openAIReasoning
	if record.Thinking != "" || record.Signature != "" {
		thinking := openAIPart{Type: "thinking", Thinking: textContent(record.Thinking), Signature: record.Signature}
		message.Content = append(openAIContent{thinking}, message.Content...)
	}
	if p.chat.NeedsReasoning && message.ReasoningContent == "" {
		// The message is of another model, or its reasoning was dropped to save space. The
		// docs name no value for that. A space is what other clients send.
		message.ReasoningContent = " "
	}
	return message, nil
}

// openAIDecoder builds the turn from the chunks of a Chat Completions stream. A tool
// call can arrive in pieces, keyed by index, as OpenAI and llama.cpp send it, or whole
// in one chunk, as Ollama sends it. The calls are complete when finish_reason arrives.
// With stream_options.include_usage the usage comes in a last chunk with no choices,
// before data: [DONE].
type openAIDecoder struct {
	// source is the source of the reasoning, or "" to drop the reasoning.
	source string
	record openAIRecord

	text  strings.Builder
	calls []openAIToolCall
	// sent reports that the tool call events went out.
	sent  bool
	stop  string
	usage Usage
}

// openAIDelta is a piece of the assistant message. Its reasoning stays raw, because a server
// can give it any form.
type openAIDelta struct {
	Content          openAIDeltaContent `json:"content"`
	ReasoningContent json.RawMessage    `json:"reasoning_content"`
	Reasoning        json.RawMessage    `json:"reasoning"`
	ReasoningDetails json.RawMessage    `json:"reasoning_details"`
	ToolCalls        []openAIToolCall   `json:"tool_calls"`
}

// openAIDeltaContent is a string in JSON, or a list of parts from a Mistral model.
type openAIDeltaContent []openAIDeltaPart

type openAIDeltaPart struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  json.RawMessage `json:"thinking"`
	Signature json.RawMessage `json:"signature"`
}

func (c *openAIDeltaContent) UnmarshalJSON(data []byte) error {
	if data[0] != '"' {
		return json.Unmarshal(data, (*[]openAIDeltaPart)(c))
	}
	*c = openAIDeltaContent{{Type: "text"}}
	return json.Unmarshal(data, &(*c)[0].Text)
}

type openAIChunk struct {
	Choices []struct {
		Delta        openAIDelta `json:"delta"`
		FinishReason *string     `json:"finish_reason"`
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
		turn, err := d.turn()
		if err != nil {
			return nil, false, err
		}
		return append(d.callEvents(), Event{Type: EventDone, Turn: turn}), true, nil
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
	for i := range chunk.Choices {
		choice := &chunk.Choices[i]
		for _, part := range choice.Delta.Content {
			if part.Text != "" {
				d.text.WriteString(part.Text)
				events = append(events, Event{Type: EventText, Text: part.Text})
			}
		}
		if d.source != "" {
			d.record.add(&choice.Delta)
		}
		for j := range choice.Delta.ToolCalls {
			d.addCallDelta(&choice.Delta.ToolCalls[j])
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			d.stop = *choice.FinishReason
			events = append(events, d.callEvents()...)
		}
	}
	return events, false, nil
}

// readable decodes a field of the reasoning. The reasoning is not part of the API, so a field
// of another form counts as absent and does not stop the answer.
func readable[T any](field json.RawMessage) T {
	var value, none T
	if json.Unmarshal(field, &value) != nil {
		return none
	}
	return value
}

// add adds the reasoning of a delta.
func (r *openAIRecord) add(delta *openAIDelta) {
	r.ReasoningContent += readable[string](delta.ReasoningContent)
	r.Reasoning += readable[string](delta.Reasoning)
	details := readable[[]openAIDetail](delta.ReasoningDetails)
	for i := range details {
		r.addDetail(&details[i])
	}
	for _, part := range delta.Content {
		if part.Type != "thinking" {
			continue
		}
		for _, thought := range readable[[]openAIPart](part.Thinking) {
			r.Thinking += thought.Text
		}
		r.Signature += readable[string](part.Signature)
	}
}

// addDetail adds a piece of a reasoning block. Pieces in a row with the same type and index
// are one block, whose text comes in pieces and whose signature comes at the end.
func (r *openAIRecord) addDetail(piece *openAIDetail) {
	n := len(r.ReasoningDetails)
	if n == 0 || r.ReasoningDetails[n-1].Type != piece.Type || !bytes.Equal(r.ReasoningDetails[n-1].Index, piece.Index) {
		r.ReasoningDetails = append(r.ReasoningDetails, *piece)
		return
	}
	block := &r.ReasoningDetails[n-1]
	block.ID = cmp.Or(block.ID, piece.ID)
	block.Format = cmp.Or(block.Format, piece.Format)
	block.Text += piece.Text
	block.Signature += piece.Signature
	block.Summary += piece.Summary
	block.Data += piece.Data
}

// addCallDelta adds a piece of a tool call. A delta without an index continues the last
// call, unless it names a new call id.
func (d *openAIDecoder) addCallDelta(delta *openAIToolCall) {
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
	if len(delta.ExtraContent) > 0 && string(delta.ExtraContent) != "null" {
		call.ExtraContent = delta.ExtraContent
	}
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
		if d.source != "" && len(call.ExtraContent) > 0 {
			calls[i].Reasoning = Reasoning{Source: d.source, Data: call.ExtraContent}
		}
	}
	return calls
}

func (d *openAIDecoder) turn() (Turn, error) {
	calls := d.toolCalls()
	parts := make([]Part, 0, len(calls)+2)
	if record := &d.record; record.ReasoningContent != "" || record.Reasoning != "" || record.ReasoningDetails != nil ||
		record.Thinking != "" || record.Signature != "" {
		data, err := json.Marshal(record)
		if err != nil {
			return Turn{}, fmt.Errorf("encode the model's reasoning: %w", err)
		}
		parts = append(parts, Reasoning{Source: d.source, Data: data})
	}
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
	return Turn{Message: Message{Role: RoleAssistant, Parts: parts}, Stop: stop, Usage: d.usage}, nil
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
