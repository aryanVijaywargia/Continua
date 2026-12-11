package pg_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// A session written through Tx.UpsertSessionContext reads back field for field through
// every session read and write that returns it.
func TestSessionReadsAndWrites_ConvertEveryColumn(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	q := s.Queries()
	projectID := testutil.CreateTestProject(t, ctx, q)
	scope := store.BoundScope(projectID)

	tx, err := s.Begin(ctx)
	require.NoError(t, err)
	written, err := tx.UpsertSessionContext(ctx, projectID, "checkout-42", store.SessionContextParams{
		Name:     testutil.StrPtr("Checkout"),
		UserID:   testutil.StrPtr("user-7"),
		UserName: testutil.StrPtr("Ada"),
		Metadata: map[string]any{"plan": "pro"},
	})
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))

	assert.NotEqual(t, uuid.Nil, written.ID)
	assert.Equal(t, projectID, written.ProjectID)
	assert.Equal(t, "checkout-42", written.ExternalID)
	assert.Equal(t, testutil.StrPtr("Checkout"), written.Name)
	assert.Equal(t, testutil.StrPtr("user-7"), written.UserID)
	assert.JSONEq(t, `{"plan":"pro","user_name":"Ada"}`, string(written.Metadata))
	assert.False(t, written.CreatedAt.IsZero())
	assert.False(t, written.UpdatedAt.IsZero())

	_, err = q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: pgtype.UUID{Bytes: written.ID, Valid: true},
		TraceID:   "trace-in-session",
	})
	require.NoError(t, err)
	want := store.SessionWithCount{Session: written, TraceCount: 1}

	got, err := s.GetSessionWithTraceCount(ctx, scope, written.ID)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	list, err := s.ListSessionsWithTraceCount(ctx, scope, 10, 0)
	require.NoError(t, err)
	assert.Equal(t, []store.SessionWithCount{want}, list)

	filtered, err := s.ListSessionsFiltered(ctx, store.SessionFilter{Scope: scope, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []store.SessionWithCount{want}, filtered.Sessions)

	tx, err = s.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	byID, err := tx.GetSession(ctx, written.ID)
	require.NoError(t, err)
	assert.Equal(t, written, byID)

	// GetOrCreateSessionByExternalID refreshes updated_at, so the test compares the rest.
	existing, err := tx.GetOrCreateSessionByExternalID(ctx, projectID, "checkout-42")
	require.NoError(t, err)
	existing.UpdatedAt = written.UpdatedAt
	assert.Equal(t, written, existing)

	updated, err := tx.UpdateSession(ctx, &store.UpdateSessionParams{
		ID:       written.ID,
		Name:     testutil.StrPtr("Renamed"),
		Metadata: []byte(`{"plan":"team"}`),
	})
	require.NoError(t, err)
	assert.Equal(t, written.ID, updated.ID)
	assert.Equal(t, testutil.StrPtr("Renamed"), updated.Name)
	assert.Equal(t, testutil.StrPtr("user-7"), updated.UserID)
	assert.JSONEq(t, `{"plan":"team"}`, string(updated.Metadata))
}
