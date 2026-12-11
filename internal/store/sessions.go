package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/continua-ai/continua/db/gen/go/platform"
)

// sessionWithCountRow is a session read row with its trace count. The row types have
// identical fields, so the generic function converts each to the first.
type sessionWithCountRow interface {
	platform.GetSessionWithTraceCountRow | platform.ListSessionsWithTraceCountRow
}

func sessionWithCountFromRow[R sessionWithCountRow](r R) SessionWithCount {
	row := platform.GetSessionWithTraceCountRow(r)
	return SessionWithCount{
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

func sessionFromRow(row *platform.Session) Session {
	return Session{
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
func (s *Store) GetSessionWithTraceCount(ctx context.Context, scope Scope, id uuid.UUID) (SessionWithCount, error) {
	row, err := s.q.GetSessionWithTraceCount(ctx, platform.GetSessionWithTraceCountParams{
		ID:              id,
		ProjectFilterID: scope.nullableProjectFilter(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionWithCount{}, ErrNotFound
	}
	if err != nil {
		return SessionWithCount{}, err
	}
	return sessionWithCountFromRow(row), nil
}

// ListSessionsWithTraceCount returns paginated sessions with trace counts within the supplied scope.
func (s *Store) ListSessionsWithTraceCount(ctx context.Context, scope Scope, limit, offset int32) ([]SessionWithCount, error) {
	rows, err := s.q.ListSessionsWithTraceCount(ctx, platform.ListSessionsWithTraceCountParams{
		ProjectFilterID: scope.nullableProjectFilter(),
		Limit:           limit,
		Offset:          offset,
	})
	if err != nil {
		return nil, err
	}

	result := make([]SessionWithCount, len(rows))
	for i := range rows {
		result[i] = sessionWithCountFromRow(rows[i])
	}
	return result, nil
}

// CountSessions returns the total number of sessions within the supplied scope.
func (s *Store) CountSessions(ctx context.Context, scope Scope) (int64, error) {
	return s.q.CountSessions(ctx, scope.nullableProjectFilter())
}

// SessionContextParams carries the session fields an ingestion adapter resolved for a
// trace. Empty values must be passed as nil: they mean "the producer did not emit this".
type SessionContextParams struct {
	Name     *string
	UserID   *string
	UserName *string
	Metadata map[string]any
}

// sessionUserNameKey is where a session's display user name lives inside sessions.metadata.
const sessionUserNameKey = "user_name"

// UpsertSessionContext resolves a session by (project_id, external_id) and materializes
// the supplied context with first-non-empty-wins semantics: stored non-empty values are
// never replaced, missing fields are filled, and metadata merges additively.
func (t *Tx) UpsertSessionContext(
	ctx context.Context,
	projectID uuid.UUID,
	externalID string,
	params SessionContextParams,
) (Session, error) {
	metadata := maps.Clone(params.Metadata)
	if metadata == nil {
		metadata = map[string]any{}
	}
	if params.UserName != nil {
		metadata[sessionUserNameKey] = *params.UserName
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return Session{}, fmt.Errorf("encode session metadata: %w", err)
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
func (t *Tx) GetOrCreateSessionByExternalID(ctx context.Context, projectID uuid.UUID, externalID string) (Session, error) {
	return sessionOrErr(t.q.GetOrCreateSessionByExternalID(ctx, platform.GetOrCreateSessionByExternalIDParams{
		ProjectID:  projectID,
		ExternalID: externalID,
	}))
}

// GetSession returns a session by its internal id within a transaction.
func (t *Tx) GetSession(ctx context.Context, id uuid.UUID) (Session, error) {
	return sessionOrErr(t.q.GetSession(ctx, id))
}

// UpdateSession sets the name and metadata of a session within a transaction.
func (t *Tx) UpdateSession(ctx context.Context, params *UpdateSessionParams) (Session, error) {
	return sessionOrErr(t.q.UpdateSession(ctx, platform.UpdateSessionParams{
		ID:       params.ID,
		Name:     params.Name,
		Metadata: params.Metadata,
	}))
}

// sessionOrErr converts a sessions row. It takes the row by value so that a sqlc call's
// two results pass straight in.
//
//nolint:gocritic // hugeParam: see above.
func sessionOrErr(row platform.Session, err error) (Session, error) {
	if err != nil {
		return Session{}, err
	}
	return sessionFromRow(&row), nil
}
