package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// GetSessionNarrativeSummary implements store.Store. A session with no traces has no
// start or last activity: the query returns Go's zero time for them.
func (s *Store) GetSessionNarrativeSummary(ctx context.Context, projectID, sessionID uuid.UUID) (store.SessionNarrativeSummary, error) {
	row, err := s.q.GetSessionNarrativeSummary(ctx, platformsqlite.GetSessionNarrativeSummaryParams{
		ID:        sessionID,
		ProjectID: projectID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.SessionNarrativeSummary{}, store.ErrNotFound
	}
	if err != nil {
		return store.SessionNarrativeSummary{}, fmt.Errorf("get session narrative summary: %w", err)
	}
	return store.SessionNarrativeSummary{
		TotalTraceCount:     row.TotalTraceCount,
		RunningTraceCount:   row.RunningTraceCount,
		CompletedTraceCount: row.CompletedTraceCount,
		FailedTraceCount:    row.FailedTraceCount,
		TotalTokensIn:       row.TotalTokensIn,
		TotalTokensOut:      row.TotalTokensOut,
		TotalCostUsd:        &row.TotalCostUsd,
		StartedAt:           nonZeroTime(row.StartedAt),
		LastActivityAt:      nonZeroTime(row.LastActivityAt),
	}, nil
}

// nonZeroTime reads a time column, and Go's zero time, the "no time" of an aggregate
// over no rows, as nil.
func nonZeroTime(us int64) *time.Time {
	t := fromMicros(us)
	if t.IsZero() {
		return nil
	}
	return &t
}

// ListSessionNarrativeTraces implements store.Store.
func (s *Store) ListSessionNarrativeTraces(
	ctx context.Context, projectID, sessionID uuid.UUID, limit int32,
) ([]store.SessionNarrativeTrace, error) {
	rows, err := s.q.ListSessionNarrativeTraces(ctx, platformsqlite.ListSessionNarrativeTracesParams{
		SessionID: &sessionID,
		ProjectID: projectID,
		Limit:     int64(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list session narrative traces: %w", err)
	}
	traces := make([]store.SessionNarrativeTrace, len(rows))
	for i := range rows {
		row := &rows[i]
		traces[i] = store.SessionNarrativeTrace{
			ID:               row.ID,
			TraceID:          row.TraceID,
			Name:             row.Name,
			Status:           row.Status,
			UserID:           row.UserID,
			StartedAt:        fromMicros(row.StartedAt),
			EndedAt:          fromMicrosPtr(row.EndedAt),
			ErrorCount:       int32(ptrOrZero(row.ErrorCount)),
			TotalCostUsd:     row.TotalCostUsd,
			TotalTokensIn:    row.TotalTokensIn,
			TotalTokensOut:   row.TotalTokensOut,
			LatestActivityAt: fromMicros(row.LatestActivityAt),
			Metadata:         jsonRaw(row.Metadata),
		}
		// The query returns -1 for a trace that has not ended.
		if row.DurationMs >= 0 {
			traces[i].DurationMs = &row.DurationMs
		}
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
