package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/store"
)

// maxTraceIDsPerQuery caps the trace ids that one ListTraceSessionExternalIDs binds.
// SQLite allows 32,766 variables in a statement, and a 5 MB ingest body can name more
// traces than that.
const maxTraceIDsPerQuery = 10_000

// traceReadRow is every sqlc trace read: the embedded trace and its session's external
// id. The rows differ only by name, so each converts to GetTraceRow.
type traceReadRow interface {
	platformsqlite.GetTraceRow |
		platformsqlite.ListTracesRow |
		platformsqlite.ListTracesAscRow |
		platformsqlite.ListTracesBySessionRow |
		platformsqlite.ListTracesBySessionAscRow
}

func traceReadsOrErr[R traceReadRow](rows []R, err error) ([]store.TraceRead, error) {
	if err != nil {
		return nil, err
	}
	reads := make([]store.TraceRead, len(rows))
	for i := range rows {
		row := platformsqlite.GetTraceRow(rows[i])
		trace, err := traceFromRow(&row.Trace)
		if err != nil {
			return nil, err
		}
		reads[i] = store.TraceRead{Trace: trace, SessionExternalID: row.SessionExternalID}
	}
	return reads, nil
}

// traceFromRow converts a traces row. It fails only on tags that are not a JSON array
// of strings, which the store never writes.
func traceFromRow(row *platformsqlite.Trace) (store.Trace, error) {
	var tags []string
	if row.Tags != nil {
		if err := json.Unmarshal([]byte(*row.Tags), &tags); err != nil {
			return store.Trace{}, fmt.Errorf("decode tags of trace %s: %w", row.ID, err)
		}
	}
	return store.Trace{
		ID:                           row.ID,
		ProjectID:                    row.ProjectID,
		SessionID:                    row.SessionID,
		TraceID:                      row.TraceID,
		Name:                         row.Name,
		UserID:                       row.UserID,
		Tags:                         tags,
		Environment:                  row.Environment,
		Release:                      row.Release,
		Metadata:                     jsonRaw(row.Metadata),
		Input:                        jsonRaw(row.Input),
		Output:                       jsonRaw(row.Output),
		InputTruncated:               intBool(row.InputTruncated),
		InputOriginalSizeBytes:       row.InputOriginalSizeBytes,
		InputTruncationReason:        row.InputTruncationReason,
		OutputTruncated:              intBool(row.OutputTruncated),
		OutputOriginalSizeBytes:      row.OutputOriginalSizeBytes,
		OutputTruncationReason:       row.OutputTruncationReason,
		Status:                       row.Status,
		StartTime:                    fromMicrosPtr(row.StartTime),
		EndTime:                      fromMicrosPtr(row.EndTime),
		ServerReceivedAt:             fromMicros(row.ServerReceivedAt),
		CreatedAt:                    fromMicros(row.CreatedAt),
		UpdatedAt:                    fromMicros(row.UpdatedAt),
		Version:                      intPtr[int32](row.Version),
		DurationMs:                   row.DurationMs,
		TotalSpans:                   intPtr[int32](row.TotalSpans),
		TotalCost:                    row.TotalCost,
		TotalTokensIn:                row.TotalTokensIn,
		TotalTokensOut:               row.TotalTokensOut,
		ErrorCount:                   intPtr[int32](row.ErrorCount),
		EngineRunID:                  row.EngineRunID,
		EngineParentRunID:            row.EngineParentRunID,
		EngineRootRunID:              row.EngineRootRunID,
		EngineChildKey:               row.EngineChildKey,
		EngineChildDepth:             intPtr[int32](row.EngineChildDepth),
		EngineInstanceKey:            row.EngineInstanceKey,
		EngineDefinitionName:         row.EngineDefinitionName,
		EngineDefinitionVersion:      row.EngineDefinitionVersion,
		EngineRunStatus:              row.EngineRunStatus,
		EngineCustomStatus:           jsonRaw(row.EngineCustomStatus),
		EngineWaitState:              jsonRaw(row.EngineWaitState),
		EnginePendingActivityTasks:   row.EnginePendingActivityTasks,
		EnginePendingInboxItems:      row.EnginePendingInboxItems,
		EngineProjectionState:        row.EngineProjectionState,
		EngineLatestHistoryID:        row.EngineLatestHistoryID,
		EngineLastProjectedHistoryID: row.EngineLastProjectedHistoryID,
		EngineProjectionUpdatedAt:    fromMicrosPtr(row.EngineProjectionUpdatedAt),
	}, nil
}

// GetTrace implements store.Store.
func (s *Store) GetTrace(ctx context.Context, scope store.Scope, id uuid.UUID) (store.TraceRead, error) {
	row, err := s.q.GetTrace(ctx, platformsqlite.GetTraceParams{ID: id, ProjectID: scope.ProjectID()})
	if errors.Is(err, sql.ErrNoRows) {
		return store.TraceRead{}, store.ErrNotFound
	}
	reads, err := traceReadsOrErr([]platformsqlite.GetTraceRow{row}, err)
	if err != nil {
		return store.TraceRead{}, err
	}
	return reads[0], nil
}

// ListTraces implements store.Store.
func (s *Store) ListTraces(
	ctx context.Context, scope store.Scope, limit, offset int32, sortDir store.SortDirection,
) ([]store.TraceRead, error) {
	params := platformsqlite.ListTracesParams{ProjectID: scope.ProjectID(), Limit: int64(limit), Offset: int64(offset)}
	if sortDir == store.SortDirectionAsc {
		return traceReadsOrErr(s.q.ListTracesAsc(ctx, platformsqlite.ListTracesAscParams(params)))
	}
	return traceReadsOrErr(s.q.ListTraces(ctx, params))
}

// ListTracesBySession implements store.Store.
func (s *Store) ListTracesBySession(
	ctx context.Context, scope store.Scope, sessionID uuid.UUID, limit, offset int32, sortDir store.SortDirection,
) ([]store.TraceRead, error) {
	params := platformsqlite.ListTracesBySessionParams{
		SessionID: &sessionID,
		ProjectID: scope.ProjectID(),
		Limit:     int64(limit),
		Offset:    int64(offset),
	}
	if sortDir == store.SortDirectionAsc {
		return traceReadsOrErr(s.q.ListTracesBySessionAsc(ctx, platformsqlite.ListTracesBySessionAscParams(params)))
	}
	return traceReadsOrErr(s.q.ListTracesBySession(ctx, params))
}

// CountTraces implements store.Store.
func (s *Store) CountTraces(ctx context.Context, scope store.Scope) (int64, error) {
	return s.q.CountTraces(ctx, scope.ProjectID())
}

// CountTracesBySession implements store.Store.
func (s *Store) CountTracesBySession(ctx context.Context, scope store.Scope, sessionID uuid.UUID) (int64, error) {
	return s.q.CountTracesBySession(ctx, platformsqlite.CountTracesBySessionParams{
		SessionID: &sessionID,
		ProjectID: scope.ProjectID(),
	})
}

// TraceSessionExternalIDs implements store.Tx. It reads the ids in chunks of
// maxTraceIDsPerQuery.
func (t *Tx) TraceSessionExternalIDs(ctx context.Context, projectID uuid.UUID, traceIDs []string) (map[string]string, error) {
	sessions := make(map[string]string, len(traceIDs))
	for start := 0; start < len(traceIDs); start += maxTraceIDsPerQuery {
		rows, err := t.q.ListTraceSessionExternalIDs(ctx, platformsqlite.ListTraceSessionExternalIDsParams{
			ProjectID: projectID,
			TraceIds:  traceIDs[start:min(start+maxTraceIDsPerQuery, len(traceIDs))],
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			sessions[row.TraceID] = row.SessionExternalID
		}
	}
	return sessions, nil
}

// LockTraceUUID implements store.Tx. The transaction began with BEGIN IMMEDIATE and
// holds the database's write lock, so the read alone keeps other writers off the trace.
func (t *Tx) LockTraceUUID(ctx context.Context, projectID uuid.UUID, traceID string) (uuid.UUID, error) {
	id, err := t.q.LockTraceUUID(ctx, platformsqlite.LockTraceUUIDParams{ProjectID: projectID, TraceID: traceID})
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, store.ErrNotFound
	}
	return id, err
}

// UpsertTrace implements store.Tx.
func (t *Tx) UpsertTrace(ctx context.Context, params *store.UpsertTraceParams) (store.Trace, error) {
	var tags *string
	if params.Tags != nil {
		encoded, err := json.Marshal(params.Tags)
		if err != nil {
			return store.Trace{}, fmt.Errorf("encode trace tags: %w", err)
		}
		tags = jsonText(encoded)
	}
	row, err := t.q.UpsertTrace(ctx, platformsqlite.UpsertTraceParams{
		ID:          newID(),
		ProjectID:   params.ProjectID,
		SessionID:   params.SessionID,
		TraceID:     params.TraceID,
		Name:        params.Name,
		UserID:      params.UserID,
		Tags:        tags,
		Environment: params.Environment,
		Release:     params.Release,
		Metadata:    jsonText(params.Metadata),
		Input:       jsonText(params.Input),
		Output:      jsonText(params.Output),
		Status:      params.Status,
		StartTime:   microsPtr(params.StartTime),
		EndTime:     microsPtr(params.EndTime),
		NameSource:  int64(params.NameSource),
		Now:         t.now,

		InputTruncated:          boolInt(params.InputTruncated),
		InputOriginalSizeBytes:  params.InputOriginalSizeBytes,
		InputTruncationReason:   params.InputTruncationReason,
		OutputTruncated:         boolInt(params.OutputTruncated),
		OutputOriginalSizeBytes: params.OutputOriginalSizeBytes,
		OutputTruncationReason:  params.OutputTruncationReason,
	})
	if err != nil {
		return store.Trace{}, err
	}
	return traceFromRow(&row)
}

// RollupTrace implements store.Tx. The span triggers have kept the span totals, so it
// reads the trace row only (#522).
func (t *Tx) RollupTrace(ctx context.Context, traceID uuid.UUID) error {
	return t.q.RollupTrace(ctx, traceID)
}

// repairBatch is the number of traces that RepairTraceTotals repairs in one transaction.
const repairBatch = 500

// RepairTraceTotals recomputes the span totals of every trace from its spans, and then
// the trace's rollup: the repair for totals that a write outside the span triggers left
// wrong (#522). It returns the number of traces. Each batch of traces commits on its
// own, so a writer waits for one batch at most.
func (s *Store) RepairTraceTotals(ctx context.Context) (int, error) {
	repaired := 0
	after := uuid.Nil
	for {
		ids, err := s.q.ListTraceIDsAfter(ctx, platformsqlite.ListTraceIDsAfterParams{After: after, PageSize: repairBatch})
		if err != nil {
			return repaired, fmt.Errorf("list traces: %w", err)
		}
		if len(ids) == 0 {
			return repaired, nil
		}
		err = s.writeTx(ctx, func(tx *Tx) error {
			for _, id := range ids {
				if err := tx.q.RecomputeTraceSpanTotals(ctx, id); err != nil {
					return fmt.Errorf("recompute the span totals of trace %s: %w", id, err)
				}
				if err := tx.RollupTrace(ctx, id); err != nil {
					return fmt.Errorf("roll up trace %s: %w", id, err)
				}
			}
			return nil
		})
		if err != nil {
			return repaired, err
		}
		repaired += len(ids)
		after = ids[len(ids)-1]
	}
}
