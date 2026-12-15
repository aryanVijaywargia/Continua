package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestBuildSessionNarrative_SummaryAggregatesAcrossMultipleTraces(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-aggregate", store.SessionContextParams{})
	base := time.Date(2099, 3, 20, 9, 0, 0, 0, time.UTC)

	for i, trace := range []struct {
		status              string
		start               time.Duration
		end                 *time.Time
		tokensIn, tokensOut int64
		cost                float64
	}{
		{"ok", 0, testutil.Ptr(base.Add(2 * time.Minute)), 100, 50, 0.10},
		{"error", 3 * time.Minute, testutil.Ptr(base.Add(5 * time.Minute)), 25, 10, 0.02},
		{"cancelled", 6 * time.Minute, testutil.Ptr(base.Add(7 * time.Minute)), 5, 0, 0.03},
		{"running", 8 * time.Minute, nil, 30, 15, 0.04},
		{"custom-status", 10 * time.Minute, nil, 40, 20, 0.05},
	} {
		startedAt := base.Add(trace.start)
		written := createNarrativeTrace(t, s, projectID, session.ID, fmt.Sprintf("trace-%d", i+1), fmt.Sprintf("Trace %d", i+1), trace.status, startedAt, trace.end, nil)
		createUsageSpan(t, s, projectID, written.ID, "usage", startedAt, trace.tokensIn, trace.tokensOut, trace.cost)
	}

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)

	assert.Equal(t, int64(5), narrative.Summary.TotalTraceCount)
	assert.Equal(t, int64(5), narrative.Summary.ReturnedTraceCount)
	assert.Equal(t, int64(2), narrative.Summary.RunningTraceCount)
	assert.Equal(t, int64(1), narrative.Summary.CompletedTraceCount)
	assert.Equal(t, int64(2), narrative.Summary.FailedTraceCount)
	assert.Equal(t, int64(200), narrative.Summary.TotalTokensIn)
	assert.Equal(t, int64(95), narrative.Summary.TotalTokensOut)
	assert.InDelta(t, 0.24, requireCost(t, narrative.Summary.TotalCostUsd), 0.0001)
	require.NotNil(t, narrative.Summary.StartedAt)
	assert.True(t, narrative.Summary.StartedAt.Equal(base))
	// The latest end. The traces without one were received before base.
	require.NotNil(t, narrative.Summary.LastActivityAt)
	assert.True(t, narrative.Summary.LastActivityAt.Equal(base.Add(7*time.Minute)))
}

// The time the store received a trace counts as activity (GREATEST(server_received_at,
// end_time)): a running trace whose producer times are all in the past was last active
// when it was written.
func TestBuildSessionNarrative_ReceiveTimeCountsAsActivity(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-received", store.SessionContextParams{})
	startedAt := time.Date(2020, 3, 20, 9, 0, 0, 0, time.UTC)

	// Postgres stamps the write with its own clock, so allow it a second of skew.
	const skew = time.Second
	before := time.Now().Add(-skew)
	createNarrativeTrace(t, s, projectID, session.ID, "trace-received", "Received", "running", startedAt, nil, nil)
	after := time.Now().Add(skew)

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)
	require.NotNil(t, narrative.Summary.LastActivityAt)
	lastActivity := *narrative.Summary.LastActivityAt
	assert.False(t, lastActivity.Before(before), "last activity %s is before the write at %s", lastActivity, before)
	assert.False(t, lastActivity.After(after), "last activity %s is after the write ended at %s", lastActivity, after)
	require.Len(t, narrative.Traces, 1)
	assert.True(t, narrative.Traces[0].LatestActivityAt.Equal(lastActivity))
}

func TestBuildSessionNarrative_SummaryCostCanPassOneMillionDollars(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-large-cost", store.SessionContextParams{})
	base := time.Date(2099, 3, 20, 9, 0, 0, 0, time.UTC)

	// A trace total has no upper bound, so one trace or the session sum can pass $1M.
	// A span's cost is below $1M on Postgres (numeric(12,6)), so the big trace has two.
	big := createNarrativeTrace(t, s, projectID, session.ID, "trace-big", "Big", "ok", base, testutil.Ptr(base.Add(time.Minute)), nil)
	createUsageSpan(t, s, projectID, big.ID, "usage-1", base, 0, 0, 600_000.25)
	createUsageSpan(t, s, projectID, big.ID, "usage-2", base, 0, 0, 600_000.25)
	small := createNarrativeTrace(t, s, projectID, session.ID, "trace-small", "Small", "ok", base.Add(2*time.Minute), testutil.Ptr(base.Add(3*time.Minute)), nil)
	createUsageSpan(t, s, projectID, small.ID, "usage", base.Add(2*time.Minute), 0, 0, 0.25)

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)

	assert.InDelta(t, 1_200_000.75, requireCost(t, narrative.Summary.TotalCostUsd), 0.0001)
	require.Len(t, narrative.Traces, 2)
	assert.InDelta(t, 1_200_000.5, requireCost(t, narrative.Traces[0].TotalCostUsd), 0.0001)
}

// A trace's token totals stop at the bigint maximum, so the session's sum of them
// stops there too. The sum of two such traces failed the summary read (#382).
func TestBuildSessionNarrative_SummaryTokensStopAtTheBigintMaximum(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-huge-tokens", store.SessionContextParams{})
	base := time.Date(2099, 3, 20, 9, 0, 0, 0, time.UTC)
	for _, traceID := range []string{"trace-a", "trace-b"} {
		trace := createNarrativeTrace(t, s, projectID, session.ID, traceID, traceID, "ok", base, nil, nil)
		createUsageSpan(t, s, projectID, trace.ID, "usage", base, 1<<62, 1<<62, 0)
	}

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)

	assert.Equal(t, int64(math.MaxInt64), narrative.Summary.TotalTokensIn)
	assert.Equal(t, int64(math.MaxInt64), narrative.Summary.TotalTokensOut)
}

func TestBuildSessionNarrative_UnknownStatusCountsAsRunning(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-unknown-status", store.SessionContextParams{})
	startedAt := time.Date(2099, 3, 20, 11, 0, 0, 0, time.UTC)

	createNarrativeTrace(t, s, projectID, session.ID, "trace-unknown", "Unknown", "paused", startedAt, nil, nil)

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)

	assert.Equal(t, int64(1), narrative.Summary.RunningTraceCount)
	assert.Zero(t, narrative.Summary.CompletedTraceCount)
	assert.Zero(t, narrative.Summary.FailedTraceCount)
}

func TestBuildSessionNarrative_LatestActivityIncludesTraceSpanAndEvents(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-activity", store.SessionContextParams{})
	startedAt := time.Date(2099, 3, 20, 12, 0, 0, 0, time.UTC)
	traceEndedAt := startedAt.Add(2 * time.Minute)
	spanEndedAt := startedAt.Add(5 * time.Minute)
	eventAt := startedAt.Add(8 * time.Minute)

	trace := createNarrativeTrace(t, s, projectID, session.ID, "trace-activity", "Activity", "completed", startedAt, &traceEndedAt, nil)
	createNarrativeSpan(t, s, projectID, trace.ID, "span-activity", "Activity Span", startedAt.Add(time.Minute), &spanEndedAt)
	createNarrativeEvent(t, s, projectID, trace.ID, "span-activity", "decision", eventAt, testutil.Int32Ptr(1), "latest event")

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)
	require.Len(t, narrative.Traces, 1)

	assert.True(t, narrative.Traces[0].LatestActivityAt.Equal(eventAt))
	require.NotNil(t, narrative.Summary.LastActivityAt)
	assert.True(t, narrative.Summary.LastActivityAt.Equal(traceEndedAt))
}

func TestBuildSessionNarrative_CapsAtOldestHundredAndSetsTruncated(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-cap", store.SessionContextParams{})
	base := time.Date(2099, 3, 20, 13, 0, 0, 0, time.UTC)

	type expectedTrace struct {
		ID        uuid.UUID
		StartedAt time.Time
	}

	expected := make([]expectedTrace, 0, 101)
	for i := 0; i < 101; i++ {
		startedAt := base
		if i > 1 {
			startedAt = base.Add(time.Duration(i-1) * time.Minute)
		}

		trace := createNarrativeTrace(t, s, projectID, session.ID, fmt.Sprintf("trace-cap-%03d", i), fmt.Sprintf("Trace %03d", i), "completed", startedAt, testutil.Ptr(startedAt.Add(time.Minute)), nil)
		expected = append(expected, expectedTrace{ID: trace.ID, StartedAt: startedAt})
	}

	sort.Slice(expected, func(i, j int) bool {
		if expected[i].StartedAt.Equal(expected[j].StartedAt) {
			return bytes.Compare(expected[i].ID[:], expected[j].ID[:]) < 0
		}
		return expected[i].StartedAt.Before(expected[j].StartedAt)
	})

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)

	assert.Equal(t, int64(101), narrative.Summary.TotalTraceCount)
	assert.Equal(t, int64(100), narrative.Summary.ReturnedTraceCount)
	assert.True(t, narrative.Summary.Truncated)
	require.Len(t, narrative.Traces, 100)

	for i := 0; i < 100; i++ {
		assert.Equal(t, expected[i].ID, narrative.Traces[i].ID)
	}
}

func TestBuildSessionNarrative_SemanticEventsFilteredAndOrdered(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-events", store.SessionContextParams{})
	startedAt := time.Date(2099, 3, 20, 14, 0, 0, 0, time.UTC)
	trace := createNarrativeTrace(t, s, projectID, session.ID, "trace-events", "Events", "completed", startedAt, testutil.Ptr(startedAt.Add(10*time.Minute)), nil)
	createNarrativeSpan(t, s, projectID, trace.ID, "span-events", "Event Span", startedAt, testutil.Ptr(startedAt.Add(10*time.Minute)))

	createNarrativeEvent(t, s, projectID, trace.ID, "span-events", "log", startedAt.Add(time.Minute), nil, "ignored log")
	createNarrativeEvent(t, s, projectID, trace.ID, "span-events", "wait", startedAt.Add(2*time.Minute), testutil.Int32Ptr(4), "wait first")
	createNarrativeEvent(t, s, projectID, trace.ID, "span-events", "effect", startedAt.Add(3*time.Minute), testutil.Int32Ptr(2), "effect second")
	createNarrativeEvent(t, s, projectID, trace.ID, "span-events", "decision", startedAt.Add(3*time.Minute), testutil.Int32Ptr(1), "decision second")
	createNarrativeEvent(t, s, projectID, trace.ID, "span-events", "error", startedAt.Add(4*time.Minute), nil, "ignored error")

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)
	require.Len(t, narrative.Traces, 1)
	require.Len(t, narrative.Traces[0].SemanticEvents, 3)

	assert.Equal(t, "wait", narrative.Traces[0].SemanticEvents[0].EventType)
	assert.Equal(t, "decision", narrative.Traces[0].SemanticEvents[1].EventType)
	assert.Equal(t, "effect", narrative.Traces[0].SemanticEvents[2].EventType)
}

func TestBuildSessionNarrative_InfersSequentialLineage(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-inferred", store.SessionContextParams{})
	base := time.Date(2099, 3, 20, 15, 0, 0, 0, time.UTC)

	parent := createNarrativeTrace(t, s, projectID, session.ID, "trace-parent", "Parent", "completed", base, testutil.Ptr(base.Add(2*time.Minute)), nil)
	createNarrativeTrace(t, s, projectID, session.ID, "trace-child", "Child", "running", base.Add(3*time.Minute), nil, nil)

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)
	require.Len(t, narrative.Traces, 2)

	assert.Equal(t, store.SessionNarrativeLineageTypeUnlinked, narrative.Traces[0].Lineage.Type)
	assert.Equal(t, store.SessionNarrativeLineageTypeInferred, narrative.Traces[1].Lineage.Type)
	require.NotNil(t, narrative.Traces[1].Lineage.ParentTraceID)
	assert.Equal(t, parent.TraceID, *narrative.Traces[1].Lineage.ParentTraceID)
	assert.Equal(t, int64(1), narrative.Summary.InferredLinkCount)
	assert.Equal(t, int64(1), narrative.Summary.UnlinkedTraceCount)
}

func TestBuildSessionNarrative_DoesNotInferLineageForOverlappingActivity(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "session-overlap", store.SessionContextParams{})
	base := time.Date(2099, 3, 20, 16, 0, 0, 0, time.UTC)

	createNarrativeTrace(t, s, projectID, session.ID, "trace-a", "Trace A", "completed", base, testutil.Ptr(base.Add(10*time.Minute)), nil)
	createNarrativeTrace(t, s, projectID, session.ID, "trace-b", "Trace B", "running", base.Add(5*time.Minute), nil, nil)

	narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
	require.NoError(t, err)
	require.Len(t, narrative.Traces, 2)

	assert.Equal(t, store.SessionNarrativeLineageTypeUnlinked, narrative.Traces[1].Lineage.Type)
	assert.Zero(t, narrative.Summary.InferredLinkCount)
	assert.Equal(t, int64(2), narrative.Summary.UnlinkedTraceCount)
}

func TestBuildSessionNarrative_ExplicitLineageMetadata(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()

	testCases := []struct {
		name                string
		metadata            map[string]any
		expectedType        store.SessionNarrativeLineageType
		expectedParentTrace *string
		expectedTriggerSpan *string
		expectedLinkKind    *string
	}{
		{
			name: "valid explicit lineage",
			metadata: map[string]any{
				"__continua_lineage": map[string]any{
					"parent_trace_id": "trace-parent-explicit",
					"trigger_span_id": "trigger-span-1",
					"link_kind":       "handoff",
				},
			},
			expectedType:        store.SessionNarrativeLineageTypeExplicit,
			expectedParentTrace: testutil.StrPtr("trace-parent-explicit"),
			expectedTriggerSpan: testutil.StrPtr("trigger-span-1"),
			expectedLinkKind:    testutil.StrPtr("handoff"),
		},
		{
			name: "malformed metadata ignored",
			metadata: map[string]any{
				"__continua_lineage": map[string]any{
					"parent_trace_id": 42,
				},
			},
			expectedType: store.SessionNarrativeLineageTypeUnlinked,
		},
		{
			name: "out of session metadata ignored",
			metadata: map[string]any{
				"__continua_lineage": map[string]any{
					"parent_trace_id": "trace-out-of-set",
				},
			},
			expectedType: store.SessionNarrativeLineageTypeUnlinked,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Each case reuses the same trace ids, and a trace keeps its first session, so
			// each case gets its own project.
			projectID := testutil.CreateProject(t, s).ID
			otherSession := testutil.UpsertSession(t, s, projectID, "session-out-of-set", store.SessionContextParams{})
			createNarrativeTrace(t, s, projectID, otherSession.ID, "trace-out-of-set", "Other", "completed", time.Date(2099, 3, 20, 17, 0, 0, 0, time.UTC), testutil.Ptr(time.Date(2099, 3, 20, 17, 1, 0, 0, time.UTC)), nil)
			session := testutil.UpsertSession(t, s, projectID, "session-explicit", store.SessionContextParams{})
			base := time.Date(2099, 3, 20, 18, 0, 0, 0, time.UTC)

			createNarrativeTrace(t, s, projectID, session.ID, "trace-parent-explicit", "Parent", "completed", base, testutil.Ptr(base.Add(10*time.Minute)), nil)
			createNarrativeTrace(t, s, projectID, session.ID, "trace-child-explicit", "Child", "running", base.Add(5*time.Minute), nil, tc.metadata)

			narrative, err := store.BuildSessionNarrative(ctx, s, projectID, session.ID, 100)
			require.NoError(t, err)
			require.Len(t, narrative.Traces, 2)

			lineage := narrative.Traces[1].Lineage
			assert.Equal(t, tc.expectedType, lineage.Type)
			if tc.expectedParentTrace != nil {
				require.NotNil(t, lineage.ParentTraceID)
				assert.Equal(t, *tc.expectedParentTrace, *lineage.ParentTraceID)
			} else {
				assert.Nil(t, lineage.ParentTraceID)
			}
			if tc.expectedTriggerSpan != nil {
				require.NotNil(t, lineage.TriggerSpanID)
				assert.Equal(t, *tc.expectedTriggerSpan, *lineage.TriggerSpanID)
			} else {
				assert.Nil(t, lineage.TriggerSpanID)
			}
			if tc.expectedLinkKind != nil {
				require.NotNil(t, lineage.LinkKind)
				assert.Equal(t, *tc.expectedLinkKind, *lineage.LinkKind)
			} else {
				assert.Nil(t, lineage.LinkKind)
			}
		})
	}
}

// The narrative tests send times in 2099. The activity reads take the latest of the sent
// times and the times the store stamps on a write (server_received_at,
// server_ingested_at), so times later than every write keep the stamps out of them.

func createNarrativeTrace(
	t *testing.T, s store.Store, projectID, sessionID uuid.UUID, traceID, name, status string,
	startedAt time.Time, endedAt *time.Time, metadata map[string]any,
) store.Trace {
	t.Helper()
	return testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: &sessionID,
		TraceID:   traceID,
		Name:      &name,
		Status:    status,
		StartTime: &startedAt,
		EndTime:   endedAt,
		Metadata:  narrativeJSON(t, metadata),
	})
}

// createUsageSpan writes a span with token and cost usage. Ingest sums a trace's totals
// from its spans.
func createUsageSpan(
	t *testing.T, s store.Store, projectID, traceID uuid.UUID, spanID string, startedAt time.Time,
	tokensIn, tokensOut int64, cost float64,
) {
	t.Helper()
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID:        projectID,
		TraceID:          traceID,
		SpanID:           spanID,
		Name:             "usage",
		Type:             "llm",
		Status:           "completed",
		Level:            "default",
		StartTime:        startedAt,
		PromptTokens:     &tokensIn,
		CompletionTokens: &tokensOut,
		TotalCost:        &cost,
	})
}

func createNarrativeSpan(
	t *testing.T, s store.Store, projectID, traceID uuid.UUID, spanID, name string, startedAt time.Time, endedAt *time.Time,
) {
	t.Helper()
	status := "running"
	if endedAt != nil {
		status = "completed"
	}
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   traceID,
		SpanID:    spanID,
		Name:      name,
		Type:      "tool",
		Status:    status,
		Level:     "default",
		StartTime: startedAt,
		EndTime:   endedAt,
	})
}

func createNarrativeEvent(
	t *testing.T, s store.Store, projectID, traceID uuid.UUID, spanID, eventType string, eventAt time.Time,
	sequence *int32, message string,
) {
	t.Helper()
	testutil.InsertSpanEvent(t, s, &store.InsertSpanEventParams{
		ProjectID: projectID,
		TraceID:   traceID,
		SpanID:    spanID,
		EventType: eventType,
		Level:     "info",
		EventTs:   &eventAt,
		Sequence:  sequence,
		Message:   &message,
	})
}

func narrativeJSON(t *testing.T, value map[string]any) []byte {
	t.Helper()
	if value == nil {
		return nil
	}

	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return encoded
}

func requireCost(t *testing.T, value *float64) float64 {
	t.Helper()
	require.NotNil(t, value)
	return *value
}
