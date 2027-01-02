package store_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

func claimBatch(t *testing.T, s store.Store, projectID uuid.UUID, batchKey, payloadHash string) (store.BatchClaim, error) {
	t.Helper()
	ctx := context.Background()
	var claim store.BatchClaim
	err := s.WithTx(ctx, func(tx store.Tx) (err error) {
		claim, err = tx.ClaimBatch(ctx, projectID, batchKey, payloadHash)
		return err
	})
	return claim, err
}

// A batch_key names one committed batch per project: a second claim of the key gets the
// first batch and its payload hash, and the same key in another project is a separate
// batch.
func TestBatch_ClaimBatch(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	otherProjectID := testutil.CreateProject(t, s).ID
	claim := func(projectID uuid.UUID, payloadHash string) store.BatchClaim {
		t.Helper()
		claim, err := claimBatch(t, s, projectID, "batch-1", payloadHash)
		require.NoError(t, err)
		return claim
	}

	first := claim(projectID, "hash-1")
	assert.True(t, first.Inserted)
	assert.NotEqual(t, uuid.Nil, first.ID)
	assert.Equal(t, testutil.StrPtr("hash-1"), first.PayloadHash)

	assert.Equal(t, store.BatchClaim{ID: first.ID, PayloadHash: testutil.StrPtr("hash-1")}, claim(projectID, "hash-2"))

	other := claim(otherProjectID, "hash-2")
	assert.True(t, other.Inserted)
	assert.NotEqual(t, first.ID, other.ID)
	assert.Equal(t, testutil.StrPtr("hash-2"), other.PayloadHash)
}

// Of two concurrent claims of one key, exactly one inserts, and both get its batch.
func TestBatch_ClaimBatchConcurrentDuplicate(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID

	const workers = 2
	results := make([]store.BatchClaim, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var done sync.WaitGroup
	for i := range workers {
		done.Go(func() {
			<-start
			results[i], errs[i] = claimBatch(t, s, projectID, "batch-race", "hash")
		})
	}
	close(start)
	done.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, results[0].ID, results[1].ID)
	assert.NotEqual(t, uuid.Nil, results[0].ID)
	assert.NotEqual(t, results[0].Inserted, results[1].Inserted)
}

// A trace has an internal id and the external trace_id, which is unique per project: a
// second record of the trace merges into it. A new name replaces the stored one, a
// missing field keeps the stored value, and an error status is never downgraded.
func TestUpsertTrace_MergesRecordsOfOneExternalID(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID

	first := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID, TraceID: "trace-001",
		Name: testutil.StrPtr("Old Name"), UserID: testutil.StrPtr("user-123"), Status: "error",
	})
	assert.NotEqual(t, uuid.Nil, first.ID)
	assert.Equal(t, "trace-001", first.TraceID)

	merged := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID, TraceID: "trace-001", Name: testutil.StrPtr("New Name"), Status: "completed",
	})
	assert.Equal(t, first.ID, merged.ID, "a second record updates the trace")
	assert.Equal(t, testutil.StrPtr("New Name"), merged.Name)
	assert.Equal(t, testutil.StrPtr("user-123"), merged.UserID, "a missing user_id keeps the stored one")
	assert.Equal(t, "error", merged.Status, "an error status is never downgraded")
	assert.Equal(t, first.ID, testutil.TraceByExternalID(t, s, projectID, "trace-001").ID)

	otherProjectID := testutil.CreateProject(t, s).ID
	other := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: otherProjectID, TraceID: "trace-001"})
	assert.NotEqual(t, first.ID, other.ID, "the same external id in another project is another trace")
}
