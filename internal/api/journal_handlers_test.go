package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/internal/testutil"
)

// Every engine v2 route of the contract (#583) reaches its handler through the chi
// router, the colon verbs included, and answers 501 not_implemented until its story
// builds it.
func TestEngineV2RoutesAnswerNotImplemented(t *testing.T) {
	t.Parallel()
	platformStore := testutil.NewStore(t)
	router := newProjectRouter(NewServer(platformStore, nil), platformStore)
	run := "/v1/runs/" + uuid.NewString()
	payload := "/v1/payloads/" + strings.Repeat("ab", 32)

	routes := []struct{ method, path string }{
		{http.MethodPost, "/v1/runs"},
		{http.MethodGet, "/v1/runs"},
		{http.MethodGet, run},
		{http.MethodPost, run + "/finish"},
		{http.MethodPost, run + "/cancel"},
		{http.MethodPost, run + "/fork"},
		{http.MethodPost, run + "/release"},
		{http.MethodPost, run + "/calls:begin"},
		{http.MethodPost, run + "/calls/7:complete"},
		{http.MethodPost, run + "/calls/7:abandon"},
		{http.MethodPost, "/v1/calls:resolve"},
		{http.MethodPost, run + "/undo"},
		{http.MethodPost, run + "/undo/7:done"},
		{http.MethodGet, payload},
		{http.MethodGet, "/v1/gates"},
		{http.MethodGet, "/v1/gates/count"},
		{http.MethodGet, "/v1/gates/g_1"},
		{http.MethodGet, "/v1/gates/g_1/wait"},
		{http.MethodPost, "/v1/gates/g_1/decision"},
		{http.MethodPost, "/v1/executors"},
		{http.MethodGet, "/v1/executors/shim-1/attach"},
		{http.MethodPost, "/v1/executors/poll"},
		{http.MethodGet, "/v1/policy"},
		{http.MethodPut, "/v1/policy"},
		{http.MethodPost, "/v1/policy:test"},
	}
	for _, route := range routes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(route.method, route.path, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusNotImplemented, rec.Code)
			assert.Equal(t, errNotImplemented, decodeJSONBody[Error](t, rec).Code)
		})
	}
}

// The generated wrapper parses {seq} up to the colon of the verb, so a seq that is
// not a number is a 400 and never reaches the handler.
func TestEngineV2CallSeqMustBeANumber(t *testing.T) {
	t.Parallel()
	platformStore := testutil.NewStore(t)
	router := newProjectRouter(NewServer(platformStore, nil), platformStore)

	req := httptest.NewRequest(http.MethodPost, "/v1/runs/"+uuid.NewString()+"/calls/seven:complete", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}
