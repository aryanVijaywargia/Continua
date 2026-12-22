package otlp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/continua-ai/continua/internal/ingest"
)

func ptr[T any](value T) *T { return &value }

func doubleKV(key string, value float64) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: value}}}
}

func TestNormalizeMapsVendorTraceFields(t *testing.T) {
	t.Parallel()

	tooLong := strings.Repeat("x", ingest.MaxIdentityBytes+1)
	tests := []struct {
		name  string
		attrs []*commonpb.KeyValue
		want  ingest.TraceInput // SessionID, UserID, Name, Tags, Environment and Release
	}{
		{
			name: "Langfuse",
			attrs: []*commonpb.KeyValue{
				stringKV(attrLangfuseSessionID, "chat"), stringKV(attrLangfuseUserID, "ann"), stringKV(attrLangfuseTraceName, "answer"),
				stringKV(attrLangfuseEnvironment, "staging"), stringKV(attrLangfuseRelease, "v42"),
				{Key: attrLangfuseTags, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{
					stringKV("", "a").Value, stringKV("", "b").Value, stringKV("", "a").Value, intKV("", 1).Value,
				}}}}},
			},
			want: ingest.TraceInput{
				SessionID: ptr("chat"), UserID: ptr("ann"), Name: ptr("answer"),
				Tags: []string{"a", "b"}, Environment: ptr("staging"), Release: ptr("v42"),
			},
		},
		{
			// langsmith.trace.session_id is the tracing project.
			name:  "LangSmith",
			attrs: []*commonpb.KeyValue{stringKV("langsmith.trace.session_id", "project"), stringKV(attrLangSmithThreadID, "thread"), stringKV(attrLangSmithUserID, "ann")},
			want:  ingest.TraceInput{SessionID: ptr("thread"), UserID: ptr("ann"), Name: ptr("root")},
		},
		{
			name: "the standard attributes win",
			attrs: []*commonpb.KeyValue{
				stringKV(attrLangfuseSessionID, "vendor"), stringKV(attrLangfuseUserID, "vendor"), stringKV(attrLangfuseTraceName, "vendor"),
				stringKV(attrGenAIConversationID, "conversation"), stringKV(attrUserID, "ann"), stringKV(attrWorkflowName, "workflow"),
			},
			want: ingest.TraceInput{SessionID: ptr("conversation"), UserID: ptr("ann"), Name: ptr("workflow")},
		},
		{
			name: "an id over the limit does not reject the trace",
			attrs: []*commonpb.KeyValue{
				stringKV(attrLangfuseUserID, tooLong), stringKV(attrLangSmithSessionID, tooLong), stringKV(attrLangSmithThreadID, "thread"),
			},
			want: ingest.TraceInput{SessionID: ptr("thread"), Name: ptr("root")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req, partial, err := Normalize(exportOf(nil, withAttrs(testSpan(testRootID, "", "root", 0, time.Second), tt.attrs...)), "batch")
			require.NoError(t, err)
			require.Nil(t, partial)
			got := req.Traces[0]
			assert.Equal(t, tt.want, ingest.TraceInput{
				SessionID: got.SessionID, UserID: got.UserID, Name: got.Name,
				Tags: got.Tags, Environment: got.Environment, Release: got.Release,
			})
			assert.Equal(t, got.UserID, got.SessionContext.UserID)
		})
	}
}

func TestNormalizeMapsCost(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		attrs []*commonpb.KeyValue
		want  *float64
	}{
		"no cost":                       {},
		"gen_ai.usage.cost":             {attrs: []*commonpb.KeyValue{doubleKV(attrGenAICost, 0.25), doubleKV(attrOICost, 9)}, want: ptr(0.25)},
		"gen_ai.usage.cost as text":     {attrs: []*commonpb.KeyValue{stringKV(attrGenAICost, "0.25")}, want: ptr(0.25)},
		"OpenInference":                 {attrs: []*commonpb.KeyValue{intKV(attrOICost, 2)}, want: ptr(2.0)},
		"Langfuse, total":               {attrs: []*commonpb.KeyValue{stringKV(attrLangfuseCost, `{"input":1,"output":2,"total":4.5}`)}, want: ptr(4.5)},
		"Langfuse, parts":               {attrs: []*commonpb.KeyValue{stringKV(attrLangfuseCost, `{"input":1,"output":0.5}`)}, want: ptr(1.5)},
		"Langfuse, no numbers":          {attrs: []*commonpb.KeyValue{stringKV(attrLangfuseCost, `{"input":null}`)}},
		"Langfuse, no JSON":             {attrs: []*commonpb.KeyValue{stringKV(attrLangfuseCost, "free")}},
		"out of range falls through":    {attrs: []*commonpb.KeyValue{doubleKV(attrGenAICost, -1), doubleKV(attrOICost, 0.5)}, want: ptr(0.5)},
		"over the limit reads as empty": {attrs: []*commonpb.KeyValue{doubleKV(attrGenAICost, 1e12), stringKV(attrOICost, "NaN")}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, normalizeOne(t, tt.attrs).TotalCost)
		})
	}
}

func TestNormalizeMapsTheLangfuseLevel(t *testing.T) {
	t.Parallel()

	unset := withAttrs(testSpan(testRootID, "", "root", 0, time.Second),
		stringKV(attrLangfuseLevel, "ERROR"), stringKV(attrLangfuseStatusMessage, "no index"))
	unset.Status = nil
	req, _, err := Normalize(exportOf(nil, unset), "batch")
	require.NoError(t, err)
	span := req.Spans[0]
	assert.Equal(t, []string{statusFailed, "error", "no index"}, []string{deref(span.Status), deref(span.Level), deref(span.StatusMessage)})

	span = normalizeOne(t, []*commonpb.KeyValue{stringKV(attrLangfuseLevel, "WARNING")})
	assert.Equal(t, []string{statusCompleted, "warning"}, []string{deref(span.Status), deref(span.Level)})

	assert.Nil(t, normalizeOne(t, []*commonpb.KeyValue{stringKV(attrLangfuseLevel, "loud")}).Level)
}

// Only the attribute gives an event a Continua type: another producer can name an event wait.
func TestNormalizeReadsTheContinuaEventType(t *testing.T) {
	t.Parallel()

	event := func(name string, attrs ...*commonpb.KeyValue) *tracepb.Span_Event {
		return &tracepb.Span_Event{Name: name, Attributes: attrs}
	}
	span := testSpan(testRootID, "", "root", 0, time.Second)
	span.Events = []*tracepb.Span_Event{
		event("picked", stringKV(attrContinuaEventType, "decision"), stringKV("question", "Which?"), stringKV("chosen", "a")),
		event("decision"),
		event("other", stringKV(attrContinuaEventType, "party")),
	}
	req, _, err := Normalize(exportOf(nil, span), "batch")
	require.NoError(t, err)
	types := make([]string, 0, len(req.Events))
	for _, event := range req.Events {
		types = append(types, deref(event.EventType))
	}
	assert.Equal(t, []string{"decision", "", ""}, types)
	assert.Equal(t, "Which?", req.Events[0].Payload["question"])
}

// The LangChain handler of Langfuse counts the cached and the reasoning tokens apart.
func TestNormalizeAddsThePartsOfLangfuseUsage(t *testing.T) {
	t.Parallel()

	for usage, want := range map[string][]int64{
		`{"input":100,"output":10,"total":1050,"input_cache_read":900,"output_reasoning":40,"input_priority":100}`: {1000, 50, 1050},
		`{"input":100,"output":10,"input_cache_read":900}`:                                                         {1000, 10, 1010},
		`{"input":1000,"output":50,"total":1050,"input_cached_tokens":900}`:                                        {1000, 50, 1050},
		`{"input":100,"output":50,"total":1050,"cached_modality_TEXT":900}`:                                        {1000, 50, 1050},
		`{"input":100,"output":5,"input_tokens":100}`:                                                              {100, 5, 105},
		`{"input":100,"output":50,"cache_read_input_tokens":800,"cache_creation_input_tokens":100}`:                {1000, 50, 1050},
		`{"prompt_tokens":1000,"completion_tokens":50,"input_cached":900}`:                                         {1000, 50, 1050},
	} {
		span := normalizeOne(t, []*commonpb.KeyValue{stringKV(attrLangfuseUsage, usage)})
		assert.Equal(t, want, []int64{*span.PromptTokens, *span.CompletionTokens, *span.TotalTokens}, usage)
	}
}

func TestNormalizeKeepsAnotherLangfuseInput(t *testing.T) {
	t.Parallel()

	for vendor, kept := range map[string]bool{`{"q":1}`: false, `{"q":2}`: true} {
		span := normalizeOne(t, []*commonpb.KeyValue{
			stringKV(attrOIInputValue, `{"q":1}`), stringKV(attrOIInputMimeType, mimeTypeJSON), stringKV(attrLangfuseInput, vendor),
		})
		assert.Equal(t, map[string]any{"q": json.Number("1")}, span.Input)
		attrs := span.Metadata[metaOTelKey].(map[string]any)[metaAttributesKey].(map[string]any)
		assert.Equal(t, kept, attrs[attrLangfuseInput] != nil, vendor)
	}
}

// Postgres rejects such a number, and with it the whole export.
func TestNormalizeKeepsHugeNumbersAsText(t *testing.T) {
	t.Parallel()

	for _, text := range []string{`[1e200000]`, `{"a":[1e-200000]}`, `[1e99999999999999999999]`, "[" + strings.Repeat("9", 2000) + "]"} {
		assert.Equal(t, text, normalizeOne(t, []*commonpb.KeyValue{stringKV(attrGenAIPrompt, text)}).Input)
	}
	assert.IsType(t, []any{}, normalizeOne(t, []*commonpb.KeyValue{stringKV(attrGenAIPrompt, `[1.5e300, -2, 0.1]`)}).Input)
}
