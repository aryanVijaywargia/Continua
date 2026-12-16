package pg

import (
	"context"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// ClaimBatch implements store.Tx.
func (t *Tx) ClaimBatch(ctx context.Context, projectID uuid.UUID, batchKey, payloadHash string) (store.BatchClaim, error) {
	row, err := t.q.ClaimBatch(ctx, platform.ClaimBatchParams{
		ProjectID:   projectID,
		BatchKey:    batchKey,
		PayloadHash: &payloadHash,
	})
	return store.BatchClaim(row), err
}
