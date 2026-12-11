package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// GetSessionCompareTraces implements store.Store.
func (s *Store) GetSessionCompareTraces(
	ctx context.Context, projectID, sessionID, baselineTraceID, candidateTraceID uuid.UUID,
) (store.SessionCompareTraces, error) {
	row, err := s.q.GetCompareValidation(ctx, platform.GetCompareValidationParams{
		ID:        sessionID,
		ProjectID: projectID,
		ID_2:      baselineTraceID,
		ID_3:      candidateTraceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.SessionCompareTraces{}, store.ErrNotFound
	}
	if err != nil {
		return store.SessionCompareTraces{}, fmt.Errorf("get compare validation: %w", err)
	}

	return store.SessionCompareTraces{
		Session: store.SessionCompareSessionHeader{
			ID:         row.SessionID,
			ExternalID: row.SessionExternalID,
			Name:       row.SessionName,
		},
		Baseline: compareTraceHeader(
			row.BaselineID,
			row.BaselineTraceID,
			row.BaselineName,
			row.BaselineStatus,
			uuidPtr(row.BaselineEngineRunID),
			row.BaselineEngineDefinitionName,
			row.BaselineEngineDefinitionVersion,
			row.BaselineEngineProjectionState,
			row.BaselineUserID,
			row.BaselineStartedAt,
			row.BaselineEndedAt,
			row.BaselineDurationMs,
			row.BaselineErrorCount,
			row.BaselineTotalCostUsd,
			row.BaselineTotalTokensIn,
			row.BaselineTotalTokensOut,
		),
		Candidate: compareTraceHeader(
			row.CandidateID,
			row.CandidateTraceID,
			row.CandidateName,
			row.CandidateStatus,
			uuidPtr(row.CandidateEngineRunID),
			row.CandidateEngineDefinitionName,
			row.CandidateEngineDefinitionVersion,
			row.CandidateEngineProjectionState,
			row.CandidateUserID,
			row.CandidateStartedAt,
			row.CandidateEndedAt,
			row.CandidateDurationMs,
			row.CandidateErrorCount,
			row.CandidateTotalCostUsd,
			row.CandidateTotalTokensIn,
			row.CandidateTotalTokensOut,
		),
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
			StartTime:        row.StartTime,
			EndTime:          timePtr(row.EndTime),
			DurationMs:       row.DurationMs,
			PromptTokens:     row.PromptTokens,
			CompletionTokens: row.CompletionTokens,
			TotalCostUsd:     float32Ptr(numericPtr(row.TotalCost)),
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
		if row.EventTs.Valid {
			timestamp = row.EventTs.Time
		}
		events[i] = store.SessionCompareSemanticEvent{
			ID:        row.ID,
			TraceID:   row.TraceID,
			SpanID:    row.SpanID,
			SpanName:  row.SpanName,
			EventType: row.EventType,
			Timestamp: timestamp,
			Message:   row.Message,
			Payload:   row.Payload,
		}
	}
	return events, nil
}

func compareTraceHeader(
	id uuid.UUID,
	traceID string,
	name *string,
	status string,
	engineRunID *uuid.UUID,
	engineDefinitionName *string,
	engineDefinitionVersion *string,
	engineProjectionState *string,
	userID *string,
	startedAt time.Time,
	endedAt pgtype.Timestamptz,
	durationMs *int64,
	errorCount *int32,
	totalCost pgtype.Numeric,
	totalTokensIn int64,
	totalTokensOut int64,
) store.SessionCompareTraceHeader {
	header := store.SessionCompareTraceHeader{
		ID:                      id,
		TraceID:                 traceID,
		Status:                  status,
		EngineRunID:             engineRunID,
		EngineDefinitionName:    engineDefinitionName,
		EngineDefinitionVersion: engineDefinitionVersion,
		EngineProjectionState:   engineProjectionState,
		UserID:                  userID,
		StartedAt:               startedAt,
		EndedAt:                 timePtr(endedAt),
		DurationMs:              durationMs,
		TotalCostUsd:            float32Ptr(numericPtr(totalCost)),
		TotalTokensIn:           &totalTokensIn,
		TotalTokensOut:          &totalTokensOut,
	}
	if name != nil {
		header.Name = *name
	}
	if errorCount != nil {
		value := int(*errorCount)
		header.ErrorCount = &value
	}
	return header
}

func float32Ptr(value *float64) *float32 {
	if value == nil {
		return nil
	}
	narrowed := float32(*value)
	return &narrowed
}
