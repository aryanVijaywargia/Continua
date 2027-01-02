package main

import (
	"encoding/json"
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

const taskMeta = `{"io.modelcontextprotocol/clientCapabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}}},` +
	`"io.modelcontextprotocol/clientInfo":{"name":"agent","version":"1"},"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`

// mcpTask is a CreateTaskResult, or what a tasks/get tells.
type mcpTask struct {
	ResultType    string `json:"resultType"`
	TaskID        string `json:"taskId"`
	Status        string `json:"status"`
	StatusMessage string `json:"statusMessage"`
	Result        struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
}

func (m mcpTask) text(t *testing.T) string {
	t.Helper()
	require.Len(t, m.Result.Content, 1, m.Status)
	return m.Result.Content[0].Text
}

func (a *testAgent) nextTask() mcpTask {
	a.t.Helper()
	line := a.next()
	var answer struct {
		Result *mcpTask `json:"result"`
	}
	require.NoError(a.t, json.Unmarshal([]byte(line), &answer), line)
	require.NotNil(a.t, answer.Result, line)
	return *answer.Result
}

// callForTask makes a write as a client that takes tasks.
func (a *testAgent) callForTask(id int, args string) mcpTask {
	a.t.Helper()
	a.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"append_line","arguments":%s,"_meta":%s}}`, id, args, taskMeta))
	return a.nextTask()
}

// waitingTask is callForTask for a write that waits for a decision.
func (a *testAgent) waitingTask(id int, args string) string {
	a.t.Helper()
	task := a.callForTask(id, args)
	require.Equal(a.t, "task", task.ResultType)
	require.Equal(a.t, "working", task.Status)
	return task.TaskID
}

func (a *testAgent) askTask(method, task string) mcpTask {
	a.t.Helper()
	a.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":1000,"method":%q,"params":{"taskId":%q,"_meta":%s}}`, method, task, taskMeta))
	return a.nextTask()
}

// endedTask polls until the task has ended.
func (a *testAgent) endedTask(task string) (ended mcpTask) {
	a.t.Helper()
	require.Eventually(a.t, func() bool {
		ended = a.askTask("tasks/get", task)
		return ended.Status != "working"
	}, 30*time.Second, 20*time.Millisecond)
	return ended
}

// An agent that takes the tasks of MCP, behind continua mcp wrap (#598). Whatever it does with the
// handle, one approval appends one line.
func TestAnApprovalAsATask(t *testing.T) {
	t.Parallel()
	_, url := startServerProcess(t, serverEnv(t, noStartGrace)...)
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, url+"/v1/policy", approvalScenePolicy, new(api.Policy)))
	start := func(t *testing.T, s *approvalScene, line string) (a *testAgent, task string, gate api.Gate) {
		t.Helper()
		a = startWrapped(t, s.url, s.run.String(), wrapArgs(t)...)
		task = a.waitingTask(1, appendArgs(s.path, line))
		return a, task, s.awaitGates(t, 1)[0]
	}
	for name, test := range map[string]func(*testing.T, *approvalScene){
		"polled to the result": func(t *testing.T, s *approvalScene) {
			a, task, gate := start(t, s, "one")
			waiting := a.askTask("tasks/get", task)
			assert.Equal(t, "working", waiting.Status, "%+v", waiting)
			s.decide(t, &gate, api.GateVerdictApprove, "")
			for range 2 {
				ended := a.endedTask(task)
				assert.Equal(t, "completed", ended.Status)
				assert.Equal(t, "appended one", ended.text(t))
			}
			requireSteps(t, s.url, s.run, "completed")
			assert.Equal(t, []string{"one"}, linesOf(s.path))
			// The approval is used up, and the agent has the result: the same call is a new one.
			a.waitingTask(2, appendArgs(s.path, "one"))
			s.awaitGates(t, 2)
			assert.Zero(t, a.exit())
		},
		"rejected": func(t *testing.T, s *approvalScene) {
			a, task, gate := start(t, s, "one")
			s.decide(t, &gate, api.GateVerdictReject, "not today")
			for range 2 {
				ended := a.endedTask(task)
				assert.True(t, ended.Result.IsError)
				assert.Contains(t, ended.text(t), "This call did not run: it was rejected in Continua. The comment: not today")
				assert.Contains(t, ended.text(t), "Ask the user")
			}
			assert.Empty(t, linesOf(s.path))
		},
		"nobody decides": func(t *testing.T, s *approvalScene) {
			a, task, _ := start(t, s, "short gate")
			for range 2 {
				assert.Contains(t, a.endedTask(task).text(t), "This call did not run: nobody approved it in time.")
			}
			requireSteps(t, s.url, s.run, "failed")
			assert.Empty(t, linesOf(s.path))
		},
		"never polled": func(t *testing.T, s *approvalScene) {
			a, _, gate := start(t, s, "one")
			s.decide(t, &gate, api.GateVerdictApprove, "")
			assert.Zero(t, a.exit())
			assert.Empty(t, linesOf(s.path), "an approval runs nothing by itself")
			assert.Equal(t, api.GateStatusApproved, s.gates(t)[0].Status)
			next := startNextAgent(t, s.url, createRun(t, s.url).Id.String(), wrapArgs(t)...)
			next.call(1, "append_line", appendArgs(s.path, "one"))
			assert.Equal(t, "appended one", next.nextResult(1, false))
			assert.Len(t, s.gates(t), 1)
			assert.Equal(t, []string{"one"}, linesOf(s.path))
		},
		"polled after the shim was killed": func(t *testing.T, s *approvalScene) {
			a, task, gate := start(t, s, "one")
			a.kill()
			next := startNextAgent(t, s.url, createRun(t, s.url).Id.String(), wrapArgs(t)...)
			assert.Equal(t, "working", next.askTask("tasks/get", task).Status)
			s.decide(t, &gate, api.GateVerdictApprove, "")
			assert.Equal(t, "appended one", next.endedTask(task).text(t))
			third := startNextAgent(t, s.url, createRun(t, s.url).Id.String(), wrapArgs(t)...)
			assert.Equal(t, "appended one", third.endedTask(task).text(t))
			assert.Equal(t, []string{"one"}, linesOf(s.path))
			assert.Len(t, s.gates(t), 1)
		},
		"cancelled here after another agent polled it": func(t *testing.T, s *approvalScene) {
			a, task, gate := start(t, s, "one")
			next := startNextAgent(t, s.url, createRun(t, s.url).Id.String(), wrapArgs(t)...)
			s.decide(t, &gate, api.GateVerdictApprove, "")
			assert.Equal(t, "appended one", next.endedTask(task).text(t))
			a.askTask("tasks/cancel", task)
			for _, agent := range []*testAgent{a, next} {
				ended := agent.endedTask(task)
				assert.Equal(t, "completed", ended.Status, "the write ran: %+v", ended)
				assert.Equal(t, "appended one", ended.text(t))
			}
			assert.Equal(t, []string{"one"}, linesOf(s.path))
		},
		"repeated while it waits": func(t *testing.T, s *approvalScene) {
			a, first, gate := start(t, s, "one")
			second := a.waitingTask(2, appendArgs(s.path, "one"))
			s.decide(t, &gate, api.GateVerdictApprove, "")
			assert.Equal(t, "cancelled", a.endedTask(first).Status)
			assert.Equal(t, "appended one", a.endedTask(second).text(t))
			assert.Equal(t, "cancelled", a.endedTask(first).Status)
			assert.Len(t, s.gates(t), 1, "both calls have one gate")
			assert.Equal(t, []string{"one"}, linesOf(s.path))
		},
		"repeated after the approval": func(t *testing.T, s *approvalScene) {
			a, first, gate := start(t, s, "one")
			s.decide(t, &gate, api.GateVerdictApprove, "")
			a.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"append_line","arguments":%s,"_meta":%s}}`,
				appendArgs(s.path, "one"), taskMeta))
			assert.Equal(t, "appended one", a.nextResult(2, false), "the call has its decision, so it runs at once")
			assert.Equal(t, "cancelled", a.endedTask(first).Status)
			assert.Equal(t, []string{"one"}, linesOf(s.path))
		},
		"cancelled while the approval arrives": func(t *testing.T, s *approvalScene) {
			a, task, gate := start(t, s, "one")
			decided := make(chan struct{})
			go func() {
				defer close(decided)
				s.decide(t, &gate, api.GateVerdictApprove, "")
			}()
			assert.Equal(t, "complete", a.askTask("tasks/cancel", task).ResultType)
			<-decided
			assert.Equal(t, "cancelled", a.endedTask(task).Status)
			assert.Empty(t, linesOf(s.path))
			a.call(2, "append_line", appendArgs(s.path, "one"))
			assert.Equal(t, "appended one", a.nextResult(2, false), "the approval is for the next equal call")
			assert.Equal(t, []string{"one"}, linesOf(s.path))
			assert.Len(t, s.gates(t), 1)
		},
		"a call without a decision": func(t *testing.T, s *approvalScene) {
			a := startWrapped(t, s.url, s.run.String(), wrapArgs(t)...)
			a.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"none"},"_meta":` + taskMeta + `}}`)
			assert.Equal(t, "cannot read the file", a.nextResult(1, true))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, &approvalScene{url: url, run: createRun(t, url).Id, path: filepath.Join(t.TempDir(), "counter")})
		})
	}
}

// The server is killed with kill -9 while a task waits, and when it has just given the approval to a
// poll. The task goes on, and the write runs once.
func TestATaskSurvivesTheServer(t *testing.T) {
	t.Parallel()
	for _, stop := range []string{"", ":claim"} {
		t.Run("stopped at "+stop, func(t *testing.T) {
			t.Parallel()
			s := &holdScene{env: serverEnv(t), path: filepath.Join(t.TempDir(), "counter")}
			s.server, s.url = startServerProcess(t, s.env...)
			require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, s.url+"/v1/policy", approvalScenePolicy, new(api.Policy)))
			s.proxy = newContinuaProxy(t, s.url)
			s.proxy.stop, s.proxy.after = stop, true
			s.agent = startWrapped(t, s.proxy.URL, "", wrapArgs(t)...)
			task := s.agent.waitingTask(1, s.write())
			s.gate = s.gates(t, "pending")[0]
			if stop != "" {
				s.approve(t)
				s.agent.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tasks/get","params":{"taskId":%q,"_meta":%s}}`, task, taskMeta))
				s.awaitHeld(t)
				assert.Empty(t, linesOf(s.path), "the shim did not get the approval")
			}
			s.restartServer(t)
			if stop == "" {
				s.approve(t)
			} else {
				s.agent.nextTask()
			}
			assert.Equal(t, "appended two", s.agent.endedTask(task).text(t))
			assert.Equal(t, []string{"two"}, linesOf(s.path))
			assert.Empty(t, s.gates(t, "pending"))
			assert.Len(t, s.gates(t, "consumed"), 1)
			assert.Zero(t, s.agent.exit())
		})
	}
}

// A handle of one project tells nothing in another one, and one with another call is unknown.
func TestATaskOfAnotherProject(t *testing.T) {
	t.Parallel()
	_, url := startServerProcess(t, serverEnv(t)...)
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, url+"/v1/policy", approvalScenePolicy, new(api.Policy)))
	require.Equal(t, http.StatusCreated, engineRequest(t, http.MethodPost, url+"/api/projects", `{"name":"other"}`, new(api.Project)))
	s := &approvalScene{url: url, run: createRun(t, url).Id, path: filepath.Join(t.TempDir(), "counter")}
	a := startWrapped(t, url, s.run.String(), wrapArgs(t)...)
	task := a.waitingTask(1, appendArgs(s.path, "one"))
	s.decide(t, &s.awaitGates(t, 1)[0], api.GateVerdictApprove, "")
	stranger := startWrappedWith(t, append(wrapEnv(url, ""), "CONTINUA_PROJECT=other"), wrapArgs(t)...)
	for _, method := range []string{"tasks/get", "tasks/cancel"} {
		stranger.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"method":%q,"params":{"taskId":%q,"_meta":%s}}`, uuid.NewString(), method, task, taskMeta))
		assert.Contains(t, stranger.next(), `"code":-32602`)
	}
	assert.Empty(t, linesOf(s.path))
	assert.Equal(t, "appended one", a.endedTask(task).text(t))
}
