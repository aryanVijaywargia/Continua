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

// sessionWithCountRow is a session read row with its trace count. The row types have
// identical fields, so the generic function converts each to the first.
type sessionWithCountRow interface {
	platform.GetSessionWithTraceCountRow | platform.ListSessionsWithTraceCountRow
}

func sessionWithCountFromRow[R sessionWithCountRow](r R) store.SessionWithCount {
	row := platform.GetSessionWithTraceCountRow(r)
	return store.SessionWithCount{
		Session: sessionFromRow(&platform.Session{
			ID:         row.ID,
			ProjectID:  row.ProjectID,
			Name:       row.Name,
			UserID:     row.UserID,
			Metadata:   row.Metadata,
			CreatedAt:  row.CreatedAt,
			UpdatedAt:  row.UpdatedAt,
			ExternalID: row.ExternalID,
		}),
		TraceCount: row.TraceCount,
	}
}

func sessionFromRow(row *platform.Session) store.Session {
	return store.Session{
		ID:         row.ID,
		ProjectID:  row.ProjectID,
		ExternalID: row.ExternalID,
		Name:       row.Name,
		UserID:     row.UserID,
		Metadata:   row.Metadata,
		CreatedAt:  row.CreatedAt,
		UpdatedAt:  row.UpdatedAt,
	}
}

// GetSessionWithTraceCount retrieves a session with its trace count within the supplied scope.
func (s *Store) GetSessionWithTraceCount(ctx context.Context, scope store.Scope, id uuid.UUID) (store.SessionWithCount, error) {
	row, err := s.q.GetSessionWithTraceCount(ctx, platform.GetSessionWithTraceCountParams{
		ID:              id,
		ProjectFilterID: projectFilter(scope),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.SessionWithCount{}, store.ErrNotFound
	}
	if err != nil {
		return store.SessionWithCount{}, err
	}
	return sessionWithCountFromRow(row), nil
}

// ListSessionsWithTraceCount returns paginated sessions with trace counts within the supplied scope.
func (s *Store) ListSessionsWithTraceCount(ctx context.Context, scope store.Scope, limit, offset int32) ([]store.SessionWithCount, error) {
	rows, err := s.q.ListSessionsWithTraceCount(ctx, platform.ListSessionsWithTraceCountParams{
		ProjectFilterID: projectFilter(scope),
		Limit:           limit,
		Offset:          offset,
	})
	if err != nil {
		return nil, err
	}

	result := make([]store.SessionWithCount, len(rows))
	for i := range rows {
		result[i] = sessionWithCountFromRow(rows[i])
	}
	return result, nil
}

// CountSessions returns the total number of sessions within the supplied scope.
func (s *Store) CountSessions(ctx context.Context, scope store.Scope) (int64, error) {
	return s.q.CountSessions(ctx, projectFilter(scope))
}

// UpsertSessionContext resolves a session by (project_id, external_id) and materializes
// the supplied context with first-non-empty-wins semantics: stored non-empty values are
// never replaced, missing fields are filled, and metadata merges additively. A context
// that changes nothing leaves the row, updated_at included, as it is.
func (t *Tx) UpsertSessionContext(
	ctx context.Context,
	projectID uuid.UUID,
	externalID string,
	params store.SessionContextParams,
) (store.Session, error) {
	encoded, err := params.MetadataJSON()
	if err != nil {
		return store.Session{}, fmt.Errorf("encode session metadata: %w", err)
	}

	session, err := t.q.GetSessionWithContext(ctx, platform.GetSessionWithContextParams{
		ProjectID:   projectID,
		ExternalID:  externalID,
		NewName:     params.Name,
		NewUserID:   params.UserID,
		NewMetadata: encoded,
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		return sessionOrErr(session, err)
	}
	return sessionOrErr(t.q.UpsertSessionContext(ctx, platform.UpsertSessionContextParams{
		ProjectID:  projectID,
		ExternalID: externalID,
		Name:       params.Name,
		UserID:     params.UserID,
		Metadata:   encoded,
	}))
}

// GetOrCreateSessionByExternalID returns the session with externalID in the project,
// and creates it when there is none, within a transaction.
func (t *Tx) GetOrCreateSessionByExternalID(ctx context.Context, projectID uuid.UUID, externalID string) (store.Session, error) {
	return sessionOrErr(t.q.GetOrCreateSessionByExternalID(ctx, platform.GetOrCreateSessionByExternalIDParams{
		ProjectID:  projectID,
		ExternalID: externalID,
	}))
}

// GetSession returns a session by its internal id within a transaction.
func (t *Tx) GetSession(ctx context.Context, id uuid.UUID) (store.Session, error) {
	return sessionOrErr(t.q.GetSession(ctx, id))
}

// UpdateSession sets the name and metadata of a session within a transaction.
func (t *Tx) UpdateSession(ctx context.Context, params *store.UpdateSessionParams) (store.Session, error) {
	return sessionOrErr(t.q.UpdateSession(ctx, platform.UpdateSessionParams{
		ID:       params.ID,
		Name:     params.Name,
		Metadata: params.Metadata,
	}))
}

// sessionOrErr converts a sessions row, and pgx.ErrNoRows to store.ErrNotFound. It
// takes the row by value so that a sqlc call's two results pass straight in.
//
//nolint:gocritic // hugeParam: see above.
func sessionOrErr(row platform.Session, err error) (store.Session, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Session{}, store.ErrNotFound
	}
	if err != nil {
		return store.Session{}, err
	}
	return sessionFromRow(&row), nil
}
