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

	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

func TestGetSessionCompare_MissingRequiredQueryParamReturns400(t *testing.T) {
	server := NewServer(nil, nil)
	handler := Handler(server)
	sessionID := uuid.New()

	testCases := []struct {
		name         string
		query        string
		missingParam string
	}{
		{
			name:         "missing baseline trace id",
			query:        "?candidate_trace_id=" + uuid.NewString(),
			missingParam: "baseline_trace_id",
		},
		{
			name:         "missing candidate trace id",
			query:        "?baseline_trace_id=" + uuid.NewString(),
			missingParam: "candidate_trace_id",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+sessionID.String()+"/compare"+tc.query, nil)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			require.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.missingParam)
			assert.True(t, strings.Contains(rec.Body.String(), "is required"), "expected required-param error, got %q", rec.Body.String())
		})
	}
}

func TestGetSessionCompare_MissingSessionReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	rec := invokeGetSessionCompare(t, server, uuid.New(), uuid.New(), uuid.New(), uuid.New())
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
	assert.Equal(t, "Session or trace not found", resp.Message)
}

func TestGetSessionCompare_ProjectScopingReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID
	session := createSessionRecord(t, s, projectBID, "compare-scoped", "Scoped", "user-42")
	baseline := createCompareTraceRecord(t, s, projectBID, session.ID, "trace-b", "Baseline", "completed", time.Date(2026, 3, 25, 10, 0, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 10, 1, 0, 0, time.UTC)))
	candidate := createCompareTraceRecord(t, s, projectBID, session.ID, "trace-c", "Candidate", "completed", time.Date(2026, 3, 25, 10, 2, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 10, 3, 0, 0, time.UTC)))

	rec := invokeGetSessionCompare(t, server, projectAID, session.ID, baseline.ID, candidate.ID)
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
}

func TestGetSessionCompare_TraceNotInSessionReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	session := createSessionRecord(t, s, projectID, "compare-main", "Main", "user-42")
	otherSession := createSessionRecord(t, s, projectID, "compare-other", "Other", "user-42")
	baseline := createCompareTraceRecord(t, s, projectID, session.ID, "trace-b", "Baseline", "completed", time.Date(2026, 3, 25, 11, 0, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 11, 1, 0, 0, time.UTC)))
	candidate := createCompareTraceRecord(t, s, projectID, otherSession.ID, "trace-c", "Candidate", "completed", time.Date(2026, 3, 25, 11, 2, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 11, 3, 0, 0, time.UTC)))

	rec := invokeGetSessionCompare(t, server, projectID, session.ID, baseline.ID, candidate.ID)
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
}

func TestGetSessionCompare_IdenticalTraceIDsReturn400(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	session := createSessionRecord(t, s, projectID, "compare-identical", "Identical", "user-42")
	trace := createCompareTraceRecord(t, s, projectID, session.ID, "trace-same", "Trace", "completed", time.Date(2026, 3, 25, 12, 0, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 12, 1, 0, 0, time.UTC)))

	rec := invokeGetSessionCompare(t, server, projectID, session.ID, trace.ID, trace.ID)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "invalid_compare_request", resp.Code)
	assert.Equal(t, "Baseline and candidate traces must be different", resp.Message)
}

func TestGetSessionCompare_RunningTraceReturns400(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	session := createSessionRecord(t, s, projectID, "compare-running", "Running", "user-42")
	baseline := createCompareTraceRecord(t, s, projectID, session.ID, "trace-b", "Baseline", "completed", time.Date(2026, 3, 25, 13, 0, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 13, 1, 0, 0, time.UTC)))
	candidate := createCompareTraceRecord(t, s, projectID, session.ID, "trace-c", "Candidate", "running", time.Date(2026, 3, 25, 13, 2, 0, 0, time.UTC), nil)

	rec := invokeGetSessionCompare(t, server, projectID, session.ID, baseline.ID, candidate.ID)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "invalid_compare_request", resp.Code)
	assert.Equal(t, "Both traces must be terminal to compare", resp.Message)
}

func TestGetSessionCompare_TooLargeReturns422WithDetail(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	session := createSessionRecord(t, s, projectID, "compare-too-large", "Too Large", "user-42")
	baseline := createCompareTraceRecord(t, s, projectID, session.ID, "trace-b", "Baseline", "completed", time.Date(2026, 3, 25, 14, 0, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 14, 1, 0, 0, time.UTC)))
	candidate := createCompareTraceRecord(t, s, projectID, session.ID, "trace-c", "Candidate", "completed", time.Date(2026, 3, 25, 14, 2, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 14, 3, 0, 0, time.UTC)))

	for i := 0; i < store.SessionCompareMaxSpans+1; i++ {
		createCompareSpanRecord(
			t,
			s,
			projectID,
			baseline.ID,
			"baseline-span-"+uuid.NewString(),
			nil,
			"Baseline Span",
			"tool",
			"completed",
			time.Date(2026, 3, 25, 14, 0, 0, 0, time.UTC).Add(time.Duration(i)*time.Second),
			timePtr(time.Date(2026, 3, 25, 14, 0, 1, 0, time.UTC).Add(time.Duration(i)*time.Second)),
			nil,
			nil,
			nil,
			0,
			0,
		)
	}

	rec := invokeGetSessionCompare(t, server, projectID, session.ID, baseline.ID, candidate.ID)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)

	resp := decodeJSONBody[ComparisonTooLargeError](t, rec)
	assert.Equal(t, "comparison_too_large", resp.Code)
	assert.Equal(t, store.SessionCompareMaxSpans+1, resp.Detail.BaselineSpanCount)
	assert.Equal(t, 0, resp.Detail.CandidateSpanCount)
	assert.Equal(t, store.SessionCompareMaxSpans, resp.Detail.MaxSpans)
	assert.Equal(t, store.SessionCompareMaxSemanticEvents, resp.Detail.MaxSemanticEvents)
}

func TestGetSessionCompare_TooManySemanticEventsReturns422WithDetail(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	session := createSessionRecord(t, s, projectID, "compare-too-many-semantics", "Too Many Semantics", "user-42")
	baseline := createCompareTraceRecord(t, s, projectID, session.ID, "trace-b", "Baseline", "completed", time.Date(2026, 3, 25, 14, 30, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 14, 31, 0, 0, time.UTC)))
	candidate := createCompareTraceRecord(t, s, projectID, session.ID, "trace-c", "Candidate", "completed", time.Date(2026, 3, 25, 14, 32, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 14, 33, 0, 0, time.UTC)))

	createCompareSpanRecord(
		t,
		s,
		projectID,
		baseline.ID,
		"shared-root",
		nil,
		"Baseline Span",
		"tool",
		"completed",
		time.Date(2026, 3, 25, 14, 30, 0, 0, time.UTC),
		timePtr(time.Date(2026, 3, 25, 14, 30, 1, 0, time.UTC)),
		nil,
		nil,
		nil,
		0,
		0,
	)

	for i := 0; i < store.SessionCompareMaxSemanticEvents+1; i++ {
		createCompareSemanticEventRecord(
			t,
			s,
			projectID,
			baseline.ID,
			"shared-root",
			"decision",
			time.Date(2026, 3, 25, 14, 30, 0, 0, time.UTC).Add(time.Duration(i)*time.Millisecond),
			int32PtrCompare(int32(i+1)),
			"decision",
			map[string]any{"question": "Which path?"},
		)
	}

	rec := invokeGetSessionCompare(t, server, projectID, session.ID, baseline.ID, candidate.ID)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)

	resp := decodeJSONBody[ComparisonTooLargeError](t, rec)
	assert.Equal(t, "comparison_too_large", resp.Code)
	assert.Equal(t, store.SessionCompareMaxSemanticEvents+1, resp.Detail.BaselineSemanticCount)
	assert.Equal(t, 0, resp.Detail.CandidateSemanticCount)
	assert.Equal(t, store.SessionCompareMaxSpans, resp.Detail.MaxSpans)
	assert.Equal(t, store.SessionCompareMaxSemanticEvents, resp.Detail.MaxSemanticEvents)
}

func TestGetSessionCompare_EmptyComparisonReturns200(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	session := createSessionRecord(t, s, projectID, "compare-empty", "Empty", "user-42")
	baseline := createCompareTraceRecord(t, s, projectID, session.ID, "trace-b", "Baseline", "completed", time.Date(2026, 3, 25, 15, 0, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 15, 1, 0, 0, time.UTC)))
	candidate := createCompareTraceRecord(t, s, projectID, session.ID, "trace-c", "Candidate", "completed", time.Date(2026, 3, 25, 15, 2, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 15, 3, 0, 0, time.UTC)))

	rec := invokeGetSessionCompare(t, server, projectID, session.ID, baseline.ID, candidate.ID)
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[SessionCompareResponse](t, rec)
	assert.Equal(t, session.ExternalID, resp.Session.ExternalId)
	assert.Empty(t, resp.SpanDiffs)
	assert.Equal(t, 0, resp.Summary.TotalSpansBaseline)
	assert.Equal(t, 0, resp.Summary.TotalSpansCandidate)
	assert.Equal(t, 0, resp.Summary.TotalSemanticBaseline)
	assert.Equal(t, 0, resp.Summary.TotalSemanticCandidate)
}

func TestGetSessionCompare_EmptyChangedFieldsStayArraysOnWire(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	session := createSessionRecord(t, s, projectID, "compare-empty-fields", "Empty Fields", "user-42")
	baseline := createCompareTraceRecord(t, s, projectID, session.ID, "trace-b", "Baseline", "completed", time.Date(2026, 3, 25, 15, 30, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 15, 31, 0, 0, time.UTC)))
	candidate := createCompareTraceRecord(t, s, projectID, session.ID, "trace-c", "Candidate", "completed", time.Date(2026, 3, 25, 15, 32, 0, 0, time.UTC), timePtr(time.Date(2026, 3, 25, 15, 33, 0, 0, time.UTC)))

	createCompareSpanRecord(
		t,
		s,
		projectID,
		baseline.ID,
		"baseline-only",
		nil,
		"Baseline only",
		"tool",
		"completed",
		time.Date(2026, 3, 25, 15, 30, 0, 0, time.UTC),
		timePtr(time.Date(2026, 3, 25, 15, 30, 1, 0, time.UTC)),
		nil,
		nil,
		nil,
		0,
		0,
	)
	createCompareSemanticEventRecord(
		t,
		s,
		projectID,
		baseline.ID,
		"baseline-only",
		"decision",
		time.Date(2026, 3, 25, 15, 30, 0, 500_000_000, time.UTC),
		int32PtrCompare(1),
		"Choose baseline",
		map[string]any{"question": "Choose?", "chosen": "baseline"},
	)

	rec := invokeGetSessionCompare(t, server, projectID, session.ID, baseline.ID, candidate.ID)
	require.Equal(t, http.StatusOK, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	spanDiffs, ok := body["span_diffs"].([]any)
	require.True(t, ok)
	require.Len(t, spanDiffs, 1)

	row, ok := spanDiffs[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{}, row["changed_fields"])

	semanticGroups, ok := row["semantic_groups"].([]any)
	require.True(t, ok)
	require.Len(t, semanticGroups, 1)

	group, ok := semanticGroups[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{}, group["changed_fields"])
}

func invokeGetSessionCompare(
	t *testing.T,
	server *Server,
	projectID uuid.UUID,
	sessionID uuid.UUID,
	baselineTraceID uuid.UUID,
	candidateTraceID uuid.UUID,
) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+sessionID.String()+"/compare", nil)
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.GetSessionCompare(rec, req.WithContext(ctx), sessionID, GetSessionCompareParams{
		BaselineTraceId:  baselineTraceID,
		CandidateTraceId: candidateTraceID,
	})

	return rec
}

func createCompareTraceRecord(
	t *testing.T,
	s store.Store,
	projectID uuid.UUID,
	sessionID uuid.UUID,
	traceID string,
	name string,
	status string,
	startedAt time.Time,
	endedAt *time.Time,
) store.Trace {
	t.Helper()

	return testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		SessionID: &sessionID,
		TraceID:   traceID,
		Name:      &name,
		Status:    status,
		StartTime: &startedAt,
		EndTime:   endedAt,
	})
}

func createCompareSpanRecord(
	t *testing.T,
	s store.Store,
	projectID uuid.UUID,
	traceID uuid.UUID,
	spanID string,
	parentSpanID *string,
	name string,
	spanType string,
	status string,
	startedAt time.Time,
	endedAt *time.Time,
	statusMessage *string,
	model *string,
	sequence *int32,
	promptTokens int64,
	completionTokens int64,
) {
	t.Helper()

	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID:        projectID,
		TraceID:          traceID,
		SpanID:           spanID,
		ParentSpanID:     parentSpanID,
		Name:             name,
		Type:             spanType,
		Status:           status,
		StatusMessage:    statusMessage,
		Level:            "default",
		StartTime:        startedAt,
		EndTime:          endedAt,
		Model:            model,
		PromptTokens:     &promptTokens,
		CompletionTokens: &completionTokens,
		Sequence:         sequence,
	})
}

func createCompareSemanticEventRecord(
	t *testing.T,
	s store.Store,
	projectID uuid.UUID,
	traceID uuid.UUID,
	spanID string,
	eventType string,
	eventAt time.Time,
	sequence *int32,
	message string,
	payload map[string]any,
) {
	t.Helper()

	eventPayload, err := json.Marshal(payload)
	require.NoError(t, err)

	testutil.InsertSpanEvent(t, s, &store.InsertSpanEventParams{
		ProjectID: projectID,
		TraceID:   traceID,
		SpanID:    spanID,
		EventType: eventType,
		Level:     "info",
		EventTs:   &eventAt,
		Sequence:  sequence,
		Message:   &message,
		Payload:   eventPayload,
	})
}

func int32PtrCompare(value int32) *int32 {
	return &value
}

func timePtr(ts time.Time) *time.Time {
	return &ts
}
