package api

import (
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/digest"
	"github.com/continua-ai/continua/internal/store"
)

// digestInput gives the digest the engine run, spans and timeline events that the API
// returns to the trace detail page, the events in timeline order.
func digestInput(
	trace *store.TraceRead, engine *EngineRunSummary, spans []store.SpanSummary, events []store.SpanEvent, now time.Time,
) *digest.Input {
	startedAt := traceStartedAt(trace)
	in := &digest.Input{
		TraceStatus:    mapTraceStatus(trace.Status),
		TraceStartedAt: &startedAt,
		EngineWaitKind: declaredEngineWaitKind(engine),
		EngineRun:      trace.EngineRunID != nil,
		Now:            now,
		Spans:          make([]digest.Span, len(spans)),
	}
	for i := range spans {
		span := spanToAPI(&spans[i])
		in.Spans[i] = spanToDigest(&span)
	}
	entries := buildTimelineEntries(events, spans)
	sortTimelineEntriesByDisplay(entries)
	in.Events = make([]digest.Event, len(entries))
	for i := range entries {
		in.Events[i] = timelineEventToDigest(&entries[i].event)
	}
	return in
}

// declaredEngineWaitKind is the kind of wait that a waiting engine run declares, or ""
// when run is nil or does not wait.
func declaredEngineWaitKind(run *EngineRunSummary) string {
	if run == nil || run.Status != EngineRunStatusWAITING || run.WaitState == nil {
		return ""
	}
	return deref(run.WaitState.Kind)
}

func spanToDigest(span *Span) digest.Span {
	out := digest.Span{
		ID:           span.Id,
		SpanID:       span.SpanId,
		ParentSpanID: deref(span.ParentSpanId),
		Name:         span.Name,
		Kind:         string(span.Kind),
		Status:       string(span.Status),
		StartedAt:    &span.StartedAt,
		EndedAt:      span.EndedAt,
		ErrorMessage: deref(span.ErrorMessage),
	}
	if span.LatencyMs != nil {
		out.LatencyMs = int64Ptr(int64(*span.LatencyMs))
	}
	return out
}

func timelineEventToDigest(event *TimelineEvent) digest.Event {
	out := digest.Event{
		ID:        event.Id,
		SpanID:    deref(event.SpanId),
		SpanName:  deref(event.SpanName),
		EventType: string(event.EventType),
		Timestamp: event.Timestamp,
		Source:    string(event.Source),
		Sequence:  event.Sequence,
		Message:   deref(event.Message),
	}
	if event.Level != nil {
		out.Level = string(*event.Level)
	}
	if event.Payload != nil {
		out.Payload = *event.Payload
	}
	return out
}

func digestTraceToAPI(trace *store.TraceRead) TraceDigestTrace {
	summary := traceDetailToAPI(trace)
	return TraceDigestTrace{
		Id:         summary.Id,
		TraceId:    stringPtr(trace.TraceID),
		RunId:      summary.RunId,
		Name:       summary.Name,
		Status:     TraceDigestTraceStatus(summary.Status),
		StartedAt:  &summary.StartedAt,
		EndedAt:    summary.EndedAt,
		DurationMs: nonNegative(trace.DurationMs),
	}
}

// nonNegative returns 0 for a negative duration, which a clock that went back gives.
func nonNegative(ms *int64) *int64 {
	if ms == nil || *ms >= 0 {
		return ms
	}
	return int64Ptr(0)
}

func traceDigestToAPI(trace *store.TraceRead, spanCount int, d *digest.Digest) TraceDigest {
	resp := TraceDigest{
		Trace: digestTraceToAPI(trace),
		Totals: TraceDigestTotals{
			SpanCount:          spanCount,
			FailedSpanCount:    d.FailedSpanCount,
			ErrorEventCount:    d.ErrorEventCount,
			AbandonedCallCount: d.AbandonedCallCount,
			TokensIn:           trace.TotalTokensIn,
			TokensOut:          trace.TotalTokensOut,
			CostUsd:            traceToAPI(trace).TotalCostUsd,
		},
		RootCauseCandidates: digestSpansToAPI(trace.ID, d.RootCauseCandidates),
		FailingSpans:        digestSpansToAPI(trace.ID, d.FailingSpans),
		SlowestPath:         digestSpansToAPI(trace.ID, d.SlowestPath),
		SlowestPathOmitted:  d.SlowestPathOmitted,
	}
	if d.Failure != nil {
		resp.Failure = &TraceDigestFailure{
			Span:              digestSpanToAPI(trace.ID, &d.Failure.Span),
			FailedAt:          d.Failure.FailedAt,
			Breadcrumb:        digestSpansToAPI(trace.ID, d.Failure.Breadcrumb),
			BreadcrumbOmitted: d.Failure.BreadcrumbOmitted,
		}
	}
	if d.RetrySafety != nil {
		resp.RetrySafety = &TraceDigestRetrySafety{
			Classification: RetrySafetyClassification(d.RetrySafety.Classification),
			Reason:         TraceDigestRetrySafetyReason(d.RetrySafety.Reason),
			Explanation:    d.RetrySafety.Explanation,
			Span:           digestSpanPtrToAPI(trace.ID, d.RetrySafety.Span),
			EventId:        stringPtr(d.RetrySafety.DecisiveEventID),
			EffectKind:     stringPtr(d.RetrySafety.EffectKind),
		}
	}
	if d.WaitStall != nil {
		resp.WaitStall = &TraceDigestWaitStall{
			Classification:   TraceDigestWaitStallClassification(d.WaitStall.Classification),
			Basis:            TraceDigestWaitStallBasis(d.WaitStall.Basis),
			Reason:           TraceDigestWaitStallReason(d.WaitStall.Reason),
			WaitKind:         stringPtr(d.WaitStall.WaitKind),
			Span:             digestSpanPtrToAPI(trace.ID, d.WaitStall.Span),
			EventId:          stringPtr(d.WaitStall.DecisiveEventID),
			LatestActivityAt: d.WaitStall.LatestActivityAt,
			RuntimeMs:        d.WaitStall.RuntimeMs,
			InactivityMs:     d.WaitStall.InactivityMs,
		}
	}
	return resp
}

func digestSpansToAPI(traceID uuid.UUID, findings []digest.SpanFinding) []TraceDigestSpan {
	spans := make([]TraceDigestSpan, len(findings))
	for i := range findings {
		spans[i] = digestSpanToAPI(traceID, &findings[i])
	}
	return spans
}

func digestSpanPtrToAPI(traceID uuid.UUID, finding *digest.SpanFinding) *TraceDigestSpan {
	if finding == nil {
		return nil
	}
	span := digestSpanToAPI(traceID, finding)
	return &span
}

func digestSpanToAPI(traceID uuid.UUID, finding *digest.SpanFinding) TraceDigestSpan {
	span := TraceDigestSpan{
		TraceId:      traceID,
		SpanId:       finding.Span.SpanID,
		SpanUuid:     finding.Span.ID,
		Name:         finding.Name,
		Kind:         TraceDigestSpanKind(finding.Span.Kind),
		Status:       TraceDigestSpanStatus(finding.Span.Status),
		ErrorPreview: stringPtr(finding.ErrorPreview),
	}
	if finding.Duration != nil {
		span.DurationMs = int64Ptr(finding.Duration.Milliseconds())
	}
	if finding.RetrySafety != "" {
		classification := RetrySafetyClassification(finding.RetrySafety)
		span.RetrySafety = &classification
	}
	return span
}
