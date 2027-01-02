package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// GetSessionWithTraceCount implements store.Store.
func (s *Store) GetSessionWithTraceCount(ctx context.Context, scope store.Scope, id uuid.UUID) (store.SessionWithCount, error) {
	row, err := s.q.GetSessionWithTraceCount(ctx, platformsqlite.GetSessionWithTraceCountParams{
		ID:        id,
		ProjectID: scope.ProjectID(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.SessionWithCount{}, store.ErrNotFound
	}
	if err != nil {
		return store.SessionWithCount{}, err
	}
	return store.SessionWithCount{Session: sessionFromRow(&row.Session), TraceCount: row.TraceCount}, nil
}

// ListSessionsWithTraceCount implements store.Store.
func (s *Store) ListSessionsWithTraceCount(ctx context.Context, scope store.Scope, limit, offset int32) ([]store.SessionWithCount, error) {
	rows, err := s.q.ListSessionsWithTraceCount(ctx, platformsqlite.ListSessionsWithTraceCountParams{
		ProjectID: scope.ProjectID(),
		Limit:     int64(limit),
		Offset:    int64(offset),
	})
	if err != nil {
		return nil, err
	}
	sessions := make([]store.SessionWithCount, len(rows))
	for i := range rows {
		sessions[i] = store.SessionWithCount{Session: sessionFromRow(&rows[i].Session), TraceCount: rows[i].TraceCount}
	}
	return sessions, nil
}

// CountSessions implements store.Store.
func (s *Store) CountSessions(ctx context.Context, scope store.Scope) (int64, error) {
	return s.q.CountSessions(ctx, scope.ProjectID())
}

// UpsertSessionContext implements store.Tx.
func (t *Tx) UpsertSessionContext(
	ctx context.Context, projectID uuid.UUID, externalID string, params store.SessionContextParams,
) (store.Session, error) {
	metadata, err := params.MetadataJSON()
	if err != nil {
		return store.Session{}, fmt.Errorf("encode session metadata: %w", err)
	}
	return sessionOrErr(t.q.UpsertSessionContext(ctx, platformsqlite.UpsertSessionContextParams{
		ID:         newID(),
		ProjectID:  projectID,
		ExternalID: externalID,
		Name:       params.Name,
		UserID:     params.UserID,
		Metadata:   string(metadata),
		Now:        t.now,
	}))
}

// GetSession implements store.Tx.
func (t *Tx) GetSession(ctx context.Context, id uuid.UUID) (store.Session, error) {
	return sessionOrErr(t.q.GetSession(ctx, id))
}

func sessionFromRow(row *platformsqlite.Session) store.Session {
	return store.Session{
		ID:         row.ID,
		ProjectID:  row.ProjectID,
		ExternalID: row.ExternalID,
		Name:       row.Name,
		UserID:     row.UserID,
		Metadata:   jsonRaw(row.Metadata),
		CreatedAt:  fromMicros(row.CreatedAt),
		UpdatedAt:  fromMicros(row.UpdatedAt),
	}
}

// sessionOrErr converts a sessions row, and no row to store.ErrNotFound.
//
//nolint:gocritic // hugeParam: by value, a sqlc call's two results pass straight in.
func sessionOrErr(row platformsqlite.Session, err error) (store.Session, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return store.Session{}, store.ErrNotFound
	}
	if err != nil {
		return store.Session{}, err
	}
	return sessionFromRow(&row), nil
}
