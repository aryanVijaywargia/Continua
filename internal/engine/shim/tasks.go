package shim

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
	"github.com/aryanvijaywargia/continua/internal/engine/calls"
)

// The MCP Tasks extension for a call that waits for a decision (#598, SEP-2663). An agent that takes
// tasks gets a handle at once in place of the hold (awaitGate), and asks for the result with
// tasks/get. Each other call is as before, and so is each call of an agent that does not say in the
// request that it takes tasks. The experimental tasks of 2025-11-25 are another protocol, and stay
// between the agent and the MCP server.
//
// The write runs at most once. An approval runs nothing by itself: the poll that finds it claims it,
// which uses it up in one transaction at continua, and only the shim of that poll sends the call. A
// poll after that finds the call that runs, or its result. An agent that never polls runs nothing,
// and its gate stays for the next equal call, as after a hold that ended.
//
// The handle names the step and the client_call_id of the call, so the journal is the state of the
// task: a poll finds it after a restart of continua, and in another shim. Continua answers for a task
// only in the project of its run, and to a shim in front of the same MCP server. The client_call_id
// is random, so nobody can guess a handle.
//
// The tasks of the MCP server pass as they came. The shim never sends a handle of its own upstream.

const (
	methodTasks       = "tasks/"
	methodTasksGet    = methodTasks + "get"
	methodTasksUpdate = methodTasks + "update"
	methodTasksCancel = methodTasks + "cancel"
	methodDiscover    = "server/discover"

	tasksExtension = "io.modelcontextprotocol/tasks"
	// codeMissingCapability is the JSON-RPC error of a request that needs a capability which the
	// client did not declare (2026-07-28).
	codeMissingCapability = -32021

	taskPrefix = "continua-task-"
	// taskPollEvery is the time between two polls that the shim asks for.
	taskPollEvery = 2 * time.Second
	// taskAnswerWait is how long a poll waits for the end of the call, so that the poll that
	// starts a fast call has its result.
	taskAnswerWait = time.Second
	// taskIdle is how long a task of a live session waits without a poll. Then its handle is lost,
	// and an equal call of another session has to find the gate free. An HTTP session of the front
	// ends after the same time.
	taskIdle = 10 * time.Minute
)

// tasks has what the shim knows of tasks. A task that it does not know is in its handle.
type tasks struct {
	mu sync.Mutex
	// open has the tasks by the call that they name, and not by the text of the handle: two texts can
	// name one call, for example one with a line break, and each task sends its call once.
	open map[taskKey]*task
	// waiting has the tasks of this session that wait for a decision, by their call.
	waiting map[callInRun]*task
	// polls are the requests of the agent that the shim answers, by idKey: the MCP server does not
	// know them.
	polls map[string]bool
	// discovers are the server/discover requests that went upstream, by idKey.
	discovers map[string]bool
	// foreign are the handles of the MCP server that look like those of the shim: it is behind
	// another continua.
	foreign map[string]bool
	// renamed are the requests that went upstream for a task of the MCP server that is the result of
	// a call which was a task, by idKey, with the handle that the agent knows.
	renamed map[string]string
}

func newTasks() *tasks {
	return &tasks{
		open: map[taskKey]*task{}, waiting: map[callInRun]*task{}, polls: map[string]bool{},
		discovers: map[string]bool{}, foreign: map[string]bool{}, renamed: map[string]string{},
	}
}

// taskKey names the call of a task.
type taskKey struct {
	step
	clientCallID string
}

// task is one call that waits as a task.
type task struct {
	id           string
	step         *step
	clientCallID string
	created      time.Time
	// origin is the call of the agent, or nil for a task that another shim made. gate is the one
	// that it waits on.
	origin *call
	gate   *contract.Gate
	// idle gives the task up after taskIdle without a poll. It is nil for a task without an origin.
	idle *time.Timer

	// mu is held during a claim, so two polls make one call. It comes before the mu of the shim.
	mu sync.Mutex
	// call is the call that goes upstream for the task, once this shim claimed the approval.
	call *call
	// over is how the task ended, when continua does not know it. For a task that this session gave up
	// (giveUp), recorded is closed at the end of the cancel at continua, and withdrawn is true once
	// continua took it.
	over      *taskState
	recorded  <-chan struct{}
	withdrawn atomic.Bool
	// upstream is the task of the MCP server that is the result of the call, or "".
	upstream string
}

func (t *task) callKey() taskKey { return taskKey{*t.step, t.clientCallID} }

// taskState is what a poll tells the agent.
type taskState struct {
	status, message string
	updated         time.Time
	result, err     json.RawMessage
	// outcome is true when continua gave the outcome to this poll, and waits for the word that the agent
	// has it. claimLost is true when continua has the outcome, and maybe gave it.
	outcome, claimLost bool
}

// taskID returns the handle of a call: its run, its client_call_id, its step, and when it was made.
func taskID(st *step, clientCallID uuid.UUID, created time.Time) string {
	raw := append(append(make([]byte, 0, 48), st.run[:]...), clientCallID[:]...)
	raw = binary.BigEndian.AppendUint64(raw, uint64(st.seq))
	raw = binary.BigEndian.AppendUint64(raw, uint64(created.UnixMilli()))
	return taskPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

// parseTaskID returns the task of a handle, or nil when the text is none.
func parseTaskID(id string) *task {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, taskPrefix))
	if err != nil || len(raw) != 48 {
		return nil
	}
	t := &task{
		id: id, step: &step{run: uuid.UUID(raw[:16]), seq: int64(binary.BigEndian.Uint64(raw[32:]))},
		clientCallID: uuid.UUID(raw[16:32]).String(), created: time.UnixMilli(int64(binary.BigEndian.Uint64(raw[40:]))),
	}
	if t.step.seq <= 0 || t.created.Year() > 9999 || t.created.Year() < 1970 {
		return nil
	}
	return t
}

// takesTasks reports whether the request says that its client takes a task as the answer. Only the
// request counts, and only from 2026-07-28 on: SEP-2663 defines the extension for no earlier version.
func (m *requestMeta) takesTasks() bool {
	var capabilities struct {
		Extensions map[string]json.RawMessage `json:"extensions"`
	}
	_ = json.Unmarshal(m.Capabilities, &capabilities)
	return m.ProtocolVersion >= sessionlessVersion && capabilities.Extensions[tasksExtension] != nil
}

// makeTask answers a call that waits for a decision with a handle, and returns false when the call
// has to be held (awaitGate). Continua has the step already, so a poll finds it at once. A call whose
// decision is there runs now.
//
// The call is over then for the session: a later equal call does not wait for it (takeOver). An
// agent that cancels the call instead, or whose HTTP client left before the handle, has no task, and
// the call does not wait any more.
func (s *shim) makeTask(c *call, wait *beginAnswer) bool {
	id, err := uuid.Parse(c.request.ClientCallId)
	if err != nil || !c.meta.takesTasks() || wait.Gate.Status != contract.GateStatusPending {
		return false
	}
	t := &task{
		step: &step{run: wait.RunId, seq: wait.Seq}, clientCallID: c.request.ClientCallId,
		created: time.UnixMilli(time.Now().UnixMilli()), origin: c, gate: wait.Gate,
	}
	t.id = taskID(t.step, id, t.created)
	s.tasks.mu.Lock()
	s.tasks.open[t.callKey()], s.tasks.waiting[callInRun{c.named, c.key}] = t, t
	s.tasks.mu.Unlock()
	t.idle = time.AfterFunc(taskIdle, func() { s.lostTask(t, idleTask) })
	lost := func(context.Context) error {
		s.lostTask(t, cancelledTask)
		return nil
	}
	if !c.deliver(s.attached, lost) {
		t.idle.Stop()
		s.tasks.forget(t)
		return false
	}
	s.free(c)
	fields := t.fields(&taskState{status: "working", message: waitsForDecision, updated: t.created})
	fields["resultType"] = "task"
	s.agent.answer(encodeLine(&response{JSONRPC: "2.0", ID: c.id, Result: fields}), func(gone bool) {
		if gone {
			s.lostTask(t, cancelledTask)
		}
	})
	s.drop(c)
	return true
}

// lostTask gives up a task whose handle nobody has. After the end of the agent the gate is free
// already, and another shim can still poll.
func (s *shim) lostTask(t *task, why string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.call == nil && t.over == nil && s.attached.Err() == nil {
		s.giveUp(t, cancelled(why))
	}
}

const (
	waitsForDecision = "Waiting for a decision in Continua."
	runsNow          = "The call was approved, and runs."
	cancelledTask    = "The call did not run: the task was cancelled. A decision in Continua is for the next equal call."
	idleTask         = "The call did not run: nobody asked for the task for 10 minutes. Make the same call again: a decision in Continua is for it."
	repeatedTask     = "The call did not run: an equal call came later, and took over the decision that this one waited for."
	failedTask       = "The MCP server answered the call with an error."
	unknownTask      = "Continua does not know this task."
)

func cancelled(message string) *taskState {
	return &taskState{status: "cancelled", message: message, updated: time.Now()}
}

// refused is the state of a call that did not run, with the text that the model reads.
func refused(text string) *taskState {
	result, _ := json.Marshal(newToolError(sessionlessVersion, text)) // strings
	return &taskState{status: "completed", updated: time.Now(), result: result}
}

// fields are those of the Task of the extension.
func (t *task) fields(state *taskState) map[string]any {
	fields := map[string]any{
		"resultType": "complete", "taskId": t.id, "status": state.status,
		"createdAt": t.created.UTC().Format(time.RFC3339Nano), "lastUpdatedAt": state.updated.UTC().Format(time.RFC3339Nano),
		"ttlMs": nil, "pollIntervalMs": taskPollEvery.Milliseconds(),
	}
	if state.message != "" {
		fields["statusMessage"] = state.message
	}
	if state.result != nil {
		fields["result"] = state.result
	}
	if state.err != nil {
		fields["error"], fields["statusMessage"] = state.err, failedTask
	}
	return fields
}

// forget removes a task that nobody has.
func (ts *tasks) forget(t *task) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	delete(ts.open, t.callKey())
	ts.waitsNoMore(t)
}

// waitsNoMore removes the task from those that wait. The caller holds mu.
func (ts *tasks) waitsNoMore(t *task) {
	if t.origin == nil {
		return
	}
	if equal := (callInRun{t.origin.named, t.origin.key}); ts.waiting[equal] == t {
		delete(ts.waiting, equal)
	}
}

// own reports whether the handle is one of continua, and none of the MCP server.
func (ts *tasks) own(id string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return strings.HasPrefix(id, taskPrefix) && !ts.foreign[id]
}

// get returns the task of a handle, or nil when the text is none.
func (ts *tasks) get(id string) *task {
	t := parseTaskID(id)
	if t == nil {
		return nil
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if known := ts.open[t.callKey()]; known != nil {
		return known
	}
	ts.open[t.callKey()] = t
	return t
}

// giveUp ends the wait of a task that this session made, and tells continua so in the background. The
// gate stays for the next equal call, and one of this session waits for the record. The caller holds
// the mu of the task.
func (s *shim) giveUp(t *task, over *taskState) (recorded <-chan struct{}) {
	t.over = over
	t.idle.Stop()
	s.tasks.mu.Lock()
	s.tasks.waitsNoMore(t)
	s.tasks.mu.Unlock()
	t.recorded = s.endWait(t.origin, t.step, t.gate, func(ctx context.Context) error {
		err := s.client.cancelTask(ctx, t.step, s.executorID, t.clientCallID)
		if err == nil {
			t.withdrawn.Store(true)
		}
		return err
	})
	return t.recorded
}

// overState returns the state of a task that ended here. Another session can have claimed the call
// before this one gave it up: then the cancel changed nothing at continua, and the state is that of the
// call, so the agent does not hear that a write that ran did not run. After the cancel no claim gets the
// call. The caller holds the mu of the task.
func (s *shim) overState(t *task) (*taskState, *rpcError) {
	if t.recorded == nil {
		return t.over, nil
	}
	s.awaitRecord(t.recorded)
	if !t.withdrawn.Load() {
		return t.over, nil
	}
	answer, err := s.claimTask(t)
	var answered *apiError
	switch {
	case errors.As(err, &answered) && answered.code == "call_running":
	case err != nil || answer == nil || answer.Action == contract.CallActionExecute || neverRuns(answer):
		return t.over, nil
	}
	return s.decidedTask(t, answer, err)
}

// neverRuns reports whether the call of the answer was given up or taken over before it ran.
func neverRuns(answer *beginAnswer) bool {
	return answer.Action == contract.CallActionDeny && (*answer.Reason == calls.GaveUp || *answer.Reason == calls.TakenOver)
}

// takeOver ends the task of an equal call that waits for a decision: the agent makes the call again,
// so it does not have the handle any more, or does not use it. The call then takes the gate over, and
// there is one gate for both. It returns the call of the task when that one is on its way upstream.
//
// The task is equal by the arguments that count in its run, as in equalTo.
func (s *shim) takeOver(c *call) (first *call) {
	var t *task
	s.tasks.mu.Lock()
	for _, key := range c.keys {
		if t = s.tasks.waiting[callInRun{c.named, key}]; t != nil {
			break
		}
	}
	s.tasks.mu.Unlock()
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.call != nil:
		s.mu.Lock()
		defer s.mu.Unlock()
		if t.call.freed {
			return nil // it has its end, and continua gives it to c
		}
		s.unplace(c)
		s.unanswered[callInRun{t.call.named, t.call.key}] = t.call
		return t.call
	case t.over == nil:
		s.giveUp(t, cancelled(repeatedTask))
	}
	return nil
}

// forTask handles a request of the agent about a task of the shim, and returns false for any other
// message.
func (s *shim) forTask(m *message) bool {
	if !strings.HasPrefix(m.method, methodTasks) {
		return false
	}
	var id string
	_ = json.Unmarshal(m.fields()["taskId"], &id)
	if !s.tasks.own(id) {
		return false
	}
	if m.id == nil {
		return true // it asks for nothing
	}
	meta, method := m.meta(), m.method
	switch {
	case method != methodTasksGet && method != methodTasksUpdate && method != methodTasksCancel:
		s.agent.write(errorLine(m.id, codeMethodNotFound, "A task of Continua has no "+method+"."))
		return true
	case !meta.takesTasks():
		s.agent.write(missingTasks(m.id))
		return true
	}
	t := s.tasks.get(id)
	if t == nil {
		s.agent.write(errorLine(m.id, codeInvalidParams, unknownTask))
		return true
	}
	key, request := idKey(m.id), *m
	s.tasks.mu.Lock()
	s.tasks.polls[key] = true
	s.tasks.mu.Unlock()
	s.answers.add()
	go func() {
		defer s.answers.done()
		forward := ""
		switch method {
		case methodTasksGet:
			forward = s.pollTask(&request, &meta, t)
		case methodTasksCancel:
			forward = s.cancelTask(&request, t)
		default:
			if forward = t.upstreamTask(); forward == "" {
				s.agent.write(acknowledged(request.id)) // continua asked for no input
			}
		}
		s.tasks.mu.Lock()
		delete(s.tasks.polls, key)
		s.tasks.mu.Unlock()
		if forward != "" {
			s.forwardTask(&request, t.id, forward)
		}
	}()
	return true
}

func acknowledged(id json.RawMessage) []byte {
	return resultLine(id, json.RawMessage(`{"resultType":"complete"}`))
}

// missingTasks answers a request about a task of a client that did not say that it takes tasks.
func missingTasks(id json.RawMessage) []byte {
	return encodeLine(&response{JSONRPC: "2.0", ID: id, Error: &rpcError{
		Code: codeMissingCapability, Message: "Missing required client capability",
		Data: json.RawMessage(`{"requiredCapabilities":{"extensions":{"` + tasksExtension + `":{}}}}`),
	}})
}

// lacksTasks reports whether a request is about a task of a shim, and its client did not say that it
// takes tasks. Over HTTP the answer to it has the status 400.
func lacksTasks(m *message, meta *requestMeta) bool {
	var id string
	_ = json.Unmarshal(m.fields()["taskId"], &id)
	return m.isRequest() && strings.HasPrefix(m.method, methodTasks) && strings.HasPrefix(id, taskPrefix) && !meta.takesTasks()
}

// pollTask answers a tasks/get. It returns the task of the MCP server that has to answer instead.
func (s *shim) pollTask(m *message, meta *requestMeta, t *task) (forward string) {
	state, err := s.stateOf(t, meta)
	if err != nil {
		s.agent.write(errorLine(m.id, err.Code, err.Message))
		return ""
	}
	if forward = t.upstreamTask(); forward != "" {
		s.tellPolled(t, state) // the MCP server has the result
		return forward
	}
	s.agent.answer(encodeLine(&response{JSONRPC: "2.0", ID: m.id, Result: t.fields(state)}), func(lost bool) {
		if !lost {
			s.tellPolled(t, state)
		} else if state.outcome {
			// The next poll gets it again, and an equal call of any session.
			s.recordEnd(t.key(), "that the agent did not get a result of "+s.cfg.Server, func(ctx context.Context) error {
				return s.client.giveBack(ctx, t.step, t.clientCallID)
			})
		}
	})
	return ""
}

// tellPolled tells continua in the background that the agent has the outcome of a poll. Until then an
// equal write of another session of the agent waits, and gets it when this session ends without a
// word (#907).
func (s *shim) tellPolled(t *task, state *taskState) {
	if !state.outcome && !state.claimLost {
		return
	}
	s.inBackground("that the agent got a result of "+s.cfg.Server, func(ctx context.Context) error {
		return s.client.delivered(ctx, t.step, t.clientCallID)
	})
}

// key is the call key of the task, or an empty one when this shim does not know the call.
func (t *task) key() callKey {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.origin != nil:
		return t.origin.key
	case t.call != nil:
		return t.call.key
	}
	return callKey{}
}

func (t *task) upstreamTask() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.upstream
}

// stateOf returns the state of the task. It claims the decision when there is one, and sends the call
// upstream after an approval.
//
// Only this shim knows whether it sent the call that it claimed. So it claims nothing for a task whose
// call it sent, until continua has the end of that call.
func (s *shim) stateOf(t *task, meta *requestMeta) (*taskState, *rpcError) {
	t.mu.Lock()
	if t.over != nil {
		defer t.mu.Unlock()
		return s.overState(t)
	}
	if t.call == nil {
		if t.idle != nil {
			t.idle.Reset(taskIdle)
		}
		answer, err := s.claimTask(t)
		if answer == nil || answer.Action != contract.CallActionExecute {
			defer t.mu.Unlock()
			return s.decidedTask(t, answer, err)
		}
		s.runTask(t, answer, meta)
	}
	c := t.call
	t.mu.Unlock()
	late := time.NewTimer(taskAnswerWait)
	defer late.Stop()
	select {
	case <-c.ended:
	case <-late.C:
		return &taskState{status: "working", message: runsNow, updated: c.arrived}, nil
	}
	return s.endedTask(t, c), nil
}

// claimTask asks continua once for the call of the task. Without an answer and an error, the task still
// waits. The caller holds the mu of the task.
func (s *shim) claimTask(t *task) (*beginAnswer, error) {
	// The end of the agent does not end the request: a call that it claims then is abandoned (send).
	ctx, cancel := context.WithTimeout(s.ctx, s.beginWait)
	defer cancel()
	if err := s.link.ready(ctx); err != nil {
		return nil, err
	}
	return s.client.claimTask(ctx, t.step, s.executorID, t.clientCallID, s.passID)
}

// decidedTask returns the state of a task whose call this shim does not send. The caller holds the mu
// of the task.
func (s *shim) decidedTask(t *task, answer *beginAnswer, err error) (*taskState, *rpcError) {
	var answered *apiError
	switch {
	case err == nil:
	case errors.As(err, &answered) && answered.code == "call_running":
		return &taskState{status: "working", message: runsNow, updated: t.created}, nil
	case errors.As(err, &answered) && answered.code == "call_withdrawn":
		return cancelled(cancelledTask), nil
	case errors.As(err, &answered) && answered.code == "run_ended":
		return refused("This call did not run, because " + s.client.cause(err) + "."), nil
	case errors.As(err, &answered) && (answered.status == http.StatusNotFound || answered.code == "call_not_held"):
		s.tasks.forget(t)
		return nil, &rpcError{Code: codeInvalidParams, Message: unknownTask}
	case retryable(err) && t.origin != nil:
		// Continua restarts. The agent asks again.
		return &taskState{status: "working", message: waitsForDecision, updated: t.created}, nil
	default:
		return nil, &rpcError{Code: codeInternalError, Message: "Continua cannot tell the state of this task now, because " +
			s.client.cause(err) + ". Ask again."}
	}
	if answer == nil {
		return &taskState{status: "working", message: waitsForDecision, updated: t.created}, nil
	}
	s.tasks.mu.Lock()
	s.tasks.waitsNoMore(t)
	s.tasks.mu.Unlock()
	if answer.Reason != nil && *answer.Reason == calls.ClaimLost {
		// This shim claimed the approval, did not get the answer, and was away since. So nothing ran,
		// and the approval goes back to the gate.
		text := pausedReason(answer.Gate)
		if t.origin != nil {
			s.giveUp(t, refused(text))
			return t.over, nil
		}
		t.over = refused(text)
		s.inBackground("that a task of "+s.cfg.Server+" did not run", func(ctx context.Context) error {
			return s.client.cancelTask(ctx, t.step, s.executorID, t.clientCallID)
		})
		return t.over, nil
	}
	state := recordedState(answer)
	t.upstream = resultTask(state.result)
	return state, nil
}

// recordedState is the state of a task whose outcome is in the answer of continua. It says that a
// person edited the arguments of the call, as the answer to a call does (replay).
func recordedState(answer *beginAnswer) *taskState {
	var state *taskState
	edits := func(sep string) string {
		if answer.edited() {
			return argumentsEdited + sep
		}
		return ""
	}
	switch {
	case neverRuns(answer):
		state = cancelled("The call did not run. " + *answer.Reason)
	case answer.Action == contract.CallActionDeny:
		state = refused(edits("\n") + denyReason(answer))
		if e := recordedError(answer, edits(" ")); e != nil {
			state = &taskState{status: "failed", updated: state.updated, err: e}
		}
	case answer.Truncated != nil && *answer.Truncated:
		state = refused(edits("\n") + "This call ran. Its result was over 8 MiB, so Continua kept only the start of it. Do not call the tool again for it.")
	case needsInput(answer.Result):
		state = refused(asksForInput)
	default:
		state = &taskState{status: "completed", updated: time.Now(), result: answer.Result}
		if answer.Reason != nil {
			state.result = withNote(state.result, "Continua: "+*answer.Reason, false)
		}
		if answer.edited() {
			state.result = withNote(state.result, argumentsEdited, true)
		}
	}
	state.outcome = answer.givesOutcome()
	if answer.EndedAt != nil {
		state.updated = *answer.EndedAt
	}
	return state
}

// rpcErrorText is what errorText makes of a JSON-RPC error of the MCP server.
var rpcErrorText = regexp.MustCompile(`(?s)^(.*) \(JSON-RPC error (-?\d+)\)$`)

// recordedError returns the JSON-RPC error that the MCP server answered the call with, or nil. Its
// message begins with note.
func recordedError(answer *beginAnswer, note string) json.RawMessage {
	parts := rpcErrorText.FindStringSubmatch(*answer.Reason)
	if parts == nil || !answer.givesOutcome() {
		return nil
	}
	code, err := strconv.Atoi(parts[2])
	if err != nil {
		return nil
	}
	encoded, _ := json.Marshal(&rpcError{Code: code, Message: note + parts[1]}) // a number and a string
	return encoded
}

// runTask sends the approved call of a task upstream, as a request of the shim. Its end counts as one
// that the agent did not get: a poll takes it from continua, or an equal call does. The caller holds
// the mu of the task.
func (s *shim) runTask(t *task, answer *beginAnswer, meta *requestMeta) {
	c := &call{
		task: true, turned: true, edited: answer.edited(), arrived: time.Now(), settled: make(chan struct{}), ended: make(chan struct{}), meta: *meta,
	}
	params := map[string]json.RawMessage{}
	if t.origin != nil {
		c.key, c.keys, c.named = t.origin.key, t.origin.keys, t.origin.named
		c.begun, c.meta, c.request = t.origin.begun, t.origin.meta, t.origin.request
		params = t.origin.fields()
	} else {
		c.request = contract.CallBeginRequest{
			ClientCallId: t.clientCallID, Tool: answer.Gate.Tool, Server: &s.cfg.Server, Args: answer.EffectiveArgs,
		}
		params["name"], _ = json.Marshal(answer.Gate.Tool) // a string
		_ = s.keyCall(c)                                   // continua has the arguments, so they have a key
		c.key = s.passes.probableKey(c)
	}
	if answer.EffectiveArgs != nil {
		params["arguments"] = answer.EffectiveArgs
	}
	params["_meta"] = withoutProgress(params["_meta"], meta)
	c.message = parseMessage(encodeFields(map[string]json.RawMessage{
		"jsonrpc": json.RawMessage(`"2.0"`), "id": json.RawMessage(`"continua-task-call-` + uuid.NewString() + `"`),
		"method": json.RawMessage(`"` + methodToolsCall + `"`), "params": bytes.TrimSpace(encodeFields(params)),
	}))
	c.waiting, c.stop = context.WithCancel(s.ctx)
	defer c.stop()
	s.answers.add()
	s.mu.Lock()
	s.inFlight[idKey(c.id)] = c
	if equal := (callInRun{c.named, c.key}); s.unanswered[equal] == nil {
		s.unanswered[equal] = c
	}
	s.mu.Unlock()
	t.call = c
	s.send(c, t.step)
}

// withoutProgress returns the _meta of a call that runs for a task: a task has no progress
// notifications. The call of another shim gets the one of the poll.
func withoutProgress(raw json.RawMessage, poll *requestMeta) json.RawMessage {
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &fields) != nil || len(fields) == 0 {
		fields = map[string]json.RawMessage{"io.modelcontextprotocol/clientCapabilities": poll.Capabilities}
		fields["io.modelcontextprotocol/protocolVersion"], _ = json.Marshal(poll.ProtocolVersion) // a string
		if poll.ClientInfo != nil {
			fields["io.modelcontextprotocol/clientInfo"], _ = json.Marshal(poll.ClientInfo) // strings
		}
	}
	delete(fields, "progressToken")
	return bytes.TrimSpace(encodeFields(fields))
}

// endedTask returns the state of a task whose call this shim sent: what the MCP server answered. When
// continua has that outcome, this poll claims it and then says that the agent got it. Without this, the
// next equal call gets the outcome again and does not run.
func (s *shim) endedTask(t *task, c *call) *taskState {
	line, source := c.taskAnswer()
	m := parseMessage(line)
	state := &taskState{status: "completed", updated: time.Now(), result: m.result}
	switch {
	case needsInput(m.result):
		state = refused(asksForInput)
	case m.result == nil:
		state.status, state.err = "failed", m.rpcError
		if m.rpcError == nil {
			state = refused("The MCP server answered, and the answer is not valid JSON-RPC. The call may have run. " + calls.AskTheUser)
		}
	}
	if source == fromShim {
		return state // it did not go upstream
	}
	select {
	case <-c.settled:
	case <-time.After(taskAnswerWait):
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.upstream = resultTask(state.result)
	if c.isRecorded() {
		answer, err := s.claimTask(t)
		state.claimLost = err != nil
		if err == nil && answer != nil {
			state.outcome = answer.givesOutcome()
			if answer.EndedAt != nil {
				state.updated = *answer.EndedAt
			}
		}
	}
	return state
}

// cancelTask answers a tasks/cancel. It ends the wait for a decision. A call that is on its way
// upstream goes on, and the task ends with its result: a write that may have run is not cancelled. It
// returns the task of the MCP server that the request is for instead.
func (s *shim) cancelTask(m *message, t *task) (forward string) {
	t.mu.Lock()
	switch {
	case t.upstream != "":
		defer t.mu.Unlock()
		return t.upstream
	case t.call != nil || t.over != nil:
		t.mu.Unlock()
	case t.origin != nil:
		recorded := s.giveUp(t, cancelled(cancelledTask))
		t.mu.Unlock()
		s.awaitRecord(recorded)
	default:
		err := s.cancelOther(t)
		t.mu.Unlock()
		if err != nil {
			s.agent.write(errorLine(m.id, err.Code, err.Message))
			return ""
		}
	}
	s.agent.write(acknowledged(m.id))
	return ""
}

// cancelOther ends the wait of a task that another shim made. The caller holds the mu of the task.
func (s *shim) cancelOther(t *task) *rpcError {
	ctx, cancel := context.WithTimeout(s.attached, s.beginWait)
	defer cancel()
	err := s.link.ready(ctx)
	if err == nil {
		err = s.client.cancelTask(ctx, t.step, s.executorID, t.clientCallID)
	}
	if err == nil {
		return nil
	}
	_, failed := s.decidedTask(t, nil, err)
	return failed
}

// awaitRecord waits until continua has a record, for answerWait at most.
func (s *shim) awaitRecord(recorded <-chan struct{}) {
	late := time.NewTimer(answerWait)
	defer late.Stop()
	select {
	case <-recorded:
	case <-late.C:
	case <-s.attached.Done():
	}
}

// asksForInput is for a call whose MCP server answered with a question for the user (input_required of
// 2026-07-28). That is not the end of the call, and a task that is completed with it looks like a call
// that ran.
const asksForInput = "The MCP server asks for input before it goes on with this call, and Continua cannot pass that on in a task. " +
	"So the call did not finish. " + calls.AskTheUser

func needsInput(result json.RawMessage) bool {
	var kind struct {
		ResultType string `json:"resultType"`
	}
	_ = json.Unmarshal(result, &kind)
	return kind.ResultType == "input_required"
}

// resultTask returns the task that an MCP server answered a call with, or "".
func resultTask(result json.RawMessage) string {
	var task struct {
		ResultType string `json:"resultType"`
		TaskID     string `json:"taskId"`
	}
	_ = json.Unmarshal(result, &task)
	if task.ResultType != "task" {
		return ""
	}
	return task.TaskID
}

// forwardTask sends a request about a task of the shim to the MCP server, which answered the approved
// call with a task of its own: from then on both are the same. The agent knows only the first handle.
func (s *shim) forwardTask(m *message, id, upstream string) {
	params := m.fields()
	params["taskId"], _ = json.Marshal(upstream) // a string
	s.tasks.mu.Lock()
	s.tasks.renamed[idKey(m.id)] = id
	s.tasks.mu.Unlock()
	forwarded := parseMessage(encodeFields(map[string]json.RawMessage{
		"jsonrpc": json.RawMessage(`"2.0"`), "id": m.id, "method": json.RawMessage(strconv.Quote(m.method)),
		"params": bytes.TrimSpace(encodeFields(params)),
	}))
	s.sendUpstream(&forwarded)
}

// polled reports whether the shim itself answers the request with this idKey.
func (ts *tasks) polled(key string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.polls[key]
}

// asks remembers a server/discover, whose answer gets the extension.
func (ts *tasks) asks(m *message) {
	if m.id == nil {
		return
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.discovers[idKey(m.id)] = true
}

// passes returns the line of a response of the MCP server as the agent gets it. It is the line that
// came, but for a server/discover, which gets the extension, and for a request of forwardTask.
func (ts *tasks) passes(m *message) []byte {
	key := idKey(m.id)
	ts.mu.Lock()
	id, renamed := ts.renamed[key]
	discovers := ts.discovers[key]
	delete(ts.renamed, key)
	delete(ts.discovers, key)
	ts.mu.Unlock()
	switch {
	case m.result == nil:
	case renamed:
		return withResult(m, func(result map[string]json.RawMessage) {
			if result["taskId"] != nil {
				result["taskId"], _ = json.Marshal(id) // a string
			}
		})
	case discovers:
		return withResult(m, addTasks)
	}
	return m.line
}

// withResult returns the line of a response after a change of its result.
func withResult(m *message, change func(result map[string]json.RawMessage)) []byte {
	var fields, result map[string]json.RawMessage
	if json.Unmarshal(m.line, &fields) != nil || json.Unmarshal(m.result, &result) != nil || result == nil {
		return m.line
	}
	change(result)
	fields["result"] = bytes.TrimSpace(encodeFields(result))
	return encodeFields(fields)
}

// addTasks adds the extension to the capabilities of a server.
func addTasks(result map[string]json.RawMessage) {
	capabilities, extensions := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	_ = json.Unmarshal(result["capabilities"], &capabilities)
	_ = json.Unmarshal(capabilities["extensions"], &extensions)
	if capabilities == nil || extensions == nil || extensions[tasksExtension] != nil {
		return
	}
	extensions[tasksExtension] = json.RawMessage(`{}`)
	capabilities["extensions"] = bytes.TrimSpace(encodeFields(extensions))
	result["capabilities"] = bytes.TrimSpace(encodeFields(capabilities))
}

// sees remembers a handle of the MCP server that looks like one of the shim.
func (ts *tasks) sees(result json.RawMessage) {
	if !bytes.Contains(result, []byte(taskPrefix)) {
		return
	}
	if id := resultTask(result); strings.HasPrefix(id, taskPrefix) {
		ts.mu.Lock()
		defer ts.mu.Unlock()
		ts.foreign[id] = true
	}
}

// listens takes the handles of the shim out of a subscriptions/listen: the agent polls for them. The
// answer names those that the MCP server took.
func (ts *tasks) listens(m *message) {
	if !bytes.Contains(m.params, []byte(taskPrefix)) {
		return
	}
	params := m.fields()
	var notifications, fields map[string]json.RawMessage
	var ids, kept []json.RawMessage
	if json.Unmarshal(params["notifications"], &notifications) != nil || json.Unmarshal(notifications["taskIds"], &ids) != nil ||
		json.Unmarshal(m.line, &fields) != nil {
		return
	}
	for _, raw := range ids {
		var id string
		if json.Unmarshal(raw, &id) != nil || !ts.own(id) {
			kept = append(kept, raw)
		}
	}
	if len(kept) == len(ids) {
		return
	}
	delete(notifications, "taskIds")
	if len(kept) > 0 {
		notifications["taskIds"], _ = json.Marshal(kept) // JSON that a decoder read
	}
	params["notifications"] = bytes.TrimSpace(encodeFields(notifications))
	fields["params"] = bytes.TrimSpace(encodeFields(params))
	*m = parseMessage(encodeFields(fields))
}

// claimTask claims the decision for the call of a task, without a wait, or gets its outcome. It returns
// nil when there is no decision yet.
func (c *client) claimTask(ctx context.Context, st *step, executorID, clientCallID, passID string) (*beginAnswer, error) {
	var answer *beginAnswer
	noWait := 0
	err := c.do(ctx, http.MethodPost, fmt.Sprintf("/v1/runs/%s/calls/%d:claim", st.run, st.seq),
		&contract.CallClaimRequest{ClientCallId: clientCallID, ExecutorId: executorID, PassId: &passID, WaitMs: &noWait}, &answer)
	return answer, err
}

// cancelTask says that nobody waits any more for the call of a task.
func (c *client) cancelTask(ctx context.Context, st *step, executorID, clientCallID string) error {
	return c.do(ctx, http.MethodPost, "/v1/calls:withdraw",
		&contract.CallWithdrawRequest{ExecutorId: executorID, ClientCallId: clientCallID, RunId: &st.run}, nil)
}
