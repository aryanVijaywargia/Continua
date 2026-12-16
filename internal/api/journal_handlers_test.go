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

// Every engine v2 route of the contract (#583) reaches the handler of its own
// operation through the chi router, the colon verbs included, and answers 501
// not_implemented until its story builds it.
func TestEngineV2RoutesAnswerNotImplemented(t *testing.T) {
	t.Parallel()
	platformStore := testutil.NewStore(t)
	router := newProjectRouter(NewServer(platformStore, nil), platformStore)
	run := "/v1/runs/" + uuid.NewString()

	routes := []struct{ method, path, operation string }{
		{http.MethodPost, "/v1/runs", "createRun"},
		{http.MethodGet, "/v1/runs", "listRuns"},
		{http.MethodGet, run, "getRun"},
		{http.MethodPost, run + "/finish", "finishRun"},
		{http.MethodPost, run + "/cancel", "cancelRun"},
		{http.MethodPost, run + "/fork", "forkRun"},
		{http.MethodPost, run + "/release", "releaseRun"},
		{http.MethodPost, run + "/bind", "bindRun"},
		{http.MethodPut, run + "/tool-catalogs/github", "putRunToolCatalog"},
		{http.MethodGet, run + "/tool-catalogs/github", "getRunToolCatalog"},
		{http.MethodPost, run + "/calls:begin", "beginCall"},
		{http.MethodPost, run + "/calls/7:claim", "claimCall"},
		{http.MethodPost, run + "/calls/7:complete", "completeCall"},
		{http.MethodPost, run + "/calls/7:abandon", "abandonCall"},
		{http.MethodPost, "/v1/calls:resolve", "resolveCall"},
		{http.MethodGet, run + "/undo", "getUndoPlan"},
		{http.MethodPost, run + "/undo", "undoRun"},
		{http.MethodPost, run + "/undo/7:done", "markUndoDone"},
		{http.MethodGet, "/v1/payloads/" + strings.Repeat("ab", 32), "getPayload"},
		{http.MethodGet, "/v1/gates", "listGates"},
		{http.MethodGet, "/v1/gates/count", "countGates"},
		{http.MethodGet, "/v1/gates/g_1", "getGate"},
		{http.MethodGet, "/v1/gates/g_1/wait", "waitGate"},
		{http.MethodPost, "/v1/gates/g_1/decision", "decideGate"},
		{http.MethodPost, "/v1/executors", "registerExecutor"},
		{http.MethodGet, "/v1/executors/shim-1", "getExecutor"},
		{http.MethodGet, "/v1/executors/shim-1/attach", "attachExecutor"},
		{http.MethodPost, "/v1/executors/poll", "pollExecutor"},
		{http.MethodGet, "/v1/policy", "getPolicy"},
		{http.MethodPut, "/v1/policy", "putPolicy"},
		{http.MethodPost, "/v1/policy:test", "testPolicy"},
	}
	for _, route := range routes {
		t.Run(route.operation, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(route.method, route.path, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusNotImplemented, rec.Code, "%s %s", route.method, route.path)
			body := decodeJSONBody[Error](t, rec)
			assert.Equal(t, errNotImplemented, body.Code)
			assert.Equal(t, "Engine v2 does not implement "+route.operation+" yet.", body.Message)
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
	body := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "invalid_request", body.Code)
	assert.Contains(t, body.Message, "seq")
}
