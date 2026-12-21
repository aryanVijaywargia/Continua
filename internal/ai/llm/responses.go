package llm

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// responsesProvider speaks the OpenAI Responses API as a ChatGPT plan allows it: every
// request streams, OpenAI stores nothing, and the request has no field that the plan
// refuses, such as an output limit or a temperature
// (https://developers.openai.com/siwc/token-sharing-open-source/preview-limitations).
type responsesProvider struct {
	cfg Config
}

func (p *responsesProvider) Capabilities() Caps { return p.cfg.Caps }

// responsesBytesPerToken is the most bytes to a token of usual text. It turns the output
// limit into one that the adapter can count itself.
const responsesBytesPerToken = 4

// Stream implements Provider. It never forces the model to call a tool. The API takes no
// output limit, so the adapter counts the output that it sees, and ends the turn when that is
// over Request.MaxTokens. Reasoning does not show: only ctx bounds it.
func (p *responsesProvider) Stream(ctx context.Context, req *Request) (Stream, error) {
	resp, err := postStream(ctx, p.cfg.BaseURL+"/responses", keyHeader("", p.cfg.APIKey), responsesRequest(&p.cfg, req))
	if err != nil {
		return nil, err
	}
	return newEventStream(resp.Body, &responsesDecoder{
		source: p.cfg.source(), limit: cmp.Or(req.MaxTokens, DefaultMaxTokens) * responsesBytesPerToken,
	}), nil
}

type responsesTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
	// Strict is always sent: without it, the API rewrites the schema to its strict form.
	Strict bool `json:"strict"`
}

// The items of the input. Reasoning goes back as the raw item that came.
type (
	responsesMessage struct {
		Role    Role   `json:"role"`
		Content string `json:"content"`
		// Phase is what the model called its message: a comment before tool calls, or the
		// final answer.
		Phase string `json:"phase,omitempty"`
	}
	responsesCall struct {
		Type      string `json:"type"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	responsesResult struct {
		Type   string `json:"type"`
		CallID string `json:"call_id"`
		Output string `json:"output"`
	}
)

// responsesRecord is the Reasoning.Data of the adapter: a whole reasoning item, or only the
// phase of the text that follows.
type responsesRecord struct {
	Type  string `json:"type,omitempty"`
	Phase string `json:"phase,omitempty"`
}

func responsesRequest(cfg *Config, req *Request) map[string]any {
	body := map[string]any{
		"model": cfg.Model, "store": false, "stream": true, "input": responsesInput(cfg.source(), req.Messages),
	}
	if req.System != "" {
		body["instructions"] = req.System
	}
	if len(req.Tools) > 0 {
		tools := make([]responsesTool, len(req.Tools))
		for i, tool := range req.Tools {
			tools[i] = responsesTool{Type: "function", Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema}
		}
		body["tools"] = tools
		if req.NoToolCalls {
			body["tool_choice"] = "none"
		}
	}
	return body
}

// responsesInput maps the conversation to input items. OpenAI stores nothing, so the input
// has each item of the earlier turns.
func responsesInput(source string, messages []Message) []any {
	input := make([]any, 0, len(messages))
	for _, message := range messages {
		if message.Role == RoleAssistant {
			input = append(input, responsesOutput(source, message.Parts)...)
			continue
		}
		var text strings.Builder
		for _, part := range message.Parts {
			switch part := part.(type) {
			case Text:
				text.WriteString(part.Text)
			case ToolResult:
				input = append(input, responsesResult{Type: "function_call_output", CallID: part.CallID, Output: part.Content})
			}
		}
		if strings.TrimSpace(text.String()) != "" {
			input = append(input, responsesMessage{Role: RoleUser, Content: text.String()})
		}
	}
	return input
}

// responsesOutput maps an assistant message to the items that the model wrote. The API
// refuses reasoning without the item that it led to, so reasoning at the end drops out.
func responsesOutput(source string, parts []Part) []any {
	var items []any
	end, phase := 0, ""
	for _, part := range parts {
		switch part := part.(type) {
		case Reasoning:
			if part.Source != source {
				continue
			}
			if record := readable[responsesRecord](part.Data); record.Type != "" {
				items = append(items, part.Data)
			} else {
				phase = record.Phase
			}
			continue
		case Text:
			if strings.TrimSpace(part.Text) == "" {
				continue
			}
			items = append(items, responsesMessage{Role: RoleAssistant, Content: part.Text, Phase: phase})
			phase = ""
		case ToolCall:
			items = append(items, responsesCall{Type: "function_call", CallID: part.ID, Name: part.Name, Arguments: string(part.Input)})
		}
		end = len(items)
	}
	return items[:end]
}

// responsesDecoder builds the turn from the events of a Responses stream. Each output item
// comes whole in response.output_item.done; only text also counts in pieces. The turn is
// complete only at response.completed.
type responsesDecoder struct {
	source string // of the reasoning
	// limit is the most bytes of output, and written the bytes so far.
	limit, written int

	parts []Part
	// text is the text of the message that the stream is writing.
	text strings.Builder
	// wrote reports a finished message: the next one starts a new paragraph.
	wrote   bool
	calls   bool
	refused bool
	usage   Usage
}

type responsesError struct {
	Code    json.RawMessage `json:"code"`
	Message string          `json:"message"`
	Param   string          `json:"param"`
}

func (e *responsesError) apiError() *APIError {
	code := readable[string](e.Code)
	return &APIError{Message: cmp.Or(e.Message, code, "the model failed"), Code: code, Param: e.Param}
}

type responsesEvent struct {
	Type string `json:"type"`
	// Delta is a string in the events that the decoder reads.
	Delta    json.RawMessage `json:"delta"`
	Item     json.RawMessage `json:"item"`
	Response struct {
		Error             *responsesError `json:"error"`
		IncompleteDetails struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage struct {
			InputTokens        int `json:"input_tokens"`
			InputTokensDetails struct {
				CachedTokens     int `json:"cached_tokens"`
				CacheWriteTokens int `json:"cache_write_tokens"`
			} `json:"input_tokens_details"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"response"`
	// An error event has the fields of the error itself, or in error.
	responsesError
	Error *responsesError `json:"error"`
}

type responsesItem struct {
	Type             string          `json:"type"`
	Phase            string          `json:"phase"`
	Content          json.RawMessage `json:"content"`
	CallID           string          `json:"call_id"`
	Name             string          `json:"name"`
	Arguments        string          `json:"arguments"`
	EncryptedContent string          `json:"encrypted_content"`
}

func (d *responsesDecoder) decode(_ string, data []byte) ([]Event, bool, error) {
	var ev responsesEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, false, fmt.Errorf("decode a stream event: %w", err)
	}
	if used := ev.Response.Usage; used.InputTokens > 0 {
		d.usage = Usage{
			InputTokens: used.InputTokens, OutputTokens: used.OutputTokens,
			CacheReadTokens: used.InputTokensDetails.CachedTokens, CacheWriteTokens: used.InputTokensDetails.CacheWriteTokens,
		}
	}
	switch ev.Type {
	case "response.output_text.delta", "response.refusal.delta":
		delta := readable[string](ev.Delta)
		d.text.WriteString(delta)
		if d.wrote {
			delta, d.wrote = "\n\n"+delta, false
		}
		return d.bound([]Event{{Type: EventText, Text: delta}}, len(delta))
	case "response.function_call_arguments.delta":
		return d.bound(nil, len(readable[string](ev.Delta)))
	case "response.output_item.done":
		return d.finishItem(ev.Item)
	case "response.completed":
		stop := StopEnd
		switch {
		case d.calls:
			stop = StopToolUse
		case d.refused:
			stop = StopRefusal
		}
		return d.finish(nil, stop)
	case "response.incomplete":
		return d.finish(nil, responsesStop(ev.Response.IncompleteDetails.Reason))
	case "response.failed":
		return nil, false, cmp.Or(ev.Response.Error, &responsesError{}).apiError()
	case "error":
		return nil, false, cmp.Or(ev.Error, &ev.responsesError).apiError()
	}
	return nil, false, nil
}

// bound counts output, and ends the turn when it is over the limit. The server then sends no
// usage, so the turn has the output that came, as an estimate.
func (d *responsesDecoder) bound(events []Event, written int) ([]Event, bool, error) {
	d.written += written
	if d.written <= d.limit {
		return events, false, nil
	}
	d.usage.OutputTokens = d.written / responsesBytesPerToken
	return d.finish(events, StopMaxTokens)
}

// finishItem adds an output item to the turn's message. A tool call is complete here, so its
// event goes out now.
func (d *responsesDecoder) finishItem(raw json.RawMessage) ([]Event, bool, error) {
	var item responsesItem
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, false, fmt.Errorf("decode an output item: %w", err)
	}
	switch item.Type {
	case "message":
		var text strings.Builder
		for _, part := range readable[[]struct{ Type, Text, Refusal string }](item.Content) {
			text.WriteString(part.Text + part.Refusal)
			d.refused = d.refused || part.Type == "refusal"
		}
		if item.Phase != "" {
			phase, err := json.Marshal(responsesRecord{Phase: item.Phase})
			if err != nil {
				return nil, false, fmt.Errorf("encode the phase of a message: %w", err)
			}
			d.parts = append(d.parts, Reasoning{Source: d.source, Data: phase})
		}
		d.parts = append(d.parts, Text{Text: text.String()})
		d.text.Reset()
		d.wrote = true
	case "function_call":
		call := ToolCall{ID: item.CallID, Name: item.Name, Input: json.RawMessage(cmp.Or(item.Arguments, "{}"))}
		d.parts = append(d.parts, call)
		d.calls = true
		return []Event{{Type: EventToolCall, ToolCall: call}}, false, nil
	case "reasoning":
		// Without its encrypted content, OpenAI would look for the item in its store.
		if item.EncryptedContent != "" {
			d.parts = append(d.parts, Reasoning{Source: d.source, Data: raw})
		}
	}
	return nil, false, nil
}

// finish ends the turn, with the text of a message that the stream did not finish.
func (d *responsesDecoder) finish(events []Event, stop StopReason) ([]Event, bool, error) {
	if d.text.Len() > 0 {
		d.parts = append(d.parts, Text{Text: d.text.String()})
	}
	turn := Turn{Message: Message{Role: RoleAssistant, Parts: d.parts}, Stop: stop, Usage: d.usage}
	return append(events, Event{Type: EventDone, Turn: turn}), true, nil
}

func responsesStop(reason string) StopReason {
	switch reason {
	case "max_output_tokens":
		return StopMaxTokens
	case "content_filter":
		return StopRefusal
	}
	return StopReason(reason)
}

// PlanModel is a model that the plan of an account can use.
type PlanModel struct {
	// ID is the model of a request, and Name what the provider calls it for people.
	ID, Name string
}

// PlanModels asks the server at baseURL for the models of the account with the access token
// token, in the order of the server.
func PlanModels(ctx context.Context, baseURL, token string) ([]PlanModel, error) {
	var list struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Visibility  string `json:"visibility"`
		} `json:"models"`
	}
	if err := getJSON(ctx, baseURL+"/models", token, &list); err != nil {
		return nil, err
	}
	models := make([]PlanModel, 0, len(list.Models))
	for _, model := range list.Models {
		if model.Visibility == "list" {
			models = append(models, PlanModel{ID: model.Slug, Name: cmp.Or(model.DisplayName, model.Slug)})
		}
	}
	return models, nil
}
