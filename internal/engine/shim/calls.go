package shim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// call is one tools/call of the agent.
type call struct {
	message
	meta requestMeta
	// request is the begin of the call. A begin that is sent again has the same
	// client_call_id, so continua makes one step for it.
	request contract.CallBeginRequest
	// keys are the call keys of the call, one for each list of arguments that a run of the session
	// leaves out of the keys of the tool, and first the one of all the arguments. key is the one of the
	// run for which the call is counted, which is the key of the server once it answered the begin.
	keys []callKey
	key  callKey
	// turned is true once the turn of the call to go to continua came. The lock of the shim is for it.
	turned bool
	// recounts counts the times that continua gave the call another run or key.
	recounts int
	// named is the run that the baggage of the call names, or zero.
	named uuid.UUID
	// arrived is when the agent made the call.
	arrived time.Time
	// begun is the begin of the call: its own, or the one of an earlier identical call that
	// got no answer.
	begun *begun
	// waiting ends when the agent cancels the call before it went upstream.
	waiting context.Context
	stop    context.CancelFunc
	// unread has the answer to a begin that was on its way when the agent cancelled the call.
	unread <-chan sentBegin
	// finished ends the wait of the shim for an answer, once, and ended is closed then.
	finished sync.Once
	ended    chan struct{}
	// settled is closed when continua has the end of the call that came from the upstream.
	settled chan struct{}

	mu              sync.Mutex
	sent, cancelled bool
	// edited is true when a person edited the arguments of the call (takeEdits).
	edited bool
	// writes is true when continua takes the call for a write. It needs to know then when the agent has
	// the answer (settle).
	writes bool
	// held is true while the call waits for the decision on a gate (awaitGate).
	held bool
	// delivered is true once an outcome that continua has goes to the agent.
	delivered bool
	// step is nil for a call that the journal does not have. given records again that the call has
	// the outcome that the agent gets, and that the agent does not get it after all.
	step  *step
	given func(ctx context.Context) error
	// answer is the answer that the agent gets, once it is known, and source where it is from.
	// repeated is true when an equal call was denied before the answer (awaitEqual).
	answer   []byte
	source   answerSource
	repeated bool
	// task is true for the call that the shim makes for a task (runTask): its answer goes to the
	// polls of the agent. recorded is true when continua has its end.
	task, recorded bool
	// freed is true once the call holds up no equal one (free). The mu of the shim guards it.
	freed bool
}

// answerSource is where the answer to a call is from.
type answerSource int

const (
	// fromShim is why the call did not run.
	fromShim answerSource = iota
	// fromServer is what the MCP server answered, or that its answer is lost.
	fromServer
	// fromRecord is the recorded result of an earlier call.
	fromRecord
)

// cancelSent records that the agent cancelled the call, and returns whether it went
// upstream. One that did not will not go any more. It returns late for a call whose outcome goes
// to the agent already.
func (c *call) cancelSent() (sent, late bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.delivered {
		return c.sent, true
	}
	c.cancelled = true
	c.stop()
	return c.sent, false
}

// deliver reports whether the outcome of the call still goes to the agent: the agent did not cancel
// the call, and is not gone. given records later that the agent did not get it.
func (c *call) deliver(attached context.Context, given func(ctx context.Context) error) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.delivered, c.given = !c.cancelled && !c.task && attached.Err() == nil, given
	return c.delivered
}

// holds records whether the call waits for the decision on a gate.
func (c *call) holds(held bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = held
}

// takenBack returns how to record that the agent did not get the outcome that went to it, or nil
// for a call without one.
func (c *call) takenBack() func(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.delivered {
		return nil
	}
	return c.given
}

// state returns the step of the call, and whether the agent cancelled it.
func (c *call) state() (st *step, cancelled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.step, c.cancelled
}

// callTool handles a tools/call. The call waits for its turn in the background, so a later
// message of the agent, such as its cancellation, does not wait for continua.
func (s *shim) callTool(m *message) {
	params := m.fields()
	var tool string
	_ = json.Unmarshal(params["name"], &tool)
	switch {
	case m.id == nil:
		s.log.printf("dropped a tools/call without an id: nobody can get its result")
		return
	case tool == "":
		s.agent.write(errorLine(m.id, codeInvalidParams, "A tools/call needs the name of a tool."))
		return
	}
	args := params["arguments"]
	if args == nil || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	id, meta, confirms := string(m.id), m.meta(), true
	c := &call{
		message: *m, meta: meta, arrived: time.Now(), settled: make(chan struct{}), ended: make(chan struct{}),
		request: contract.CallBeginRequest{
			ExecutorId: s.executorID, PassId: s.passID, JsonrpcId: &id, ConfirmsErrors: &confirms,
			Kind: contract.CallKindMcp, Server: &s.cfg.Server, Tool: &tool, Args: args, TraceContext: meta.traceContext(),
		},
	}
	if tc := c.request.TraceContext; tc != nil && tc.Baggage != nil {
		c.named, _ = (&calls.TraceContext{Baggage: *tc.Baggage}).RunID()
	}
	if err := s.keyCall(c); err != nil {
		s.agent.write(errorLine(m.id, codeInvalidParams, err.Error()))
		return
	}
	c.waiting, c.stop = context.WithCancel(s.ctx)

	s.mu.Lock()
	if s.inFlight[idKey(m.id)] != nil {
		s.mu.Unlock()
		c.stop()
		s.agent.write(errorLine(m.id, codeInvalidRequest, "A tools/call with this id is still in flight."))
		return
	}
	s.inFlight[idKey(m.id)] = c
	s.answers.add()
	first := s.queue(c)
	s.mu.Unlock()
	if first != nil {
		go s.awaitEqual(c, first)
	}
}

// keyCall gives the call its keys for the lists of ignored arguments that the session knows for its
// tool.
func (s *shim) keyCall(c *call) error {
	for _, ignored := range s.passes.ignoredLists(*c.request.Tool)[len(c.keys):] {
		key, err := c.keyWithout(ignored)
		if err != nil {
			return err
		}
		c.keys = append(c.keys, key)
	}
	return nil
}

// keyWithout returns the call key of the call without the ignored arguments.
func (c *call) keyWithout(ignored string) (callKey, error) {
	named := calls.Call{
		Kind: journal.StepKindMCP, Server: c.request.Server, Tool: c.request.Tool, Args: c.request.Args.(json.RawMessage),
		IgnoreArgs: ignoredPaths(ignored),
	}
	key, err := named.Key()
	return callKey{ignored, key}, err
}

// queue gives the call its turn to go to continua, after the calls before it. When an equal
// call has no answer yet, it returns that one, and the call gets no turn. The caller holds the
// lock.
//
// The key of a call before it can change when that one learns which arguments its run ignores. So
// decide looks for an equal call again when the turn of the call has come.
func (s *shim) queue(c *call) *call {
	if first := s.equalTo(c, func(*call) bool { return true }); first != nil {
		return first
	}
	c.key, c.turned = s.passes.probableKey(c), false
	s.unanswered[callInRun{c.named, c.key}] = c
	turn, next := s.turn, make(chan struct{})
	s.turn = next
	go func() {
		<-turn
		wait, first := s.decide(c)
		close(next)
		if first != nil {
			s.awaitEqual(c, first)
			return
		}
		defer c.stop()
		if wait != nil {
			s.awaitGate(c, wait)
		}
	}()
	return nil
}

// equalTo returns a call without an answer that is equal to c, by the arguments that count in the run
// of that call, and that is one of those to look at, or nil. The caller holds the lock.
func (s *shim) equalTo(c *call, among func(*call) bool) *call {
	for _, key := range c.keys {
		if first := s.unanswered[callInRun{c.named, key}]; first != nil && first != c && among(first) {
			return first
		}
	}
	return nil
}

// before returns an equal call without an answer whose turn came before the one of c, or nil. Then c
// gives up its turn: awaitEqual makes it wait for that call.
func (s *shim) before(c *call) *call {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.turned = true
	first := s.equalTo(c, func(other *call) bool { return other.turned })
	if first != nil {
		s.unplace(c)
	}
	return first
}

// place puts the call, whose turn it is, among the calls without an answer under the key of its
// begin. A call there whose turn did not come yet finds it then (before).
func (s *shim) place(c *call) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unplace(c)
	c.key = c.begun.key
	s.unanswered[callInRun{c.named, c.key}] = c
}

// unplace takes the call out of the calls without an answer. The caller holds the lock.
func (s *shim) unplace(c *call) {
	if equal := (callInRun{c.named, c.key}); s.unanswered[equal] == c {
		delete(s.unanswered, equal)
	}
}

// awaitEqual handles a call that the agent made while an equal one, first, had no answer yet
// (#780). An MCP client can stop to wait for a call without a notifications/cancelled, and its
// model then makes the call again while the first one runs: the write would run twice. Or the
// agent wants two equal calls at the same time. The shim cannot tell, so it sends no such call
// upstream, and does not give the answer of first as the one of this call: it denies the call
// with a text that says what happened. A call that the agent makes after the answer runs.
//
// The call waits for the answer of first up to the begin wait, which is shorter than the
// timeouts of MCP clients. It waits outside of the queue, so it holds up no other call. After
// that it is denied too. Then the agent may not have the answer of first, so continua gives it
// to the next equal call, as for a call that the agent cancelled. It cannot when first ran
// without a record (FailOpen): the denial says so.
//
// It is so for each tool: the shim knows none as a read, because an MCP server can say that of
// any tool, and only the server knows the policy of a user.
func (s *shim) awaitEqual(c, first *call) {
	ctx, cancel := context.WithTimeout(c.waiting, s.beginWait)
	defer cancel()
	for first != nil {
		select {
		case <-first.ended:
		case <-ctx.Done():
		case <-s.attached.Done():
		}
		reason := "This call did not run, because " + errAgentGone.Error() + "."
		if s.attached.Err() == nil {
			reason = first.denyEqual(s.cfg.FailOpen)
		}
		if reason != "" {
			s.refuse(c, reason)
			c.stop()
			return
		}
		// The agent cancelled first and gets no answer to it, so continua decides about c.
		s.mu.Lock()
		first = s.queue(c)
		s.mu.Unlock()
	}
}

// maxShownAnswer is how many bytes of the answer of a call the denial of an equal one shows.
const maxShownAnswer = 4000

// denyEqual returns why a call does not run that came while the equal call c had no answer, or
// "" when c ended without one. With failOpen, a call that is not sent yet can still go upstream
// without a record.
func (c *call) denyEqual(failOpen bool) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	const why = "This call did not run: when you made it, an equal call had no answer yet, so it can be a repeat of that call. "
	if c.answer != nil && !c.task { // continua gives the end of a task to the equal call
		return why + "The first call has ended" + c.outcome()
	}
	select {
	case <-c.ended:
		return ""
	default:
	}
	c.repeated = true
	if c.held {
		return why + "The first call waits for a decision in Continua. After the decision, make the same call again: you " +
			"get the result of the first call, or the call runs then."
	}
	const running = why + "The first call has not ended, and can still take effect. Do not make it another way. "
	switch {
	case c.step != nil || !c.sent && !failOpen:
		return running + "Make the same call again later: after the end of the first call, you get its result."
	case c.sent:
		return running + "Continua has no record of the first call, so the same call made again runs again. " + checkFirst
	}
	return running + "Continua may get no record of the first call, and then the same call made again runs again. " + checkFirst
}

// checkFirst is for a call that can run without a record: nothing keeps an equal one from
// running too.
const checkFirst = "Do not make it again before the user has checked whether the first call took effect: ask the user."

// outcome says how the call ended, for the denial of an equal one. The caller holds the lock.
func (c *call) outcome() string {
	m := parseMessage(c.answer)
	answer := m.result
	if answer == nil {
		answer = m.rpcError
	}
	if answer == nil {
		answer = bytes.TrimSpace(c.answer) // it is not valid JSON
	}
	shown := string(answer)
	if len(shown) > maxShownAnswer {
		shown = strings.ToValidUTF8(shown[:maxShownAnswer], "") + " (cut off)"
	}
	where := ". "
	switch {
	case c.source == fromShim:
		return " and did not run. Do what its answer says: " + shown
	case c.source == fromServer && c.step == nil:
		where = ". It went to the MCP server once, and Continua has no record of it. "
	case c.source == fromServer:
		where = fmt.Sprintf(". It went to the MCP server once, and is step %d of run %s in Continua. ", c.step.seq, c.step.run)
	}
	return where + "Continua takes the same call made again as a separate call, which can run a second time: make it only " +
		"when you want that. The answer of the first call: " + shown
}

// ends keeps the answer to the call for the equal calls that wait for it.
func (c *call) ends(answer []byte, source answerSource) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answer, c.source = answer, source
}

// taskAnswer returns the answer to a call that ended, and where it is from.
func (c *call) taskAnswer() ([]byte, answerSource) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.answer, c.source
}

// isRecorded reports whether continua has the end of the call.
func (c *call) isRecorded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.recorded
}

// wasRepeated reports whether an equal call was denied before the call had its answer.
func (c *call) wasRepeated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.repeated
}

// openCall returns the call with this id that the agent can still cancel, or nil: one in
// flight, one whose result goes to continua before the agent gets it, or one whose answer went to
// the agent less than calls.CrossingWait ago.
func (s *shim) openCall(id string) *call {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.inFlight[id]; c != nil {
		return c
	}
	return s.ending[id]
}

// take returns the call with this id, or nil, to the one that ends it.
func (s *shim) take(id string) *call {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.inFlight[id]
	if c != nil {
		delete(s.inFlight, id)
		s.ending[id] = c
	}
	return c
}

// free lets the next equal call go to continua. It comes before the answer goes to the agent,
// which can make that call as soon as it has the answer.
func (s *shim) free(c *call) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.freed = true
	s.unplace(c)
}

// reply sends the agent the answer to the call.
func (s *shim) reply(c *call, line []byte, source answerSource) {
	c.ends(line, source)
	s.free(c)
	if !c.task {
		s.agent.write(line)
	}
}

// finish ends the wait for the answer of the call. A call that the agent cancelled ends then, and
// again when its result comes.
func (s *shim) finish(c *call) {
	c.finished.Do(func() {
		s.free(c)
		close(c.ended)
		s.answers.done()
	})
	forget := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if id := idKey(c.id); s.ending[id] == c {
			delete(s.ending, id)
		}
	}
	if c.takenBack() == nil {
		forget()
		return
	}
	time.AfterFunc(calls.CrossingWait, forget)
}

// decide asks continua what to do with the call, and does it. It returns the answer for a call
// that has to wait for the decision on a gate, which is all that is left to do (awaitGate), else nil.
// Or it returns the equal call that the call has to wait for first (awaitEqual).
//
// The run of a call can leave arguments out of its key (policy ignore_args), and only continua knows
// the run. A begin says by which key the shim counted the call. When the run has another one, continua
// does nothing but say it (errRekeyed). Then the call starts again here: with the new key it can be
// equal to one whose answer or whose records are still on their way (#753). So the shim knows the key
// of each call before continua lets it run, or gives it an outcome.
func (s *shim) decide(c *call) (wait *beginAnswer, first *call) {
	s.link.identify(c.meta.ClientInfo)
	c.request.EffectHint = s.catalog.effectHint(*c.request.Tool)
	var answer *beginAnswer
	for rekeyed := true; rekeyed; {
		if err := s.keyCall(c); err != nil {
			s.refuse(c, notKeyed(err))
			return nil, nil
		}
		if first := s.before(c); first != nil {
			return nil, first
		}
		if first := s.takeOver(c); first != nil {
			return nil, first
		}
		if !s.awaitRecords(c) {
			return nil, nil
		}
		c.begun = s.passes.begin(c)
		s.place(c)
		if c.begun.back != nil && !s.awaitGiveBack(c) {
			return nil, nil
		}
		c.request.ClientCallId = c.begun.id
		var away bool
		var err error
		answer, away, err = s.begin(c)
		if rekeyed = errors.Is(err, errRekeyed); err != nil && !rekeyed {
			s.notBegun(c, away, err)
			return nil, nil
		}
	}
	s.passes.count(c.begun, answer.RunId)
	s.publishCatalog(answer.RunId)
	if answer.givesOutcome() {
		s.replay(c, answer)
		return nil, nil
	}
	if _, cancelled := c.state(); cancelled && answer.Action == contract.CallActionDeny {
		// The agent does not get this answer. When it makes the call again, it does.
		s.passes.leave(c.begun, false)
		s.drop(c)
		return nil, nil
	}
	switch answer.Action {
	case contract.CallActionExecute:
		// The step can run with the edits of an approval, or be of an equal call with other values of
		// the arguments that the policy ignores.
		c.takeEdits(answer)
		s.send(c, &step{run: answer.RunId, seq: answer.Seq})
	case contract.CallActionDeny:
		s.refuse(c, denyReason(answer))
	default:
		return answer, nil
	}
	return nil, nil
}

// errRekeyed is the answer to a begin whose key is another one in its run.
var errRekeyed = errors.New("the run of the call has another key for it")

// notKeyed tells the agent that the shim cannot read which arguments the run ignores. A newer continua
// can have paths that this shim does not know.
func notKeyed(err error) string {
	return "This call did not run, because Continua cannot tell whether it repeats another one: " + err.Error() + "."
}

// denyReason tells the agent why its call is denied.
func denyReason(answer *beginAnswer) string {
	reason := *answer.Reason
	if !strings.HasSuffix(reason, calls.MakeAgain) {
		// The same call gets the same answer until somebody finds out what is true.
		reason += " " + calls.AskTheUser
	}
	return reason
}

// maxRecounts is how often one call can move to another run before it fails. Continua finds
// the same run again for a call that it sent to another run, so once is enough.
const maxRecounts = 10

// begin journals the call. It tries again until the call has waited long enough, unless
// continua refuses the call or is gone. After an error, away is true when continua never
// answered and cannot have the begin: no attempt made a connection.
//
// The shim counts the call for the run of the last one. Only continua knows whether it
// belongs to that run, for example after a long time without a call. When it does not, the
// begin goes again, counted for its own run. When the call has another key there, begin returns
// errRekeyed, and the caller begins the call again.
func (s *shim) begin(c *call) (answer *beginAnswer, away bool, err error) {
	deadline := time.Now().Add(s.beginWait)
	if c.arrived.Before(s.lateAt) {
		// It waited in the queue behind a call that got no answer in time.
		deadline = c.arrived.Add(s.beginWait)
	}
	ctx, cancel := context.WithDeadline(c.waiting, deadline)
	defer cancel()
	away = !c.begun.unsure && c.recounts == 0
	for n := 0; ; n++ {
		attempt := errAgentGone // the link learns it a moment after the shim
		if s.attached.Err() == nil {
			attempt = s.link.ready(ctx)
		}
		if attempt == nil {
			ignored := ignoredPaths(c.begun.key.ignored)
			c.request.Occurrence, c.request.OccurrenceRunId = c.begun.occurrence, nilIfZero(c.begun.run)
			c.request.IgnoreArgs = &ignored
			if answer, attempt = s.sendBegin(ctx, deadline, c); attempt == nil {
				return answer, false, nil
			}
			if run, ignored, changed := runChanged(attempt); changed && c.recounts < maxRecounts {
				c.recounts++
				away = false
				key, err := c.keyWithout(joinPaths(ignored))
				if err != nil {
					return nil, false, &apiError{status: http.StatusConflict, message: err.Error()}
				}
				if s.passes.recount(c.begun, run, *c.request.Tool, key) {
					return nil, false, errRekeyed
				}
				continue
			}
			// The settle learns the answer of a request that the call left on its way.
			c.begun.unsure = c.begun.unsure || c.unread == nil && lostAnswer(attempt)
		}
		away = away && unreachable(attempt)
		if err == nil || ctx.Err() == nil {
			err = attempt // and not that the time was over after another error
		}
		if !retryable(err) || s.link.gone() || !sleep(ctx, retryDelay(n)) {
			if ctx.Err() != nil {
				s.lateAt = time.Now()
			}
			return nil, away, err
		}
	}
}

// sentBegin is the outcome of one begin request.
type sentBegin struct {
	answer *beginAnswer
	err    error
}

// sendBegin sends the begin of the call once. The cancel of the agent does not stop the
// request: continua can give it a step, and its answer lets the shim abandon that step or give
// back a recorded result without a new begin. So the answer goes to the settle of the begin
// (c.unread). After the end of the session the call does not wait for it either: the settle
// withdraws the call then.
func (s *shim) sendBegin(ctx context.Context, deadline time.Time, c *call) (*beginAnswer, error) {
	sending, stop := context.WithDeadline(s.ctx, deadline)
	sent := make(chan sentBegin, 1)
	go func() {
		defer stop()
		answer, err := s.client.begin(sending, &c.request)
		sent <- sentBegin{answer, err}
	}()
	select {
	case r := <-sent:
		return r.answer, r.err
	case <-ctx.Done():
	case <-s.attached.Done():
	}
	cause := c.waiting.Err()
	if s.attached.Err() != nil {
		cause = errAgentGone
	} else if cause == nil {
		r := <-sent // the time is over, for the request too
		return r.answer, r.err
	}
	c.unread = sent
	return nil, &sendError{cause: cause, connected: true}
}

// notBegun handles a call without an answer to its begin. Without FailOpen it does not go
// upstream.
//
// FailOpen is for a continua that is away: it sends the call only when no connection to
// continua was made. A continua that answers, or that can have the begin, can know that
// the call ran before, or that it may have.
func (s *shim) notBegun(c *call, away bool, err error) {
	if s.cfg.FailOpen && away && c.waiting.Err() == nil && s.attached.Err() == nil {
		s.log.printf("sent a call of %s/%s unrecorded, because %s", s.cfg.Server, *c.request.Tool, s.client.cause(err))
		s.send(c, nil)
		return
	}
	unsure := c.begun.unsure
	if unsure || c.unread != nil {
		s.settleBegin(c)
	}
	var answered *apiError
	switch {
	case errors.As(err, &answered) && answered.code == "run_ended" && !unsure:
		s.refuse(c, "This call did not run, because "+s.client.cause(err)+
			". Start the agent again for a new run, for example with `continua run`.")
	case errors.Is(err, errAgentGone) || errors.As(err, &answered) && !unsure:
		s.refuse(c, "This call did not run, because "+s.client.cause(err)+".")
	case unsure:
		// An earlier pass can have made the call, and continua can have its result.
		advice := ". Make sure that Continua runs (`continua serve`), and make the same call again"
		if answered != nil {
			advice = ". Make the same call again"
		}
		s.refuse(c, "This call was not sent to the MCP server, because "+s.client.cause(err)+advice+
			": it gets the result if the call ran before.")
	default:
		advice := ". Start Continua with `continua serve` and call the tool again."
		if !s.cfg.FailOpen {
			advice += " To let calls run without Continua, add --fail-open to `continua mcp wrap`."
		}
		s.refuse(c, "This call did not run, because "+s.client.cause(err)+advice)
	}
}

// send sends the call upstream, unless the agent cancelled it or is gone. A nil step is a
// call that continua did not record.
func (s *shim) send(c *call, st *step) {
	c.mu.Lock()
	if c.cancelled || s.attached.Err() != nil {
		c.mu.Unlock()
		s.abandon(c, st)
		s.refuse(c, "This call did not run, because "+errAgentGone.Error()+".")
		return
	}
	c.step = st
	sent, err := s.upstream.send(&c.message)
	c.sent = sent
	c.mu.Unlock()
	if err != nil {
		s.failed(&c.message, sent, err)
	}
}

// refuse answers a call that does not run with an error that the model reads. A cancelled
// call gets no answer.
func (s *shim) refuse(c *call, reason string) {
	if _, cancelled := c.state(); !cancelled {
		s.reply(c, toolErrorLine(c.id, c.meta.ProtocolVersion, reason), fromShim)
	}
	s.drop(c)
}

// drop ends a call that is not upstream.
func (s *shim) drop(c *call) {
	s.take(idKey(c.id))
	s.finish(c)
}

// replay answers a call with the outcome that an earlier pass of the run recorded, or with
// the one of this pass that the agent did not get: a result, or the error of a call that failed.
func (s *shim) replay(c *call, answer *beginAnswer) {
	recorded := &step{run: answer.RunId, seq: answer.Seq}
	given := func(ctx context.Context) error { return s.client.giveBack(ctx, recorded, c.begun.id) }
	if !c.deliver(s.attached, given) {
		s.passes.keep(c.begun, recorded)
		s.giveBack(c.begun, recorded)
		s.drop(c)
		return
	}
	var line []byte
	toolError := func(text string) []byte {
		if answer.edited() {
			text = argumentsEdited + "\n" + text
		}
		return toolErrorLine(c.id, c.meta.ProtocolVersion, text)
	}
	switch {
	case answer.Action == contract.CallActionDeny:
		line = toolError(denyReason(answer))
	case answer.Truncated != nil && *answer.Truncated:
		line = toolError("This call ran before, in this run or in the run that it " +
			"replays, and does not run again. Its result was over 8 MiB, so Continua kept only the start of it.")
	default:
		result := answer.Result
		if answer.Reason != nil {
			result = withNote(result, "Continua: "+*answer.Reason, false)
		}
		if answer.edited() {
			result = withNote(result, argumentsEdited, true)
		}
		line = resultLine(c.id, result)
	}
	// The next equal call waits until the agent got the result or lost it: a lost one goes
	// back to continua for that call.
	release := s.passes.hold(c.key)
	c.ends(line, fromRecord)
	repeated := c.wasRepeated()
	s.free(c)
	s.agent.answer(line, func(lost bool) {
		if lost || repeated {
			s.passes.keep(c.begun, recorded)
			s.giveBack(c.begun, recorded)
		} else {
			s.tellRead(c, recorded)
		}
		release()
	})
	s.drop(c)
}

// tellRead tells continua in the background that the agent has the recorded result of the call.
// Until then an equal write of another session of the agent waits (#745).
func (s *shim) tellRead(c *call, recorded *step) {
	id := c.begun.id
	s.inBackground("that the agent got a result of "+s.cfg.Server, func(ctx context.Context) error {
		return s.client.tellRead(ctx, recorded, id)
	})
}

// undelivered reports whether the agent does not get the answer to the call: it cancelled the
// call, or its session ended. It can make the call again, also in another session. An answer
// that the shim has written counts as delivered, because MCP does not say what the agent read.
func (s *shim) undelivered(c *call) bool {
	_, cancelled := c.state()
	return cancelled || c.task || s.attached.Err() != nil
}

// giveBack tells continua in the background that the agent did not get the recorded result
// of the begin, at once and also while the session goes on: the next equal call of any session
// of the agent gets it then (#742). Until continua has it, continua counts it as used up by the
// pass, so the next equal call of this session waits for the end of the give back
// (awaitGiveBack).
func (s *shim) giveBack(b *begun, recorded *step) {
	id := b.id
	record := func(ctx context.Context) error { return s.client.giveBack(ctx, recorded, id) }
	s.records.add()
	go func() {
		defer s.records.done()
		returned := s.persist("that the agent did not get a result of "+s.cfg.Server, record, record(s.ctx))
		s.passes.givenBack(b, returned)
	}()
}

// awaitGiveBack waits until continua has back the recorded result of the begin of the call,
// which an earlier equal call of the session got and the agent did not. A begin before that
// would run the call again. It returns false when the call ends first: the agent cancelled it
// or ended, or continua did not take the result back within the begin wait. The call did not
// go upstream then, and the next equal call waits again.
func (s *shim) awaitGiveBack(c *call) bool {
	ctx, cancel := context.WithTimeout(c.waiting, s.beginWait)
	defer cancel()
	select {
	case <-c.begun.back:
	case <-ctx.Done():
	case <-s.attached.Done():
	}
	if ctx.Err() == nil && s.attached.Err() == nil {
		s.passes.afterGiveBack(c.begun)
		return true
	}
	s.passes.leave(c.begun, false)
	s.refuse(c, "This call was not sent to the MCP server, because Continua did not take back in time the recorded result "+
		"of an equal call that the agent cancelled. Make sure that Continua runs (`continua serve`), and make the same "+
		"call again: it gets that result.")
	return false
}

// awaitRecords waits until continua has the records that change what an equal call of the
// pass gets: that the agent did not get the answer to one (lost), or cancelled one that may
// have run (cutOff). A begin before that would run the call again. It refuses the call when
// the records take longer than the begin wait.
func (s *shim) awaitRecords(c *call) bool {
	ctx, cancel := context.WithTimeout(c.waiting, s.beginWait)
	defer cancel()
	for {
		held := s.passes.held(c.keys)
		if held == nil {
			return true
		}
		select {
		case <-held:
			continue
		case <-ctx.Done():
		case <-s.attached.Done():
		}
		break
	}
	s.refuse(c, "This call was not sent to the MCP server, because Continua did not record in time what happened to an "+
		"equal call before it. Make sure that Continua runs (`continua serve`), and make the same call again.")
	return false
}

// answered handles the response of the upstream to a call.
func (s *shim) answered(c *call, m *message) {
	st, cancelled := c.state()
	// The error of a cancelled call does not say whether the call ran. Its step stays
	// running, and awaitLate puts it in doubt.
	if st == nil || cancelled && m.result == nil {
		s.reply(c, m.line, fromServer)
		s.finish(c)
		return
	}
	end := &contract.CallCompleteRequest{}
	if m.result != nil {
		var result struct {
			IsError *bool `json:"isError"`
		}
		_ = json.Unmarshal(m.result, &result)
		end.Result, end.IsError = m.result, result.IsError
	} else {
		text, malformed := errorText(m.rpcError), m.rpcError == nil
		if malformed {
			text = "The MCP server answered, but Continua cannot read the answer: it is not a valid JSON-RPC response. The call may have run."
			s.log.printf("the answer to a call of %s/%s is not a valid JSON-RPC response, so the outcome of the call is unknown in Continua",
				s.cfg.Server, *c.request.Tool)
		}
		end.Error, end.OutcomeUnknown = &text, &malformed
	}
	line := m.line
	if c.edited {
		line = m.withEditsNote()
	}
	s.settle(c, s.completion(c, st, end), line)
}

// errorText is the JSON-RPC error of a response as text.
func errorText(raw json.RawMessage) string {
	var e rpcError
	if json.Unmarshal(raw, &e) != nil || e.Message == "" {
		return "The MCP server answered with an error: " + string(raw)
	}
	return fmt.Sprintf("%s (JSON-RPC error %d)", e.Message, e.Code)
}

// failed handles a request that gets no response. With sent it may have run.
func (s *shim) failed(m *message, sent bool, cause error) {
	if s.undos.failed(m, sent, cause) {
		return
	}
	c := s.take(idKey(m.id))
	if c == nil {
		if m.method != methodToolsCall { // a tools/call that is not in flight has its answer
			s.agent.write(errorLine(m.id, codeInternalError,
				fmt.Sprintf("The MCP server %s did not answer: %v.", s.cfg.Server, cause)))
		}
		return
	}
	st, cancelled := c.state()
	if cancelled {
		if !sent {
			s.abandon(c, st)
		}
		s.finish(c)
		return
	}
	if !sent {
		s.abandon(c, st)
		s.reply(c, toolErrorLine(c.id, c.meta.ProtocolVersion,
			fmt.Sprintf("This call did not run: it did not reach the MCP server %s (%v).", s.cfg.Server, cause)), fromShim)
		s.finish(c)
		return
	}
	text := fmt.Sprintf("The answer of the MCP server %s is lost: %v. The call may have run.", s.cfg.Server, cause)
	answer := toolErrorLine(c.id, c.meta.ProtocolVersion,
		text+" Do not call the tool again. Ask the user to check whether the call took effect.")
	if st == nil {
		s.reply(c, answer, fromServer)
		s.finish(c)
		return
	}
	unknown := true
	s.settle(c, s.completion(c, st, &contract.CallCompleteRequest{Error: &text, OutcomeUnknown: &unknown}), answer)
}

// cutOff handles a request that the agent cancelled, and whose request to the upstream ended
// for that: no answer can come. A call that may have run is in doubt at once, and not only
// at the end of the shim, so that the next equal call of the pass is denied and does not run
// as a new one while the session goes on. That call waits for the record.
func (s *shim) cutOff(m *message, sent bool) {
	c := s.take(idKey(m.id))
	if c == nil {
		return // no call, and the agent waits for no answer
	}
	defer s.finish(c)
	st, _ := c.state()
	switch {
	case st == nil:
	case !sent:
		s.abandon(c, st)
	default:
		text := fmt.Sprintf("The agent cancelled the call after it went to the MCP server %s, so its result is lost. "+
			"The call may have run.", s.cfg.Server)
		unknown := true
		record := s.completion(c, st, &contract.CallCompleteRequest{Error: &text, OutcomeUnknown: &unknown})
		s.lost(c, record)
	}
}

// completion returns the request that records the end of a call.
func (s *shim) completion(c *call, st *step, end *contract.CallCompleteRequest) func(ctx context.Context, undelivered bool) error {
	end.ClientCallId = c.request.ClientCallId
	return func(ctx context.Context, undelivered bool) error {
		end := *end // two attempts can be on their way
		follows := c.writes && !undelivered
		end.Undelivered, end.AnswerFollows = &undelivered, &follows
		err := s.client.complete(ctx, st, &end)
		var answered *apiError
		if errors.As(err, &answered) && answered.status == http.StatusRequestEntityTooLarge {
			text := "The call ran, and its result was too large to record."
			end.Result, end.IsError, end.Error = nil, nil, &text
			err = s.client.complete(ctx, st, &end)
		}
		return err
	}
}

// settle records the end of a call and then gives the agent its answer. When continua is
// away the agent does not wait for it: settle goes on until continua has the record. It
// does not wait for the agent. The next equal call of the pass waits until the agent got the
// answer or lost it, since a lost answer is recorded again. When the agent cancelled the call,
// also while continua got its end, or after the denial of an equal call that came before this
// end (awaitEqual), the next one gets this end from continua: it waits until continua has it.
//
// The shim can be killed between the record and the answer. So the record of a write says that the
// answer follows, and another one that the agent has it (delivered). Without that, continua gives the end
// to the next equal write of the agent, which has another session then (#903).
func (s *shim) settle(c *call, record func(ctx context.Context, undelivered bool) error, answer []byte) {
	release := s.passes.hold(c.key)
	c.ends(answer, fromServer)
	repeated := c.wasRepeated()
	st, _ := c.state()
	s.records.add()
	written := make(chan bool, 1)
	go func() {
		defer s.records.done()
		ctx, cancel := context.WithTimeout(s.ctx, answerWait)
		undelivered := repeated || s.undelivered(c)
		err := record(ctx, undelivered)
		cancel()
		given := func(ctx context.Context) error { return record(ctx, true) }
		changed := !c.deliver(s.attached, given) && !undelivered
		undelivered = undelivered || changed
		if undelivered {
			// The next equal call gets this end from continua.
			defer s.passes.hold(c.key)()
		}
		s.free(c)
		if c.task {
			release()
		} else {
			s.agent.answer(answer, func(lost bool) {
				if lost && !undelivered {
					s.lost(c, record)
				}
				written <- !lost
				release()
			})
		}
		s.finish(c)
		if changed && err == nil {
			err = record(s.ctx, undelivered)
		}
		recorded := s.persist(s.endOf(c), func(ctx context.Context) error { return record(ctx, undelivered) }, err)
		c.mu.Lock()
		c.recorded = recorded
		c.mu.Unlock()
		close(c.settled)
		if !recorded || undelivered || !c.writes {
			return
		}
		select {
		case has := <-written:
			if !has {
				return
			}
			told := func(ctx context.Context) error { return s.client.delivered(ctx, st, c.request.ClientCallId) }
			_ = s.persist("that the agent got a result of "+s.cfg.Server, told, told(s.ctx))
		case <-s.ctx.Done():
		}
	}()
}

// lateWait is how long the result of a cancelled call can take before the next equal call
// learns that the call is in doubt.
const lateWait = time.Second

// awaitLate handles a call that the agent cancelled after it went upstream. Its result can
// still come, and continua records it then: the next equal call of the pass gets it. Until
// then the next equal call waits (awaitRecords), and would run again. So after lateWait
// without the result, the shim records that the call is in doubt, and the next equal call is
// denied until the result comes. The end of the session puts the call in doubt too.
//
// The next equal call can come in another session of the agent. So the shim tells continua at
// once that the agent cancelled this one, and continua holds that call up until then (#801).
//
// The shim does this for a read too, because only continua knows the effect of a call. A read fails
// then, and is never in doubt: the next equal call runs it again.
func (s *shim) awaitLate(c *call) {
	st, _ := c.state()
	if st == nil {
		return // continua does not have the call
	}
	release := s.passes.hold(c.key)
	s.records.add()
	go func() {
		defer s.records.done()
		defer release()
		telling, stop := context.WithCancel(s.ctx)
		defer stop()
		s.tellCancelled(telling, c, st)
		select {
		case <-c.settled:
			return
		case <-s.attached.Done():
			return
		case <-time.After(min(lateWait, s.beginWait/2)):
		}
		text := fmt.Sprintf("The agent cancelled the call after it went to the MCP server %s, and the result did not "+
			"come. The call may have run.", s.cfg.Server)
		unknown := true
		record := s.completion(c, st, &contract.CallCompleteRequest{Error: &text, OutcomeUnknown: &unknown})
		again := func(ctx context.Context) error { return record(ctx, true) }
		s.persist(s.endOf(c), again, again(s.ctx))
	}()
}

// tellCancelled tells continua in the background that the agent cancelled the call, which still
// runs, until ctx ends: the end of the call says so too.
func (s *shim) tellCancelled(ctx context.Context, c *call, st *step) {
	s.records.add()
	go func() {
		defer s.records.done()
		for n := 0; ; n++ {
			err := s.client.cancelled(ctx, st, c.request.ClientCallId)
			if err == nil || !retryable(err) || !sleep(ctx, retryDelay(n)) {
				return
			}
		}
	}()
}

// endOf names the record of the end of a call.
func (s *shim) endOf(c *call) string {
	return "the end of a call of " + s.cfg.Server + "/" + *c.request.Tool
}

// lost records that the agent did not get the answer of a call after all, so that the next
// equal call of the pass gets it. That call waits for the record (awaitRecords).
func (s *shim) lost(c *call, record func(ctx context.Context, undelivered bool) error) {
	s.recordEnd(c.key, s.endOf(c), func(ctx context.Context) error { return record(ctx, true) })
}

// recordEnd tells continua in the background something that changes what the next equal call gets.
// That call waits for it (awaitRecords). recorded is closed after it.
func (s *shim) recordEnd(key callKey, name string, record func(ctx context.Context) error) (recorded <-chan struct{}) {
	release, ended := s.passes.hold(key), make(chan struct{})
	s.records.add()
	go func() {
		defer s.records.done()
		defer release()
		s.persist(name, record, record(s.ctx))
		close(ended)
	}()
	return ended
}

// crossed handles a call that the agent cancelled while its answer was on the way to it. The agent
// takes no answer to a call that it cancelled, so the next equal call gets the outcome from
// continua. That call waits until continua has the outcome too: given sends it again, because the
// first record of it can still be on its way.
func (s *shim) crossed(c *call, given func(ctx context.Context) error) {
	s.lost(c, func(ctx context.Context, _ bool) error { return given(ctx) })
}

// abandon records in the background that the call did not go upstream. A nil step has
// nothing to record.
func (s *shim) abandon(c *call, st *step) {
	if st == nil {
		return
	}
	if c.begun != nil { // not the call of a task that another shim made
		s.passes.uncount(c.begun, st.run)
	}
	s.inBackground(s.notRun(c), func(ctx context.Context) error {
		return s.client.abandon(ctx, st, c.request.ClientCallId)
	})
}

// notRun names the record that a call did not go upstream.
func (s *shim) notRun(c *call) string {
	return "that a call of " + s.cfg.Server + "/" + *c.request.Tool + " did not run"
}

// settleBegin leaves the begin of a call that got no answer to the next identical call, and
// asks continua for the answer in the background. When no call has taken the begin over, the
// call did not run: the step of an answer execute is abandoned, as it would be in doubt when
// the shim ends. The gate of an answer wait is left to the next equal call of any session. A
// recorded result goes back to continua at once (giveBack).
//
// After the end of the session the shim withdraws the call: continua gives back or abandons
// what it answered, and answers the begin no more. So a recorded result that the agent did not
// get is not used up, also when the answer is lost, comes late, or continua restarts.
func (s *shim) settleBegin(c *call) {
	had := c.begun.unsure // continua can have an earlier request of the begin
	if ask := s.passes.leave(c.begun, true); !ask {
		return // an earlier call asks already
	}
	var end func(context.Context) error
	unread := c.unread
	s.inBackground(s.notRun(c), func(ctx context.Context) error {
		if end == nil {
			var err error
			end, err = s.settlement(ctx, c, unread, had)
			unread = nil // its answer comes once
			if end == nil {
				return err
			}
		}
		return end(ctx)
	})
}

// errNoBegin is the answer of a begin that never reached continua.
var errNoBegin = errors.New("continua does not have the begin")

// settlement learns the answer to the begin of the call, and returns what continua has to
// know about it: nothing, the abandon of its step, or for a call that waits on a gate, and after
// the end of the session, the withdrawal of the call. A recorded result goes back at once. Without the answer it returns
// the error, which a later attempt can get past.
func (s *shim) settlement(
	ctx context.Context, c *call, unread <-chan sentBegin, had bool,
) (func(context.Context) error, error) {
	answer, err := s.beginAnswer(ctx, c, unread, had)
	_, _, changed := runChanged(err)
	switch {
	case errors.Is(err, errNoBegin) || changed:
		s.passes.settle(c.begun, "", nil) // continua, or the run, does not have the begin
		return nil, nil
	case err != nil && s.attached.Err() != nil:
		if !s.passes.withdraw(c.begun) {
			return nil, nil
		}
		return func(ctx context.Context) error {
			return s.client.withdraw(ctx, s.executorID, c.request.ClientCallId)
		}, nil
	case err != nil:
		return nil, err
	}
	st := &step{run: answer.RunId, seq: answer.Seq}
	action := answer.Action
	if answer.givesOutcome() {
		action = contract.CallActionReplay // a recorded error goes back as a recorded result does
	}
	if !s.passes.settle(c.begun, action, st) {
		return nil, nil
	}
	switch action {
	case contract.CallActionReplay:
		s.giveBack(c.begun, st)
		return nil, nil
	case contract.CallActionWait:
		// The next equal call takes the gate over, also one of another session.
		return func(ctx context.Context) error {
			return s.client.withdraw(ctx, s.executorID, c.request.ClientCallId)
		}, nil
	}
	return func(ctx context.Context) error { return s.client.abandon(ctx, st, c.request.ClientCallId) }, nil
}

// beginAnswer returns the answer to the begin of the call: of the request that was on its way
// when the call ended (unread), or of the same begin again. It does not wait for one after the
// end of the session. had is true when continua can have an earlier request of the begin: a
// request that did not reach continua then tells nothing.
func (s *shim) beginAnswer(ctx context.Context, c *call, unread <-chan sentBegin, had bool) (*beginAnswer, error) {
	if unread != nil {
		var r sentBegin
		select {
		case r = <-unread:
		case <-s.attached.Done():
			select {
			case r = <-unread: // it came at the same time
			default:
				return nil, errAgentGone
			}
		}
		switch {
		case !unreachable(r.err):
			return r.answer, r.err
		case !had:
			return nil, errNoBegin
		}
	}
	if s.attached.Err() != nil {
		return nil, errAgentGone
	}
	if err := s.link.ready(ctx); err != nil {
		return nil, err
	}
	return s.client.begin(ctx, &c.request)
}

// inBackground records something that no call waits for. name is for the log.
func (s *shim) inBackground(name string, record func(context.Context) error) {
	s.records.add()
	go func() {
		defer s.records.done()
		s.persist(name, record, record(s.ctx))
	}()
}

// persist repeats record, whose last attempt returned err, until continua has the record
// or refuses it, or the shim ends. It returns whether continua has it, and names the record
// when continua does not get it.
func (s *shim) persist(name string, record func(context.Context) error, err error) bool {
	for n := 0; err != nil; n++ {
		if !retryable(err) || !sleep(s.ctx, retryDelay(n)) {
			s.log.printf("continua does not know %s: %v", name, err)
			return false
		}
		err = record(s.ctx)
	}
	return true
}

// begun is the begin of one call. While it has no answer, continua can have given it a
// step: a new one, or the one of an earlier pass with its result. So the next identical
// call takes the begin over, with its id, and gets the answer. It would get a second step
// with a begin of its own, and the call would run again.
type begun struct {
	// named is the run that the baggage of the call names, or zero.
	named uuid.UUID
	key   callKey
	id    string
	// occurrence is the number of the call in run. A zero run is not known yet, and then no
	// call of the shim has an answer.
	run        uuid.UUID
	occurrence int32
	// unsure is true when continua can have the begin and the agent has no answer of it.
	// Only the call that has the begin uses it.
	unsure bool
	// settling is true while the shim asks for the answer in the background.
	settling bool
	// recorded is the step whose result is the answer, and that the agent did not get. It goes
	// back to continua, and back is closed at the end of that: returned is true when continua
	// has it back then.
	recorded *step
	back     chan struct{}
	returned bool
}

// passes counts the begins of the shim in each of its runs, also the denied ones.
//
// Only a call that the shim abandoned does not count. The agent makes it again, and both
// are one call for a later pass, which makes it once and has to find the step that ran.
type passes struct {
	mu sync.Mutex
	// run is the run of the last call, where the next one belongs unless continua says
	// otherwise.
	run  uuid.UUID
	made map[callInRun]*occurrences
	// left has the begins that wait for the next identical call, also those whose recorded
	// result goes back. Their run is the one that the baggage names, or zero: an agent can start
	// a new trace for each call, so the trace does not tell two identical calls apart.
	left map[callInRun]*begun
	// holds are the records that the next equal call waits for, by call key (awaitRecords).
	holds map[callKey]*hold
	// ignored has the arguments that each run leaves out of the keys of a tool, when there are any,
	// and lists the different ones of each tool: first none, and then in the order in which the
	// session learned them.
	ignored map[toolInRun]string
	lists   map[string][]string
}

// callKey is a call key of the server, for the runs that leave the ignored arguments out of the keys
// of the tool (joinPaths). Two calls are equal for a run when both have one key without what this run
// ignores. A key without other arguments says nothing about that.
type callKey struct{ ignored, key string }

type toolInRun struct {
	run  uuid.UUID
	tool string
}

// joinPaths makes one text of a list of paths, which have no line break, and ignoredPaths reads it.
func joinPaths(paths []string) string { return strings.Join(paths, "\n") }

func ignoredPaths(joined string) []string {
	if joined == "" {
		return []string{}
	}
	return strings.Split(joined, "\n")
}

// hold is the records of one call key that are on their way. done is closed after the last.
type hold struct {
	n    int
	done chan struct{}
}

type callInRun struct {
	run uuid.UUID
	key callKey
}

// occurrences are the numbers of the identical calls in a run.
type occurrences struct {
	last int32
	// free are the numbers up to last of abandoned calls.
	free []int32
}

func newPasses() *passes {
	return &passes{
		made: map[callInRun]*occurrences{}, left: map[callInRun]*begun{}, holds: map[callKey]*hold{},
		ignored: map[toolInRun]string{}, lists: map[string][]string{},
	}
}

// ignoredLists returns the different lists of arguments that the runs of the session leave out of the
// keys of the tool, and first the empty one. A later call only adds to the list.
func (p *passes) ignoredLists(tool string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{""}, p.lists[tool]...)
}

// probableKey returns the key of the call in the run where it belongs unless continua says otherwise.
func (p *passes) probableKey(c *call) callKey {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keyIn(c, p.runOf(c))
}

// runOf returns the run that the baggage of the call names, or the one of the last call.
func (p *passes) runOf(c *call) uuid.UUID {
	if c.named != uuid.Nil {
		return c.named
	}
	return p.run
}

// keyIn returns the key of the call in the run, as far as the session knows what that ignores.
func (p *passes) keyIn(c *call, run uuid.UUID) callKey {
	ignored := p.ignored[toolInRun{run, *c.request.Tool}]
	if i := slices.IndexFunc(c.keys, func(k callKey) bool { return k.ignored == ignored }); i >= 0 {
		return c.keys[i]
	}
	return c.keys[0] // the session just learned it: decide knows the key
}

// hold makes the next call with this call key wait until release: a record that changes its
// answer is on its way.
func (p *passes) hold(key callKey) (release func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.holds[key]
	if h == nil {
		h = &hold{done: make(chan struct{})}
		p.holds[key] = h
	}
	h.n++
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			h.n--
			if h.n == 0 {
				delete(p.holds, key)
				close(h.done)
			}
		})
	}
}

// held returns what a call with these call keys waits for, or nil.
func (p *passes) held(keys []callKey) <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, key := range keys {
		if h := p.holds[key]; h != nil {
			return h.done
		}
	}
	return nil
}

// begin returns the begin of the call: the one that an equal call left, else the one that the call
// has since continua gave it another key, else a new one. Continua has nothing of a begin that got
// another key, so the call can drop that one.
func (p *passes) begin(c *call) *begun {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, key := range c.keys {
		if b := p.left[callInRun{c.named, key}]; b != nil {
			delete(p.left, callInRun{c.named, key})
			return b
		}
	}
	if b := c.begun; b != nil {
		p.number(b, b.run)
		return b
	}
	run := p.runOf(c)
	b := &begun{named: c.named, key: p.keyIn(c, run), id: uuid.NewString()}
	p.number(b, run)
	return b
}

// number counts the begin for run.
func (p *passes) number(b *begun, run uuid.UUID) {
	b.run, b.occurrence = run, 1
	if o := p.made[callInRun{run, b.key}]; o != nil {
		b.occurrence = o.last + 1
		if len(o.free) > 0 {
			b.occurrence = slices.Min(o.free)
		}
	}
}

// recount counts the begin for another run than before, or with another key: continua says that it
// belongs there, and has this key there. It returns whether the key is another one.
func (p *passes) recount(b *begun, run uuid.UUID, tool string, key callKey) (rekeyed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if key.ignored != "" {
		p.ignored[toolInRun{run, tool}] = key.ignored
		if !slices.Contains(p.lists[tool], key.ignored) {
			p.lists[tool] = append(p.lists[tool], key.ignored)
		}
	}
	rekeyed, b.key = b.key != key, key
	p.number(b, run)
	return rekeyed
}

// leave keeps the begin for the next identical call. The call that had it did not go
// upstream, and the agent has no answer of continua to it. With settle it returns whether
// the caller has to ask for the answer, because nobody does.
func (p *passes) leave(b *begun, settle bool) (ask bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b.unsure = true
	p.left[callInRun{b.named, b.key}] = b
	ask = settle && !b.settling
	b.settling = b.settling || settle
	return ask
}

// settle ends the search for the answer of a begin. It returns whether the step of the
// answer is left without a call: a step that would run or waits on a gate, and then no call gets
// the begin, or one with a recorded outcome, which goes back to continua. The outcome can go back already: a
// later call took the begin over and got the result, and the agent cancelled that call too.
func (p *passes) settle(b *begun, action contract.CallAction, st *step) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	b.settling = false
	if p.left[callInRun{b.named, b.key}] != b {
		return false
	}
	switch action {
	case contract.CallActionExecute, contract.CallActionWait:
		delete(p.left, callInRun{b.named, b.key})
		return true
	case contract.CallActionReplay:
		if b.back != nil {
			return false
		}
		b.recorded, b.back = st, make(chan struct{})
		return true
	}
	return false
}

// withdraw ends the search for the answer of a begin after the end of the session, when the
// shim cannot learn it. It returns whether no call has the begin, and then none gets it.
func (p *passes) withdraw(b *begun) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	b.settling = false
	if p.left[callInRun{b.named, b.key}] != b {
		return false
	}
	delete(p.left, callInRun{b.named, b.key})
	return true
}

// keep leaves the begin of a recorded result that the agent did not get for the next
// identical call, while the result goes back to continua.
func (p *passes) keep(b *begun, recorded *step) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b.unsure, b.recorded, b.back = true, recorded, make(chan struct{})
	p.left[callInRun{b.named, b.key}] = b
}

// givenBack ends the give back of the recorded result of the begin. returned is true when
// continua has the result back.
func (p *passes) givenBack(b *begun, returned bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b.returned = returned
	close(b.back)
}

// afterGiveBack readies the begin for the call that waited for the end of its give back. When
// continua has the result back, the call gets it as an equal call of the pass, with an id of
// its own: the old id has the answer that the agent did not get. Else the call gets the answer
// to the old id.
func (p *passes) afterGiveBack(b *begun) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if b.returned {
		b.id = uuid.NewString()
	}
	b.recorded, b.back, b.returned = nil, nil, false
}

// count records that continua answered the begin, in run.
func (p *passes) count(b *begun, run uuid.UUID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.run = run
	o := p.made[callInRun{run, b.key}]
	if o == nil {
		o = &occurrences{}
		p.made[callInRun{run, b.key}] = o
	}
	o.last = max(o.last, b.occurrence)
	o.free = slices.DeleteFunc(o.free, func(n int32) bool { return n == b.occurrence })
}

// uncount takes back the count of an abandoned call.
func (p *passes) uncount(b *begun, run uuid.UUID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.made[callInRun{run, b.key}]
	o.free = append(o.free, b.occurrence)
}
