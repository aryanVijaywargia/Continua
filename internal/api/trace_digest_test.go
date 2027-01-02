package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

var digestBase = time.Date(2026, 3, 7, 10, 0, 0, 0, time.UTC)

func digestAt(seconds int) *time.Time {
	return testutil.Ptr(digestBase.Add(time.Duration(seconds) * time.Second))
}

// getTraceResource reads a path below /api/traces/{id} through the router, as a
// client does.
func getTraceResource(
	t *testing.T, s store.Store, projectID, traceID uuid.UUID, path string, query url.Values,
) *httptest.ResponseRecorder {
	t.Helper()
	if query == nil {
		query = url.Values{}
	}
	query.Set("project_id", projectID.String())
	req := httptest.NewRequest(http.MethodGet, "/api/traces/"+traceID.String()+path+"?"+query.Encode(), nil)
	rec := httptest.NewRecorder()
	newProjectRouter(NewServer(s, nil), s).ServeHTTP(rec, req)
	return rec
}

func TestGetTraceDigest_FailedTrace(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(t, s, projectID, "failed", digestBase, digestAt(30))
	root := testutil.StrPtr("root")
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "root", Name: "Agent", Type: "agent",
		Status: "failed", Level: "default", StartTime: digestBase, EndTime: digestAt(30),
	})
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "llm/1", ParentSpanID: root, Name: "Plan", Type: "llm",
		Status: "completed", Level: "default", StartTime: digestBase, EndTime: digestAt(4),
		Input: []byte(`{"prompt":"SECRET PROMPT"}`), PromptTokens: testutil.Int64Ptr(100), CompletionTokens: testutil.Int64Ptr(20),
		TotalCost: testutil.Ptr(0.25),
	})
	toolSpan := upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "charge card", ParentSpanID: root, Name: "Charge card", Type: "tool",
		Status: "error", Level: "error", StartTime: *digestAt(5), EndTime: digestAt(25),
	})
	insertTimelineEvent(t, s, projectID, trace.ID, "charge card", "effect", "info", *digestAt(10), nil, "charge", map[string]any{
		"effect_kind": "payment", "has_external_side_effect": true, "idempotent": false,
	})
	insertTimelineEvent(t, s, projectID, trace.ID, "charge card", "error", "error", *digestAt(24), nil, "card declined\nstack trace", nil)

	rec := getTraceResource(t, s, projectID, trace.ID, "/digest", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "SECRET PROMPT")
	got := decodeJSONBody[TraceDigest](t, rec)

	assert.Equal(t, TraceDigestTraceStatus("FAILED"), got.Trace.Status)
	assert.Equal(t, trace.ID, got.Trace.Id)
	assert.Equal(t, TraceDigestTotals{
		SpanCount: 3, FailedSpanCount: 2, ErrorEventCount: 3, TokensIn: 100, TokensOut: 20, CostUsd: testutil.Ptr(float32(0.25)),
	}, got.Totals)

	failedTool := TraceDigestSpan{
		TraceId: trace.ID, SpanId: "charge card", SpanUuid: toolSpan.ID, Name: "Charge card", Kind: "TOOL", Status: "FAILED",
		DurationMs: testutil.Int64Ptr(20_000), ErrorPreview: testutil.StrPtr("card declined"),
		RetrySafety: testutil.Ptr(RetrySafetyClassification("unsafe")),
	}
	require.NotNil(t, got.Failure)
	assert.Equal(t, failedTool, got.Failure.Span)
	assert.True(t, digestAt(25).Equal(*got.Failure.FailedAt))
	assert.Equal(t, []string{"root", "charge card"}, digestSpanIDs(got.Failure.Breadcrumb))
	assert.Equal(t, []TraceDigestSpan{failedTool}, got.RootCauseCandidates)
	assert.Equal(t, []string{"charge card", "root"}, digestSpanIDs(got.FailingSpans))

	require.NotNil(t, got.RetrySafety)
	assert.Equal(t, RetrySafetyClassification("unsafe"), got.RetrySafety.Classification)
	assert.Equal(t, TraceDigestRetrySafetyReason("mutating_non_idempotent"), got.RetrySafety.Reason)
	assert.NotEmpty(t, got.RetrySafety.Explanation)
	assert.Equal(t, "payment", deref(got.RetrySafety.EffectKind))
	require.NotNil(t, got.RetrySafety.Span)
	assert.Equal(t, "charge card", got.RetrySafety.Span.SpanId)

	assert.Nil(t, got.WaitStall)
	assert.Equal(t, []string{"root", "charge card"}, digestSpanIDs(got.SlowestPath))
}

func TestGetTraceDigest_RunningTrace(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(t, s, projectID, "running", digestBase, nil)
	createTimelineSpan(t, s, projectID, trace.ID, "approval", "Approval", "running", digestBase, nil)
	insertTimelineEvent(t, s, projectID, trace.ID, "approval", "wait", "info", *digestAt(1), nil, "waiting", map[string]any{
		"wait_kind": "human_approval", "phase": "entered", "wait_id": "w1",
	})

	rec := getTraceResource(t, s, projectID, trace.ID, "/digest", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := decodeJSONBody[TraceDigest](t, rec)

	assert.Nil(t, got.Failure)
	assert.Nil(t, got.RetrySafety)
	assert.Empty(t, got.FailingSpans)
	require.NotNil(t, got.WaitStall)
	assert.Equal(t, TraceDigestWaitStallClassification("declared_wait"), got.WaitStall.Classification)
	assert.Equal(t, "human_approval", deref(got.WaitStall.WaitKind))
	require.NotNil(t, got.WaitStall.Span)
	assert.Equal(t, "approval", got.WaitStall.Span.SpanId)
}

func TestTraceAgentReads_ProjectScopingReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	otherProjectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(t, s, projectID, "completed", digestBase, digestAt(1))

	assert.Equal(t, http.StatusNotFound, getTraceResource(t, s, otherProjectID, trace.ID, "/digest", nil).Code)
	assert.Equal(t, http.StatusNotFound,
		getTraceResource(t, s, otherProjectID, trace.ID, "/find", url.Values{"pattern": {"x"}}).Code)
}

func TestFindInTrace(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(t, s, projectID, "completed", digestBase, digestAt(10))
	first := upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "fetch", Name: "Fetch timeout page", Type: "tool",
		Status: "error", StatusMessage: testutil.StrPtr("Timeout after 30s"), Level: "error",
		StartTime: digestBase, EndTime: digestAt(2),
		Input:  []byte(`{"url":"https://example.com","timeout":30}`),
		Output: []byte(`"line one\ntimeout: upstream"`),
	})
	upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "answer", Name: "Answer", Type: "llm",
		Status: "completed", Level: "default", StartTime: *digestAt(3), EndTime: digestAt(4),
		Metadata: []byte(`{"note":"no timeouts here"}`),
	})

	tests := []struct {
		name        string
		query       url.Values
		wantMatches []string
		wantHasMore bool
	}{
		{
			name:        "all fields in span order",
			query:       url.Values{"pattern": {"(?i)timeout"}},
			wantMatches: []string{"fetch name 6", "fetch status_message 0", "fetch input 37", "fetch output 9", "answer metadata 16"},
		},
		{
			name:        "selected fields",
			query:       url.Values{"pattern": {"timeout"}, "fields": {"output", "name"}},
			wantMatches: []string{"fetch output 9", "fetch name 6"},
		},
		{
			name:        "limit",
			query:       url.Values{"pattern": {"(?i)timeout"}, "limit": {"2"}},
			wantMatches: []string{"fetch name 6", "fetch status_message 0"},
			wantHasMore: true,
		},
		{name: "no match", query: url.Values{"pattern": {"absent"}}, wantMatches: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := getTraceResource(t, s, projectID, trace.ID, "/find", tt.query)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			got := decodeJSONBody[TraceFindResult](t, rec)

			matches := make([]string, len(got.Matches))
			for i, match := range got.Matches {
				matches[i] = match.SpanId + " " + string(match.Field) + " " + strconv.Itoa(match.Offset)
			}
			assert.Equal(t, tt.wantMatches, matches)
			assert.Equal(t, tt.wantHasMore, got.HasMore)
		})
	}

	rec := getTraceResource(t, s, projectID, trace.ID, "/find", url.Values{"pattern": {"upstream"}})
	got := decodeJSONBody[TraceFindResult](t, rec)
	require.Len(t, got.Matches, 1)
	assert.Equal(t, TraceFindMatch{
		TraceId: trace.ID, SpanId: "fetch", SpanUuid: first.ID, SpanName: "Fetch timeout page", Field: TraceFindFieldOutput,
		Offset: 18, Snippet: "line one timeout: upstream",
	}, got.Matches[0])
}

func TestFindInTrace_CapsMatchesAndSnippets(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(t, s, projectID, "completed", digestBase, digestAt(10))
	upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "big", Name: "Big", Type: "tool", Status: "completed", Level: "default",
		StartTime: digestBase, Output: []byte(`"` + strings.Repeat("needle ", 2000) + `"`),
	})

	rec := getTraceResource(t, s, projectID, trace.ID, "/find", url.Values{"pattern": {".+"}, "fields": {"output"}, "limit": {"500"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := decodeJSONBody[TraceFindResult](t, rec)
	require.Len(t, got.Matches, 1)
	assert.Less(t, len(got.Matches[0].Snippet), 400)

	rec = getTraceResource(t, s, projectID, trace.ID, "/find", url.Values{"pattern": {"needle"}, "limit": {"500"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got = decodeJSONBody[TraceFindResult](t, rec)
	assert.Len(t, got.Matches, int(maxFindLimit))
	assert.True(t, got.HasMore)
}

func TestFindInTrace_ReportsAnIncompleteSearch(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(t, s, projectID, "completed", digestBase, digestAt(10))
	upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "long", Name: "needle", Type: "tool", Status: "error", Level: "error",
		StatusMessage: testutil.StrPtr(strings.Repeat("x", 300<<10) + "needle"), StartTime: digestBase,
	})

	t.Run("a very long field is searched in part", func(t *testing.T) {
		got := decodeJSONBody[TraceFindResult](t, getTraceResource(t, s, projectID, trace.ID, "/find", url.Values{"pattern": {"needle"}}))
		require.Len(t, got.Matches, 1)
		assert.Equal(t, TraceFindFieldName, got.Matches[0].Field)
		assert.False(t, got.HasMore)
		assert.True(t, got.Incomplete)
	})

	t.Run("the search stops at the deadline", func(t *testing.T) {
		scope := store.BoundScope(projectID)
		spans, err := s.ListSpanSummariesByTrace(context.Background(), scope, trace.ID)
		require.NoError(t, err)
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		matches, complete, err := NewServer(s, nil).findInSpans(ctx, scope, spans, regexp.MustCompile("needle"), allFindFields, 10)
		require.NoError(t, err)
		assert.Empty(t, matches)
		assert.False(t, complete)
	})
}

func TestFindInTrace_InvalidQueryReturns400(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(t, s, projectID, "completed", digestBase, digestAt(1))

	for name, query := range map[string]url.Values{
		"missing pattern": {},
		"invalid regex":   {"pattern": {"("}},
		"slow regex":      {"pattern": {strings.Repeat(".{0,1000}", 3)}},
		"unknown field":   {"pattern": {"x"}, "fields": {"name", "thinking"}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, http.StatusBadRequest, getTraceResource(t, s, projectID, trace.ID, "/find", query).Code)
		})
	}
}

func TestGetSpanPayload_Window(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := createTimelineTrace(t, s, projectID, "completed", digestBase, digestAt(10))
	span := upsertSpanRecord(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "chat", Name: "Chat", Type: "llm", Status: "completed", Level: "default",
		StartTime: digestBase, EndTime: digestAt(1),
		Input:  []byte(`{"messages":[{"role":"user","content":"Why did the build fail?\nerror: exit 2\nthanks"}]}`),
		Output: []byte(`"` + strings.Repeat("0123456789", 500) + `"`),
	})
	path := "/spans/" + span.ID.String() + "/payload"

	tests := []struct {
		name  string
		query url.Values
		want  SpanPayload
	}{
		{
			name:  "first window at the default size",
			query: url.Values{"json_path": {"output"}},
			want: SpanPayload{
				Text: testutil.StrPtr(strings.Repeat("0123456789", 400)), Offset: testutil.IntPtr(0),
				TotalChars: testutil.IntPtr(5000), NextOffset: testutil.IntPtr(4000),
			},
		},
		{
			name:  "last window",
			query: url.Values{"json_path": {"output"}, "offset": {"4995"}, "max_chars": {"10"}},
			want:  SpanPayload{Text: testutil.StrPtr("56789"), Offset: testutil.IntPtr(4995), TotalChars: testutil.IntPtr(5000)},
		},
		{
			name:  "json_path to a string gives its contents",
			query: url.Values{"json_path": {"input.messages.0.content"}, "max_chars": {"23"}},
			want: SpanPayload{
				Text: testutil.StrPtr("Why did the build fail?"), Offset: testutil.IntPtr(0),
				TotalChars: testutil.IntPtr(44), NextOffset: testutil.IntPtr(23),
			},
		},
		{
			name:  "grep keeps matching lines",
			query: url.Values{"json_path": {"input.messages.0.content"}, "grep": {"^error|thanks"}},
			want: SpanPayload{
				Text: testutil.StrPtr("error: exit 2\nthanks"), Offset: testutil.IntPtr(0), TotalChars: testutil.IntPtr(20),
				Incomplete: testutil.Ptr(false),
			},
		},
		{
			name:  "the whole payload is indented JSON",
			query: url.Values{"max_chars": {"15"}},
			want: SpanPayload{
				Text: testutil.StrPtr("{\n  \"input\": {\n"), Offset: testutil.IntPtr(0),
				TotalChars: testutil.IntPtr(5168), NextOffset: testutil.IntPtr(15),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := getTraceResource(t, s, projectID, trace.ID, path, tt.query)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, tt.want, decodeJSONBody[SpanPayload](t, rec))
		})
	}

	t.Run("a find match offset is a window offset", func(t *testing.T) {
		rec := getTraceResource(t, s, projectID, trace.ID, "/find", url.Values{"pattern": {"error: exit"}})
		match := decodeJSONBody[TraceFindResult](t, rec).Matches[0]
		rec = getTraceResource(t, s, projectID, trace.ID, path, url.Values{
			"json_path": {string(match.Field)}, "offset": {strconv.Itoa(match.Offset)}, "max_chars": {"11"},
		})
		assert.Equal(t, "error: exit", deref(decodeJSONBody[SpanPayload](t, rec).Text))
	})

	for name, query := range map[string]url.Values{
		"unknown json_path":   {"json_path": {"output.missing"}},
		"json_path too long":  {"json_path": {strings.Repeat("a", 501)}},
		"invalid grep":        {"grep": {"("}},
		"negative offset":     {"offset": {"-1"}},
		"max_chars too large": {"max_chars": {"10001"}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, http.StatusBadRequest, getTraceResource(t, s, projectID, trace.ID, path, query).Code)
		})
	}
}

// Ingest stores the output of json.Marshal, which escapes <, > and &. The store must
// give the text that the producer sent.
func TestTraceSearch_FindsCharactersThatJSONMarshalEscapes(t *testing.T) {
	server, s, projectID := newIngestServer(t)
	rec := invokeIngest(t, server, projectID, `{
		"batch_key":"escapes",
		"traces":[{"trace_id":"escapes","name":"Escapes","start_time":"2026-03-07T10:00:00Z"}],
		"spans":[{"trace_id":"escapes","span_id":"page","name":"Page","type":"tool","start_time":"2026-03-07T10:00:00Z",
			"output":{"html":["<title>Q&A</title>"]}}]
	}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	trace := testutil.TraceByExternalID(t, s, projectID, "escapes")

	found := decodeJSONBody[TraceFindResult](t, getTraceResource(t, s, projectID, trace.ID, "/find", url.Values{"pattern": {"<title>Q&A</title>"}}))
	require.Len(t, found.Matches, 1)
	assert.Equal(t, `{ "html": [ "<title>Q&A</title>" ] }`, found.Matches[0].Snippet)

	window := decodeJSONBody[SpanPayload](t, getTraceResource(t, s, projectID, trace.ID,
		"/spans/"+found.Matches[0].SpanUuid.String()+"/payload", url.Values{"grep": {"Q&A"}}))
	assert.Equal(t, `      "<title>Q&A</title>"`, deref(window.Text))
}

// A grep that stops early must not look like a text with no matching line.
func TestSpanPayloadWindow_ReportsAnIncompleteGrep(t *testing.T) {
	payload := &store.SpanPayload{Output: []byte(`"error: one\nerror: two"`)}
	params := &GetSpanPayloadParams{Grep: testutil.StrPtr("error")}

	window, err := spanPayloadWindow(context.Background(), payload, params)
	require.NoError(t, err)
	assert.NotEmpty(t, *window.Text)
	assert.Equal(t, testutil.Ptr(false), window.Incomplete)

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	window, err = spanPayloadWindow(ctx, payload, params)
	require.NoError(t, err)
	assert.Empty(t, *window.Text)
	assert.Equal(t, testutil.Ptr(true), window.Incomplete)
}

func digestSpanIDs(spans []TraceDigestSpan) []string {
	ids := make([]string, len(spans))
	for i := range spans {
		ids[i] = spans[i].SpanId
	}
	return ids
}

// A call abandoned through the protocol did not go upstream: the digest of the run's
// trace counts it apart and finds the failure in the call that failed.
func TestGetTraceDigestOfAnAbandonedCall(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	runPath, tracePath := "/v1/runs/"+run.Id.String(), "/api/traces/"+run.TraceId.String()
	abandoned := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{"pr":1}`))
	postOK[RunStep](t, f, runPath+"/calls/1:abandon", `{"client_call_id":"c1"}`)
	spans := getOK[SpanList](t, f, tracePath+"/spans").Spans
	require.Len(t, spans, 1)
	assert.Equal(t, abandoned.SpanId, spans[0].SpanId)
	assert.Equal(t, SpanStatus("COMPLETED"), spans[0].Status, "nothing failed")
	assert.Equal(t, "The call did not go upstream.", *spans[0].ErrorMessage)

	d := getOK[TraceDigest](t, f, tracePath+"/digest")
	assert.Equal(t, 1, d.Totals.AbandonedCallCount)
	assert.Zero(t, d.Totals.FailedSpanCount)
	assert.Zero(t, d.Totals.ErrorEventCount)
	assert.Nil(t, d.Failure)
	assert.Empty(t, d.RootCauseCandidates)
	assert.Empty(t, d.FailingSpans)

	failed := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c2", `{"pr":2}`))
	postOK[RunStep](t, f, runPath+"/calls/2:complete", `{"client_call_id":"c2","error":"boom"}`)
	postOK[Run](t, f, runPath+"/finish", `{"status":"failed","error":"exit status 1"}`)

	d = getOK[TraceDigest](t, f, tracePath+"/digest")
	assert.Equal(t, 1, d.Totals.AbandonedCallCount)
	assert.Equal(t, 1, d.Totals.FailedSpanCount)
	assert.Equal(t, 1, d.Totals.ErrorEventCount)
	require.NotNil(t, d.Failure)
	assert.Equal(t, failed.SpanId, d.Failure.Span.SpanId)
	require.Len(t, d.RootCauseCandidates, 1)
	assert.Equal(t, failed.SpanId, d.RootCauseCandidates[0].SpanId)
	require.Len(t, d.FailingSpans, 1)
	require.NotNil(t, d.RetrySafety.Span)
	assert.Equal(t, failed.SpanId, d.RetrySafety.Span.SpanId)
}
