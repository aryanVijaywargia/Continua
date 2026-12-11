package sqlite_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/testutil"
)

// sessionTrace writes a trace of the session with the given status, start and end,
// received at now.
func sessionTrace(
	t *testing.T, q *platformsqlite.Queries, projectID, sessionID uuid.UUID,
	traceID, status string, startTime, endTime *int64, now int64,
) platformsqlite.Trace {
	t.Helper()
	params := traceParams(projectID, traceID, now)
	params.SessionID, params.Status, params.StartTime, params.EndTime = &sessionID, status, startTime, endTime
	return upsertTrace(t, q, params)
}

func TestGetSessionNarrativeSummary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, db := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	otherID := createProject(t, q, "o", t0).ID
	session := createSession(t, q, projectID, "s", t0)
	at := testutil.Ptr[int64]
	summary := func() platformsqlite.GetSessionNarrativeSummaryRow {
		row, err := q.GetSessionNarrativeSummary(ctx, platformsqlite.GetSessionNarrativeSummaryParams{ID: session.ID, ProjectID: projectID})
		require.NoError(t, err)
		return row
	}

	// A session with no trace has one row of zeros, and Go's zero time for its times.
	assert.Equal(t, platformsqlite.GetSessionNarrativeSummaryRow{
		SessionID: session.ID, StartedAt: zeroTime, LastActivityAt: zeroTime,
	}, summary())
	assert.True(t, time.UnixMicro(zeroTime).UTC().IsZero())

	// started_at is the earliest COALESCE(start_time, server_received_at), and
	// last_activity_at the latest of server_received_at and end_time. The status
	// buckets ignore case.
	traces := []platformsqlite.Trace{
		sessionTrace(t, q, projectID, session.ID, "a", "completed", at(t0+10), at(t0+50), t0),
		sessionTrace(t, q, projectID, session.ID, "b", "OK", nil, nil, t0+5),
		sessionTrace(t, q, projectID, session.ID, "c", "failed", at(t0+30), nil, t0+100),
		sessionTrace(t, q, projectID, session.ID, "d", "Cancelled", at(t0+40), nil, t0),
		sessionTrace(t, q, projectID, session.ID, "e", "running", at(t0+40), nil, t0),
		sessionTrace(t, q, projectID, session.ID, "f", "pending", at(t0+40), nil, t0),
	}
	other := createSession(t, q, projectID, "other", t0)
	sessionTrace(t, q, projectID, other.ID, "elsewhere", "failed", at(t0-1000), at(t0+9000), t0+9000)
	for i, cost := range []float64{0.1, 0.2} {
		_, err := db.ExecContext(ctx, "UPDATE traces SET total_tokens_in = ?, total_tokens_out = ?, total_cost = ? WHERE id = ?",
			i+1, 10*(i+1), cost, traces[i].ID)
		require.NoError(t, err)
	}

	assert.Equal(t, platformsqlite.GetSessionNarrativeSummaryRow{
		SessionID: session.ID, TotalTraceCount: 6, RunningTraceCount: 2, CompletedTraceCount: 2, FailedTraceCount: 2,
		TotalTokensIn: 3, TotalTokensOut: 30, TotalCostUsd: 0.3, StartedAt: t0 + 5, LastActivityAt: t0 + 100,
	}, summary())

	_, err := q.GetSessionNarrativeSummary(ctx, platformsqlite.GetSessionNarrativeSummaryParams{ID: session.ID, ProjectID: otherID})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestListSessionNarrativeTraces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	session := createSession(t, q, projectID, "s", t0)
	other := createSession(t, q, projectID, "other", t0)
	at := testutil.Ptr[int64]

	// The order is COALESCE(start_time, server_received_at), oldest first.
	noStart := sessionTrace(t, q, projectID, session.ID, "no-start", "running", nil, nil, t0+10)
	ended := sessionTrace(t, q, projectID, session.ID, "ended", "completed", at(t0+20), at(t0+1520), t0)
	sessionTrace(t, q, projectID, session.ID, "late", "running", at(t0+30), nil, t0)
	sessionTrace(t, q, projectID, other.ID, "elsewhere", "running", at(t0), nil, t0)

	// The latest activity counts the span times and the event times of the trace; an
	// event with no time counts its ingest time.
	span := spanParams(projectID, ended.ID, "s", t0)
	span.StartTime, span.EndTime = t0+40, at(t0+5000)
	upsertSpan(t, q, span)
	insertEvent(t, q, eventParams(projectID, noStart.ID, "s", "log", t0+7000))

	rows, err := q.ListSessionNarrativeTraces(ctx, platformsqlite.ListSessionNarrativeTracesParams{
		SessionID: &session.ID, ProjectID: projectID, Limit: 2,
	})
	require.NoError(t, err)
	row := func(tr platformsqlite.Trace, startedAt, latestActivityAt, durationMs int64) platformsqlite.ListSessionNarrativeTracesRow {
		return platformsqlite.ListSessionNarrativeTracesRow{
			ID: tr.ID, TraceID: tr.TraceID, Status: tr.Status, StartedAt: startedAt, EndedAt: tr.EndTime,
			TotalCostUsd: testutil.Ptr(0.0), ErrorCount: testutil.Ptr(int64(0)),
			LatestActivityAt: latestActivityAt, DurationMs: durationMs,
		}
	}
	assert.Equal(t, []platformsqlite.ListSessionNarrativeTracesRow{
		// No end time gives a duration of -1.
		row(noStart, t0+10, t0+7000, -1),
		// 1.5 ms rounds half away from zero, as the Postgres bigint cast does.
		row(ended, t0+20, t0+5000, 2),
	}, rows)
}

func TestListSessionNarrativeSemanticEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID, trace := newTrace(t, q)
	second := upsertTrace(t, q, traceParams(projectID, "second", t0))
	notListed := upsertTrace(t, q, traceParams(projectID, "not-listed", t0))
	span := spanParams(projectID, trace.ID, "s", t0)
	span.Name = "step"
	upsertSpan(t, q, span)

	// The order is the event time, or the ingest time without one, then sequence with
	// NULL last. Only decision, effect and wait events are listed.
	write := func(traceID uuid.UUID, spanID, eventType string, eventTs *int64, ingestedAt int64, sequence *int64) platformsqlite.SpanEvent {
		params := eventParams(projectID, traceID, spanID, eventType, ingestedAt)
		params.EventTs, params.Sequence = eventTs, sequence
		insertEvent(t, q, params)
		return platformsqlite.SpanEvent{
			ID: params.ID, ProjectID: projectID, TraceID: traceID, SpanID: spanID, EventType: eventType, Level: "info",
			EventTs: eventTs, Sequence: sequence, ServerIngestedAt: ingestedAt, CreatedAt: ingestedAt,
		}
	}
	noSequence := write(trace.ID, "s", "wait", nil, t0+3, nil)
	sequenced := write(trace.ID, "s", "wait", testutil.Ptr(t0+3), t0, testutil.Ptr(int64(1)))
	decision := write(trace.ID, "s", "decision", testutil.Ptr(t0+2), t0, nil)
	noSpan := write(second.ID, "missing", "effect", testutil.Ptr(t0+1), t0, nil)
	write(trace.ID, "s", "log", testutil.Ptr(t0), t0, nil)
	write(notListed.ID, "s", "decision", testutil.Ptr(t0), t0, nil)

	rows, err := q.ListSessionNarrativeSemanticEvents(ctx, []uuid.UUID{trace.ID, second.ID})
	require.NoError(t, err)
	step := testutil.Ptr("step")
	assert.Equal(t, []platformsqlite.ListSessionNarrativeSemanticEventsRow{
		{SpanEvent: noSpan}, // the LEFT JOIN finds no span: no span name
		{SpanEvent: decision, SpanName: step},
		{SpanEvent: sequenced, SpanName: step},
		{SpanEvent: noSequence, SpanName: step},
	}, rows)

	rows, err = q.ListSessionNarrativeSemanticEvents(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, rows)
}
