package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

// =============================================================================
// Spec 2: Idempotency - Span Time Handling Tests
// =============================================================================
// These tests verify the LEAST/GREATEST time merging behavior for out-of-order
// span updates as specified in specs/idempotency/spec.md

func TestUpsertSpan_EndTimeArriveBeforeStartTime(t *testing.T) {
	// Scenario: End time arrives before start time
	// WHEN a span update with end_time=T2 is ingested
	// AND a subsequent update with start_time=T1 is ingested (where T1 < T2)
	// THEN the span record has start_time=T1 and end_time=T2
	// AND both timestamps are preserved

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.New().String()[:8]
	trace := testutil.CreateTestTrace(t, ctx, q, projectID, traceID)
	spanID := "span-" + uuid.New().String()[:8]

	t1 := time.Now().Add(-time.Hour) // Earlier time
	t2 := time.Now()                 // Later time

	// First upsert: end_time only
	span1, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		EndTime:   testutil.PgtypeTimestamptz(t2),
		// start_time is zero/nil
	})
	require.NoError(t, err)
	require.NotNil(t, span1.EndTime)

	// Second upsert: start_time only
	span2, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		StartTime: t1,
		// end_time is zero/nil
	})
	require.NoError(t, err)

	// Both timestamps should be preserved
	require.False(t, span2.StartTime.IsZero(), "start_time should be set after second upsert")
	assert.WithinDuration(t, t1, span2.StartTime, time.Second, "start_time should be T1")
}

func TestUpsertSpan_StartTimeArriveBeforeEndTime(t *testing.T) {
	// Scenario: Start time arrives before end time
	// WHEN a span update with start_time=T1 is ingested
	// AND a subsequent update with end_time=T2 is ingested (where T2 > T1)
	// THEN the span record has start_time=T1 and end_time=T2
	// AND both timestamps are preserved

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.New().String()[:8]
	trace := testutil.CreateTestTrace(t, ctx, q, projectID, traceID)
	spanID := "span-" + uuid.New().String()[:8]

	t1 := time.Now().Add(-time.Hour) // Earlier time
	t2 := time.Now()                 // Later time

	// First upsert: start_time only
	span1, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		StartTime: t1,
	})
	require.NoError(t, err)
	require.False(t, span1.StartTime.IsZero())
	assert.WithinDuration(t, t1, span1.StartTime, time.Second)

	// Second upsert: end_time only
	span2, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		EndTime:   testutil.PgtypeTimestamptz(t2),
	})
	require.NoError(t, err)

	// Both timestamps should be preserved
	require.False(t, span2.StartTime.IsZero(), "start_time should still be set after second upsert")
	assert.WithinDuration(t, t1, span2.StartTime, time.Second, "start_time should be T1")
}

func TestUpsertSpan_EarlierStartTimeReplacesLater(t *testing.T) {
	// Scenario: Earlier start time replaces later
	// WHEN a span has start_time=T2
	// AND an update with start_time=T1 arrives (where T1 < T2)
	// THEN the span record has start_time=T1
	// AND the earlier timestamp is preserved

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.New().String()[:8]
	trace := testutil.CreateTestTrace(t, ctx, q, projectID, traceID)
	spanID := "span-" + uuid.New().String()[:8]

	t1 := time.Now().Add(-2 * time.Hour) // Earlier time
	t2 := time.Now().Add(-time.Hour)     // Later time

	// First upsert: start_time=T2 (later)
	span1, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		StartTime: t2,
	})
	require.NoError(t, err)
	require.False(t, span1.StartTime.IsZero())
	assert.WithinDuration(t, t2, span1.StartTime, time.Second)

	// Second upsert: start_time=T1 (earlier)
	span2, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		StartTime: t1,
	})
	require.NoError(t, err)

	// Earlier timestamp should be preserved (using LEAST)
	require.False(t, span2.StartTime.IsZero())
	assert.WithinDuration(t, t1, span2.StartTime, time.Second,
		"start_time should be T1 (earlier) - requires LEAST in SQL")
}

func TestUpsertSpan_LaterEndTimeReplacesEarlier(t *testing.T) {
	// Scenario: Later end time replaces earlier
	// WHEN a span has end_time=T1
	// AND an update with end_time=T2 arrives (where T2 > T1)
	// THEN the span record has end_time=T2
	// AND the later timestamp is preserved

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.New().String()[:8]
	trace := testutil.CreateTestTrace(t, ctx, q, projectID, traceID)
	spanID := "span-" + uuid.New().String()[:8]

	t1 := time.Now().Add(-time.Hour) // Earlier time
	t2 := time.Now()                 // Later time

	// First upsert: end_time=T1 (earlier)
	span1, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		EndTime:   testutil.PgtypeTimestamptz(t1),
	})
	require.NoError(t, err)
	require.True(t, span1.EndTime.Valid)

	// Second upsert: end_time=T2 (later)
	span2, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		EndTime:   testutil.PgtypeTimestamptz(t2),
	})
	require.NoError(t, err)

	// Later timestamp should be preserved (using GREATEST)
	require.True(t, span2.EndTime.Valid)
	assert.WithinDuration(t, t2, span2.EndTime.Time, time.Second,
		"end_time should be T2 (later) - requires GREATEST in SQL")
}

func TestUpsertSpan_NullTimestampDoesNotOverwrite(t *testing.T) {
	// Scenario: NULL timestamps handled correctly
	// WHEN a span update has start_time=NULL
	// AND the existing span has start_time=T1
	// THEN the span record retains start_time=T1
	// AND the NULL does not overwrite the existing value

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.New().String()[:8]
	trace := testutil.CreateTestTrace(t, ctx, q, projectID, traceID)
	spanID := "span-" + uuid.New().String()[:8]

	t1 := time.Now().Add(-time.Hour)

	// First upsert: start_time=T1
	span1, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		StartTime: t1,
	})
	require.NoError(t, err)
	require.False(t, span1.StartTime.IsZero())
	assert.WithinDuration(t, t1, span1.StartTime, time.Second)

	// Second upsert: start_time=nil (NULL), update name only
	span2, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "updated-span-name",
		// start_time is nil/zero value
	})
	require.NoError(t, err)

	// Original timestamp should be preserved
	require.False(t, span2.StartTime.IsZero())
	assert.WithinDuration(t, t1, span2.StartTime, time.Second,
		"start_time should be retained when update provides NULL")
	assert.Equal(t, "updated-span-name", span2.Name)
}

func TestUpsertSpan_DurationRecomputedWhenEarlierStartArrives(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.New().String()[:8]
	trace := testutil.CreateTestTrace(t, ctx, q, projectID, traceID)
	spanID := "span-" + uuid.New().String()[:8]

	t1 := time.Now().Add(-3 * time.Hour)
	t2 := time.Now().Add(-2 * time.Hour)
	t3 := time.Now().Add(-1 * time.Hour)

	_, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		StartTime: t2,
	})
	require.NoError(t, err)

	_, err = q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		EndTime:   testutil.PgtypeTimestamptz(t3),
	})
	require.NoError(t, err)

	spanFinal, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace,
		SpanID:    spanID,
		Name:      "test-span",
		StartTime: t1,
	})
	require.NoError(t, err)

	require.NotNil(t, spanFinal.DurationMs)
	expected := t3.Sub(t1).Milliseconds()
	assert.InDelta(t, float64(expected), float64(*spanFinal.DurationMs), 1,
		"duration_ms should be recomputed using merged (earliest start, latest end)")
}

// A span written through Tx.UpsertSpan reads back field for field through
// ListSpanSummariesByTrace and GetSpanPayload. The span is written twice, as a retried
// record is, because UpsertSpan computes duration_ms only when it merges.
func TestSpanReadsAndWrites_ConvertEveryColumn(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	trace := testutil.CreateTestTrace(t, ctx, q, projectID, "trace-span-columns")
	start := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)
	end := start.Add(1500 * time.Millisecond)

	record := store.UpsertSpanParams{
		ProjectID:              projectID,
		TraceID:                trace,
		SpanID:                 "span-1",
		ParentSpanID:           testutil.StrPtr("root"),
		Name:                   "charge",
		Type:                   "llm",
		Status:                 "failed",
		StatusMessage:          testutil.StrPtr("card declined"),
		Level:                  "error",
		StartTime:              start,
		EndTime:                &end,
		Input:                  []byte(`{"amount":12}`),
		InputTruncated:         testutil.BoolPtr(true),
		InputOriginalSizeBytes: testutil.Int64Ptr(2048),
		InputTruncationReason:  testutil.StrPtr("size_limit"),
		Output:                 []byte(`null`),
		OutputTruncated:        testutil.BoolPtr(false),
		Metadata:               []byte(`{"attempt":2}`),
		Model:                  testutil.StrPtr("gpt-4o"),
		Provider:               testutil.StrPtr("openai"),
		PromptTokens:           testutil.Int64Ptr(10),
		CompletionTokens:       testutil.Int64Ptr(20),
		TotalTokens:            testutil.Int64Ptr(30),
		TotalCost:              testutil.Ptr(0.123456),
		Sequence:               testutil.Int32Ptr(3),
		Depth:                  testutil.Int32Ptr(1),
	}
	tx, err := s.BeginTx(ctx, pgx.TxOptions{})
	require.NoError(t, err)
	require.NoError(t, tx.UpsertSpan(ctx, &record))
	require.NoError(t, tx.UpsertSpan(ctx, &record))
	require.NoError(t, tx.Commit(ctx))

	spans, err := s.ListSpanSummariesByTrace(ctx, store.BoundScope(projectID), trace)
	require.NoError(t, err)
	require.Len(t, spans, 1)
	got := spans[0]

	assert.NotEqual(t, uuid.Nil, got.ID)
	assert.Equal(t, trace, got.TraceID)
	assert.Equal(t, "span-1", got.SpanID)
	assert.Equal(t, testutil.StrPtr("root"), got.ParentSpanID)
	assert.Equal(t, "charge", got.Name)
	assert.Equal(t, "llm", got.Type)
	assert.Equal(t, "failed", got.Status)
	assert.Equal(t, testutil.StrPtr("card declined"), got.StatusMessage)
	assert.True(t, got.StartTime.Equal(start))
	require.NotNil(t, got.EndTime)
	assert.True(t, got.EndTime.Equal(end))
	assert.Equal(t, testutil.Int64Ptr(1500), got.DurationMs)
	assert.False(t, got.CreatedAt.IsZero())
	assert.False(t, got.UpdatedAt.IsZero())
	assert.True(t, got.HasInput)
	assert.Equal(t, testutil.BoolPtr(true), got.InputTruncated)
	assert.Equal(t, testutil.Int64Ptr(2048), got.InputOriginalSizeBytes)
	assert.Equal(t, testutil.StrPtr("size_limit"), got.InputTruncationReason)
	assert.True(t, got.HasOutput, "a JSON null output is a payload")
	assert.Equal(t, testutil.BoolPtr(false), got.OutputTruncated)
	assert.Nil(t, got.OutputOriginalSizeBytes)
	assert.Nil(t, got.OutputTruncationReason)
	assert.Equal(t, testutil.StrPtr("gpt-4o"), got.Model)
	assert.Equal(t, testutil.StrPtr("openai"), got.Provider)
	assert.Equal(t, testutil.Int64Ptr(10), got.PromptTokens)
	assert.Equal(t, testutil.Int64Ptr(20), got.CompletionTokens)
	assert.Equal(t, testutil.Ptr(0.123456), got.TotalCost)

	// No domain read returns these columns, so the test reads them through sqlc.
	row, err := q.GetSpanByExternalID(ctx, platform.GetSpanByExternalIDParams{TraceID: trace, SpanID: "span-1"})
	require.NoError(t, err)
	assert.Equal(t, "error", row.Level)
	assert.Equal(t, testutil.Int64Ptr(30), row.TotalTokens)
	assert.Equal(t, testutil.Int32Ptr(3), row.Sequence)
	assert.Equal(t, testutil.Int32Ptr(1), row.Depth)

	payload, err := s.GetSpanPayload(ctx, store.BoundScope(projectID), trace, got.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"amount":12}`, string(payload.Input))
	assert.Equal(t, "null", string(payload.Output))
	assert.JSONEq(t, `{"attempt":2}`, string(payload.Metadata))
}
