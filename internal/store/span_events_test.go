package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// An event written through Tx.InsertSpanEvent reads back field for field through
// ListSpanEventsByTrace, and an unset column reads back as nil.
func TestSpanEventReadsAndWrites_ConvertEveryColumn(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()

	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "trace-event-columns"}).ID
	eventTs := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)

	full := store.InsertSpanEventParams{
		ProjectID:         projectID,
		TraceID:           trace,
		SpanID:            "span-1",
		EventType:         "decision",
		Level:             "warn",
		EventTs:           &eventTs,
		Sequence:          testutil.Int32Ptr(2),
		Message:           testutil.StrPtr("chose retry"),
		Payload:           []byte(`{"step":1}`),
		Truncated:         testutil.BoolPtr(true),
		OriginalSizeBytes: testutil.Int64Ptr(4096),
		TruncationReason:  testutil.StrPtr("size_limit"),
		IdempotencyKey:    testutil.StrPtr("event-1"),
	}
	var fullID, minimalID, duplicateID uuid.UUID
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) (err error) {
		if fullID, err = tx.InsertSpanEvent(ctx, &full); err != nil {
			return err
		}
		if minimalID, err = tx.InsertSpanEvent(ctx, &store.InsertSpanEventParams{
			ProjectID: projectID,
			TraceID:   trace,
			SpanID:    "span-1",
			EventType: "log",
			Level:     "info",
		}); err != nil {
			return err
		}
		duplicateID, err = tx.InsertSpanEvent(ctx, &full)
		return err
	}))
	assert.Equal(t, uuid.Nil, duplicateID, "a repeated idempotency key stores nothing")

	events, err := s.ListSpanEventsByTrace(ctx, store.BoundScope(projectID), trace)
	require.NoError(t, err)
	require.Len(t, events, 2)

	got := events[0]
	assert.Equal(t, fullID, got.ID)
	assert.Equal(t, projectID, got.ProjectID)
	assert.Equal(t, trace, got.TraceID)
	assert.Equal(t, "span-1", got.SpanID)
	assert.Equal(t, "decision", got.EventType)
	assert.Equal(t, "warn", got.Level)
	require.NotNil(t, got.EventTs)
	assert.True(t, got.EventTs.Equal(eventTs))
	assert.False(t, got.ServerIngestedAt.IsZero())
	assert.Equal(t, testutil.Int32Ptr(2), got.Sequence)
	assert.Equal(t, testutil.StrPtr("chose retry"), got.Message)
	assert.JSONEq(t, `{"step":1}`, string(got.Payload))
	assert.Equal(t, testutil.BoolPtr(true), got.Truncated)
	assert.Equal(t, testutil.Int64Ptr(4096), got.OriginalSizeBytes)
	assert.Equal(t, testutil.StrPtr("size_limit"), got.TruncationReason)
	assert.Equal(t, testutil.StrPtr("event-1"), got.IdempotencyKey)
	assert.False(t, got.CreatedAt.IsZero())

	minimal := events[1]
	assert.Equal(t, minimalID, minimal.ID)
	assert.Nil(t, minimal.EventTs)
	assert.Nil(t, minimal.Sequence)
	assert.Nil(t, minimal.Message)
	assert.Nil(t, minimal.Payload)
	assert.Nil(t, minimal.Truncated)
	assert.Nil(t, minimal.OriginalSizeBytes)
	assert.Nil(t, minimal.TruncationReason)
	assert.Nil(t, minimal.IdempotencyKey)
}
