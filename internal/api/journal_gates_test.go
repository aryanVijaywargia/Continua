package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// openGate opens a pending approval gate on a new step of the run, which expires after
// ttl.
func openGate(t *testing.T, f *callsFixture, run *Run, ttl time.Duration) Gate {
	t.Helper()
	return openGateOfKind(t, f, run, journal.GateKindApproval, ttl)
}

func openGateOfKind(t *testing.T, f *callsFixture, run *Run, kind journal.GateKind, ttl time.Duration) Gate {
	t.Helper()
	var gate journal.Gate
	require.NoError(t, f.server.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
		key := "github/merge#" + uuid.NewString()
		server, tool := "github", "merge"
		step, err := tx.InsertStep(ctx, &journal.Step{
			RunID: run.Id, StepKey: key, Kind: journal.StepKindMCP, Server: &server, Tool: &tool,
			Effect: journal.StepEffectWrite, Status: journal.StepStatusAwaitingGate, ClientCallID: &key,
			UndoState: journal.UndoStateNone, SpanID: key,
		})
		if err != nil {
			return err
		}
		gate, err = tx.InsertGate(ctx, &journal.Gate{
			ProjectID: run.ProjectId, Kind: kind, Status: journal.GateStatusPending,
			RunID: run.Id, Seq: step.Seq, OriginRunID: run.Id, Server: &server, Tool: &tool,
			OnTimeout: journal.GateTimeoutDeny, ExpiresAt: tx.Now().Add(ttl),
		})
		return err
	}))
	return gateToAPI(&gate)
}

// The inbox reads on a home without runs answer, and create no engine table.
func TestGateReadsOnAFreshHome(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "continua.db")
	_, router := newEngineServer(t, path)

	rec := call(router, http.MethodGet, "/v1/gates/count?status=pending", "")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"count":0}`, rec.Body.String())
	rec = call(router, http.MethodGet, "/v1/gates", "")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"gates":[],"total":0}`, rec.Body.String())
	rec = call(router, http.MethodGet, "/v1/gates?status=pending&order=expiry", "")
	assert.JSONEq(t, `{"gates":[],"total":0}`, rec.Body.String())
	for _, path := range []string{"/v1/gates/" + uuid.NewString(), "/v1/gates/" + uuid.NewString() + "/wait?wait_ms=0"} {
		assert.Equal(t, http.StatusNotFound, call(router, http.MethodGet, path, "").Code, path)
	}
	versions, err := sqlite.SchemaVersions(context.Background(), path)
	require.NoError(t, err)
	assert.NotContains(t, versions, "engine")
}

// A gate as the inbox and a decider see it: the first decision wins, the same decision
// again changes nothing, and another one gets 409 with the first.
func TestDecideGate(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	gate := openGate(t, f, &run, time.Hour)
	gatePath := "/v1/gates/" + gate.Id
	assert.Equal(t, gate, getOK[Gate](t, f, gatePath))
	assert.Equal(t, GateList{Gates: []Gate{gate}, Total: 1}, getOK[GateList](t, f, "/v1/gates?status=pending&kind=approval"))
	assert.Equal(t, GateCount{Count: 1}, getOK[GateCount](t, f, "/v1/gates/count?status=pending"))

	decided := postOK[Gate](t, f, gatePath+"/decision",
		`{"decision_id":"d1","verdict":"approve","edited_args":{"pr":9007199254740993},"comment":"ok"}`)
	assert.Equal(t, GateStatusApproved, decided.Status)
	require.NotNil(t, decided.Decision)
	assert.Equal(t, []any{"d1", GateVerdictApprove, GateScopeOnce, localDecider, "ok"},
		[]any{decided.Decision.DecisionId, decided.Decision.Verdict, decided.Decision.Scope, decided.Decision.DecidedBy, *decided.Decision.Comment})
	rec := call(f.router, http.MethodGet, gatePath, "")
	assert.Contains(t, rec.Body.String(), `"edited_args":{"size_bytes":23,"value":{"pr":9007199254740993}}`)

	assert.Equal(t, decided, postOK[Gate](t, f, gatePath+"/decision", `{"decision_id":"d1","verdict":"reject"}`))
	rec = call(f.router, http.MethodPost, gatePath+"/decision", `{"decision_id":"d2","verdict":"reject"}`)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	conflict := decodeJSONBody[GateConflictError](t, rec)
	assert.Equal(t, "gate_decided", conflict.Code)
	assert.Equal(t, decided, *conflict.Gate)
	assert.Equal(t, decided, getOK[Gate](t, f, gatePath))

	assert.Equal(t, GateCount{}, getOK[GateCount](t, f, "/v1/gates/count?status=pending"))
	assert.Equal(t, GateList{Gates: []Gate{decided}, Total: 1}, getOK[GateList](t, f, "/v1/gates?run_id="+run.Id.String()))
}

// The inbox lists the gate that expires first at the top.
func TestListGatesByExpiry(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	soon := openGate(t, f, &run, time.Hour)
	last := openGate(t, f, &run, 3*time.Hour)
	next := openGate(t, f, &run, 2*time.Hour)
	assert.Equal(t, []Gate{soon, next, last}, getOK[GateList](t, f, "/v1/gates?order=expiry").Gates)
	assert.Equal(t, []Gate{next, last, soon}, getOK[GateList](t, f, "/v1/gates?order=newest").Gates)
	assert.Equal(t, GateList{Gates: []Gate{next}, Total: 3}, getOK[GateList](t, f, "/v1/gates?order=expiry&limit=1&offset=1"))
}

// A client that writes each field of a decision sends null for the ones without a
// value. With supply_result, null is the result.
func TestDecisionsWithNullFields(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	approval := openGate(t, f, &run, time.Hour)
	decided := postOK[Gate](t, f, "/v1/gates/"+approval.Id+"/decision",
		`{"decision_id":"d1","verdict":"approve","edited_args":null,"result":null,"candidate_seq":null,"scope":null,"comment":null}`)
	assert.Equal(t, GateStatusApproved, decided.Status)
	assert.Nil(t, decided.Decision.EditedArgs)
	assert.Nil(t, decided.Decision.Result)

	inDoubt := openGateOfKind(t, f, &run, journal.GateKindInDoubt, time.Hour)
	decided = postOK[Gate](t, f, "/v1/gates/"+inDoubt.Id+"/decision",
		`{"decision_id":"d1","verdict":"supply_result","edited_args":null,"result":null}`)
	require.NotNil(t, decided.Decision.Result)
	assert.Equal(t, PayloadRef{SizeBytes: 4, Value: nil}, *decided.Decision.Result)
	assert.Contains(t, call(f.router, http.MethodGet, "/v1/gates/"+inDoubt.Id, "").Body.String(), `"result":{"size_bytes":4,"value":null}`)
}

// Requests that the gate endpoints refuse.
func TestGateRequestsThatAreRefused(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	gatePath := "/v1/gates/" + openGate(t, f, &run, time.Hour).Id
	expiredPath := "/v1/gates/" + openGate(t, f, &run, 0).Id

	tests := []struct {
		name, method, path, body string
		status                   int
		code                     string
	}{
		{"an unknown status", http.MethodGet, "/v1/gates?status=open", "", http.StatusBadRequest, "invalid_request"},
		{"an unknown kind", http.MethodGet, "/v1/gates/count?kind=policy", "", http.StatusBadRequest, "invalid_request"},
		{"an unknown order", http.MethodGet, "/v1/gates?order=oldest", "", http.StatusBadRequest, "invalid_request"},
		{"an id that is no UUID", http.MethodGet, "/v1/gates/g_1", "", http.StatusNotFound, "not_found"},
		{"a wait over the limit", http.MethodGet, gatePath + "/wait?wait_ms=55001", "", http.StatusBadRequest, "invalid_request"},
		{"no decision id", http.MethodPost, gatePath + "/decision", `{"verdict":"approve"}`, http.StatusBadRequest, "invalid_request"},
		{"a replay choice on an approval gate", http.MethodPost, gatePath + "/decision", `{"decision_id":"d1","verdict":"go_live"}`, http.StatusBadRequest, "invalid_request"},
		{"a result with approve", http.MethodPost, gatePath + "/decision", `{"decision_id":"d1","verdict":"approve","result":1}`, http.StatusBadRequest, "invalid_request"},
		{"an unknown scope", http.MethodPost, gatePath + "/decision", `{"decision_id":"d1","verdict":"approve","scope":"always"}`, http.StatusBadRequest, "invalid_request"},
		{"an expired gate", http.MethodPost, expiredPath + "/decision", `{"decision_id":"d1","verdict":"approve"}`, http.StatusConflict, "gate_closed"},
	}
	for _, tt := range tests {
		rec := call(f.router, tt.method, tt.path, tt.body)
		assert.Equal(t, tt.status, rec.Code, "%s: %s", tt.name, rec.Body.String())
		assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code, tt.name)
	}
	expired := getOK[Gate](t, f, expiredPath)
	assert.Equal(t, GateStatusExpired, expired.Status)
	assert.Nil(t, expired.Decision)
	pending := getOK[Gate](t, f, gatePath)
	assert.Equal(t, GateStatusPending, pending.Status)
	assert.Nil(t, pending.Decision)
}

// A wait answers 200 with the gate once it is decided, and 204 while it is pending: when
// wait_ms passes and when the server stops. It ends with the request.
func TestWaitGate(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	gate := openGate(t, f, &run, time.Hour)
	waitPath := "/v1/gates/" + gate.Id + "/wait"

	assert.Equal(t, http.StatusNoContent, call(f.router, http.MethodGet, waitPath+"?wait_ms=0", "").Code)
	ended, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	req := httptest.NewRequestWithContext(ended, http.MethodGet, waitPath, http.NoBody)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "request_cancelled", decodeJSONBody[Error](t, rec).Code)

	waited := make(chan *httptest.ResponseRecorder)
	go func() { waited <- call(f.router, http.MethodGet, fmt.Sprintf("%s?wait_ms=%d", waitPath, 55000), "") }()
	decided := postOK[Gate](t, f, "/v1/gates/"+gate.Id+"/decision", `{"decision_id":"d1","verdict":"reject"}`)
	rec = <-waited
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, decided, decodeJSONBody[Gate](t, rec))

	pending := openGate(t, f, &run, time.Hour)
	f.server.engine.Stop()
	assert.Equal(t, http.StatusNoContent, call(f.router, http.MethodGet, "/v1/gates/"+pending.Id+"/wait", "").Code)
}

// A caller holds its call with claimCall: 204 while the gate is pending, and then the answer of
// the decision.
func TestClaimCall(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	calls := "/v1/runs/" + run.Id.String() + "/calls"
	postOK[CallBeginResponse](t, f, calls+":begin", beginBody("c1", `{"pr":1}`))
	postOK[RunStep](t, f, calls+"/1:complete", `{"client_call_id":"c1","error":"connection reset","outcome_unknown":true}`)
	waiting := postOK[CallBeginResponse](t, f, calls+":begin", beginBody("c2", `{"pr":1}`))
	require.Equal(t, CallActionWait, waiting.Action)
	assert.Equal(t, int64(50_000), *waiting.HoldForMs)

	claim := calls + "/1:claim"
	body := `{"client_call_id":"c2","executor_id":"shim-1","wait_ms":0}`
	assert.Equal(t, http.StatusNoContent, call(f.router, http.MethodPost, claim, body).Code)
	refused := call(f.router, http.MethodPost, claim, `{"client_call_id":"c2","executor_id":"shim-1","wait_ms":55001}`)
	assert.Equal(t, http.StatusBadRequest, refused.Code)
	refused = call(f.router, http.MethodPost, claim, `{"client_call_id":"c9","executor_id":"shim-1","wait_ms":0}`)
	assert.Equal(t, http.StatusConflict, refused.Code)
	assert.Equal(t, "call_not_held", decodeJSONBody[Error](t, refused).Code)
	assert.Equal(t, CallActionWait, postOK[CallBeginResponse](t, f, calls+":begin", beginBody("c3", `{"pr":1}`)).Action)
	withdrawn := call(f.router, http.MethodPost, "/v1/calls:withdraw", `{"executor_id":"shim-1","client_call_id":"c3"}`)
	require.Equal(t, http.StatusNoContent, withdrawn.Code)
	refused = call(f.router, http.MethodPost, claim, `{"client_call_id":"c3","executor_id":"shim-1","wait_ms":0}`)
	assert.Equal(t, http.StatusConflict, refused.Code)
	assert.Equal(t, "call_withdrawn", decodeJSONBody[Error](t, refused).Code)

	postOK[Gate](t, f, "/v1/gates/"+waiting.Gate.Id+"/decision", `{"decision_id":"d1","verdict":"reject","comment":"no"}`)
	denied := postOK[CallBeginResponse](t, f, claim, body)
	assert.Equal(t, CallActionDeny, denied.Action)
	assert.Contains(t, *denied.Reason, "no")
	assert.Equal(t, GateVerdictReject, denied.Gate.Decision.Verdict)
}

// An approval with edited arguments: what the server refuses, and what the caller gets.
func TestEditedArgumentsOnTheWire(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": {"servers": {"github": {
		"tools": [{"match": "*", "verdict": "deny", "when": {"path": "$.pr", "op": "==", "value": 1}},
			{"match": "*", "verdict": "require_approval"}]}}}}`).Code)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	runPath := "/v1/runs/" + run.Id.String()
	held := postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{"pr":2}`))
	decision := "/v1/gates/" + held.Gate.Id + "/decision"

	for name, tt := range map[string]struct {
		fields  string
		status  int
		problem string
	}{
		"denied by the policy": {`"edited_args":{"pr":1}`, http.StatusBadRequest, "servers.github.tools[0], version 1"},
		"no object":            {`"edited_args":[1]`, http.StatusBadRequest, "object"},
		"with a wider scope":   {`"edited_args":{"pr":3},"scope":"run_tool_args"`, http.StatusBadRequest, "scope"},
		"over 8 MiB":           {`"edited_args":{"pr":"` + strings.Repeat("x", journal.MaxPayloadBytes) + `"}`, http.StatusRequestEntityTooLarge, "8 MiB"},
		"nested too deep":      {`"edited_args":{"pr":` + nestedArrays(maxPayloadLevels+1) + `}`, http.StatusBadRequest, "depth"},
	} {
		rec := call(f.router, http.MethodPost, decision, `{"decision_id":"d","verdict":"approve",`+tt.fields+`}`)
		assert.Equal(t, tt.status, rec.Code, "%s: %.500s", name, rec.Body.String())
		assert.Contains(t, decodeJSONBody[Error](t, rec).Message, tt.problem, name)
	}
	require.Equal(t, GateStatusPending, getOK[Gate](t, f, "/v1/gates/"+held.Gate.Id).Status)

	postOK[Gate](t, f, decision, `{"decision_id":"d","verdict":"approve","edited_args":{"pr":3}}`)
	claimed := postOK[CallBeginResponse](t, f, runPath+"/calls/1:claim", `{"client_call_id":"c1","executor_id":"shim-1"}`)
	assert.Equal(t, CallActionExecute, claimed.Action)
	assert.Equal(t, map[string]any{"pr": float64(3)}, claimed.EffectiveArgs)
	assert.True(t, *claimed.ArgsEdited)
	step := getOK[RunStep](t, f, runPath+"/steps/1")
	assert.Equal(t, map[string]any{"pr": float64(2)}, step.Input.Value)
	assert.Equal(t, map[string]any{"pr": float64(3)}, step.EffectiveInput.Value)
}
