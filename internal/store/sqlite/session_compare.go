package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/store"
)

// GetSessionCompareTraces implements store.Store.
func (s *Store) GetSessionCompareTraces(
	ctx context.Context, projectID, sessionID, baselineTraceID, candidateTraceID uuid.UUID,
) (store.SessionCompareTraces, error) {
	row, err := s.q.GetCompareValidation(ctx, platformsqlite.GetCompareValidationParams{
		BaselineID:  baselineTraceID,
		CandidateID: candidateTraceID,
		SessionID:   sessionID,
		ProjectID:   projectID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.SessionCompareTraces{}, store.ErrNotFound
	}
	if err != nil {
		return store.SessionCompareTraces{}, fmt.Errorf("get compare validation: %w", err)
	}

	baselineErrors, candidateErrors := int(row.BaselineErrorCount), int(row.CandidateErrorCount)
	return store.SessionCompareTraces{
		Session: store.SessionCompareSessionHeader{
			ID:         row.SessionID,
			ExternalID: row.SessionExternalID,
			Name:       row.SessionName,
		},
		Baseline: store.SessionCompareTraceHeader{
			ID:                      row.BaselineID,
			TraceID:                 row.BaselineTraceID,
			Name:                    ptrOrZero(row.BaselineName),
			Status:                  row.BaselineStatus,
			EngineRunID:             row.BaselineEngineRunID,
			EngineDefinitionName:    row.BaselineEngineDefinitionName,
			EngineDefinitionVersion: row.BaselineEngineDefinitionVersion,
			EngineProjectionState:   row.BaselineEngineProjectionState,
			UserID:                  row.BaselineUserID,
			StartedAt:               fromMicros(row.BaselineStartedAt),
			EndedAt:                 fromMicrosPtr(row.BaselineEndedAt),
			DurationMs:              row.BaselineDurationMs,
			ErrorCount:              &baselineErrors,
			TotalCostUsd:            float32Ptr(row.BaselineTotalCostUsd),
			TotalTokensIn:           &row.BaselineTotalTokensIn,
			TotalTokensOut:          &row.BaselineTotalTokensOut,
		},
		Candidate: store.SessionCompareTraceHeader{
			ID:                      row.CandidateID,
			TraceID:                 row.CandidateTraceID,
			Name:                    ptrOrZero(row.CandidateName),
			Status:                  row.CandidateStatus,
			EngineRunID:             row.CandidateEngineRunID,
			EngineDefinitionName:    row.CandidateEngineDefinitionName,
			EngineDefinitionVersion: row.CandidateEngineDefinitionVersion,
			EngineProjectionState:   row.CandidateEngineProjectionState,
			UserID:                  row.CandidateUserID,
			StartedAt:               fromMicros(row.CandidateStartedAt),
			EndedAt:                 fromMicrosPtr(row.CandidateEndedAt),
			DurationMs:              row.CandidateDurationMs,
			ErrorCount:              &candidateErrors,
			TotalCostUsd:            float32Ptr(row.CandidateTotalCostUsd),
			TotalTokensIn:           &row.CandidateTotalTokensIn,
			TotalTokensOut:          &row.CandidateTotalTokensOut,
		},
	}, nil
}

// CountSessionCompareRows implements store.Store.
func (s *Store) CountSessionCompareRows(
	ctx context.Context, traceIDs []uuid.UUID,
) (spans, semanticEvents map[uuid.UUID]int, err error) {
	spanRows, err := s.q.GetCompareSpanCounts(ctx, traceIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("get compare span counts: %w", err)
	}
	semanticRows, err := s.q.GetCompareSemanticCounts(ctx, traceIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("get compare semantic counts: %w", err)
	}

	spans = make(map[uuid.UUID]int, len(spanRows))
	for _, row := range spanRows {
		spans[row.TraceID] = int(row.SpanCount)
	}
	semanticEvents = make(map[uuid.UUID]int, len(semanticRows))
	for _, row := range semanticRows {
		semanticEvents[row.TraceID] = int(row.SemanticCount)
	}
	return spans, semanticEvents, nil
}

// ListSessionCompareSpans implements store.Store.
func (s *Store) ListSessionCompareSpans(ctx context.Context, traceIDs []uuid.UUID) ([]store.SessionCompareSpan, error) {
	rows, err := s.q.ListCompareSpans(ctx, traceIDs)
	if err != nil {
		return nil, fmt.Errorf("list compare spans: %w", err)
	}
	spans := make([]store.SessionCompareSpan, len(rows))
	for i := range rows {
		row := &rows[i]
		spans[i] = store.SessionCompareSpan{
			ID:               row.ID,
			TraceID:          row.TraceID,
			SpanID:           row.SpanID,
			ParentSpanID:     row.ParentSpanID,
			Name:             row.Name,
			Type:             row.Type,
			Status:           row.Status,
			StatusMessage:    row.StatusMessage,
			StartTime:        fromMicros(row.StartTime),
			EndTime:          fromMicrosPtr(row.EndTime),
			DurationMs:       row.DurationMs,
			PromptTokens:     row.PromptTokens,
			CompletionTokens: row.CompletionTokens,
			TotalCostUsd:     float32Ptr(row.TotalCost),
			Model:            row.Model,
		}
	}
	return spans, nil
}

// ListSessionCompareSemanticEvents implements store.Store.
func (s *Store) ListSessionCompareSemanticEvents(
	ctx context.Context, traceIDs []uuid.UUID,
) ([]store.SessionCompareSemanticEvent, error) {
	rows, err := s.q.ListCompareSemanticEvents(ctx, traceIDs)
	if err != nil {
		return nil, fmt.Errorf("list compare semantic events: %w", err)
	}
	events := make([]store.SessionCompareSemanticEvent, len(rows))
	for i := range rows {
		row := &rows[i]
		timestamp := row.ServerIngestedAt
		if row.EventTs != nil {
			timestamp = *row.EventTs
		}
		events[i] = store.SessionCompareSemanticEvent{
			ID:        row.ID,
			TraceID:   row.TraceID,
			SpanID:    row.SpanID,
			SpanName:  row.SpanName,
			EventType: row.EventType,
			Timestamp: fromMicros(timestamp),
			Message:   row.Message,
			Payload:   jsonRaw(row.Payload),
		}
	}
	return events, nil
}

// ptrOrZero returns *v, or the zero value for nil.
func ptrOrZero[T any](v *T) T {
	if v == nil {
		var zero T
		return zero
	}
	return *v
}
