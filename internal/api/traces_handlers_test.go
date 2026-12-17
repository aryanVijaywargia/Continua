package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestGetTraceEvents_MergesOrdersAndIncludesOrphans(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	base := time.Date(2026, 3, 7, 10, 0, 0, 0, time.UTC)
	trace := createTimelineTrace(t, s, projectID, "completed", base, testutil.Ptr(base.Add(6*time.Second)))

	createTimelineSpan(t, s, projectID, trace.ID, "alpha", "Alpha Span", "completed", base.Add(time.Second), testutil.Ptr(base.Add(2*time.Second)))
	createTimelineSpan(t, s, projectID, trace.ID, "beta", "Beta Span", "error", base.Add(4*time.Second), testutil.Ptr(base.Add(5*time.Second)))

	insertTimelineEvent(
		t, s, projectID, trace.ID, "alpha", "message", "info",
		base.Add(time.Second), testutil.Int32Ptr(1), "alpha message", map[string]any{"step": "alpha-message"},
	)
	insertTimelineEvent(
		t, s, projectID, trace.ID, "alpha", "log", "info",
		base.Add(time.Second), testutil.Int32Ptr(5), "alpha log", map[string]any{"step": "alpha"},
	)
	insertTimelineEvent(
		t, s, projectID, trace.ID, "ghost", "error", "error",
		base.Add(3*time.Second), nil, "ghost error", map[string]any{"kind": "orphan"},
	)

	rec := invokeGetTraceEvents(t, server, projectID, trace.ID, GetTraceEventsParams{})
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[TimelineResponse](t, rec)
	require.Len(t, resp.Events, 7)
	assert.Equal(t, TimelineResponseTraceStatusCOMPLETED, resp.TraceStatus)
	assert.False(t, resp.HasMore)
	assert.Nil(t, resp.NextCursor)
	require.NotNil(t, resp.PollCursor)

	gotTypes := make([]TimelineEventType, len(resp.Events))
	for i := range resp.Events {
		gotTypes[i] = resp.Events[i].EventType
	}
	assert.Equal(t, []TimelineEventType{
		TimelineEventTypeMessage,
		TimelineEventTypeLog,
		TimelineEventTypeSpanStarted,
		TimelineEventTypeSpanCompleted,
		TimelineEventTypeError,
		TimelineEventTypeSpanStarted,
		TimelineEventTypeSpanFailed,
	}, gotTypes)

	require.NotNil(t, resp.Events[0].Sequence)
	require.NotNil(t, resp.Events[1].Sequence)
	assert.Equal(t, int32(1), *resp.Events[0].Sequence)
	assert.Equal(t, int32(5), *resp.Events[1].Sequence)
	assert.Equal(t, Explicit, resp.Events[0].Source, "explicit events should sort before synthetic events on timestamp ties")
	assert.Equal(t, Explicit, resp.Events[1].Source)
	assert.Equal(t, Synthetic, resp.Events[2].Source)
	require.NotNil(t, resp.Events[0].SpanName)
	assert.Equal(t, "Alpha Span", *resp.Events[0].SpanName)
	assert.Nil(t, resp.Events[4].SpanName, "orphan event should not receive a synthesized span name")
	require.NotNil(t, resp.Events[1].Payload)
	assert.Equal(t, "alpha", (*resp.Events[1].Payload)["step"])

	for i := 1; i < len(resp.Events); i++ {
		assert.False(
			t,
			resp.Events[i].Timestamp.Before(resp.Events[i-1].Timestamp),
			"timeline should be sorted by display timestamp",
		)
	}
}

func TestGetTraceEvents_CursorPaginationDoesNotDuplicate(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	base := time.Date(2026, 3, 7, 11, 0, 0, 0, time.UTC)
	trace := createTimelineTrace(t, s, projectID, "running", base, nil)

	createTimelineSpan(t, s, projectID, trace.ID, "alpha", "Alpha Span", "running", base.Add(time.Second), nil)
	createTimelineSpan(t, s, projectID, trace.ID, "beta", "Beta Span", "completed", base.Add(2*time.Second), testutil.Ptr(base.Add(4*time.Second)))

	insertTimelineEvent(
		t, s, projectID, trace.ID, "alpha", "log", "info",
		base.Add(1500*time.Millisecond), testutil.Int32Ptr(1), "alpha info", map[string]any{"step": "one"},
	)
	insertTimelineEvent(
		t, s, projectID, trace.ID, "beta", "metric", "info",
		base.Add(3*time.Second), testutil.Int32Ptr(2), "beta metric", map[string]any{"value": 42},
	)

	full := decodeJSONBody[TimelineResponse](t, invokeGetTraceEvents(
		t, server, projectID, trace.ID, GetTraceEventsParams{Limit: testutil.IntPtr(100)},
	))
	require.Len(t, full.Events, 5)
	assert.Equal(t, TimelineResponseTraceStatusRUNNING, full.TraceStatus)
	require.NotNil(t, full.PollCursor)

	seen := make(map[string]struct{}, len(full.Events))
	var after *string
	var tailCursor *string

	for {
		rec := invokeGetTraceEvents(t, server, projectID, trace.ID, GetTraceEventsParams{
			After: after,
			Limit: testutil.IntPtr(2),
		})
		require.Equal(t, http.StatusOK, rec.Code)

		page := decodeJSONBody[TimelineResponse](t, rec)
		assert.Equal(t, TimelineResponseTraceStatusRUNNING, page.TraceStatus)
		require.NotNil(t, page.PollCursor)
		tailCursor = page.PollCursor

		for _, event := range page.Events {
			if _, exists := seen[event.Id]; exists {
				t.Fatalf("duplicate event returned across pages: %s", event.Id)
			}
			seen[event.Id] = struct{}{}
		}

		if !page.HasMore {
			break
		}

		require.NotNil(t, page.NextCursor)
		after = page.NextCursor
	}

	assert.Len(t, seen, len(full.Events), "paged traversal should visit every event exactly once")
	require.NotNil(t, tailCursor)

	emptyPoll := decodeJSONBody[TimelineResponse](t, invokeGetTraceEvents(
		t, server, projectID, trace.ID, GetTraceEventsParams{
			After: tailCursor,
			Limit: testutil.IntPtr(2),
		},
	))
	assert.Empty(t, emptyPoll.Events)
	assert.False(t, emptyPoll.HasMore)
	require.NotNil(t, emptyPoll.PollCursor)
	assert.Equal(t, *tailCursor, *emptyPoll.PollCursor)

	lateEventID := insertTimelineEvent(
		t, s, projectID, trace.ID, "alpha", "message", "info",
		base.Add(1500*time.Millisecond), testutil.Int32Ptr(0), "late message", map[string]any{"late": true},
	)

	incrementalPoll := decodeJSONBody[TimelineResponse](t, invokeGetTraceEvents(
		t, server, projectID, trace.ID, GetTraceEventsParams{
			After: tailCursor,
			Limit: testutil.IntPtr(2),
		},
	))
	require.Len(t, incrementalPoll.Events, 1)
	assert.Equal(t, lateEventID.String(), incrementalPoll.Events[0].Id)
	require.NotNil(t, incrementalPoll.PollCursor)
	assert.NotEqual(t, *tailCursor, *incrementalPoll.PollCursor)
}

// #330 and #383: a poll keeps delivering, and keeps working, when a span that was created
// before the cursor reaches or changes its terminal state after the cursor moved past it.
func TestGetTraceEvents_PollDeliversLateTerminalStateChanges(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	base := time.Date(2026, 3, 7, 11, 0, 0, 0, time.UTC)
	trace := createTimelineTrace(t, s, projectID, "running", base, nil)
	createTimelineSpan(t, s, projectID, trace.ID, "alpha", "Alpha Span", "running", base.Add(time.Second), nil)
	createTimelineSpan(t, s, projectID, trace.ID, "beta", "Beta Span", "running", base.Add(2*time.Second), nil)

	poll := func(after *string) ([]string, *string) {
		t.Helper()
		rec := invokeGetTraceEvents(t, server, projectID, trace.ID, GetTraceEventsParams{
			After: after,
			Limit: testutil.IntPtr(100),
		})
		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		resp := decodeJSONBody[TimelineResponse](t, rec)
		ids := make([]string, len(resp.Events))
		for i := range resp.Events {
			ids[i] = resp.Events[i].Id
		}
		return ids, resp.PollCursor
	}

	ids, cursor := poll(nil)
	require.Equal(t, []string{"alpha:span_started", "beta:span_started"}, ids)

	// alpha was created before beta, so its created_at sorts before the cursor.
	createTimelineSpan(t, s, projectID, trace.ID, "alpha", "Alpha Span", "completed",
		base.Add(time.Second), testutil.Ptr(base.Add(3*time.Second)))
	ids, cursor = poll(cursor)
	require.Equal(t, []string{"alpha:span_completed"}, ids)

	// The cursor now names alpha:span_completed, an event that stops existing.
	createTimelineSpan(t, s, projectID, trace.ID, "alpha", "Alpha Span", "failed",
		base.Add(time.Second), testutil.Ptr(base.Add(4*time.Second)))
	ids, cursor = poll(cursor)
	require.Equal(t, []string{"alpha:span_failed"}, ids)

	ids, _ = poll(cursor)
	assert.Empty(t, ids)
}

func TestGetTraceEvents_PaginationHandlesMixedKnownAndUnknownEventTypes(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	base := time.Date(2026, 3, 7, 11, 30, 0, 0, time.UTC)
	trace := createTimelineTrace(t, s, projectID, "running", base, nil)

	createTimelineSpan(t, s, projectID, trace.ID, "alpha", "Alpha Span", "running", base.Add(time.Second), nil)
	createTimelineSpan(t, s, projectID, trace.ID, "beta", "Beta Span", "completed", base.Add(2*time.Second), testutil.Ptr(base.Add(5*time.Second)))

	insertTimelineEvent(
		t, s, projectID, trace.ID, "alpha", "effect", "info",
		base.Add(1500*time.Millisecond), testutil.Int32Ptr(1), "effect emitted", map[string]any{"target": "cache"},
	)
	insertTimelineEvent(
		t, s, projectID, trace.ID, "alpha", "wait", "warning",
		base.Add(2500*time.Millisecond), testutil.Int32Ptr(2), "waiting", map[string]any{"reason": "network"},
	)
	insertTimelineEvent(
		t, s, projectID, trace.ID, "beta", "workflow_step", "info",
		base.Add(3*time.Second), testutil.Int32Ptr(3), "workflow step", map[string]any{"phase": "plan"},
	)

	full := decodeJSONBody[TimelineResponse](t, invokeGetTraceEvents(
		t, server, projectID, trace.ID, GetTraceEventsParams{Limit: testutil.IntPtr(100)},
	))
	require.Len(t, full.Events, 6)

	seen := make(map[string]struct{}, len(full.Events))
	var after *string
	var tailCursor *string
	foundDowngradedUnknown := false

	for {
		page := decodeJSONBody[TimelineResponse](t, invokeGetTraceEvents(
			t, server, projectID, trace.ID, GetTraceEventsParams{
				After: after,
				Limit: testutil.IntPtr(2),
			},
		))

		for _, event := range page.Events {
			if _, exists := seen[event.Id]; exists {
				t.Fatalf("duplicate event returned across pages: %s", event.Id)
			}
			seen[event.Id] = struct{}{}

			if event.EventType == TimelineEventTypeCustom {
				require.NotNil(t, event.Payload)
				assert.Equal(t, "workflow_step", (*event.Payload)[originalEventTypePayloadKey])
				foundDowngradedUnknown = true
			}
		}

		require.NotNil(t, page.PollCursor)
		tailCursor = page.PollCursor

		if !page.HasMore {
			break
		}

		require.NotNil(t, page.NextCursor)
		after = page.NextCursor
	}

	assert.Len(t, seen, len(full.Events))
	assert.True(t, foundDowngradedUnknown)
	require.NotNil(t, tailCursor)

	emptyPoll := decodeJSONBody[TimelineResponse](t, invokeGetTraceEvents(
		t, server, projectID, trace.ID, GetTraceEventsParams{
			After: tailCursor,
			Limit: testutil.IntPtr(2),
		},
	))
	assert.Empty(t, emptyPoll.Events)
	assert.False(t, emptyPoll.HasMore)
	require.NotNil(t, emptyPoll.PollCursor)
	assert.Equal(t, *tailCursor, *emptyPoll.PollCursor)

	lateEventID := insertTimelineEvent(
		t, s, projectID, trace.ID, "beta", "workflow_step", "info",
		base.Add(4*time.Second), testutil.Int32Ptr(4), "late workflow step", map[string]any{"phase": "ship"},
	)

	incrementalPoll := decodeJSONBody[TimelineResponse](t, invokeGetTraceEvents(
		t, server, projectID, trace.ID, GetTraceEventsParams{
			After: tailCursor,
			Limit: testutil.IntPtr(2),
		},
	))
	require.Len(t, incrementalPoll.Events, 1)
	assert.Equal(t, lateEventID.String(), incrementalPoll.Events[0].Id)
	assert.Equal(t, TimelineEventTypeCustom, incrementalPoll.Events[0].EventType)
	require.NotNil(t, incrementalPoll.Events[0].Payload)
	assert.Equal(
		t,
		"workflow_step",
		(*incrementalPoll.Events[0].Payload)[originalEventTypePayloadKey],
	)
	require.NotNil(t, incrementalPoll.PollCursor)
	assert.NotEqual(t, *tailCursor, *incrementalPoll.PollCursor)
}

func TestGetTraceEvents_EngineProjectedSemanticEventsUseExistingTimelineContract(t *testing.T) {
	// Only the Postgres engine projector writes the engine columns (#459).
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	base := time.Date(2026, 3, 7, 11, 45, 0, 0, time.UTC)
	trace := createTimelineTrace(t, s, projectID, "running", base, nil)
	runID := uuid.New()

	_, err := pool.Exec(ctx, `
		UPDATE traces
		SET engine_run_id = $2,
		    engine_definition_name = 'checkout',
		    engine_definition_version = 'v1',
		    engine_projection_state = 'up_to_date',
		    engine_projection_updated_at = NOW()
		WHERE id = $1
	`, trace.ID, runID)
	require.NoError(t, err)

	insertTimelineEvent(
		t, s, projectID, trace.ID, "engine:root:"+runID.String(), "effect", "info",
		base.Add(time.Second), testutil.Int32Ptr(11), "scheduled activity", map[string]any{
			"effect_kind":              "activity",
			"has_external_side_effect": true,
			"effect_id":                "activity:send-email",
		},
	)
	insertTimelineEvent(
		t, s, projectID, trace.ID, "engine:root:"+runID.String(), "wait", "info",
		base.Add(2*time.Second), testutil.Int32Ptr(12), "waiting on activity", map[string]any{
			"wait_kind": "activity",
			"phase":     "entered",
			"wait_id":   "activity:send-email",
		},
	)
	insertTimelineEvent(
		t, s, projectID, trace.ID, "engine:root:"+runID.String(), "wait", "info",
		base.Add(3*time.Second), testutil.Int32Ptr(21), "timer entered", map[string]any{
			"wait_kind": "timer",
			"phase":     "entered",
			"wait_id":   "timer:reminder",
		},
	)
	insertTimelineEvent(
		t, s, projectID, trace.ID, "engine:root:"+runID.String(), "wait", "info",
		base.Add(4*time.Second), testutil.Int32Ptr(22), "timer fired", map[string]any{
			"wait_kind":  "timer",
			"phase":      "resolved",
			"wait_id":    "timer:reminder",
			"resolution": "fired",
		},
	)

	rec := invokeGetTraceEvents(t, server, projectID, trace.ID, GetTraceEventsParams{})
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[TimelineResponse](t, rec)
	require.Len(t, resp.Events, 4)
	require.NotNil(t, resp.Engine)
	assert.Equal(t, UpToDate, resp.Engine.ProjectionState)
	assert.Equal(t, []TimelineEventType{
		TimelineEventTypeEffect,
		TimelineEventTypeWait,
		TimelineEventTypeWait,
		TimelineEventTypeWait,
	}, []TimelineEventType{
		resp.Events[0].EventType,
		resp.Events[1].EventType,
		resp.Events[2].EventType,
		resp.Events[3].EventType,
	})
	require.NotNil(t, resp.Events[0].Payload)
	assert.Equal(t, "activity:send-email", (*resp.Events[0].Payload)["effect_id"])
	require.NotNil(t, resp.Events[1].Payload)
	assert.Equal(t, "activity", (*resp.Events[1].Payload)["wait_kind"])
	assert.Equal(t, "entered", (*resp.Events[1].Payload)["phase"])
	require.NotNil(t, resp.Events[3].Payload)
	assert.Equal(t, "fired", (*resp.Events[3].Payload)["resolution"])
}

func TestGetTraceEvents_InvalidCursorReturns400(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(
		t,
		s,
		projectID,
		"running",
		time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC),
		nil,
	)

	rec := invokeGetTraceEvents(t, server, projectID, trace.ID, GetTraceEventsParams{
		After: testutil.StrPtr("not-a-valid-cursor"),
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "invalid_cursor", resp.Code)
}

func TestGetTraceEvents_EmptyTimeline(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(
		t,
		s,
		projectID,
		"running",
		time.Date(2026, 3, 7, 12, 30, 0, 0, time.UTC),
		nil,
	)

	rec := invokeGetTraceEvents(t, server, projectID, trace.ID, GetTraceEventsParams{})
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[TimelineResponse](t, rec)
	assert.Empty(t, resp.Events)
	assert.Equal(t, TimelineResponseTraceStatusRUNNING, resp.TraceStatus)
	assert.False(t, resp.HasMore)
	assert.Nil(t, resp.NextCursor)
	assert.Nil(t, resp.PollCursor)
	assert.Nil(t, resp.Engine)
}

func TestGetTraceEvents_ProjectScopingReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	trace := createTimelineTrace(
		t,
		s,
		projectBID,
		"running",
		time.Date(2026, 3, 7, 13, 0, 0, 0, time.UTC),
		nil,
	)

	rec := invokeGetTraceEvents(t, server, projectAID, trace.ID, GetTraceEventsParams{})
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
}

func TestGetTrace_ReturnsTraceDetailFields(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	userID := "user@example.com"
	environment := "production"
	release := "v1.2.3"
	start := time.Date(2026, 3, 7, 14, 0, 0, 0, time.UTC)
	end := start.Add(90 * time.Second)

	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID:   projectID,
		TraceID:     "external-trace-123",
		Name:        testutil.StrPtr("Debugger Detail Trace"),
		UserID:      &userID,
		Tags:        []string{"prod", "v2"},
		Environment: &environment,
		Release:     &release,
		Input:       []byte(`{"prompt":"hello"}`),
		Output:      []byte(`["done",false]`),
		Status:      "completed",
		StartTime:   testutil.Ptr(start),
		EndTime:     testutil.Ptr(end),
	})

	rec := invokeGetTrace(t, server, projectID, trace.ID)
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[TraceDetail](t, rec)
	require.NotNil(t, resp.TraceId)
	assert.Equal(t, "external-trace-123", *resp.TraceId)
	require.NotNil(t, resp.UserId)
	assert.Equal(t, userID, *resp.UserId)
	require.NotNil(t, resp.Tags)
	assert.Equal(t, []string{"prod", "v2"}, *resp.Tags)
	require.NotNil(t, resp.Environment)
	assert.Equal(t, environment, *resp.Environment)
	require.NotNil(t, resp.Release)
	assert.Equal(t, release, *resp.Release)
	assertJSONValue(t, resp.Input, `{"prompt":"hello"}`)
	assertJSONValue(t, resp.Output, `["done",false]`)
}

func TestGetTrace_JSONIsFlat(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "flat-trace-123",
		Name:      testutil.StrPtr("Flat Trace"),
		Status:    "running",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 15, 0, 0, 0, time.UTC)),
	})

	rec := invokeGetTrace(t, server, projectID, trace.ID)
	require.Equal(t, http.StatusOK, rec.Code)

	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	assert.Contains(t, body, "id")
	assert.Contains(t, body, "trace_id")
	assert.NotContains(t, body, "trace")
}

func TestListSpansByTrace_ReturnsLLMContextAndTruncationFields(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "span-trace-123",
		Name:      testutil.StrPtr("Span Trace"),
		Status:    "running",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 16, 0, 0, 0, time.UTC)),
	})

	model := "gpt-4o"
	provider := "openai"
	inputTruncated := true
	outputTruncated := true
	inputSize := int64(524288)
	outputSize := int64(1048576)
	reason := "size_limit"

	upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID:               projectID,
		TraceID:                 trace.ID,
		SpanID:                  "llm-span-1",
		Name:                    "LLM Span",
		Type:                    "llm",
		Status:                  "completed",
		Level:                   "default",
		StartTime:               time.Date(2026, 3, 7, 16, 0, 1, 0, time.UTC),
		EndTime:                 testutil.Ptr(time.Date(2026, 3, 7, 16, 0, 2, 0, time.UTC)),
		Model:                   &model,
		Provider:                &provider,
		InputTruncated:          &inputTruncated,
		InputOriginalSizeBytes:  &inputSize,
		InputTruncationReason:   &reason,
		OutputTruncated:         &outputTruncated,
		OutputOriginalSizeBytes: &outputSize,
		OutputTruncationReason:  &reason,
	})

	rec := invokeListSpansByTrace(t, server, projectID, trace.ID)
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[SpanList](t, rec)
	require.Len(t, resp.Spans, 1)

	span := resp.Spans[0]
	require.NotNil(t, span.Model)
	assert.Equal(t, model, *span.Model)
	require.NotNil(t, span.Provider)
	assert.Equal(t, provider, *span.Provider)
	require.NotNil(t, span.InputTruncated)
	assert.True(t, *span.InputTruncated)
	require.NotNil(t, span.InputOriginalSizeBytes)
	assert.Equal(t, inputSize, *span.InputOriginalSizeBytes)
	require.NotNil(t, span.InputTruncationReason)
	assert.Equal(t, reason, *span.InputTruncationReason)
	require.NotNil(t, span.OutputTruncated)
	assert.True(t, *span.OutputTruncated)
	require.NotNil(t, span.OutputOriginalSizeBytes)
	assert.Equal(t, outputSize, *span.OutputOriginalSizeBytes)
	require.NotNil(t, span.OutputTruncationReason)
	assert.Equal(t, reason, *span.OutputTruncationReason)
}

// Issue #317: the span list must not carry payloads; one span's payloads load on demand.
func TestSpanPayloads_ListOmitsThemAndPayloadEndpointReturnsThem(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	otherProjectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "payload-trace-317",
		Status:    "running",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 16, 0, 0, 0, time.UTC)),
	})
	withPayload := upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace.ID,
		SpanID:    "with-payload",
		Name:      "With payload",
		Type:      "llm",
		Status:    "completed",
		Level:     "default",
		StartTime: time.Date(2026, 3, 7, 16, 0, 1, 0, time.UTC),
		Input:     []byte(`{"prompt":"hello"}`),
		Output:    []byte(`{"answer":"world"}`),
		Metadata:  []byte(`{"source":"test"}`),
	})
	upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace.ID,
		SpanID:    "no-payload",
		Name:      "No payload",
		Type:      "tool",
		Status:    "completed",
		Level:     "default",
		StartTime: time.Date(2026, 3, 7, 16, 0, 2, 0, time.UTC),
	})

	listRec := invokeListSpansByTrace(t, server, projectID, trace.ID)
	require.Equal(t, http.StatusOK, listRec.Code)
	var list struct {
		Spans []map[string]json.RawMessage `json:"spans"`
	}
	require.NoError(t, json.Unmarshal(listRec.Body.Bytes(), &list))
	require.Len(t, list.Spans, 2)
	for _, span := range list.Spans {
		assert.NotContains(t, span, "input")
		assert.NotContains(t, span, "output")
		assert.NotContains(t, span, "metadata")
	}
	assert.JSONEq(t, "true", string(list.Spans[0]["has_input"]))
	assert.JSONEq(t, "true", string(list.Spans[0]["has_output"]))
	assert.JSONEq(t, "false", string(list.Spans[1]["has_input"]))
	assert.JSONEq(t, "false", string(list.Spans[1]["has_output"]))

	tests := []struct {
		name       string
		projectID  uuid.UUID
		spanUUID   uuid.UUID
		wantStatus int
	}{
		{name: "returns the payloads", projectID: projectID, spanUUID: withPayload.ID, wantStatus: http.StatusOK},
		{name: "unknown span", projectID: projectID, spanUUID: uuid.New(), wantStatus: http.StatusNotFound},
		{name: "other project", projectID: otherProjectID, spanUUID: withPayload.ID, wantStatus: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/traces/"+trace.ID.String()+"/spans/"+tt.spanUUID.String()+"/payload", nil)
			req = req.WithContext(context.WithValue(req.Context(), middleware.ProjectIDKey, tt.projectID))
			rec := httptest.NewRecorder()

			server.GetSpanPayload(rec, req, trace.ID, tt.spanUUID, GetSpanPayloadParams{})

			require.Equal(t, tt.wantStatus, rec.Code)
			if tt.wantStatus == http.StatusOK {
				assert.JSONEq(t, `{"input":{"prompt":"hello"},"output":{"answer":"world"},"metadata":{"source":"test"}}`, rec.Body.String())
			}
		})
	}
}

func TestListTraces_OmitsDetailFields(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	userID := "user@example.com"
	environment := "production"
	release := "v1.2.3"

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID:   projectID,
		TraceID:     "summary-trace-123",
		Name:        testutil.StrPtr("Summary Trace"),
		UserID:      &userID,
		Tags:        []string{"prod"},
		Environment: &environment,
		Release:     &release,
		Input:       []byte(`{"prompt":"hello"}`),
		Output:      []byte(`{"result":"ok"}`),
		Status:      "completed",
		StartTime:   testutil.Ptr(time.Date(2026, 3, 7, 17, 0, 0, 0, time.UTC)),
	})

	rec := invokeListTraces(t, server, projectID, ListTracesParams{})
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Traces []map[string]json.RawMessage `json:"traces"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Traces, 1)

	for _, key := range []string{"trace_id", "user_id", "tags", "environment", "release", "input", "output"} {
		assert.NotContains(t, body.Traces[0], key)
	}
}

func TestListTracesAndGetTrace_IncludeSessionExternalID(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	session := testutil.UpsertSession(t, s, projectID, "conv-abc-123", store.SessionContextParams{})

	withSession := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: &session.ID,
		TraceID:   "trace-with-session",
		Name:      testutil.StrPtr("Trace With Session"),
		Status:    "completed",
		StartTime: testutil.Ptr(time.Date(2026, 3, 8, 9, 0, 0, 0, time.UTC)),
	})

	withoutSession := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-without-session",
		Name:      testutil.StrPtr("Trace Without Session"),
		Status:    "completed",
		StartTime: testutil.Ptr(time.Date(2026, 3, 8, 10, 0, 0, 0, time.UTC)),
	})

	listRec := invokeListTraces(t, server, projectID, ListTracesParams{})
	require.Equal(t, http.StatusOK, listRec.Code)

	listResp := decodeJSONBody[TraceList](t, listRec)
	withSessionAPI := findTraceByID(t, listResp.Traces, withSession.ID)
	withoutSessionAPI := findTraceByID(t, listResp.Traces, withoutSession.ID)

	require.NotNil(t, withSessionAPI.SessionExternalId)
	assert.Equal(t, session.ExternalID, *withSessionAPI.SessionExternalId)
	assert.Nil(t, withoutSessionAPI.SessionExternalId)

	detailRec := invokeGetTrace(t, server, projectID, withSession.ID)
	require.Equal(t, http.StatusOK, detailRec.Code)

	detailResp := decodeJSONBody[TraceDetail](t, detailRec)
	require.NotNil(t, detailResp.SessionExternalId)
	assert.Equal(t, session.ExternalID, *detailResp.SessionExternalId)
}

func TestListTraces_SortDirectionAndDefaultOrdering(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	earliest := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-earliest",
		Name:      testutil.StrPtr("Earliest"),
		Status:    "completed",
		StartTime: testutil.Ptr(time.Date(2026, 3, 8, 9, 0, 0, 0, time.UTC)),
	})
	middle := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-middle",
		Name:      testutil.StrPtr("Middle"),
		Status:    "completed",
		StartTime: testutil.Ptr(time.Date(2026, 3, 8, 10, 0, 0, 0, time.UTC)),
	})
	latest := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-latest",
		Name:      testutil.StrPtr("Latest"),
		Status:    "completed",
		StartTime: testutil.Ptr(time.Date(2026, 3, 8, 11, 0, 0, 0, time.UTC)),
	})

	defaultRec := invokeListTraces(t, server, projectID, ListTracesParams{})
	require.Equal(t, http.StatusOK, defaultRec.Code)
	defaultResp := decodeJSONBody[TraceList](t, defaultRec)
	assert.Equal(t, []uuid.UUID{latest.ID, middle.ID, earliest.ID}, apiTraceIDs(defaultResp.Traces))

	ascRec := invokeListTraces(t, server, projectID, ListTracesParams{
		SortBy:  testutil.Ptr(StartedAt),
		SortDir: testutil.Ptr(ListTracesParamsSortDirAsc),
	})
	require.Equal(t, http.StatusOK, ascRec.Code)
	ascResp := decodeJSONBody[TraceList](t, ascRec)
	assert.Equal(t, []uuid.UUID{earliest.ID, middle.ID, latest.ID}, apiTraceIDs(ascResp.Traces))

	descRec := invokeListTraces(t, server, projectID, ListTracesParams{
		SortBy:  testutil.Ptr(StartedAt),
		SortDir: testutil.Ptr(ListTracesParamsSortDirDesc),
	})
	require.Equal(t, http.StatusOK, descRec.Code)
	descResp := decodeJSONBody[TraceList](t, descRec)
	assert.Equal(t, []uuid.UUID{latest.ID, middle.ID, earliest.ID}, apiTraceIDs(descResp.Traces))
}

func TestListTraces_SearchOverridesSortParams(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	base := time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC)

	nameMatch := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-name-match",
		Name:      testutil.StrPtr("checkout"),
		Status:    "completed",
		StartTime: testutil.Ptr(base),
	})

	spanOnlyMatch := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "trace-span-only",
		Name:      testutil.StrPtr("background work"),
		Status:    "completed",
		StartTime: testutil.Ptr(base.Add(2 * time.Hour)),
	})

	upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   spanOnlyMatch.ID,
		SpanID:    "span-checkout",
		Name:      "checkout",
		Type:      "tool",
		Status:    "completed",
		Level:     "default",
		StartTime: base.Add(2 * time.Hour),
	})

	rec := invokeListTraces(t, server, projectID, ListTracesParams{
		Q:       testutil.StrPtr("checkout"),
		SortBy:  testutil.Ptr(StartedAt),
		SortDir: testutil.Ptr(ListTracesParamsSortDirAsc),
	})
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[TraceList](t, rec)
	require.Len(t, resp.Traces, 2)
	assert.Equal(t, []uuid.UUID{nameMatch.ID, spanOnlyMatch.ID}, apiTraceIDs(resp.Traces))
}

func TestListTraces_InvalidEngineFiltersReturn400(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	invalidRunStatus := ListTracesParamsEngineRunStatus("not-a-status")
	invalidProjectionState := EngineProjectionState("not-a-state")

	runStatusRec := invokeListTraces(t, server, projectID, ListTracesParams{
		EngineRunStatus: &invalidRunStatus,
	})
	require.Equal(t, http.StatusBadRequest, runStatusRec.Code)
	assert.Equal(t, "invalid_request", decodeJSONBody[Error](t, runStatusRec).Code)

	projectionStateRec := invokeListTraces(t, server, projectID, ListTracesParams{
		EngineProjectionState: &invalidProjectionState,
	})
	require.Equal(t, http.StatusBadRequest, projectionStateRec.Code)
	assert.Equal(t, "invalid_request", decodeJSONBody[Error](t, projectionStateRec).Code)
}

func TestListTraces_FilterByContinuedAsNewRunStatus(t *testing.T) {
	// Only the Postgres engine projector writes the engine columns (#459).
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID

	continuedTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "engine-trace-continued",
		Name:      testutil.StrPtr("continued trace"),
		Status:    "completed",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 18, 0, 0, 0, time.UTC)),
	})
	waitingTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "engine-trace-waiting",
		Name:      testutil.StrPtr("waiting trace"),
		Status:    "running",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 19, 0, 0, 0, time.UTC)),
	})
	nonEngineTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "non-engine-trace",
		Name:      testutil.StrPtr("plain trace"),
		Status:    "completed",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 20, 0, 0, 0, time.UTC)),
	})

	_, err := pool.Exec(ctx, `
		UPDATE traces
		SET engine_run_id = $2,
		    engine_instance_key = 'instance-continued',
		    engine_definition_name = 'checkout',
		    engine_definition_version = 'v1',
		    engine_run_status = 'continued_as_new',
		    engine_projection_state = 'up_to_date',
		    engine_projection_updated_at = NOW()
		WHERE id = $1
	`, continuedTrace.ID, uuid.New())
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		UPDATE traces
		SET engine_run_id = $2,
		    engine_instance_key = 'instance-waiting',
		    engine_definition_name = 'checkout',
		    engine_definition_version = 'v1',
		    engine_run_status = 'waiting',
		    engine_projection_state = 'up_to_date',
		    engine_projection_updated_at = NOW()
		WHERE id = $1
	`, waitingTrace.ID, uuid.New())
	require.NoError(t, err)

	filter := ListTracesParamsEngineRunStatus("continued_as_new")
	rec := invokeListTraces(t, server, projectID, ListTracesParams{
		EngineRunStatus: &filter,
	})
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[TraceList](t, rec)
	require.Len(t, resp.Traces, 1)
	assert.Equal(t, continuedTrace.ID, resp.Traces[0].Id)
	require.NotNil(t, resp.Traces[0].Engine)
	assert.NotEqual(t, uuid.Nil, resp.Traces[0].Engine.RunId)
	assert.NotEqual(t, nonEngineTrace.ID, resp.Traces[0].Id)
}

func TestGetTrace_ProjectScopingReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectBID,
		TraceID:   "scoped-trace-123",
		Name:      testutil.StrPtr("Scoped Trace"),
		Status:    "running",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 18, 0, 0, 0, time.UTC)),
	})

	rec := invokeGetTrace(t, server, projectAID, trace.ID)
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
}

func TestListTraces_SelectedProjectReturnsOnlyThatProject(t *testing.T) {
	s := testutil.NewStore(t)
	router := newProjectRouter(NewServer(s, nil), s)

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	traceA := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectAID,
		TraceID:   "selected-project-a-trace",
		Name:      testutil.StrPtr("Selected Project A Trace"),
		Status:    "completed",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 17, 0, 0, 0, time.UTC)),
	})
	_ = testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectBID,
		TraceID:   "selected-project-b-trace",
		Name:      testutil.StrPtr("Selected Project B Trace"),
		Status:    "completed",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 18, 0, 0, 0, time.UTC)),
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/traces?project_id="+projectAID.String(), nil))
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[TraceList](t, rec)
	assert.Equal(t, 1, resp.Total)
	require.Len(t, resp.Traces, 1)
	assert.Equal(t, traceA.ID, resp.Traces[0].Id)
}

func TestGetTrace_ProjectIDQueryParamSelectsDetailProject(t *testing.T) {
	s := testutil.NewStore(t)
	router := newProjectRouter(NewServer(s, nil), s)

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectBID,
		TraceID:   "selected-detail-trace-123",
		Name:      testutil.StrPtr("Selected Detail Trace"),
		Status:    "running",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 18, 30, 0, 0, time.UTC)),
	})

	mismatchedRec := httptest.NewRecorder()
	router.ServeHTTP(mismatchedRec, httptest.NewRequest(http.MethodGet,
		"/api/traces/"+trace.ID.String()+"?project_id="+projectAID.String(), nil))
	require.Equal(t, http.StatusNotFound, mismatchedRec.Code)

	selectedRec := httptest.NewRecorder()
	router.ServeHTTP(selectedRec, httptest.NewRequest(http.MethodGet,
		"/api/traces/"+trace.ID.String()+"?project_id="+projectBID.String(), nil))
	require.Equal(t, http.StatusOK, selectedRec.Code)

	resp := decodeJSONBody[TraceDetail](t, selectedRec)
	assert.Equal(t, trace.ID, resp.Id)
}

func TestListSpansByTrace_ProjectScopingReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectBID,
		TraceID:   "scoped-span-trace-123",
		Name:      testutil.StrPtr("Scoped Span Trace"),
		Status:    "running",
		StartTime: testutil.Ptr(time.Date(2026, 3, 7, 19, 0, 0, 0, time.UTC)),
	})

	rec := invokeListSpansByTrace(t, server, projectAID, trace.ID)
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
}

func invokeGetTraceEvents(t *testing.T, server *Server, projectID, traceID uuid.UUID, params GetTraceEventsParams) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/traces/"+traceID.String()+"/events", nil)
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.GetTraceEvents(rec, req.WithContext(ctx), traceID, params)

	return rec
}

func invokeGetTrace(t *testing.T, server *Server, projectID, traceID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/traces/"+traceID.String(), nil)
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.GetTrace(rec, req.WithContext(ctx), traceID, GetTraceParams{})

	return rec
}

func invokeListSpansByTrace(t *testing.T, server *Server, projectID, traceID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/traces/"+traceID.String()+"/spans", nil)
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.ListSpansByTrace(rec, req.WithContext(ctx), traceID, ListSpansByTraceParams{})

	return rec
}

func invokeListTraces(t *testing.T, server *Server, projectID uuid.UUID, params ListTracesParams) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/traces", nil)
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.ListTraces(rec, req.WithContext(ctx), params)

	return rec
}

func findTraceByID(t *testing.T, traces []Trace, traceID uuid.UUID) Trace {
	t.Helper()

	for i := range traces {
		if traces[i].Id == traceID {
			return traces[i]
		}
	}

	t.Fatalf("trace %s not found in response", traceID)
	return Trace{}
}

func apiTraceIDs(traces []Trace) []uuid.UUID {
	ids := make([]uuid.UUID, len(traces))
	for i := range traces {
		ids[i] = traces[i].Id
	}
	return ids
}

func createTimelineTrace(
	t *testing.T,
	s store.Store,
	projectID uuid.UUID,
	status string,
	start time.Time,
	end *time.Time,
) store.Trace {
	t.Helper()

	return testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   testutil.UniqueID("timeline-trace"),
		Name:      testutil.StrPtr("Timeline Trace"),
		Status:    status,
		StartTime: &start,
		EndTime:   end,
	})
}

func createTimelineSpan(
	t *testing.T,
	s store.Store,
	projectID uuid.UUID,
	traceID uuid.UUID,
	spanID string,
	name string,
	status string,
	start time.Time,
	end *time.Time,
) {
	t.Helper()

	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   traceID,
		SpanID:    spanID,
		Name:      name,
		Type:      "tool",
		Status:    status,
		Level:     "default",
		StartTime: start,
		EndTime:   end,
	})
}

// upsertSpanRecord writes one span record and returns the span as the store reads it.
func upsertSpanRecord(t *testing.T, s store.Store, params *store.UpsertSpanParams) store.SpanSummary {
	t.Helper()

	testutil.UpsertSpan(t, s, params)
	spans, err := s.ListSpanSummariesByTrace(context.Background(), store.BoundScope(params.ProjectID), params.TraceID)
	require.NoError(t, err)
	for i := range spans {
		if spans[i].SpanID == params.SpanID {
			return spans[i]
		}
	}
	t.Fatalf("span %q not found after upsert", params.SpanID)
	return store.SpanSummary{}
}

func insertTimelineEvent(
	t *testing.T,
	s store.Store,
	projectID uuid.UUID,
	traceID uuid.UUID,
	spanID string,
	eventType string,
	level string,
	eventTime time.Time,
	sequence *int32,
	message string,
	payload map[string]any,
) uuid.UUID {
	t.Helper()

	var payloadBytes []byte
	if payload != nil {
		var err error
		payloadBytes, err = json.Marshal(payload)
		require.NoError(t, err)
	}

	return testutil.InsertSpanEvent(t, s, &store.InsertSpanEventParams{
		ProjectID: projectID,
		TraceID:   traceID,
		SpanID:    spanID,
		EventType: eventType,
		Level:     level,
		EventTs:   &eventTime,
		Sequence:  sequence,
		Message:   &message,
		Payload:   payloadBytes,
	})
}

func TestSearchTracesAndSpans(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	router := newProjectRouter(NewServer(s, nil), s)
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	traces := make([]store.Trace, 3)
	for i := range traces {
		at := start.Add(time.Duration(i) * time.Minute)
		end := at.Add(2 * time.Second)
		traces[i] = testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID, TraceID: fmt.Sprintf("ext-%d", i), Name: testutil.Ptr("checkout"),
			Status: "failed", StartTime: &at, EndTime: &end,
		})
		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: projectID, TraceID: traces[i].ID, SpanID: fmt.Sprintf("span-%d", i), Name: "charge",
			Type: "default", Status: "failed", StatusMessage: testutil.Ptr("card declined"), Level: "default",
			StartTime: at, PromptTokens: testutil.Ptr[int64](7), TotalCost: testutil.Ptr(0.5),
		})
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path+"?project_id="+projectID.String(), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	rec := post("/api/traces/search", `{"query":"checkout","limit":2,"filters":[{"field":"status","op":"eq","value":"failed"},{"field":"duration_ms","op":"gte","value":2000}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	page := decodeJSONBody[TraceSearchResponse](t, rec)
	require.Len(t, page.Traces, 2)
	assert.Equal(t, 3, page.Total)
	hit := page.Traces[0]
	assert.Equal(t, traces[2].ID, hit.Id)
	assert.Equal(t, "ext-2", hit.TraceId)
	assert.Equal(t, TraceSearchHitStatus("FAILED"), hit.Status)
	assert.Equal(t, testutil.Ptr(1), hit.TotalSpans)
	assert.Equal(t, testutil.Ptr(1), hit.ErrorCount)
	assert.Equal(t, testutil.Ptr[int64](7), hit.TotalTokensIn)
	assert.Equal(t, testutil.Ptr[float32](0.5), hit.TotalCostUsd)
	require.NotNil(t, page.NextCursor)
	rec = post("/api/traces/search", fmt.Sprintf(`{"query":"checkout","limit":2,"cursor":%q}`, *page.NextCursor))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	last := decodeJSONBody[TraceSearchResponse](t, rec)
	require.Len(t, last.Traces, 1)
	assert.Equal(t, traces[0].ID, last.Traces[0].Id)
	assert.Nil(t, last.NextCursor)

	rec = post("/api/spans/search", `{"query":"declined","limit":2,"filters":[{"field":"kind","op":"eq","value":"custom"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	spans := decodeJSONBody[SpanSearchResponse](t, rec)
	require.Len(t, spans.Spans, 2)
	span := spans.Spans[0]
	assert.Equal(t, traces[2].ID, span.TraceId)
	assert.Equal(t, "span-2", span.SpanId)
	assert.Equal(t, SpanSearchHitKind("CUSTOM"), span.Kind)
	assert.Equal(t, SpanSearchHitStatus("FAILED"), span.Status)
	assert.Equal(t, testutil.Ptr("card declined"), span.ErrorMessage)
	require.NotNil(t, span.Snippet)
	assert.Contains(t, *span.Snippet, "«declined»")
	require.NotNil(t, spans.NextCursor)
	rec = post("/api/spans/search", fmt.Sprintf(`{"query":"declined","limit":2,"cursor":%q}`, *spans.NextCursor))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	lastSpans := decodeJSONBody[SpanSearchResponse](t, rec)
	require.Len(t, lastSpans.Spans, 1)
	assert.Equal(t, traces[0].ID, lastSpans.Spans[0].TraceId)
	assert.Nil(t, lastSpans.NextCursor)

	rejected := []struct{ path, body, code string }{
		{"/api/traces/search", `{"filters":[{"field":"color","op":"eq","value":"red"}]}`, "invalid_filter"},
		{"/api/traces/search", `{"filters":[{"field":"name","op":"gte","value":"a"}]}`, "invalid_filter"},
		{"/api/traces/search", `{"cursor":"not a cursor"}`, "invalid_cursor"},
		{"/api/spans/search", `{"query":"x","filters":[{"field":"tags","op":"eq","value":"a"}]}`, "invalid_filter"},
		{"/api/spans/search", `{"query":"x","cursor":"LTE"}`, "invalid_cursor"}, // "-1"
		{"/api/spans/search", `{"query":"  "}`, "invalid_request"},
		{"/api/spans/search", `{"query":"a\u0000b"}`, "invalid_request"},
		{"/api/traces/search", `{"query":"a\u0000b"}`, "invalid_request"},
		{"/api/spans/search", `{"query":"` + strings.Repeat("é", 1001) + `"}`, "invalid_request"},
		{"/api/traces/search", `{"query":"` + strings.Repeat("é", 1001) + `"}`, "invalid_request"},
		{"/api/traces/search", `{"filters":[` + strings.Repeat(`{"field":"name","op":"exists"},`, 50) + `{"field":"name","op":"exists"}]}`, "invalid_filter"},
		{"/api/traces/search", `{"filters":[{"field":"trace_status","op":"eq","value":"failed"}]}`, "invalid_filter"},
		// A start before 4713 BC, which Postgres does not take.
		{"/api/traces/search", `{"cursor":` + strconv.Quote(*encodeSearchCursor("-300000000000000000/" + traces[0].ID.String())) + `}`, "invalid_cursor"},
		// A cursor of a search with a query does not fit one without, and the reverse.
		{"/api/traces/search", `{"cursor":` + strconv.Quote(*page.NextCursor) + `}`, "invalid_cursor"},
	}
	for _, tt := range rejected {
		rec := post(tt.path, tt.body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, tt.body)
		assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code, tt.body)
	}
	for _, q := range []string{"a%00b", strings.Repeat("a", 1001)} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/traces?q="+q+"&project_id="+projectID.String(), http.NoBody))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Equal(t, "invalid_request", decodeJSONBody[Error](t, rec).Code)
	}

	// Each endpoint trims the query, so the limit counts the trimmed text.
	padded := strings.Repeat(" ", 1000) + "checkout "
	assert.Equal(t, http.StatusOK, post("/api/traces/search", `{"query":"`+padded+`"}`).Code)
	assert.Equal(t, http.StatusOK, post("/api/spans/search", `{"query":"`+padded+`"}`).Code)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/traces?q="+url.QueryEscape(padded)+"&project_id="+projectID.String(), http.NoBody))
	assert.Equal(t, http.StatusOK, rec.Code)

	// The largest search that the limits let pass.
	names := `"` + strings.Repeat("é", 1000) + `"` + strings.Repeat(`,"checkout"`, 499)
	body := `{"query":"` + strings.Repeat("a ", 500) + `","filters":[{"field":"name","op":"in","value":[` + names + `]}` +
		strings.Repeat(`,{"field":"name","op":"in","value":[`+names+`]}`, 49) + `]}`
	for _, path := range []string{"/api/traces/search", "/api/spans/search"} {
		assert.Equal(t, http.StatusOK, post(path, body).Code, path)
	}
}

// Without a query, a trace that arrives between two requests shifts no page: the pages
// give each trace that was there at the first request once.
func TestSearchThatRunsOutOfTimeAsksForANarrowerOne(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)
	ctx := context.WithValue(context.Background(), middleware.ProjectIDKey, testutil.CreateProject(t, s).ID)
	ctx, cancel := context.WithDeadline(ctx, time.Now())
	defer cancel()
	searches := map[string]func(http.ResponseWriter, *http.Request){
		"list": func(w http.ResponseWriter, r *http.Request) {
			server.ListTraces(w, r, ListTracesParams{Q: testutil.Ptr("checkout")})
		},
		"traces": func(w http.ResponseWriter, r *http.Request) { server.SearchTraces(w, r, SearchTracesParams{}) },
		"spans":  func(w http.ResponseWriter, r *http.Request) { server.SearchSpans(w, r, SearchSpansParams{}) },
	}
	for name, search := range searches {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"query":"checkout"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		search(rec, req.WithContext(ctx))
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code, name)
		resp := decodeJSONBody[Error](t, rec)
		assert.Equal(t, "search_too_broad", resp.Code, name)
		assert.Contains(t, resp.Message, "rarer words", name)
	}
}

func TestSearchTracesPagesStayInPlace(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	router := newProjectRouter(NewServer(s, nil), s)
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	seed := func(i int) {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID, TraceID: fmt.Sprintf("t%d", i), StartTime: testutil.Ptr(start.Add(time.Duration(i) * time.Minute)),
		})
	}
	for i := range 5 {
		seed(i)
	}
	got := make([]string, 0, 5)
	var cursor *string
	for page := range 3 {
		body, err := json.Marshal(TraceSearchRequest{Limit: testutil.Ptr(2), Cursor: cursor})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/traces/search?project_id="+projectID.String(), bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		resp := decodeJSONBody[TraceSearchResponse](t, rec)
		for i := range resp.Traces {
			got = append(got, resp.Traces[i].TraceId)
		}
		cursor = resp.NextCursor
		assert.Equal(t, page == 2, cursor == nil)
		seed(10 + page)
	}
	assert.Equal(t, []string{"t4", "t3", "t2", "t1", "t0"}, got)
}

func decodeJSONBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()

	var value T
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&value))
	return value
}
