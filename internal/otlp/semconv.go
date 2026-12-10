package otlp

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/continua-ai/continua/internal/ingest"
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
	"chat":             "llm",
	"generate_content": "llm",
	"text_completion":  "llm",
	"embeddings":       "embedding",
	"retrieval":        "retrieval",
	"invoke_agent":     "agent",
	"invoke_workflow":  "chain",
	"execute_tool":     "tool",
}

// payloadSource lists where a span's input or output comes from, in precedence order:
// the GenAI attributes, then the v1.26.0 content event, then the OpenInference value.
type payloadSource struct {
	genAI            []string
	event, eventAttr string
	value, mimeType  string
}

var (
	inputSource = payloadSource{
		genAI: []string{attrGenAIInputMessages, attrGenAIToolCallArgs},
		event: eventGenAIPrompt, eventAttr: attrGenAIPrompt,
		value: attrOIInputValue, mimeType: attrOIInputMimeType,
	}
	outputSource = payloadSource{
		genAI: []string{attrGenAIOutputMessages, attrGenAIToolCallResult},
		event: eventGenAICompletion, eventAttr: attrGenAICompletion,
		value: attrOIOutputValue, mimeType: attrOIOutputMimeType,
	}
)

// take returns the payload and deletes the attribute it came from: the payload moves to
// the span's input or output, where the normal truncation applies, instead of being
// stored twice. A content event stays a span event.
func (s *payloadSource) take(attrs map[string]any, events []ingest.EventInput) any {
	for _, key := range s.genAI {
		if value := attrs[key]; isPayload(value) {
			delete(attrs, key)
			return decodeJSONText(value)
		}
	}
	for _, event := range events {
		if event.Message != nil && *event.Message == s.event && isPayload(event.Payload[s.eventAttr]) {
			return decodeJSONText(event.Payload[s.eventAttr])
		}
	}
	if value := attrs[s.value]; isPayload(value) {
		delete(attrs, s.value)
		if stringAttr(attrs, s.mimeType) == mimeTypeJSON {
			return decodeJSONText(value)
		}
		return value
	}
	return nil
}

func isPayload(value any) bool {
	return value != nil && value != ""
}

// decodeJSONText decodes a payload sent as JSON text: a GenAI content attribute from an
// exporter older than v0.1.0, which made them structured values, or an OpenInference
// value whose mime type is JSON. Anything but a JSON object or array stays as it was
// sent, and so does JSON that escapes a NUL character, which Postgres cannot store.
func decodeJSONText(value any) any {
	text, ok := value.(string)
	if !ok || strings.Contains(text, `\u0000`) || !json.Valid([]byte(text)) {
		return value
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return value
	}
	switch decoded.(type) {
	case map[string]any, []any:
		return decoded
	default:
		return value
	}
}

// int64Attr reads the first of keys that holds an integer; any other type reads as absent.
func int64Attr(attrs map[string]any, keys ...string) *int64 {
	for _, key := range keys {
		if value, ok := attrs[key].(int64); ok {
			return &value
		}
	}
	return nil
}

// totalTokens is llm.token_count.total, else the input plus the output count. Native
// ingest rejects a total without either count, so a span with neither gets no total.
func totalTokens(attrs map[string]any, input, output *int64) *int64 {
	if input == nil && output == nil {
		return nil
	}
	if total := int64Attr(attrs, attrOITotalTokens); total != nil {
		return total
	}
	var sum int64
	for _, count := range []*int64{input, output} {
		if count != nil {
			sum += *count
		}
	}
	return &sum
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
