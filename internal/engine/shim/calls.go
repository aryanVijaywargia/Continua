package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
	// deadline is when a call that continua did not answer fails.
	deadline time.Time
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
		message: *m, meta: meta, key: key, deadline: time.Now().Add(beginWait),
		request: contract.CallBeginRequest{
			ClientCallId: uuid.NewString(), ExecutorId: s.executorID, PassId: s.executorID, JsonrpcId: &id,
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
	c.request.Occurrence = s.passes.next(trace.RunHint(), c.key)

	answer, unsure, err := s.begin(c)
	if err != nil {
		var answered *apiError
		ended := errors.As(err, &answered) && answered.code == codeRunEnded
		if s.cfg.FailOpen && !ended && c.waiting.Err() == nil && s.attached.Err() == nil {
			// When continua has the step of an unsure call, the step is in doubt after the end
			// of the shim. That is right: the call ran, and nothing recorded how it ended.
			s.log.printf("sent a call of %s/%s unrecorded, because %s", s.cfg.Server, *c.request.Tool, s.cause(err))
			s.send(c, nil)
			return
		}
		if unsure {
			s.abandonUnsure(c)
		}
		reason := "This call did not run, because " + s.cause(err) + "."
		if answered == nil && !errors.Is(err, errAgentGone) {
			reason += " Start Continua with `continua serve` and call the tool again. To let calls run without Continua, " +
				"add --fail-open to `continua mcp wrap`."
		}
		s.refuse(c, reason)
		return
	}
	s.passes.count(trace.RunHint(), answer.RunId, c.key, c.request.Occurrence)
	s.publishCatalog(answer.RunId)
	switch answer.Action {
	case contract.CallActionExecute:
		// The arguments of the answer are those of the call: only a gate (#588) has others.
		s.send(c, &step{run: answer.RunId, seq: answer.Seq})
	case contract.CallActionReplay:
		s.replay(c, answer)
	case contract.CallActionDeny:
		// The same call gets the same answer: only a person can find out what is true.
		s.refuse(c, *answer.Reason+" Do not call the tool again. Ask the user what to do.")
	default:
		// The wait for a gate comes with the gates (#588). Until then no server answers it.
		s.refuse(c, "This call did not run. It waits for an approval in Continua, and this version of the shim cannot wait for one.")
	}
}

// begin journals the call. It tries again until the deadline of the call, unless continua
// refuses the call or is gone. After an error, unsure is true when continua can have the step.
func (s *shim) begin(c *call) (answer *beginAnswer, unsure bool, err error) {
	for n := 0; ; n++ {
		ready, cancel := context.WithDeadline(c.waiting, c.deadline)
		err = s.link.ready(ready)
		cancel()
		if err == nil {
			if answer, err = s.client.begin(c.waiting, s.cfg.RunID, &c.request); err == nil {
				return answer, false, nil
			}
			unsure = unsure || lostAnswer(err)
		}
		if !retryable(err) || s.link.gone() || time.Now().After(c.deadline) || !sleep(c.waiting, retryDelay(n)) {
			return nil, unsure, err
		}
	}
}

// lostAnswer reports whether continua can have done what a failed request asked for.
func lostAnswer(err error) bool {
	var answered *apiError
	if errors.As(err, &answered) {
		return answered.status >= http.StatusInternalServerError
	}
	var network *net.OpError
	return !errors.As(err, &network) || network.Op != "dial"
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
// away the agent does not wait for it: settle goes on until continua has the record.
func (s *shim) settle(c *call, record func(context.Context) error, answer []byte) {
	s.records.add()
	go func() {
		defer s.records.done()
		ctx, cancel := context.WithTimeout(s.ctx, answerWait)
		err := record(ctx)
		cancel()
		s.agent.write(answer)
		s.finish(c)
		s.persist(s.endOf(c), record, err)
	}()
}

// abandon records in the background that the call did not go upstream. A nil step has
// nothing to record.
func (s *shim) abandon(c *call, st *step) {
	if st == nil {
		return
	}
	s.passes.uncount(st.run, c.key, c.request.Occurrence)
	s.inBackground(c, func(ctx context.Context) error {
		return s.client.abandon(ctx, st, c.request.ClientCallId)
	})
}

// abandonUnsure abandons a call whose begin got no answer. Continua can have its step, and
// it would be in doubt when the shim ends. A repeated begin finds it.
func (s *shim) abandonUnsure(c *call) {
	s.inBackground(c, func(ctx context.Context) error {
		if err := s.link.ready(ctx); err != nil {
			return err
		}
		answer, err := s.client.begin(ctx, s.cfg.RunID, &c.request)
		if err != nil || answer.Action != contract.CallActionExecute {
			return err
		}
		return s.client.abandon(ctx, &step{run: answer.RunId, seq: answer.Seq}, c.request.ClientCallId)
	})
}

func (s *shim) inBackground(c *call, record func(context.Context) error) {
	s.records.add()
	go func() {
		defer s.records.done()
		s.persist(s.endOf(c), record, record(s.ctx))
	}()
}

func (s *shim) endOf(c *call) string {
	return "the end of a call of " + s.cfg.Server + "/" + *c.request.Tool
}

// persist repeats record, whose last attempt returned err, until continua has the record
// or refuses it, or the shim ends. It names the record when continua does not get it.
func (s *shim) persist(name string, record func(context.Context) error, err error) {
	for n := 0; err != nil; n++ {
		if !retryable(err) || !sleep(s.ctx, retryDelay(n)) {
			s.log.printf("continua does not have %s: %v", name, err)
			return
		}
		err = record(s.ctx)
	}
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
}

type callInRun struct {
	run uuid.UUID
	key string
}

// occurrences are the numbers of the identical calls in a run.
type occurrences struct {
	last int32
	// free are the numbers up to last of abandoned calls.
	free []int32
}

func newPasses() *passes {
	return &passes{runs: map[string]uuid.UUID{}, made: map[callInRun]*occurrences{}}
}

// next is the occurrence of the next call with this hint and call key.
func (p *passes) next(hint, key string) int32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.made[callInRun{p.runs[hint], key}]
	switch {
	case o == nil:
		return 1
	case len(o.free) > 0:
		return slices.Min(o.free)
	default:
		return o.last + 1
	}
}

// count records that continua answered the begin of the call with this hint and occurrence,
// in run.
func (p *passes) count(hint string, run uuid.UUID, key string, occurrence int32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runs[hint] = run
	o := p.made[callInRun{run, key}]
	if o == nil {
		o = &occurrences{}
		p.made[callInRun{run, key}] = o
	}
	o.last = max(o.last, occurrence)
	o.free = slices.DeleteFunc(o.free, func(n int32) bool { return n == occurrence })
}

// uncount takes back the count of an abandoned call.
func (p *passes) uncount(run uuid.UUID, key string, occurrence int32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.made[callInRun{run, key}]
	o.free = append(o.free, occurrence)
}
