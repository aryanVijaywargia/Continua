package store_test

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

// Ingest caps one span's token count at 1e12, but a trace has no span limit, so its
// token totals could pass the bigint maximum. Postgres then failed every later rollup
// of the trace, and SQLite stored a REAL that no trace read could scan (#382). The
// totals now stop at the maximum.
func TestRollupTrace_TokenTotalsStopAtTheBigintMaximum(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	traceID := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "huge-tokens"}).ID
	for _, spanID := range []string{"a", "b"} {
		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: projectID, TraceID: traceID, SpanID: spanID, Name: spanID,
			Type: "llm", Status: "completed", Level: "default", StartTime: spanT1,
			PromptTokens: testutil.Ptr[int64](1 << 62), CompletionTokens: testutil.Ptr[int64](math.MaxInt64 - 1),
		})
	}

	trace := testutil.TraceByExternalID(t, s, projectID, "huge-tokens")
	assert.Equal(t, int64(math.MaxInt64), trace.TotalTokensIn)
	assert.Equal(t, int64(math.MaxInt64), trace.TotalTokensOut)
}

// A trace record can set end_time in one batch and a later start_time in another, which
// no one record's check sees. The trace used to get a negative duration_ms (#382); now
// it has none.
func TestRollupTrace_TraceThatEndsBeforeItStartsHasNoDuration(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	end := spanT1
	start := spanT1.Add(10 * time.Second)
	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "backwards", EndTime: &end})
	traceID := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "backwards", StartTime: &start}).ID
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: traceID, SpanID: "a", Name: "a",
		Type: "default", Status: "completed", Level: "default", StartTime: start,
	})

	trace := testutil.TraceByExternalID(t, s, projectID, "backwards")
	require.NotNil(t, trace.StartTime)
	require.NotNil(t, trace.EndTime)
	assert.Nil(t, trace.DurationMs)
}
