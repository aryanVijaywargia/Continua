package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api"
)

// holdScene is an agent whose write "two" waits for an approval: an armed replay of the run that
// wrote "one" holds the writes of agents that no run names. The shim of the agent reaches the
// server through the proxy.
type holdScene struct {
	env    []string
	server *testProcess
	url    string
	proxy  *continuaProxy
	agent  *testAgent
	path   string
	gate   api.Gate
}

// newHoldScene returns once the write waits. The proxy stops at the first request after that whose
// path ends with stop, as continuaProxy does with after.
func newHoldScene(t *testing.T, stop string, env ...string) *holdScene {
	t.Helper()
	s := &holdScene{env: serverEnv(t, env...), path: filepath.Join(t.TempDir(), "counter")}
	s.server, s.url = startServerProcess(t, s.env...)
	run := createRun(t, s.url).Id.String()
	recorder := startWrapped(t, s.url, run, wrapArgs(t)...)
	recorder.call(1, "append_line", appendArgs(s.path, "one"))
	assert.Equal(t, "appended one", recorder.nextResult(1, false))
	assert.Zero(t, recorder.exit())
	var armed api.ForkRunResponse
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, s.url+"/v1/runs/"+run+"/fork", `{}`, &armed))

	s.proxy = newContinuaProxy(t, s.url)
	s.proxy.stop, s.proxy.after = stop, true
	s.agent = startWrapped(t, s.proxy.URL, "", wrapArgs(t)...)
	s.agent.call(1, "append_line", s.write())
	require.Eventually(t, func() bool { return len(s.gates(t, "pending")) == 1 }, 30*time.Second, 5*time.Millisecond)
	s.gate = s.gates(t, "pending")[0]
	return s
}

func (s *holdScene) write() string { return appendArgs(s.path, "two") }

func (s *holdScene) gates(t *testing.T, status string) []api.Gate {
	t.Helper()
	var list api.GateList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, s.url+"/v1/gates?status="+status, "", &list))
	return list.Gates
}

func (s *holdScene) approve(t *testing.T) {
	t.Helper()
	var gate api.Gate
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, s.url+"/v1/gates/"+s.gate.Id+"/decision",
		fmt.Sprintf(`{"decision_id":%q,"verdict":"approve"}`, uuid.NewString()), &gate))
	assert.Equal(t, api.GateStatusApproved, gate.Status)
}

// restartServer kills the server and starts the next one on the same file.
func (s *holdScene) restartServer(t *testing.T) {
	t.Helper()
	s.server.kill()
	s.proxy.setTarget(t, "")
	s.proxy.CloseClientConnections()
	s.server, s.url = startServerProcess(t, s.env...)
	s.proxy.setTarget(t, s.url)
}

func (s *holdScene) awaitHeld(t *testing.T) {
	t.Helper()
	select {
	case <-s.proxy.held:
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the server does not answer the request")
	}
}

// requireRanOnce checks that the write ran once, and used up the one gate.
func (s *holdScene) requireRanOnce(t *testing.T) {
	t.Helper()
	assert.Equal(t, []string{"one", "two"}, linesOf(s.path), "the write runs once")
	assert.Empty(t, s.gates(t, "pending"))
	consumed := s.gates(t, "consumed")
	require.Len(t, consumed, 1)
	assert.Equal(t, s.gate.Id, consumed[0].Id)
}

// Test P2 of the design: the server is killed with kill -9 while it holds a call, also when it has
// just given the approval to the call. The call of the agent returns the result, with no error, and
// the write runs once (#589).
func TestAHeldCallSurvivesTheServer(t *testing.T) {
	t.Parallel()
	t.Run("during the hold", func(t *testing.T) {
		t.Parallel()
		s := newHoldScene(t, "")
		s.restartServer(t)
		s.approve(t)
		assert.Equal(t, "appended two", s.agent.nextResult(1, false))
		s.requireRanOnce(t)
		assert.Zero(t, s.agent.exit())
	})
	t.Run("after the claim", func(t *testing.T) {
		t.Parallel()
		s := newHoldScene(t, ":claim")
		s.approve(t)
		s.awaitHeld(t)
		assert.Equal(t, []string{"one"}, linesOf(s.path), "the shim did not get the approval")
		s.restartServer(t)
		assert.Equal(t, "appended two", s.agent.nextResult(1, false))
		s.requireRanOnce(t)
		assert.Zero(t, s.agent.exit())
	})
}

// Test P3 of the design: the agent and its shim are killed with kill -9 during the hold. The next
// agent makes the same call, takes the gate over, and the write runs once (#589).
func TestAHeldCallSurvivesItsAgent(t *testing.T) {
	t.Parallel()
	for name, approveFirst := range map[string]bool{"approved before the retry": true, "approved after the retry": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newHoldScene(t, "", noStartGrace)
			s.agent.kill()
			if approveFirst {
				s.approve(t)
			}
			next := startNextAgent(t, s.url, "", wrapArgs(t)...)
			next.call(1, "append_line", s.write())
			if !approveFirst {
				require.Eventually(t, func() bool {
					pending := s.gates(t, "pending")
					return len(pending) == 1 && pending[0].RunId != s.gate.RunId
				}, 30*time.Second, 5*time.Millisecond, "the retry takes the gate over")
				s.approve(t)
			}
			assert.Equal(t, "appended two", next.nextResult(1, false))
			s.requireRanOnce(t)
			assert.Equal(t, s.gate.OriginRunId, s.gates(t, "consumed")[0].OriginRunId, "the gate keeps its origin")
			assert.Zero(t, next.exit())
		})
	}
}

// The shim is killed between the claim of the approval and the send. Continua cannot know that the
// write did not run, so the approval is used up, and the call of the next agent asks again (#589).
func TestAKilledShimUsesUpItsClaim(t *testing.T) {
	t.Parallel()
	s := newHoldScene(t, ":claim", noStartGrace)
	s.approve(t)
	s.awaitHeld(t)
	s.agent.kill()
	requireSteps(t, s.url, s.gate.RunId, "in_doubt")
	next := startNextAgent(t, s.url, "", wrapArgs(t)...)
	next.call(1, "append_line", s.write())
	require.Eventually(t, func() bool { return len(s.gates(t, "pending")) == 1 }, 30*time.Second, 5*time.Millisecond)
	assert.NotEqual(t, s.gate.Id, s.gates(t, "pending")[0].Id)
	assert.Equal(t, []string{"one"}, linesOf(s.path))
}

// The agent cancels its call between the claim of the approval and the send. The gate is approved
// again, and the next equal call of the session runs once (#589).
func TestACancelAfterTheClaimGivesTheApprovalBack(t *testing.T) {
	t.Parallel()
	s := newHoldScene(t, ":claim")
	s.approve(t)
	s.awaitHeld(t)
	require.Len(t, s.gates(t, "consumed"), 1, "the call has the approval")
	s.agent.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	require.Eventually(t, func() bool { return len(s.gates(t, "approved")) == 1 }, 30*time.Second, 5*time.Millisecond)
	requireSteps(t, s.url, s.gate.RunId, "abandoned")
	s.agent.call(2, "append_line", s.write())
	assert.Equal(t, "appended two", s.agent.nextResult(2, false))
	s.requireRanOnce(t)
	assert.Zero(t, s.agent.exit())
}
