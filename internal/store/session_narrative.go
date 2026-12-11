package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SessionNarrative is the store read model for the session narrative endpoint.
type SessionNarrative struct {
	Summary SessionNarrativeSummary
	Traces  []SessionNarrativeTrace
}

// SessionNarrativeSummary contains the aggregate narrative summary for a session.
type SessionNarrativeSummary struct {
	TotalTraceCount     int64
	ReturnedTraceCount  int64
	Truncated           bool
	RunningTraceCount   int64
	CompletedTraceCount int64
	FailedTraceCount    int64
	TotalTokensIn       int64
	TotalTokensOut      int64
	TotalCostUsd        *float64
	StartedAt           *time.Time
	LastActivityAt      *time.Time
	ExplicitLinkCount   int64
	InferredLinkCount   int64
	UnlinkedTraceCount  int64
}

// SessionNarrativeTrace is the store read model for one narrative trace card.
type SessionNarrativeTrace struct {
	ID               uuid.UUID
	TraceID          string
	Name             *string
	Status           string
	UserID           *string
	StartedAt        time.Time
	EndedAt          *time.Time
	DurationMs       *int64
	ErrorCount       int32
	TotalCostUsd     *float64
	TotalTokensIn    int64
	TotalTokensOut   int64
	LatestActivityAt time.Time
	SemanticEvents   []SessionNarrativeSemanticEvent
	Lineage          SessionNarrativeLineage
	Metadata         json.RawMessage
}

// SessionNarrativeSemanticEvent is an explicit semantic timeline event with optional span name context.
type SessionNarrativeSemanticEvent struct {
	SpanEvent
	SpanName *string
}

// SessionNarrativeLineageType identifies how the narrative parent relationship was derived.
type SessionNarrativeLineageType string

const (
	SessionNarrativeLineageTypeExplicit SessionNarrativeLineageType = "explicit"
	SessionNarrativeLineageTypeInferred SessionNarrativeLineageType = "inferred"
	SessionNarrativeLineageTypeUnlinked SessionNarrativeLineageType = "unlinked"
)

// SessionNarrativeLineage captures the resolved lineage metadata for a trace in the shown narrative.
type SessionNarrativeLineage struct {
	Type          SessionNarrativeLineageType
	ParentTraceID *string
	TriggerSpanID *string
	LinkKind      *string
}

type sessionNarrativeExplicitLink struct {
	ParentTraceID string
	TriggerSpanID *string
	LinkKind      *string
}

// BuildSessionNarrative returns the narrative of a session in the project: at most limit
// of its traces, oldest first, with their decision, effect and wait events and the
// lineage between them. It fails with ErrNotFound when the project has no such session.
func BuildSessionNarrative(ctx context.Context, s Store, projectID, sessionID uuid.UUID, limit int32) (SessionNarrative, error) {
	summary, err := s.GetSessionNarrativeSummary(ctx, projectID, sessionID)
	if err != nil {
		return SessionNarrative{}, err
	}

	traces, err := s.ListSessionNarrativeTraces(ctx, projectID, sessionID, limit)
	if err != nil {
		return SessionNarrative{}, err
	}

	narrative := SessionNarrative{
		Summary: summary,
		Traces:  traces,
	}
	narrative.Summary.ReturnedTraceCount = int64(len(traces))
	narrative.Summary.Truncated = narrative.Summary.TotalTraceCount > narrative.Summary.ReturnedTraceCount

	traceIDs := make([]uuid.UUID, 0, len(traces))
	tracesByID := make(map[uuid.UUID]*SessionNarrativeTrace, len(traces))

	for i := range narrative.Traces {
		narrative.Traces[i].Lineage = SessionNarrativeLineage{Type: SessionNarrativeLineageTypeUnlinked}
		traceIDs = append(traceIDs, narrative.Traces[i].ID)
		tracesByID[narrative.Traces[i].ID] = &narrative.Traces[i]
	}

	if len(traceIDs) > 0 {
		events, err := s.ListSessionNarrativeSemanticEvents(ctx, traceIDs)
		if err != nil {
			return SessionNarrative{}, err
		}

		for i := range events {
			trace := tracesByID[events[i].TraceID]
			if trace == nil {
				continue
			}
			trace.SemanticEvents = append(trace.SemanticEvents, events[i])
		}
	}

	resolveSessionNarrativeLineage(&narrative)
	return narrative, nil
}

func resolveSessionNarrativeLineage(narrative *SessionNarrative) {
	if narrative == nil || len(narrative.Traces) == 0 {
		return
	}

	indexByExternalTraceID := make(map[string]int, len(narrative.Traces))
	for i := range narrative.Traces {
		indexByExternalTraceID[narrative.Traces[i].TraceID] = i
	}

	// Explicit metadata is the highest-precedence slice for non-root traces.
	for i := 1; i < len(narrative.Traces); i++ {
		explicit := parseSessionNarrativeExplicitLink(narrative.Traces[i].Metadata)
		if explicit == nil {
			continue
		}

		parentIndex, ok := indexByExternalTraceID[explicit.ParentTraceID]
		if !ok || parentIndex >= i {
			continue
		}

		parentTraceID := narrative.Traces[parentIndex].TraceID
		narrative.Traces[i].Lineage = SessionNarrativeLineage{
			Type:          SessionNarrativeLineageTypeExplicit,
			ParentTraceID: &parentTraceID,
			TriggerSpanID: explicit.TriggerSpanID,
			LinkKind:      explicit.LinkKind,
		}
	}

	for i := 1; i < len(narrative.Traces); i++ {
		if narrative.Traces[i].Lineage.Type == SessionNarrativeLineageTypeExplicit {
			continue
		}

		parentTraceID := inferSessionNarrativeParentTraceID(narrative.Traces, i)
		if parentTraceID == nil {
			continue
		}

		narrative.Traces[i].Lineage = SessionNarrativeLineage{
			Type:          SessionNarrativeLineageTypeInferred,
			ParentTraceID: parentTraceID,
		}
	}

	for i := range narrative.Traces {
		switch narrative.Traces[i].Lineage.Type {
		case SessionNarrativeLineageTypeExplicit:
			narrative.Summary.ExplicitLinkCount++
		case SessionNarrativeLineageTypeInferred:
			narrative.Summary.InferredLinkCount++
		default:
			narrative.Summary.UnlinkedTraceCount++
		}
	}
}

func inferSessionNarrativeParentTraceID(traces []SessionNarrativeTrace, childIndex int) *string {
	if childIndex == 0 {
		return nil
	}

	child := traces[childIndex]
	predecessor := traces[childIndex-1]

	if child.StartedAt.IsZero() || predecessor.LatestActivityAt.IsZero() {
		return nil
	}
	if !child.StartedAt.After(predecessor.LatestActivityAt) {
		return nil
	}

	for i := 0; i < childIndex-1; i++ {
		other := traces[i]
		if other.StartedAt.IsZero() || other.LatestActivityAt.IsZero() {
			continue
		}
		if !other.StartedAt.Before(child.StartedAt) {
			continue
		}
		if !other.LatestActivityAt.Before(child.StartedAt) {
			return nil
		}
	}

	parentTraceID := predecessor.TraceID
	return &parentTraceID
}

func parseSessionNarrativeExplicitLink(metadata json.RawMessage) *sessionNarrativeExplicitLink {
	if len(metadata) == 0 {
		return nil
	}

	var payload map[string]any
	if err := json.Unmarshal(metadata, &payload); err != nil {
		return nil
	}

	lineageValue, ok := payload["__continua_lineage"]
	if !ok {
		return nil
	}

	lineageMap, ok := lineageValue.(map[string]any)
	if !ok {
		return nil
	}

	parentTraceID, ok := lineageMap["parent_trace_id"].(string)
	parentTraceID = strings.TrimSpace(parentTraceID)
	if !ok || parentTraceID == "" {
		return nil
	}

	link := &sessionNarrativeExplicitLink{ParentTraceID: parentTraceID}
	if triggerSpanID := optionalTrimmedString(lineageMap["trigger_span_id"]); triggerSpanID != nil {
		link.TriggerSpanID = triggerSpanID
	}
	if linkKind := optionalTrimmedString(lineageMap["link_kind"]); linkKind != nil {
		link.LinkKind = linkKind
	}

	return link
}

func optionalTrimmedString(value any) *string {
	raw, ok := value.(string)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
