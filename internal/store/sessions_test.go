package store_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// A session written through Tx.UpsertSessionContext reads back field for field through
// every session read.
func TestSessionReadsAndWrites_ConvertEveryColumn(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)

	written := testutil.UpsertSession(t, s, projectID, "checkout-42", store.SessionContextParams{
		Name:     testutil.StrPtr("Checkout"),
		UserID:   testutil.StrPtr("user-7"),
		UserName: testutil.StrPtr("Ada"),
		Metadata: map[string]any{"plan": "pro"},
	})

	assert.NotEqual(t, uuid.Nil, written.ID)
	assert.Equal(t, projectID, written.ProjectID)
	assert.Equal(t, "checkout-42", written.ExternalID)
	assert.Equal(t, testutil.StrPtr("Checkout"), written.Name)
	assert.Equal(t, testutil.StrPtr("user-7"), written.UserID)
	assert.JSONEq(t, `{"plan":"pro","user_name":"Ada"}`, string(written.Metadata))
	assert.False(t, written.CreatedAt.IsZero())
	assert.False(t, written.UpdatedAt.IsZero())

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, SessionID: &written.ID, TraceID: "trace-in-session"})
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

	var byID store.Session
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) (err error) {
		byID, err = tx.GetSession(ctx, written.ID)
		return err
	}))
	assert.Equal(t, written, byID)
}
