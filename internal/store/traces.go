package store

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/continua-ai/continua/db/gen/go/platform"
)

// TraceRead is the unified trace read model across sqlc and handwritten search paths.
type TraceRead struct {
	platform.Trace
	SessionExternalID *string
}

type traceReadRow interface {
	platform.GetTraceRow |
		platform.ListTracesRow |
		platform.ListTracesAscRow |
		platform.ListTracesBySessionRow |
		platform.ListTracesBySessionAscRow
}

func mapTraceReadRow[T traceReadRow](row T) TraceRead {
	switch row := any(row).(type) {
	case platform.GetTraceRow:
		return TraceRead{
			Trace:             row.Trace,
			SessionExternalID: row.SessionExternalID,
		}
	case platform.ListTracesRow:
		return TraceRead{
			Trace:             row.Trace,
			SessionExternalID: row.SessionExternalID,
		}
	case platform.ListTracesAscRow:
		return TraceRead{
			Trace:             row.Trace,
			SessionExternalID: row.SessionExternalID,
		}
	case platform.ListTracesBySessionRow:
		return TraceRead{
			Trace:             row.Trace,
			SessionExternalID: row.SessionExternalID,
		}
	case platform.ListTracesBySessionAscRow:
		return TraceRead{
			Trace:             row.Trace,
			SessionExternalID: row.SessionExternalID,
		}
	default:
		return TraceRead{}
	}
}

func mapTraceReadRows[T traceReadRow](rows []T) []TraceRead {
	result := make([]TraceRead, len(rows))
	for i := range rows {
		result[i] = mapTraceReadRow(rows[i])
	}
	return result
}

// CreateTraceTx creates a new trace within a transaction.
func (t *Tx) CreateTrace(ctx context.Context, params *platform.CreateTraceParams) (platform.Trace, error) {
	return t.q.CreateTrace(ctx, *params)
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
func (s *Store) GetTrace(ctx context.Context, scope Scope, id uuid.UUID) (TraceRead, error) {
	trace, err := s.q.GetTrace(ctx, platform.GetTraceParams{
		ID:              id,
		ProjectFilterID: scope.nullableProjectFilter(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return TraceRead{}, ErrNotFound
	}
	if err != nil {
		return TraceRead{}, err
	}
	return mapTraceReadRow(trace), nil
}

// GetTraceByExternalIDTx retrieves a trace by external ID within a transaction.
func (t *Tx) GetTraceByExternalID(ctx context.Context, projectID uuid.UUID, traceID string) (platform.Trace, error) {
	trace, err := t.q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return platform.Trace{}, ErrNotFound
	}
	return trace, err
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

// GetTraceUUID retrieves just the internal UUID for a trace by external ID.
// This is useful for mapping external trace IDs to internal UUIDs during ingestion.
func (s *Store) GetTraceUUID(ctx context.Context, projectID uuid.UUID, traceID string) (uuid.UUID, error) {
	id, err := s.q.GetTraceUUID(ctx, platform.GetTraceUUIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	return id, err
}

// LockTraceUUID retrieves the internal UUID and holds the trace row lock until the
// transaction ends.
func (t *Tx) LockTraceUUID(ctx context.Context, projectID uuid.UUID, traceID string) (uuid.UUID, error) {
	id, err := t.q.LockTraceUUID(ctx, platform.LockTraceUUIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	return id, err
}

// ListTraces returns paginated traces within the supplied scope.
func (s *Store) ListTraces(ctx context.Context, scope Scope, limit, offset int32, sortDir SortDirection) ([]TraceRead, error) {
	if normalizeSortDirection(sortDir) == SortDirectionAsc {
		rows, err := s.q.ListTracesAsc(ctx, platform.ListTracesAscParams{
			ProjectFilterID: scope.nullableProjectFilter(),
			Limit:           limit,
			Offset:          offset,
		})
		if err != nil {
			return nil, err
		}
		return mapTraceReadRows(rows), nil
	}

	rows, err := s.q.ListTraces(ctx, platform.ListTracesParams{
		ProjectFilterID: scope.nullableProjectFilter(),
		Limit:           limit,
		Offset:          offset,
	})
	if err != nil {
		return nil, err
	}
	return mapTraceReadRows(rows), nil
}

// ListTracesBySession returns paginated traces for a session within the supplied scope.
func (s *Store) ListTracesBySession(
	ctx context.Context,
	scope Scope,
	sessionID uuid.UUID,
	limit,
	offset int32,
	sortDir SortDirection,
) ([]TraceRead, error) {
	params := platform.ListTracesBySessionParams{
		SessionID:       pgtype.UUID{Bytes: sessionID, Valid: true},
		ProjectFilterID: scope.nullableProjectFilter(),
		Limit:           limit,
		Offset:          offset,
	}

	if normalizeSortDirection(sortDir) == SortDirectionAsc {
		rows, err := s.q.ListTracesBySessionAsc(ctx, platform.ListTracesBySessionAscParams(params))
		if err != nil {
			return nil, err
		}
		return mapTraceReadRows(rows), nil
	}

	rows, err := s.q.ListTracesBySession(ctx, params)
	if err != nil {
		return nil, err
	}
	return mapTraceReadRows(rows), nil
}

// CountTraces returns the total number of traces within the supplied scope.
func (s *Store) CountTraces(ctx context.Context, scope Scope) (int64, error) {
	return s.q.CountTraces(ctx, scope.nullableProjectFilter())
}

// CountTracesBySession returns the total number of traces for a session within the supplied scope.
func (s *Store) CountTracesBySession(ctx context.Context, scope Scope, sessionID uuid.UUID) (int64, error) {
	return s.q.CountTracesBySession(ctx, platform.CountTracesBySessionParams{
		SessionID:       pgtype.UUID{Bytes: sessionID, Valid: true},
		ProjectFilterID: scope.nullableProjectFilter(),
	})
}

// UpdateTraceStatusTx updates trace status within a transaction.
func (t *Tx) UpdateTraceStatus(ctx context.Context, params platform.UpdateTraceStatusParams) (platform.Trace, error) {
	return t.q.UpdateTraceStatus(ctx, params)
}

// UpdateTraceRollupsTx updates trace rollups within a transaction.
func (t *Tx) UpdateTraceRollups(ctx context.Context, params platform.UpdateTraceRollupsParams) error {
	return t.q.UpdateTraceRollups(ctx, params)
}

// UpsertTraceTx upserts a trace within a transaction.
func (t *Tx) UpsertTrace(ctx context.Context, params *platform.UpsertTraceParams) (platform.Trace, error) {
	return t.q.UpsertTrace(ctx, *params)
}

func pgUUID(value uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: value, Valid: true}
}
