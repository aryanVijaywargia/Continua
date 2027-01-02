package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// ListSpanSummariesByTrace implements store.Store.
func (s *Store) ListSpanSummariesByTrace(ctx context.Context, scope store.Scope, traceID uuid.UUID) ([]store.SpanSummary, error) {
	rows, err := s.q.ListSpanSummariesByTrace(ctx, platformsqlite.ListSpanSummariesByTraceParams{
		TraceID:   traceID,
		ProjectID: scope.ProjectID(),
	})
	if err != nil {
		return nil, err
	}
	spans := make([]store.SpanSummary, len(rows))
	for i := range rows {
		row := &rows[i]
		spans[i] = store.SpanSummary{
			ID:                      row.ID,
			TraceID:                 row.TraceID,
			SpanID:                  row.SpanID,
			ParentSpanID:            row.ParentSpanID,
			Name:                    row.Name,
			Type:                    row.Type,
			Status:                  row.Status,
			StatusMessage:           row.StatusMessage,
			StartTime:               fromMicros(row.StartTime),
			EndTime:                 fromMicrosPtr(row.EndTime),
			DurationMs:              row.DurationMs,
			CreatedAt:               fromMicros(row.CreatedAt),
			UpdatedAt:               fromMicros(row.UpdatedAt),
			HasInput:                row.HasInput,
			InputTruncated:          intBool(row.InputTruncated),
			InputOriginalSizeBytes:  row.InputOriginalSizeBytes,
			InputTruncationReason:   row.InputTruncationReason,
			HasOutput:               row.HasOutput,
			OutputTruncated:         intBool(row.OutputTruncated),
			OutputOriginalSizeBytes: row.OutputOriginalSizeBytes,
			OutputTruncationReason:  row.OutputTruncationReason,
			Model:                   row.Model,
			Provider:                row.Provider,
			PromptTokens:            row.PromptTokens,
			CompletionTokens:        row.CompletionTokens,
			TotalCost:               row.TotalCost,
		}
	}
	return spans, nil
}

// GetSpanPayload implements store.Store.
func (s *Store) GetSpanPayload(ctx context.Context, scope store.Scope, traceID, spanID uuid.UUID) (store.SpanPayload, error) {
	row, err := s.q.GetSpanPayload(ctx, platformsqlite.GetSpanPayloadParams{
		ID:        spanID,
		TraceID:   traceID,
		ProjectID: scope.ProjectID(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.SpanPayload{}, store.ErrNotFound
	}
	if err != nil {
		return store.SpanPayload{}, err
	}
	return store.SpanPayload{Input: jsonRaw(row.Input), Output: jsonRaw(row.Output), Metadata: jsonRaw(row.Metadata)}, nil
}

// UpsertSpan implements store.Tx. The cost is stored as sent, unrounded (#373). A
// cost that is not a finite number fails: SQLite would store NaN as NULL. A span that the
// engine journal owns stays as it is.
func (t *Tx) UpsertSpan(ctx context.Context, params *store.UpsertSpanParams) error {
	if cost := params.TotalCost; cost != nil && (math.IsNaN(*cost) || math.IsInf(*cost, 0)) {
		return fmt.Errorf("span %s: cost %v is not a finite number", params.SpanID, *cost)
	}
	_, err := t.q.UpsertSpan(ctx, platformsqlite.UpsertSpanParams{
		ID:                      newID(),
		ProjectID:               params.ProjectID,
		TraceID:                 params.TraceID,
		SpanID:                  params.SpanID,
		ParentSpanID:            params.ParentSpanID,
		Name:                    params.Name,
		Type:                    params.Type,
		Status:                  params.Status,
		StatusMessage:           params.StatusMessage,
		Level:                   params.Level,
		StartTime:               params.StartTime.UnixMicro(),
		EndTime:                 microsPtr(params.EndTime),
		Input:                   jsonText(params.Input),
		InputTruncated:          boolInt(params.InputTruncated),
		InputOriginalSizeBytes:  params.InputOriginalSizeBytes,
		InputTruncationReason:   params.InputTruncationReason,
		Output:                  jsonText(params.Output),
		OutputTruncated:         boolInt(params.OutputTruncated),
		OutputOriginalSizeBytes: params.OutputOriginalSizeBytes,
		OutputTruncationReason:  params.OutputTruncationReason,
		Model:                   params.Model,
		Provider:                params.Provider,
		PromptTokens:            params.PromptTokens,
		CompletionTokens:        params.CompletionTokens,
		TotalTokens:             params.TotalTokens,
		TotalCost:               params.TotalCost,
		Metadata:                jsonText(params.Metadata),
		Sequence:                intPtr[int64](params.Sequence),
		Depth:                   intPtr[int64](params.Depth),
		Now:                     t.now,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// InsertSpanEvent implements store.Tx.
func (t *Tx) InsertSpanEvent(ctx context.Context, params *store.InsertSpanEventParams) (uuid.UUID, error) {
	id, err := t.q.InsertSpanEvent(ctx, platformsqlite.InsertSpanEventParams{
		ID:                newID(),
		ProjectID:         params.ProjectID,
		TraceID:           params.TraceID,
		SpanID:            params.SpanID,
		EventType:         params.EventType,
		Level:             params.Level,
		EventTs:           microsPtr(params.EventTs),
		Sequence:          intPtr[int64](params.Sequence),
		Message:           params.Message,
		Payload:           jsonText(params.Payload),
		Truncated:         boolInt(params.Truncated),
		OriginalSizeBytes: params.OriginalSizeBytes,
		TruncationReason:  params.TruncationReason,
		IdempotencyKey:    params.IdempotencyKey,
		Now:               t.now,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// ListSpanEventsByTrace implements store.Store.
func (s *Store) ListSpanEventsByTrace(ctx context.Context, scope store.Scope, traceID uuid.UUID) ([]store.SpanEvent, error) {
	rows, err := s.q.ListSpanEventsByTrace(ctx, platformsqlite.ListSpanEventsByTraceParams{
		TraceID:   traceID,
		ProjectID: scope.ProjectID(),
	})
	if err != nil {
		return nil, err
	}
	events := make([]store.SpanEvent, len(rows))
	for i := range rows {
		events[i] = spanEventFromRow(&rows[i])
	}
	return events, nil
}

func spanEventFromRow(row *platformsqlite.SpanEvent) store.SpanEvent {
	return store.SpanEvent{
		ID:                row.ID,
		ProjectID:         row.ProjectID,
		TraceID:           row.TraceID,
		SpanID:            row.SpanID,
		EventType:         row.EventType,
		Level:             row.Level,
		EventTs:           fromMicrosPtr(row.EventTs),
		ServerIngestedAt:  fromMicros(row.ServerIngestedAt),
		Sequence:          intPtr[int32](row.Sequence),
		Message:           row.Message,
		Payload:           jsonRaw(row.Payload),
		Truncated:         intBool(row.Truncated),
		OriginalSizeBytes: row.OriginalSizeBytes,
		TruncationReason:  row.TruncationReason,
		IdempotencyKey:    row.IdempotencyKey,
		CreatedAt:         fromMicros(row.CreatedAt),
	}
}

// ClaimBatch implements store.Tx. The insert returns no row when another batch holds
// the key; writes are serialized, so that batch has committed and is readable.
func (t *Tx) ClaimBatch(ctx context.Context, projectID uuid.UUID, batchKey, payloadHash string) (store.BatchClaim, error) {
	id, err := t.q.ClaimBatch(ctx, platformsqlite.ClaimBatchParams{
		ID: newID(), ProjectID: projectID, BatchKey: batchKey, PayloadHash: &payloadHash, CreatedAt: t.now,
	})
	if !errors.Is(err, sql.ErrNoRows) {
		return store.BatchClaim{ID: id, Inserted: err == nil, PayloadHash: &payloadHash}, err
	}
	batch, err := t.q.GetBatch(ctx, platformsqlite.GetBatchParams{ProjectID: projectID, BatchKey: batchKey})
	return store.BatchClaim{ID: batch.ID, PayloadHash: batch.PayloadHash}, err
}
