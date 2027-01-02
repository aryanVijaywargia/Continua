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

const editedNote = "Continua: a person edited the arguments of this call before it ran."

// approvalScene is a server whose policy asks for an approval of each write of the toy. The line
// that a write appends chooses its times.
type approvalScene struct {
	url  string
	run  uuid.UUID
	path string
}

const approvalScenePolicy = `{"base_version":0,"doc":{"servers":{"toy":{"tools":[
	{"match":"append_line","verdict":"require_approval","hold_for":"1s","when":{"path":"$.line","op":"==","value":"short hold"}},
	{"match":"append_line","verdict":"require_approval","gate_timeout":"1s","hold_for":"30s","when":{"path":"$.line","op":"==","value":"short gate"}},
	{"match":"append_line","verdict":"require_approval","hold_for":"30s"}]}}}}`

const paused = "Paused for human approval in Continua. Nothing ran. After the decision, repeat this exact call, with the same arguments."

func (s *approvalScene) agent(t *testing.T, id int, line string) *testAgent {
	t.Helper()
	a := startWrapped(t, s.url, s.run.String(), wrapArgs(t)...)
	a.call(id, "append_line", appendArgs(s.path, line))
	return a
}

// gates returns the gates of the writes of this scene.
func (s *approvalScene) gates(t *testing.T) (gates []api.Gate) {
	t.Helper()
	var list api.GateList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, s.url+"/v1/gates?limit=100", "", &list))
	for i := range list.Gates {
		if args, ok := list.Gates[i].Input.Value.(map[string]any); ok && args["path"] == s.path {
			gates = append(gates, list.Gates[i])
		}
	}
	return gates
}

// awaitGates waits until n writes wait for a decision.
func (s *approvalScene) awaitGates(t *testing.T, n int) []api.Gate {
	t.Helper()
	require.Eventually(t, func() bool { return len(s.gates(t)) == n }, 30*time.Second, 5*time.Millisecond)
	return s.gates(t)
}

func (s *approvalScene) decide(t *testing.T, gate *api.Gate, verdict api.GateVerdict, comment string) {
	t.Helper()
	s.decideWith(t, gate, fmt.Sprintf(`"verdict":%q,"comment":%q`, verdict, comment))
}

// decideWith decides the gate with these fields of the request.
func (s *approvalScene) decideWith(t *testing.T, gate *api.Gate, fields string) {
	t.Helper()
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, s.url+"/v1/gates/"+gate.Id+"/decision",
		fmt.Sprintf(`{"decision_id":%q,%s}`, uuid.NewString(), fields), new(api.Gate)))
}

// A policy asks for an approval of an MCP tool, and an agent calls it through continua mcp wrap (#589,
// #595). The toy appends one line for each write that reaches it.
func TestAPolicyApproval(t *testing.T) {
	t.Parallel()
	_, url := startServerProcess(t, serverEnv(t, noStartGrace)...)
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, url+"/v1/policy", approvalScenePolicy, new(api.Policy)))
	for name, test := range map[string]func(*testing.T, *approvalScene){
		"approved during the hold": func(t *testing.T, s *approvalScene) {
			a := s.agent(t, 1, "one")
			gate := s.awaitGates(t, 1)[0]
			assert.Equal(t, "servers.toy.tools[2]", *gate.PolicyRule)
			assert.Empty(t, linesOf(s.path))
			s.decide(t, &gate, api.GateVerdictApprove, "")
			assert.Equal(t, "appended one", a.nextResult(1, false))
			assert.Equal(t, []string{"one"}, linesOf(s.path))
			assert.Zero(t, a.exit())
		},
		"approved after the hold": func(t *testing.T, s *approvalScene) {
			a := s.agent(t, 1, "short hold")
			assert.Equal(t, paused, a.nextResult(1, true))
			gate := s.awaitGates(t, 1)[0]
			requireSteps(t, s.url, s.run, "abandoned")
			s.decide(t, &gate, api.GateVerdictApprove, "")
			assert.Empty(t, linesOf(s.path), "an approval runs nothing by itself")
			a.call(2, "append_line", appendArgs(s.path, "short hold"))
			assert.Equal(t, "appended short hold", a.nextResult(2, false))
			// The approval is used up.
			a.call(3, "append_line", appendArgs(s.path, "short hold"))
			assert.Equal(t, paused, a.nextResult(3, true))
			assert.Len(t, s.gates(t), 2)
			assert.Equal(t, []string{"short hold"}, linesOf(s.path))
			assert.Zero(t, a.exit())
		},
		"approved with edits": func(t *testing.T, s *approvalScene) {
			a := startNextAgent(t, s.url, s.run.String(), wrapArgs(t)...)
			a.call(1, "append_line", appendArgs(s.path, "one"))
			gate := s.awaitGates(t, 1)[0]
			s.decideWith(t, &gate, `"verdict":"approve","edited_args":`+appendArgs(s.path, "edited"))
			assert.Equal(t, []string{editedNote, "appended edited"}, a.nextTexts(1, false))
			step := requireSteps(t, s.url, s.run, "completed")[0]
			assert.Equal(t, "one", step.Input.Value.(map[string]any)["line"])
			assert.Equal(t, "edited", step.EffectiveInput.Value.(map[string]any)["line"])
			assert.Zero(t, a.exit())

			// The next agent of the run makes the call that the first one made, and it does not run.
			next := s.agent(t, 1, "one")
			assert.Equal(t, []string{editedNote, "appended edited"}, next.nextTexts(1, false))
			assert.Zero(t, next.exit())
			assert.Equal(t, []string{"edited"}, linesOf(s.path))
			assert.Len(t, s.gates(t), 1)
		},
		"approved for the run": func(t *testing.T, s *approvalScene) {
			a := s.agent(t, 1, "short hold")
			gate := s.awaitGates(t, 1)[0]
			s.decideWith(t, &gate, `"verdict":"approve","scope":"run_tool_args"`)
			assert.Equal(t, "appended short hold", a.nextResult(1, false))
			a.call(2, "append_line", appendArgs(s.path, "short hold"))
			assert.Equal(t, "appended short hold", a.nextResult(2, false))
			assert.Len(t, s.gates(t), 1, "the second equal call has no gate")
			assert.Equal(t, []string{"short hold", "short hold"}, linesOf(s.path))
			a.call(3, "append_line", appendArgs(s.path, "other"))
			s.awaitGates(t, 2)
			a.kill()
		},
		"rejected": func(t *testing.T, s *approvalScene) {
			a := s.agent(t, 1, "one")
			gate := s.awaitGates(t, 1)[0]
			s.decide(t, &gate, api.GateVerdictReject, "not today")
			text := a.nextResult(1, true)
			assert.Contains(t, text, "This call did not run: it was rejected in Continua. The comment: not today")
			assert.Contains(t, text, "Ask the user")
			requireSteps(t, s.url, s.run, "failed")
			assert.Empty(t, linesOf(s.path))
			assert.Zero(t, a.exit())
		},
		"nobody decides": func(t *testing.T, s *approvalScene) {
			a := s.agent(t, 1, "short gate")
			assert.Contains(t, a.nextResult(1, true), "This call did not run: nobody approved it in time.")
			gate := s.awaitGates(t, 1)[0]
			assert.Equal(t, api.GateStatusExpired, gate.Status)
			requireSteps(t, s.url, s.run, "failed")
			assert.Empty(t, linesOf(s.path))
			assert.Zero(t, a.exit())
		},
		"two sessions": func(t *testing.T, s *approvalScene) {
			one := s.agent(t, 1, "one")
			gate := s.awaitGates(t, 1)[0]
			two := s.agent(t, 2, "one")
			s.awaitGates(t, 2)
			s.decide(t, &gate, api.GateVerdictApprove, "")
			assert.Equal(t, "appended one", one.nextResult(1, false))
			for _, other := range s.gates(t) {
				if other.Id != gate.Id {
					assert.Equal(t, api.GateStatusPending, other.Status, "the approval is for the other call")
					s.decide(t, &other, api.GateVerdictReject, "once is enough")
				}
			}
			assert.Contains(t, two.nextResult(2, true), "once is enough")
			assert.Equal(t, []string{"one"}, linesOf(s.path))
			assert.Zero(t, one.exit())
			assert.Zero(t, two.exit())
		},
		"the agent is killed": func(t *testing.T, s *approvalScene) {
			a := s.agent(t, 1, "one")
			gate := s.awaitGates(t, 1)[0]
			a.kill()
			s.decide(t, &gate, api.GateVerdictApprove, "")
			other := createRun(t, s.url).Id
			next := startNextAgent(t, s.url, other.String(), wrapArgs(t)...)
			next.call(1, "append_line", appendArgs(s.path, "one"))
			assert.Equal(t, "appended one", next.nextResult(1, false))
			assert.Equal(t, []string{"one"}, linesOf(s.path))
			after := s.gates(t)
			require.Len(t, after, 1)
			assert.Equal(t, api.GateStatusConsumed, after[0].Status)
			requireSteps(t, s.url, s.run, "superseded")
			requireSteps(t, s.url, other, "completed")
			assert.Zero(t, next.exit())
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, &approvalScene{url: url, run: createRun(t, url).Id, path: filepath.Join(t.TempDir(), "counter")})
		})
	}
}
