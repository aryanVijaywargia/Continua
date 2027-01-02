package shim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
	"github.com/aryanvijaywargia/continua/internal/engine/calls"
)

const (
	// claimWait is how long one claim waits for the decision at continua. It is less than
	// requestTimeout.
	claimWait = 25 * time.Second
	// claimSpare is how much longer than the hold the last claim can take, so that the shim does
	// not leave a decision on its way.
	claimSpare = 2 * time.Second
	// progressEvery is the time between the progress notifications of a call that waits.
	progressEvery = 20 * time.Second
)

// awaitGate holds a call whose begin was answered with wait until somebody decides on its gate, and
// then does what the claim of the decision says (#589). It runs outside of the queue, so the calls
// after this one do not wait. The call keeps its place among the equal calls: one that comes now
// is not made beside it (awaitEqual).
//
// The hold goes on while continua restarts. A claim whose answer is lost goes again, and gets the
// same answer. A call that waits on a gate never goes upstream without that answer, also with
// FailOpen.
//
// The hold ends without a decision when its time is over, when the agent cancels the call or is
// gone, and when the MCP server ended (endHold). Only a cancelled call gets no answer.
//
// An agent that takes tasks gets a handle in place of all this (makeTask).
func (s *shim) awaitGate(c *call, wait *beginAnswer) {
	if s.makeTask(c, wait) {
		return
	}
	c.holds(true)
	st := &step{run: wait.RunId, seq: wait.Seq}
	var hold time.Duration
	if wait.HoldForMs != nil {
		hold = time.Duration(*wait.HoldForMs) * time.Millisecond
	}
	stop := s.showProgress(c)
	decided, err := s.claim(c, st, c.arrived.Add(hold))
	stop()
	c.holds(false)
	switch {
	case err != nil, decided == nil, claimLost(wait.Gate, decided):
		s.endHold(c, st, wait.Gate, err)
	case decided.givesOutcome():
		s.replay(c, decided)
	case decided.Action == contract.CallActionExecute:
		c.takeEdits(decided)
		s.send(c, st)
	default:
		s.refuse(c, denyReason(decided))
	}
}

// claimLost reports whether the call claimed an approval before, did not get the answer, and was
// marked in_doubt since, because continua lost the attachment of the shim for longer than its start
// grace. The shim did not send the call. For a gate of a write that was in doubt already, the
// denial is right as it is.
func claimLost(waited *contract.Gate, decided *beginAnswer) bool {
	return decided.Action == contract.CallActionDeny && waited.Kind != contract.GateKindInDoubt &&
		decided.Gate != nil && decided.Gate.Status == contract.GateStatusConsumed
}

// claim waits until the gate of the call has a decision, and claims it. It returns nil when the
// hold ends first, and an error when continua refuses the claim. It asks once also when until has
// passed: the call can have waited for its turn, and the decision can be there.
func (s *shim) claim(c *call, st *step, until time.Time) (*beginAnswer, error) {
	ctx, cancel := context.WithDeadline(c.waiting, laterOf(until, time.Now()).Add(claimSpare))
	defer cancel()
	go func() {
		select {
		case <-s.attached.Done():
		case <-s.upstream.ended():
		case <-ctx.Done():
		}
		cancel()
	}()
	for n := 0; ; n++ {
		asked, wait := time.Now(), max(0, min(claimWait, time.Until(until)))
		err := s.link.ready(ctx)
		if err == nil {
			var decided *beginAnswer
			decided, err = s.client.claim(ctx, st, s.executorID, c.request.ClientCallId, wait)
			if decided != nil {
				return decided, nil
			}
		}
		switch {
		case ctx.Err() != nil:
			return nil, nil
		case err != nil && !retryable(err):
			return nil, err
		case !time.Now().Before(until):
			return nil, nil
		case err == nil && time.Since(asked) >= wait:
			n = -1 // continua waited, and did not answer at once because it stops
			continue
		}
		sleep(ctx, retryDelay(n))
	}
}

// argumentsEdited is the note for the agent of a call whose arguments a person edited (#596): else it
// takes the result for one of the arguments that it sent. The journal has the result without the note.
const argumentsEdited = "Continua: a person edited the arguments of this call before it ran."

// edited reports whether the call runs, or ran, with arguments that a person edited.
func (a *beginAnswer) edited() bool { return a.ArgsEdited != nil && *a.ArgsEdited }

// takeEdits puts the arguments of the answer into the call: a user can have edited them, or the step is
// of an equal call before this one, with other values of the arguments that the policy ignores. A call
// with the same ones goes upstream as the bytes that came.
func (c *call) takeEdits(answer *beginAnswer) {
	c.edited, c.writes = answer.edited(), answer.Effect == contract.StepEffectWrite
	args := answer.EffectiveArgs
	if args == nil || sameJSON(args, c.request.Args.(json.RawMessage)) {
		return
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(c.line, &fields) // fromAgent checked the line
	params := c.fields()
	params["arguments"] = args
	c.params = bytes.TrimSpace(encodeFields(params))
	fields["params"] = c.params
	c.line = encodeFields(fields)
}

// sameJSON reports whether two JSON texts have the same values, and their numbers the same digits.
func sameJSON(a, b json.RawMessage) bool {
	var values [2]any
	for i, text := range []json.RawMessage{a, b} {
		dec := json.NewDecoder(bytes.NewReader(text))
		dec.UseNumber()
		if dec.Decode(&values[i]) != nil {
			return false
		}
	}
	return reflect.DeepEqual(values[0], values[1])
}

func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// endHold ends the hold of a call without a decision. The gate stays: a user can still decide, and
// the next equal call of any agent takes the gate over. So the shim withdraws the call first, which
// also gives back a decision that continua gave to a claim whose answer the shim did not get. The
// next equal call of the session waits for that record, and the agent for answerWait at most.
func (s *shim) endHold(c *call, st *step, gate *contract.Gate, err error) {
	recorded := s.endWait(c, st, gate, func(ctx context.Context) error {
		return s.client.withdraw(ctx, s.executorID, c.request.ClientCallId)
	})
	late := time.NewTimer(answerWait)
	defer late.Stop()
	select {
	case <-recorded:
	case <-late.C:
	case <-c.waiting.Done():
	case <-s.attached.Done():
	}
	var answered *apiError
	if errors.As(err, &answered) {
		s.refuse(c, "This call did not run, because "+s.client.cause(err)+".")
		return
	}
	s.refuse(c, pausedReason(gate))
}

// endWait records with withdraw that the call does not wait any more. It counts no longer for the
// pass, unless it waited for the decision on another write in doubt: continua denied it then.
func (s *shim) endWait(c *call, st *step, gate *contract.Gate, withdraw func(ctx context.Context) error) (recorded <-chan struct{}) {
	if gate.Kind != contract.GateKindInDoubt {
		s.passes.uncount(c.begun, st.run)
	}
	return s.recordEnd(c.key, "that a call of "+s.cfg.Server+"/"+*c.request.Tool+" does not wait any more", withdraw)
}

// repeatIt tells the agent how its call can run after the hold. Continua knows the call by its tool
// and its arguments.
const repeatIt = "After the decision, repeat this exact call, with the same arguments."

// pausedReason tells the agent that its call did not run, and waits for a decision. An in_doubt gate
// holds an equal write that may have run (#591): the agent must not make it another way.
func pausedReason(gate *contract.Gate) string {
	const paused = "Paused for human approval in Continua. Nothing ran. "
	switch {
	case gate.Kind == contract.GateKindInDoubt:
		return calls.WaitsInDoubt + " " + repeatIt
	case gate.Kind == contract.GateKindDivergence:
		return paused + "The call differs from the recorded run. " + repeatIt
	case gate.OriginRunId != gate.RunId && gate.PolicyVersion == nil:
		// An armed replay holds the writes of a shim without a run of its own (#592).
		return paused + fmt.Sprintf("Replay run %s is armed, and holds the writes of agents that no run names. ", gate.OriginRunId) +
			repeatIt + " Or bind, release or cancel that run, or start this agent with `continua run`."
	}
	return paused + repeatIt
}

// showProgress tells the agent at once and then each progressEvery that the call still waits, when
// the agent asked for the progress of the call: many MCP clients then wait longer. The caller stops
// it before the call gets its answer or goes upstream: MCP allows no progress after the answer.
func (s *shim) showProgress(c *call) (stop func()) {
	token := c.meta.ProgressToken
	if token == nil || string(token) == "null" {
		return func() {}
	}
	stopped, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		ticker := time.NewTicker(progressEvery)
		defer ticker.Stop()
		for n := 1; ; n++ {
			s.agent.relay(progressLine(token, n), idKey(c.id))
			select {
			case <-stopped:
				return
			case <-ticker.C:
			}
		}
	}()
	return func() {
		close(stopped)
		<-ended
	}
}

// progressLine is the nth progress notification of a call that waits. The progress has to grow with
// each one, also with those that the MCP server sends for the call later. So the steps are small.
func progressLine(token json.RawMessage, n int) []byte {
	params, _ := json.Marshal(map[string]any{ // a token and values that encode
		"progressToken": token, "progress": float64(n) / 1000, "message": "Waiting for a decision in Continua.",
	})
	return encodeFields(map[string]json.RawMessage{
		"jsonrpc": json.RawMessage(`"2.0"`), "method": json.RawMessage(`"notifications/progress"`), "params": params,
	})
}
