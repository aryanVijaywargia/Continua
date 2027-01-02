package sqlite_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// eventParams is an event of type eventType on the span spanID, ingested at now.
func eventParams(projectID, traceID uuid.UUID, spanID, eventType string, now int64) platformsqlite.InsertSpanEventParams {
	return platformsqlite.InsertSpanEventParams{
		ID: newID(), ProjectID: projectID, TraceID: traceID, SpanID: spanID, EventType: eventType, Level: "info", Now: now,
	}
}

func insertEvent(t *testing.T, q *platformsqlite.Queries, params platformsqlite.InsertSpanEventParams) {
	t.Helper()
	id, err := q.InsertSpanEvent(context.Background(), params)
	require.NoError(t, err)
	require.Equal(t, params.ID, id)
}

func TestInsertSpanEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID, trace := newTrace(t, q)
	otherID := createProject(t, q, "o", t0).ID
	otherTrace := upsertTrace(t, q, traceParams(otherID, "t", t0))

	keyed := eventParams(projectID, trace.ID, "s", "log", t0)
	keyed.IdempotencyKey = testutil.Ptr("k")
	insertEvent(t, q, keyed)
	again := eventParams(projectID, trace.ID, "s", "log", t0+1)
	again.IdempotencyKey = keyed.IdempotencyKey
	_, err := q.InsertSpanEvent(ctx, again)
	assert.ErrorIs(t, err, sql.ErrNoRows, "a taken key returns no row")

	elsewhere := eventParams(otherID, otherTrace.ID, "s", "log", t0)
	elsewhere.IdempotencyKey = keyed.IdempotencyKey
	insertEvent(t, q, elsewhere)
	// Events with no key are never deduplicated.
	insertEvent(t, q, eventParams(projectID, trace.ID, "s", "log", t0))
	insertEvent(t, q, eventParams(projectID, trace.ID, "s", "log", t0))

	events, err := q.ListSpanEventsByTrace(ctx, platformsqlite.ListSpanEventsByTraceParams{TraceID: trace.ID, ProjectID: projectID})
	require.NoError(t, err)
	require.Len(t, events, 3)
	assert.Contains(t, events, platformsqlite.SpanEvent{
		ID: keyed.ID, ProjectID: projectID, TraceID: trace.ID, SpanID: "s", EventType: "log", Level: "info",
		ServerIngestedAt: t0, IdempotencyKey: keyed.IdempotencyKey, CreatedAt: t0,
	})
}

func TestListSpanEventsByTrace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID, trace := newTrace(t, q)
	otherID := createProject(t, q, "o", t0).ID

	// The order is the event time, or the ingest time without one, then sequence with
	// NULL last.
	write := func(eventTs *int64, ingestedAt int64, sequence *int64) uuid.UUID {
		params := eventParams(projectID, trace.ID, "s", "log", ingestedAt)
		params.EventTs, params.Sequence = eventTs, sequence
		insertEvent(t, q, params)
		return params.ID
	}
	last := write(testutil.Ptr(t0+3), t0, nil)
	noSequence := write(nil, t0+2, nil)
	second := write(testutil.Ptr(t0+2), t0+9, testutil.Ptr(int64(1)))
	first := write(testutil.Ptr(t0+1), t0+9, nil)

	events, err := q.ListSpanEventsByTrace(ctx, platformsqlite.ListSpanEventsByTraceParams{TraceID: trace.ID, ProjectID: projectID})
	require.NoError(t, err)
	ids := make([]uuid.UUID, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	assert.Equal(t, []uuid.UUID{first, second, noSequence, last}, ids)

	none, err := q.ListSpanEventsByTrace(ctx, platformsqlite.ListSpanEventsByTraceParams{TraceID: trace.ID, ProjectID: otherID})
	require.NoError(t, err)
	assert.Empty(t, none)
}
