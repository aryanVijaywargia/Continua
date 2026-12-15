package pg

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// traceReadRow is every sqlc trace read: the embedded trace and its session's
// external id. The rows differ only by name, so each converts to GetTraceRow.
type traceReadRow interface {
	platform.GetTraceRow |
		platform.ListTracesRow |
		platform.ListTracesAscRow |
		platform.ListTracesBySessionRow |
		platform.ListTracesBySessionAscRow
}

func traceReadsFromRows[R traceReadRow](rows []R) []store.TraceRead {
	reads := make([]store.TraceRead, len(rows))
	for i := range rows {
		row := platform.GetTraceRow(rows[i])
		reads[i] = traceReadFromRow(&row)
	}
	return reads
}

func traceReadFromRow(row *platform.GetTraceRow) store.TraceRead {
	return store.TraceRead{Trace: traceFromRow(&row.Trace), SessionExternalID: row.SessionExternalID}
}

func traceFromRow(row *platform.Trace) store.Trace {
	return store.Trace{
		ID:                           row.ID,
		ProjectID:                    row.ProjectID,
		SessionID:                    uuidPtr(row.SessionID),
		TraceID:                      row.TraceID,
		Name:                         row.Name,
		UserID:                       row.UserID,
		Tags:                         row.Tags,
		Environment:                  row.Environment,
		Release:                      row.Release,
		Metadata:                     row.Metadata,
		Input:                        row.Input,
		Output:                       row.Output,
		InputTruncated:               row.InputTruncated,
		InputOriginalSizeBytes:       row.InputOriginalSizeBytes,
		InputTruncationReason:        row.InputTruncationReason,
		OutputTruncated:              row.OutputTruncated,
		OutputOriginalSizeBytes:      row.OutputOriginalSizeBytes,
		OutputTruncationReason:       row.OutputTruncationReason,
		Status:                       row.Status,
		StartTime:                    timePtr(row.StartTime),
		EndTime:                      timePtr(row.EndTime),
		ServerReceivedAt:             row.ServerReceivedAt,
		CreatedAt:                    row.CreatedAt,
		UpdatedAt:                    row.UpdatedAt,
		Version:                      row.Version,
		DurationMs:                   row.DurationMs,
		TotalSpans:                   row.TotalSpans,
		TotalCost:                    numericPtr(row.TotalCost),
		TotalTokensIn:                row.TotalTokensIn,
		TotalTokensOut:               row.TotalTokensOut,
		ErrorCount:                   row.ErrorCount,
		EngineRunID:                  uuidPtr(row.EngineRunID),
		EngineParentRunID:            uuidPtr(row.EngineParentRunID),
		EngineRootRunID:              uuidPtr(row.EngineRootRunID),
		EngineChildKey:               row.EngineChildKey,
		EngineChildDepth:             row.EngineChildDepth,
		EngineInstanceKey:            row.EngineInstanceKey,
		EngineDefinitionName:         row.EngineDefinitionName,
		EngineDefinitionVersion:      row.EngineDefinitionVersion,
		EngineRunStatus:              row.EngineRunStatus,
		EngineCustomStatus:           row.EngineCustomStatus,
		EngineWaitState:              row.EngineWaitState,
		EnginePendingActivityTasks:   row.EnginePendingActivityTasks,
		EnginePendingInboxItems:      row.EnginePendingInboxItems,
		EngineProjectionState:        row.EngineProjectionState,
		EngineLatestHistoryID:        row.EngineLatestHistoryID,
		EngineLastProjectedHistoryID: row.EngineLastProjectedHistoryID,
		EngineProjectionUpdatedAt:    timePtr(row.EngineProjectionUpdatedAt),
	}
}

// CreateEngineTraceShell creates a projected engine trace shell within a transaction.
func (t *Tx) CreateEngineTraceShell(ctx context.Context, params *platform.CreateEngineTraceShellParams) (platform.Trace, error) {
	return t.q.CreateEngineTraceShell(ctx, *params)
}

// UpdateEngineTraceSummary refreshes the projected engine summary fields on a trace shell.
func (t *Tx) UpdateEngineTraceSummary(ctx context.Context, params *platform.UpdateEngineTraceSummaryParams) (platform.Trace, error) {
	return t.q.UpdateEngineTraceSummary(ctx, *params)
}

// GetTrace retrieves a trace by its internal UUID within the supplied scope.
func (s *Store) GetTrace(ctx context.Context, scope store.Scope, id uuid.UUID) (store.TraceRead, error) {
	trace, err := s.q.GetTrace(ctx, platform.GetTraceParams{
		ID:              id,
		ProjectFilterID: projectFilter(scope),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.TraceRead{}, store.ErrNotFound
	}
	if err != nil {
		return store.TraceRead{}, err
	}
	return traceReadFromRow(&trace), nil
}

// TraceSessionExternalIDs maps each of the given external trace ids that is filed under a
// session to that session's external id. It takes no lock.
func (t *Tx) TraceSessionExternalIDs(ctx context.Context, projectID uuid.UUID, traceIDs []string) (map[string]string, error) {
	rows, err := t.q.ListTraceSessionExternalIDs(ctx, platform.ListTraceSessionExternalIDsParams{
		ProjectID: projectID,
		TraceIds:  traceIDs,
	})
	if err != nil {
		return nil, err
	}
	sessions := make(map[string]string, len(rows))
	for _, row := range rows {
		sessions[row.TraceID] = row.SessionExternalID
	}
	return sessions, nil
}

// LockTraceUUID retrieves the internal UUID and holds the trace row lock until the
// transaction ends.
func (t *Tx) LockTraceUUID(ctx context.Context, projectID uuid.UUID, traceID string) (uuid.UUID, error) {
	id, err := t.q.LockTraceUUID(ctx, platform.LockTraceUUIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, store.ErrNotFound
	}
	return id, err
}

// ListTraces returns paginated traces within the supplied scope.
func (s *Store) ListTraces(ctx context.Context, scope store.Scope, limit, offset int32, sortDir store.SortDirection) ([]store.TraceRead, error) {
	if sortDir == store.SortDirectionAsc {
		rows, err := s.q.ListTracesAsc(ctx, platform.ListTracesAscParams{
			ProjectFilterID: projectFilter(scope),
			Limit:           limit,
			Offset:          offset,
		})
		if err != nil {
			return nil, err
		}
		return traceReadsFromRows(rows), nil
	}

	rows, err := s.q.ListTraces(ctx, platform.ListTracesParams{
		ProjectFilterID: projectFilter(scope),
		Limit:           limit,
		Offset:          offset,
	})
	if err != nil {
		return nil, err
	}
	return traceReadsFromRows(rows), nil
}

// ListTracesBySession returns paginated traces for a session within the supplied scope.
func (s *Store) ListTracesBySession(
	ctx context.Context,
	scope store.Scope,
	sessionID uuid.UUID,
	limit,
	offset int32,
	sortDir store.SortDirection,
) ([]store.TraceRead, error) {
	params := platform.ListTracesBySessionParams{
		SessionID:       pgUUID(sessionID),
		ProjectFilterID: projectFilter(scope),
		Limit:           limit,
		Offset:          offset,
	}

	if sortDir == store.SortDirectionAsc {
		rows, err := s.q.ListTracesBySessionAsc(ctx, platform.ListTracesBySessionAscParams(params))
		if err != nil {
			return nil, err
		}
		return traceReadsFromRows(rows), nil
	}

	rows, err := s.q.ListTracesBySession(ctx, params)
	if err != nil {
		return nil, err
	}
	return traceReadsFromRows(rows), nil
}

// CountTraces returns the total number of traces within the supplied scope.
func (s *Store) CountTraces(ctx context.Context, scope store.Scope) (int64, error) {
	return s.q.CountTraces(ctx, projectFilter(scope))
}

// CountTracesBySession returns the total number of traces for a session within the supplied scope.
func (s *Store) CountTracesBySession(ctx context.Context, scope store.Scope, sessionID uuid.UUID) (int64, error) {
	return s.q.CountTracesBySession(ctx, platform.CountTracesBySessionParams{
		SessionID:       pgUUID(sessionID),
		ProjectFilterID: projectFilter(scope),
	})
}

// RollupTrace recomputes a trace's totals from its spans within a transaction.
func (t *Tx) RollupTrace(ctx context.Context, traceID uuid.UUID) error {
	return t.q.RollupTrace(ctx, traceID)
}

// UpsertTrace inserts a trace or merges params into the stored one within a
// transaction, and returns the stored trace.
func (t *Tx) UpsertTrace(ctx context.Context, params *store.UpsertTraceParams) (store.Trace, error) {
	row, err := t.q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID:   params.ProjectID,
		SessionID:   pgUUIDOrNull(params.SessionID),
		TraceID:     params.TraceID,
		Name:        params.Name,
		NameSource:  params.NameSource,
		UserID:      params.UserID,
		Tags:        params.Tags,
		Environment: params.Environment,
		Release:     params.Release,
		Metadata:    params.Metadata,
		Input:       params.Input,
		Output:      params.Output,
		Status:      params.Status,
		StartTime:   pgTimeOrNull(params.StartTime),
		EndTime:     pgTimeOrNull(params.EndTime),

		InputTruncated:          params.InputTruncated,
		InputOriginalSizeBytes:  params.InputOriginalSizeBytes,
		InputTruncationReason:   params.InputTruncationReason,
		OutputTruncated:         params.OutputTruncated,
		OutputOriginalSizeBytes: params.OutputOriginalSizeBytes,
		OutputTruncationReason:  params.OutputTruncationReason,
	})
	if err != nil {
		return store.Trace{}, err
	}
	return traceFromRow(&row), nil
}
