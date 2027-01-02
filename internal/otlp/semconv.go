package otlp

import (
	"cmp"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/aryanvijaywargia/continua/internal/ingest"
)

// OpenTelemetry GenAI span attributes, as semantic-conventions-genai v0.1.0 defines them
// (https://github.com/open-telemetry/semantic-conventions-genai/tree/v0.1.0). It is the
// first release after the conventions left semantic-conventions at v1.41.0, and they are
// still Development status. An older exporter may still send the v1.41.0 names marked
// deprecated below; each is read only when its replacement is missing.
const (
	attrGenAIOperation        = "gen_ai.operation.name"
	attrGenAIRequestModel     = "gen_ai.request.model"
	attrGenAIResponseModel    = "gen_ai.response.model"
	attrGenAIProvider         = "gen_ai.provider.name"
	attrGenAISystem           = "gen_ai.system" // deprecated: gen_ai.provider.name
	attrGenAIInputTokens      = "gen_ai.usage.input_tokens"
	attrGenAIOutputTokens     = "gen_ai.usage.output_tokens"
	attrGenAIPromptTokens     = "gen_ai.usage.prompt_tokens"     // deprecated: gen_ai.usage.input_tokens
	attrGenAICompletionTokens = "gen_ai.usage.completion_tokens" // deprecated: gen_ai.usage.output_tokens
	attrGenAIConversationID   = "gen_ai.conversation.id"
	attrGenAIAgentName        = "gen_ai.agent.name"
	attrGenAIToolName         = "gen_ai.tool.name"
	attrGenAIToolCallID       = "gen_ai.tool.call.id"
	attrGenAIInputMessages    = "gen_ai.input.messages"
	attrGenAIOutputMessages   = "gen_ai.output.messages"
	attrGenAIToolCallArgs     = "gen_ai.tool.call.arguments"
	attrGenAIToolCallResult   = "gen_ai.tool.call.result"

	// Before the message attributes, semantic-conventions v1.26.0 put content on span
	// events: the prompt in a gen_ai.content.prompt event's gen_ai.prompt attribute, the
	// completion in a gen_ai.content.completion event's gen_ai.completion attribute.
	eventGenAIPrompt     = "gen_ai.content.prompt"
	eventGenAICompletion = "gen_ai.content.completion"
	attrGenAIPrompt      = "gen_ai.prompt"
	attrGenAICompletion  = "gen_ai.completion"
)

// OpenInference span attributes
// (https://github.com/Arize-ai/openinference/blob/main/spec/attributes/semantic-conventions.md).
const (
	attrOIModel            = "llm.model_name"
	attrOIProvider         = "llm.provider"
	attrOIPromptTokens     = "llm.token_count.prompt"
	attrOICompletionTokens = "llm.token_count.completion"
	attrOITotalTokens      = "llm.token_count.total"
	attrOIInputValue       = "input.value"
	attrOIInputMimeType    = "input.mime_type"
	attrOIOutputValue      = "output.value"
	attrOIOutputMimeType   = "output.mime_type"
	attrOIToolName         = "tool.name"
)

// Keys of the agent and tool identity on spans.metadata. A span has no column for them.
const (
	metaAgentNameKey  = "agent_name"
	metaToolNameKey   = "tool_name"
	metaToolCallIDKey = "tool_call_id"
)

const mimeTypeJSON = "application/json"

// spanTypeByGenAIOperation maps the gen_ai.operation.name values of an inference,
// embeddings, retrieval, agent, workflow, or tool operation onto Continua span types. A
// workflow is an orchestration step, Continua's chain, rather than an agent.
var spanTypeByGenAIOperation = map[string]string{
	"chat":               "llm",
	"generate_content":   "llm",
	"text_completion":    "llm",
	"realtime_inference": "llm",
	"embeddings":         "embedding",
	"retrieval":          "retrieval",
	"create_agent":       "agent",
	"invoke_agent":       "agent",
	"invoke_workflow":    "chain",
	"execute_tool":       "tool",
}

// payloadSource lists where a span's input or output comes from, in precedence order:
// the GenAI attributes, then the v1.26.0 content event, then the OpenInference value, then the
// attribute of a vendor. LangSmith puts the names of the content event on the span itself.
type payloadSource struct {
	genAI            []string
	event, eventAttr string
	value, mimeType  string
	vendor           []string
}

var (
	inputSource = payloadSource{
		genAI: []string{attrGenAIInputMessages, attrGenAIToolCallArgs},
		event: eventGenAIPrompt, eventAttr: attrGenAIPrompt,
		value: attrOIInputValue, mimeType: attrOIInputMimeType,
		vendor: []string{attrLangfuseInput, attrGenAIPrompt},
	}
	outputSource = payloadSource{
		genAI: []string{attrGenAIOutputMessages, attrGenAIToolCallResult},
		event: eventGenAICompletion, eventAttr: attrGenAICompletion,
		value: attrOIOutputValue, mimeType: attrOIOutputMimeType,
		vendor: []string{attrLangfuseOutput, attrGenAICompletion},
	}
)

// take returns the payload with the highest precedence and deletes every payload
// attribute: the winner moves to the span's input or output, where the normal truncation
// applies, and a loser, usually the same content from another convention, is dropped. The
// attribute of a vendor with other content, such as the input that the code gave Langfuse for
// a span of another instrumentation, stays in the metadata. A content event stays a span event, attribute included, so its payload is a copy.
func (s *payloadSource) take(attrs map[string]any, events []ingest.EventInput) any {
	var payload any
	for _, key := range s.genAI {
		if value := attrs[key]; isPayload(value) {
			delete(attrs, key)
			if payload == nil {
				payload = decodeJSONText(value)
			}
		}
	}
	if payload == nil {
		for _, event := range events {
			if event.Message != nil && *event.Message == s.event && isPayload(event.Payload[s.eventAttr]) {
				payload = decodeJSONText(event.Payload[s.eventAttr])
				break
			}
		}
	}
	if value := attrs[s.value]; isPayload(value) {
		delete(attrs, s.value)
		if payload == nil {
			payload = value
			if stringAttr(attrs, s.mimeType) == mimeTypeJSON {
				payload = decodeJSONText(value)
			}
		}
	}
	for _, key := range s.vendor {
		value := attrs[key]
		if !isPayload(value) {
			continue
		}
		decoded := decodeJSONText(value)
		if payload == nil {
			payload = decoded
		}
		if reflect.DeepEqual(payload, decoded) {
			delete(attrs, key)
		}
	}
	return payload
}

func isPayload(value any) bool {
	return value != nil && value != ""
}

// decodeJSONText decodes a payload sent as JSON text: a GenAI content attribute from an
// exporter older than v0.1.0, which made them structured values, or an OpenInference
// value whose mime type is JSON. Anything but one JSON object or array stays as it was
// sent, and so does JSON with an escaped NUL character, which ingest rejects, or with a number that
// is far out of the range of a float64, such as 1e200000.
func decodeJSONText(value any) any {
	text, ok := value.(string)
	if !ok || strings.Contains(text, `\u0000`) {
		return value
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var decoded any
	if decoder.Decode(&decoded) != nil || strings.Trim(text[decoder.InputOffset():], " \t\r\n") != "" || !storable(decoded) {
		return value
	}
	switch decoded.(type) {
	case map[string]any, []any:
		return decoded
	default:
		return value
	}
}

// storable reports whether each number in a decoded JSON value has a magnitude and a length
// of at most 1,000 digits.
func storable(value any) bool {
	const limit = 1000
	switch value := value.(type) {
	case json.Number:
		digits, exponent, _ := strings.Cut(strings.ToLower(value.String()), "e")
		power, err := strconv.Atoi(cmp.Or(exponent, "0"))
		return err == nil && len(digits) <= limit && power >= -limit && power <= limit
	case []any:
		return !slices.ContainsFunc(value, func(item any) bool { return !storable(item) })
	case map[string]any:
		for _, item := range value {
			if !storable(item) {
				return false
			}
		}
	}
	return true
}

// tokenUsage returns a span's input, output, and total token counts, all from one family:
// GenAI when it sends either count, else OpenInference, else Langfuse. llm.token_count.total
// counts the OpenInference tokens only, so GenAI counts are totalled by adding them. Native
// ingest rejects a total without either count, so a span with neither gets no total. A
// LangSmith run that returns the answer of a model call also sends the tokens of that call,
// which has a span of its own.
func tokenUsage(attrs map[string]any) (input, output, total *int64) {
	switch strings.ToLower(stringAttr(attrs, attrLangSmithKind)) {
	case "", "llm", "embedding":
	default:
		return nil, nil, nil
	}
	input = tokenCount(attrs, attrGenAIInputTokens, attrGenAIPromptTokens)
	output = tokenCount(attrs, attrGenAIOutputTokens, attrGenAICompletionTokens)
	if input == nil && output == nil {
		input = tokenCount(attrs, attrOIPromptTokens)
		output = tokenCount(attrs, attrOICompletionTokens)
		total = tokenCount(attrs, attrOITotalTokens)
	}
	if input == nil && output == nil {
		input, output, total = langfuseUsage(attrs)
	}
	if input == nil && output == nil {
		return nil, nil, nil
	}
	if total == nil {
		var sum int64 // each count is at most ingest.MaxTokenCount, so the sum cannot overflow
		for _, count := range []*int64{input, output} {
			if count != nil {
				sum += *count
			}
		}
		total = &sum
	}
	return input, output, total
}

// tokenCount reads the first of keys that holds an integer from 0 to ingest.MaxTokenCount. Any
// other value or type reads as absent; the attribute stays in metadata either way.
func tokenCount(attrs map[string]any, keys ...string) *int64 {
	for _, key := range keys {
		if value, ok := attrs[key].(int64); ok && value >= 0 && value <= ingest.MaxTokenCount {
			return &value
		}
	}
	return nil
}

// spanMetadata is the raw otel envelope plus the agent and tool identity.
func spanMetadata(otel, attrs map[string]any) map[string]any {
	metadata := map[string]any{metaOTelKey: otel}
	for key, value := range map[string]string{
		metaAgentNameKey:  stringAttr(attrs, attrGenAIAgentName),
		metaToolNameKey:   cmp.Or(stringAttr(attrs, attrGenAIToolName), stringAttr(attrs, attrOIToolName)),
		metaToolCallIDKey: stringAttr(attrs, attrGenAIToolCallID),
	} {
		if value != "" {
			metadata[key] = value
		}
	}
	return metadata
}
