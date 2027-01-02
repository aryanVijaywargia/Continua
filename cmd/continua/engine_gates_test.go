package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

// gateServer is a running server with calls that wait on gates.
type gateServer struct {
	t     *testing.T
	url   string
	calls int
}

func newGateServer(t *testing.T) *gateServer {
	t.Helper()
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	t.Setenv("CONTINUA_PROJECT", "")
	return &gateServer{t: t, url: server}
}

func postTo[T any](s *gateServer, path, body string) T {
	s.t.Helper()
	var out T
	require.Equal(s.t, http.StatusOK, engineRequest(s.t, http.MethodPost, s.url+path, body, &out), path)
	return out
}

// shim registers another shim, which no run binds yet, and attaches it.
func (s *gateServer) shim() string {
	s.t.Helper()
	id := uuid.NewString()
	requireRegistered(s.t, s.url, id)
	attachment, err := http.Get(s.url + "/v1/executors/" + id + "/attach")
	require.NoError(s.t, err)
	s.t.Cleanup(func() { _ = attachment.Body.Close() })
	require.Equal(s.t, http.StatusOK, attachment.StatusCode)
	return id
}

// begin makes the call github/merge with these arguments. A run of "" is one that the server
// finds.
func (s *gateServer) begin(shim, run, args string) (callID string, answer contract.CallBeginResponse) {
	s.t.Helper()
	s.calls++
	callID = fmt.Sprintf("c%d", s.calls)
	path := "/v1/calls:resolve"
	if run != "" {
		path = "/v1/runs/" + run + "/calls:begin"
	}
	return callID, postTo[contract.CallBeginResponse](s, path, fmt.Sprintf(
		`{"client_call_id":%q,"executor_id":%q,"pass_id":%q,"occurrence":1,"kind":"mcp","server":"github","tool":"merge","args":%s}`,
		callID, shim, shim, args))
}

func (s *gateServer) run() string {
	s.t.Helper()
	return createRun(s.t, s.url).Id.String()
}

// recorded returns a run that called github/merge once.
func (s *gateServer) recorded() string {
	s.t.Helper()
	run := s.run()
	callID, answer := s.begin(s.shim(), run, `{"pr":1}`)
	require.Equal(s.t, contract.CallActionExecute, answer.Action)
	postTo[contract.RunStep](s, "/v1/runs/"+run+"/calls/1:complete", `{"client_call_id":"`+callID+`","result":"merged"}`)
	return run
}

func (s *gateServer) fork(run string) string {
	s.t.Helper()
	return postTo[contract.ForkRunResponse](s, "/v1/runs/"+run+"/fork", `{}`).Run.Id.String()
}

// waiting returns the gate of a call that waits.
func (s *gateServer) waiting(answer contract.CallBeginResponse) contract.Gate {
	s.t.Helper()
	require.Equal(s.t, contract.CallActionWait, answer.Action)
	return *answer.Gate
}

// inDoubt opens the gate of a write that may have run.
func (s *gateServer) inDoubt(args string) contract.Gate {
	s.t.Helper()
	run, shim := s.run(), s.shim()
	callID, _ := s.begin(shim, run, args)
	postTo[contract.RunStep](s, "/v1/runs/"+run+"/calls/1:complete", `{"client_call_id":"`+callID+`","error":"reset","outcome_unknown":true}`)
	_, answer := s.begin(shim, run, args)
	return s.waiting(answer)
}

// diverged opens the gate of a write of a replay that the recording does not have.
func (s *gateServer) diverged() contract.Gate {
	s.t.Helper()
	_, answer := s.begin(s.shim(), s.fork(s.recorded()), `{"pr":2}`)
	return s.waiting(answer)
}

// held opens the approval gate of a write that an armed fork holds.
func (s *gateServer) held(args string) (gate contract.Gate, fork string) {
	s.t.Helper()
	fork = s.fork(s.recorded())
	_, answer := s.begin(s.shim(), "", args)
	return s.waiting(answer), fork
}

func (s *gateServer) stored(id string) contract.Gate {
	s.t.Helper()
	var gate contract.Gate
	require.Equal(s.t, http.StatusOK, engineRequest(s.t, http.MethodGet, s.url+"/v1/gates/"+id, "", &gate))
	return gate
}

// runSplit is runCommand with the standard error apart.
func runSplit(t *testing.T, args ...string) (out, errOut string, err error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := newRootCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	err = cmd.Execute()
	return stdout.String(), stderr.String(), err
}

func TestEngineGates(t *testing.T) {
	s := newGateServer(t)
	out, err := runCommand(t, nil, "engine", "gates")
	require.NoError(t, err)
	assert.Equal(t, "No call waits for a decision in the project default.\n", out)

	doubt := s.inDoubt("{\"pr\":9007199254740993,\"note\":\"\u202eevil\"}") // the raw character
	diverged := s.diverged()
	approval, fork := s.held(`{"pr":3}`)
	out, err = runCommand(t, nil, "engine", "gates")
	require.NoError(t, err)
	places := make([]int, 0, 10)
	for _, want := range []string{
		doubt.Id + "  in_doubt  github/merge\n",
		"  run      " + doubt.RunId.String() + ", step 1\n",
		`  args     {"pr":9007199254740993,"note":"\u202eevil"}` + "\n",
		"  choices  --supply-result JSON (it ran), --approve (it did not run: run it), --reject\n",
		diverged.Id + "  divergence  github/merge\n",
		"  recorded steps  1\n",
		"  choices  --use-recorded SEQ, --approve [--edit-args JSON], --supply-result JSON, --reject, --go-live\n",
		approval.Id + "  approval  github/merge\n",
		"  held by  run " + fork + "\n",
		"  choices  --approve [--edit-args JSON], --reject\n",
	} {
		require.Contains(t, out, want)
		places = append(places, strings.Index(out, want))
	}
	assert.IsIncreasing(t, places, "the gate that expires first comes first")
	assert.Regexp(t, regexp.MustCompile(`expires  in \d+h\d\dm, then the call is denied\n`), out)

	out, err = runCommand(t, nil, "engine", "gates", "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"pr": 9007199254740993`)
	var list contract.GateList
	require.NoError(t, json.Unmarshal([]byte(out), &list))
	require.Len(t, list.Gates, 3)
	assert.Equal(t, []string{doubt.Id, diverged.Id, approval.Id}, []string{list.Gates[0].Id, list.Gates[1].Id, list.Gates[2].Id})
}

func TestEngineDecide(t *testing.T) {
	s := newGateServer(t)
	doubt, supplied := s.inDoubt(`{"pr":4}`), s.inDoubt(`{"pr":5}`)
	recorded, live := s.diverged(), s.diverged()
	approved, _ := s.held(`{"pr":6}`)
	for _, tt := range []struct {
		gate    contract.Gate
		args    []string
		status  contract.GateStatus
		verdict contract.GateVerdict
	}{
		{approved, []string{"--approve", "--comment", "fine"}, contract.GateStatusApproved, contract.GateVerdictApprove},
		{doubt, []string{"--reject"}, contract.GateStatusRejected, contract.GateVerdictReject},
		{supplied, []string{"--supply-result", `{"id":9007199254740993}`}, contract.GateStatusApproved, contract.GateVerdictSupplyResult},
		{recorded, []string{"--use-recorded", "1"}, contract.GateStatusApproved, contract.GateVerdictUseRecorded},
		{live, []string{"--go-live"}, contract.GateStatusApproved, contract.GateVerdictGoLive},
	} {
		out, err := runCommand(t, nil, append([]string{"engine", "decide", tt.gate.Id}, tt.args...)...)
		require.NoError(t, err, tt.args)
		assert.Equal(t, fmt.Sprintf("Stored the decision %s for github/merge (run %s, step %d).\n", tt.verdict, tt.gate.RunId, tt.gate.Seq), out)
		gate := s.stored(tt.gate.Id)
		assert.Equal(t, tt.status, gate.Status, tt.args)
		assert.Equal(t, tt.verdict, gate.Decision.Verdict, tt.args)
	}
	assert.Equal(t, "fine", *s.stored(approved.Id).Decision.Comment)
	assert.Nil(t, s.stored(doubt.Id).Decision.Comment)
	out, err := runCommand(t, nil, "engine", "gates")
	require.NoError(t, err)
	assert.Contains(t, out, "No call waits")
}

// An approval of a policy also takes edited arguments, or a scope.
func TestEngineDecideWithEditsOrAScope(t *testing.T) {
	s := newGateServer(t)
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, s.url+"/v1/policy",
		`{"base_version":0,"doc":{"servers":{"github":{"tools":[{"match":"merge","verdict":"require_approval"}]}}}}`, new(contract.Policy)))
	run, shim := s.run(), s.shim()
	_, edited := s.begin(shim, run, `{"pr":4}`)
	_, scoped := s.begin(shim, run, `{"pr":5}`)
	out, err := runCommand(t, nil, "engine", "gates")
	require.NoError(t, err)
	assert.Contains(t, out, "  choices  --approve [--edit-args JSON | --scope run_tool_args|run_tool], --reject\n")

	gate := s.waiting(edited)
	_, err = runCommand(t, nil, "engine", "decide", gate.Id, "--reject", "--edit-args", "{}")
	require.ErrorContains(t, err, "approve")
	_, err = runCommand(t, nil, "engine", "decide", gate.Id, "--approve", "--scope", "forever")
	require.ErrorContains(t, err, "scope")
	_, err = runCommand(t, nil, "engine", "decide", gate.Id, "--approve", "--edit-args", `{"pr":9007199254740993}`)
	require.NoError(t, err)
	out, err = runCommand(t, nil, "engine", "decide", gate.Id, "--approve", "--json")
	assert.Equal(t, exitGateClosed, err)
	assert.Contains(t, out, `"pr": 9007199254740993`)
	assert.Equal(t, contract.GateScopeOnce, s.stored(gate.Id).Decision.Scope)

	gate = s.waiting(scoped)
	_, err = runCommand(t, nil, "engine", "decide", gate.Id, "--approve", "--scope", "run_tool_args")
	require.NoError(t, err)
	assert.Equal(t, contract.GateScopeRunToolArgs, s.stored(gate.Id).Decision.Scope)
}

// The first decision wins: another one gets the exit code 2, and the stored gate with --json.
func TestEngineDecideAGateThatIsClosed(t *testing.T) {
	s := newGateServer(t)
	gate := s.inDoubt(`{"pr":4}`)
	out, err := runCommand(t, nil, "engine", "decide", gate.Id, "--reject", "--comment", "no", "--json")
	require.NoError(t, err)
	var decided contract.Gate
	require.NoError(t, json.Unmarshal([]byte(out), &decided))
	assert.Equal(t, contract.GateStatusRejected, decided.Status)

	out, errOut, err := runSplit(t, "engine", "decide", gate.Id, "--approve")
	assert.Equal(t, exitGateClosed, err)
	assert.Empty(t, out)
	assert.Contains(t, errOut, "Nothing changed: the gate has the decision reject already, by local at "+
		decided.Decision.DecidedAt.Local().Format(time.DateTime)+". Comment: no\n")
	out, _, err = runSplit(t, "engine", "decide", gate.Id, "--approve", "--json")
	assert.Equal(t, exitGateClosed, err)
	var stored contract.Gate
	require.NoError(t, json.Unmarshal([]byte(out), &stored))
	assert.Equal(t, decided, stored)

	cancelled := s.inDoubt(`{"pr":5}`)
	postTo[contract.Run](s, "/v1/runs/"+cancelled.RunId.String()+"/cancel", "")
	_, errOut, err = runSplit(t, "engine", "decide", cancelled.Id, "--approve")
	assert.Equal(t, exitGateClosed, err)
	assert.Equal(t, "Nothing changed: the gate is cancelled, without a decision.\n", errOut)
}

func TestEngineDecideRefuses(t *testing.T) {
	s := newGateServer(t)
	gate := s.inDoubt(`{"pr":4}`)
	missing := uuid.NewString()
	for _, tt := range []struct {
		args    []string
		problem string
	}{
		{[]string{gate.Id}, "at least one of the flags"},
		{[]string{gate.Id, "--approve", "--reject"}, "none of the others can be"},
		{[]string{gate.Id, "--approve=false"}, "choose a decision"},
		{[]string{gate.Id, "--supply-result", "{"}, "--supply-result is not JSON"},
		{[]string{gate.Id, "--go-live"}, "an in_doubt gate takes supply_result, approve or reject, not go_live"},
		{[]string{gate.Id, "--approve", "--edit-args", "{"}, "--edit-args is not JSON"},
		{[]string{gate.Id, "--approve", "--edit-args", " null"}, "not null"},
		{[]string{gate.Id, "--approve", "--edit-args", ""}, "--edit-args is not JSON"},
		{[]string{gate.Id, "--approve", "--edit-args", "{}"}, "in_doubt"},
		{[]string{gate.Id, "--approve", "--edit-args", "{}", "--scope", "once"}, "none of the others can be"},
		{[]string{gate.Id, "--approve", "--scope", "run_tool_args"}, "scope"},
		{[]string{missing, "--approve"}, "no gate " + missing + " in the project default"},
		{[]string{"a/b", "--approve"}, "no gate a/b in the project default"},
	} {
		out, err := runCommand(t, nil, append([]string{"engine", "decide"}, tt.args...)...)
		assert.ErrorContains(t, err, tt.problem, tt.args)
		assert.NotEqual(t, exitGateClosed, err, tt.args)
		assert.Empty(t, out)
	}
	assert.Equal(t, contract.GateStatusPending, s.stored(gate.Id).Status)
}

func TestEngineGatesWithoutAServer(t *testing.T) {
	t.Setenv("CONTINUA_ENDPOINT", "http://127.0.0.1:1")
	for _, args := range [][]string{{"gates"}, {"decide", uuid.NewString(), "--approve"}} {
		_, err := runCommand(t, nil, append([]string{"engine"}, args...)...)
		assert.ErrorContains(t, err, "no answer from Continua at http://127.0.0.1:1", args)
	}
}

func TestGateArgsSayWhatTheyLeaveOut(t *testing.T) {
	t.Parallel()
	read := func(input string) string {
		var gate shownGate
		require.NoError(t, json.Unmarshal([]byte(`{"input":`+input+`}`), &gate))
		return gateArgs(&gate)
	}
	assert.Equal(t, "not recorded", read("null"))
	assert.Equal(t, "20000 bytes, at /v1/payloads/ab", read(`{"size_bytes":20000,"sha256":"ab"}`))
	// The server escapes these characters. The text \u0026 in the arguments stays.
	assert.Equal(t, `{"cmd":"make && make install > log <\\u0026>"}`,
		read(`{"size_bytes":1,"value":{"cmd":"make \u0026\u0026 make install \u003e log \u003c\\u0026\u003e"}}`))
	assert.Equal(t, `"`+strings.Repeat("é", maxShownArgs-1)+"… (4 more characters: see --json)",
		read(`{"size_bytes":1,"value":"`+strings.Repeat("é", maxShownArgs+2)+`"}`))
}
