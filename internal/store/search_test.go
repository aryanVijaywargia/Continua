package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

// =============================================================================
// Spec 3: Search & Filtering Tests
// =============================================================================
// These tests verify full-text search and filtering behavior as specified in
// specs/search/spec.md

// TestSearch_ByTraceName tests searching traces by name using full-text search.
func TestSearch_ByTraceName(t *testing.T) {
	// Scenario: Search by trace name
	// WHEN a user searches for "checkout flow"
	// THEN traces with names containing both "checkout" and "flow" are returned
	// AND results are ranked by relevance (name matches weighted higher)

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create test traces
	traceCheckoutFlow := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-checkout-flow",
		Name:      testutil.StrPtr("checkout flow process"),
	})

	traceCheckoutOnly := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-checkout-only",
		Name:      testutil.StrPtr("checkout process"),
	})

	traceFlowOnly := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-flow-only",
		Name:      testutil.StrPtr("flow management"),
	})

	traceUnrelated := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-unrelated",
		Name:      testutil.StrPtr("payment processing"),
	})

	// Search for "checkout flow" - should use AND semantics
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Query:  "checkout flow",
		Limit:  10,
		Offset: 0,
	})
	require.NoError(t, err)

	// Should return trace with BOTH "checkout" AND "flow"
	require.Len(t, results.Traces, 1, "AND semantics: should match only trace with both words")
	assert.Equal(t, traceCheckoutFlow.ID, results.Traces[0].ID)

	// Traces with only one word should NOT be returned
	traceIDs := make([]uuid.UUID, len(results.Traces))
	for i, tr := range results.Traces {
		traceIDs[i] = tr.ID
	}
	assert.NotContains(t, traceIDs, traceCheckoutOnly.ID, "trace with only 'checkout' should not match")
	assert.NotContains(t, traceIDs, traceFlowOnly.ID, "trace with only 'flow' should not match")
	assert.NotContains(t, traceIDs, traceUnrelated.ID, "unrelated trace should not match")
}

// TestSearch_ByUserID tests searching traces by user_id.
func TestSearch_ByUserID(t *testing.T) {
	// Scenario: Search by user_id
	// WHEN a user searches for "user123"
	// THEN traces with user_id containing "user123" are returned

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create test traces with different user IDs
	trace1 := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-1",
		Name:      testutil.StrPtr("trace 1"),
		UserID:    testutil.StrPtr("user123"),
	})

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-2",
		Name:      testutil.StrPtr("trace 2"),
		UserID:    testutil.StrPtr("user456"),
	})

	// Search for "user123"
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope: store.BoundScope(projectID),
		Query: "user123",
		Limit: 10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 1)
	assert.Equal(t, trace1.ID, results.Traces[0].ID)
}

func TestSearch_BySessionExternalID(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "demo-checkout-session", store.SessionContextParams{
		Name:   testutil.StrPtr("Checkout session"),
		UserID: testutil.StrPtr("user-123"),
	})

	matchingTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: &session.ID,
		TraceID:   "trace-with-session",
		Name:      testutil.StrPtr("payment flow"),
	})

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-without-session",
		Name:      testutil.StrPtr("checkout unrelated"),
	})

	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope: store.BoundScope(projectID),
		Query: "demo-checkout-session",
		Limit: 10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 1)
	assert.Equal(t, matchingTrace.ID, results.Traces[0].ID)
}

// TestSearch_EmptyQuery tests that empty query returns all traces (no FTS filter).
func TestSearch_EmptyQuery(t *testing.T) {
	// Scenario: Empty query
	// WHEN q is empty or whitespace
	// THEN no full-text predicate is applied
	// AND results are filtered only by non-search filters

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create test traces
	for i := 0; i < 3; i++ {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID,
			TraceID:   "trace-" + uuid.New().String()[:8],
			Name:      testutil.StrPtr("trace " + string(rune('A'+i))),
		})
	}

	// Search with empty query - should return all traces
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope: store.BoundScope(projectID),
		Query: "", // Empty
		Limit: 10,
	})
	require.NoError(t, err)
	assert.Len(t, results.Traces, 3, "empty query should return all traces")

	// Search with whitespace query - should also return all traces
	results2, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope: store.BoundScope(projectID),
		Query: "   ", // Whitespace only
		Limit: 10,
	})
	require.NoError(t, err)
	assert.Len(t, results2.Traces, 3, "whitespace-only query should return all traces")
}

// TestSearch_FilterByStatus tests status filtering.
func TestSearch_FilterByStatus(t *testing.T) {
	// Scenario: Filter by status
	// WHEN status=COMPLETED is passed as query param
	// THEN traces with stored status matching "completed" are returned (case-insensitive)

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create traces with different statuses
	traceCompleted := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-completed",
		Name:      testutil.StrPtr("completed trace"),
		Status:    "completed",
	})

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-running",
		Name:      testutil.StrPtr("running trace"),
		Status:    "running",
	})

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-failed",
		Name:      testutil.StrPtr("failed trace"),
		Status:    "failed",
	})

	// Filter by COMPLETED status
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Status: "COMPLETED",
		Limit:  10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 1)
	assert.Equal(t, traceCompleted.ID, results.Traces[0].ID)
}

// TestSearch_FilterByStatusFailed tests FAILED status filter mapping.
func TestSearch_FilterByStatusFailed(t *testing.T) {
	// Scenario: Status filter for FAILED
	// WHEN status=FAILED is passed
	// THEN traces with stored status in ("failed", "error") are returned (case-insensitive)

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create traces with error statuses
	traceFailed := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-failed",
		Name:      testutil.StrPtr("failed trace"),
		Status:    "failed",
	})

	traceError := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-error",
		Name:      testutil.StrPtr("error trace"),
		Status:    "error",
	})

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-completed",
		Name:      testutil.StrPtr("completed trace"),
		Status:    "completed",
	})

	// Filter by FAILED status - should match both "failed" and "error"
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Status: "FAILED",
		Limit:  10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 2)
	traceIDs := []uuid.UUID{results.Traces[0].ID, results.Traces[1].ID}
	assert.Contains(t, traceIDs, traceFailed.ID)
	assert.Contains(t, traceIDs, traceError.ID)
}

// TestSearch_FilterByTimeRange tests time range filtering.
func TestSearch_FilterByTimeRange(t *testing.T) {
	// Scenario: Filter by time range
	// WHEN start_time_from and start_time_to are passed
	// THEN only traces started within that range are returned

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	now := time.Now()
	yesterday := now.Add(-24 * time.Hour)
	twoDaysAgo := now.Add(-48 * time.Hour)
	threeDaysAgo := now.Add(-72 * time.Hour)

	// Create traces at different times
	traceYesterday := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-yesterday",
		Name:      testutil.StrPtr("yesterday trace"),
		StartTime: testutil.Ptr(yesterday),
	})

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-old",
		Name:      testutil.StrPtr("old trace"),
		StartTime: testutil.Ptr(threeDaysAgo),
	})

	// Filter for traces from 2 days ago to now
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:         store.BoundScope(projectID),
		StartTimeFrom: &twoDaysAgo,
		StartTimeTo:   &now,
		Limit:         10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 1)
	assert.Equal(t, traceYesterday.ID, results.Traces[0].ID)
}

// TestSearch_FilterByTimeRangeWithNullStartTime tests fallback to server_received_at.
func TestSearch_FilterByTimeRangeWithNullStartTime(t *testing.T) {
	// Scenario: Filter by time range with missing start_time
	// WHEN a trace has start_time NULL
	// THEN time-range filtering uses COALESCE(start_time, server_received_at)

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	now := time.Now()
	yesterday := now.Add(-24 * time.Hour)
	twoDaysAgo := now.Add(-48 * time.Hour)
	timeRangeEnd := now.Add(2 * time.Minute)

	// Create trace without start_time (will use server_received_at)
	traceNoStartTime := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-no-start-time",
		Name:      testutil.StrPtr("trace without start_time"),
		// StartTime is nil - will use server_received_at (now)
	})

	// Create trace with old start_time
	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-old",
		Name:      testutil.StrPtr("old trace"),
		StartTime: testutil.Ptr(twoDaysAgo),
	})

	// Filter for recent traces - should include trace without start_time
	// because server_received_at is recent
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:         store.BoundScope(projectID),
		StartTimeFrom: &yesterday,
		StartTimeTo:   &timeRangeEnd,
		Limit:         10,
	})
	require.NoError(t, err)

	// Trace without start_time should be included (uses server_received_at)
	require.Len(t, results.Traces, 1)
	assert.Equal(t, traceNoStartTime.ID, results.Traces[0].ID)
}

// TestSearch_FilterByHasErrors tests error filtering.
func TestSearch_FilterByHasErrors(t *testing.T) {
	// Scenario: Filter by has_errors
	// WHEN has_errors=true is passed
	// THEN only traces with error_count > 0 or a failed status are returned

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create trace with errors
	traceWithErrors := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-with-errors",
		Name:      testutil.StrPtr("trace with errors"),
	})

	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: traceWithErrors.ID, SpanID: "span-failed", Name: "call",
		Type: "tool", Status: "failed", Level: "error", StartTime: time.Now().UTC(),
	})

	// A trace that failed with no failed span, before or without a rollup (#376)
	failedTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-failed",
		Name:      testutil.StrPtr("failed trace"),
		Status:    "failed",
	})

	// Create trace without errors
	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-no-errors",
		Name:      testutil.StrPtr("trace no errors"),
	})

	// Filter by has_errors=true
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:     store.BoundScope(projectID),
		HasErrors: testutil.BoolPtr(true),
		Limit:     10,
	})
	require.NoError(t, err)

	assert.ElementsMatch(t, []uuid.UUID{traceWithErrors.ID, failedTrace.ID}, traceIDs(results.Traces))
}

// LIKE wildcards in the query match only themselves (#381).
func TestSearch_QueryWildcardsMatchLiterally(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	literal := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-literal",
		UserID:    testutil.StrPtr(`user_1 50% a\b`),
	})
	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-other",
		UserID:    testutil.StrPtr("userx1 500 ab"),
	})

	for _, query := range []string{"_", "%", "user_1", "50%", `a\b`} {
		t.Run(query, func(t *testing.T) {
			results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
				Scope: store.BoundScope(projectID),
				Query: query,
				Limit: 10,
			})
			require.NoError(t, err)
			assert.Equal(t, []uuid.UUID{literal.ID}, traceIDs(results.Traces))
		})
	}
}

// The console shows a trace's internal id whole in the trace URL and in part (8
// characters) in the ID column of the list. Both find the trace, in any case. A shorter
// part of an id matches no trace by its id. The other fields still match (#654).
func TestSearch_ByInternalTraceID(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	target := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "ext-target",
		Name:      testutil.StrPtr("checkout"),
	})
	other := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "ext-other",
		Name:      testutil.StrPtr("payment"),
	})
	id := target.ID.String()

	for _, tc := range []struct {
		name  string
		query string
		byID  bool // the query finds the traces whose id contains it
	}{
		{"full id", id, true},
		{"last 8 characters", id[len(id)-8:], true},
		{"first 8 characters", id[:8], true},
		{"upper case", strings.ToUpper(id), true},
		// The version digit, which every id has. No name or trace_id has a digit.
		{"1 character", id[14:15], false},
		{"last 7 characters", id[len(id)-7:], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
				Scope: store.BoundScope(projectID),
				Query: tc.query,
				Limit: 10,
			})
			require.NoError(t, err)
			// The SQLite store makes UUIDv7 ids, whose first characters are the time:
			// traces made in the same minute share them.
			var want []uuid.UUID
			for _, trace := range []store.Trace{target, other} {
				if tc.byID && strings.Contains(trace.ID.String(), strings.ToLower(tc.query)) {
					want = append(want, trace.ID)
				}
			}
			if tc.byID {
				assert.Contains(t, want, target.ID)
			}
			assert.ElementsMatch(t, want, traceIDs(results.Traces))
			assert.Equal(t, int64(len(want)), results.Total)
		})
	}

	t.Run("name", func(t *testing.T) {
		results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
			Scope: store.BoundScope(projectID),
			Query: "payment",
			Limit: 10,
		})
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{other.ID}, traceIDs(results.Traces))
		assert.Equal(t, int64(1), results.Total)
	})
}

// TestSearch_FilterByMinDuration tests minimum duration filtering.
func TestSearch_FilterByMinDuration(t *testing.T) {
	// Scenario: Filter by minimum duration
	// WHEN min_duration_ms=5000 is passed
	// THEN only traces with duration >= 5000ms are returned
	// AND running traces use COALESCE(end_time, now()) for duration calculation
	// AND start_time uses COALESCE(start_time, server_received_at) when NULL

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	now := time.Now()
	tenSecondsAgo := now.Add(-10 * time.Second) // 10s duration
	oneSecondAgo := now.Add(-1 * time.Second)   // 1s duration

	// Create long-running trace (10s)
	traceLong := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-long",
		Name:      testutil.StrPtr("long trace"),
		StartTime: testutil.Ptr(tenSecondsAgo),
		EndTime:   testutil.Ptr(now),
	})

	// Create short trace (1s)
	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-short",
		Name:      testutil.StrPtr("short trace"),
		StartTime: testutil.Ptr(oneSecondAgo),
		EndTime:   testutil.Ptr(now),
	})

	// Filter by min_duration_ms=5000 (5 seconds)
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:         store.BoundScope(projectID),
		MinDurationMs: testutil.Int64Ptr(5000),
		Limit:         10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 1)
	assert.Equal(t, traceLong.ID, results.Traces[0].ID)
}

// TestSearch_FindTraceBySpanName tests searching for traces by span name.
func TestSearch_FindTraceBySpanName(t *testing.T) {
	// Scenario: Search finds trace by span name
	// WHEN a user searches for "openai_chat"
	// THEN traces containing spans with that name are returned
	// AND each trace appears once

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create traces
	traceWithMatchingSpan := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-with-openai",
		Name:      testutil.StrPtr("unrelated name"),
	})

	traceWithoutMatchingSpan := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-no-openai",
		Name:      testutil.StrPtr("another unrelated name"),
	})

	// Create spans using trace.ID (uuid.UUID)
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   traceWithMatchingSpan.ID,
		SpanID:    "span-1",
		Name:      "openai_chat completion",
	})

	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   traceWithoutMatchingSpan.ID,
		SpanID:    "span-2",
		Name:      "database query",
	})

	// Search for "openai_chat" - should find trace via span name
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope: store.BoundScope(projectID),
		Query: "openai_chat",
		Limit: 10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 1, "should find trace by span name")
	assert.Equal(t, traceWithMatchingSpan.ID, results.Traces[0].ID)
	assert.NotEqual(t, traceWithoutMatchingSpan.ID, results.Traces[0].ID)
}

// TestSearch_TraceMatchOutranksSpanOnlyMatch verifies ordering priority.
func TestSearch_TraceMatchOutranksSpanOnlyMatch(t *testing.T) {
	// Scenario: Trace match outranks span-only match
	// WHEN one trace matches by trace fields and another only by span name
	// THEN the trace field match appears first even if span relevance is high

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	traceFieldMatch := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-field-match",
		Name:      testutil.StrPtr("checkout"),
	})

	traceSpanOnlyMatch := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-span-only-match",
		Name:      testutil.StrPtr("unrelated trace"),
	})

	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   traceSpanOnlyMatch.ID,
		SpanID:    "span-rank-heavy",
		Name:      "checkout checkout checkout checkout",
	})

	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope: store.BoundScope(projectID),
		Query: "checkout",
		Limit: 10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 2)
	assert.Equal(t, traceFieldMatch.ID, results.Traces[0].ID, "trace field match should rank above span-only match")
	assert.Equal(t, traceSpanOnlyMatch.ID, results.Traces[1].ID)
}

// TestSearch_MultipleSpansMatchSameTrace tests deduplication.
func TestSearch_MultipleSpansMatchSameTrace(t *testing.T) {
	// Scenario: Multiple matching spans
	// WHEN a trace has multiple spans that match the search query
	// THEN the trace appears once in results
	// AND total counts it once

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create trace
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-multi-span",
		Name:      testutil.StrPtr("multi span trace"),
	})

	// Create multiple matching spans using trace.ID
	for i := 1; i <= 3; i++ {
		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: projectID,
			TraceID:   trace.ID,
			SpanID:    "span-" + string(rune('0'+i)),
			Name:      "llm_call operation",
		})
	}

	// Search should return trace once
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope: store.BoundScope(projectID),
		Query: "llm_call",
		Limit: 10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 1, "trace should appear only once despite multiple matching spans")
	assert.Equal(t, trace.ID, results.Traces[0].ID)
	assert.Equal(t, int64(1), results.Total, "total should be 1")
}

// TestSearch_CombinedSearchAndFilter tests combining search with filters.
func TestSearch_CombinedSearchAndFilter(t *testing.T) {
	// Scenario: Search with status filter
	// WHEN q=checkout&status=FAILED is passed
	// THEN only failed traces matching "checkout" are returned

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create traces
	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-checkout-completed",
		Name:      testutil.StrPtr("checkout completed"),
		Status:    "completed",
	})

	traceCheckoutFailed := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-checkout-failed",
		Name:      testutil.StrPtr("checkout failed"),
		Status:    "failed",
	})

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-payment-failed",
		Name:      testutil.StrPtr("payment failed"),
		Status:    "failed",
	})

	// Search with both query and status filter
	results, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Query:  "checkout",
		Status: "FAILED",
		Limit:  10,
	})
	require.NoError(t, err)

	require.Len(t, results.Traces, 1)
	assert.Equal(t, traceCheckoutFailed.ID, results.Traces[0].ID)
}

// TestSearch_Pagination tests pagination semantics.
func TestSearch_Pagination(t *testing.T) {
	// Scenario: Pagination with span join
	// WHEN searching with span name filter
	// THEN results use SELECT DISTINCT on traces
	// AND pagination applies after de-duplication

	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	// Create multiple traces with matching spans
	for i := 0; i < 5; i++ {
		externalTraceID := "trace-" + string(rune('A'+i))
		trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID,
			TraceID:   externalTraceID,
			Name:      testutil.StrPtr("trace " + string(rune('A'+i))),
		})

		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: projectID,
			TraceID:   trace.ID,
			SpanID:    "span-" + string(rune('A'+i)),
			Name:      "api_call",
		})
	}

	// First page
	page1, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Query:  "api_call",
		Limit:  2,
		Offset: 0,
	})
	require.NoError(t, err)
	assert.Len(t, page1.Traces, 2, "first page should have 2 traces")
	assert.Equal(t, int64(5), page1.Total, "total should be 5")

	// Second page
	page2, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Query:  "api_call",
		Limit:  2,
		Offset: 2,
	})
	require.NoError(t, err)
	assert.Len(t, page2.Traces, 2, "second page should have 2 traces")

	// Third page (partial)
	page3, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Query:  "api_call",
		Limit:  2,
		Offset: 4,
	})
	require.NoError(t, err)
	assert.Len(t, page3.Traces, 1, "third page should have 1 trace")

	// No duplicates between pages
	allIDs := make(map[uuid.UUID]bool)
	for _, tr := range page1.Traces {
		allIDs[tr.ID] = true
	}
	for _, tr := range page2.Traces {
		assert.False(t, allIDs[tr.ID], "page2 should not contain duplicates from page1")
		allIDs[tr.ID] = true
	}
	for _, tr := range page3.Traces {
		assert.False(t, allIDs[tr.ID], "page3 should not contain duplicates from previous pages")
	}
}

func TestSearch_RejectsInvalidEngineFilters(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	_, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:           store.BoundScope(projectID),
		EngineRunStatus: "not-a-status",
		Limit:           10,
	})
	require.Error(t, err)
	assert.ErrorAs(t, err, new(*store.TraceFilterValidationError))

	_, err = s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:                 store.BoundScope(projectID),
		EngineProjectionState: "not-a-state",
		Limit:                 10,
	})
	require.Error(t, err)
	assert.ErrorAs(t, err, new(*store.TraceFilterValidationError))
}
