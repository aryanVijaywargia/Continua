package sqlite_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
)

// TestClaimBatch checks the two-query claim that replaces the Postgres xmax test: a
// claimed key returns no row, and GetBatchID reads the batch that holds it.
func TestClaimBatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	project := createProject(t, q, "p", t0)
	other := createProject(t, q, "o", t0)
	claim := func(p platformsqlite.Project) (platformsqlite.ClaimBatchParams, error) {
		params := platformsqlite.ClaimBatchParams{ID: newID(), ProjectID: p.ID, BatchKey: "k", CreatedAt: t0}
		id, err := q.ClaimBatch(ctx, params)
		if err == nil {
			assert.Equal(t, params.ID, id)
		}
		return params, err
	}

	first, err := claim(project)
	require.NoError(t, err)
	_, err = claim(project)
	require.ErrorIs(t, err, sql.ErrNoRows)
	holder, err := q.GetBatchID(ctx, platformsqlite.GetBatchIDParams{ProjectID: project.ID, BatchKey: "k"})
	require.NoError(t, err)
	assert.Equal(t, first.ID, holder)

	// The key is the project's own.
	_, err = claim(other)
	require.NoError(t, err)
	_, err = q.GetBatchID(ctx, platformsqlite.GetBatchIDParams{ProjectID: project.ID, BatchKey: "unclaimed"})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}
