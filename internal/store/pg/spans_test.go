package pg_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// Tx.UpsertSpan stores the columns that no store read returns, and a later record with
// the default level keeps the stored level. The test reads them through sqlc, so it
// runs on Postgres only; the SQLite query tests cover the same columns.
func TestUpsertSpan_StoresTheColumnsNoReadReturns(t *testing.T) {
	ctx := context.Background()
	s := pg.New(testutil.TestDB(t))
	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "trace-span-columns"}).ID
	start := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)

	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID:   projectID,
		TraceID:     trace,
		SpanID:      "span-1",
		Name:        "charge",
		Type:        "llm",
		Status:      "completed",
		Level:       "error",
		StartTime:   start,
		TotalTokens: testutil.Int64Ptr(30),
		Sequence:    testutil.Int32Ptr(3),
		Depth:       testutil.Int32Ptr(1),
	})
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace, SpanID: "span-1", Name: "charge",
		Type: "default", Status: "running", Level: "default", StartTime: start,
	})

	row, err := s.Queries().GetSpanByExternalID(ctx, platform.GetSpanByExternalIDParams{TraceID: trace, SpanID: "span-1"})
	require.NoError(t, err)
	assert.Equal(t, "error", row.Level)
	assert.Equal(t, testutil.Int64Ptr(30), row.TotalTokens)
	assert.Equal(t, testutil.Int32Ptr(3), row.Sequence)
	assert.Equal(t, testutil.Int32Ptr(1), row.Depth)
}
