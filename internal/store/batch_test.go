package store_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

// A batch_key names one committed batch per project: a second claim of the key gets the
// first batch, and the same key in another project is a separate batch.
func TestBatch_ClaimBatch(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	q := store.New(pool).Queries()
	projectID := testutil.CreateTestProject(t, ctx, q)
	otherProjectID := testutil.CreateTestProject(t, ctx, q)
	batchKey := "batch-" + uuid.NewString()[:8]
	claim := func(projectID uuid.UUID) platform.ClaimBatchRow {
		t.Helper()
		row, err := q.ClaimBatch(ctx, platform.ClaimBatchParams{ProjectID: projectID, BatchKey: batchKey})
		require.NoError(t, err)
		return row
	}

	first := claim(projectID)
	assert.True(t, first.Inserted)
	assert.NotEqual(t, uuid.Nil, first.ID)

	assert.Equal(t, platform.ClaimBatchRow{ID: first.ID, Inserted: false}, claim(projectID))

	other := claim(otherProjectID)
	assert.True(t, other.Inserted)
	assert.NotEqual(t, first.ID, other.ID)
}

// Of two concurrent claims of one key, exactly one inserts, and both get its batch.
func TestBatch_ClaimBatchConcurrentDuplicate(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	q := store.New(pool).Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	batchKey := "batch-race-" + uuid.NewString()[:8]

	const workers = 2
	results := make([]platform.ClaimBatchRow, workers)
	errs := make([]error, workers)

	var ready sync.WaitGroup
	ready.Add(workers)
	var done sync.WaitGroup
	done.Add(workers)
	start := make(chan struct{})

	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer done.Done()
			ready.Done()
			<-start
			results[idx], errs[idx] = q.ClaimBatch(ctx, platform.ClaimBatchParams{ProjectID: projectID, BatchKey: batchKey})
		}(i)
	}

	ready.Wait()
	close(start)
	done.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}

	assert.Equal(t, results[0].ID, results[1].ID)
	assert.NotEqual(t, uuid.Nil, results[0].ID)
	assert.NotEqual(t, results[0].Inserted, results[1].Inserted)
}

// =============================================================================
// Data Model Schema Tests
// =============================================================================
// Tests for add-ingestion-pipeline/specs/data-model/spec.md

func TestDataModel_TracesDualIDSystem(t *testing.T) {
	// Scenario: Dual ID system
	// GIVEN a trace is created via ingestion
	// WHEN the SDK provides trace_id: "my-trace-123"
	// THEN the trace has id (internal UUID) and trace_id (external TEXT)

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	externalID := "external-trace-id-123"

	trace, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   externalID,
		Name:      testutil.StrPtr("Dual ID Test"),
	})
	require.NoError(t, err)

	// Internal UUID
	assert.NotEqual(t, uuid.Nil, trace.ID)

	// External ID
	assert.Equal(t, externalID, trace.TraceID)

	// Lookup by external ID
	found, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   externalID,
	})
	require.NoError(t, err)
	assert.Equal(t, trace.ID, found.ID)
}

func TestDataModel_UniqueConstraintProjectTraceID(t *testing.T) {
	// UNIQUE(project_id, trace_id) constraint prevents duplicates

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "unique-constraint-test"

	// First insert
	trace1, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   traceID,
		Name:      testutil.StrPtr("First"),
	})
	require.NoError(t, err)

	// Second insert with same IDs - should update, not create new
	trace2, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   traceID,
		Name:      testutil.StrPtr("Updated"),
	})
	require.NoError(t, err)

	// Should be same internal ID (upsert, not duplicate)
	assert.Equal(t, trace1.ID, trace2.ID)
	assert.Equal(t, "Updated", *trace2.Name)
}

func TestDataModel_SpanParentSpanIDIsText(t *testing.T) {
	// parent_span_id is TEXT (not UUID FK)

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-parent-test"

	trace, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   traceID,
		Name:      testutil.StrPtr("Parent Test"),
	})
	require.NoError(t, err)

	// Parent span
	_, err = q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace.ID,
		SpanID:    "parent-span",
		Name:      "Parent",
	})
	require.NoError(t, err)

	// Child span with parent_span_id as TEXT
	parentID := "parent-span"
	child, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID:    projectID,
		TraceID:      trace.ID,
		SpanID:       "child-span",
		Name:         "Child",
		ParentSpanID: &parentID,
	})
	require.NoError(t, err)

	// parent_span_id should be the external TEXT ID
	require.NotNil(t, child.ParentSpanID)
	assert.Equal(t, "parent-span", *child.ParentSpanID)
}
