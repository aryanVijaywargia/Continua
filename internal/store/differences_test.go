package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// This test pins what the internal/store/sqlite package doc says of the values that a
// caller reads back.
func TestStores_DocumentedValues(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.FixedZone("IST", 5*3600+1800))
	end := start.Add(1500 * time.Millisecond)

	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID, TraceID: "trace-differences", Name: testutil.StrPtr("Émile Checkout Flow"), StartTime: &start,
	})
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "span-1", Name: "op",
		Type: "llm", Status: "completed", Level: "default", StartTime: start, EndTime: &end,
		Input: json.RawMessage(`{"b": 1,"a":2}`),
	})
	spans, err := s.ListSpanSummariesByTrace(ctx, scope, trace.ID)
	require.NoError(t, err)
	require.Len(t, spans, 1)
	span := spans[0]

	t.Run("ids", func(t *testing.T) {
		// The ids are UUIDv7, so rows that tie on a sort key keep their insert order.
		assert.Equal(t, uuid.Version(7), trace.ID.Version())
	})

	t.Run("times read back in UTC", func(t *testing.T) {
		read, err := s.GetTrace(ctx, scope, trace.ID)
		require.NoError(t, err)
		require.NotNil(t, read.StartTime)
		assert.True(t, read.StartTime.Equal(start))
		assert.Equal(t, time.UTC, read.StartTime.Location())
	})

	t.Run("search matches words and does not stem", func(t *testing.T) {
		for query, total := range map[string]int64{"émile": 1, "flow checkout": 1, "flow checkouts": 0} {
			result, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: scope, Query: query, Limit: 10})
			require.NoError(t, err)
			assert.Equal(t, total, result.Total, query)
		}
	})

	t.Run("JSON reads back as it was written", func(t *testing.T) {
		payload, err := s.GetSpanPayload(ctx, scope, trace.ID, span.ID)
		require.NoError(t, err)
		assert.Equal(t, `{"b": 1,"a":2}`, string(payload.Input))
	})
}
