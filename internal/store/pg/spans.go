package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// CreateSpanTx creates a new span within a transaction.
func (t *Tx) CreateSpan(ctx context.Context, params *platform.CreateSpanParams) (platform.Span, error) {
	return t.q.CreateSpan(ctx, *params)
}

// ListSpanSummariesByTrace returns all spans for a trace within the supplied
// scope, without their payload columns.
func (s *Store) ListSpanSummariesByTrace(ctx context.Context, scope store.Scope, traceUUID uuid.UUID) ([]store.SpanSummary, error) {
	rows, err := s.q.ListSpanSummariesByTrace(ctx, platform.ListSpanSummariesByTraceParams{
		TraceID:         traceUUID,
		ProjectFilterID: projectFilter(scope),
	})
	if err != nil {
		return nil, err
	}
	spans := make([]store.SpanSummary, len(rows))
	for i := range rows {
		spans[i] = spanSummaryFromRow(&rows[i])
	}
	return spans, nil
}

func spanSummaryFromRow(row *platform.ListSpanSummariesByTraceRow) store.SpanSummary {
	return store.SpanSummary{
		ID:                      row.ID,
		TraceID:                 row.TraceID,
		SpanID:                  row.SpanID,
		ParentSpanID:            row.ParentSpanID,
		Name:                    row.Name,
		Type:                    row.Type,
		Status:                  row.Status,
		StatusMessage:           row.StatusMessage,
		StartTime:               row.StartTime,
		EndTime:                 timePtr(row.EndTime),
		DurationMs:              row.DurationMs,
		CreatedAt:               row.CreatedAt,
		UpdatedAt:               row.UpdatedAt,
		HasInput:                row.HasInput,
		InputTruncated:          row.InputTruncated,
		InputOriginalSizeBytes:  row.InputOriginalSizeBytes,
		InputTruncationReason:   row.InputTruncationReason,
		HasOutput:               row.HasOutput,
		OutputTruncated:         row.OutputTruncated,
		OutputOriginalSizeBytes: row.OutputOriginalSizeBytes,
		OutputTruncationReason:  row.OutputTruncationReason,
		Model:                   row.Model,
		Provider:                row.Provider,
		PromptTokens:            row.PromptTokens,
		CompletionTokens:        row.CompletionTokens,
		TotalCost:               numericPtr(row.TotalCost),
	}
}

// GetSpanPayload returns the input, output, and metadata of one span of a trace.
func (s *Store) GetSpanPayload(ctx context.Context, scope store.Scope, traceUUID, spanUUID uuid.UUID) (store.SpanPayload, error) {
	payload, err := s.q.GetSpanPayload(ctx, platform.GetSpanPayloadParams{
		ID:              spanUUID,
		TraceID:         traceUUID,
		ProjectFilterID: projectFilter(scope),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.SpanPayload{}, store.ErrNotFound
	}
	if err != nil {
		return store.SpanPayload{}, err
	}
	return store.SpanPayload{Input: payload.Input, Output: payload.Output, Metadata: payload.Metadata}, nil
}

// UpsertSpan inserts a span or merges params into the stored one within a transaction.
func (t *Tx) UpsertSpan(ctx context.Context, params *store.UpsertSpanParams) error {
	totalCost, err := pgNumericOrNull(params.TotalCost)
	if err != nil {
		return fmt.Errorf("span total_cost: %w", err)
	}
	_, err = t.q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID:               params.ProjectID,
		TraceID:                 params.TraceID,
		SpanID:                  params.SpanID,
		ParentSpanID:            params.ParentSpanID,
		Name:                    params.Name,
		Type:                    params.Type,
		Status:                  params.Status,
		StatusMessage:           params.StatusMessage,
		Level:                   params.Level,
		StartTime:               params.StartTime,
		EndTime:                 pgTimeOrNull(params.EndTime),
		Input:                   params.Input,
		InputTruncated:          params.InputTruncated,
		InputOriginalSizeBytes:  params.InputOriginalSizeBytes,
		InputTruncationReason:   params.InputTruncationReason,
		Output:                  params.Output,
		OutputTruncated:         params.OutputTruncated,
		OutputOriginalSizeBytes: params.OutputOriginalSizeBytes,
		OutputTruncationReason:  params.OutputTruncationReason,
		Model:                   params.Model,
		Provider:                params.Provider,
		PromptTokens:            params.PromptTokens,
		CompletionTokens:        params.CompletionTokens,
		TotalTokens:             params.TotalTokens,
		TotalCost:               totalCost,
		Metadata:                params.Metadata,
		Sequence:                params.Sequence,
		Depth:                   params.Depth,
	})
	return err
}
