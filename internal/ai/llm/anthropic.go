package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// anthropicVersion is the API version the adapter speaks (the anthropic-version header).
const anthropicVersion = "2023-06-01"

// anthropicProvider speaks the Anthropic Messages API.
type anthropicProvider struct {
	cfg Config
}

func (p *anthropicProvider) Capabilities() Caps { return p.cfg.Caps }

// Stream implements Provider. The request caches the prompt prefix at three breakpoints:
// after the tools, after the system prompt, and at the end of the conversation, so the
// next turn of a tool loop reads the turns before it from the cache. It never forces the
// model to call a tool.
func (p *anthropicProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	header := http.Header{}
	if p.cfg.APIKey != "" {
		header.Set("x-api-key", p.cfg.APIKey)
	}
	header.Set("anthropic-version", anthropicVersion)
	resp, err := postStream(ctx, p.cfg.BaseURL+"/v1/messages", header, anthropicRequest(&p.cfg, req))
	if err != nil {
		return nil, err
	}
	return newEventStream(resp.Body, &anthropicDecoder{source: p.cfg.source()}), nil
}

type anthropicCache struct {
	Type string `json:"type"`
}

var ephemeral = &anthropicCache{Type: "ephemeral"}

type anthropicTool struct {
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema"`
	CacheControl *anthropicCache `json:"cache_control,omitempty"`
}

type anthropicSystem struct {
	Type         string          `json:"type"`
	Text         string          `json:"text"`
	CacheControl *anthropicCache `json:"cache_control,omitempty"`
}

type anthropicMessage struct {
	Role    Role  `json:"role"`
	Content []any `json:"content"`
}

func anthropicRequest(cfg *Config, req *Request) map[string]any {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = DefaultMaxTokens
	}
	body := map[string]any{
		"model":      cfg.Model,
		"max_tokens": maxTokens,
		"stream":     true,
		"messages":   anthropicMessages(cfg.source(), req.Messages),
	}
	if len(req.Tools) > 0 {
		tools := make([]anthropicTool, len(req.Tools))
		for i, tool := range req.Tools {
			tools[i] = anthropicTool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema}
		}
		tools[len(tools)-1].CacheControl = ephemeral
		body["tools"] = tools
		if req.NoToolCalls {
			body["tool_choice"] = map[string]string{"type": "none"}
		}
	}
	if req.System != "" {
		body["system"] = []anthropicSystem{{Type: "text", Text: req.System, CacheControl: ephemeral}}
	}
	return body
}

func anthropicMessages(source string, messages []Message) []anthropicMessage {
	out := make([]anthropicMessage, 0, len(messages))
	// last is the block that ends the conversation, a user message.
	var last map[string]any
	// end is the length of a message up to its last block that is no reasoning.
	end := 0
	add := func(content *[]any, block map[string]any) {
		last = block
		*content = append(*content, block)
		end = len(*content)
	}
	for _, message := range messages {
		content := make([]any, 0, len(message.Parts))
		end = 0
		for _, part := range message.Parts {
			switch part := part.(type) {
			case Text:
				// The API rejects a blank text block.
				if strings.TrimSpace(part.Text) != "" {
					add(&content, map[string]any{"type": "text", "text": part.Text})
				}
			case ToolCall:
				add(&content, map[string]any{
					"type": "tool_use", "id": part.ID, "name": part.Name, "input": part.Input,
				})
			case ToolResult:
				add(&content, map[string]any{
					"type": "tool_result", "tool_use_id": part.CallID, "content": part.Content, "is_error": part.IsError,
				})
			case Reasoning:
				if part.Source == source {
					content = append(content, part.Data)
				}
			}
		}
		// The API rejects a message that is empty or ends with reasoning. The messages
		// around one that drops out become one.
		content = content[:end]
		if n := len(out); n > 0 && out[n-1].Role == message.Role {
			out[n-1].Content = append(out[n-1].Content, content...)
		} else if end > 0 {
			out = append(out, anthropicMessage{Role: message.Role, Content: content})
		}
	}
	if last != nil {
		last["cache_control"] = ephemeral
	}
	return out
}

// anthropicDecoder builds the turn from the events of a Messages stream: message_start,
// then per content block a content_block_start, its deltas and a content_block_stop,
// then message_delta and message_stop. ping and unknown events carry nothing it needs.
type anthropicDecoder struct {
	source string // of the reasoning
	parts  []Part
	block  *anthropicBlock
	stop   StopReason
	usage  anthropicUsage
}

// anthropicBlock is the content block that the stream is writing.
type anthropicBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Signature string          `json:"signature"`
	raw       json.RawMessage // the block as content_block_start sent it
	input     []byte          // the tool input's JSON fragments
}

type anthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

// merge takes the counts that next reports. The counts only grow: message_delta repeats
// the counts so far, and may leave out the input counts that message_start gave.
func (u *anthropicUsage) merge(next anthropicUsage) {
	u.InputTokens = max(u.InputTokens, next.InputTokens)
	u.CacheCreationInputTokens = max(u.CacheCreationInputTokens, next.CacheCreationInputTokens)
	u.CacheReadInputTokens = max(u.CacheReadInputTokens, next.CacheReadInputTokens)
	u.OutputTokens = max(u.OutputTokens, next.OutputTokens)
}

type anthropicEvent struct {
	Type    string `json:"type"`
	Message struct {
		Usage anthropicUsage `json:"usage"`
	} `json:"message"`
	ContentBlock json.RawMessage `json:"content_block"`
	Delta        struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage anthropicUsage `json:"usage"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func (d *anthropicDecoder) decode(_ string, data []byte) ([]Event, bool, error) {
	var ev anthropicEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, false, fmt.Errorf("decode a stream event: %w", err)
	}
	switch ev.Type {
	case "message_start":
		d.usage.merge(ev.Message.Usage)
	case "content_block_start":
		block := &anthropicBlock{raw: ev.ContentBlock}
		if err := json.Unmarshal(ev.ContentBlock, block); err != nil {
			return nil, false, fmt.Errorf("decode a content block: %w", err)
		}
		d.block = block
	case "content_block_delta":
		return d.delta(&ev)
	case "content_block_stop":
		return d.finishBlock()
	case "message_delta":
		d.stop = anthropicStop(ev.Delta.StopReason)
		d.usage.merge(ev.Usage)
	case "message_stop":
		return []Event{{Type: EventDone, Turn: d.turn()}}, true, nil
	case "error":
		return nil, false, &APIError{Message: ev.Error.Type + ": " + ev.Error.Message}
	}
	return nil, false, nil
}

func (d *anthropicDecoder) delta(ev *anthropicEvent) ([]Event, bool, error) {
	if d.block == nil {
		return nil, false, fmt.Errorf("a %s delta outside a content block", ev.Delta.Type)
	}
	switch ev.Delta.Type {
	case "text_delta":
		d.block.Text += ev.Delta.Text
		return []Event{{Type: EventText, Text: ev.Delta.Text}}, false, nil
	case "input_json_delta":
		d.block.input = append(d.block.input, ev.Delta.PartialJSON...)
	case "thinking_delta":
		d.block.Thinking += ev.Delta.Thinking
	case "signature_delta":
		d.block.Signature += ev.Delta.Signature
	}
	return nil, false, nil
}

// finishBlock adds the block that ended to the turn's message. A tool call is complete
// here, so its event goes out now.
func (d *anthropicDecoder) finishBlock() ([]Event, bool, error) {
	block := d.block
	d.block = nil
	if block == nil {
		return nil, false, nil
	}
	switch block.Type {
	case "text":
		d.parts = append(d.parts, Text{Text: block.Text})
	case "tool_use":
		input := json.RawMessage(block.input)
		if len(input) == 0 {
			input = json.RawMessage("{}")
		}
		call := ToolCall{ID: block.ID, Name: block.Name, Input: input}
		d.parts = append(d.parts, call)
		return []Event{{Type: EventToolCall, ToolCall: call}}, false, nil
	case "thinking":
		data, err := json.Marshal(map[string]string{"type": "thinking", "thinking": block.Thinking, "signature": block.Signature})
		if err != nil {
			return nil, false, fmt.Errorf("encode a thinking block: %w", err)
		}
		d.parts = append(d.parts, Reasoning{Source: d.source, Data: data})
	case "redacted_thinking":
		d.parts = append(d.parts, Reasoning{Source: d.source, Data: block.raw})
	}
	return nil, false, nil
}

func (d *anthropicDecoder) turn() Turn {
	return Turn{
		Message: Message{Role: RoleAssistant, Parts: d.parts},
		Stop:    d.stop,
		Usage: Usage{
			InputTokens:      d.usage.InputTokens + d.usage.CacheCreationInputTokens + d.usage.CacheReadInputTokens,
			CacheReadTokens:  d.usage.CacheReadInputTokens,
			CacheWriteTokens: d.usage.CacheCreationInputTokens,
			OutputTokens:     d.usage.OutputTokens,
		},
	}
}

func anthropicStop(reason string) StopReason {
	switch reason {
	case "end_turn", "stop_sequence":
		return StopEnd
	case "tool_use":
		return StopToolUse
	case "max_tokens":
		return StopMaxTokens
	case "refusal":
		return StopRefusal
	}
	return StopReason(reason)
}
