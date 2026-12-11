package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// GetSessionNarrativeSummary implements store.Store.
func (s *Store) GetSessionNarrativeSummary(ctx context.Context, projectID, sessionID uuid.UUID) (store.SessionNarrativeSummary, error) {
	row, err := s.q.GetSessionNarrativeSummary(ctx, platform.GetSessionNarrativeSummaryParams{
		ID:        sessionID,
		ProjectID: projectID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.SessionNarrativeSummary{}, store.ErrNotFound
	}
	if err != nil {
		return store.SessionNarrativeSummary{}, fmt.Errorf("get session narrative summary: %w", err)
	}

	totalTokensIn, err := int64FromAny(row.TotalTokensIn)
	if err != nil {
		return store.SessionNarrativeSummary{}, fmt.Errorf("decode narrative total_tokens_in: %w", err)
	}

	totalTokensOut, err := int64FromAny(row.TotalTokensOut)
	if err != nil {
		return store.SessionNarrativeSummary{}, fmt.Errorf("decode narrative total_tokens_out: %w", err)
	}

	return store.SessionNarrativeSummary{
		TotalTraceCount:     row.TotalTraceCount,
		RunningTraceCount:   row.RunningTraceCount,
		CompletedTraceCount: row.CompletedTraceCount,
		FailedTraceCount:    row.FailedTraceCount,
		TotalTokensIn:       totalTokensIn,
		TotalTokensOut:      totalTokensOut,
		TotalCostUsd:        numericPtr(row.TotalCostUsd),
		StartedAt:           nullableNarrativeTimeFromAny(row.StartedAt),
		LastActivityAt:      nullableNarrativeTimeFromAny(row.LastActivityAt),
	}, nil
}

// ListSessionNarrativeTraces implements store.Store.
func (s *Store) ListSessionNarrativeTraces(
	ctx context.Context, projectID, sessionID uuid.UUID, limit int32,
) ([]store.SessionNarrativeTrace, error) {
	rows, err := s.q.ListSessionNarrativeTraces(ctx, platform.ListSessionNarrativeTracesParams{
		SessionID: pgUUID(sessionID),
		ProjectID: projectID,
		Limit:     limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list session narrative traces: %w", err)
	}

	traces := make([]store.SessionNarrativeTrace, len(rows))
	for i := range rows {
		traces[i] = sessionNarrativeTraceFromRow(&rows[i])
	}
	return traces, nil
}

// ListSessionNarrativeSemanticEvents implements store.Store.
func (s *Store) ListSessionNarrativeSemanticEvents(
	ctx context.Context, traceIDs []uuid.UUID,
) ([]store.SessionNarrativeSemanticEvent, error) {
	rows, err := s.q.ListSessionNarrativeSemanticEvents(ctx, traceIDs)
	if err != nil {
		return nil, fmt.Errorf("list session narrative semantic events: %w", err)
	}

	events := make([]store.SessionNarrativeSemanticEvent, len(rows))
	for i := range rows {
		events[i] = store.SessionNarrativeSemanticEvent{
			SpanEvent: spanEventFromRow(&rows[i].SpanEvent),
			SpanName:  rows[i].SpanName,
		}
	}
	return events, nil
}

func sessionNarrativeTraceFromRow(row *platform.ListSessionNarrativeTracesRow) store.SessionNarrativeTrace {
	trace := store.SessionNarrativeTrace{
		ID:               row.ID,
		TraceID:          row.TraceID,
		Name:             row.Name,
		Status:           row.Status,
		UserID:           row.UserID,
		StartedAt:        row.StartedAt,
		ErrorCount:       derefInt32(row.ErrorCount),
		TotalCostUsd:     numericPtr(row.TotalCostUsd),
		TotalTokensIn:    row.TotalTokensIn,
		TotalTokensOut:   row.TotalTokensOut,
		LatestActivityAt: row.LatestActivityAt,
		Metadata:         append(json.RawMessage(nil), row.Metadata...),
		EndedAt:          timePtr(row.EndedAt),
	}

	if row.DurationMs >= 0 {
		durationMs := row.DurationMs
		trace.DurationMs = &durationMs
	}

	return trace
}

func nullableNarrativeTime(ts time.Time) *time.Time {
	if ts.IsZero() {
		return nil
	}
	value := ts
	return &value
}

func nullableNarrativeTimeFromAny(value any) *time.Time {
	switch v := value.(type) {
	case nil:
		return nil
	case time.Time:
		return nullableNarrativeTime(v)
	case *time.Time:
		if v == nil {
			return nil
		}
		return nullableNarrativeTime(*v)
	case pgtype.Timestamptz:
		if !v.Valid {
			return nil
		}
		return nullableNarrativeTime(v.Time)
	case *pgtype.Timestamptz:
		if v == nil || !v.Valid {
			return nil
		}
		return nullableNarrativeTime(v.Time)
	default:
		return nil
	}
}

func derefInt32(value *int32) int32 {
	if value == nil {
		return 0
	}
	return *value
}

func int64FromAny(value any) (int64, error) {
	switch v := value.(type) {
	case nil:
		return 0, nil
	case int64:
		return v, nil
	case int32:
		return int64(v), nil
	case int:
		return int64(v), nil
	case uint64:
		if v > math.MaxInt64 {
			return 0, fmt.Errorf("uint64 %d exceeds int64", v)
		}
		return int64(v), nil
	case float64:
		return int64(v), nil
	case string:
		return strconv.ParseInt(v, 10, 64)
	case []byte:
		return strconv.ParseInt(string(v), 10, 64)
	case pgtype.Int8:
		if !v.Valid {
			return 0, nil
		}
		return v.Int64, nil
	default:
		return 0, fmt.Errorf("unsupported int64 source type %T", value)
	}
}
