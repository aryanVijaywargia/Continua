package digest

import "slices"

const (
	retrySafe    = "retryable"
	retryUnsafe  = "unsafe"
	retryUnknown = "unknown"

	reasonNoEffectEvents = "no_effect_events"
)

// RetrySafetyAssessment says whether a retry could repeat an external side
// effect, from the effect events that were recorded.
type RetrySafetyAssessment struct {
	Classification        string `json:"classification"`
	Reason                string `json:"reason"`
	DecisiveEventID       string `json:"decisive_event_id,omitempty"`
	DecisiveSpanID        string `json:"decisive_span_id,omitempty"`
	DecisiveSpanName      string `json:"decisive_span_name,omitempty"`
	EffectKind            string `json:"effect_kind,omitempty"`
	HasExternalSideEffect *bool  `json:"has_external_side_effect,omitempty"`
	Idempotent            *bool  `json:"idempotent,omitempty"`
	IdempotencyKey        string `json:"idempotency_key,omitempty"`
}

type retrySafetyAnalysis struct {
	// Spans holds the assessment of each failed span by span id.
	Spans map[string]RetrySafetyAssessment `json:"spans"`
	Trace RetrySafetyAssessment            `json:"trace"`
}

var retryReasonExplanations = map[string]string{
	"read_only_effect":                "Retry would repeat a read-only effect with no recorded external mutation.",
	"mutating_non_idempotent":         "Recorded effect mutates external state and is explicitly non-idempotent.",
	"mutating_idempotent_with_key":    "Recorded effect mutates external state but is marked idempotent and includes an idempotency key.",
	reasonNoEffectEvents:              "No effect events were recorded for this failed span.",
	"malformed_effect_payload":        "An effect event was recorded, but its retry-safety fields were malformed or incomplete.",
	"mutating_missing_idempotent":     "An effect may mutate external state, but no idempotency flag was recorded.",
	"mutating_idempotent_missing_key": "An effect is marked idempotent, but no idempotency key was recorded.",
}

func analyzeRetrySafety(spans []Span, bySpan map[string][]*Event) retrySafetyAnalysis {
	analysis := retrySafetyAnalysis{Spans: make(map[string]RetrySafetyAssessment)}
	var assessments []RetrySafetyAssessment
	for i := range spans {
		if spans[i].Status != statusFailed {
			continue
		}
		assessment := assessSpanRetrySafety(&spans[i], bySpan[spans[i].SpanID])
		analysis.Spans[spans[i].SpanID] = assessment
		assessments = append(assessments, assessment)
	}
	analysis.Trace = assessTraceRetrySafety(assessments)
	return analysis
}

// assessSpanRetrySafety assesses a failed span from its effect events.
func assessSpanRetrySafety(span *Span, events []*Event) RetrySafetyAssessment {
	var effects []*Event
	for _, ev := range events {
		if ev.EventType == "effect" {
			effects = append(effects, ev)
		}
	}
	slices.SortStableFunc(effects, compareEvents)

	decisive := RetrySafetyAssessment{Classification: retryUnknown, Reason: reasonNoEffectEvents}
	for i, ev := range effects {
		assessment := classifyEffect(ev)
		if i == 0 || retryPriority(assessment.Classification) >= retryPriority(decisive.Classification) {
			decisive = assessment
		}
	}
	decisive.DecisiveSpanID = span.SpanID
	decisive.DecisiveSpanName = span.Name
	return decisive
}

func assessTraceRetrySafety(assessments []RetrySafetyAssessment) RetrySafetyAssessment {
	decisive := RetrySafetyAssessment{Classification: retryUnknown, Reason: reasonNoEffectEvents}
	for i := range assessments {
		if i == 0 || retryPriority(assessments[i].Classification) >= retryPriority(decisive.Classification) {
			decisive = assessments[i]
		}
	}
	return decisive
}

func classifyEffect(ev *Event) RetrySafetyAssessment {
	details, ok := effectDetailsOf(ev)
	if !ok {
		return RetrySafetyAssessment{
			Classification:  retryUnknown,
			Reason:          "malformed_effect_payload",
			DecisiveEventID: ev.ID,
		}
	}
	assessment := RetrySafetyAssessment{
		DecisiveEventID:       ev.ID,
		EffectKind:            details.kind,
		HasExternalSideEffect: &details.hasExternalSideEffect,
		Idempotent:            details.idempotent,
		IdempotencyKey:        details.idempotencyKey,
	}
	switch {
	case !details.hasExternalSideEffect:
		assessment.Classification, assessment.Reason = retrySafe, "read_only_effect"
	case details.idempotent == nil:
		assessment.Classification, assessment.Reason = retryUnknown, "mutating_missing_idempotent"
	case !*details.idempotent:
		assessment.Classification, assessment.Reason = retryUnsafe, "mutating_non_idempotent"
	case details.idempotencyKey == "":
		assessment.Classification, assessment.Reason = retryUnknown, "mutating_idempotent_missing_key"
	default:
		assessment.Classification, assessment.Reason = retrySafe, "mutating_idempotent_with_key"
	}
	return assessment
}

func retryPriority(classification string) int {
	switch classification {
	case retryUnsafe:
		return 2
	case retryUnknown:
		return 1
	default:
		return 0
	}
}
