package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api"
)

// crashScene is a real server and real shims, which a test kills with kill -9, and the toy
// MCP server as their upstream. The test sends the calls of the shims itself; a shim process
// holds the attachment, whose end is all that the server sees of its death.
type crashScene struct {
	server   *testProcess
	url      string
	run      api.Run
	shim     *testProcess
	shimID   string
	upstream *toyUpstream
	effect   string
}

// toyUpstream is the toy MCP server as the upstream of the calls: a process of its own, which
// no kill of the server or of a shim stops. Each charge appends a line to its file, so the file
// counts the charges that took effect.
type toyUpstream struct {
	process *testProcess
	answers *bufio.Reader
	file    string
	calls   int
}

func startToyUpstream(t *testing.T) *toyUpstream {
	t.Helper()
	p := startProcess(t, nil, "toy")
	return &toyUpstream{process: p, answers: bufio.NewReader(p.stdout), file: filepath.Join(t.TempDir(), "charges")}
}

// charge sends a charge upstream, and returns once it took effect.
func (u *toyUpstream) charge(t *testing.T) {
	t.Helper()
	u.calls++
	path, err := json.Marshal(u.file)
	require.NoError(t, err)
	_, err = fmt.Fprintf(u.process.stdin, `{"jsonrpc":"2.0","id":%d,"method":"tools/call",`+
		`"params":{"name":"append_line","arguments":{"path":%s,"line":"charge 5"}}}`+"\n", u.calls, path)
	require.NoError(t, err)
	answer, err := u.answers.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, answer, fmt.Sprintf(`"id":%d,"result"`, u.calls))
}

// charges returns the number of charges that took effect.
func (u *toyUpstream) charges() int { return len(linesOf(u.file)) }

func newCrashScene(t *testing.T, effect string) *crashScene {
	t.Helper()
	setSQLiteServeTestEnv(t)
	t.Setenv("ENGINE_START_GRACE", "500ms")
	s := &crashScene{effect: effect, upstream: startToyUpstream(t)}
	s.server, s.url = startServerProcess(t)
	require.Equal(t, http.StatusOK,
		engineRequest(t, http.MethodPost, s.url+"/v1/runs", `{"origin":"sdk","name":"agent"}`, &s.run))
	s.startShim(t, "shim-1")
	return s
}

func (s *crashScene) startShim(t *testing.T, id string) {
	t.Helper()
	requireRegistered(t, s.url, id)
	s.shim, s.shimID = startProcess(t, nil, "shim"), id
	s.shim.attach(t, s.url, id)
}

// restartServer kills the server and starts the next one on the same file.
func (s *crashScene) restartServer(t *testing.T) {
	t.Helper()
	s.server.kill()
	s.server, s.url = startServerProcess(t)
}

// beginBody is the n-th call of the shim. All its calls are the same.
func (s *crashScene) beginBody(n int) string {
	return fmt.Sprintf(`{"client_call_id":"%[1]s-%[3]d","executor_id":%[1]q,"pass_id":%[1]q,"occurrence":%[3]d,
		"kind":"tool","tool":"charge","args":{"amount":5},"effect_hint":%[2]q}`, s.shimID, s.effect, n)
}

// begin sends the first call of the shim.
func (s *crashScene) begin(t *testing.T) api.CallBeginResponse {
	t.Helper()
	return s.beginNth(t, 1)
}

func (s *crashScene) beginNth(t *testing.T, n int) api.CallBeginResponse {
	t.Helper()
	var answer api.CallBeginResponse
	require.Equal(t, http.StatusOK,
		engineRequest(t, http.MethodPost, s.url+"/v1/runs/"+s.run.Id.String()+"/calls:begin", s.beginBody(n), &answer))
	return answer
}

// beginWithoutAnswer sends the first call of the shim and never reads the answer. It
// returns once the step is in the journal.
func (s *crashScene) beginWithoutAnswer(t *testing.T) {
	t.Helper()
	server, err := url.Parse(s.url)
	require.NoError(t, err)
	conn, err := net.Dial("tcp", server.Host)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	body := s.beginBody(1)
	_, err = fmt.Fprintf(conn, "POST /v1/runs/%s/calls:begin HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
		s.run.Id, server.Host, len(body), body)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(s.detail(t).Steps) == 1 }, 30*time.Second, 5*time.Millisecond)
}

// complete reports the result of the first call of the shim.
func (s *crashScene) complete(t *testing.T) {
	t.Helper()
	s.completeAs(t, s.shimID)
}

func (s *crashScene) completeAs(t *testing.T, shimID string) {
	t.Helper()
	var step api.RunStep
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost,
		s.url+"/v1/runs/"+s.run.Id.String()+"/calls/1:complete",
		fmt.Sprintf(`{"client_call_id":"%s-1","result":{"charge":%d}}`, shimID, s.upstream.charges()), &step))
}

func (s *crashScene) detail(t *testing.T) api.RunDetail {
	t.Helper()
	var detail api.RunDetail
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, s.url+"/v1/runs/"+s.run.Id.String(), "", &detail))
	return detail
}

func (s *crashScene) spans(t *testing.T) []api.Span {
	t.Helper()
	var list api.SpanList
	require.Equal(t, http.StatusOK,
		engineRequest(t, http.MethodGet, s.url+"/api/traces/"+s.run.TraceId.String()+"/spans", "", &list))
	return list.Spans
}

// requireOneStep checks that the run has one step with this status and one span for it, which
// is open unless the step has its result. Each gate of the step has a span under that one, which
// is open while the gate waits.
func (s *crashScene) requireOneStep(t *testing.T, want api.StepStatus) {
	t.Helper()
	require.Eventually(t, func() bool {
		steps := s.detail(t).Steps
		return len(steps) == 1 && steps[0].Status == want
	}, 30*time.Second, 5*time.Millisecond, "the run must have one %s step", want)
	spans := s.spans(t)
	gates := s.detail(t).Gates
	require.Len(t, spans, 1+len(gates))
	assert.Equal(t, want == api.StepStatusCompleted, spans[0].EndedAt != nil)
	for i, gate := range gates {
		assert.Equal(t, spans[0].SpanId, *spans[1+i].ParentSpanId)
		assert.Equal(t, gate.Status != api.GateStatusPending, spans[1+i].EndedAt != nil)
	}
}

// call does what a shim does with its first call, from begin to complete.
func (s *crashScene) call(t *testing.T) api.CallBeginResponse {
	t.Helper()
	answer := s.begin(t)
	if answer.Action == api.CallActionExecute {
		s.upstream.charge(t)
		s.complete(t)
	}
	return answer
}

// requireInDoubtGate checks that the answer waits on the pending in_doubt gate of step 1.
func requireInDoubtGate(t *testing.T, answer *api.CallBeginResponse) {
	t.Helper()
	require.Equal(t, api.CallActionWait, answer.Action)
	require.NotNil(t, answer.Gate)
	assert.Equal(t, api.GateKindInDoubt, answer.Gate.Kind)
	assert.Equal(t, api.GateStatusPending, answer.Gate.Status)
	assert.Equal(t, int64(1), answer.Gate.Seq)
}

// TestCrashBoundaries kills a process with kill -9 at each point between the begin of a
// call and the end of it, and lets the same shim or a new pass go on (#455). It is test P5 of
// the design (#591): a write takes effect upstream at most once, however the crash falls. A
// write that may have run waits on an in_doubt gate and never runs again by itself; a read
// runs again with no gate.
func TestCrashBoundaries(t *testing.T) {
	tests := []struct {
		name   string
		effect string
		// crash makes the call up to the point of the crash, and kills.
		crash func(t *testing.T, s *crashScene)
		// wantCrashed is the status of the step after the crash, or "" for no step.
		wantCrashed api.StepStatus
		// samePass is true when the shim lives and goes on itself.
		samePass     bool
		wantAction   api.CallAction
		wantUpstream int
		wantStatus   api.StepStatus
	}{
		{
			name: "the shim dies before begin", effect: "write",
			crash:      func(_ *testing.T, s *crashScene) { s.shim.kill() },
			wantAction: api.CallActionExecute, wantUpstream: 1, wantStatus: api.StepStatusCompleted,
		},
		{
			name: "the shim dies before the upstream call", effect: "write",
			crash: func(t *testing.T, s *crashScene) {
				s.begin(t)
				s.shim.kill()
			},
			wantCrashed: api.StepStatusInDoubt,
			wantAction:  api.CallActionWait, wantUpstream: 0, wantStatus: api.StepStatusInDoubt,
		},
		{
			name: "the shim dies after the upstream call", effect: "write",
			crash: func(t *testing.T, s *crashScene) {
				s.begin(t)
				s.upstream.charge(t)
				s.shim.kill()
			},
			wantCrashed: api.StepStatusInDoubt,
			wantAction:  api.CallActionWait, wantUpstream: 1, wantStatus: api.StepStatusInDoubt,
		},
		{
			name: "the shim dies after the upstream call of a read", effect: "read",
			crash: func(t *testing.T, s *crashScene) {
				s.begin(t)
				s.upstream.charge(t)
				s.shim.kill()
			},
			wantCrashed: api.StepStatusRunning,
			wantAction:  api.CallActionExecute, wantUpstream: 2, wantStatus: api.StepStatusCompleted,
		},
		{
			name: "the shim dies after complete", effect: "write",
			crash: func(t *testing.T, s *crashScene) {
				s.call(t)
				s.shim.kill()
			},
			wantCrashed: api.StepStatusCompleted,
			wantAction:  api.CallActionReplay, wantUpstream: 1, wantStatus: api.StepStatusCompleted,
		},
		{
			name: "the server dies before it answers the begin", effect: "write",
			crash: func(t *testing.T, s *crashScene) {
				s.beginWithoutAnswer(t)
				s.restartServer(t)
			},
			wantCrashed: api.StepStatusRunning, samePass: true,
			wantAction: api.CallActionExecute, wantUpstream: 1, wantStatus: api.StepStatusCompleted,
		},
		{
			name: "the server dies during the upstream call", effect: "write",
			crash: func(t *testing.T, s *crashScene) {
				s.begin(t)
				s.restartServer(t)
				s.requireOneStep(t, api.StepStatusRunning)
				s.shim.attach(t, s.url, s.shimID)
				s.upstream.charge(t)
				s.complete(t)
			},
			wantCrashed: api.StepStatusCompleted, samePass: true,
			wantAction: api.CallActionReplay, wantUpstream: 1, wantStatus: api.StepStatusCompleted,
		},
		{
			name: "the server dies before it answers the complete", effect: "write",
			crash: func(t *testing.T, s *crashScene) {
				s.call(t)
				s.restartServer(t)
				s.complete(t)
			},
			wantCrashed: api.StepStatusCompleted, samePass: true,
			wantAction: api.CallActionReplay, wantUpstream: 1, wantStatus: api.StepStatusCompleted,
		},
		{
			name: "both die after the upstream call", effect: "write",
			crash: func(t *testing.T, s *crashScene) {
				s.begin(t)
				s.upstream.charge(t)
				s.shim.kill()
				s.restartServer(t)
			},
			wantAction: api.CallActionWait, wantUpstream: 1, wantStatus: api.StepStatusInDoubt,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newCrashScene(t, tt.effect)
			tt.crash(t, s)
			if tt.wantCrashed != "" {
				s.requireOneStep(t, tt.wantCrashed)
			}

			if tt.samePass {
				s.shim.attach(t, s.url, s.shimID)
			} else {
				s.startShim(t, "shim-2")
			}
			answer := s.call(t)
			assert.Equal(t, tt.wantAction, answer.Action)
			assert.Equal(t, int64(1), answer.Seq)
			gates := 0
			if tt.wantAction == api.CallActionWait {
				gates = 1
				requireInDoubtGate(t, &answer)
				again := s.beginNth(t, 2)
				requireInDoubtGate(t, &again)
				assert.Equal(t, answer.Gate.Id, again.Gate.Id, "one gate for the step")
			}
			assert.Len(t, s.detail(t).Gates, gates, "a read runs again with no gate")
			assert.Equal(t, tt.wantUpstream, s.upstream.charges())
			s.requireOneStep(t, tt.wantStatus)
		})
	}
}

// TestALateResultAfterADenial kills the agent while its write is upstream. The shim ends
// its attachment then, and still reports the result when it arrives. The next pass waited
// on the in_doubt gate in between, and its agent tries again: it gets the result, the gate
// is cancelled, and the upstream sees one call (#455, #591).
func TestALateResultAfterADenial(t *testing.T) {
	for _, tt := range []struct {
		name string
		// between happens after the denial and before the late result.
		between func(t *testing.T, s *crashScene)
	}{
		{"the shim stays detached", func(*testing.T, *crashScene) {}},
		{"the server is killed", func(t *testing.T, s *crashScene) {
			s.restartServer(t)
			s.shim.attach(t, s.url, s.shimID)
		}},
		{"the shim attaches again", func(t *testing.T, s *crashScene) {
			startProcess(t, nil, "shim").attach(t, s.url, "shim-1")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newCrashScene(t, "write")
			require.Equal(t, api.CallActionExecute, s.begin(t).Action)
			s.upstream.charge(t)
			s.shim.kill()
			s.requireOneStep(t, api.StepStatusInDoubt)

			s.startShim(t, "shim-2")
			waits := s.beginNth(t, 1)
			requireInDoubtGate(t, &waits)
			tt.between(t, s)
			again := s.beginNth(t, 2)
			requireInDoubtGate(t, &again)
			s.completeAs(t, "shim-1")
			s.completeAs(t, "shim-1") // the answer was lost
			s.requireOneStep(t, api.StepStatusCompleted)

			retry := s.beginNth(t, 3)
			assert.Equal(t, api.CallActionReplay, retry.Action)
			assert.Equal(t, int64(1), retry.Seq)
			assert.Equal(t, map[string]any{"charge": float64(1)}, retry.Result)
			s.completeAs(t, "shim-1")
			s.requireOneStep(t, api.StepStatusCompleted)
			var gate api.Gate
			require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, s.url+"/v1/gates/"+waits.Gate.Id, "", &gate))
			assert.Equal(t, api.GateStatusCancelled, gate.Status)
			assert.Equal(t, 1, s.upstream.charges())
		})
	}
}
