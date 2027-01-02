package shim

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
	"github.com/aryanvijaywargia/continua/internal/engine/calls"
)

// taskMeta is the _meta of a request of a client that takes tasks.
const taskMeta = `{"io.modelcontextprotocol/clientCapabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}}},` +
	`"io.modelcontextprotocol/clientInfo":{"name":"agent","version":"1"},"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`

// taskAnswer is an answer about a task: a CreateTaskResult, or the one to a tasks/get.
type taskAnswer struct {
	ID     json.RawMessage `json:"id"`
	Result struct {
		ResultType    string          `json:"resultType"`
		TaskID        string          `json:"taskId"`
		Status        string          `json:"status"`
		StatusMessage string          `json:"statusMessage"`
		CreatedAt     time.Time       `json:"createdAt"`
		LastUpdatedAt time.Time       `json:"lastUpdatedAt"`
		TTL           json.RawMessage `json:"ttlMs"`
		PollInterval  int             `json:"pollIntervalMs"`
		Result        json.RawMessage `json:"result"`
		Error         *rpcError       `json:"error"`
	} `json:"result"`
	Error *rpcError `json:"error"`
}

func (s *scene) nextTask() taskAnswer {
	s.t.Helper()
	var answer taskAnswer
	line := s.next()
	require.NoError(s.t, json.Unmarshal([]byte(line), &answer), line)
	return answer
}

func (s *scene) callForTask(id int) {
	s.t.Helper()
	s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":1},"_meta":%s}}`,
		id, strings.Replace(taskMeta, "{", `{"progressToken":7,`, 1)))
}

// task makes a call that waits, and returns its handle.
func (s *scene) task(id int) string {
	s.t.Helper()
	s.callForTask(id)
	created := s.nextTask()
	require.Equal(s.t, "task", created.Result.ResultType)
	return created.Result.TaskID
}

func (s *scene) ask(id int, method, task string) taskAnswer {
	s.t.Helper()
	s.sendTask(id, method, task)
	return s.nextTask()
}

func (s *scene) sendTask(id int, method, task string) {
	s.t.Helper()
	s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":{"taskId":%q,"_meta":%s}}`, id, method, task, taskMeta))
}

// waits makes the fake answer each begin with a wait on a pending gate. claim answers the claims: n
// counts them from 1.
func (f *fakeContinua) waits(claim func(n int, w http.ResponseWriter)) {
	f.gated(contract.GateKindApproval, 100*time.Millisecond, claim)
	gated := f.answer
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op != "begin" {
			return gated(op, n, w)
		}
		_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":%d,"action":"wait","hold_for_ms":100,"gate":{"id":%q,"kind":"approval","status":"pending","run_id":%q,"origin_run_id":%q}}`,
			f.run, n, uuid.New(), f.run, f.run)
		return true
	}
}

func (f *fakeContinua) says(w io.Writer, answer string) {
	_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,%s}`, f.run, answer)
}

const recordedDone = `"action":"replay","ended_at":"2026-01-02T03:04:05Z","result":` + doneResult

// The issue's criterion: a client that takes tasks gets a handle at once and polls to the result. The
// call goes upstream once, with the approval that a poll found.
func TestATaskIsPolledToItsResult(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.waits(func(n int, w http.ResponseWriter) {
		switch n {
		case 1:
			w.WriteHeader(http.StatusNoContent)
		case 2:
			f.execute(w, `{"n":2}`)
		default:
			f.says(w, recordedDone)
		}
	})
	s := startShim(t, f, server.URL)
	s.callForTask(1)
	created := s.nextTask()
	assert.JSONEq(t, `1`, string(created.ID))
	assert.Equal(t, "task", created.Result.ResultType)
	assert.Equal(t, "working", created.Result.Status)
	assert.Equal(t, "null", string(created.Result.TTL))
	assert.Equal(t, 2000, created.Result.PollInterval)
	assert.WithinDuration(t, time.Now(), created.Result.CreatedAt, time.Minute)
	assert.Empty(t, f.sent("claim"), "the shim does not wait for the decision by itself")
	task := created.Result.TaskID

	polled := s.ask(2, methodTasksGet, task)
	assert.Equal(t, "complete", polled.Result.ResultType)
	assert.Equal(t, "working", polled.Result.Status)
	assert.Equal(t, waitsForDecision, polled.Result.StatusMessage)
	assert.Empty(t, server.received(methodToolsCall))
	for id := 3; id < 6; id++ {
		polled = s.ask(id, methodTasksGet, task)
		assert.Equal(t, "completed", polled.Result.Status)
		assert.Equal(t, task, polled.Result.TaskID)
		assert.True(t, created.Result.CreatedAt.Equal(polled.Result.CreatedAt))
		assert.Equal(t, 2026, polled.Result.LastUpdatedAt.Year())
		assert.JSONEq(t, doneResult, string(polled.Result.Result))
	}
	sent := server.received(methodToolsCall)
	require.Len(t, sent, 1)
	assert.JSONEq(t, `{"name":"write","arguments":{"n":2},"_meta":`+taskMeta+`}`, string(sent[0].params))
	assert.Equal(t, "write", sent[0].header.Get("Mcp-Name"))

	begin := requireSent[beginRequest](t, f, "begin", 1)
	var claim contract.CallClaimRequest
	require.NoError(t, json.Unmarshal(f.sent("claim")[1].body, &claim))
	assert.Equal(t, begin.ClientCallId, claim.ClientCallId)
	assert.Equal(t, begin.ExecutorId, claim.ExecutorId)
	assert.Equal(t, begin.PassId, *claim.PassId)
	assert.Zero(t, *claim.WaitMs)
	end := requireSent[completeRequest](t, f, "complete", 1)
	assert.Equal(t, begin.ClientCallId, end.ClientCallId)
	assert.True(t, *end.Undelivered, "until a poll has it, the end is for the next equal call")
	assert.Empty(t, f.sent("withdraw"))
	told := requireSent[completeRequest](t, f, "cancelled", 3) // one for each poll that got the outcome
	delivered := false
	assert.Equal(t, completeRequest{ClientCallId: begin.ClientCallId, Undelivered: &delivered}, told)
}

// Only the capability in the request itself counts, and only from 2026-07-28 on. A call that is
// decided already runs at once, and one that waits for nothing is as before.
func TestACallThatIsNoTask(t *testing.T) {
	t.Parallel()
	declared := `"io.modelcontextprotocol/clientCapabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}}}`
	for name, tt := range map[string]struct{ meta, gate, want string }{
		"not declared":         {`{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`, "pending", "Paused"},
		"no metadata":          {`{}`, "pending", "Paused"},
		"before 2026-07-28":    {`{"io.modelcontextprotocol/protocolVersion":"2025-11-25",` + declared + `}`, "pending", "Paused"},
		"approved before":      {taskMeta, "approved", "done"},
		"waits for no one":     {taskMeta, "", "done"},
		"declared in no field": {`{` + declared + `}`, "pending", "Paused"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.waits(func(_ int, w http.ResponseWriter) {
				if tt.gate == "approved" {
					f.execute(w, `{"n":1}`)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})
			waits := f.answer
			f.answer = func(op string, n int, w http.ResponseWriter) bool {
				switch {
				case op == "begin" && tt.gate == "":
					f.says(w, `"action":"execute"`)
					return true
				case op == "begin":
					f.says(w, fmt.Sprintf(`"action":"wait","hold_for_ms":100,"gate":{"kind":"approval","status":%q}`, tt.gate))
					return true
				}
				return waits(op, n, w)
			}
			s := startShim(t, f, server.URL)
			s.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}}},"clientInfo":{"name":"a","version":"1"}}}`)
			s.next()
			s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"write","arguments":{"n":1},"_meta":` + tt.meta + `}}`)
			answer := s.next()
			assert.Contains(t, answer, tt.want)
			assert.NotContains(t, answer, "taskId")
		})
	}
}

// Two polls at the same time find one approval. Both get the result of the one call.
func TestTwoPollsSendOneCall(t *testing.T) {
	t.Parallel()
	f := newFakeContinua(t)
	release := make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		<-release
		answerJSON(w, m, doneResult)
	}, nil)
	f.waits(func(_ int, w http.ResponseWriter) { f.execute(w, `{"n":1}`) })
	s := startShim(t, f, server.URL)
	task := s.task(1)
	s.sendTask(2, methodTasksGet, task)
	s.sendTask(3, methodTasksGet, task)
	for range 2 {
		polled := s.nextTask()
		assert.Equal(t, "working", polled.Result.Status)
		assert.Equal(t, runsNow, polled.Result.StatusMessage)
	}
	close(release)
	require.Eventually(t, func() bool { return s.ask(4, methodTasksGet, task).Result.Status == "completed" }, testTimeout, time.Millisecond)
	assert.Len(t, server.received(methodToolsCall), 1)
	for _, line := range server.received(methodTasksGet) {
		assert.Fail(t, "a poll went upstream", "%s", line.line)
	}
}

// A handle that comes back with a line break is the same task: its poll does not send the call again.
// Another text that decodes to the same call is one too.
func TestAnotherSpellingOfAHandleIsTheSameTask(t *testing.T) {
	t.Parallel()
	f := newFakeContinua(t)
	release := make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		<-release
		answerJSON(w, m, doneResult)
	}, nil)
	defer close(release)
	f.waits(func(_ int, w http.ResponseWriter) { // the same executor gets it again
		f.says(w, `"action":"execute","effective_args":{"n":1},"gate":{"kind":"approval","status":"consumed","tool":"write"}`)
	})
	s := startShim(t, f, server.URL)
	task := s.task(1)
	parsed := parseTaskID(task)
	require.NotNil(t, parsed)
	later := taskID(parsed.step, uuid.MustParse(parsed.clientCallID), parsed.created.Add(time.Second))
	for id, handle := range []string{task, task + "\n", task[:20] + "\r\n" + task[20:], later} {
		assert.Equal(t, "working", s.ask(id+2, methodTasksGet, handle).Result.Status)
	}
	assert.Len(t, server.received(methodToolsCall), 1)
}

// What a poll says for each answer of continua. The texts are those of a call that is held.
func TestTheStatesOfATask(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		status       int
		answer       string
		want, detail string
		errorCode    int
	}{
		"rejected":       {200, `"action":"deny","recorded":true,"reason":"It was rejected."`, "completed", "It was rejected. " + calls.AskTheUser, 0},
		"nobody decided": {200, `"action":"deny","reason":"Nobody approved it in time."`, "completed", "Nobody approved it in time. " + calls.AskTheUser, 0},
		"in doubt":       {200, `"action":"deny","reason":"The call may have run."`, "completed", "The call may have run.", 0},
		"JSON-RPC error": {200, `"action":"deny","recorded":true,"reason":"no such line (JSON-RPC error -32050)"`, "failed", `"code":-32050`, 0},
		"result by hand": {200, `"action":"replay","reason":"by a user","result":{"content":[]}`, "completed", "Continua: by a user", 0},
		"too large":      {200, `"action":"replay","truncated":true,"result":"x"`, "completed", "over 8 MiB", 0},
		"given up":       {200, `"action":"deny","reason":"` + calls.GaveUp + `"`, "cancelled", "did not run", 0},
		"taken over":     {200, `"action":"deny","reason":"` + calls.TakenOver + `"`, "cancelled", "did not run", 0},
		"withdrawn":      {409, "call_withdrawn", "cancelled", "did not run", 0},
		"runs elsewhere": {409, "call_running", "working", runsNow, 0},
		"run ended":      {409, "run_ended", "completed", "This call did not run", 0},
		"continua fails": {503, "unavailable", "working", waitsForDecision, 0},
		"another server": {409, "call_not_held", "", unknownTask, codeInvalidParams},
		"no such run":    {404, "not_found", "", unknownTask, codeInvalidParams},
		"no engine":      {501, "not_implemented", "", "Ask again", codeInternalError},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.waits(func(_ int, w http.ResponseWriter) {
				if tt.status != http.StatusOK {
					apiFailure(w, tt.status, tt.answer)
					return
				}
				f.says(w, tt.answer)
			})
			s := startShim(t, f, server.URL)
			s.sendTask(2, methodTasksGet, s.task(1))
			line := s.next()
			var polled taskAnswer
			require.NoError(t, json.Unmarshal([]byte(line), &polled))
			assert.Equal(t, tt.want, polled.Result.Status, line)
			assert.Contains(t, line, tt.detail)
			if tt.errorCode != 0 {
				require.NotNil(t, polled.Error, line)
				assert.Equal(t, tt.errorCode, polled.Error.Code)
			}
			if tt.want == "completed" {
				assert.Contains(t, string(polled.Result.Result), `"content"`)
			}
			assert.Equal(t, tt.want == "failed", polled.Result.Error != nil)
			assert.Equal(t, tt.want == "failed", polled.Result.StatusMessage == failedTask)
			s.end()
			assert.Empty(t, server.received(methodToolsCall))
		})
	}
}

// The end of the approved call, as the MCP server gave it, or did not.
func TestTheEndsOfAnApprovedTask(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		answer            string
		want, detail, end string
	}{
		"a tool error":     {`"result":{"content":[],"isError":true}`, "completed", `"isError":true`, "complete"},
		"a JSON-RPC error": {`"error":{"code":-32050,"message":"no","data":{"why":1}}`, "failed", `"data":{"why":1}`, "complete"},
		"no answer":        {"", "completed", "The call may have run.", "complete"},
		"no JSON":          {`"result":{"n":NaN}`, "completed", "The call may have run.", "complete"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeContinua(t)
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
				if tt.answer == "" {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,%s}`, m.id, tt.answer)
			}, nil)
			f.waits(func(n int, w http.ResponseWriter) {
				if n == 1 {
					f.execute(w, `{"n":1}`)
					return
				}
				apiFailure(w, http.StatusServiceUnavailable, "unavailable") // the shim knows the end itself
			})
			s := startShim(t, f, server.URL)
			task := s.task(1)
			for id := 2; id < 4; id++ {
				s.sendTask(id, methodTasksGet, task)
				line := s.next()
				var polled taskAnswer
				require.NoError(t, json.Unmarshal([]byte(line), &polled))
				assert.Equal(t, tt.want, polled.Result.Status, line)
				assert.Contains(t, line, tt.detail)
			}
			s.end()
			assert.Len(t, server.received(methodToolsCall), 1)
			assert.Len(t, f.sent(tt.end), 1)
		})
	}
}

// The MCP server asks for input before it runs the approved call. That is not the result of the call,
// so the task does not end as a call that ran.
func TestAnApprovedTaskThatNeedsInput(t *testing.T) {
	t.Parallel()
	for _, recorded := range []bool{false, true} {
		t.Run(fmt.Sprint("recorded ", recorded), func(t *testing.T) {
			t.Parallel()
			const asks = `{"resultType":"input_required","inputRequests":{"ok":{"method":"elicitation/create"}}}`
			f := newFakeContinua(t)
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) { answerJSON(w, m, asks) }, nil)
			f.waits(func(_ int, w http.ResponseWriter) {
				if recorded {
					f.says(w, `"action":"replay","result":`+asks)
					return
				}
				f.execute(w, `{"n":1}`)
			})
			s := startShim(t, f, server.URL)
			polled := s.ask(2, methodTasksGet, s.task(1))
			assert.Equal(t, "completed", polled.Result.Status)
			assert.Contains(t, string(polled.Result.Result), `"isError":true`)
			assert.Contains(t, string(polled.Result.Result), "asks for input")
		})
	}
}

// Another session polled the handle and has the call, when this one gives the task up. The state is that
// of the call then: the agent does not hear that a write that ran did not run.
func TestATaskThatAnotherSessionRan(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ claim, want string }{
		"ran":       {recordedDone, "completed"},
		"runs":      {"", "working"},
		"in doubt":  {`"action":"deny","reason":"This call may have run."`, "completed"},
		"withdrawn": {"call_withdrawn", "cancelled"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.waits(func(_ int, w http.ResponseWriter) {
				switch tt.claim {
				case "":
					apiFailure(w, http.StatusConflict, "call_running")
				case "call_withdrawn":
					apiFailure(w, http.StatusConflict, tt.claim)
				default:
					f.says(w, tt.claim)
				}
			})
			s := startShim(t, f, server.URL)
			task := s.task(1)
			assert.Nil(t, s.ask(2, methodTasksCancel, task).Error)
			polled := s.ask(3, methodTasksGet, task)
			assert.Equal(t, tt.want, polled.Result.Status)
			assert.Equal(t, tt.want == "cancelled", polled.Result.StatusMessage == cancelledTask)
			assert.Empty(t, server.received(methodToolsCall))
		})
	}
}

// The agent makes the call again while the task waits: it can have lost the handle. The task ends, and
// the new call goes to continua after that, so it takes the gate over.
func TestARepeatedCallTakesOverTheTask(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.waits(func(n int, w http.ResponseWriter) {
		if n == 1 {
			apiFailure(w, http.StatusConflict, "call_withdrawn")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	waits := f.answer
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op == "withdraw" {
			time.Sleep(100 * time.Millisecond)
			assert.Len(t, f.sent("begin"), 1)
			return false
		}
		return waits(op, n, w)
	}
	s := startShim(t, f, server.URL)
	first := s.task(1)
	second := s.task(2)
	assert.NotEqual(t, first, second)
	begin := requireSent[beginRequest](t, f, "begin", 2)
	assert.Equal(t, int32(1), begin.Occurrence, "it is the same call")
	withdrawn := requireSent[contract.CallWithdrawRequest](t, f, "withdraw", 1)
	assert.Equal(t, f.run, *withdrawn.RunId)
	assert.NotEqual(t, begin.ClientCallId, withdrawn.ClientCallId)
	polled := s.ask(3, methodTasksGet, first)
	assert.Equal(t, "cancelled", polled.Result.Status)
	assert.Equal(t, repeatedTask, polled.Result.StatusMessage)
	assert.Equal(t, "working", s.ask(4, methodTasksGet, second).Result.Status)
	assert.Len(t, f.sent("claim"), 2)
}

// The policy of the run ignores the request id. So a call with a new one is the same call: it takes over
// the task, or waits for the one that runs.
func TestARepeatedCallWithAnotherRequestIDTakesOverTheTask(t *testing.T) {
	t.Parallel()
	const call = `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":1,"id":%q},"_meta":%s}}`
	f, release := newFakeContinua(t), make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		<-release
		answerJSON(w, m, doneResult)
	}, nil)
	f.waits(func(n int, w http.ResponseWriter) {
		if n == 1 {
			apiFailure(w, http.StatusConflict, "call_withdrawn")
			return
		}
		f.execute(w, `{"n":1,"id":"b"}`)
	})
	waits := f.answer
	ignoring(t, f, always(ignoredID), func(op string, n int, w http.ResponseWriter) bool {
		if op == "begin" && n == 4 {
			assert.Len(t, f.sent("complete"), 1)
			f.says(w, recordedDone)
			return true
		}
		return waits(op, n, w)
	})
	s := startShim(t, f, server.URL)
	s.send(fmt.Sprintf(call, 1, "a", taskMeta))
	first := s.nextTask().Result.TaskID
	s.send(fmt.Sprintf(call, 2, "b", taskMeta))
	second := s.nextTask().Result.TaskID
	assert.Equal(t, int32(1), requireSent[beginRequest](t, f, "begin", 3).Occurrence, "it is the same call")
	requireSent[contract.CallWithdrawRequest](t, f, "withdraw", 1)
	assert.Equal(t, "cancelled", s.ask(3, methodTasksGet, first).Result.Status)

	assert.Equal(t, "working", s.ask(4, methodTasksGet, second).Result.Status)
	s.send(fmt.Sprintf(call, 5, "c", taskMeta))
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, f.sent("begin"), 3)
	close(release)
	assert.Equal(t, doneLine(5), s.next())
	assert.Equal(t, []string{`{"n":1,"id":"b"}`}, sentArgs(t, server))
}

// The result of a task says that a person edited the arguments: the one of the poll that sent the call,
// a recorded one, and an error. A handle of the MCP server stays as it is.
func TestATaskWithEditedArguments(t *testing.T) {
	t.Parallel()
	const edits = `"args_edited":true,`
	for name, tt := range map[string]struct{ answer, want string }{
		"sent now":       {`"action":"execute","effective_args":{"n":2}`, "completed"},
		"recorded":       {recordedDone, "completed"},
		"rejected":       {`"action":"deny","reason":"No."`, "completed"},
		"JSON-RPC error": {`"action":"deny","recorded":true,"reason":"Broken (JSON-RPC error -32000)"`, "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.waits(func(n int, w http.ResponseWriter) {
				if n > 1 {
					f.says(w, edits+recordedDone)
					return
				}
				f.says(w, edits+tt.answer)
			})
			s := startShim(t, f, server.URL)
			polled := s.ask(2, methodTasksGet, s.task(1))
			require.Equal(t, tt.want, polled.Result.Status)
			if polled.Result.Error != nil {
				assert.Equal(t, argumentsEdited+" Broken", polled.Result.Error.Message)
				return
			}
			var result toolResult
			require.NoError(t, json.Unmarshal(polled.Result.Result, &result))
			assert.True(t, strings.HasPrefix(result.Content[0].Text, argumentsEdited), string(polled.Result.Result))
			if name == "sent now" {
				assert.Equal(t, []string{`{"n":2}`}, sentArgs(t, server))
			}
		})
	}
	handle := json.RawMessage(`{"resultType":"task","taskId":"x"}`)
	assert.Equal(t, handle, withNote(handle, argumentsEdited, true))
}

// The agent makes the call again while the approved one runs. It gets the recorded result, and
// nothing runs twice.
func TestARepeatedCallWhileTheTaskRuns(t *testing.T) {
	t.Parallel()
	f := newFakeContinua(t)
	release := make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		<-release
		answerJSON(w, m, doneResult)
	}, nil)
	f.waits(func(_ int, w http.ResponseWriter) { f.execute(w, `{"n":1}`) })
	waits := f.answer
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op == "begin" && n == 2 {
			assert.Len(t, f.sent("complete"), 1)
			f.says(w, recordedDone)
			return true
		}
		return waits(op, n, w)
	}
	s := startShim(t, f, server.URL)
	assert.Equal(t, "working", s.ask(2, methodTasksGet, s.task(1)).Result.Status)
	s.callForTask(3)
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, f.sent("begin"), 1)
	close(release)
	assert.Equal(t, doneLine(3), s.next())
	assert.Len(t, server.received(methodToolsCall), 1)
}

// A cancel ends the wait, and no later poll claims the approval. After the call went upstream, the
// cancel changes nothing.
func TestATaskIsCancelled(t *testing.T) {
	t.Parallel()
	for _, sent := range []bool{false, true} {
		t.Run(fmt.Sprint("sent ", sent), func(t *testing.T) {
			t.Parallel()
			f := newFakeContinua(t)
			release := make(chan struct{})
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
				<-release
				answerJSON(w, m, doneResult)
			}, nil)
			f.waits(func(_ int, w http.ResponseWriter) {
				if len(f.sent("withdraw")) > 0 {
					apiFailure(w, http.StatusConflict, "call_withdrawn")
					return
				}
				f.execute(w, `{"n":1}`)
			})
			s := startShim(t, f, server.URL)
			task := s.task(1)
			if sent {
				assert.Equal(t, "working", s.ask(2, methodTasksGet, task).Result.Status)
			}
			s.sendTask(3, methodTasksCancel, task)
			assert.JSONEq(t, `{"jsonrpc":"2.0","id":3,"result":{"resultType":"complete"}}`, s.next())
			close(release)
			if sent {
				require.Eventually(t, func() bool { return s.ask(4, methodTasksGet, task).Result.Status == "completed" }, testTimeout, time.Millisecond)
				assert.Empty(t, f.sent("withdraw"))
				return
			}
			begin := requireSent[beginRequest](t, f, "begin", 1)
			withdrawn := requireSent[contract.CallWithdrawRequest](t, f, "withdraw", 1)
			assert.Equal(t, begin.ClientCallId, withdrawn.ClientCallId)
			assert.Equal(t, f.run, *withdrawn.RunId)
			assert.Equal(t, "cancelled", s.ask(4, methodTasksGet, task).Result.Status)
			assert.Empty(t, server.received(methodToolsCall))
		})
	}
}

// An agent that cancels the call while the handle is on its way does not take it. So the call waits no
// more, and an HTTP client that left before the handle is the same case.
func TestACallThatIsCancelledAfterItsHandle(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.waits(func(_ int, w http.ResponseWriter) { f.execute(w, `{"n":1}`) })
	s := startShim(t, f, server.URL)
	task := s.task(1)
	s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	requireSent[contract.CallWithdrawRequest](t, f, "withdraw", 1)
	assert.Equal(t, "cancelled", s.ask(2, methodTasksGet, task).Result.Status)
	s.end()
	assert.Empty(t, server.received(methodToolsCall))
	assert.Empty(t, server.received(methodCancelled))
}

// A client that lives and polls no more has lost the handle. After a while the shim gives the wait up,
// so an equal call of another session finds the gate free. Each poll starts the time again, and the end
// of the agent leaves the task as it is.
func TestATaskThatNobodyPolls(t *testing.T) {
	t.Parallel()
	for _, ends := range []bool{false, true} {
		t.Run(fmt.Sprint("the agent ends ", ends), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := &fakeContinua{run: uuid.New(), detached: make(chan struct{}, 100), seqs: map[string]int64{}}
				f.waits(func(_ int, w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) })
				got, server := &answers{}, "toy"
				log := newLogger(io.Discard, "")
				defer log.close()
				s := newShim(&Config{Server: server, Continua: Continua{Endpoint: "http://continua", Transport: handlerTransport{f}}}, log, &contract.ExecutorRegisterRequest{ExecutorId: "shim", Server: &server}, "pass")
				s.agent, s.upstream = got, noUpstream{}
				s.startLink()
				defer s.linked.Wait()
				defer s.stop()
				s.fromAgent([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write","_meta":` + taskMeta + `}}`))
				time.Sleep(9 * time.Minute)
				task := resultTask(parseMessage([]byte(got.last())).result)
				require.NotEmpty(t, task)
				poll := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tasks/get","params":{"taskId":%q,"_meta":%s}}`, task, taskMeta))
				s.fromAgent(poll)
				time.Sleep(9 * time.Minute)
				assert.Contains(t, got.last(), `"working"`)
				assert.Empty(t, f.sent("withdraw"))
				if ends {
					s.detach()
				}
				time.Sleep(2 * time.Minute)
				if ends {
					assert.Empty(t, f.sent("withdraw"))
					return
				}
				require.Len(t, f.sent("withdraw"), 1)
				s.fromAgent(poll)
				synctest.Wait()
				assert.Contains(t, got.last(), idleTask)
			})
		})
	}
}

// answers is an agent that keeps what the shim answers.
type answers struct {
	agent
	mu    sync.Mutex
	lines []string
}

func (a *answers) write(line []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lines = append(a.lines, string(line))
}

func (a *answers) answer(line []byte, end func(lost bool)) {
	a.write(line)
	end(false)
}

func (a *answers) last() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lines[len(a.lines)-1]
}

// noUpstream is an MCP server that gets nothing.
type noUpstream struct{}

func (noUpstream) send(*message) (bool, error) { return false, io.ErrClosedPipe }
func (noUpstream) ended() <-chan struct{}      { return nil }
func (noUpstream) close(*ending) int           { return 0 }

// The answer to a claim is lost. The next poll gets it again and sends the call. When continua lost
// the attachment in between, the call did not run: the approval goes back.
func TestATaskWhoseClaimIsLost(t *testing.T) {
	t.Parallel()
	for _, inDoubt := range []bool{false, true} {
		t.Run(fmt.Sprint("in doubt ", inDoubt), func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.waits(func(n int, w http.ResponseWriter) {
				switch {
				case n == 1:
					panic(http.ErrAbortHandler)
				case inDoubt:
					f.says(w, `"action":"deny","reason":"`+calls.ClaimLost+`","gate":{"kind":"approval","status":"consumed"}`)
				default:
					f.execute(w, `{"n":1}`)
				}
			})
			s := startShim(t, f, server.URL)
			task := s.task(1)
			assert.Equal(t, "working", s.ask(2, methodTasksGet, task).Result.Status)
			polled := s.ask(3, methodTasksGet, task)
			assert.Equal(t, "completed", polled.Result.Status)
			if !inDoubt {
				assert.JSONEq(t, doneResult, string(polled.Result.Result))
				assert.Len(t, server.received(methodToolsCall), 1)
				return
			}
			assert.Contains(t, string(polled.Result.Result), "Paused for human approval in Continua. Nothing ran.")
			requireSent[contract.CallWithdrawRequest](t, f, "withdraw", 1)
			assert.Equal(t, polled.Result.Result, s.ask(4, methodTasksGet, task).Result.Result)
			assert.Empty(t, server.received(methodToolsCall))
		})
	}
}

// A shim that did not make the call polls its handle, sends the approved call as the gate has it, and
// can cancel the task.
func TestAnotherShimPollsATask(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.waits(func(_ int, w http.ResponseWriter) {
		f.says(w, `"action":"execute","effective_args":{"n":12345678901234567890},"gate":{"kind":"approval","status":"consumed","tool":"write"}`)
	})
	first := startShim(t, f, server.URL)
	task, cancelled := first.task(1), ""
	first.end()
	assert.Empty(t, f.sent("withdraw"), "the task lives on")
	assert.Empty(t, server.received(methodToolsCall))

	next := startShim(t, f, server.URL)
	polled := next.ask(1, methodTasksGet, task)
	assert.Equal(t, "completed", polled.Result.Status)
	assert.JSONEq(t, doneResult, string(polled.Result.Result))
	sent := server.received(methodToolsCall)
	require.Len(t, sent, 1)
	assert.JSONEq(t, `{"name":"write","arguments":{"n":12345678901234567890},"_meta":`+taskMeta+`}`, string(sent[0].params))
	assert.Contains(t, string(sent[0].params), "12345678901234567890")

	cancelled = next.task(2)
	next.end()
	last := startShim(t, f, server.URL)
	assert.Nil(t, last.ask(1, methodTasksCancel, cancelled).Error)
	requireSent[contract.CallWithdrawRequest](t, f, "withdraw", 1)
}

// The errors of the extension. No handle of continua goes upstream, in no message.
func TestARequestAboutATaskThatIsRefused(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.waits(func(_ int, w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) })
	s := startShim(t, f, server.URL)
	task := s.task(1)
	for _, method := range []string{methodTasksGet, methodTasksUpdate, methodTasksCancel} {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":%q,"params":{"taskId":%q}}`, method, task))
		assert.JSONEq(t, `{"jsonrpc":"2.0","id":2,"error":{"code":-32021,"message":"Missing required client capability",
			"data":{"requiredCapabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}}}}}}`, s.next())
		assert.Equal(t, codeInvalidParams, s.ask(3, method, taskPrefix+"nonsense").Error.Code)
	}
	assert.Equal(t, codeMethodNotFound, s.ask(4, "tasks/result", task).Error.Code)
	assert.Nil(t, s.ask(5, methodTasksUpdate, task).Error)
	s.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"tasks/get","params":{"taskId":%q}}`, task))
	s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":6,"method":"subscriptions/listen","params":{"notifications":{"taskIds":[%q,"theirs"],"toolsListChanged":true}}}`, task))
	s.next()
	s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"method":"subscriptions/listen","params":{"notifications":{"taskIds":[%q]}}}`, task))
	s.next()
	s.end()
	listens := server.received(methodListen)
	require.Len(t, listens, 2)
	assert.JSONEq(t, `{"notifications":{"taskIds":["theirs"],"toolsListChanged":true}}`, string(listens[0].params))
	assert.JSONEq(t, `{"notifications":{}}`, string(listens[1].params))
	for _, got := range server.got {
		assert.NotContains(t, string(got.line), taskPrefix)
	}
}

// The tasks of the MCP server are its own: their messages pass as they came, also when it is behind
// another continua, whose handles look the same.
func TestTheTasksOfTheMCPServerPass(t *testing.T) {
	t.Parallel()
	for _, theirs := range []string{"786512e2", taskPrefix + "of-another-continua"} {
		t.Run(theirs, func(t *testing.T) {
			t.Parallel()
			created := `{"resultType":"task", "taskId":"` + theirs + `","status":"working","ttlMs":null}`
			f := newFakeContinua(t)
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) { answerJSON(w, m, created) }, nil)
			s := startShim(t, f, server.URL)
			s.callForTask(1)
			assert.Equal(t, `{"jsonrpc":"2.0","id":1,"result":`+created+`}`, s.next())
			for _, method := range []string{methodTasksGet, methodTasksUpdate, methodTasksCancel} {
				line := fmt.Sprintf(`{ "jsonrpc":"2.0","id":2,"method":%q,"params":{"taskId":%q,"_meta":%s}}`, method, theirs, taskMeta)
				s.send(line)
				assert.Equal(t, `{"jsonrpc":"2.0","id":2,"result":`+created+`}`, s.next())
				sent := server.received(method)
				require.Len(t, sent, 1)
				assert.Equal(t, line, strings.TrimSpace(string(sent[0].line)))
				assert.Equal(t, theirs, sent[0].header.Get("Mcp-Name"))
			}
			assert.Empty(t, f.sent("claim"))
		})
	}
}

// The MCP server answers the approved call with a task of its own. The agent goes on with the handle
// that it has, and the MCP server gets the one that it gave.
func TestAnApprovedCallThatIsATaskOfTheMCPServer(t *testing.T) {
	t.Parallel()
	f := newFakeContinua(t)
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		result := `{"resultType":"task","taskId":"theirs","status":"working"}`
		if m.method == methodTasksGet {
			result = `{"resultType":"complete","taskId":"theirs","status":"completed","result":` + doneResult + `}`
		}
		answerJSON(w, m, result)
	}, nil)
	f.waits(func(_ int, w http.ResponseWriter) { f.execute(w, `{"n":1}`) })
	s := startShim(t, f, server.URL)
	task := s.task(1)
	polled := s.ask(2, methodTasksGet, task)
	assert.Equal(t, task, polled.Result.TaskID)
	assert.JSONEq(t, doneResult, string(polled.Result.Result))
	s.ask(3, methodTasksUpdate, task)
	s.ask(4, methodTasksCancel, task)
	for _, method := range []string{methodTasksGet, methodTasksUpdate, methodTasksCancel} {
		sent := server.received(method)
		require.Len(t, sent, 1)
		assert.Equal(t, `"theirs"`, string(sent[0].fields()["taskId"]))
		assert.Equal(t, "theirs", sent[0].header.Get("Mcp-Name"))
	}
	assert.Len(t, server.received(methodToolsCall), 1)
}

// The agent learns from server/discover that calls can be tasks. The rest of the answer stays.
func TestDiscoverHasTheExtension(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ result, want string }{
		"none":     {`{"capabilities":{"tools":{}},"n":12345678901234567890}`, `{"capabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}},"tools":{}},"n":12345678901234567890}`},
		"others":   {`{"capabilities":{"extensions":{"x":{"y":1}}}}`, `{"capabilities":{"extensions":{"io.modelcontextprotocol/tasks":{},"x":{"y":1}}}}`},
		"its own":  {`{"capabilities": {"extensions":{"io.modelcontextprotocol/tasks":{"z":1}}}}`, `{"capabilities":{"extensions":{"io.modelcontextprotocol/tasks":{"z":1}}}}`},
		"no field": {`{}`, `{"capabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) { answerJSON(w, m, tt.result) }, nil)
			s := startShim(t, newFakeContinua(t), server.URL)
			s.send(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":` + taskMeta + `}}`)
			m := parseMessage([]byte(s.next()))
			assert.JSONEq(t, tt.want, string(m.result))
			assert.Equal(t, strings.Contains(tt.want, "12345678901234567890"), strings.Contains(string(m.result), "12345678901234567890"))
			s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
			assert.Equal(t, `{"jsonrpc":"2.0","id":1,"result":`+tt.result+`}`, s.next(), "only server/discover changes")
		})
	}
}

func TestTaskIDs(t *testing.T) {
	t.Parallel()
	st := &step{run: uuid.New(), seq: 1<<40 + 1}
	call, created := uuid.New(), time.UnixMilli(1790000000123)
	parsed := parseTaskID(taskID(st, call, created))
	require.NotNil(t, parsed)
	assert.Equal(t, st, parsed.step)
	assert.Equal(t, call.String(), parsed.clientCallID)
	assert.True(t, created.Equal(parsed.created))
	assert.NotEqual(t, taskID(st, call, created), taskID(st, uuid.New(), created))
	for _, id := range []string{"", taskPrefix, taskPrefix + "AAAA", taskID(&step{}, call, created), taskID(st, call, time.UnixMilli(-1<<62))} {
		assert.Nil(t, parseTaskID(id), id)
	}
}
