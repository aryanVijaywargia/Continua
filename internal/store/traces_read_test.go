package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

func TestListTraces_SortDirectionAndSessionIdentity(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "conv-123", store.SessionContextParams{})

	older := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)
	newer := older.Add(2 * time.Hour)

	traceWithSession := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: &session.ID,
		TraceID:   "trace-with-session",
		Name:      testutil.StrPtr("Trace With Session"),
		Status:    "completed",
		StartTime: testutil.Ptr(older),
	})

	traceWithoutSession := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-without-session",
		Name:      testutil.StrPtr("Trace Without Session"),
		Status:    "completed",
		StartTime: testutil.Ptr(newer),
	})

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

func TestListTracesFiltered_SearchIncludesSessionIdentityAndUsesRanking(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	base := time.Date(2026, 3, 12, 12, 0, 0, 0, time.UTC)

	nameMatchSession := testutil.UpsertSession(t, s, projectID, "conv-name-match", store.SessionContextParams{})
	spanMatchSession := testutil.UpsertSession(t, s, projectID, "conv-span-match", store.SessionContextParams{})

	nameMatchTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: &nameMatchSession.ID,
		TraceID:   "trace-name-match",
		Name:      testutil.StrPtr("checkout"),
		Status:    "completed",
		StartTime: testutil.Ptr(base),
	})

	spanMatchTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: &spanMatchSession.ID,
		TraceID:   "trace-span-match",
		Name:      testutil.StrPtr("background work"),
		Status:    "completed",
		StartTime: testutil.Ptr(base.Add(2 * time.Hour)),
	})

	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   spanMatchTrace.ID,
		SpanID:    "span-checkout",
		Name:      "checkout",
		Type:      "tool",
		Status:    "completed",
		Level:     "default",
		StartTime: base.Add(2 * time.Hour),
	})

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
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "conv-stable-order", store.SessionContextParams{})

	tiedStart := time.Date(2026, 3, 12, 15, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID,
			SessionID: &session.ID,
			TraceID:   fmt.Sprintf("trace-tied-%d", i),
			Name:      testutil.StrPtr(fmt.Sprintf("Trace %d", i)),
			Status:    "completed",
			StartTime: testutil.Ptr(tiedStart),
		})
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
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	tiedStart := time.Date(2026, 3, 12, 18, 0, 0, 0, time.UTC)

	for i := 0; i < 4; i++ {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID,
			TraceID:   fmt.Sprintf("trace-search-tied-%d", i),
			Name:      testutil.StrPtr("checkout"),
			Status:    "completed",
			StartTime: testutil.Ptr(tiedStart),
		})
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

// Every trace read returns the payload truncation state that the upsert wrote (#382).
func TestTraceReads_ReturnPayloadTruncation(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)
	written := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID, TraceID: "truncated", Name: testutil.Ptr("truncated"),
		Input: json.RawMessage(`{"_truncated":true}`), InputTruncated: testutil.Ptr(true),
		InputOriginalSizeBytes: testutil.Ptr[int64](70_000), InputTruncationReason: testutil.Ptr("size_limit"),
		Output: json.RawMessage(`"small"`), OutputTruncated: testutil.Ptr(false),
	})

	read, err := s.GetTrace(ctx, scope, written.ID)
	require.NoError(t, err)
	listed, err := s.ListTraces(ctx, scope, 10, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	filtered, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: scope, Query: "truncated", Limit: 10})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Len(t, filtered.Traces, 1)
	for name, trace := range map[string]store.Trace{
		"upsert": written, "get": read.Trace, "list": listed[0].Trace, "filtered list": filtered.Traces[0].Trace,
	} {
		assert.Equal(t, testutil.Ptr(true), trace.InputTruncated, name)
		assert.Equal(t, testutil.Ptr[int64](70_000), trace.InputOriginalSizeBytes, name)
		assert.Equal(t, testutil.Ptr("size_limit"), trace.InputTruncationReason, name)
		assert.Equal(t, testutil.Ptr(false), trace.OutputTruncated, name)
		assert.Nil(t, trace.OutputOriginalSizeBytes, name)
		assert.Nil(t, trace.OutputTruncationReason, name)
	}
}
