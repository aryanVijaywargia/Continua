package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	contract "github.com/continua-ai/continua/contracts/generated/go"
	"github.com/continua-ai/continua/internal/engine/calls"
	"github.com/continua-ai/continua/internal/engine/journal"
)

// call is one tools/call of the agent.
type call struct {
	message
	meta requestMeta
	// request is the begin of the call. A begin that is sent again has the same
	// client_call_id, so continua makes one step for it.
	request contract.CallBeginRequest
	// key is the call key of the server, which counts the occurrences.
	key string
	// arrived is when the agent made the call.
	arrived time.Time
	// begun is the begin of the call: its own, or the one of an earlier identical call that
	// got no answer.
	begun *begun
	// waiting ends when the agent cancels the call before it went upstream.
	waiting context.Context
	stop    context.CancelFunc
	// finished ends the wait of the shim for an answer, once.
	finished sync.Once

	mu              sync.Mutex
	sent, cancelled bool
	// step is nil for a call that the journal does not have.
	step *step
}

// cancelSent records that the agent cancelled the call, and returns whether it went
// upstream. One that did not will not go any more.
func (c *call) cancelSent() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancelled = true
	c.stop()
	return c.sent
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
	kind := calls.Call{Kind: journal.StepKindMCP, Server: &s.cfg.Server, Tool: &tool, Args: args}
	key, err := kind.Key()
	if err != nil {
		s.agent.write(errorLine(m.id, codeInvalidParams, err.Error()))
		return
	}
	id, meta := string(m.id), m.meta()
	c := &call{
		message: *m, meta: meta, key: key, arrived: time.Now(),
		request: contract.CallBeginRequest{
			ExecutorId: s.executorID, PassId: s.executorID, JsonrpcId: &id,
			Kind: contract.CallKindMcp, Server: &s.cfg.Server, Tool: &tool, Args: args, TraceContext: meta.traceContext(),
		},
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
	turn, next := s.turn, make(chan struct{})
	s.turn = next
	s.mu.Unlock()
	s.answers.add()
	go func() {
		defer close(next)
		<-turn
		s.decide(c)
		c.stop()
	}()
}

// inFlightCall returns the call with this id, or nil.
func (s *shim) inFlightCall(id string) *call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inFlight[id]
}

// take returns the call with this id, or nil, to the one that ends it.
func (s *shim) take(id string) *call {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.inFlight[id]
	delete(s.inFlight, id)
	return c
}

// finish ends the wait for the answer of the call.
func (s *shim) finish(c *call) {
	c.finished.Do(s.answers.done)
}

// decide asks continua what to do with the call, and does it.
func (s *shim) decide(c *call) {
	s.link.identify(c.meta.ClientInfo)
	var trace *calls.TraceContext
	if tc := c.request.TraceContext; tc != nil && s.cfg.RunID == nil {
		trace = &calls.TraceContext{Traceparent: tc.Traceparent}
		if tc.Baggage != nil {
			trace.Baggage = *tc.Baggage
		}
	}
	c.begun = s.passes.begin(trace.RunHint(), c.key)
	c.request.ClientCallId, c.request.Occurrence = c.begun.id, c.begun.occurrence

	answer, away, err := s.begin(c)
	if err != nil {
		s.notBegun(c, away, err)
		return
	}
	s.passes.count(c.begun, answer.RunId)
	s.publishCatalog(answer.RunId)
	if _, cancelled := c.state(); cancelled && answer.Action != contract.CallActionExecute {
		// The agent does not get this answer. When it makes the call again, it does.
		s.passes.leave(c.begun, false)
		s.drop(c)
		return
	}
	switch answer.Action {
	case contract.CallActionExecute:
		// The arguments of the answer are those of the call: only a gate (#588) has others.
		s.send(c, &step{run: answer.RunId, seq: answer.Seq})
	case contract.CallActionReplay:
		s.replay(c, answer)
	case contract.CallActionDeny:
		reason := *answer.Reason
		if !strings.HasSuffix(reason, calls.MakeAgain) {
			// The same call gets the same answer until somebody finds out what is true.
			reason += " Do not call the tool again. Ask the user what to do."
		}
		s.refuse(c, reason)
	default:
		// The wait for a gate comes with the gates (#588). Until then no server answers it.
		s.refuse(c, "This call did not run. It waits for an approval in Continua, and this version of the shim cannot wait for one.")
	}
}

// begin journals the call. It tries again until the call has waited long enough, unless
// continua refuses the call or is gone. After an error, away is true when continua never
// answered and cannot have the begin: no attempt made a connection.
func (s *shim) begin(c *call) (answer *beginAnswer, away bool, err error) {
	deadline := time.Now().Add(s.beginWait)
	if c.arrived.Before(s.lateAt) {
		// It waited in the queue behind a call that got no answer in time.
		deadline = c.arrived.Add(s.beginWait)
	}
	ctx, cancel := context.WithDeadline(c.waiting, deadline)
	defer cancel()
	away = !c.begun.unsure
	for n := 0; ; n++ {
		attempt := errAgentGone // the link learns it a moment after the shim
		if s.attached.Err() == nil {
			attempt = s.link.ready(ctx)
		}
		if attempt == nil {
			if answer, attempt = s.client.begin(ctx, s.cfg.RunID, &c.request); attempt == nil {
				return answer, false, nil
			}
			c.begun.unsure = c.begun.unsure || lostAnswer(attempt)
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

// notBegun handles a call without an answer to its begin. Without FailOpen it does not go
// upstream.
//
// FailOpen is for a continua that is away: it sends the call only when no connection to
// continua was made. A continua that answers, or that can have the begin, can know that
// the call ran before, or that it may have.
func (s *shim) notBegun(c *call, away bool, err error) {
	if s.cfg.FailOpen && away && c.waiting.Err() == nil && s.attached.Err() == nil {
		s.log.printf("sent a call of %s/%s unrecorded, because %s", s.cfg.Server, *c.request.Tool, s.cause(err))
		s.send(c, nil)
		return
	}
	unsure := c.begun.unsure
	if unsure {
		s.settleBegin(c)
	}
	var answered *apiError
	switch {
	case errors.Is(err, errAgentGone) || errors.As(err, &answered) && !unsure:
		s.refuse(c, "This call did not run, because "+s.cause(err)+".")
	case unsure:
		// An earlier pass can have made the call, and continua can have its result.
		s.refuse(c, "This call was not sent to the MCP server, because "+s.cause(err)+
			". Make sure that Continua runs (`continua serve`), and make the same call again: it gets the result if the call ran before.")
	default:
		advice := ". Start Continua with `continua serve` and call the tool again."
		if !s.cfg.FailOpen {
			advice += " To let calls run without Continua, add --fail-open to `continua mcp wrap`."
		}
		s.refuse(c, "This call did not run, because "+s.cause(err)+advice)
	}
}

// cause says why continua did not record a call.
func (s *shim) cause(err error) string {
	if errors.Is(err, errAgentGone) {
		return err.Error()
	}
	var answered *apiError
	if errors.As(err, &answered) {
		return "Continua did not record it: " + strings.TrimSuffix(answered.message, ".")
	}
	var failed *sendError
	if errors.As(err, &failed) && failed.gaveUp {
		return "Continua at " + s.client.endpoint + " did not answer in time"
	}
	var request *url.Error
	if errors.As(err, &request) {
		err = request.Err // without the URL, which the text has
	}
	return fmt.Sprintf("Continua is not reachable at %s to record it (%v)", s.client.endpoint, err)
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
		s.agent.write(toolErrorLine(c.id, c.meta.ProtocolVersion, reason))
	}
	s.drop(c)
}

// drop ends a call that is not upstream.
func (s *shim) drop(c *call) {
	s.take(idKey(c.id))
	s.finish(c)
}

// replay answers a call with the result that an earlier pass of the run recorded.
func (s *shim) replay(c *call, answer *beginAnswer) {
	if answer.Truncated != nil && *answer.Truncated {
		s.refuse(c, "This call ran before, in this run, and does not run again. Its result was over 8 MiB, so Continua kept only the start of it.")
		return
	}
	if _, cancelled := c.state(); !cancelled {
		s.agent.write(resultLine(c.id, answer.Result))
	}
	s.drop(c)
}

// answered handles the response of the upstream to a call.
func (s *shim) answered(c *call, m *message) {
	st, cancelled := c.state()
	// The error of a cancelled call does not say whether the call ran. Its step stays
	// running, so it is in doubt when the shim ends.
	if st == nil || cancelled && m.result == nil {
		s.agent.write(m.line)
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
	s.settle(c, s.completion(c, st, end), m.line)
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
		s.agent.write(toolErrorLine(c.id, c.meta.ProtocolVersion,
			fmt.Sprintf("This call did not run: it did not reach the MCP server %s (%v).", s.cfg.Server, cause)))
		s.finish(c)
		return
	}
	text := fmt.Sprintf("The answer of the MCP server %s is lost: %v. The call may have run.", s.cfg.Server, cause)
	answer := toolErrorLine(c.id, c.meta.ProtocolVersion,
		text+" Do not call the tool again. Ask the user to check whether the call took effect.")
	if st == nil {
		s.agent.write(answer)
		s.finish(c)
		return
	}
	unknown := true
	s.settle(c, s.completion(c, st, &contract.CallCompleteRequest{Error: &text, OutcomeUnknown: &unknown}), answer)
}

// completion returns the request that records the end of a call.
func (s *shim) completion(c *call, st *step, end *contract.CallCompleteRequest) func(context.Context) error {
	end.ClientCallId = c.request.ClientCallId
	return func(ctx context.Context) error {
		err := s.client.complete(ctx, st, end)
		var answered *apiError
		if errors.As(err, &answered) && answered.status == http.StatusRequestEntityTooLarge {
			text := "The call ran, and its result was too large to record."
			end.Result, end.IsError, end.Error = nil, nil, &text
			err = s.client.complete(ctx, st, end)
		}
		return err
	}
}

// settle records the end of a call and then gives the agent its answer. When continua is
// away the agent does not wait for it: settle goes on until continua has the record. It
// does not wait for the agent.
func (s *shim) settle(c *call, record func(context.Context) error, answer []byte) {
	s.records.add()
	go func() {
		defer s.records.done()
		ctx, cancel := context.WithTimeout(s.ctx, answerWait)
		err := record(ctx)
		cancel()
		s.agent.write(answer)
		s.finish(c)
		s.persist("the end of a call of "+s.cfg.Server+"/"+*c.request.Tool, record, err)
	}()
}

// abandon records in the background that the call did not go upstream. A nil step has
// nothing to record.
func (s *shim) abandon(c *call, st *step) {
	if st == nil {
		return
	}
	s.passes.uncount(c.begun, st.run)
	s.inBackground(c, func(ctx context.Context) error {
		return s.client.abandon(ctx, st, c.request.ClientCallId)
	})
}

// settleBegin leaves the begin of a call that got no answer to the next identical call, and
// asks continua for the answer in the background. When the answer is execute and no call
// has taken the begin over, the call did not run, and the step is abandoned: it would be in
// doubt when the shim ends.
func (s *shim) settleBegin(c *call) {
	if ask := s.passes.leave(c.begun, true); !ask {
		return // an earlier call asks already
	}
	var unused *step
	s.inBackground(c, func(ctx context.Context) error {
		if unused == nil {
			if err := s.link.ready(ctx); err != nil {
				return err
			}
			answer, err := s.client.begin(ctx, s.cfg.RunID, &c.request)
			if err != nil {
				return err
			}
			if !s.passes.settle(c.begun, answer.Action == contract.CallActionExecute) {
				return nil
			}
			unused = &step{run: answer.RunId, seq: answer.Seq}
		}
		return s.client.abandon(ctx, unused, c.request.ClientCallId)
	})
}

// inBackground records that the call did not go upstream.
func (s *shim) inBackground(c *call, record func(context.Context) error) {
	s.records.add()
	go func() {
		defer s.records.done()
		s.persist("that a call of "+s.cfg.Server+"/"+*c.request.Tool+" did not run", record, record(s.ctx))
	}()
}

// persist repeats record, whose last attempt returned err, until continua has the record
// or refuses it, or the shim ends. It names the record when continua does not get it.
func (s *shim) persist(name string, record func(context.Context) error, err error) {
	for n := 0; err != nil; n++ {
		if !retryable(err) || !sleep(s.ctx, retryDelay(n)) {
			s.log.printf("continua does not know %s: %v", name, err)
			return
		}
		err = record(s.ctx)
	}
}

// begun is the begin of one call. While it has no answer, continua can have given it a
// step: a new one, or the one of an earlier pass with its result. So the next identical
// call takes the begin over, with its id, and gets the answer. It would get a second step
// with a begin of its own, and the call would run again.
type begun struct {
	hint, key  string
	id         string
	occurrence int32
	// unsure is true when continua can have the begin and the agent has no answer of it.
	// Only the call that has the begin uses it.
	unsure bool
	// settling is true while the shim asks for the answer in the background.
	settling bool
}

// passes counts the begins of the shim in each of its runs, also the denied ones.
//
// Only a call that the shim abandoned does not count. The agent makes it again, and both
// are one call for a later pass, which makes it once and has to find the step that ran.
type passes struct {
	mu sync.Mutex
	// runs has the last run for each hint (calls.TraceContext.RunHint).
	runs map[string]uuid.UUID
	made map[callInRun]*occurrences
	// left has the begins that wait for the next identical call.
	left map[callWithHint]*begun
}

type callInRun struct {
	run uuid.UUID
	key string
}

type callWithHint struct{ hint, key string }

// occurrences are the numbers of the identical calls in a run.
type occurrences struct {
	last int32
	// free are the numbers up to last of abandoned calls.
	free []int32
}

func newPasses() *passes {
	return &passes{runs: map[string]uuid.UUID{}, made: map[callInRun]*occurrences{}, left: map[callWithHint]*begun{}}
}

// begin returns the begin of the next call with this hint and call key.
func (p *passes) begin(hint, key string) *begun {
	p.mu.Lock()
	defer p.mu.Unlock()
	if b := p.left[callWithHint{hint, key}]; b != nil {
		delete(p.left, callWithHint{hint, key})
		return b
	}
	b := &begun{hint: hint, key: key, id: uuid.NewString(), occurrence: 1}
	if o := p.made[callInRun{p.runs[hint], key}]; o != nil {
		b.occurrence = o.last + 1
		if len(o.free) > 0 {
			b.occurrence = slices.Min(o.free)
		}
	}
	return b
}

// leave keeps the begin for the next identical call. The call that had it did not go
// upstream, and the agent has no answer of continua to it. With settle it returns whether
// the caller has to ask for the answer, because nobody does.
func (p *passes) leave(b *begun, settle bool) (ask bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b.unsure = true
	p.left[callWithHint{b.hint, b.key}] = b
	ask = settle && !b.settling
	b.settling = b.settling || settle
	return ask
}

// settle ends the search for the answer of a begin. With unused it returns whether the
// begin has no call, and then gives it to none.
func (p *passes) settle(b *begun, unused bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	b.settling = false
	if !unused || p.left[callWithHint{b.hint, b.key}] != b {
		return false
	}
	delete(p.left, callWithHint{b.hint, b.key})
	return true
}

// count records that continua answered the begin, in run.
func (p *passes) count(b *begun, run uuid.UUID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runs[b.hint] = run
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
