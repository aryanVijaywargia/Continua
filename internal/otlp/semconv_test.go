package otlp

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/continua-ai/continua/internal/ingest"
)

// normalizeOne normalizes one root span carrying attrs and events.
func normalizeOne(t *testing.T, attrs []*commonpb.KeyValue, events ...*tracepb.Span_Event) ingest.SpanInput {
	t.Helper()

	span := withAttrs(testSpan(testRootID, "", "root", 0, time.Second), attrs...)
	span.Events = events
	req, partial, err := Normalize(exportOf(nil, span), "batch")
	require.NoError(t, err)
	require.Nil(t, partial)
	require.Len(t, req.Spans, 1)
	return req.Spans[0]
}

func otelAttributes(t *testing.T, span ingest.SpanInput) map[string]any {
	t.Helper()

	otel, ok := span.Metadata[metaOTelKey].(map[string]any)
	require.True(t, ok)
	attrs, ok := otel[metaAttributesKey].(map[string]any)
	require.True(t, ok)
	return attrs
}

// assertJSON asserts that value encodes to the JSON want; an empty want means no value.
func assertJSON(t *testing.T, want string, value any, msgAndArgs ...any) {
	t.Helper()

	got, err := json.Marshal(value)
	require.NoError(t, err)
	assert.JSONEq(t, cmp.Or(want, "null"), string(got), msgAndArgs...)
}

func deref[T any](value *T) T {
	var zero T
	if value == nil {
		return zero
	}
	return *value
}

func TestNormalizeMapsTheGenAIOperationToTheSpanType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		attrs []*commonpb.KeyValue
		want  string
	}{
		{name: "chat", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "chat")}, want: "llm"},
		{name: "text_completion", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "text_completion")}, want: "llm"},
		{name: "generate_content", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "generate_content")}, want: "llm"},
		{name: "realtime_inference", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "realtime_inference")}, want: "llm"},
		{name: "create_agent", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "create_agent")}, want: "agent"},
		{name: "invoke_agent", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "invoke_agent")}, want: "agent"},
		{name: "invoke_workflow", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "invoke_workflow")}, want: "chain"},
		{name: "execute_tool", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "execute_tool")}, want: "tool"},
		{name: "embeddings", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "embeddings")}, want: "embedding"},
		{name: "retrieval", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "retrieval")}, want: "retrieval"},
		{
			name:  "the GenAI operation beats the OpenInference span kind",
			attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "execute_tool"), stringKV(attrSpanKind, "LLM")},
			want:  "tool",
		},
		{
			name:  "an operation with no Continua type falls back to the OpenInference span kind",
			attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "fetch_response"), stringKV(attrSpanKind, "LLM")},
			want:  "llm",
		},
		{name: "an operation with no Continua type", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "fetch_response")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, deref(normalizeOne(t, tt.attrs).Type))
		})
	}
}

func TestNormalizeMapsModelAndProvider(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		attrs        []*commonpb.KeyValue
		wantModel    string
		wantProvider string
	}{
		{
			// The response names the model that served the request, such as a dated snapshot
			// of the requested alias.
			name: "the response model beats the request model",
			attrs: []*commonpb.KeyValue{
				stringKV(attrGenAIRequestModel, "gpt-4o-mini"),
				stringKV(attrGenAIResponseModel, "gpt-4o-mini-2024-07-18"),
			},
			wantModel: "gpt-4o-mini-2024-07-18",
		},
		{name: "request model only", attrs: []*commonpb.KeyValue{stringKV(attrGenAIRequestModel, "gpt-4o-mini")}, wantModel: "gpt-4o-mini"},
		{
			name:      "GenAI beats OpenInference",
			attrs:     []*commonpb.KeyValue{stringKV(attrOIModel, "oi-model"), stringKV(attrGenAIRequestModel, "genai-model")},
			wantModel: "genai-model",
		},
		{name: "OpenInference model", attrs: []*commonpb.KeyValue{stringKV(attrOIModel, "claude-sonnet-4")}, wantModel: "claude-sonnet-4"},
		{
			name:         "gen_ai.provider.name beats the deprecated gen_ai.system",
			attrs:        []*commonpb.KeyValue{stringKV(attrGenAISystem, "gemini"), stringKV(attrGenAIProvider, "gcp.gemini")},
			wantProvider: "gcp.gemini",
		},
		{name: "gen_ai.system when gen_ai.provider.name is missing", attrs: []*commonpb.KeyValue{stringKV(attrGenAISystem, "openai")}, wantProvider: "openai"},
		{
			name:         "GenAI provider beats OpenInference",
			attrs:        []*commonpb.KeyValue{stringKV(attrOIProvider, "azure"), stringKV(attrGenAISystem, "openai")},
			wantProvider: "openai",
		},
		{name: "OpenInference provider", attrs: []*commonpb.KeyValue{stringKV(attrOIProvider, "anthropic")}, wantProvider: "anthropic"},
		{name: "neither", attrs: []*commonpb.KeyValue{stringKV("model", "not a model attribute")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			span := normalizeOne(t, tt.attrs)
			assert.Equal(t, tt.wantModel, deref(span.Model))
			assert.Equal(t, tt.wantProvider, deref(span.Provider))
		})
	}
}

func TestNormalizeMapsTokenCounts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		attrs []*commonpb.KeyValue
		want  []int64 // input, output, total; nil when the span has no counts
	}{
		{
			name:  "input and output tokens",
			attrs: []*commonpb.KeyValue{intKV(attrGenAIInputTokens, 24), intKV(attrGenAIOutputTokens, 18)},
			want:  []int64{24, 18, 42},
		},
		{
			name:  "deprecated prompt and completion tokens",
			attrs: []*commonpb.KeyValue{intKV(attrGenAIPromptTokens, 10), intKV(attrGenAICompletionTokens, 5)},
			want:  []int64{10, 5, 15},
		},
		{
			name: "the current names beat the deprecated ones",
			attrs: []*commonpb.KeyValue{
				intKV(attrGenAIPromptTokens, 1), intKV(attrGenAIInputTokens, 24),
				intKV(attrGenAICompletionTokens, 1), intKV(attrGenAIOutputTokens, 18),
			},
			want: []int64{24, 18, 42},
		},
		{
			name: "OpenInference token counts",
			attrs: []*commonpb.KeyValue{
				intKV(attrOIPromptTokens, 82), intKV(attrOICompletionTokens, 15), intKV(attrOITotalTokens, 97),
			},
			want: []int64{82, 15, 97},
		},
		{
			name: "GenAI beats OpenInference",
			attrs: []*commonpb.KeyValue{
				intKV(attrOIPromptTokens, 1), intKV(attrOICompletionTokens, 2), intKV(attrGenAIInputTokens, 24),
			},
			want: []int64{24, 0, 24},
		},
		{
			// The OpenInference total counts the OpenInference tokens, not the GenAI ones.
			name: "an OpenInference total does not total GenAI counts",
			attrs: []*commonpb.KeyValue{
				intKV(attrGenAIInputTokens, 24), intKV(attrGenAIOutputTokens, 18), intKV(attrOITotalTokens, 97),
			},
			want: []int64{24, 18, 42},
		},
		{name: "output tokens only", attrs: []*commonpb.KeyValue{intKV(attrGenAIOutputTokens, 7)}, want: []int64{0, 7, 7}},
		{
			// Native ingest rejects a total without an input or output count.
			name:  "a total alone is not kept",
			attrs: []*commonpb.KeyValue{intKV(attrOITotalTokens, 97)},
		},
		{name: "a count sent as text is not a count", attrs: []*commonpb.KeyValue{stringKV(attrGenAIInputTokens, "24")}},
		{name: "a negative count is not a count", attrs: []*commonpb.KeyValue{intKV(attrGenAIInputTokens, -1)}},
		{
			name:  "a count above ingest.MaxTokenCount is not a count",
			attrs: []*commonpb.KeyValue{intKV(attrGenAIInputTokens, ingest.MaxTokenCount+1), intKV(attrGenAIOutputTokens, 5)},
			want:  []int64{0, 5, 5},
		},
		{
			name:  "ingest.MaxTokenCount is a count",
			attrs: []*commonpb.KeyValue{intKV(attrGenAIInputTokens, ingest.MaxTokenCount), intKV(attrGenAIOutputTokens, ingest.MaxTokenCount)},
			want:  []int64{ingest.MaxTokenCount, ingest.MaxTokenCount, 2 * ingest.MaxTokenCount},
		},
		{
			// Counts this large overflowed the sum, and the trace rollup's bigint SUM.
			name:  "counts near the int64 maximum are not counts",
			attrs: []*commonpb.KeyValue{intKV(attrGenAIInputTokens, math.MaxInt64), intKV(attrGenAIOutputTokens, math.MaxInt64)},
		},
		{
			name: "an out-of-range OpenInference total is not used",
			attrs: []*commonpb.KeyValue{
				intKV(attrOIPromptTokens, 82), intKV(attrOICompletionTokens, 15), intKV(attrOITotalTokens, math.MaxInt64),
			},
			want: []int64{82, 15, 97},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			span := normalizeOne(t, tt.attrs)
			// Every token attribute stays in metadata.otel.attributes, mapped or not.
			assert.Len(t, otelAttributes(t, span), len(tt.attrs))
			if tt.want == nil {
				assert.Nil(t, span.PromptTokens)
				assert.Nil(t, span.CompletionTokens)
				assert.Nil(t, span.TotalTokens)
				return
			}
			require.NotNil(t, span.TotalTokens)
			assert.Equal(t, tt.want, []int64{deref(span.PromptTokens), deref(span.CompletionTokens), *span.TotalTokens})
		})
	}
}

func TestNormalizeMapsAgentAndToolIdentity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		attrs []*commonpb.KeyValue
		want  map[string]any
	}{
		{
			name: "GenAI agent, tool, and tool call id",
			attrs: []*commonpb.KeyValue{
				stringKV(attrGenAIAgentName, "weather_agent"),
				stringKV(attrGenAIToolName, "get_weather"),
				stringKV(attrGenAIToolCallID, "call_mszuSIzqtI65i1wAUOE8w5H4"),
			},
			want: map[string]any{
				metaAgentNameKey: "weather_agent", metaToolNameKey: "get_weather", metaToolCallIDKey: "call_mszuSIzqtI65i1wAUOE8w5H4",
			},
		},
		{
			name:  "OpenInference tool name",
			attrs: []*commonpb.KeyValue{stringKV(attrOIToolName, "get_weather")},
			want:  map[string]any{metaToolNameKey: "get_weather"},
		},
		{
			name:  "GenAI beats OpenInference",
			attrs: []*commonpb.KeyValue{stringKV(attrOIToolName, "oi_tool"), stringKV(attrGenAIToolName, "genai_tool")},
			want:  map[string]any{metaToolNameKey: "genai_tool"},
		},
		{name: "none", attrs: []*commonpb.KeyValue{stringKV("tool", "not a tool attribute")}, want: map[string]any{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			metadata := normalizeOne(t, tt.attrs).Metadata
			got := map[string]any{}
			for _, key := range []string{metaAgentNameKey, metaToolNameKey, metaToolCallIDKey} {
				if value, ok := metadata[key]; ok {
					got[key] = value
				}
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func anyArray(values ...*commonpb.AnyValue) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: values}}}
}

func anyKVList(values ...*commonpb.KeyValue) *commonpb.AnyValue {
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: values}}}
}

func TestNormalizeMapsInputAndOutputPayloads(t *testing.T) {
	t.Parallel()

	// semantic-conventions-genai v0.1.0 requires a structured value for the messages.
	structuredMessages := &commonpb.KeyValue{Key: attrGenAIInputMessages, Value: anyArray(anyKVList(
		stringKV("role", "user"),
		&commonpb.KeyValue{Key: "parts", Value: anyArray(anyKVList(stringKV("type", "text"), stringKV("content", "hi")))},
	))}

	tests := []struct {
		name       string
		attrs      []*commonpb.KeyValue
		events     []*tracepb.Span_Event
		wantInput  string // JSON
		wantOutput string // JSON
		wantKept   []string
	}{
		{
			name:      "structured input messages",
			attrs:     []*commonpb.KeyValue{structuredMessages},
			wantInput: `[{"role":"user","parts":[{"type":"text","content":"hi"}]}]`,
		},
		{
			name: "messages sent as JSON text, as exporters did before v0.1.0",
			attrs: []*commonpb.KeyValue{
				stringKV(attrGenAIInputMessages, `[{"role":"user","parts":[{"type":"text","content":"hi"}]}]`),
				stringKV(attrGenAIOutputMessages, `[{"role":"assistant","parts":[{"type":"text","content":"hello"}],"finish_reason":"stop"}]`),
			},
			wantInput:  `[{"role":"user","parts":[{"type":"text","content":"hi"}]}]`,
			wantOutput: `[{"role":"assistant","parts":[{"type":"text","content":"hello"}],"finish_reason":"stop"}]`,
		},
		{
			name: "tool call arguments and result",
			attrs: []*commonpb.KeyValue{
				stringKV(attrGenAIToolCallArgs, `{"city":"Paris"}`),
				stringKV(attrGenAIToolCallResult, `{"report":"Sunny"}`),
			},
			wantInput:  `{"city":"Paris"}`,
			wantOutput: `{"report":"Sunny"}`,
		},
		{
			name: "the v1.26.0 prompt and completion events",
			events: []*tracepb.Span_Event{
				{Name: eventGenAIPrompt, Attributes: []*commonpb.KeyValue{stringKV(attrGenAIPrompt, `[{"role":"user","content":"hi"}]`)}},
				{Name: eventGenAICompletion, Attributes: []*commonpb.KeyValue{stringKV(attrGenAICompletion, "user: hello")}},
			},
			wantInput:  `[{"role":"user","content":"hi"}]`,
			wantOutput: `"user: hello"`,
		},
		{
			name:      "messages beat the content events",
			attrs:     []*commonpb.KeyValue{stringKV(attrGenAIInputMessages, `[{"role":"user"}]`)},
			events:    []*tracepb.Span_Event{{Name: eventGenAIPrompt, Attributes: []*commonpb.KeyValue{stringKV(attrGenAIPrompt, "old")}}},
			wantInput: `[{"role":"user"}]`,
		},
		{
			name: "OpenInference JSON values",
			attrs: []*commonpb.KeyValue{
				stringKV(attrOIInputValue, `{"question":"weather?"}`), stringKV(attrOIInputMimeType, "application/json"),
				stringKV(attrOIOutputValue, `{"answer":"sunny"}`), stringKV(attrOIOutputMimeType, "application/json"),
			},
			wantInput:  `{"question":"weather?"}`,
			wantOutput: `{"answer":"sunny"}`,
			wantKept:   []string{attrOIInputMimeType, attrOIOutputMimeType},
		},
		{
			name:       "an OpenInference value without a JSON mime type stays text",
			attrs:      []*commonpb.KeyValue{stringKV(attrOIInputValue, `{"looks":"like json"}`), stringKV(attrOIOutputValue, "sunny")},
			wantInput:  `"{\"looks\":\"like json\"}"`,
			wantOutput: `"sunny"`,
		},
		{
			// The losing attribute holds the same content in another shape; it is not kept.
			name:      "GenAI beats OpenInference",
			attrs:     []*commonpb.KeyValue{stringKV(attrOIInputValue, "oi"), stringKV(attrGenAIInputMessages, `[{"role":"user"}]`)},
			wantInput: `[{"role":"user"}]`,
		},
		{
			name:      "the content event beats OpenInference",
			attrs:     []*commonpb.KeyValue{stringKV(attrOIInputValue, "oi")},
			events:    []*tracepb.Span_Event{{Name: eventGenAIPrompt, Attributes: []*commonpb.KeyValue{stringKV(attrGenAIPrompt, "from the event")}}},
			wantInput: `"from the event"`,
		},
		{
			name: "messages beat tool call arguments",
			attrs: []*commonpb.KeyValue{
				stringKV(attrGenAIToolCallArgs, `{"city":"Paris"}`), stringKV(attrGenAIInputMessages, `[{"role":"user"}]`),
			},
			wantInput: `[{"role":"user"}]`,
		},
		{
			name:       "text that is not a JSON object or array stays text",
			attrs:      []*commonpb.KeyValue{stringKV(attrGenAIInputMessages, "plain prompt"), stringKV(attrGenAIToolCallResult, "42")},
			wantInput:  `"plain prompt"`,
			wantOutput: `"42"`,
		},
		{
			name:      "JSON text with trailing data stays text",
			attrs:     []*commonpb.KeyValue{stringKV(attrGenAIInputMessages, `[{"role":"user"}] [{"role":"system"}]`)},
			wantInput: `"[{\"role\":\"user\"}] [{\"role\":\"system\"}]"`,
		},
		{
			name:      "JSON text with a trailing bracket stays text",
			attrs:     []*commonpb.KeyValue{stringKV(attrGenAIInputMessages, `{"role":"user"}]`)},
			wantInput: `"{\"role\":\"user\"}]"`,
		},
		{
			name:      "JSON text with trailing whitespace is JSON",
			attrs:     []*commonpb.KeyValue{stringKV(attrGenAIInputMessages, "[{\"role\":\"user\"}]\n ")},
			wantInput: `[{"role":"user"}]`,
		},
		{
			// Postgres stores a NUL character in neither text nor jsonb.
			name:      "JSON text that escapes a NUL stays text",
			attrs:     []*commonpb.KeyValue{stringKV(attrGenAIInputMessages, `[{"content":"a\u0000b"}]`)},
			wantInput: `"[{\"content\":\"a\\u0000b\"}]"`,
		},
		{
			name:      "an empty attribute is no payload",
			attrs:     []*commonpb.KeyValue{stringKV(attrGenAIInputMessages, ""), stringKV(attrOIInputValue, "from OpenInference")},
			wantInput: `"from OpenInference"`,
			wantKept:  []string{attrGenAIInputMessages},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			span := normalizeOne(t, tt.attrs, tt.events...)
			assertJSON(t, tt.wantInput, span.Input)
			assertJSON(t, tt.wantOutput, span.Output)

			// A payload attribute is moved to the input or output, not copied; every other
			// attribute stays in metadata.otel.attributes.
			kept := map[string]bool{}
			for _, key := range tt.wantKept {
				kept[key] = true
			}
			attrs := otelAttributes(t, span)
			for _, attr := range tt.attrs {
				_, inMetadata := attrs[attr.GetKey()]
				assert.Equal(t, kept[attr.GetKey()], inMetadata, attr.GetKey())
			}
			assert.Len(t, attrs, len(tt.wantKept))
		})
	}
}

// sentAttr returns the string value of attribute key on the exported span spanID.
func sentAttr(t *testing.T, export *coltracepb.ExportTraceServiceRequest, spanID, key string) string {
	t.Helper()

	for _, resourceSpans := range export.GetResourceSpans() {
		for _, scopeSpans := range resourceSpans.GetScopeSpans() {
			for _, span := range scopeSpans.GetSpans() {
				if hex.EncodeToString(span.GetSpanId()) != spanID {
					continue
				}
				for _, kv := range span.GetAttributes() {
					if kv.GetKey() == key {
						return kv.GetValue().GetStringValue()
					}
				}
			}
		}
	}
	require.Failf(t, "attribute not sent", "span %s has no %s attribute", spanID, key)
	return ""
}

// The fixtures are real exports, captured by running each instrumentation against a local
// stub of the OpenAI chat completions API, so the model replies are canned. An in-process
// exporter wrote what the OTLP/HTTP exporter would send, as OTLP/JSON:
//   - openllmetry_openai_chat.json: traceloop-sdk 0.64.0 (opentelemetry-instrumentation-openai
//     0.64.0) tracing an OpenAI chat call in a workflow.
//   - openinference_langchain_tool_call.json: openinference-instrumentation-langchain 0.1.92
//     (langchain-core 1.9.4, langchain-openai 1.8.8) tracing a tool-calling chain.
//   - google_adk_agent_tool_call.json: google-adk 2.16.1 running an agent that calls a tool,
//     with a LiteLLM OpenAI model and OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=SPAN_ONLY.
func TestNormalizeMapsExporterFixtures(t *testing.T) {
	t.Parallel()

	// payload names the sent attribute a span's input or output came from.
	type payload struct {
		attr string
		json bool // the attribute is JSON text, which the payload holds decoded
	}
	type mapped struct {
		Name, Type, Model, Provider string
		Tokens                      []int64 // input, output, total
		Cost                        float64
		Status, Level               string // Status is empty for completed
		Input, Output               payload
		AgentName, Tool, ToolCallID any
	}
	tests := []struct {
		file    string
		session string
		spans   map[string]mapped // by span id
		// unmapped names one attribute per span that must stay in metadata.otel.attributes.
		unmapped map[string]string
	}{
		{
			file: "openllmetry_openai_chat.json",
			spans: map[string]mapped{
				"3eb4cbebf4215776": {Name: "joke_generator.workflow"},
				"a7337b6375725ddb": {
					Name: "openai.chat", Type: "llm", Model: "gpt-4o-mini-2024-07-18", Provider: "openai",
					Tokens: []int64{24, 18, 42},
					Input:  payload{attrGenAIInputMessages, true}, Output: payload{attrGenAIOutputMessages, true},
				},
			},
			unmapped: map[string]string{
				"3eb4cbebf4215776": "traceloop.entity.input",
				"a7337b6375725ddb": "gen_ai.usage.total_tokens",
			},
		},
		{
			file:    "openinference_langchain_tool_call.json",
			session: "chat-7f3a",
			spans: map[string]mapped{
				"816c86cb6b778451": {
					Name: "weather_agent", Type: "agent",
					Input: payload{attr: attrOIInputValue}, Output: payload{attr: attrOIOutputValue},
				},
				"e4cbd732540c6eca": {
					Name: "ChatOpenAI", Type: "llm", Model: "gpt-4o-mini-2024-07-18", Provider: "openai",
					Tokens: []int64{82, 15, 97},
					Input:  payload{attrOIInputValue, true}, Output: payload{attrOIOutputValue, true},
				},
				"3a52ef9cd6fe0944": {
					Name: "get_weather", Type: "tool", Tool: "get_weather",
					Input: payload{attr: attrOIInputValue}, Output: payload{attrOIOutputValue, true},
				},
				"1f5bb337f774c8d8": {
					Name: "ChatOpenAI", Type: "llm", Model: "gpt-4o-mini-2024-07-18", Provider: "openai",
					Tokens: []int64{104, 11, 115},
					Input:  payload{attrOIInputValue, true}, Output: payload{attrOIOutputValue, true},
				},
			},
			unmapped: map[string]string{
				"816c86cb6b778451": "openinference.span.kind",
				"e4cbd732540c6eca": "llm.input_messages.0.message.content",
				"3a52ef9cd6fe0944": "tool.description",
				"1f5bb337f774c8d8": "llm.output_messages.0.message.content",
			},
		},
		{
			file:    "google_adk_agent_tool_call.json",
			session: "98146014-0a2c-40b2-856c-89e4b824285b",
			spans: map[string]mapped{
				"ed88832a2b63a5a9": {Name: "invoke_workflow weather_agent", Type: "chain"},
				"b9482f538c588954": {Name: "invoke_agent weather_agent", Type: "agent", AgentName: "weather_agent"},
				"b82908b810503ae2": {
					Name: "generate_content openai/gpt-4o-mini", Type: "llm", Model: "gpt-4o-mini-2024-07-18",
					Provider: "openai", Tokens: []int64{82, 15, 97}, AgentName: "weather_agent",
					Input: payload{attrGenAIInputMessages, true}, Output: payload{attrGenAIOutputMessages, true},
				},
				"149e63316a4e83f3": {
					Name: "execute_tool get_weather", Type: "tool", AgentName: "weather_agent", Tool: "get_weather",
					ToolCallID: "call_Qx8f2mJbT1sV0aZcK4nR",
					Input:      payload{attrGenAIToolCallArgs, true}, Output: payload{attrGenAIToolCallResult, true},
				},
				"f3d88678208c88cf": {
					Name: "generate_content openai/gpt-4o-mini", Type: "llm", Model: "gpt-4o-mini-2024-07-18",
					Provider: "openai", Tokens: []int64{104, 11, 115}, AgentName: "weather_agent",
					Input: payload{attrGenAIInputMessages, true}, Output: payload{attrGenAIOutputMessages, true},
				},
			},
			unmapped: map[string]string{
				"ed88832a2b63a5a9": "gen_ai.workflow.name",
				"b9482f538c588954": "gen_ai.agent.description",
				"b82908b810503ae2": "gen_ai.system_instructions",
				"149e63316a4e83f3": "gen_ai.tool.type",
				"f3d88678208c88cf": "gen_ai.tool.definitions",
			},
		},
		{
			file:    "langfuse_sdk.json",
			session: "chat-1",
			spans: map[string]mapped{
				"15029b176806886b": {
					Name: "answer", Type: "agent",
					Input: payload{attrLangfuseInput, true}, Output: payload{attr: attrLangfuseOutput},
				},
				"3a2d9f78e7da0c8b": {
					Name: "call model", Type: "llm", Model: "gpt-4o-mini", Tokens: []int64{12, 5, 17}, Cost: 0.003,
					Input: payload{attrLangfuseInput, true}, Output: payload{attrLangfuseOutput, true},
				},
				"b22cd4b764c4abd5": {
					Name: "lookup", Type: "retrieval", Status: statusFailed, Level: "error",
					Input: payload{attr: attrLangfuseInput},
				},
			},
			unmapped: map[string]string{
				"15029b176806886b": "langfuse.internal.is_app_root",
				"3a2d9f78e7da0c8b": attrLangfuseUsage,
				"b22cd4b764c4abd5": attrLangfuseStatusMessage,
			},
		},
		{
			// The SDK sends "embeddings" as the GenAI operation of a retriever, and the tokens of
			// a model call also on the chain that returns its answer.
			file:    "langsmith_sdk.json",
			session: "chat-1",
			spans: map[string]mapped{
				"19183f878ccc40c8": {
					Name: "answer", Type: "chain", Provider: "langchain",
					Input: payload{attrGenAIPrompt, true}, Output: payload{attrGenAICompletion, true},
				},
				"80346fa086f534ac": {
					Name: "lookup", Type: "retrieval", Provider: "langchain",
					Input: payload{attrGenAIPrompt, true}, Output: payload{attrGenAICompletion, true},
				},
				"93749db43901102c": {
					Name: "call model", Type: "llm", Model: "gpt-4o-mini", Provider: "openai", Tokens: []int64{12, 5, 17},
					Input: payload{attrGenAIPrompt, true}, Output: payload{attrGenAICompletion, true},
				},
			},
			unmapped: map[string]string{
				"19183f878ccc40c8": "langsmith.trace.session_name",
				"80346fa086f534ac": attrLangSmithKind,
				"93749db43901102c": "gen_ai.usage.total_tokens",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			t.Parallel()

			body, err := os.ReadFile(filepath.Join("testdata", tt.file))
			require.NoError(t, err)
			var export coltracepb.ExportTraceServiceRequest
			require.NoError(t, UnmarshalJSON(body, &export))
			req, partial, err := Normalize(&export, "batch")
			require.NoError(t, err)
			require.Nil(t, partial)

			require.Len(t, req.Traces, 1)
			assert.Equal(t, tt.session, deref(req.Traces[0].SessionID))
			require.Len(t, req.Spans, len(tt.spans))
			for _, span := range req.Spans {
				want, ok := tt.spans[span.SpanID]
				require.True(t, ok, "unexpected span %s %q", span.SpanID, span.Name)
				attrs := otelAttributes(t, span)
				for _, check := range []struct {
					want payload
					got  any
				}{{want.Input, span.Input}, {want.Output, span.Output}} {
					if check.want.attr == "" {
						assert.Nil(t, check.got, span.SpanID)
						continue
					}
					sent := sentAttr(t, &export, span.SpanID, check.want.attr)
					if check.want.json {
						assertJSON(t, sent, check.got, span.SpanID)
					} else {
						assert.Equal(t, sent, check.got, span.SpanID)
					}
					assert.NotContains(t, attrs, check.want.attr, span.SpanID)
				}
				want.Input, want.Output = payload{}, payload{}

				got := mapped{
					Name: span.Name, Type: deref(span.Type), Model: deref(span.Model), Provider: deref(span.Provider),
					AgentName: span.Metadata[metaAgentNameKey], Tool: span.Metadata[metaToolNameKey],
					ToolCallID: span.Metadata[metaToolCallIDKey],
					Cost:       deref(span.TotalCost), Level: deref(span.Level),
				}
				if status := deref(span.Status); status != statusCompleted {
					got.Status = status
				}
				if span.TotalTokens != nil {
					got.Tokens = []int64{deref(span.PromptTokens), deref(span.CompletionTokens), *span.TotalTokens}
				}
				assert.Equal(t, want, got, span.SpanID)
				assert.Contains(t, attrs, tt.unmapped[span.SpanID], span.SpanID)
			}
		})
	}
}
