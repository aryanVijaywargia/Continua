package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

func TestQueryAnalytics(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	router := newProjectRouter(NewServer(s, nil), s)
	start := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "t", StartTime: &start})
	for i, model := range []*string{testutil.Ptr("gpt-y"), testutil.Ptr("gpt-x"), testutil.Ptr("gpt-x"), nil} {
		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: projectID, TraceID: trace.ID, SpanID: fmt.Sprintf("s%d", i), Name: "call", Type: "llm", Status: "completed", Level: "default",
			StartTime: start, EndTime: testutil.Ptr(start.Add(100 * time.Millisecond)), Model: model, PromptTokens: testutil.Ptr(int64(i + 4)),
		})
	}
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/analytics/query?project_id="+projectID.String(), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// The range is applied in UTC. A field without a value is absent.
	rec := post(`{"entity":"spans","measures":["sum_tokens","p95_duration_ms","sum_cost_usd"],"group_by":["model","day","hour"],
		"start_time_from":"2026-12-01T05:30:00+05:30","start_time_to":"2026-12-02T00:00:00.0000019Z","limit":2}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{
		"start_time_from": "2026-12-01T00:00:00Z", "start_time_to": "2026-12-02T00:00:00.000001Z", "groups_truncated": true,
		"groups": [
			{"model": "gpt-x", "day": "2026-12-01", "hour": "2026-12-01T09:00:00Z", "count": 2, "sum_tokens": 11, "p95_duration_ms": 100},
			{"day": "2026-12-01", "hour": "2026-12-01T09:00:00Z", "count": 1, "sum_tokens": 7, "p95_duration_ms": 100}
		]}`, rec.Body.String())

	const timeRange = `"start_time_from":"2026-12-01T00:00:00Z","start_time_to":"2026-12-02T00:00:00Z"`
	rec = post(`{"entity":"traces","measures":["sum_cost_usd"],"order_by":"count",` + timeRange + `}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp := decodeJSONBody[AnalyticsQueryResponse](t, rec)
	require.Len(t, resp.Groups, 1)
	assert.EqualValues(t, 1, resp.Groups[0].Count)
	assert.False(t, resp.GroupsTruncated)

	rec = post(`{"entity":"spans","measures":["count"],"start_time_from":"2026-12-01","start_time_to":"2026-12-02"}`)
	assert.Equal(t, `"2026-12-01" is not an RFC 3339 time, such as 2026-12-01T00:00:00Z`, decodeJSONBody[Error](t, rec).Message)

	for _, tt := range []struct{ body, code string }{
		{`{"entity":"spans","measures":["count"]}`, "invalid_request"},
		{`{"entity":"spans","measures":["count"],"start_time_from":"yesterday"}`, "invalid_json"},
		{`{"entity":"spans",` + timeRange + `}`, "invalid_request"},
		{`{"measures":["count"],` + timeRange + `}`, "invalid_request"},
		{`{"entity":"spans","measures":["count(*)"],` + timeRange + `}`, "invalid_request"},
		{`{"entity":"spans","measures":["count"],"group_by":["name; DROP TABLE spans"],` + timeRange + `}`, "invalid_request"},
		{`{"entity":"spans","measures":["count"],"order_by":"1; DROP TABLE spans",` + timeRange + `}`, "invalid_request"},
		{`{"entity":"traces","measures":["count"],"group_by":["model"],` + timeRange + `}`, "invalid_request"},
		{`{"entity":"traces","measures":["count"],"filters":[{"field":"trace_name","op":"eq","value":"a"}],` + timeRange + `}`, "invalid_filter"},
	} {
		rec := post(tt.body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, tt.body)
		assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code, tt.body)
	}
}

func TestQueryAnalyticsThatRunsOutOfTimeAsksForANarrowerOne(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.WithValue(context.Background(), middleware.ProjectIDKey, testutil.CreateProject(t, s).ID)
	ctx, cancel := context.WithDeadline(ctx, time.Now())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(
		`{"entity":"spans","measures":["count"],"start_time_from":"2026-12-01T00:00:00Z","start_time_to":"2026-12-02T00:00:00Z"}`))
	rec := httptest.NewRecorder()
	NewServer(s, nil).QueryAnalytics(rec, req.WithContext(ctx), QueryAnalyticsParams{})
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Equal(t, "query_too_broad", decodeJSONBody[Error](t, rec).Code)
}
