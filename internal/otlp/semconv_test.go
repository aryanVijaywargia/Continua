package otlp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

// canonicalJSON re-encodes JSON text so two encodings of one value compare equal.
func canonicalJSON(t *testing.T, text string) string {
	t.Helper()

	var value any
	require.NoError(t, json.Unmarshal([]byte(text), &value))
	return marshalJSON(t, value)
}

func marshalJSON(t *testing.T, value any) string {
	t.Helper()

	if value == nil {
		return ""
	}
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	var decoded any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	raw, err = json.Marshal(decoded)
	require.NoError(t, err)
	return string(raw)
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
			attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "create_agent"), stringKV(attrSpanKind, "AGENT")},
			want:  "agent",
		},
		{name: "an operation with no Continua type", attrs: []*commonpb.KeyValue{stringKV(attrGenAIOperation, "create_agent")}},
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
			name:  "GenAI beats OpenInference",
			attrs: []*commonpb.KeyValue{intKV(attrOIPromptTokens, 1), intKV(attrGenAIInputTokens, 24)},
			want:  []int64{24, 0, 24},
		},
		{name: "output tokens only", attrs: []*commonpb.KeyValue{intKV(attrGenAIOutputTokens, 7)}, want: []int64{0, 7, 7}},
		{
			// Native ingest rejects a total without an input or output count.
			name:  "a total alone is not kept",
			attrs: []*commonpb.KeyValue{intKV(attrOITotalTokens, 97)},
		},
		{name: "a count sent as text is not a count", attrs: []*commonpb.KeyValue{stringKV(attrGenAIInputTokens, "24")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			span := normalizeOne(t, tt.attrs)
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
			name:      "GenAI beats OpenInference",
			attrs:     []*commonpb.KeyValue{stringKV(attrOIInputValue, "oi"), stringKV(attrGenAIInputMessages, `[{"role":"user"}]`)},
			wantInput: `[{"role":"user"}]`,
			wantKept:  []string{attrOIInputValue},
		},
		{
			name:       "text that is not a JSON object or array stays text",
			attrs:      []*commonpb.KeyValue{stringKV(attrGenAIInputMessages, "plain prompt"), stringKV(attrGenAIToolCallResult, "42")},
			wantInput:  `"plain prompt"`,
			wantOutput: `"42"`,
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
			assert.Equal(t, canonicalJSONOrEmpty(t, tt.wantInput), marshalJSON(t, span.Input))
			assert.Equal(t, canonicalJSONOrEmpty(t, tt.wantOutput), marshalJSON(t, span.Output))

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

func canonicalJSONOrEmpty(t *testing.T, text string) string {
	t.Helper()

	if text == "" {
		return ""
	}
	return canonicalJSON(t, text)
}

// The fixtures are trimmed OTLP/JSON exports in the shape each exporter writes them:
// OpenLLMetry (Traceloop) 0.64 instrumenting an OpenAI chat call inside a workflow,
// OpenInference's LangChain instrumentation running a tool-calling chain, and Google ADK
// 2.16 invoking an agent that calls a tool.
func TestNormalizeMapsExporterFixtures(t *testing.T) {
	t.Parallel()

	type mapped struct {
		Type, Model, Provider       string
		Tokens                      []int64 // input, output, total
		Input, Output               string  // JSON
		AgentName, Tool, ToolCallID any
	}
	tests := []struct {
		file    string
		session string
		spans   map[string]mapped
		// unmapped names one attribute per span that must stay in metadata.otel.attributes.
		unmapped map[string]string
	}{
		{
			file: "openllmetry_openai_chat.json",
			spans: map[string]mapped{
				"joke_generator.workflow": {},
				"openai.chat": {
					Type: "llm", Model: "gpt-4o-mini-2024-07-18", Provider: "openai", Tokens: []int64{24, 18, 42},
					Input: `[{"role":"system","parts":[{"content":"You are a funny assistant.","type":"text"}]},
						{"role":"user","parts":[{"content":"Tell me a joke about otters","type":"text"}]}]`,
					Output: `[{"role":"assistant","finish_reason":"stop","parts":[{"type":"text",
						"content":"Why don't otters ever lose at cards? They always keep a good grip on their hand."}]}]`,
				},
			},
			unmapped: map[string]string{
				"joke_generator.workflow": "traceloop.entity.input",
				"openai.chat":             "gen_ai.usage.total_tokens",
			},
		},
		{
			file:    "openinference_langchain_tool_call.json",
			session: "chat-7f3a",
			spans: map[string]mapped{
				"weather_agent": {
					Type:   "chain",
					Input:  `{"input":"What is the weather in Paris?"}`,
					Output: `{"output":"It is sunny and 22 C in Paris."}`,
				},
				"ChatOpenAI": {
					Type: "llm", Model: "gpt-4o-mini-2024-07-18", Provider: "openai", Tokens: []int64{82, 15, 97},
					Input: `{"messages":[[{"type":"human","content":"What is the weather in Paris?"}]]}`,
					Output: `{"generations":[[{"type":"ChatGeneration","message":{"type":"ai",
						"tool_calls":[{"name":"get_weather","args":{"city":"Paris"},"id":"call_Qx8f2mJb"}]}}]]}`,
				},
				"get_weather": {
					Type: "tool", Tool: "get_weather",
					Input:  `"{'city': 'Paris'}"`,
					Output: `"It is sunny and 22 C in Paris."`,
				},
			},
			unmapped: map[string]string{
				"weather_agent": "input.mime_type",
				"ChatOpenAI":    "llm.input_messages.0.message.content",
				"get_weather":   "tool.description",
			},
		},
		{
			file:    "google_adk_agent_tool_call.json",
			session: "5f1c0a52-9b8e-4d0e-a3c4-2f6d1e7b9a10",
			spans: map[string]mapped{
				"invoke_agent weather_agent": {Type: "agent", AgentName: "weather_agent"},
				"generate_content gemini-2.5-flash": {
					Type: "llm", Model: "gemini-2.5-flash", Provider: "gcp.gemini", Tokens: []int64{112, 21, 133},
				},
				"execute_tool get_weather": {
					Type: "tool", AgentName: "weather_agent", Tool: "get_weather",
					ToolCallID: "adk-6c1d2f0e-8a4b-4f5e-9c7d-3b2a1e0f9d8c",
					Input:      `{"city":"Paris"}`,
					Output:     `{"status":"success","report":"Sunny, 22 C"}`,
				},
			},
			unmapped: map[string]string{
				"invoke_agent weather_agent":        "gen_ai.agent.description",
				"generate_content gemini-2.5-flash": "gen_ai.response.finish_reasons",
				"execute_tool get_weather":          "gen_ai.tool.type",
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
				want, ok := tt.spans[span.Name]
				require.True(t, ok, "unexpected span %q", span.Name)
				if want.Input != "" {
					want.Input = canonicalJSON(t, strings.TrimSpace(want.Input))
				}
				if want.Output != "" {
					want.Output = canonicalJSON(t, strings.TrimSpace(want.Output))
				}

				got := mapped{
					Type: deref(span.Type), Model: deref(span.Model), Provider: deref(span.Provider),
					Input: marshalJSON(t, span.Input), Output: marshalJSON(t, span.Output),
					AgentName: span.Metadata[metaAgentNameKey], Tool: span.Metadata[metaToolNameKey],
					ToolCallID: span.Metadata[metaToolCallIDKey],
				}
				if span.TotalTokens != nil {
					got.Tokens = []int64{deref(span.PromptTokens), deref(span.CompletionTokens), *span.TotalTokens}
				}
				assert.Equal(t, want, got, span.Name)
				assert.Contains(t, otelAttributes(t, span), tt.unmapped[span.Name], span.Name)
			}
		})
	}
}
