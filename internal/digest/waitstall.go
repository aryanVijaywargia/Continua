package digest

import (
	"math"
	"slices"
	"time"
)

// WaitStallAssessment says what a running trace waits on.
type WaitStallAssessment struct {
	Classification   string     `json:"classification"`
	Basis            string     `json:"basis"`
	Reason           string     `json:"reason"`
	DecisiveEventID  string     `json:"decisive_event_id,omitempty"`
	DecisiveSpanID   string     `json:"decisive_span_id,omitempty"`
	DecisiveSpanName string     `json:"decisive_span_name,omitempty"`
	LatestActivityAt *time.Time `json:"latest_activity_at,omitempty"`
	RuntimeMs        *int64     `json:"runtime_ms,omitempty"`
	InactivityMs     *int64     `json:"inactivity_ms,omitempty"`
}

type openWait struct {
	event    *Event
	kind     string
	resolved bool
}

// openWaits pairs entered and resolved wait events by wait id, first in first out,
// and returns the waits that no resolution closed, in timeline order.
func openWaits(events []Event) []*openWait {
	sorted := make([]*Event, len(events))
	for i := range events {
		sorted[i] = &events[i]
	}
	slices.SortStableFunc(sorted, compareEvents)

	var waits []*openWait
	openByID := make(map[string][]*openWait)
	for _, ev := range sorted {
		details, ok := waitDetailsOf(ev)
		if !ok {
			continue
		}
		switch details.phase {
		case "entered":
			wait := &openWait{event: ev, kind: details.kind}
			waits = append(waits, wait)
			if details.waitID != "" {
				openByID[details.waitID] = append(openByID[details.waitID], wait)
			}
		case "resolved":
			if open := openByID[details.waitID]; len(open) > 0 {
				open[0].resolved = true
				openByID[details.waitID] = open[1:]
			}
		}
	}
	return slices.DeleteFunc(waits, func(w *openWait) bool { return w.resolved })
}

// genericActiveKinds holds every span kind except LLM and TOOL, which get their own
// classifications.
var genericActiveKinds = []string{
	"AGENT", "CHAIN", "RETRIEVAL", "EMBEDDING", "GENERATION", "EVALUATOR", "GUARDRAIL", "CUSTOM",
}

// classifyRunningTrace returns nil when the trace is not running.
func classifyRunningTrace(in *Input, index map[string]*Span, waits []*openWait, stale staleTraceSignal) *WaitStallAssessment {
	if in.TraceStatus != statusRunning {
		return nil
	}
	assessment := &WaitStallAssessment{
		LatestActivityAt: stale.LatestActivityAt,
		RuntimeMs:        stale.RuntimeMs,
		InactivityMs:     stale.InactivityMs,
	}
	decide := func(classification, basis, reason string, span *Span) *WaitStallAssessment {
		assessment.Classification, assessment.Basis, assessment.Reason = classification, basis, reason
		if span != nil {
			assessment.DecisiveSpanID, assessment.DecisiveSpanName = span.SpanID, span.Name
		}
		return assessment
	}

	if len(waits) > 0 {
		event := waits[len(waits)-1].event
		assessment.DecisiveEventID = event.ID
		return decide("declared_wait", "declared", "open_declared_wait", index[event.SpanID])
	}
	if in.EngineWaitKind != "" {
		return decide("declared_wait", "declared", "open_declared_wait", nil)
	}
	if span := latestStartedOpenSpan(in.Spans, "LLM"); span != nil {
		return decide("waiting_on_model", "inferred", "open_model_span", span)
	}
	if span := latestStartedOpenSpan(in.Spans, "TOOL"); span != nil {
		return decide("waiting_on_tool", "inferred", "open_tool_span", span)
	}
	if span := latestStartedOpenSpan(in.Spans, genericActiveKinds...); span != nil {
		return decide("actively_executing", "heuristic", "open_generic_span", span)
	}
	if hasExecutionEvidence(in) && !stale.ShouldDisplay {
		return decide("actively_executing", "heuristic", "recent_activity_without_open_span", nil)
	}
	if stale.ShouldDisplay {
		return decide("possibly_stalled", "heuristic", "stale_without_stronger_signal", nil)
	}
	return decide("unknown", "heuristic", "insufficient_running_evidence", nil)
}

func hasExecutionEvidence(in *Input) bool {
	return slices.ContainsFunc(in.Events, func(ev Event) bool { return ev.Source == sourceExplicit }) ||
		slices.ContainsFunc(in.Spans, func(span Span) bool {
			return span.Status == statusStarted || span.Status == "COMPLETED" || span.Status == statusFailed
		})
}

// latestStartedOpenSpan returns the started span of one of kinds that started last;
// of spans that started together, the last one in spans.
func latestStartedOpenSpan(spans []Span, kinds ...string) *Span {
	var latest *Span
	for i := range spans {
		span := &spans[i]
		if span.Status != statusStarted || !slices.Contains(kinds, span.Kind) {
			continue
		}
		if latest == nil || startedMs(span) >= startedMs(latest) {
			latest = span
		}
	}
	return latest
}

func startedMs(span *Span) int64 {
	if span.StartedAt == nil {
		return math.MinInt64
	}
	return span.StartedAt.UnixMilli()
}
