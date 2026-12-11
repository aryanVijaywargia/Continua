package store

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/continua-ai/continua/db/gen/go/platform"
)

// InsertSpanEvent stores an event within a transaction and returns its id. It returns
// uuid.Nil when an event with the same idempotency key is already stored.
func (t *Tx) InsertSpanEvent(ctx context.Context, params *InsertSpanEventParams) (uuid.UUID, error) {
	id, err := t.q.InsertSpanEvent(ctx, platform.InsertSpanEventParams{
		ProjectID:         params.ProjectID,
		TraceID:           params.TraceID,
		SpanID:            params.SpanID,
		EventType:         params.EventType,
		Level:             params.Level,
		EventTs:           pgTimeOrNull(params.EventTs),
		Sequence:          params.Sequence,
		Message:           params.Message,
		Payload:           params.Payload,
		Truncated:         params.Truncated,
		OriginalSizeBytes: params.OriginalSizeBytes,
		TruncationReason:  params.TruncationReason,
		IdempotencyKey:    params.IdempotencyKey,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// ListSpanEventsByTrace returns all events for a trace within the supplied scope.
func (s *Store) ListSpanEventsByTrace(ctx context.Context, scope Scope, traceUUID uuid.UUID) ([]SpanEvent, error) {
	rows, err := s.q.ListSpanEventsByTrace(ctx, platform.ListSpanEventsByTraceParams{
		TraceID:         traceUUID,
		ProjectFilterID: scope.nullableProjectFilter(),
	})
	if err != nil {
		return nil, err
	}
	events := make([]SpanEvent, len(rows))
	for i := range rows {
		events[i] = spanEventFromRow(&rows[i])
	}
	return events, nil
}

func spanEventFromRow(row *platform.SpanEvent) SpanEvent {
	return SpanEvent{
		ID:                row.ID,
		ProjectID:         row.ProjectID,
		TraceID:           row.TraceID,
		SpanID:            row.SpanID,
		EventType:         row.EventType,
		Level:             row.Level,
		EventTs:           timePtr(row.EventTs),
		ServerIngestedAt:  row.ServerIngestedAt,
		Sequence:          row.Sequence,
		Message:           row.Message,
		Payload:           row.Payload,
		Truncated:         row.Truncated,
		OriginalSizeBytes: row.OriginalSizeBytes,
		TruncationReason:  row.TruncationReason,
		IdempotencyKey:    row.IdempotencyKey,
		CreatedAt:         row.CreatedAt,
	}
}
