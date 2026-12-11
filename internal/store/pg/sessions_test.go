package pg_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// The session writes of the engine control plane, which only the Postgres store has,
// return the session field for field.
func TestEngineSessionWrites_ConvertEveryColumn(t *testing.T) {
	ctx := context.Background()
	s := pg.New(testutil.TestDB(t))
	projectID := testutil.CreateProject(t, s).ID
	written := testutil.UpsertSession(t, s, projectID, "checkout-42", store.SessionContextParams{
		Name:     testutil.StrPtr("Checkout"),
		UserID:   testutil.StrPtr("user-7"),
		Metadata: map[string]any{"plan": "pro"},
	})

	tx, err := s.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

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
