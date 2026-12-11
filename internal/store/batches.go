package store

import (
	"context"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/platform"
)

// ClaimBatch claims batchKey for the project in the ingest transaction, or returns the
// batch that already holds it. Inserted is false for a duplicate. A rolled-back claim
// leaves the key free.
func (t *Tx) ClaimBatch(ctx context.Context, projectID uuid.UUID, batchKey string) (BatchClaim, error) {
	row, err := t.q.ClaimBatch(ctx, platform.ClaimBatchParams{
		ProjectID: projectID,
		BatchKey:  batchKey,
	})
	return BatchClaim(row), err
}
