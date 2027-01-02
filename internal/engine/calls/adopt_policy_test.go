package calls_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// mergePolicy gives the tool github/merge this rule.
func mergePolicy(rule string) string {
	return fmt.Sprintf(`{"servers": {"github": {"trust_annotations": true, "tools": [{"match": "merge", %s}]}}}`, rule)
}

const askPolicy = `"verdict": "require_approval", "gate_timeout": "1h"`

// asked makes a call that waits for an approval in a run of its own, and ends its hold.
func (f *fixture) asked(t *testing.T, id string) calls.Answer {
	t.Helper()
	c := f.connect(t, &journal.Executor{ID: id})
	call, answer := c.held(`{"pr": 1}`)
	c.withdraw(call)
	return answer
}

// The policy can change before an agent repeats a call whose hold ended. The policy version of the
// new run decides first: what it denies does not run, also with an approval of before. A decision
// of a user counts for one call in every other case.
func TestARetryAfterAChangeOfThePolicy(t *testing.T) {
	t.Parallel()
	approve := gates.Decision{Verdict: journal.GateVerdictApprove}
	edited := gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": 2}`)}
	for _, tt := range []struct {
		name     string
		decision *gates.Decision
		rule     string
		// begin and claim are the actions of the begin and of its claim, and next that of the call after.
		begin, claim, next calls.Action
		value              string
	}{
		{name: "denied now, with an approval", decision: &approve, rule: `"verdict": "deny"`, begin: calls.ActionDeny, next: calls.ActionDeny},
		{name: "denied now", rule: `"verdict": "deny"`, begin: calls.ActionDeny, next: calls.ActionDeny},
		{name: "allowed now", rule: `"verdict": "allow"`, begin: calls.ActionExecute, next: calls.ActionExecute},
		{
			name: "allowed now, with a rejection", decision: &gates.Decision{Verdict: journal.GateVerdictReject}, rule: `"verdict": "allow"`,
			begin: calls.ActionWait, claim: calls.ActionDeny, next: calls.ActionExecute,
		},
		{
			name: "allowed now, with edits", decision: &edited, rule: `"verdict": "allow"`,
			begin: calls.ActionWait, claim: calls.ActionExecute, value: `{"pr": 2}`, next: calls.ActionExecute,
		},
		{
			name: "another approval rule", decision: &approve, rule: `"verdict": "require_approval", "gate_timeout": "5m"`,
			begin: calls.ActionWait, claim: calls.ActionExecute, value: `{"pr": 1}`, next: calls.ActionWait,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, mergePolicy(askPolicy))
			held := f.asked(t, "first")
			if tt.decision != nil {
				decideGate(t, f, f.project, held.Gate.ID, *tt.decision)
			}
			f.usePolicy(t, mergePolicy(tt.rule))
			c := f.connect(t, &journal.Executor{ID: "second"})
			call, answer := c.call(`{"pr": 1}`, nil)
			require.Equal(t, tt.begin, answer.Action, answer.Reason)
			assert.Equal(t, int64(2), *answer.Step.PolicyVersion)
			if tt.begin == calls.ActionWait {
				require.Equal(t, held.Gate.ID, answer.Gate.ID)
				assert.Equal(t, int64(1), *answer.Gate.PolicyVersion, "the version that asked")
				claimed, err := c.claim(call, &answer)
				require.NoError(t, err)
				require.Equal(t, tt.claim, claimed.Action, claimed.Reason)
				if tt.value != "" {
					assert.JSONEq(t, tt.value, string(claimed.Value))
				}
				answer = claimed
			} else {
				reads, err := f.engine.Journal(context.Background())
				require.NoError(t, err)
				gate, err := reads.GetGate(context.Background(), f.project, held.Gate.ID)
				require.NoError(t, err)
				assert.Equal(t, held.Step.RunID, gate.RunID, "nobody took the gate over")
				assert.Nil(t, gate.ConsumedRunID)
			}
			if answer.Action == calls.ActionExecute {
				c.end(call, &answer, calls.Completion{Result: json.RawMessage(`{}`)})
			}
			_, next := c.call(`{"pr": 1}`, nil)
			assert.Equal(t, tt.next, next.Action, next.Reason)
			if next.Gate != nil {
				assert.NotEqual(t, held.Gate.ID, next.Gate.ID, "a decision is for one call")
			}
		})
	}
}

// An open gate gets the terms of the later policy version of its new holder, so it never allows on
// timeout what that version denies then. Its time starts again once, and not with each repeat.
func TestAnOpenGateGetsTheTermsOfTheNewPolicy(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		f.usePolicy(t, mergePolicy(`"verdict": "require_approval", "gate_timeout": "10m", "on_timeout": "allow"`))
		held := f.asked(t, "first")
		time.Sleep(5 * time.Minute)
		same := f.asked(t, "same version")
		assert.Equal(t, held.Gate.ID, same.Gate.ID)
		assert.Equal(t, held.Gate.ExpiresAt, same.Gate.ExpiresAt)

		f.usePolicy(t, mergePolicy(`"verdict": "require_approval", "gate_timeout": "20m"`))
		changed := f.asked(t, "next version")
		require.Equal(t, held.Gate.ID, changed.Gate.ID)
		assert.Equal(t, int64(2), *changed.Gate.PolicyVersion)
		assert.Equal(t, journal.GateTimeoutDeny, changed.Gate.OnTimeout)
		assert.WithinDuration(t, time.Now().Add(20*time.Minute), changed.Gate.ExpiresAt, time.Second)
		time.Sleep(19 * time.Minute)
		last := f.connect(t, &journal.Executor{ID: "last"})
		call, answer := last.held(`{"pr": 1}`)
		require.Equal(t, held.Gate.ID, answer.Gate.ID)
		assert.Equal(t, changed.Gate.ExpiresAt, answer.Gate.ExpiresAt)
		time.Sleep(2 * time.Minute)
		claimed, err := last.claim(call, &answer)
		require.NoError(t, err)
		assert.Equal(t, calls.ActionDeny, claimed.Action)
		assert.Contains(t, claimed.Reason, "nobody approved it in time")
	})
}

// A gate that allows on timeout runs the call that waits then. A call that comes later asks again.
func TestAGateThatAllowedOnTimeoutIsNotAdopted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		f.usePolicy(t, mergePolicy(`"verdict": "require_approval", "gate_timeout": "10m", "on_timeout": "allow"`))
		held := f.asked(t, "first")
		time.Sleep(11 * time.Minute)
		assert.NotEqual(t, held.Gate.ID, f.asked(t, "second").Gate.ID)
	})
}

// A replay that is armed between the call and its repeat holds the repeat. The gate that it takes
// over must not let it run on timeout: it can repeat a recorded write.
func TestAnArmedReplayTakesAPolicyGateOver(t *testing.T) {
	t.Parallel()
	for name, later := range map[string]string{
		"the same policy": "",
		"allowed now":     mergePolicy(`"verdict": "allow"`),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			recorder := f.attach(t, "recorder")
			f.record(t, recorder.mergeCall(`{"pr": 7}`), `{}`)
			recorder.die()
			source := f.run
			f.usePolicy(t, mergePolicy(`"verdict": "require_approval", "gate_timeout": "10m", "on_timeout": "allow"`))
			held := f.asked(t, "first")
			require.Equal(t, journal.GateTimeoutAllow, held.Gate.OnTimeout)
			if later != "" {
				f.usePolicy(t, later)
			}
			f.run = source
			f.fork(t, &calls.Fork{})
			answer := f.asked(t, "second")
			require.Equal(t, held.Gate.ID, answer.Gate.ID)
			assert.Equal(t, journal.GateTimeoutDeny, answer.Gate.OnTimeout)
			assert.WithinDuration(t, time.Now().Add(24*time.Hour), answer.Gate.ExpiresAt, time.Minute)
		})
	}
}

// The repeat can have another effect: its agent did not list the tools yet, or listed them since. The
// approval is for the tool and the arguments, so it counts for one run of the call, and the effect of
// the repeat decides what happens after a crash.
func TestARetryWithAnotherEffect(t *testing.T) {
	t.Parallel()
	for _, reads := range []bool{true, false} {
		t.Run(fmt.Sprintf("the repeat reads=%t", reads), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, mergePolicy(askPolicy))
			call := func(a *agent, reads bool) *calls.Call {
				if reads {
					return withReadHint(merge(a))
				}
				return merge(a)
			}
			first := f.attach(t, "first")
			held := f.begin(t, call(first, !reads))
			require.Equal(t, calls.ActionWait, held.Action)
			f.decide(t, &held, gates.Decision{Verdict: journal.GateVerdictApprove})
			first.die()

			second := f.attach(t, "second")
			c := call(second, reads)
			answer := f.begin(t, c)
			require.Equal(t, held.Gate.ID, answer.Gate.ID)
			claimed := f.claim(t, &answer, c)
			require.Equal(t, calls.ActionExecute, claimed.Action)
			assert.Equal(t, reads, claimed.Step.Effect == journal.StepEffectRead)
			second.die()

			again := f.begin(t, call(f.attach(t, "third"), reads))
			if reads {
				assert.Equal(t, calls.ActionExecute, again.Action, "a read runs again")
				return
			}
			assertInDoubt(t, &again, claimed.Step.Seq)
		})
	}
}

// A user approves the arguments that the gate shows, also those that ignore_args leaves out of the
// hash. Where the policy allows the call, only the hash counts.
func TestAnApprovalIsForTheArgumentsThatItShows(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"sdk": {"tools": [{"match": "charge", "verdict": "require_approval", "ignore_args": ["$.note"]}]}}}`)
	first := f.attach(t, "first")
	held := f.begin(t, first.toolCall("charge", `{"amount": 1, "note": "a"}`))
	f.decide(t, &held, gates.Decision{Verdict: journal.GateVerdictApprove})
	first.die()

	second := f.attach(t, "second")
	other := f.begin(t, second.toolCall("charge", `{"amount": 1, "note": "b"}`))
	require.Equal(t, calls.ActionWait, other.Action)
	assert.NotEqual(t, held.Gate.ID, other.Gate.ID)
	c := second.toolCall("charge", `{"note": "a", "amount": 1}`)
	same := f.begin(t, c)
	require.Equal(t, held.Gate.ID, same.Gate.ID)
	assert.Equal(t, calls.ActionExecute, f.claim(t, &same, c).Action)
}

// A tool can read the first value of a repeated key, and a user sees one of them.
func TestAnApprovalIsNotForARepeatedKey(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, mergePolicy(askPolicy))
	held := f.asked(t, "first") // {"pr": 1}
	decideGate(t, f, f.project, held.Gate.ID, gates.Decision{Verdict: journal.GateVerdictApprove})

	_, twice := f.connect(t, &journal.Executor{ID: "second"}).call(`{"pr": 7, "pr": 1}`, nil)
	require.Equal(t, calls.ActionWait, twice.Action)
	assert.NotEqual(t, held.Gate.ID, twice.Gate.ID)
}

// An approval on the divergence gate of a replay stands for the one that the policy asks for, also
// when the replay went live before the call came again.
func TestADivergenceApprovalCountsAfterTheRelease(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, mergePolicy(`"verdict": "require_approval", "when": {"path": "$.pr", "op": "==", "value": 2}`))
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.replay(t, 0)
	first := f.attach(t, "first")
	held := f.begin(t, first.mergeCall(`{"pr": 2}`))
	require.Equal(t, journal.GateKindDivergence, held.Gate.Kind)
	f.decide(t, &held, gates.Decision{Verdict: journal.GateVerdictApprove})
	first.die()
	_, err := calls.ReleaseRun(context.Background(), f.engine, f.project, f.run.ID)
	require.NoError(t, err)

	second := f.attach(t, "second")
	c := second.mergeCall(`{"pr": 2}`)
	answer := f.begin(t, c)
	require.Equal(t, calls.ActionWait, answer.Action)
	require.Equal(t, held.Gate.ID, answer.Gate.ID)
	assert.Equal(t, calls.ActionExecute, f.claim(t, &answer, c).Action)
	next := f.begin(t, second.mergeCall(`{"pr": 2}`))
	require.Equal(t, calls.ActionWait, next.Action)
	assert.Equal(t, journal.GateKindApproval, next.Gate.Kind)
}

// The trace of each call that held the gate shows it: the first one that it was taken over, and the
// next one the decision.
func TestAnAdoptedGateHasASpanUnderEachStep(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, mergePolicy(askPolicy))
	first := f.attach(t, "first")
	held := f.begin(t, merge(first))
	first.die()
	answer := f.begin(t, merge(f.attach(t, "second")))
	require.Equal(t, held.Gate.ID, answer.Gate.ID)
	f.decide(t, &answer, gates.Decision{Verdict: journal.GateVerdictApprove})

	detail := f.detail(t)
	messages := map[string]string{} // by the span of the step
	for _, span := range f.spans(t) {
		if span.ParentSpanID != nil {
			assert.Equal(t, "completed", span.Status)
			messages[*span.ParentSpanID] = *span.StatusMessage
		}
	}
	require.Len(t, detail.Steps, 2)
	assert.Equal(t, map[string]string{
		detail.Steps[0].SpanID: "A later call took this request over.",
		detail.Steps[1].SpanID: "Approved by local",
	}, messages)
}
