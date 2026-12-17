package digest

import (
	"cmp"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	statusRunning = "RUNNING"
	statusFailed  = "FAILED"
	statusStarted = "STARTED"

	sourceExplicit = "explicit"
)

// Span is a span as GET /api/traces/{id}/spans returns it.
type Span struct {
	ID           uuid.UUID  `json:"id"`
	SpanID       string     `json:"span_id"`
	ParentSpanID string     `json:"parent_span_id,omitempty"`
	Name         string     `json:"name"`
	Kind         string     `json:"kind"`
	Status       string     `json:"status"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
	LatencyMs    *int64     `json:"latency_ms,omitempty"`
	ErrorMessage string     `json:"error_message,omitempty"`
}

// Event is a timeline event as GET /api/traces/{id}/events returns it.
type Event struct {
	ID        string         `json:"id"`
	SpanID    string         `json:"span_id,omitempty"`
	SpanName  string         `json:"span_name,omitempty"`
	EventType string         `json:"event_type"`
	Timestamp time.Time      `json:"timestamp"`
	Source    string         `json:"source"`
	Level     string         `json:"level,omitempty"`
	Sequence  *int32         `json:"sequence,omitempty"`
	Message   string         `json:"message,omitempty"`
	Payload   map[string]any `json:"payload,omitempty"`
}

type effectDetails struct {
	kind                  string
	hasExternalSideEffect bool
	idempotent            *bool
	idempotencyKey        string
}

type waitDetails struct {
	kind   string
	phase  string
	waitID string
}

// effectDetailsOf returns false when the event is not an effect, or when a field
// the retry-safety rules read is missing or malformed.
func effectDetailsOf(ev *Event) (effectDetails, bool) {
	if ev.EventType != "effect" {
		return effectDetails{}, false
	}
	kind, kindOK := stringField(ev.Payload, "effect_kind")
	sideEffect, sideEffectOK := ev.Payload["has_external_side_effect"].(bool)
	_, effectIDOK := optionalStringField(ev.Payload, "effect_id")
	idempotent, idempotentOK := optionalBoolField(ev.Payload, "idempotent")
	key, keyOK := optionalStringField(ev.Payload, "idempotency_key")
	if !kindOK || !sideEffectOK || !effectIDOK || !idempotentOK || !keyOK {
		return effectDetails{}, false
	}
	return effectDetails{
		kind:                  kind,
		hasExternalSideEffect: sideEffect,
		idempotent:            idempotent,
		idempotencyKey:        key,
	}, true
}

func waitDetailsOf(ev *Event) (waitDetails, bool) {
	if ev.EventType != "wait" {
		return waitDetails{}, false
	}
	kind, kindOK := stringField(ev.Payload, "wait_kind")
	phase, phaseOK := stringField(ev.Payload, "phase")
	waitID, waitIDOK := optionalStringField(ev.Payload, "wait_id")
	_, resolutionOK := optionalStringField(ev.Payload, "resolution")
	if !kindOK || !phaseOK || !waitIDOK || !resolutionOK {
		return waitDetails{}, false
	}
	return waitDetails{kind: kind, phase: phase, waitID: waitID}, true
}

func stringField(payload map[string]any, key string) (string, bool) {
	value, ok := payload[key].(string)
	return value, ok && value != ""
}

// optionalStringField returns "" and true when key is absent, and false when its
// value is not a non-empty string.
func optionalStringField(payload map[string]any, key string) (string, bool) {
	if _, present := payload[key]; !present {
		return "", true
	}
	return stringField(payload, key)
}

func optionalBoolField(payload map[string]any, key string) (*bool, bool) {
	raw, present := payload[key]
	if !present {
		return nil, true
	}
	value, ok := raw.(bool)
	if !ok {
		return nil, false
	}
	return &value, true
}

func isErrorEvent(ev *Event) bool {
	switch ev.EventType {
	case "error", "exception", "span_failed":
		return true
	default:
		return ev.Level == "error"
	}
}

// compareEvents orders events as the timeline shows them. Ids compare by bytes.
func compareEvents(a, b *Event) int {
	if c := cmp.Compare(a.Timestamp.UnixMilli(), b.Timestamp.UnixMilli()); c != 0 {
		return c
	}
	if c := cmp.Compare(sourceRank(a.Source), sourceRank(b.Source)); c != 0 {
		return c
	}
	if a.Source == sourceExplicit && b.Source == sourceExplicit {
		if c := compareSequence(a.Sequence, b.Sequence); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(phaseRank(a.EventType), phaseRank(b.EventType)); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

func sourceRank(source string) int {
	if source == sourceExplicit {
		return 0
	}
	return 1
}

func phaseRank(eventType string) int {
	switch eventType {
	case "span_completed", "span_failed":
		return 1
	default:
		return 0
	}
}

func compareSequence(a, b *int32) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	default:
		return cmp.Compare(*a, *b)
	}
}
