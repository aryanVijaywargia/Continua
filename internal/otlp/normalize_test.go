package otlp

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/aryanvijaywargia/continua/internal/ingest"
)

func TestNormalizeValidatesIDs(t *testing.T) {
	t.Parallel()

	traceID := bytes.Repeat([]byte{0x01}, 16)
	spanID := bytes.Repeat([]byte{0x02}, 8)
	validLink := func() *tracepb.Span_Link {
		return &tracepb.Span_Link{TraceId: bytes.Repeat([]byte{0x03}, 16), SpanId: bytes.Repeat([]byte{0x04}, 8)}
	}

	tests := []struct {
		name     string
		mutate   func(span *tracepb.Span)
		noParent bool
		wantErr  bool
	}{
		{name: "valid IDs", mutate: func(*tracepb.Span) {}},
		{name: "all-zero trace ID", mutate: func(s *tracepb.Span) { s.TraceId = make([]byte, 16) }, wantErr: true},
		{name: "all-zero span ID", mutate: func(s *tracepb.Span) { s.SpanId = make([]byte, 8) }, wantErr: true},
		{name: "empty parent span ID means no parent", mutate: func(s *tracepb.Span) { s.ParentSpanId = nil }, noParent: true},
		{name: "all-zero parent span ID means no parent", mutate: func(s *tracepb.Span) { s.ParentSpanId = make([]byte, 8) }, noParent: true},
		{name: "empty link trace ID", mutate: func(s *tracepb.Span) { s.Links[0].TraceId = nil }, wantErr: true},
		{name: "short link trace ID", mutate: func(s *tracepb.Span) { s.Links[0].TraceId = traceID[:8] }, wantErr: true},
		{name: "empty link span ID", mutate: func(s *tracepb.Span) { s.Links[0].SpanId = nil }, wantErr: true},
		{name: "short link span ID", mutate: func(s *tracepb.Span) { s.Links[0].SpanId = spanID[:4] }, wantErr: true},
		{
			// The OTel trace API says SDKs SHOULD record a link to an invalid (all-zero)
			// SpanContext when it carries attributes or a TraceState, so exporters send them.
			name: "all-zero link IDs",
			mutate: func(s *tracepb.Span) {
				s.Links[0].TraceId = make([]byte, 16)
				s.Links[0].SpanId = make([]byte, 8)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			span := &tracepb.Span{
				TraceId:           traceID,
				SpanId:            spanID,
				ParentSpanId:      bytes.Repeat([]byte{0x05}, 8),
				Name:              "span",
				StartTimeUnixNano: 1,
				Links:             []*tracepb.Span_Link{validLink()},
			}
			tt.mutate(span)
			export := &coltracepb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
				ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{span}}},
			}}}

			req, _, err := Normalize(export, "batch")
			if tt.wantErr {
				require.ErrorIs(t, err, ErrInvalidExport)
				return
			}
			require.NoError(t, err)
			if tt.noParent {
				assert.Nil(t, req.Spans[0].ParentSpanID)
				return
			}
			require.NotNil(t, req.Spans[0].ParentSpanID)
			assert.Equal(t, "0505050505050505", *req.Spans[0].ParentSpanID)
		})
	}
}

const (
	testTraceA = "0101010101010101010101010101010a"
	testRootID = "000000000000000a"
	testChild  = "000000000000000b"
	testOther  = "000000000000000c"
)

var testStart = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// testSpan builds a finished, OK span of trace testTraceA. A parentHex of "" makes it a root.
func testSpan(spanHex, parentHex, name string, start, end time.Duration) *tracepb.Span {
	span := &tracepb.Span{
		TraceId:           mustHex(testTraceA),
		SpanId:            mustHex(spanHex),
		ParentSpanId:      mustHex(parentHex),
		Name:              name,
		StartTimeUnixNano: uint64(testStart.Add(start).UnixNano()), //nolint:gosec // positive test timestamps
		Status:            &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
	}
	if end != 0 {
		span.EndTimeUnixNano = uint64(testStart.Add(end).UnixNano()) //nolint:gosec // positive test timestamps
	}
	return span
}

func mustHex(text string) []byte {
	raw, err := hex.DecodeString(text)
	if err != nil {
		panic(err)
	}
	return raw
}

func exportOf(resourceAttrs []*commonpb.KeyValue, spans ...*tracepb.Span) *coltracepb.ExportTraceServiceRequest {
	return &coltracepb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource:   &resourcepb.Resource{Attributes: resourceAttrs},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}},
	}}}
}

func withAttrs(span *tracepb.Span, attrs ...*commonpb.KeyValue) *tracepb.Span {
	span.Attributes = attrs
	return span
}

func stringKV(key, value string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}}}
}

func intKV(key string, value int64) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: value}}}
}

func spanIDs(req *ingest.IngestRequest) []string {
	ids := make([]string, 0, len(req.Spans))
	for _, span := range req.Spans {
		ids = append(ids, span.SpanID)
	}
	return ids
}

// An OTLP exporter treats a 400 as permanent, so one bad span used to cost every other
// span of the export (#385, #387).
func TestNormalizeRejectsOnlyTheBadSpans(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func(span *tracepb.Span)
	}{
		{name: "no start time", mutate: func(s *tracepb.Span) { s.StartTimeUnixNano = 0 }},
		{name: "ends before it starts", mutate: func(s *tracepb.Span) { s.EndTimeUnixNano = s.StartTimeUnixNano - 1 }},
		{name: "NUL in name", mutate: func(s *tracepb.Span) { s.Name = "bad\x00name" }},
		{name: "NUL in attribute", mutate: func(s *tracepb.Span) { s.Attributes = []*commonpb.KeyValue{stringKV("k", "v\x00")} }},
		{name: "NUL in event name", mutate: func(s *tracepb.Span) { s.Events = []*tracepb.Span_Event{{Name: "e\x00"}} }},
		{name: "short trace id", mutate: func(s *tracepb.Span) { s.TraceId = s.TraceId[:8] }},
		{name: "short link span id", mutate: func(s *tracepb.Span) {
			s.Links = []*tracepb.Span_Link{{TraceId: mustHex(testTraceA), SpanId: []byte{1}}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			bad := testSpan(testChild, testRootID, "bad", time.Second, 2*time.Second)
			tt.mutate(bad)
			export := exportOf(nil, testSpan(testRootID, "", "root", 0, 3*time.Second), bad)

			req, partial, err := Normalize(export, "batch")
			require.NoError(t, err)
			assert.Equal(t, []string{testRootID}, spanIDs(req), "the good span is still ingested")
			require.NotNil(t, partial)
			assert.EqualValues(t, 1, partial.GetRejectedSpans())
			assert.NotEmpty(t, partial.GetErrorMessage())
		})
	}
}

func TestNormalizeFailsWhenEverySpanIsRejected(t *testing.T) {
	t.Parallel()

	span := testSpan(testRootID, "", "root", 0, time.Second)
	span.StartTimeUnixNano = 0

	_, _, err := Normalize(exportOf(nil, span), "batch")
	require.ErrorIs(t, err, ErrInvalidExport)
}

// The OTLP spec says a request with no telemetry SHOULD get a success response (#386).
func TestNormalizeAcceptsAnEmptyExport(t *testing.T) {
	t.Parallel()

	tests := map[string]*coltracepb.ExportTraceServiceRequest{
		"no resource spans": {},
		"no scope spans":    {ResourceSpans: []*tracepb.ResourceSpans{{}}},
		"no spans":          exportOf(nil),
	}
	for name, export := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req, partial, err := Normalize(export, "batch")
			require.NoError(t, err)
			assert.Nil(t, partial)
			assert.Empty(t, req.Spans)
			assert.Empty(t, req.Traces)
		})
	}
}

// The OTLP proto defines an empty span name as an unknown name, not an invalid span (#385).
func TestNormalizeKeepsASpanWithAnEmptyName(t *testing.T) {
	t.Parallel()

	req, partial, err := Normalize(exportOf(nil, testSpan(testRootID, "", "", 0, time.Second)), "batch")
	require.NoError(t, err)
	assert.Nil(t, partial)
	require.Len(t, req.Spans, 1)
	assert.NotEmpty(t, req.Spans[0].Name)
}

// A trace settles from its root span; spans from other exports only widen its start (#306).
func TestNormalizeDerivesTraceTimingAndStatusFromTheRootSpan(t *testing.T) {
	t.Parallel()

	failedRoot := testSpan(testRootID, "", "root", 0, 3*time.Second)
	failedRoot.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR}

	tests := []struct {
		name       string
		spans      []*tracepb.Span
		wantStart  time.Duration
		wantEnd    time.Duration
		wantStatus string
	}{
		{
			name: "completed root",
			spans: []*tracepb.Span{
				testSpan(testChild, testRootID, "child", time.Second, 2*time.Second),
				testSpan(testRootID, "", "root", 0, 3*time.Second),
			},
			wantEnd:    3 * time.Second,
			wantStatus: "completed",
		},
		{
			name: "failed root",
			spans: []*tracepb.Span{
				testSpan(testChild, testRootID, "child", time.Second, 2*time.Second),
				failedRoot,
			},
			wantEnd:    3 * time.Second,
			wantStatus: "failed",
		},
		{
			name: "children only",
			spans: []*tracepb.Span{
				testSpan(testOther, testRootID, "late", 2*time.Second, 4*time.Second),
				testSpan(testChild, testRootID, "early", time.Second, 2*time.Second),
			},
			wantStart: time.Second,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req, _, err := Normalize(exportOf(nil, tt.spans...), "batch")
			require.NoError(t, err)
			require.Len(t, req.Traces, 1)
			trace := req.Traces[0]

			require.NotNil(t, trace.StartTime)
			assert.Equal(t, testStart.Add(tt.wantStart), *trace.StartTime)
			if tt.wantStatus == "" {
				assert.Nil(t, trace.Status, "only the root span can settle a trace")
				assert.Nil(t, trace.EndTime)
				return
			}
			require.NotNil(t, trace.Status)
			assert.Equal(t, tt.wantStatus, *trace.Status)
			require.NotNil(t, trace.EndTime)
			assert.Equal(t, testStart.Add(tt.wantEnd), *trace.EndTime)
		})
	}
}

// A child-only export used to create a nameless trace (#307).
func TestNormalizeNamesTheTrace(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		spans      []*tracepb.Span
		wantName   string
		wantSource ingest.TraceNameSource
	}{
		{
			name: "workflow name beats the root name",
			spans: []*tracepb.Span{
				testSpan(testRootID, "", "root", 0, time.Second),
				withAttrs(testSpan(testChild, testRootID, "child", 0, time.Second), stringKV(attrWorkflowName, "workflow")),
			},
			wantName: "workflow",
		},
		{
			name: "root name",
			spans: []*tracepb.Span{
				testSpan(testChild, testRootID, "child", 0, time.Second),
				testSpan(testRootID, "", "root", 0, time.Second),
			},
			wantName:   "root",
			wantSource: ingest.TraceNameRootSpan,
		},
		{
			name: "children only fall back to the earliest span",
			spans: []*tracepb.Span{
				testSpan(testOther, testRootID, "later", 2*time.Second, 3*time.Second),
				testSpan(testChild, testRootID, "earliest", time.Second, 3*time.Second),
			},
			wantName:   "earliest",
			wantSource: ingest.TraceNameFallback,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req, _, err := Normalize(exportOf(nil, tt.spans...), "batch")
			require.NoError(t, err)
			require.Len(t, req.Traces, 1)
			require.NotNil(t, req.Traces[0].Name)
			assert.Equal(t, tt.wantName, *req.Traces[0].Name)
			assert.Equal(t, tt.wantSource, req.Traces[0].NameSource)
		})
	}
}

// session.id used to be read only as a string span attribute (#388).
func TestNormalizeResolvesTheSession(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		resource []*commonpb.KeyValue
		spans    []*tracepb.Span
		want     string
	}{
		{
			name:  "numeric session.id",
			spans: []*tracepb.Span{withAttrs(testSpan(testRootID, "", "root", 0, time.Second), intKV(attrSessionID, 12345))},
			want:  "12345",
		},
		{
			name:     "resource session.id",
			resource: []*commonpb.KeyValue{stringKV(attrSessionID, "from-resource")},
			spans:    []*tracepb.Span{testSpan(testRootID, "", "root", 0, time.Second)},
			want:     "from-resource",
		},
		{
			name:     "span session.id beats the resource",
			resource: []*commonpb.KeyValue{stringKV(attrSessionID, "from-resource")},
			spans:    []*tracepb.Span{withAttrs(testSpan(testRootID, "", "root", 0, time.Second), stringKV(attrSessionID, "from-span"))},
			want:     "from-span",
		},
		{
			name: "first span in the export wins",
			spans: []*tracepb.Span{
				withAttrs(testSpan(testChild, testRootID, "child", 0, time.Second), stringKV(attrSessionID, "first")),
				withAttrs(testSpan(testRootID, "", "root", 0, time.Second), stringKV(attrSessionID, "second")),
			},
			want: "first",
		},
		{
			name:  "gen_ai.conversation.id",
			spans: []*tracepb.Span{withAttrs(testSpan(testRootID, "", "root", 0, time.Second), stringKV(attrGenAIConversationID, "conversation"))},
			want:  "conversation",
		},
		{
			name: "session.id beats gen_ai.conversation.id",
			spans: []*tracepb.Span{
				withAttrs(testSpan(testChild, testRootID, "child", 0, time.Second), stringKV(attrGenAIConversationID, "conversation")),
				withAttrs(testSpan(testRootID, "", "root", 0, time.Second), stringKV(attrSessionID, "session")),
			},
			want: "session",
		},
		{
			name: "continua.session.id beats gen_ai.conversation.id",
			spans: []*tracepb.Span{withAttrs(testSpan(testRootID, "", "root", 0, time.Second),
				stringKV(attrGenAIConversationID, "conversation"), stringKV(attrContinuaSessionID, "continua"))},
			want: "continua",
		},
		{
			// Only an explicit session.id over the limit rejects the trace.
			name: "a gen_ai.conversation.id over the limit files no session",
			spans: []*tracepb.Span{withAttrs(testSpan(testRootID, "", "root", 0, time.Second),
				stringKV(attrGenAIConversationID, strings.Repeat("c", ingest.MaxIdentityBytes+1)))},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req, _, err := Normalize(exportOf(tt.resource, tt.spans...), "batch")
			require.NoError(t, err)
			require.Len(t, req.Traces, 1)
			assert.Equal(t, tt.want, deref(req.Traces[0].SessionID))
		})
	}
}

// Span events, exceptions, kind, and links used to be dropped without a trace (#384).
func TestNormalizeKeepsEventsKindAndLinks(t *testing.T) {
	t.Parallel()

	span := testSpan(testRootID, "", "root", 0, 3*time.Second)
	span.Kind = tracepb.Span_SPAN_KIND_CLIENT
	span.Events = []*tracepb.Span_Event{
		{Name: "cache miss", TimeUnixNano: uint64(testStart.Add(time.Second).UnixNano())}, //nolint:gosec // positive test timestamp
		{
			Name:         "exception",
			TimeUnixNano: uint64(testStart.Add(2 * time.Second).UnixNano()), //nolint:gosec // positive test timestamp
			Attributes: []*commonpb.KeyValue{
				stringKV("exception.type", "ValueError"),
				stringKV("exception.message", "bad input"),
				stringKV("exception.stacktrace", "Traceback (most recent call last): ..."),
			},
		},
	}
	span.Links = []*tracepb.Span_Link{{
		TraceId:    mustHex(testTraceA),
		SpanId:     mustHex(testOther),
		TraceState: "vendor=1",
		Attributes: []*commonpb.KeyValue{stringKV("link.reason", "retry")},
	}}

	req, _, err := Normalize(exportOf(nil, span), "batch")
	require.NoError(t, err)

	require.Len(t, req.Events, 2)
	logEvent, exception := req.Events[0], req.Events[1]
	assert.Equal(t, testRootID, logEvent.SpanID)
	assert.Equal(t, "cache miss", *logEvent.Message)
	assert.Nil(t, logEvent.EventType, "a plain span event is a log event")
	assert.Equal(t, testStart.Add(time.Second), *logEvent.EventTs)

	assert.Equal(t, "exception", *exception.EventType)
	assert.Equal(t, "error", *exception.Level)
	assert.Equal(t, "ValueError: bad input", *exception.Message)
	assert.Equal(t, "Traceback (most recent call last): ...", exception.Payload["exception.stacktrace"])
	require.NotNil(t, logEvent.IdempotencyKey)
	require.NotNil(t, exception.IdempotencyKey)
	assert.NotEqual(t, *logEvent.IdempotencyKey, *exception.IdempotencyKey)

	otel, ok := req.Spans[0].Metadata[metaOTelKey].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "SPAN_KIND_CLIENT", otel["kind"])
	assert.Equal(t, []map[string]any{{
		"trace_id":    testTraceA,
		"span_id":     testOther,
		"trace_state": "vendor=1",
		"attributes":  map[string]any{"link.reason": "retry"},
	}}, otel["links"])
}
