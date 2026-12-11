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
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/jobs"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

func newAsyncIngestServer(t *testing.T) (*Server, *store.Store, *platform.Queries, uuid.UUID) {
	t.Helper()

	pool := testutil.TestDB(t)
	s := store.New(pool)
	client, err := jobs.NewClient(pool, s, ingest.NewProcessor(s, nil), enginecontrol.NewService(s), nil)
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = client.Stop(context.Background())
	})

	server := NewServer(s, ingest.NewService(s, client, ingest.NewProcessor(s, nil), nil))
	projectID := testutil.CreateTestProject(t, context.Background(), s.Queries())
	return server, s, s.Queries(), projectID
}

func invokeIngest(
	t *testing.T,
	server *Server,
	projectID uuid.UUID,
	body string,
	params IngestParams,
	headers map[string]string,
) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/v1/ingest", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.Ingest(rec, req.WithContext(ctx), params)
	return rec
}

func invokeGetBatchStatus(
	t *testing.T,
	server *Server,
	projectID uuid.UUID,
	batchID uuid.UUID,
) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/v1/ingest/batches/"+batchID.String(), nil)
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.GetBatchStatus(rec, req.WithContext(ctx), batchID)
	return rec
}

func TestIngest_AsyncHeaderReturnsAcceptedWithoutInlineWrites(t *testing.T) {
	server, _, q, projectID := newAsyncIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{"batch_key":"batch-header","traces":[{"trace_id":"`+traceID+`","name":"async"}]}`,
		IngestParams{},
		map[string]string{"X-Continua-Async-Version": "2"},
	)

	require.Equal(t, http.StatusAccepted, rec.Code)
	resp := decodeJSONBody[IngestResponse](t, rec)
	assert.Equal(t, IngestResponseStatusAccepted, resp.Status)
	require.NotNil(t, resp.BatchId)
	assert.Nil(t, resp.TraceCount)
	assert.Nil(t, resp.AcceptedCount)

	_, err := q.GetTraceByExternalID(context.Background(), platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	assert.Error(t, err)
}

func TestIngest_LegacyAsyncStillProcessesInlineWithoutHeader(t *testing.T) {
	pool := testutil.TestDB(t)
	s := store.New(pool)
	server := NewServer(s, ingest.NewService(s, nil, ingest.NewProcessor(s, nil), nil))
	projectID := testutil.CreateTestProject(t, context.Background(), s.Queries())
	traceID := "trace-" + uuid.NewString()[:8]

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{"batch_key":"batch-legacy","traces":[{"trace_id":"`+traceID+`","name":"legacy"}]}`,
		IngestParams{},
		nil,
	)

	require.Equal(t, http.StatusAccepted, rec.Code)
	resp := decodeJSONBody[IngestResponse](t, rec)
	assert.Equal(t, IngestResponseStatusAccepted, resp.Status)
	require.NotNil(t, resp.BatchId)
	assert.Nil(t, resp.TraceCount)

	trace, err := s.Queries().GetTraceByExternalID(context.Background(), platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)
	assert.Equal(t, traceID, trace.TraceID)
}

func TestIngest_SyncTrueOverridesAsyncHeader(t *testing.T) {
	server, _, q, projectID := newAsyncIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	sync := true

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{"batch_key":"batch-sync","traces":[{"trace_id":"`+traceID+`","name":"sync"}]}`,
		IngestParams{Sync: &sync},
		map[string]string{"X-Continua-Async-Version": "2"},
	)

	require.Equal(t, http.StatusOK, rec.Code)
	resp := decodeJSONBody[IngestResponse](t, rec)
	assert.Equal(t, IngestResponseStatusOk, resp.Status)
	require.NotNil(t, resp.BatchId)
	require.NotNil(t, resp.TraceCount)
	assert.Equal(t, int32(1), *resp.TraceCount)

	trace, err := q.GetTraceByExternalID(context.Background(), platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)
	assert.Equal(t, traceID, trace.TraceID)
}

func TestIngest_NonEngineTraceLeavesEngineColumnsNull(t *testing.T) {
	server, _, q, projectID := newAsyncIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	sync := true

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{"batch_key":"batch-non-engine-null","traces":[{"trace_id":"`+traceID+`","name":"plain"}]}`,
		IngestParams{Sync: &sync},
		nil,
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

// A 2xx from sync ingest means the batch is in the trace totals: they used to wait for a
// River rollup job after the commit (#309, #441). The River client here never starts, so
// only the ingest transaction can have written them.
func TestIngest_SyncResponseMeansTraceTotalsIncludeTheBatch(t *testing.T) {
	server, _, q, projectID := newAsyncIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	sync := true
	start := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	ingestSpan := func(batchKey, span string) {
		t.Helper()
		rec := invokeIngest(t, server, projectID,
			`{"batch_key":"`+batchKey+`","traces":[{"trace_id":"`+traceID+`","name":"totals"}],"spans":[`+span+`]}`,
			IngestParams{Sync: &sync}, nil)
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

func TestIngest_SyncTrueAcceptsUnknownExplicitEventType(t *testing.T) {
	server, _, q, projectID := newAsyncIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	startTime := time.Now().UTC().Format(time.RFC3339Nano)
	sync := true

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
		IngestParams{Sync: &sync},
		nil,
	)

	require.Equal(t, http.StatusOK, rec.Code)
	resp := decodeJSONBody[IngestResponse](t, rec)
	assert.Equal(t, IngestResponseStatusOk, resp.Status)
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

func TestIngest_SyncSnapshotMarkerRoundTripsThroughTimeline(t *testing.T) {
	server, _, q, projectID := newAsyncIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	startTime := time.Now().UTC().Format(time.RFC3339Nano)
	sync := true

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
		IngestParams{Sync: &sync},
		nil,
	)

	require.Equal(t, http.StatusOK, rec.Code)
	resp := decodeJSONBody[IngestResponse](t, rec)
	assert.Equal(t, IngestResponseStatusOk, resp.Status)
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
	server, _, q, projectID := newAsyncIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	sessionID := "session-" + uuid.NewString()[:8]
	sync := true

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{"batch_key":"batch-session-context","traces":[{
			"trace_id":"`+traceID+`",
			"session_id":"`+sessionID+`",
			"session":{"name":"Support chat","user_id":"user-1","metadata":{"tier":"gold"}}
		}]}`,
		IngestParams{Sync: &sync},
		nil,
	)
	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())

	session := requireSessionForTrace(t, q, requireTraceByExternalID(t, q, projectID, traceID))
	assert.Equal(t, sessionID, session.ExternalID)
	assert.Equal(t, "Support chat", derefString(session.Name))
	assert.Equal(t, "user-1", derefString(session.UserID))
	assert.Equal(t, map[string]any{"tier": "gold"}, jsonObject(t, session.Metadata))
}

func TestIngest_InvalidAsyncVersionReturnsBadRequest(t *testing.T) {
	server, _, _, projectID := newAsyncIngestServer(t)

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{"batch_key":"batch-invalid"}`,
		IngestParams{},
		map[string]string{"X-Continua-Async-Version": "3"},
	)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "unsupported_async_version", resp.Code)
}

// When an inline batch keeps losing lock conflicts with other writers, its retries run
// out. That is transient, so the client must get a retryable 503, not a 500.
func TestIngest_ConflictRetryExhaustionReturnsServiceUnavailable(t *testing.T) {
	server, s, _, projectID := newOTLPServer(t)
	testutil.ForceInsertSQLState(t, s.Pool(), "ingest_batches", projectID, "40P01")

	sync := true
	rec := invokeIngest(t, server, projectID,
		`{"batch_key":"batch-conflict","traces":[{"trace_id":"trace-conflict"}]}`, IngestParams{Sync: &sync}, nil)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code, "body: %s", rec.Body.String())
	assert.Equal(t, "ingest_conflict", decodeJSONBody[Error](t, rec).Code)
}

func TestGetBatchStatus_ReturnsProcessing(t *testing.T) {
	server, s, q, projectID := newAsyncIngestServer(t)
	batchID, err := q.ClaimBatch(context.Background(), platform.ClaimBatchParams{
		ProjectID: projectID,
		BatchKey:  "batch-processing-" + uuid.NewString()[:8],
	})
	require.NoError(t, err)

	_, err = s.MarkBatchProcessingIfQueued(context.Background(), batchID)
	require.NoError(t, err)

	rec := invokeGetBatchStatus(t, server, projectID, batchID)
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[BatchStatusResponse](t, rec)
	assert.Equal(t, BatchStatusResponseStatusProcessing, resp.Status)
	assert.Equal(t, int32(1), resp.AttemptCount)
	require.NotNil(t, resp.ProcessingStartedAt)
}

func TestGetBatchStatus_ReturnsNotFoundForWrongProject(t *testing.T) {
	server, _, q, projectID := newAsyncIngestServer(t)
	otherProjectID := testutil.CreateTestProject(t, context.Background(), q)
	batchID, err := q.ClaimBatch(context.Background(), platform.ClaimBatchParams{
		ProjectID: projectID,
		BatchKey:  "batch-scope-" + uuid.NewString()[:8],
	})
	require.NoError(t, err)

	rec := invokeGetBatchStatus(t, server, otherProjectID, batchID)
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
}
