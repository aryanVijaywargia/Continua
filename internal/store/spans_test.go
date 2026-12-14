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
	"github.com/continua-ai/continua/internal/testutil"
)

// The records of one span merge their times out of order: the earliest start, the
// latest end, and a duration from the two (specs/idempotency/spec.md).

var spanT1 = time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)

// spanFromRecords writes records of one span in order, each as its own batch, and
// reads the merged span back. A record without a start time has the zero time, which
// the merge treats as none.
func spanFromRecords(t *testing.T, records ...store.UpsertSpanParams) store.SpanSummary {
	t.Helper()
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	traceID := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "trace-span-merge"}).ID
	for _, record := range records {
		record.ProjectID, record.TraceID, record.SpanID = projectID, traceID, "span-1"
		record.Type, record.Status, record.Level = "default", "running", "default"
		testutil.UpsertSpan(t, s, &record)
	}
	spans, err := s.ListSpanSummariesByTrace(context.Background(), store.BoundScope(projectID), traceID)
	require.NoError(t, err)
	require.Len(t, spans, 1)
	return spans[0]
}

func TestUpsertSpan_EndTimeArriveBeforeStartTime(t *testing.T) {
	t2 := spanT1.Add(time.Hour)
	span := spanFromRecords(t,
		store.UpsertSpanParams{Name: "test-span", EndTime: &t2},
		store.UpsertSpanParams{Name: "test-span", StartTime: spanT1},
	)
	assert.True(t, span.StartTime.Equal(spanT1), "start_time should be T1, got %v", span.StartTime)
	require.NotNil(t, span.EndTime)
	assert.True(t, span.EndTime.Equal(t2), "end_time should be T2, got %v", span.EndTime)
}

func TestUpsertSpan_StartTimeArriveBeforeEndTime(t *testing.T) {
	t2 := spanT1.Add(time.Hour)
	span := spanFromRecords(t,
		store.UpsertSpanParams{Name: "test-span", StartTime: spanT1},
		store.UpsertSpanParams{Name: "test-span", EndTime: &t2},
	)
	assert.True(t, span.StartTime.Equal(spanT1), "start_time should be T1, got %v", span.StartTime)
	require.NotNil(t, span.EndTime)
	assert.True(t, span.EndTime.Equal(t2), "end_time should be T2, got %v", span.EndTime)
}

func TestUpsertSpan_EarlierStartTimeReplacesLater(t *testing.T) {
	span := spanFromRecords(t,
		store.UpsertSpanParams{Name: "test-span", StartTime: spanT1.Add(time.Hour)},
		store.UpsertSpanParams{Name: "test-span", StartTime: spanT1},
	)
	assert.True(t, span.StartTime.Equal(spanT1), "start_time should be T1 (earlier), got %v", span.StartTime)
}

func TestUpsertSpan_LaterEndTimeReplacesEarlier(t *testing.T) {
	t1, t2 := spanT1.Add(time.Hour), spanT1.Add(2*time.Hour)
	span := spanFromRecords(t,
		store.UpsertSpanParams{Name: "test-span", StartTime: spanT1, EndTime: &t1},
		store.UpsertSpanParams{Name: "test-span", StartTime: spanT1, EndTime: &t2},
	)
	require.NotNil(t, span.EndTime)
	assert.True(t, span.EndTime.Equal(t2), "end_time should be T2 (later), got %v", span.EndTime)
}

func TestUpsertSpan_NullTimestampDoesNotOverwrite(t *testing.T) {
	span := spanFromRecords(t,
		store.UpsertSpanParams{Name: "test-span", StartTime: spanT1},
		store.UpsertSpanParams{Name: "updated-span-name"},
	)
	assert.True(t, span.StartTime.Equal(spanT1), "start_time should be retained when the update has none, got %v", span.StartTime)
	assert.Equal(t, "updated-span-name", span.Name)
}

func TestUpsertSpan_DurationRecomputedWhenEarlierStartArrives(t *testing.T) {
	t2, t3 := spanT1.Add(time.Hour), spanT1.Add(2*time.Hour)
	span := spanFromRecords(t,
		store.UpsertSpanParams{Name: "test-span", StartTime: t2},
		store.UpsertSpanParams{Name: "test-span", EndTime: &t3},
		store.UpsertSpanParams{Name: "test-span", StartTime: spanT1},
	)
	assert.Equal(t, testutil.Int64Ptr(t3.Sub(spanT1).Milliseconds()), span.DurationMs,
		"duration_ms should be recomputed from the earliest start and the latest end")
}

// A span written through Tx.UpsertSpan reads back field for field through
// ListSpanSummariesByTrace and GetSpanPayload. One record is enough for duration_ms: the
// insert writes it, not only the merge of a second record (#552).
func TestSpanReadsAndWrites_ConvertEveryColumn(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()

	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "trace-span-columns"}).ID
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
	testutil.UpsertSpan(t, s, &record)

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

	payload, err := s.GetSpanPayload(ctx, store.BoundScope(projectID), trace, got.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"amount":12}`, string(payload.Input))
	assert.Equal(t, "null", string(payload.Output))
	assert.JSONEq(t, `{"attempt":2}`, string(payload.Metadata))
}

// Metadata sent in a later record merges into a span or trace whose first record had
// none: a stored NULL merges as {} (#552). Before, Postgres computed `NULL || x`, which
// is NULL, and dropped the metadata of every later record.
func TestUpsert_MetadataMergesIntoARecordThatHadNone(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)

	traceRecord := store.UpsertTraceParams{ProjectID: projectID, TraceID: "trace-metadata"}
	trace := testutil.UpsertTrace(t, s, &traceRecord).ID
	spanRecord := store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace, SpanID: "span-1", Name: "op",
		Type: "llm", Status: "running", Level: "default", StartTime: spanT1,
	}
	testutil.UpsertSpan(t, s, &spanRecord)

	for _, metadata := range []string{`{"a":1}`, `{"b":2}`} {
		traceRecord.Metadata = json.RawMessage(metadata)
		testutil.UpsertTrace(t, s, &traceRecord)
		spanRecord.Metadata = json.RawMessage(metadata)
		testutil.UpsertSpan(t, s, &spanRecord)
	}

	read, err := s.GetTrace(ctx, scope, trace)
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1,"b":2}`, string(read.Metadata))
	spans, err := s.ListSpanSummariesByTrace(ctx, scope, trace)
	require.NoError(t, err)
	require.Len(t, spans, 1)
	payload, err := s.GetSpanPayload(ctx, scope, trace, spans[0].ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1,"b":2}`, string(payload.Metadata))
}
