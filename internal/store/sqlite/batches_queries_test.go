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
// claimed key returns no row, and GetBatch reads the batch that holds it and its
// payload hash.
func TestClaimBatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	project := createProject(t, q, "p", t0)
	other := createProject(t, q, "o", t0)
	claim := func(p platformsqlite.Project, payloadHash string) (platformsqlite.ClaimBatchParams, error) {
		params := platformsqlite.ClaimBatchParams{ID: newID(), ProjectID: p.ID, BatchKey: "k", PayloadHash: &payloadHash, CreatedAt: t0}
		id, err := q.ClaimBatch(ctx, params)
		if err == nil {
			assert.Equal(t, params.ID, id)
		}
		return params, err
	}

	first, err := claim(project, "h1")
	require.NoError(t, err)
	_, err = claim(project, "h2")
	require.ErrorIs(t, err, sql.ErrNoRows)
	holder, err := q.GetBatch(ctx, platformsqlite.GetBatchParams{ProjectID: project.ID, BatchKey: "k"})
	require.NoError(t, err)
	assert.Equal(t, platformsqlite.GetBatchRow{ID: first.ID, PayloadHash: first.PayloadHash}, holder)

	// The key is the project's own.
	_, err = claim(other, "h2")
	require.NoError(t, err)
	_, err = q.GetBatch(ctx, platformsqlite.GetBatchParams{ProjectID: project.ID, BatchKey: "unclaimed"})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}
