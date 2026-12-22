// Package otlp adapts OTLP/HTTP trace exports into Continua's canonical
// session -> trace -> span ingest model. It is an adapter only: every export is
// normalized into an ingest.IngestRequest and written through the shared ingest
// write path, so OTLP producers land in exactly the same tables as native clients.
package otlp

import (
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/pkg/truncation"
)

// Attributes carrying session/user context.
//
// Precedence (issue #239): explicit Continua-native context beats the
// OpenTelemetry / OpenInference standard attributes, and anything the producer did
// not emit is left unknown rather than guessed from arbitrary keys.
const (
	attrSessionID    = "session.id"
	attrUserID       = "user.id"
	attrUserName     = "user.name"
	attrUserFullName = "user.full_name"
	attrWorkflowName = "gen_ai.workflow.name"
	attrSpanKind     = "openinference.span.kind"

	attrContinuaSessionID   = "continua.session.id"
	attrContinuaSessionName = "continua.session.name"
	attrContinuaUserID      = "continua.user.id"
	attrContinuaUserName    = "continua.user.name"
)

// Keys used to retain the raw OTLP envelope on spans.metadata.
const (
	metaOTelKey       = "otel"
	metaAttributesKey = "attributes"
	metaResourceKey   = "resource"
	metaScopeKey      = "scope"
	metaSchemaURLKey  = "schema_url"
	metaNameKey       = "name"
	metaVersionKey    = "version"
	metaKindKey       = "kind"
	metaLinksKey      = "links"
	metaTraceIDKey    = "trace_id"
	metaSpanIDKey     = "span_id"
	metaTraceStateKey = "trace_state"
	metaTruncatedKey  = "_truncated"
)

const (
	statusCompleted = "completed"
	statusFailed    = "failed"

	// unnamedSpan stands in for an empty span name, which the OTLP proto defines as
	// "equivalent to an unknown span name" rather than as an invalid span.
	unnamedSpan = "(unnamed)"
)

// The OpenTelemetry semantic convention for a recorded exception: an event named
// "exception" whose attributes carry the type, message, and stack trace.
const (
	exceptionEventName   = "exception"
	attrExceptionType    = "exception.type"
	attrExceptionMessage = "exception.message"
	eventTypeException   = "exception"
	eventLevelError      = "error"
)

// Limits on one export. OTLP is far denser than native JSON ingest — a span costs
// roughly 50 bytes on the wire — so the shared 5MB body ceiling admits an order of
// magnitude more work than it was calibrated for, and the resource attribute block
// is copied onto every span of its ResourceSpans. Both have to be bounded here.
const (
	// MaxSpansPerExport bounds the sequential span upserts one export can force into
	// a single open transaction.
	MaxSpansPerExport = 10000

	// MaxEventsPerExport bounds the span event inserts the same way. It admits a full
	// default OTel SDK batch: 512 spans with the SDK's limit of 128 events each.
	MaxEventsPerExport = 512 * 128

	// MaxResourceAttributesBytes bounds the resource attribute block. It is copied
	// onto every span, so its cost is multiplied by the span count.
	MaxResourceAttributesBytes = 8 * 1024

	// maxDisplayNameBytes bounds the free-text display fields materialized onto a session.
	maxDisplayNameBytes = 1024
)

// ErrInvalidExport marks an export the adapter cannot normalize; callers map it to 4xx.
var ErrInvalidExport = errors.New("invalid otlp export")

// spanTypeByOpenInferenceKind maps OpenInference span kinds onto Continua span types.
var spanTypeByOpenInferenceKind = map[string]string{
	"AGENT":     "agent",
	"CHAIN":     "chain",
	"EMBEDDING": "embedding",
	"EVALUATOR": "evaluator",
	"GUARDRAIL": "guardrail",
	"LLM":       "llm",
	"RETRIEVER": "retrieval",
	"TOOL":      "tool",
}

// Normalize converts an OTLP/HTTP export into a native ingest batch.
//
// A span that cannot be normalized is left out of the batch and counted in the returned
// partial success. An OTLP exporter does not retry a 400, so failing the export for one
// bad span used to lose every other span in it. Normalize returns an error only when the
// export has nothing to ingest: it is over the size limits, or every span is rejected.
// An export with no spans at all is not an error; the OTLP spec says it SHOULD succeed.
func Normalize(
	export *coltracepb.ExportTraceServiceRequest,
	batchKey string,
) (*ingest.IngestRequest, *coltracepb.ExportTracePartialSuccess, error) {
	// OTLP packs a span into roughly 50 bytes, an order of magnitude denser than the
	// native JSON the shared 5MB body ceiling was calibrated for, so the ceiling alone
	// admits six figures of sequential span upserts inside one open transaction.
	spanCount, eventCount := exportSize(export)
	if spanCount > MaxSpansPerExport {
		return nil, nil, fmt.Errorf("%w: export carries %d spans, the limit is %d", ErrInvalidExport, spanCount, MaxSpansPerExport)
	}
	if eventCount > MaxEventsPerExport {
		return nil, nil, fmt.Errorf("%w: export carries %d span events, the limit is %d", ErrInvalidExport, eventCount, MaxEventsPerExport)
	}

	traces := make(map[string]*traceContext)
	var rejected rejection

	for _, resourceSpans := range export.GetResourceSpans() {
		resourceAttrs, resource, resourceErr := resourceMetadata(resourceSpans)
		for _, scopeSpans := range resourceSpans.GetScopeSpans() {
			scope, scopeErr := scopeMetadata(scopeSpans)
			for _, span := range scopeSpans.GetSpans() {
				err := cmp.Or(resourceErr, scopeErr)
				if err == nil {
					err = addSpan(traces, span, resourceAttrs, resource, scope)
				}
				if err != nil {
					rejected.add(1, err)
				}
			}
		}
	}

	// Traces are upserted in slice order, so the order decides which rows a transaction
	// locks first. Ordering by first-span appearance means two concurrent exports over
	// an overlapping set of traces can take those locks in opposite orders and deadlock;
	// OTLP ingest is synchronous, so nothing retries the loser. Sort by trace id, which
	// every concurrent export agrees on.
	req := &ingest.IngestRequest{BatchKey: batchKey}
	for _, traceID := range slices.Sorted(maps.Keys(traces)) {
		trace := traces[traceID]
		input, err := trace.traceInput()
		if err != nil {
			rejected.add(len(trace.spans), err)
			continue
		}
		req.Traces = append(req.Traces, input)
		req.Spans = append(req.Spans, trace.spans...)
		req.Events = append(req.Events, trace.events...)
	}

	if rejected.spans == 0 {
		return req, nil, nil
	}
	if len(req.Spans) == 0 {
		return nil, nil, rejected.err()
	}
	return req, &coltracepb.ExportTracePartialSuccess{
		RejectedSpans: rejected.spans,
		ErrorMessage:  rejected.err().Error(),
	}, nil
}

// rejection counts the spans an export loses and keeps the first reason, which is
// enough for an operator to find the producer bug without a message per span.
type rejection struct {
	spans int64
	first error
}

func (r *rejection) add(spans int, err error) {
	if r.first == nil {
		r.first = err
	}
	r.spans += int64(spans)
}

func (r *rejection) err() error {
	return fmt.Errorf("%w (rejected spans: %d)", r.first, r.spans)
}

// addSpan normalizes one span into the context of its trace.
func addSpan(
	traces map[string]*traceContext,
	span *tracepb.Span,
	resourceAttrs, resource, scope map[string]any,
) error {
	attrs, err := attributeMap(span.GetAttributes())
	if err != nil {
		return err
	}
	input, events, err := normalizeSpan(span, attrs, resource, scope)
	if err != nil {
		return err
	}

	trace, ok := traces[input.TraceID]
	if !ok {
		trace = &traceContext{traceID: input.TraceID}
		traces[input.TraceID] = trace
	}
	trace.observe(attrs, resourceAttrs)
	trace.spans = append(trace.spans, input)
	trace.events = append(trace.events, events...)
	return nil
}

func exportSize(export *coltracepb.ExportTraceServiceRequest) (spans, events int) {
	for _, resourceSpans := range export.GetResourceSpans() {
		for _, scopeSpans := range resourceSpans.GetScopeSpans() {
			spans += len(scopeSpans.GetSpans())
			for _, span := range scopeSpans.GetSpans() {
				events += len(span.GetEvents())
			}
		}
	}
	return spans, events
}

// resourceMetadata returns the resource attributes, which supply session and user
// context to every span of the resource, and the envelope retained on each span.
func resourceMetadata(resourceSpans *tracepb.ResourceSpans) (attrs, metadata map[string]any, err error) {
	attrs, err = attributeMap(resourceSpans.GetResource().GetAttributes())
	if err != nil {
		return nil, nil, err
	}
	if err := checkStorableText("resource schema url", resourceSpans.GetSchemaUrl()); err != nil {
		return nil, nil, err
	}
	return attrs, map[string]any{
		metaAttributesKey: boundedResourceAttributes(attrs),
		metaSchemaURLKey:  resourceSpans.GetSchemaUrl(),
	}, nil
}

func scopeMetadata(scopeSpans *tracepb.ScopeSpans) (map[string]any, error) {
	name := scopeSpans.GetScope().GetName()
	version := scopeSpans.GetScope().GetVersion()
	schemaURL := scopeSpans.GetSchemaUrl()

	if err := checkStorableText("scope metadata", name, version, schemaURL); err != nil {
		return nil, err
	}

	return map[string]any{
		metaNameKey:      name,
		metaVersionKey:   version,
		metaSchemaURLKey: schemaURL,
	}, nil
}

// checkStorableText rejects text Postgres cannot store. A NUL byte comes back from the
// driver as `unsupported Unicode escape sequence: ... cannot be converted to text`,
// which is not an ingest validation error, so it used to roll the whole batch back
// behind a 500. Invalid UTF-8 is already rejected during protobuf decoding, which
// leaves NUL as the only unstorable byte an export can carry.
func checkStorableText(label string, values ...string) error {
	for _, value := range values {
		if strings.ContainsRune(value, 0) {
			return fmt.Errorf("%w: %s contains a NUL byte", ErrInvalidExport, label)
		}
	}
	return nil
}

// traceContext accumulates the spans of one trace in an export and the session/user
// context they contribute.
type traceContext struct {
	traceID        string
	native         sessionContext
	standard       sessionContext
	conversationID string
	// vendor holds the ids of the Langfuse and LangSmith attributes.
	vendor      sessionContext
	workflow    string
	vendorName  string
	tags        []string
	environment string
	release     string
	spans       []ingest.SpanInput
	events      []ingest.EventInput
}

type sessionContext struct {
	sessionID   string
	sessionName string
	userID      string
	userName    string
}

// observe takes the first non-empty value of each context attribute in export order.
// A resource attribute applies to every span of its resource, so a span's own
// attribute beats it.
func (t *traceContext) observe(attrs, resourceAttrs map[string]any) {
	attr := func(key string) string {
		return cmp.Or(stringAttr(attrs, key), stringAttr(resourceAttrs, key))
	}

	t.native.sessionID = cmp.Or(t.native.sessionID, attr(attrContinuaSessionID))
	t.native.sessionName = cmp.Or(t.native.sessionName, attr(attrContinuaSessionName))
	t.native.userID = cmp.Or(t.native.userID, attr(attrContinuaUserID))
	t.native.userName = cmp.Or(t.native.userName, attr(attrContinuaUserName))

	t.standard.sessionID = cmp.Or(t.standard.sessionID, attr(attrSessionID))
	t.standard.userID = cmp.Or(t.standard.userID, attr(attrUserID))
	t.standard.userName = cmp.Or(t.standard.userName, attr(attrUserFullName), attr(attrUserName))
	t.conversationID = cmp.Or(t.conversationID, attr(attrGenAIConversationID))

	t.vendor.sessionID = cmp.Or(t.vendor.sessionID,
		boundedID(attr(attrLangfuseSessionID), attr(attrLangSmithSessionID), attr(attrLangSmithThreadID), attr(attrLangSmithConversationID)))
	t.vendor.userID = cmp.Or(t.vendor.userID, boundedID(attr(attrLangfuseUserID), attr(attrLangSmithUserID)))

	t.workflow = cmp.Or(t.workflow, attr(attrWorkflowName))
	t.vendorName = cmp.Or(t.vendorName, attr(attrLangfuseTraceName))
	t.environment = cmp.Or(t.environment, attr(attrLangfuseEnvironment))
	t.release = cmp.Or(t.release, attr(attrLangfuseRelease))
	for _, tag := range stringsAttr(attrs, attrLangfuseTags) {
		if !slices.Contains(t.tags, tag) {
			t.tags = append(t.tags, tag)
		}
	}
}

// traceInput derives the trace row from its spans. OTLP has no trace record, so:
//   - the start is the earliest span start; the upsert keeps the earliest across exports.
//   - the root span (the one without a parent) settles the trace: once it has ended, its
//     status and end time become the trace's. Spans from other exports never settle or
//     reopen it, so a trace whose root is never exported here stays running.
//   - the name is the workflow name, else the Langfuse trace name, else the root span's name.
//     Without any, the earliest span's name is a fallback that only fills a trace with no name
//     yet. A root span's name likewise never replaces a name of the other two that an earlier
//     export set.
//   - the session is the first one the spans name, in export order: continua.session.id,
//     else session.id, else gen_ai.conversation.id, else that of Langfuse or LangSmith. A
//     trace already filed under a session stays there.
func (t *traceContext) traceInput() (ingest.TraceInput, error) {
	sessionID := cmp.Or(t.native.sessionID, t.standard.sessionID, boundedID(t.conversationID), t.vendor.sessionID)
	userID := cmp.Or(t.native.userID, t.standard.userID, t.vendor.userID)
	userName := cmp.Or(t.native.userName, t.standard.userName)

	// These are the only attacker-controlled values materialized onto a session row.
	// sessions.user_id and sessions.external_id are both btree-indexed, and a Postgres
	// btree tuple caps out at 2704 bytes, so an unbounded identity failed the whole
	// batch with `index row size ... exceeds btree version 4 maximum`.
	for _, bound := range []struct {
		attribute string
		value     string
		limit     int
	}{
		{attrSessionID, sessionID, ingest.MaxIdentityBytes},
		{attrUserID, userID, ingest.MaxIdentityBytes},
		{attrContinuaSessionName, t.native.sessionName, maxDisplayNameBytes},
		{attrUserName, userName, maxDisplayNameBytes},
	} {
		if len(bound.value) > bound.limit {
			return ingest.TraceInput{}, fmt.Errorf("%w: %s is %d bytes, the limit is %d",
				ErrInvalidExport, bound.attribute, len(bound.value), bound.limit)
		}
	}

	earliest := slices.MinFunc(t.spans, func(a, b ingest.SpanInput) int { return a.StartTime.Compare(b.StartTime) })
	input := ingest.TraceInput{
		TraceID:     t.traceID,
		Name:        nonEmptyPtr(cmp.Or(t.workflow, t.vendorName)),
		SessionID:   nonEmptyPtr(sessionID),
		UserID:      nonEmptyPtr(userID),
		Tags:        t.tags,
		Environment: nonEmptyPtr(t.environment),
		Release:     nonEmptyPtr(t.release),
		StartTime:   &earliest.StartTime,
		SessionContext: ingest.SessionContextInput{
			Name:     nonEmptyPtr(t.native.sessionName),
			UserID:   nonEmptyPtr(userID),
			UserName: nonEmptyPtr(userName),
		},
	}
	if i := slices.IndexFunc(t.spans, func(span ingest.SpanInput) bool { return span.ParentSpanID == nil }); i >= 0 {
		root := t.spans[i]
		if input.Name == nil {
			input.Name = &root.Name
			input.NameSource = ingest.TraceNameRootSpan
		}
		input.Status = root.Status
		input.EndTime = root.EndTime
	}
	if input.Name == nil {
		input.Name = &earliest.Name
		input.NameSource = ingest.TraceNameFallback
	}
	return input, nil
}

func normalizeSpan(
	span *tracepb.Span,
	attrs, resource, scope map[string]any,
) (ingest.SpanInput, []ingest.EventInput, error) {
	if err := checkStorableText("span name", span.GetName()); err != nil {
		return ingest.SpanInput{}, nil, err
	}
	if err := checkStorableText("span status message", span.GetStatus().GetMessage()); err != nil {
		return ingest.SpanInput{}, nil, err
	}

	traceIDHex, err := encodeID(span.GetTraceId(), 16, "trace id")
	if err != nil {
		return ingest.SpanInput{}, nil, err
	}
	spanIDHex, err := encodeID(span.GetSpanId(), 8, "span id")
	if err != nil {
		return ingest.SpanInput{}, nil, err
	}
	parentSpanID, err := parentSpanIDHex(span.GetParentSpanId())
	if err != nil {
		return ingest.SpanInput{}, nil, err
	}

	startTime := spanTimestamp(span.GetStartTimeUnixNano())
	if startTime.IsZero() {
		return ingest.SpanInput{}, nil, fmt.Errorf("%w: span %s has no start time", ErrInvalidExport, spanIDHex)
	}
	var endTime *time.Time
	if end := spanTimestamp(span.GetEndTimeUnixNano()); !end.IsZero() {
		if end.Before(startTime) {
			return ingest.SpanInput{}, nil, fmt.Errorf("%w: span %s ends before it starts", ErrInvalidExport, spanIDHex)
		}
		endTime = &end
	}

	links, err := spanLinks(span.GetLinks())
	if err != nil {
		return ingest.SpanInput{}, nil, err
	}
	events, err := spanEvents(span.GetEvents(), traceIDHex, spanIDHex)
	if err != nil {
		return ingest.SpanInput{}, nil, err
	}

	otel := map[string]any{
		metaAttributesKey: attrs,
		metaResourceKey:   resource,
		metaScopeKey:      scope,
		metaKindKey:       span.GetKind().String(),
	}
	if len(links) > 0 {
		otel[metaLinksKey] = links
	}

	// GenAI beats OpenInference for every field, and both beat the attributes of a vendor. The
	// response model is the model that served the request, such as a dated snapshot of the
	// requested alias.
	input, output := inputSource.take(attrs, events), outputSource.take(attrs, events)
	model := cmp.Or(stringAttr(attrs, attrGenAIResponseModel), stringAttr(attrs, attrGenAIRequestModel),
		stringAttr(attrs, attrOIModel), stringAttr(attrs, attrLangfuseModel))
	provider := cmp.Or(stringAttr(attrs, attrGenAIProvider), stringAttr(attrs, attrGenAISystem), stringAttr(attrs, attrOIProvider))
	promptTokens, completionTokens, totalTokens := tokenUsage(attrs)
	level := spanLevel(attrs)

	return ingest.SpanInput{
		TraceID:          traceIDHex,
		SpanID:           spanIDHex,
		ParentSpanID:     parentSpanID,
		Name:             cmp.Or(span.GetName(), unnamedSpan),
		Type:             spanType(attrs),
		Status:           spanStatus(span, level),
		StatusMessage:    nonEmptyPtr(cmp.Or(span.GetStatus().GetMessage(), stringAttr(attrs, attrLangfuseStatusMessage))),
		Level:            level,
		StartTime:        startTime,
		EndTime:          endTime,
		Input:            input,
		Output:           output,
		Model:            nonEmptyPtr(model),
		Provider:         nonEmptyPtr(provider),
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		TotalTokens:      totalTokens,
		TotalCost:        spanCost(attrs),
		Metadata:         spanMetadata(otel, attrs),
	}, events, nil
}

// spanLinks keeps a span's links on its metadata. Unlike a span's own IDs, an all-zero
// link ID is allowed: the OTel trace API asks SDKs to record links to an invalid
// SpanContext that carry attributes or a TraceState.
func spanLinks(links []*tracepb.Span_Link) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(links))
	for _, link := range links {
		if err := checkIDWidth(link.GetTraceId(), 16, "link trace id"); err != nil {
			return nil, err
		}
		if err := checkIDWidth(link.GetSpanId(), 8, "link span id"); err != nil {
			return nil, err
		}
		if err := checkStorableText("link trace state", link.GetTraceState()); err != nil {
			return nil, err
		}
		attrs, err := attributeMap(link.GetAttributes())
		if err != nil {
			return nil, err
		}

		entry := map[string]any{
			metaTraceIDKey: hex.EncodeToString(link.GetTraceId()),
			metaSpanIDKey:  hex.EncodeToString(link.GetSpanId()),
		}
		if link.GetTraceState() != "" {
			entry[metaTraceStateKey] = link.GetTraceState()
		}
		if len(attrs) > 0 {
			entry[metaAttributesKey] = attrs
		}
		out = append(out, entry)
	}
	return out, nil
}

// spanEvents maps a span's events onto span events. An exception event, which
// record_exception writes, becomes an error-level exception event; its attributes,
// stack trace included, are the payload like any other event's. An event with
// continua.event.type has that type.
func spanEvents(events []*tracepb.Span_Event, traceIDHex, spanIDHex string) ([]ingest.EventInput, error) {
	out := make([]ingest.EventInput, 0, len(events))
	for i, event := range events {
		if err := checkStorableText("span event name", event.GetName()); err != nil {
			return nil, err
		}
		attrs, err := attributeMap(event.GetAttributes())
		if err != nil {
			return nil, err
		}

		// A span is immutable once exported, so an exporter that re-sends it in a
		// different export sends the same events in the same order.
		idempotencyKey := fmt.Sprintf("otlp:%s:%s:%d", traceIDHex, spanIDHex, i)
		input := ingest.EventInput{
			TraceID:        traceIDHex,
			SpanID:         spanIDHex,
			Message:        nonEmptyPtr(event.GetName()),
			Payload:        attrs,
			IdempotencyKey: &idempotencyKey,
		}
		if ts := spanTimestamp(event.GetTimeUnixNano()); !ts.IsZero() {
			input.EventTs = &ts
		}
		if eventType := stringAttr(attrs, attrContinuaEventType); ingest.IsEventType(eventType) {
			input.EventType = &eventType
		}
		if event.GetName() == exceptionEventName {
			eventType, level := eventTypeException, eventLevelError
			input.EventType, input.Level = &eventType, &level
			input.Message = nonEmptyPtr(cmp.Or(exceptionMessage(attrs), event.GetName()))
		}
		out = append(out, input)
	}
	return out, nil
}

// exceptionMessage renders an exception the way a stack trace's last line does,
// "ValueError: bad input", from whichever parts the producer recorded.
func exceptionMessage(attrs map[string]any) string {
	excType, message := stringAttr(attrs, attrExceptionType), stringAttr(attrs, attrExceptionMessage)
	if excType != "" && message != "" {
		return excType + ": " + message
	}
	return cmp.Or(message, excType)
}

// spanType reads the GenAI operation name, else the OpenInference span kind, else the type
// of a Langfuse observation. The kind of a LangSmith run comes first: its SDK derives the
// GenAI operation from it, and writes "embeddings" for a retriever.
func spanType(attrs map[string]any) *string {
	spanType, ok := spanTypeByVendorKind[strings.ToLower(stringAttr(attrs, attrLangSmithKind))]
	if !ok {
		spanType, ok = spanTypeByGenAIOperation[stringAttr(attrs, attrGenAIOperation)]
	}
	if !ok {
		kind := strings.ToUpper(strings.TrimSpace(stringAttr(attrs, attrSpanKind)))
		spanType, ok = spanTypeByOpenInferenceKind[kind]
	}
	if !ok {
		spanType, ok = spanTypeByVendorKind[strings.ToLower(stringAttr(attrs, attrLangfuseType))]
	}
	if !ok {
		return nil
	}
	return &spanType
}

// spanStatus is failed for an ERROR status, or for a Langfuse observation of the level ERROR,
// whose SDK can leave the status of the span unset.
func spanStatus(span *tracepb.Span, level *string) *string {
	code := span.GetStatus().GetCode()
	if code == tracepb.Status_STATUS_CODE_ERROR ||
		code == tracepb.Status_STATUS_CODE_UNSET && level != nil && *level == eventLevelError {
		status := statusFailed
		return &status
	}
	if span.GetEndTimeUnixNano() == 0 {
		return nil
	}
	status := statusCompleted
	return &status
}

// spanTimestamp converts an OTLP nanosecond timestamp. An absent (0) or out-of-range
// value yields the zero time, which rejects a span as a start time and reads as "still
// running" as an end time.
func spanTimestamp(unixNano uint64) time.Time {
	if unixNano == 0 || unixNano > math.MaxInt64 {
		return time.Time{}
	}
	return time.Unix(0, int64(unixNano)).UTC()
}

// encodeID hex-encodes a span's trace or span ID. OTLP defines an all-zero ID as invalid.
func encodeID(id []byte, size int, label string) (string, error) {
	if err := checkIDWidth(id, size, label); err != nil {
		return "", err
	}
	if isZeroID(id) {
		return "", fmt.Errorf("%w: %s must not be all zeros", ErrInvalidExport, label)
	}
	return hex.EncodeToString(id), nil
}

func checkIDWidth(id []byte, size int, label string) error {
	if len(id) != size {
		return fmt.Errorf("%w: %s must be %d bytes, got %d", ErrInvalidExport, label, size, len(id))
	}
	return nil
}

// parentSpanIDHex resolves the parent link. Root spans carry either an empty parent
// (per the OTLP spec) or an all-zero span id (emitted by some collector/SDK bridges);
// both mean "no parent" and must not be persisted as a dangling parent reference.
func parentSpanIDHex(id []byte) (*string, error) {
	if len(id) == 0 || isZeroID(id) {
		return nil, nil
	}
	parentSpanID, err := encodeID(id, 8, "parent span id")
	if err != nil {
		return nil, err
	}
	return &parentSpanID, nil
}

func isZeroID(id []byte) bool {
	for _, b := range id {
		if b != 0 {
			return false
		}
	}
	return true
}

// boundedResourceAttributes caps the resource attribute block before it fans out.
// Unlike span attributes, which are written once, the resource block is copied onto
// every span of its ResourceSpans, so its size is multiplied by the span count: a 4MB
// resource attribute in a single 5MB export used to amplify into tens of gigabytes of
// jsonb written inside one transaction.
func boundedResourceAttributes(attrs map[string]any) map[string]any {
	// Values come from attributeValue, which is JSON-safe by construction.
	raw, _ := json.Marshal(attrs)
	if len(raw) <= MaxResourceAttributesBytes {
		return attrs
	}

	bounded := map[string]any{}
	if err := json.Unmarshal(truncation.TruncateWithLimit(raw, MaxResourceAttributesBytes).Data, &bounded); err != nil {
		return map[string]any{metaTruncatedKey: true}
	}
	return bounded
}

func attributeMap(attributes []*commonpb.KeyValue) (map[string]any, error) {
	out := make(map[string]any, len(attributes))
	for _, attribute := range attributes {
		if err := checkStorableText("attribute key", attribute.GetKey()); err != nil {
			return nil, err
		}

		value, err := attributeValue(attribute.GetValue())
		if err != nil {
			return nil, err
		}
		out[attribute.GetKey()] = value
	}
	return out, nil
}

// attributeValue converts an OTLP AnyValue into a JSON-serializable value, retaining
// unrecognized attributes verbatim instead of assigning them semantics.
func attributeValue(value *commonpb.AnyValue) (any, error) {
	switch typed := value.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		if err := checkStorableText("attribute value", typed.StringValue); err != nil {
			return nil, err
		}
		return typed.StringValue, nil
	case *commonpb.AnyValue_BoolValue:
		return typed.BoolValue, nil
	case *commonpb.AnyValue_IntValue:
		return typed.IntValue, nil
	case *commonpb.AnyValue_DoubleValue:
		// json.Marshal rejects NaN and ±Inf, and metadata is marshaled as one document,
		// so a single non-finite double would fail the whole span's metadata. OTLP
		// doubles are attacker-controlled, so they are retained in string form instead.
		if math.IsNaN(typed.DoubleValue) || math.IsInf(typed.DoubleValue, 0) {
			return strconv.FormatFloat(typed.DoubleValue, 'g', -1, 64), nil
		}
		return typed.DoubleValue, nil
	case *commonpb.AnyValue_BytesValue:
		return base64.StdEncoding.EncodeToString(typed.BytesValue), nil
	case *commonpb.AnyValue_ArrayValue:
		values := typed.ArrayValue.GetValues()
		out := make([]any, len(values))
		for i, element := range values {
			converted, err := attributeValue(element)
			if err != nil {
				return nil, err
			}
			out[i] = converted
		}
		return out, nil
	case *commonpb.AnyValue_KvlistValue:
		return attributeMap(typed.KvlistValue.GetValues())
	default:
		// A KeyValue with an unset or unknown value type; keep the key, drop the value.
		return nil, nil
	}
}

// stringAttr reads an attribute as text. An integer, such as a numeric session.id, is
// read in base 10; any other type reads as absent.
func stringAttr(attrs map[string]any, key string) string {
	switch value := attrs[key].(type) {
	case string:
		return value
	case int64:
		return strconv.FormatInt(value, 10)
	default:
		return ""
	}
}

func nonEmptyPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
