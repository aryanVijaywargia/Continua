package calls_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/calls"
	"github.com/continua-ai/continua/internal/engine/gates"
	"github.com/continua-ai/continua/internal/engine/journal"
)

func (f *fixture) decide(t *testing.T, answer *calls.Answer, d gates.Decision) {
	t.Helper()
	d.ID, d.DecidedBy = uuid.NewString(), "local"
	_, err := gates.Decide(context.Background(), f.engine, f.project, answer.Gate.ID, &d)
	require.NoError(t, err)
}

// claim claims the decision on the gate that the call waits on, without a wait.
func (f *fixture) claim(t *testing.T, answer *calls.Answer, c *calls.Call) calls.Answer {
	t.Helper()
	claimed, err := calls.Claim(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
		calls.Claimant{ClientCallID: c.ClientCallID, ExecutorID: c.ExecutorID}, 0)
	require.NoError(t, err)
	return claimed
}

// inDoubt leaves the step of a call that ran when its agent died, and returns the call of a new
// agent that waits on its gate.
func (f *fixture) inDoubt(t *testing.T, call func(*agent) *calls.Call) (*agent, *calls.Call, calls.Answer) {
	t.Helper()
	first := f.attach(t, "first")
	require.Equal(t, calls.ActionExecute, f.begin(t, call(first)).Action)
	first.die()
	second := f.attach(t, "second")
	c := call(second)
	answer := f.begin(t, c)
	assertInDoubt(t, &answer, 1)
	return second, c, answer
}

func merge(a *agent) *calls.Call { return a.mergeCall(`{"pr": 1}`) }

func refund(a *agent) *calls.Call { return a.stepCall("refund", `{"amount": 1}`) }

func TestClaimOfADivergence(t *testing.T) {
	t.Parallel()
	candidate := int64(1)
	comment := "not today"
	for _, tt := range []struct {
		name     string
		decision gates.Decision
		action   calls.Action
		status   journal.StepStatus
		value    string
		reason   string
		released bool
	}{
		{
			name: "approve", decision: gates.Decision{Verdict: journal.GateVerdictApprove},
			action: calls.ActionExecute, status: journal.StepStatusRunning, value: `{"pr": 9}`,
		},
		{
			name:     "approve with edits",
			decision: gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": 8}`)},
			action:   calls.ActionExecute, status: journal.StepStatusRunning, value: `{"pr": 8}`,
		},
		{
			name: "go live", decision: gates.Decision{Verdict: journal.GateVerdictGoLive},
			action: calls.ActionExecute, status: journal.StepStatusRunning, value: `{"pr": 9}`, released: true,
		},
		{
			name:     "use recorded",
			decision: gates.Decision{Verdict: journal.GateVerdictUseRecorded, CandidateSeq: &candidate},
			action:   calls.ActionReplay, status: journal.StepStatusReplayed, value: `{"merged": 1}`,
		},
		{
			name:     "supply a result",
			decision: gates.Decision{Verdict: journal.GateVerdictSupplyResult, Result: json.RawMessage(`"by hand"`)},
			action:   calls.ActionReplay, status: journal.StepStatusReplayed, value: `"by hand"`,
		},
		{
			name: "reject", decision: gates.Decision{Verdict: journal.GateVerdictReject, Comment: &comment},
			action: calls.ActionDeny, status: journal.StepStatusFailed, reason: comment,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
			f.replay(t, 0)
			agent := f.attach(t, "agent")
			c := agent.mergeCall(`{"pr": 9}`)
			waiting := f.begin(t, c)
			assert.Equal(t, calls.ActionWait, f.claim(t, &waiting, c).Action, "no decision yet")

			f.decide(t, &waiting, tt.decision)
			for range 2 { // a claim that the caller sends again gets the same answer
				answer := f.claim(t, &waiting, c)
				require.Equal(t, tt.action, answer.Action)
				assert.Equal(t, tt.status, answer.Step.Status)
				if tt.value != "" {
					assert.JSONEq(t, tt.value, string(answer.Value))
				} else {
					assert.Equal(t, journal.GateStatusRejected, answer.Gate.Status)
				}
				assert.Contains(t, answer.Reason, tt.reason)
			}
			detail := f.detail(t)
			assert.Equal(t, tt.released, detail.ReplayReleased)
			require.Len(t, detail.Gates, 1)
			require.Len(t, detail.Steps, 1)
			spans := f.spans(t)
			require.Len(t, spans, 1)
			if tt.action == calls.ActionExecute {
				assert.Equal(t, int64(1), detail.Steps[0].Attempt)
				assert.Nil(t, spans[0].EndTime)
				f.complete(t, &waiting, c.ClientCallID, `{"merged": 9}`)
			} else {
				assert.NotNil(t, spans[0].EndTime)
			}
			agent.die()

			// A new pass gets the outcome of the decision, and no new gate.
			next := f.attach(t, "next")
			answer := f.begin(t, next.mergeCall(`{"pr": 9}`))
			if tt.action == calls.ActionDeny {
				assert.Equal(t, calls.ActionDeny, answer.Action)
			} else {
				assert.Equal(t, calls.ActionReplay, answer.Action)
			}
			assert.Len(t, f.detail(t).Gates, 1)
		})
	}
}

func TestClaimOfAWriteInDoubt(t *testing.T) {
	t.Parallel()
	for _, call := range []struct {
		name string
		call func(*agent) *calls.Call
	}{{"a tool", merge}, {"a step with a name", refund}} {
		t.Run(call.name+" runs again after an approval", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			agent, c, waiting := f.inDoubt(t, call.call)
			f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
			for range 2 {
				answer := f.claim(t, &waiting, c)
				require.Equal(t, calls.ActionExecute, answer.Action)
				assert.Equal(t, int64(2), answer.Step.Attempt)
				assert.Equal(t, agent.id, *answer.Step.ExecutorID)
				assert.JSONEq(t, string(c.Args), string(answer.Value))
			}
			f.complete(t, &waiting, c.ClientCallID, `"again"`)

			// The next equal call of the pass is a new one: it does not get the outcome of this one.
			extra := call.call(agent)
			answer := f.begin(t, extra)
			require.Equal(t, calls.ActionExecute, answer.Action)
			assert.Equal(t, int64(2), answer.Step.Seq)
			f.complete(t, &answer, extra.ClientCallID, `"new"`)
			agent.die()

			third := f.attach(t, "third")
			for _, want := range []string{`"again"`, `"new"`} {
				answer := f.begin(t, call.call(third))
				require.Equal(t, calls.ActionReplay, answer.Action)
				assert.JSONEq(t, want, string(answer.Value))
			}
		})
		t.Run(call.name+" gets a supplied result", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			agent, c, waiting := f.inDoubt(t, call.call)
			f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictSupplyResult, Result: json.RawMessage(`"it ran"`)})
			for range 2 {
				answer := f.claim(t, &waiting, c)
				require.Equal(t, calls.ActionReplay, answer.Action)
				assert.JSONEq(t, `"it ran"`, string(answer.Value))
				assert.Equal(t, journal.StepStatusCompleted, answer.Step.Status)
			}
			assert.NotNil(t, f.spans(t)[0].EndTime)
			answer := f.begin(t, call.call(agent))
			assert.Equal(t, calls.ActionExecute, answer.Action, "a new call")
		})
		t.Run(call.name+" never runs after a rejection", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			agent, c, waiting := f.inDoubt(t, call.call)
			f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictReject})
			for range 2 {
				answer := f.claim(t, &waiting, c)
				require.Equal(t, calls.ActionDeny, answer.Action)
				assert.Equal(t, journal.GateStatusRejected, answer.Gate.Status)
			}
			for range 2 {
				again := call.call(agent)
				waiting := f.begin(t, again)
				require.Equal(t, calls.ActionWait, waiting.Action)
				assert.Equal(t, calls.ActionDeny, f.claim(t, &waiting, again).Action)
			}
			assert.Equal(t, journal.StepStatusInDoubt, f.detail(t).Steps[0].Status)
		})
	}
}

// One approval runs one call: a caller that dies after its claim leaves the write in doubt
// again, and the next call asks again.
func TestAnApprovalIsUsedOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	agent, c, waiting := f.inDoubt(t, merge)
	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
	require.Equal(t, calls.ActionExecute, f.claim(t, &waiting, c).Action)
	agent.die()

	third := f.attach(t, "third")
	next := merge(third)
	again := f.begin(t, next)
	assertInDoubt(t, &again, 1)
	assert.NotEqual(t, waiting.Gate.ID, again.Gate.ID)
	assert.Equal(t, calls.ActionWait, f.claim(t, &again, next).Action)
}

// The call in doubt ran with the arguments that a user gave it at its first gate. A plain
// approval runs that call again, and not the one that the user changed.
func TestAnApprovalInDoubtKeepsTheEditedArguments(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.replay(t, 0)

	first := f.attach(t, "first")
	call := first.mergeCall(`{"pr": 9}`)
	diverged := f.begin(t, call)
	f.decide(t, &diverged, gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": 8}`)})
	require.JSONEq(t, `{"pr": 8}`, string(f.claim(t, &diverged, call).Value))
	first.die()

	for _, id := range []string{"second", "third"} {
		next := f.attach(t, id)
		call := next.mergeCall(`{"pr": 9}`)
		waiting := f.begin(t, call)
		gate := f.gateOf(t, &waiting)
		require.Equal(t, journal.GateKindInDoubt, gate.Kind)
		assert.JSONEq(t, `{"pr": 8}`, string(gate.Input.Value), "the user sees what runs")
		f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
		answer := f.claim(t, &waiting, call)
		require.Equal(t, calls.ActionExecute, answer.Action)
		assert.JSONEq(t, `{"pr": 8}`, string(answer.Value), id)
		next.die()
	}
}

// Of two passes that wait for one decision, the first claim runs the call. The other pass gets
// the outcome once it is there.
func TestTwoClaimsOfOneDecision(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	_, c, waiting := f.inDoubt(t, merge)
	other := f.attach(t, "other")
	otherCall := merge(other)
	otherWaiting := f.begin(t, otherCall)
	require.Equal(t, waiting.Gate.ID, otherWaiting.Gate.ID)

	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
	require.Equal(t, calls.ActionExecute, f.claim(t, &waiting, c).Action)
	assert.Equal(t, calls.ActionDeny, f.claim(t, &otherWaiting, otherCall).Action)
	f.complete(t, &waiting, c.ClientCallID, `"again"`)
	for range 2 {
		answer := f.claim(t, &otherWaiting, otherCall)
		require.Equal(t, calls.ActionReplay, answer.Action)
		assert.JSONEq(t, `"again"`, string(answer.Value))
	}
}

// A claim waits for the decision, and also ends when the lost result arrives.
func TestAClaimWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	_, c, waiting := f.inDoubt(t, merge)
	claimed := make(chan calls.Answer, 1)
	go func() {
		answer, err := calls.Claim(context.Background(), f.engine, f.project, f.run.ID, waiting.Step.Seq,
			calls.Claimant{ClientCallID: c.ClientCallID, ExecutorID: c.ExecutorID}, time.Minute)
		assert.NoError(t, err)
		claimed <- answer
	}()
	f.complete(t, &waiting, "first-1", `"late"`)
	answer := <-claimed
	require.Equal(t, calls.ActionReplay, answer.Action)
	assert.JSONEq(t, `"late"`, string(answer.Value))
}

func TestClaimsThatAreRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	agent, c, waiting := f.inDoubt(t, merge)
	claim := func(clientCallID, executorID string) error {
		_, err := calls.Claim(context.Background(), f.engine, f.project, f.run.ID, waiting.Step.Seq,
			calls.Claimant{ClientCallID: clientCallID, ExecutorID: executorID}, 0)
		return err
	}
	require.ErrorIs(t, claim("", agent.id), calls.ErrInvalidCall)
	require.ErrorIs(t, claim("unknown", agent.id), calls.ErrNotHeld)
	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
	require.ErrorIs(t, claim(c.ClientCallID, "first"), calls.ErrNotAttached, "nobody would see that the call died")
	f.endRun(t, f.project, f.run.ID)
	require.ErrorIs(t, claim(c.ClientCallID, agent.id), calls.ErrRunEnded)
}
