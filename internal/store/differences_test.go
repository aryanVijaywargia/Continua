package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// The two stores differ where the internal/store/sqlite package doc says. This test
// pins each difference that it can show cheaply, so a change to either store shows
// here (#452). The other differences, search relevance order and the order of sessions
// whose created_at ties, are documented only.
func TestStores_DocumentedDifferences(t *testing.T) {
	s := testutil.NewStore(t)
	_, onPostgres := s.(*pg.Store)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.FixedZone("IST", 5*3600+1800))
	end := start.Add(1500 * time.Millisecond)

	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID, TraceID: "trace-differences", Name: testutil.StrPtr("Émile Checkout Flow"), StartTime: &start,
	})
	spanRecord := store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "span-1", Name: "op",
		Type: "llm", Status: "completed", Level: "default", StartTime: start, EndTime: &end,
		Input: json.RawMessage(`{"b": 1,"a":2}`), TotalCost: testutil.Ptr(0.0000004),
	}
	testutil.UpsertSpan(t, s, &spanRecord)
	spans, err := s.ListSpanSummariesByTrace(ctx, scope, trace.ID)
	require.NoError(t, err)
	require.Len(t, spans, 1)
	span := spans[0]

	t.Run("ids", func(t *testing.T) {
		// SQLite ids are UUIDv7, so rows that tie on a sort key keep their insert order.
		assert.Equal(t, byStore(onPostgres, uuid.Version(4), uuid.Version(7)), trace.ID.Version())
	})

	t.Run("times read back in UTC", func(t *testing.T) {
		read, err := s.GetTrace(ctx, scope, trace.ID)
		require.NoError(t, err)
		require.NotNil(t, read.StartTime)
		assert.True(t, read.StartTime.Equal(start))
		assert.Equal(t, byStore(onPostgres, time.Local, time.UTC), read.StartTime.Location())
	})

	t.Run("search matches words on both and stems on Postgres only", func(t *testing.T) {
		for query, sqliteTotal := range map[string]int64{"émile": 1, "flow checkout": 1, "flow checkouts": 0} {
			result, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: scope, Query: query, Limit: 10})
			require.NoError(t, err)
			assert.Equal(t, byStore(onPostgres, 1, sqliteTotal), result.Total, query)
		}
	})

	t.Run("span search matches a substring of a name on Postgres only", func(t *testing.T) {
		matches, err := s.SearchSpans(ctx, store.SpanSearch{Scope: scope, Query: "o", Limit: 10})
		require.NoError(t, err)
		assert.Len(t, matches, byStore(onPostgres, 1, 0))
	})

	t.Run("JSON reads back as Postgres jsonb reformats it", func(t *testing.T) {
		payload, err := s.GetSpanPayload(ctx, scope, trace.ID, span.ID)
		require.NoError(t, err)
		assert.Equal(t, byStore(onPostgres, `{"a": 2, "b": 1}`, `{"b": 1,"a":2}`), string(payload.Input))
	})

	t.Run("span cost is unrounded on SQLite (#373)", func(t *testing.T) {
		assert.Equal(t, byStore(onPostgres, 0, 0.0000004), *span.TotalCost)
	})

	t.Run("one record gets a duration on SQLite only (#552)", func(t *testing.T) {
		assert.Equal(t, byStore(onPostgres, nil, testutil.Int64Ptr(1500)), span.DurationMs)
	})

	t.Run("metadata after a first record without any is kept on SQLite only (#552)", func(t *testing.T) {
		spanRecord.Metadata = json.RawMessage(`{"a":1}`)
		testutil.UpsertSpan(t, s, &spanRecord)
		payload, err := s.GetSpanPayload(ctx, scope, trace.ID, span.ID)
		require.NoError(t, err)
		if onPostgres {
			assert.Nil(t, payload.Metadata)
		} else {
			assert.JSONEq(t, `{"a":1}`, string(payload.Metadata))
		}
	})
}

// byStore returns postgres on the Postgres store and sqlite on the SQLite store.
func byStore[T any](onPostgres bool, postgres, sqlite T) T {
	if onPostgres {
		return postgres
	}
	return sqlite
}
