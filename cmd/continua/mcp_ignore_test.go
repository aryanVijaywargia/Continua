package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api"
)

// putIgnorePolicy stores a policy that ignores these arguments of the write of the toy, as the version
// after base.
func putIgnorePolicy(t *testing.T, server string, base int, paths ...string) {
	t.Helper()
	list, err := json.Marshal(paths)
	require.NoError(t, err)
	var stored api.Policy
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, server+"/v1/policy", fmt.Sprintf(
		`{"base_version":%d,"doc":{"version":1,"defaults":{"hold_for":"1s"},"servers":{"toy":{"tools":[{"match":"append_line","ignore_args":%s}]}}}}`,
		base, list), &stored))
}

// withRequestID adds a new request id to the arguments of a call.
func withRequestID(args string) string {
	return strings.TrimSuffix(args, "}") + fmt.Sprintf(`,"request_id":%q}`, uuid.NewString())
}

// An agent that starts again makes its write with a new request id. The policy ignores it, so the
// agent gets the recorded result, and the write runs once (#753).
func TestWrapIgnoresArguments(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	putIgnorePolicy(t, server, 0, "$.request_id")
	run := createRun(t, server).Id
	path := filepath.Join(t.TempDir(), "counter")
	first := withRequestID(appendArgs(path, "one"))
	agent := startWrapped(t, server, run.String(), wrapArgs(t)...)
	agent.call(1, "append_line", first)
	assert.Equal(t, "appended one", agent.nextResult(1, false))
	agent.call(2, "append_line", withRequestID(appendArgs(path, "two")))
	assert.Equal(t, "appended two", agent.nextResult(2, false))
	assert.Zero(t, agent.exit())

	next := startNextAgent(t, server, run.String(), wrapArgs(t)...)
	next.call(1, "append_line", withRequestID(appendArgs(path, "one")))
	assert.Equal(t, "appended one", next.nextResult(1, false))
	assert.Equal(t, []string{"one", "two"}, linesOf(path), "the recorded write does not run again")
	next.call(2, "append_line", withRequestID(appendArgs(path, "one")))
	assert.Equal(t, "appended one", next.nextResult(2, false))
	assert.Equal(t, []string{"one", "two", "one"}, linesOf(path), "a second write of the same agent runs")

	steps := runDetail(t, server, run).Steps
	require.Len(t, steps, 3)
	shown, err := json.Marshal(steps[0].Input.Value)
	require.NoError(t, err)
	assert.JSONEq(t, first, string(shown), "the step has all the arguments")
}

// An agent cancels a write that runs, and makes it again with a new request id, in the same session or
// in another one, before or after continua has the result. The write runs once in each order.
func TestWrapTheLostAnswerRaceWithARequestID(t *testing.T) {
	t.Parallel()
	for _, same := range []bool{true, false} {
		for _, recordFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("one session %t, recorded first %t", same, recordFirst), func(t *testing.T) {
				t.Parallel()
				_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
				putIgnorePolicy(t, server, 0, "$.request_id")
				run := createRun(t, server).Id.String()
				path := filepath.Join(t.TempDir(), "counter")
				proxy := newContinuaProxy(t, server)
				one := startWrapped(t, proxy.URL, run, wrapArgs(t)...)
				next := one
				if !same {
					next = startWrapped(t, server, run, wrapArgs(t)...)
				}
				args, release := heldArgs(t, path)
				one.call(1, "append_line", withRequestID(args))
				require.Eventually(t, func() bool { return len(linesOf(path)) == 1 }, 30*time.Second, time.Millisecond)
				var goOn chan<- struct{}
				if !recordFirst {
					// The retry comes while the result is on its way to continua.
					var held <-chan struct{}
					held, goOn = proxy.holdComplete()
					release()
					<-held
				}
				one.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
				if recordFirst {
					release()
					require.Eventually(t, func() bool {
						steps := runDetail(t, server, uuid.MustParse(run)).Steps
						return len(steps) == 1 && steps[0].Status == api.StepStatusCompleted
					}, 30*time.Second, 5*time.Millisecond)
				}
				next.call(2, "append_line", withRequestID(args))
				if !recordFirst {
					time.Sleep(300 * time.Millisecond)
					close(goOn)
				}
				if same {
					one.nextResult(1, false) // also a cancelled call of a tool gets the answer of its server
				}
				assert.Equal(t, "appended one", next.nextRecorded(2))
				assert.Equal(t, []string{"one"}, linesOf(path), "the write runs once")
				next.call(3, "append_line", withRequestID(args))
				assert.Equal(t, "appended one", next.nextResult(3, false))
				assert.Equal(t, []string{"one", "one"}, linesOf(path), "a new write runs")
			})
		}
	}
}

// A write is in doubt, and a user lets the agent run it again. What goes to the MCP server is what the
// gate and the step show, also when the agent now has another value of the ignored argument.
func TestWrapRunsTheArgumentsThatTheGateShows(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	putIgnorePolicy(t, server, 0, "$.line")
	run := createRun(t, server).Id
	path := filepath.Join(t.TempDir(), "counter")
	one := startWrapped(t, server, run.String(), wrapArgs(t)...)
	one.call(1, "append_line", appendArgs(path, "one"))
	assert.Equal(t, "appended one", one.nextResult(1, false))
	args := func(line string) string {
		return fmt.Sprintf(`{"path":%q,"line":%q,"sleep_ms":60000}`, path, line)
	}
	one.call(2, "append_line", args("first"))
	require.Eventually(t, func() bool { return len(linesOf(path)) == 2 }, 30*time.Second, time.Millisecond)
	one.kill()

	next := startNextAgent(t, server, run.String(), wrapArgs(t)...)
	next.call(1, "append_line", args("second"))
	assertInDoubt(t, next.nextResult(1, true))
	var list api.GateList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/gates?status=pending", "", &list))
	require.Len(t, list.Gates, 1)
	assert.Equal(t, "first", list.Gates[0].Input.Value.(map[string]any)["line"])
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, server+"/v1/gates/"+list.Gates[0].Id+"/decision",
		fmt.Sprintf(`{"decision_id":%q,"verdict":"approve"}`, uuid.NewString()), new(api.Gate)))
	next.call(2, "append_line", args("third"))
	require.Eventually(t, func() bool { return len(linesOf(path)) == 3 }, 30*time.Second, time.Millisecond)
	assert.Equal(t, []string{"one", "first", "first"}, linesOf(path))
}

// ignoreStorm is an agent that makes writes until each one has its result, with a new request id each
// time, while its sessions, the server and the answers of the server fail.
type ignoreStorm struct {
	t      *testing.T
	random *rand.Rand
	env    []string
	server *testProcess
	url    string
	proxy  *continuaProxy
	path   string
	// run is the fixed run, or "": then each call names one of two traces.
	run      string
	sessions [2]*testAgent
	// restarted is true once the first agent process, the test, is gone. The later ones have one session.
	restarted bool
	lastID    int
	policies  int
	log       strings.Builder
}

func (s *ignoreStorm) logf(format string, args ...any) { fmt.Fprintf(&s.log, format+"\n", args...) }

// session returns an open session of the agent.
func (s *ignoreStorm) session(i int) *testAgent {
	if s.sessions[i] == nil {
		s.logf("session %d starts, in another agent process: %t", i, s.restarted)
		args, start := append([]string{"--begin-wait", "5s"}, wrapArgs(s.t)...), startWrapped
		if s.restarted {
			start = startNextAgent
		}
		s.sessions[i] = start(s.t, s.proxy.URL, s.run, args...)
	}
	return s.sessions[i]
}

// choose returns the session of the next call.
func (s *ignoreStorm) choose() int {
	if s.restarted {
		return 0
	}
	return s.random.IntN(2)
}

// closeSession kills the session. The test can still read what it wrote before.
func (s *ignoreStorm) closeSession(i int) {
	if s.sessions[i] == nil {
		return
	}
	s.logf("session %d is killed", i)
	_ = s.sessions[i].stdin.Close()      // the shim of another agent process is not the process that kill ends
	_ = s.sessions[i].cmd.Process.Kill() // not Wait, which closes the output before the test read it
	s.sessions[i] = nil
}

// attempt makes the write once, in the session, with at most one failure. It returns the text of the
// result, or "" without one.
func (s *ignoreStorm) attempt(line string, sleepMS, i int) string {
	s.lastID++
	id := s.lastID
	meta := ""
	if s.run == "" {
		meta = fmt.Sprintf(`,"_meta":{"traceparent":"00-%032x-00f067aa0ba902b7-01"}`, 1+s.random.IntN(2))
	}
	agent := s.session(i)
	args := withRequestID(fmt.Sprintf(`{"path":%q,"line":%q,"sleep_ms":%d,"note":"n"}`, s.path, line, sleepMS))
	failure := s.random.IntN(6)
	if failure == 3 {
		s.proxy.mu.Lock()
		s.proxy.lose = append(s.proxy.lose, s.random.IntN(2) == 0, s.random.IntN(2) == 0)
		s.proxy.mu.Unlock()
	}
	s.logf("call %d of %s in session %d with failure %d: %s%s", id, line, i, failure, args, meta)
	_, err := fmt.Fprintf(agent.stdin, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"append_line","arguments":%s%s}}`+"\n", id, args, meta)
	if err != nil {
		s.closeSession(i)
		return ""
	}
	time.Sleep(time.Duration(s.random.IntN(40)) * time.Millisecond)
	switch failure {
	case 0:
		s.closeSession(i)
	case 1:
		s.logf("call %d is cancelled", id)
		_, _ = fmt.Fprintf(agent.stdin, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d}}`+"\n", id)
		return ""
	case 2:
		if s.random.IntN(3) == 0 {
			s.logf("the server is killed")
			s.server.kill()
			s.proxy.setTarget(s.t, "")
			s.proxy.CloseClientConnections()
			s.server, s.url = startServerProcess(s.t, s.env...)
			s.proxy.setTarget(s.t, s.url)
		}
	case 4:
		s.closeSession(0)
		s.closeSession(1)
		s.restarted = s.run != "" // without a fixed run, another agent process has another run
	}
	text := s.answer(agent, id)
	if text == "" && s.sessions[i] == nil && !s.restarted && s.recorded(args) {
		// A shim records that the agent has the answer, and then writes it. Killed between the two, it
		// leaves an agent process that lives and did not get it, and continua cannot know that. This is
		// so for each call, also without ignored arguments. The next agent process gets the result.
		s.logf("the shim recorded the answer to call %d before it was killed", id)
		return "appended " + line
	}
	return text
}

// recorded reports whether continua has the result of the call with these arguments.
func (s *ignoreStorm) recorded(args string) bool {
	time.Sleep(100 * time.Millisecond) // a request of the killed shim can be on its way
	var call struct {
		RequestID string `json:"request_id"`
	}
	require.NoError(s.t, json.Unmarshal([]byte(args), &call))
	for _, step := range s.steps(call.RequestID) {
		if strings.Contains(step, `"status":"completed"`) {
			return true
		}
	}
	return false
}

// answer returns the text of the result of the call, or "" without one. It reads the output of a
// killed session to its end: an answer that the shim wrote is one that the agent has.
func (s *ignoreStorm) answer(agent *testAgent, id int) string {
	deadline := time.After(20 * time.Second)
	for {
		select {
		case got, ok := <-agent.lines:
			if !ok {
				return ""
			}
			var answer struct {
				ID     int `json:"id"`
				Result struct {
					IsError bool `json:"isError"`
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"result"`
			}
			if err := json.Unmarshal([]byte(got), &answer); err != nil || answer.ID != id {
				continue // the end of a killed session can cut a line
			}
			s.logf("answer: %s", strings.TrimSpace(got))
			if answer.Result.IsError || len(answer.Result.Content) == 0 {
				return ""
			}
			return answer.Result.Content[0].Text
		case <-deadline:
			require.Fail(s.t, "a call has no answer", "call %d\n%s", id, s.log.String())
			return ""
		}
	}
}

// The rule of the engine for random failures: a write that the agent makes again and again, each time
// with a new request id, runs at most once, as nobody decides anything here. A result that the agent
// gets is the one of a write that ran.
func TestWrapRandomRetriesWithNewRequestIDs(t *testing.T) {
	t.Parallel()
	for seed := range uint64(12) {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			t.Parallel()
			s := &ignoreStorm{
				t: t, random: rand.New(rand.NewPCG(seed, 753)), env: serverEnv(t, noStartGrace),
				path: filepath.Join(t.TempDir(), "counter"),
			}
			s.server, s.url = startServerProcess(t, s.env...)
			s.proxy = newContinuaProxy(t, s.url)
			putIgnorePolicy(t, s.url, 0, "$.request_id")
			s.policies = 1
			if seed%2 == 0 {
				s.run = createRun(t, s.url).Id.String()
			}
			done := 0
			for n := range 8 {
				line := fmt.Sprintf("write %d", n)
				if n == 4 {
					// Runs that start from now on ignore more. A run that is open does not.
					putIgnorePolicy(t, s.url, s.policies, "$.request_id", "$.note")
					s.policies++
				}
				sleepMS := s.random.IntN(40)
				for range 6 {
					if text := s.attempt(line, sleepMS, s.choose()); text != "" {
						require.Equal(t, "appended "+line, text, s.log.String())
						require.Contains(t, linesOf(s.path), line, "the result is of a write that ran\n%s", s.log.String())
						done++
						break
					}
				}
			}
			for i := range s.sessions {
				if s.sessions[i] != nil {
					s.sessions[i].exit() // what still runs ends
				}
			}
			times := map[string]int{}
			for _, line := range linesOf(s.path) {
				times[line]++
				if times[line] > 1 {
					require.Fail(t, line+" ran twice", "%s\n%s", s.log.String(), strings.Join(s.steps(line), "\n"))
				}
			}
			assert.NotEmpty(t, times)
			t.Logf("%d of 8 writes have a result, and %d ran", done, len(times))
		})
	}
}

// steps returns the steps, as JSON, that have this text.
func (s *ignoreStorm) steps(text string) (steps []string) {
	var runs api.RunList
	require.Equal(s.t, http.StatusOK, engineRequest(s.t, http.MethodGet, s.url+"/v1/runs", "", &runs))
	for i := range runs.Runs {
		for _, step := range runDetail(s.t, s.url, runs.Runs[i].Id).Steps {
			if shown, err := json.Marshal(step); err == nil && strings.Contains(string(shown), text) {
				steps = append(steps, string(shown))
			}
		}
	}
	return steps
}
