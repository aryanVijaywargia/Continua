package pg_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestListTraces_SortDirectionAndSessionIdentity(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	session, err := q.CreateSession(ctx, platform.CreateSessionParams{
		ProjectID:  projectID,
		ExternalID: "conv-123",
	})
	require.NoError(t, err)

	older := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)
	newer := older.Add(2 * time.Hour)

	traceWithSession, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: testutil.PgtypeUUID(session.ID),
		TraceID:   "trace-with-session",
		Name:      testutil.StrPtr("Trace With Session"),
		Status:    "completed",
		StartTime: testutil.PgtypeTimestamptz(older),
	})
	require.NoError(t, err)

	traceWithoutSession, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-without-session",
		Name:      testutil.StrPtr("Trace Without Session"),
		Status:    "completed",
		StartTime: testutil.PgtypeTimestamptz(newer),
	})
	require.NoError(t, err)

	ascending, err := s.ListTraces(ctx, store.BoundScope(projectID), 10, 0, store.SortDirectionAsc)
	require.NoError(t, err)
	require.Len(t, ascending, 2)
	assert.Equal(t, traceWithSession.ID, ascending[0].ID)
	require.NotNil(t, ascending[0].SessionExternalID)
	assert.Equal(t, session.ExternalID, *ascending[0].SessionExternalID)
	assert.Nil(t, ascending[1].SessionExternalID)

	descending, err := s.ListTraces(ctx, store.BoundScope(projectID), 10, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	require.Len(t, descending, 2)
	assert.Equal(t, traceWithoutSession.ID, descending[0].ID)
	assert.Equal(t, traceWithSession.ID, descending[1].ID)

	sessionScoped, err := s.ListTracesBySession(ctx, store.BoundScope(projectID), session.ID, 10, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	require.Len(t, sessionScoped, 1)
	assert.Equal(t, traceWithSession.ID, sessionScoped[0].ID)
	require.NotNil(t, sessionScoped[0].SessionExternalID)
	assert.Equal(t, session.ExternalID, *sessionScoped[0].SessionExternalID)

	total, err := s.CountTracesBySession(ctx, store.BoundScope(projectID), session.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
}

// Every trace read returns the same domain struct, with each column converted from
// its Postgres type: the sqlc reads and the handwritten search scan.
func TestTraceReads_ConvertEveryColumn(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	session, err := q.CreateSession(ctx, platform.CreateSessionParams{ProjectID: projectID, ExternalID: "conv-columns"})
	require.NoError(t, err)

	start := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)
	end := start.Add(90 * time.Second)
	runID, parentRunID, rootRunID := uuid.New(), uuid.New(), uuid.New()
	shell, err := q.CreateEngineTraceShell(ctx, platform.CreateEngineTraceShellParams{
		ProjectID:                    projectID,
		SessionID:                    testutil.PgtypeUUID(session.ID),
		TraceID:                      "trace-columns",
		Name:                         testutil.StrPtr("checkout"),
		UserID:                       testutil.StrPtr("user-1"),
		Tags:                         []string{"prod", "v2"},
		Environment:                  testutil.StrPtr("production"),
		Release:                      testutil.StrPtr("v1.2.3"),
		Metadata:                     []byte(`{"source":"sdk"}`),
		Input:                        []byte(`{"order":1}`),
		Output:                       []byte(`null`),
		Status:                       "failed",
		StartTime:                    testutil.PgtypeTimestamptz(start),
		EndTime:                      testutil.PgtypeTimestamptz(end),
		EngineRunID:                  testutil.PgtypeUUID(runID),
		EngineInstanceKey:            testutil.StrPtr("instance-1"),
		EngineRunStatus:              testutil.StrPtr("failed"),
		EngineCustomStatus:           []byte(`{"step":"pay"}`),
		EngineWaitState:              []byte(`{"kind":"timer"}`),
		EnginePendingActivityTasks:   testutil.Int64Ptr(3),
		EnginePendingInboxItems:      testutil.Int64Ptr(4),
		EngineDefinitionName:         testutil.StrPtr("checkout"),
		EngineDefinitionVersion:      testutil.StrPtr("v1"),
		EngineParentRunID:            testutil.PgtypeUUID(parentRunID),
		EngineRootRunID:              testutil.PgtypeUUID(rootRunID),
		EngineChildKey:               testutil.StrPtr("charge-card"),
		EngineChildDepth:             testutil.Int32Ptr(2),
		EngineProjectionState:        testutil.StrPtr("up_to_date"),
		EngineLatestHistoryID:        testutil.Int64Ptr(7),
		EngineLastProjectedHistoryID: testutil.Int64Ptr(6),
		EngineProjectionUpdatedAt:    testutil.PgtypeTimestamptz(end),
	})
	require.NoError(t, err)
	_, err = q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID:        projectID,
		TraceID:          shell.ID,
		SpanID:           "span-1",
		Name:             "charge",
		Type:             "llm",
		Status:           "failed",
		Level:            "default",
		StartTime:        start,
		PromptTokens:     testutil.Int64Ptr(10),
		CompletionTokens: testutil.Int64Ptr(20),
		TotalCost:        testutil.PgtypeNumericFromFloat64(0.25),
	})
	require.NoError(t, err)
	require.NoError(t, q.RollupTrace(ctx, shell.ID))

	got, err := s.GetTrace(ctx, store.BoundScope(projectID), shell.ID)
	require.NoError(t, err)

	assert.Equal(t, shell.ID, got.ID)
	assert.Equal(t, projectID, got.ProjectID)
	assert.Equal(t, &session.ID, got.SessionID)
	assert.Equal(t, &session.ExternalID, got.SessionExternalID)
	assert.Equal(t, "trace-columns", got.TraceID)
	assert.Equal(t, testutil.StrPtr("checkout"), got.Name)
	assert.Equal(t, testutil.StrPtr("user-1"), got.UserID)
	assert.Equal(t, []string{"prod", "v2"}, got.Tags)
	assert.Equal(t, testutil.StrPtr("production"), got.Environment)
	assert.Equal(t, testutil.StrPtr("v1.2.3"), got.Release)
	assert.JSONEq(t, `{"source":"sdk"}`, string(got.Metadata))
	assert.JSONEq(t, `{"order":1}`, string(got.Input))
	assert.Equal(t, "null", string(got.Output), "a JSON null document is not SQL NULL")
	assert.Equal(t, "failed", got.Status)
	require.NotNil(t, got.StartTime)
	assert.True(t, got.StartTime.Equal(start))
	require.NotNil(t, got.EndTime)
	assert.True(t, got.EndTime.Equal(end))
	assert.False(t, got.ServerReceivedAt.IsZero())
	assert.False(t, got.CreatedAt.IsZero())
	assert.False(t, got.UpdatedAt.IsZero())
	assert.NotNil(t, got.Version)

	assert.Equal(t, testutil.Int64Ptr(90_000), got.DurationMs)
	assert.Equal(t, testutil.Int32Ptr(1), got.TotalSpans)
	assert.Equal(t, testutil.Ptr(0.25), got.TotalCost)
	assert.Equal(t, int64(10), got.TotalTokensIn)
	assert.Equal(t, int64(20), got.TotalTokensOut)
	assert.Equal(t, testutil.Int32Ptr(1), got.ErrorCount)

	assert.Equal(t, &runID, got.EngineRunID)
	assert.Equal(t, &parentRunID, got.EngineParentRunID)
	assert.Equal(t, &rootRunID, got.EngineRootRunID)
	assert.Equal(t, testutil.StrPtr("charge-card"), got.EngineChildKey)
	assert.Equal(t, testutil.Int32Ptr(2), got.EngineChildDepth)
	assert.Equal(t, testutil.StrPtr("instance-1"), got.EngineInstanceKey)
	assert.Equal(t, testutil.StrPtr("checkout"), got.EngineDefinitionName)
	assert.Equal(t, testutil.StrPtr("v1"), got.EngineDefinitionVersion)
	assert.Equal(t, testutil.StrPtr("failed"), got.EngineRunStatus)
	assert.JSONEq(t, `{"step":"pay"}`, string(got.EngineCustomStatus))
	assert.JSONEq(t, `{"kind":"timer"}`, string(got.EngineWaitState))
	assert.Equal(t, testutil.Int64Ptr(3), got.EnginePendingActivityTasks)
	assert.Equal(t, testutil.Int64Ptr(4), got.EnginePendingInboxItems)
	assert.Equal(t, testutil.StrPtr("up_to_date"), got.EngineProjectionState)
	assert.Equal(t, testutil.Int64Ptr(7), got.EngineLatestHistoryID)
	assert.Equal(t, testutil.Int64Ptr(6), got.EngineLastProjectedHistoryID)
	require.NotNil(t, got.EngineProjectionUpdatedAt)
	assert.True(t, got.EngineProjectionUpdatedAt.Equal(end))

	listed, err := s.ListTraces(ctx, store.BoundScope(projectID), 10, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, got, listed[0])

	bySession, err := s.ListTracesBySession(ctx, store.BoundScope(projectID), session.ID, 10, 0, store.SortDirectionAsc)
	require.NoError(t, err)
	require.Len(t, bySession, 1)
	assert.Equal(t, got, bySession[0])

	filtered, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: store.BoundScope(projectID), EngineOnly: true, Limit: 10})
	require.NoError(t, err)
	require.Len(t, filtered.Traces, 1)
	assert.Equal(t, got, filtered.Traces[0])
}

func TestListTracesFiltered_SearchIncludesSessionIdentityAndUsesRanking(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	base := time.Date(2026, 3, 12, 12, 0, 0, 0, time.UTC)

	nameMatchSession, err := q.CreateSession(ctx, platform.CreateSessionParams{
		ProjectID:  projectID,
		ExternalID: "conv-name-match",
	})
	require.NoError(t, err)

	spanMatchSession, err := q.CreateSession(ctx, platform.CreateSessionParams{
		ProjectID:  projectID,
		ExternalID: "conv-span-match",
	})
	require.NoError(t, err)

	nameMatchTrace, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: testutil.PgtypeUUID(nameMatchSession.ID),
		TraceID:   "trace-name-match",
		Name:      testutil.StrPtr("checkout"),
		Status:    "completed",
		StartTime: testutil.PgtypeTimestamptz(base),
	})
	require.NoError(t, err)

	spanMatchTrace, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: testutil.PgtypeUUID(spanMatchSession.ID),
		TraceID:   "trace-span-match",
		Name:      testutil.StrPtr("background work"),
		Status:    "completed",
		StartTime: testutil.PgtypeTimestamptz(base.Add(2 * time.Hour)),
	})
	require.NoError(t, err)

	_, err = q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   spanMatchTrace.ID,
		SpanID:    "span-checkout",
		Name:      "checkout",
		Type:      "tool",
		Status:    "completed",
		Level:     "default",
		StartTime: base.Add(2 * time.Hour),
		TotalCost: testutil.PgtypeNumericFromFloat64(0),
	})
	require.NoError(t, err)

	result, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:   store.BoundScope(projectID),
		Query:   "checkout",
		SortDir: store.SortDirectionAsc,
		Limit:   10,
		Offset:  0,
	})
	require.NoError(t, err)
	require.Len(t, result.Traces, 2)

	assert.Equal(t, nameMatchTrace.ID, result.Traces[0].ID, "trace-name match should rank ahead of span-only match")
	assert.Equal(t, spanMatchTrace.ID, result.Traces[1].ID)
	require.NotNil(t, result.Traces[0].SessionExternalID)
	require.NotNil(t, result.Traces[1].SessionExternalID)
	assert.Equal(t, nameMatchSession.ExternalID, *result.Traces[0].SessionExternalID)
	assert.Equal(t, spanMatchSession.ExternalID, *result.Traces[1].SessionExternalID)
	assert.Equal(t, int64(2), result.Total)
}

func TestListTraces_PaginationRemainsStableWhenTimestampsTie(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	session, err := q.CreateSession(ctx, platform.CreateSessionParams{
		ProjectID:  projectID,
		ExternalID: "conv-stable-order",
	})
	require.NoError(t, err)

	tiedStart := time.Date(2026, 3, 12, 15, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		_, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
			ProjectID: projectID,
			SessionID: testutil.PgtypeUUID(session.ID),
			TraceID:   fmt.Sprintf("trace-tied-%d", i),
			Name:      testutil.StrPtr(fmt.Sprintf("Trace %d", i)),
			Status:    "completed",
			StartTime: testutil.PgtypeTimestamptz(tiedStart),
		})
		require.NoError(t, err)
	}

	fullDescending, err := s.ListTraces(ctx, store.BoundScope(projectID), 10, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	firstDescendingPage, err := s.ListTraces(ctx, store.BoundScope(projectID), 2, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	secondDescendingPage, err := s.ListTraces(ctx, store.BoundScope(projectID), 2, 2, store.SortDirectionDesc)
	require.NoError(t, err)
	assertStableTracePagination(t, fullDescending, firstDescendingPage, secondDescendingPage)

	fullAscending, err := s.ListTraces(ctx, store.BoundScope(projectID), 10, 0, store.SortDirectionAsc)
	require.NoError(t, err)
	firstAscendingPage, err := s.ListTraces(ctx, store.BoundScope(projectID), 2, 0, store.SortDirectionAsc)
	require.NoError(t, err)
	secondAscendingPage, err := s.ListTraces(ctx, store.BoundScope(projectID), 2, 2, store.SortDirectionAsc)
	require.NoError(t, err)
	assertStableTracePagination(t, fullAscending, firstAscendingPage, secondAscendingPage)

	fullSessionDescending, err := s.ListTracesBySession(ctx, store.BoundScope(projectID), session.ID, 10, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	firstSessionDescendingPage, err := s.ListTracesBySession(ctx, store.BoundScope(projectID), session.ID, 2, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	secondSessionDescendingPage, err := s.ListTracesBySession(ctx, store.BoundScope(projectID), session.ID, 2, 2, store.SortDirectionDesc)
	require.NoError(t, err)
	assertStableTracePagination(t, fullSessionDescending, firstSessionDescendingPage, secondSessionDescendingPage)

	fullSessionAscending, err := s.ListTracesBySession(ctx, store.BoundScope(projectID), session.ID, 10, 0, store.SortDirectionAsc)
	require.NoError(t, err)
	firstSessionAscendingPage, err := s.ListTracesBySession(ctx, store.BoundScope(projectID), session.ID, 2, 0, store.SortDirectionAsc)
	require.NoError(t, err)
	secondSessionAscendingPage, err := s.ListTracesBySession(ctx, store.BoundScope(projectID), session.ID, 2, 2, store.SortDirectionAsc)
	require.NoError(t, err)
	assertStableTracePagination(t, fullSessionAscending, firstSessionAscendingPage, secondSessionAscendingPage)
}

func TestListTracesFiltered_SearchPaginationRemainsStableWhenSortKeysTie(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	tiedStart := time.Date(2026, 3, 12, 18, 0, 0, 0, time.UTC)

	for i := 0; i < 4; i++ {
		_, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
			ProjectID: projectID,
			TraceID:   fmt.Sprintf("trace-search-tied-%d", i),
			Name:      testutil.StrPtr("checkout"),
			Status:    "completed",
			StartTime: testutil.PgtypeTimestamptz(tiedStart),
		})
		require.NoError(t, err)
	}

	fullResult, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Query:  "checkout",
		Limit:  10,
		Offset: 0,
	})
	require.NoError(t, err)
	firstPageResult, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Query:  "checkout",
		Limit:  2,
		Offset: 0,
	})
	require.NoError(t, err)
	secondPageResult, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:  store.BoundScope(projectID),
		Query:  "checkout",
		Limit:  2,
		Offset: 2,
	})
	require.NoError(t, err)

	assertStableTracePagination(t, fullResult.Traces, firstPageResult.Traces, secondPageResult.Traces)
	assert.Equal(t, int64(4), fullResult.Total)
}

func assertStableTracePagination(t *testing.T, full []store.TraceRead, pages ...[]store.TraceRead) {
	t.Helper()

	var combined []string
	seen := make(map[string]struct{}, len(full))
	for _, page := range pages {
		for _, trace := range page {
			traceID := trace.ID.String()
			if _, exists := seen[traceID]; exists {
				t.Fatalf("duplicate trace returned across pages: %s", traceID)
			}
			seen[traceID] = struct{}{}
			combined = append(combined, traceID)
		}
	}

	assert.Equal(t, traceIDStrings(full), combined)
	assert.Len(t, seen, len(full))
}

func traceIDStrings(traces []store.TraceRead) []string {
	ids := make([]string, len(traces))
	for i := range traces {
		ids[i] = traces[i].ID.String()
	}
	return ids
}
