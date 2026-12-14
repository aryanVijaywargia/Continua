package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
	"github.com/continua-ai/continua/pkg/truncation"
)

func newIngestServer(t *testing.T) (*Server, store.Store, uuid.UUID) {
	t.Helper()

	s := testutil.NewStore(t)
	server := NewServer(s, ingest.NewService(s, ingest.NewProcessor(s)))
	return server, s, testutil.CreateProject(t, s).ID
}

// newPostgresIngestServer is newIngestServer on Postgres, for the tests that make
// Postgres fail a write with an error code.
func newPostgresIngestServer(t *testing.T) (*Server, *pg.Store, uuid.UUID) {
	t.Helper()

	s := pg.New(testutil.TestDB(t))
	server := NewServer(s, ingest.NewService(s, ingest.NewProcessor(s)))
	return server, s, testutil.CreateProject(t, s).ID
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
	defaultProject, err := platformStore.GetOrCreateProjectByName(context.Background(), middleware.DefaultProjectName)
	require.NoError(t, err)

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

			id := testutil.TraceByExternalID(t, platformStore, defaultProject.ID, traceID).ID
			readRec := httptest.NewRecorder()
			router.ServeHTTP(readRec, httptest.NewRequest(http.MethodGet, "/api/traces/"+id.String(), nil))
			require.Equal(t, http.StatusOK, readRec.Code, readRec.Body.String())
			assert.Equal(t, &traceID, decodeJSONBody[TraceDetail](t, readRec).TraceId)
		})
	}
}

// A resent batch gets the duplicate result and the id of the stored batch, and stores
// nothing more.
func TestIngest_DuplicateBatchKeyReturnsTheStoredBatch(t *testing.T) {
	router, platformStore := newIngestRouter(t, "")
	project := testutil.UniqueID("duplicate")
	traceID := "duplicate-" + uuid.NewString()
	body := ingestBody(traceID)
	send := func() IngestResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/ingest", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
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
	duplicateProject, err := platformStore.GetOrCreateProjectByName(context.Background(), project)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"sessions": 1, "traces": 1, "spans": 1, "span_events": 1},
		projectRowCounts(t, platformStore, duplicateProject.ID))
}

// A batch_key resent with other records gets 409 and stores nothing, so the change is
// not dropped without a word. A resend of the stored batch is still a duplicate, also
// when its JSON orders keys and spaces differently (#379).
func TestIngest_ChangedBatchUnderAStoredBatchKeyIsAConflict(t *testing.T) {
	server, s, projectID := newIngestServer(t)
	batchKey := "changed-" + uuid.NewString()
	traceID := "trace-" + uuid.NewString()

	first := invokeIngest(t, server, projectID,
		`{"batch_key":"`+batchKey+`","traces":[{"trace_id":"`+traceID+`","name":"first","metadata":{"a":1,"b":2}}]}`)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	stored := decodeJSONBody[IngestResponse](t, first)
	require.NotNil(t, stored.BatchId)

	changed := invokeIngest(t, server, projectID,
		`{"batch_key":"`+batchKey+`","traces":[{"trace_id":"`+traceID+`","name":"second","metadata":{"a":1,"b":2}}]}`)
	require.Equal(t, http.StatusConflict, changed.Code, changed.Body.String())
	assert.Equal(t, "application/json", changed.Header().Get("Content-Type"))
	conflict := decodeJSONBody[Error](t, changed)
	assert.Equal(t, "batch_key_conflict", conflict.Code)
	assert.Contains(t, conflict.Message, stored.BatchId.String())
	assert.Equal(t, testutil.StrPtr("first"), testutil.TraceByExternalID(t, s, projectID, traceID).Name)

	resent := invokeIngest(t, server, projectID,
		`{ "traces": [ { "metadata": { "b": 2, "a": 1 }, "name": "first", "trace_id": "`+traceID+`" } ], "batch_key": "`+batchKey+`" }`)
	require.Equal(t, http.StatusOK, resent.Code, resent.Body.String())
	duplicate := decodeJSONBody[IngestResponse](t, resent)
	assert.Equal(t, Duplicate, duplicate.Status)
	assert.Equal(t, stored.BatchId, duplicate.BatchId)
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
	server, s, projectID := newIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]

	rec := invokeIngest(
		t,
		server,
		projectID,
		`{"batch_key":"batch-non-engine-null","traces":[{"trace_id":"`+traceID+`","name":"plain"}]}`,
	)

	require.Equal(t, http.StatusOK, rec.Code)

	trace := testutil.TraceByExternalID(t, s, projectID, traceID)

	assert.Nil(t, trace.EngineRunID)
	assert.Nil(t, trace.EngineDefinitionName)
	assert.Nil(t, trace.EngineDefinitionVersion)
	assert.Nil(t, trace.EngineProjectionState)
	assert.Nil(t, trace.EngineLatestHistoryID)
	assert.Nil(t, trace.EngineLastProjectedHistoryID)
	assert.Nil(t, trace.EngineProjectionUpdatedAt)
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
	server, s, projectID := newIngestServer(t)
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
		trace := testutil.TraceByExternalID(t, s, projectID, traceID)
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

// An event_type outside the contract's enum used to be stored with 200 and read back
// as custom (#382). It is now a 400, as an unknown span type or status is.
func TestIngest_RejectsUnknownEventType(t *testing.T) {
	server, s, projectID := newIngestServer(t)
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

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	body := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "validation_error", body.Code)
	assert.Contains(t, body.Message, "event[0] invalid event_type: workflow_step")
	count, err := s.CountTraces(context.Background(), store.BoundScope(projectID))
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestIngest_SnapshotMarkerRoundTripsThroughTimeline(t *testing.T) {
	server, s, projectID := newIngestServer(t)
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

	trace := testutil.TraceByExternalID(t, s, projectID, traceID)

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
	server, s, projectID := newIngestServer(t)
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

	session := requireSessionForTrace(t, s, requireTraceByExternalID(t, s, projectID, traceID))
	assert.Equal(t, sessionID, session.ExternalID)
	assert.Equal(t, "Support chat", derefString(session.Name))
	assert.Equal(t, "user-1", derefString(session.UserID))
	assert.Equal(t, map[string]any{"tier": "gold"}, jsonObject(t, session.Metadata))
}

// When a batch keeps losing lock conflicts with other writers, its retries run
// out. That is transient, so the client must get a retryable 503, not a 500.
func TestIngest_ConflictRetryExhaustionReturnsServiceUnavailable(t *testing.T) {
	server, s, projectID := newPostgresIngestServer(t)
	testutil.ForceInsertSQLState(t, s.Pool(), "ingest_batches", projectID, "40P01")

	rec := invokeIngest(t, server, projectID,
		`{"batch_key":"batch-conflict","traces":[{"trace_id":"trace-conflict"}]}`)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code, "body: %s", rec.Body.String())
	assert.Equal(t, "ingest_conflict", decodeJSONBody[Error](t, rec).Code)
}

// A trace's input and output are truncated past 64 KB like a span's, and the trace
// read now says so: a flag, the original size and the reason. A patch without the
// payload keeps its state. Trace metadata went in unbounded; it now has the span
// metadata bound (#382).
func TestIngest_TracePayloadTruncationReadsBack(t *testing.T) {
	server, s, projectID := newIngestServer(t)
	traceID := "trace-" + uuid.NewString()[:8]
	large := `"` + strings.Repeat("x", truncation.DefaultMaxBytes+1) + `"`
	send := func(batchKey, fields string) {
		t.Helper()
		rec := invokeIngest(t, server, projectID,
			`{"batch_key":"`+traceID+batchKey+`","traces":[{"trace_id":"`+traceID+`"`+fields+`}]}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	read := func() TraceDetail {
		t.Helper()
		trace := testutil.TraceByExternalID(t, s, projectID, traceID)
		rec := invokeGetTrace(t, server, projectID, trace.ID)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeJSONBody[TraceDetail](t, rec)
	}

	send("-1", `,"input":`+large+`,"output":"small","metadata":{"blob":`+large+`}`)
	detail := read()
	assert.Equal(t, testutil.Ptr(true), detail.InputTruncated)
	assert.Equal(t, testutil.Ptr(int64(len(large))), detail.InputOriginalSizeBytes)
	assert.Equal(t, testutil.Ptr("size_limit"), detail.InputTruncationReason)
	assert.Equal(t, testutil.Ptr(false), detail.OutputTruncated)
	assert.Nil(t, detail.OutputOriginalSizeBytes)
	assert.Nil(t, detail.OutputTruncationReason)
	require.NotNil(t, detail.Metadata)
	metadata, err := json.Marshal(*detail.Metadata)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(metadata), truncation.DefaultMaxBytes)

	send("-2", `,"output":`+large)
	detail = read()
	assert.Equal(t, testutil.Ptr(true), detail.InputTruncated, "a patch without input keeps its state")
	assert.Equal(t, testutil.Ptr(true), detail.OutputTruncated)

	send("-3", `,"input":"small"`)
	detail = read()
	assert.Equal(t, testutil.Ptr(false), detail.InputTruncated)
	assert.Nil(t, detail.InputOriginalSizeBytes)
	assert.Equal(t, "small", detail.Input)
}
