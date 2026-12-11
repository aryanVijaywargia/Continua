package sqlite_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestGetCompareValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, db := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	otherID := createProject(t, q, "o", t0).ID
	session := createSession(t, q, projectID, "s", t0)
	other := createSession(t, q, projectID, "other", t0)

	// The baseline has no start time and no stored duration: the duration comes from
	// server_received_at to end_time, 2.5 ms rounded half away from zero. Its
	// error_count is NULL. The candidate has a stored duration and an engine run.
	baseline := sessionTrace(t, q, projectID, session.ID, "baseline", "completed", nil, testutil.Ptr(t0+2500), t0)
	candidate := sessionTrace(t, q, projectID, session.ID, "candidate", "failed", testutil.Ptr(t0), testutil.Ptr(t0+9000), t0)
	elsewhere := sessionTrace(t, q, projectID, other.ID, "elsewhere", "completed", nil, nil, t0)
	runID := newID()
	_, err := db.ExecContext(ctx, "UPDATE traces SET error_count = NULL WHERE id = ?", baseline.ID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "UPDATE traces SET duration_ms = 7, error_count = 2, engine_run_id = ?, engine_definition_name = 'wf' WHERE id = ?",
		runID, candidate.ID)
	require.NoError(t, err)

	row, err := q.GetCompareValidation(ctx, platformsqlite.GetCompareValidationParams{
		SessionID: session.ID, ProjectID: projectID, BaselineID: baseline.ID, CandidateID: candidate.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, platformsqlite.GetCompareValidationRow{
		SessionID: session.ID, SessionExternalID: "s",
		BaselineID: baseline.ID, BaselineTraceID: "baseline", BaselineStatus: "completed",
		BaselineStartedAt: t0, BaselineEndedAt: baseline.EndTime, BaselineDurationMs: testutil.Ptr(int64(3)),
		BaselineTotalCostUsd: testutil.Ptr(0.0),
		CandidateID:          candidate.ID, CandidateTraceID: "candidate", CandidateStatus: "failed",
		CandidateStartedAt: t0, CandidateEndedAt: candidate.EndTime, CandidateDurationMs: testutil.Ptr(int64(7)),
		CandidateErrorCount: 2, CandidateTotalCostUsd: testutil.Ptr(0.0), CandidateEngineRunID: &runID,
		CandidateEngineDefinitionName: testutil.Ptr("wf"),
	}, row)

	for name, params := range map[string]platformsqlite.GetCompareValidationParams{
		"a trace of another session": {SessionID: session.ID, ProjectID: projectID, BaselineID: baseline.ID, CandidateID: elsewhere.ID},
		"another project's scope":    {SessionID: session.ID, ProjectID: otherID, BaselineID: baseline.ID, CandidateID: candidate.ID},
	} {
		_, err := q.GetCompareValidation(ctx, params)
		assert.ErrorIs(t, err, sql.ErrNoRows, name)
	}
}

func TestCompareSpansAndEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID, a := newTrace(t, q)
	b := upsertTrace(t, q, traceParams(projectID, "b", t0))
	notListed := upsertTrace(t, q, traceParams(projectID, "not-listed", t0))
	traceIDs := []uuid.UUID{a.ID, b.ID}

	// The span order is the start time, then sequence with NULL last, then id. ids
	// grow with each span (uuid.NewV7 is monotonic within a process).
	writeSpan := func(traceID uuid.UUID, spanID, name string, startTime int64, sequence *int64) uuid.UUID {
		params := spanParams(projectID, traceID, spanID, t0)
		params.Name, params.StartTime, params.Sequence = name, startTime, sequence
		return upsertSpan(t, q, params).ID
	}
	late := writeSpan(a.ID, "late", "late", t0+5, nil)
	tieFirst := writeSpan(a.ID, "tie-1", "step", t0+1, nil)
	tieSecond := writeSpan(b.ID, "tie-2", "tie", t0+1, nil)
	sequenced := writeSpan(a.ID, "sequenced", "sequenced", t0+1, testutil.Ptr(int64(1)))
	writeSpan(notListed.ID, "s", "n", t0, nil)

	writeEvent := func(traceID uuid.UUID, spanID, eventType string, eventTs int64, sequence *int64) uuid.UUID {
		params := eventParams(projectID, traceID, spanID, eventType, t0)
		params.EventTs, params.Sequence = &eventTs, sequence
		insertEvent(t, q, params)
		return params.ID
	}
	effect := writeEvent(a.ID, "missing", "effect", t0+2, nil)
	decision := writeEvent(a.ID, "tie-1", "decision", t0+1, nil)
	tiedWait := writeEvent(b.ID, "tie-2", "wait", t0+2, nil)
	sequencedWait := writeEvent(b.ID, "tie-2", "wait", t0+2, testutil.Ptr(int64(1)))
	writeEvent(a.ID, "tie-1", "log", t0, nil)
	writeEvent(notListed.ID, "s", "wait", t0, nil)

	spanCounts, err := q.GetCompareSpanCounts(ctx, traceIDs)
	require.NoError(t, err)
	assert.ElementsMatch(t, []platformsqlite.GetCompareSpanCountsRow{{TraceID: a.ID, SpanCount: 3}, {TraceID: b.ID, SpanCount: 1}}, spanCounts)
	semanticCounts, err := q.GetCompareSemanticCounts(ctx, traceIDs)
	require.NoError(t, err)
	assert.ElementsMatch(t, []platformsqlite.GetCompareSemanticCountsRow{
		{TraceID: a.ID, SemanticCount: 2}, {TraceID: b.ID, SemanticCount: 2},
	}, semanticCounts)

	spans, err := q.ListCompareSpans(ctx, traceIDs)
	require.NoError(t, err)
	spanIDs := make([]uuid.UUID, len(spans))
	for i := range spans {
		spanIDs[i] = spans[i].ID
	}
	assert.Equal(t, []uuid.UUID{sequenced, tieFirst, tieSecond, late}, spanIDs)

	// At t0+2, sequence 1 comes before NULL. effect and tiedWait tie on the event time
	// and on a NULL sequence: id decides.
	events, err := q.ListCompareSemanticEvents(ctx, traceIDs)
	require.NoError(t, err)
	type listed struct {
		id       uuid.UUID
		spanName *string
	}
	got := make([]listed, len(events))
	for i := range events {
		got[i] = listed{events[i].ID, events[i].SpanName}
	}
	assert.Equal(t, []listed{
		{decision, testutil.Ptr("step")}, {sequencedWait, testutil.Ptr("tie")}, {effect, nil}, {tiedWait, testutil.Ptr("tie")},
	}, got)

	// No trace id reads no row.
	spanCounts, err = q.GetCompareSpanCounts(ctx, nil)
	require.NoError(t, err)
	semanticCounts, err = q.GetCompareSemanticCounts(ctx, nil)
	require.NoError(t, err)
	spans, err = q.ListCompareSpans(ctx, nil)
	require.NoError(t, err)
	events, err = q.ListCompareSemanticEvents(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, []int{0, 0, 0, 0}, []int{len(spanCounts), len(semanticCounts), len(spans), len(events)})
}
