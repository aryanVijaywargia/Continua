package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every error below /api/ and /v1/ is the JSON {code,message} error. A bad query or
// path parameter, an unknown route and a wrong method answered with a text/plain body,
// and an unknown status or sort_dir was ignored (#382).
func TestNewRouter_APIErrorsAreJSON(t *testing.T) {
	router, _ := newIngestRouter(t, "")

	tests := []struct {
		method, target string
		wantStatus     int
		wantCode       string
		wantMessage    string
		wantAllow      []string
	}{
		{http.MethodGet, "/api/traces/not-a-uuid", http.StatusBadRequest, "invalid_request", "parameter id", nil},
		{http.MethodGet, "/api/traces?start_time_from=notadate", http.StatusBadRequest, "invalid_request", "parameter start_time_from", nil},
		{http.MethodGet, "/api/traces?limit=many", http.StatusBadRequest, "invalid_request", "parameter limit", nil},
		{http.MethodGet, "/api/traces?session_id=nope", http.StatusBadRequest, "invalid_request", "parameter session_id", nil},
		{http.MethodGet, "/api/traces?has_errors=maybe", http.StatusBadRequest, "invalid_request", "parameter has_errors", nil},
		{http.MethodGet, "/api/traces?status=bogus", http.StatusBadRequest, "invalid_request", `status "bogus"`, nil},
		{http.MethodGet, "/api/traces?sort_dir=sideways", http.StatusBadRequest, "invalid_request", `sort_dir "sideways"`, nil},
		{http.MethodGet, "/api/traces?sort_by=name", http.StatusBadRequest, "invalid_request", `sort_by "name"`, nil},
		{http.MethodGet, "/api/traces?engine_run_status=asleep", http.StatusBadRequest, "invalid_request", `engine_run_status "asleep"`, nil},
		{http.MethodGet, "/api/traces?engine_projection_state=stale", http.StatusBadRequest, "invalid_request", `engine_projection_state "stale"`, nil},
		{http.MethodGet, "/api/sessions?sort_by=name", http.StatusBadRequest, "invalid_request", `sort_by "name"`, nil},
		{http.MethodGet, "/api/sessions?sort_dir=sideways", http.StatusBadRequest, "invalid_request", `sort_dir "sideways"`, nil},
		{http.MethodGet, "/api/nope", http.StatusNotFound, "not_found", "GET /api/nope", nil},
		{http.MethodGet, "/v1/nope", http.StatusNotFound, "not_found", "GET /v1/nope", nil},
		{http.MethodGet, "/v1/ingest", http.StatusMethodNotAllowed, "method_not_allowed", "GET /v1/ingest", []string{"POST"}},
		{http.MethodDelete, "/api/traces", http.StatusMethodNotAllowed, "method_not_allowed", "DELETE /api/traces", []string{"GET"}},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.target, func(t *testing.T) {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.target, nil))

			require.Equal(t, tt.wantStatus, rec.Code, rec.Body.String())
			assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
			body := decodeJSONBody[Error](t, rec)
			assert.Equal(t, tt.wantCode, body.Code)
			assert.Contains(t, body.Message, tt.wantMessage)
			assert.Equal(t, tt.wantAllow, rec.Header().Values("Allow"))
		})
	}
}

// The values the contract lists still pass the check.
func TestNewRouter_ListParamsInTheContractPass(t *testing.T) {
	router, _ := newIngestRouter(t, "")

	for _, target := range []string{
		"/api/traces?status=failed&sort_by=started_at&sort_dir=asc",
		"/api/traces?engine_run_status=continued_as_new&engine_projection_state=up_to_date",
		"/api/sessions?sort_by=trace_count&sort_dir=desc",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		assert.Equal(t, http.StatusOK, rec.Code, "%s: %s", target, rec.Body.String())
	}
}
