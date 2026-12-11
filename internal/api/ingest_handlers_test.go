package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

func newIngestServer(t *testing.T) (*Server, *platform.Queries, uuid.UUID) {
	t.Helper()

	s := store.New(testutil.TestDB(t))
	server := NewServer(s, ingest.NewService(s, ingest.NewProcessor(s)))
	projectID := testutil.CreateTestProject(t, context.Background(), s.Queries())
	return server, s.Queries(), projectID
}

func invokeIngest(t *testing.T, server *Server, projectID uuid.UUID, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/v1/ingest", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.Ingest(rec, req.WithContext(ctx))
	return rec
}

// POST /v1/ingest answers only after the batch commits, so GET /api/traces/{id} finds
// the trace at once. A client that still asks for async ingest, with the old header or
// with sync=false, gets the same synchronous ingest (#442).
func TestIngest_ResponseMeansTheTraceIsReadable(t *testing.T) {
	router, platformStore := newIngestRouter(t, "")

	for _, tt := range []struct {
		name   string
		target string
		header string
	}{
		{name: "no option", target: "/v1/ingest"},
		{name: "async version header", target: "/v1/ingest", header: "2"},
		{name: "sync false", target: "/v1/ingest?sync=false"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			traceID := "readable-" + uuid.NewString()
			req := httptest.NewRequest(http.MethodPost, tt.target, strings.NewReader(ingestBody(traceID)))
			req.Header.Set("Content-Type", "application/json")
			if tt.header != "" {
				req.Header.Set("X-Continua-Async-Version", tt.header)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			resp := decodeJSONBody[IngestResponse](t, rec)
			assert.Equal(t, Ok, resp.Status)
			assert.Equal(t, []*int32{testutil.Ptr(int32(1)), testutil.Ptr(int32(1)), testutil.Ptr(int32(1))},
				[]*int32{resp.TraceCount, resp.SpanCount, resp.EventCount})

			id, _ := requireTrace(t, platformStore, traceID)
			readRec := httptest.NewRecorder()
			router.ServeHTTP(readRec, httptest.NewRequest(http.MethodGet, "/api/traces/"+id.String(), nil))
			require.Equal(t, http.StatusOK, readRec.Code, readRec.Body.String())
			assert.Equal(t, &traceID, decodeJSONBody[TraceDetail](t, readRec).TraceId)
		})
	}
}

// A resent batch_key gets the duplicate result and the id of the stored batch, and
// stores nothing more.
func TestIngest_DuplicateBatchKeyReturnsTheStoredBatch(t *testing.T) {
	router, platformStore := newIngestRouter(t, "")
	project := testutil.UniqueID("duplicate")
	traceID := "duplicate-" + uuid.NewString()
	send := func() IngestResponse {
		t.Helper()
		req := newIngestRequest(traceID)
		req.Header.Set(middleware.ProjectHeader, project)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeJSONBody[IngestResponse](t, rec)
	}

	first := send()
	require.Equal(t, Ok, first.Status)
	require.NotNil(t, first.BatchId)

	second := send()
	assert.Equal(t, Duplicate, second.Status)
	assert.Equal(t, first.BatchId, second.BatchId)
	_, projectID := requireTrace(t, platformStore, traceID)
	assert.Equal(t, map[string]int{"ingest_batches": 1, "sessions": 1, "traces": 1, "spans": 1, "span_events": 1},
		projectRowCounts(t, platformStore, projectID))
}

// A batch rejected inside the ingest transaction, after its batch_key is claimed, rolls
// the claim back with the rest of the batch. A fixed resend with the same key is
// ingested, not answered as a duplicate (#442).
func TestIngest_RejectedBatchLeavesItsBatchKeyFree(t *testing.T) {
	server, _, projectID := newIngestServer(t)
	batchKey := "rejected-" + uuid.NewString()
	traceID := "trace-" + uuid.NewString()
	span := `{"trace_id":"` + traceID + `","span_id":"span-1","name":"step","start_time":"2026-01-01T00:00:00Z"}`

	rejected := invokeIngest(t, server, projectID, `{"batch_key":"`+batchKey+`","spans":[`+span+`]}`)
	require.Equal(t, http.StatusBadRequest, rejected.Code, rejected.Body.String())
	assert.Contains(t, rejected.Body.String(), "unknown trace reference: "+traceID)

	resent := invokeIngest(t, server, projectID,
		`{"batch_key":"`+batchKey+`","traces":[{"trace_id":"`+traceID+`","name":"fixed"}],"spans":[`+span+`]}`)
	require.Equal(t, http.StatusOK, resent.Code, resent.Body.String())
	body := decodeJSONBody[IngestResponse](t, resent)
	assert.Equal(t, Ok, body.Status)
	assert.Equal(t, int32(1), *body.SpanCount)
}

func TestIngest_NonEngineTraceLeavesEngineColumnsNull(t *testing.T) {
	server, q, projectID := newIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{"batch_key":"batch-non-engine-null","traces":[{"trace_id":"`+traceID+`","name":"plain"}]}`,
	)

	require.Equal(t, http.StatusOK, rec.Code)

	trace, err := q.GetTraceByExternalID(context.Background(), platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)

	assert.False(t, trace.EngineRunID.Valid)
	assert.Nil(t, trace.EngineDefinitionName)
	assert.Nil(t, trace.EngineDefinitionVersion)
	assert.Nil(t, trace.EngineProjectionState)
	assert.Nil(t, trace.EngineLatestHistoryID)
	assert.Nil(t, trace.EngineLastProjectedHistoryID)
	assert.False(t, trace.EngineProjectionUpdatedAt.Valid)
	assert.Nil(t, trace.EngineInstanceKey)
	assert.Nil(t, trace.EngineRunStatus)
	assert.Nil(t, trace.EngineCustomStatus)
	assert.Nil(t, trace.EngineWaitState)
	assert.Nil(t, trace.EnginePendingActivityTasks)
	assert.Nil(t, trace.EnginePendingInboxItems)
}

// A 2xx from ingest means the batch is in the trace totals: they used to wait for a
// River rollup job after the commit (#309, #441). Only the ingest transaction can have
// written them.
func TestIngest_ResponseMeansTraceTotalsIncludeTheBatch(t *testing.T) {
	server, q, projectID := newIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	start := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	ingestSpan := func(batchKey, span string) {
		t.Helper()
		rec := invokeIngest(t, server, projectID,
			`{"batch_key":"`+batchKey+`","traces":[{"trace_id":"`+traceID+`","name":"totals"}],"spans":[`+span+`]}`,
		)
		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	}
	readDetail := func() TraceDetail {
		t.Helper()
		trace, err := q.GetTraceByExternalID(context.Background(), platform.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: traceID})
		require.NoError(t, err)
		rec := invokeGetTrace(t, server, projectID, trace.ID)
		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		return decodeJSONBody[TraceDetail](t, rec)
	}

	ingestSpan(traceID+"-1", `{"trace_id":"`+traceID+`","span_id":"a","name":"llm","start_time":"`+start+`",`+
		`"status":"completed","prompt_tokens":10,"completion_tokens":5,"total_cost":0.25}`)
	detail := readDetail()
	assert.Equal(t, testutil.Ptr(0), detail.ErrorCount)
	assert.Equal(t, testutil.Ptr(10), detail.TotalTokensIn)
	assert.Equal(t, testutil.Ptr(5), detail.TotalTokensOut)
	assert.Equal(t, testutil.Ptr(float32(0.25)), detail.TotalCostUsd)

	ingestSpan(traceID+"-2", `{"trace_id":"`+traceID+`","span_id":"b","name":"tool","start_time":"`+start+`",`+
		`"status":"failed","prompt_tokens":20,"completion_tokens":10,"total_cost":0.5}`)
	detail = readDetail()
	assert.Equal(t, testutil.Ptr(1), detail.ErrorCount)
	assert.Equal(t, testutil.Ptr(30), detail.TotalTokensIn)
	assert.Equal(t, testutil.Ptr(15), detail.TotalTokensOut)
	assert.Equal(t, testutil.Ptr(float32(0.75)), detail.TotalCostUsd)
}

func TestIngest_AcceptsUnknownExplicitEventType(t *testing.T) {
	server, q, projectID := newIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	startTime := time.Now().UTC().Format(time.RFC3339Nano)

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{
			"batch_key":"batch-unknown-explicit",
			"traces":[{"trace_id":"`+traceID+`","name":"unknown explicit trace"}],
			"spans":[{"trace_id":"`+traceID+`","span_id":"span-1","name":"unknown explicit span","start_time":"`+startTime+`"}],
			"events":[{"trace_id":"`+traceID+`","span_id":"span-1","event_type":"workflow_step","message":"planning"}]
		}`,
	)

	require.Equal(t, http.StatusOK, rec.Code)
	resp := decodeJSONBody[IngestResponse](t, rec)
	assert.Equal(t, Ok, resp.Status)
	require.NotNil(t, resp.EventCount)
	assert.Equal(t, int32(1), *resp.EventCount)

	trace, err := q.GetTraceByExternalID(context.Background(), platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)

	events, err := q.ListSpanEventsByTrace(context.Background(), platform.ListSpanEventsByTraceParams{
		TraceID:         trace.ID,
		ProjectFilterID: testutil.PgtypeUUID(projectID),
	})
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, "workflow_step", events[0].EventType)
}

func TestIngest_SnapshotMarkerRoundTripsThroughTimeline(t *testing.T) {
	server, q, projectID := newIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	startTime := time.Now().UTC().Format(time.RFC3339Nano)

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{
			"batch_key":"batch-snapshot-marker",
			"traces":[{"trace_id":"`+traceID+`","name":"snapshot marker trace"}],
			"spans":[{"trace_id":"`+traceID+`","span_id":"span-1","name":"snapshot marker span","start_time":"`+startTime+`"}],
			"events":[{"trace_id":"`+traceID+`","span_id":"span-1","event_type":"snapshot_marker","payload":{}}]
		}`,
	)

	require.Equal(t, http.StatusOK, rec.Code)
	resp := decodeJSONBody[IngestResponse](t, rec)
	assert.Equal(t, Ok, resp.Status)
	require.NotNil(t, resp.EventCount)
	assert.Equal(t, int32(1), *resp.EventCount)

	trace, err := q.GetTraceByExternalID(context.Background(), platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)

	timelineRec := invokeGetTraceEvents(t, server, projectID, trace.ID, GetTraceEventsParams{
		Limit: testutil.IntPtr(100),
	})
	require.Equal(t, http.StatusOK, timelineRec.Code)

	timelineResp := decodeJSONBody[TimelineResponse](t, timelineRec)
	snapshotEvents := make([]TimelineEvent, 0, len(timelineResp.Events))
	for _, event := range timelineResp.Events {
		if event.EventType == TimelineEventTypeSnapshotMarker {
			snapshotEvents = append(snapshotEvents, event)
		}
	}

	require.Len(t, snapshotEvents, 1)
	assert.Equal(t, Explicit, snapshotEvents[0].Source)
	assert.Equal(t, "span-1", *snapshotEvents[0].SpanId)
	assert.NotNil(t, snapshotEvents[0].Payload)
	assert.Empty(t, *snapshotEvents[0].Payload)
}

// #378: the Python SDK's session(user_id=..., metadata=...) must reach the session row,
// not only the traces, so /api/sessions?user_id= finds SDK sessions.
func TestIngest_SessionContextReachesSessionRow(t *testing.T) {
	server, q, projectID := newIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	sessionID := "session-" + uuid.NewString()[:8]

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{"batch_key":"batch-session-context","traces":[{
			"trace_id":"`+traceID+`",
			"session_id":"`+sessionID+`",
			"session":{"name":"Support chat","user_id":"user-1","metadata":{"tier":"gold"}}
		}]}`,
	)
	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())

	session := requireSessionForTrace(t, q, requireTraceByExternalID(t, q, projectID, traceID))
	assert.Equal(t, sessionID, session.ExternalID)
	assert.Equal(t, "Support chat", derefString(session.Name))
	assert.Equal(t, "user-1", derefString(session.UserID))
	assert.Equal(t, map[string]any{"tier": "gold"}, jsonObject(t, session.Metadata))
}

// When a batch keeps losing lock conflicts with other writers, its retries run
// out. That is transient, so the client must get a retryable 503, not a 500.
func TestIngest_ConflictRetryExhaustionReturnsServiceUnavailable(t *testing.T) {
	server, s, _, projectID := newOTLPServer(t)
	testutil.ForceInsertSQLState(t, s.Pool(), "ingest_batches", projectID, "40P01")

	rec := invokeIngest(t, server, projectID,
		`{"batch_key":"batch-conflict","traces":[{"trace_id":"trace-conflict"}]}`)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code, "body: %s", rec.Body.String())
	assert.Equal(t, "ingest_conflict", decodeJSONBody[Error](t, rec).Code)
}
