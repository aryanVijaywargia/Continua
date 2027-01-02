package calls_test

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// approvalPolicy asks for an approval of each write of the agent, for an hour.
const approvalPolicy = `{"defaults": {"gate_timeout": "1h"}, "servers": {
	"github": {"tools": [{"match": "merge", "verdict": "require_approval"}]},
	"sdk": {"tools": [{"match": "refund|charge", "verdict": "require_approval"}]}}}`

var denyRule = "servers.github.tools[1]"

const denyPolicy = `{"servers": {"github": {"tools": [{"match": "get"}, {"match": "merge", "verdict": "deny"}]},
	"sdk": {"default": {"verdict": "deny"}}}}`

func charge(a *agent) *calls.Call { return a.toolCall("charge", `{"amount": 1}`) }

func withReadHint(c *calls.Call) *calls.Call {
	read := journal.StepEffectRead
	c.EffectHint = &read
	return c
}

func (f *fixture) onlyGate(t *testing.T) journal.Gate {
	t.Helper()
	all := f.detail(t).Gates
	require.Len(t, all, 1, "one call has at most one gate")
	return all[0]
}

func TestThePolicyDeniesACall(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		call func(*agent) *calls.Call
		rule *string
	}{
		"an MCP tool": {call: merge, rule: &denyRule},
		"an SDK tool": {call: charge},
		"an SDK step": {call: refund},
		"a read":      {call: func(a *agent) *calls.Call { return a.readCall(`{}`) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, denyPolicy)
			first := f.attach(t, "first")
			c := tt.call(first)
			for range 2 { // also when the caller sends the begin again
				answer := f.begin(t, c)
				assert.Equal(t, calls.ActionDeny, answer.Action)
				assert.True(t, answer.Recorded)
				assert.Contains(t, answer.Reason, "the policy in Continua denies it")
				assert.Contains(t, answer.Reason, "version 1")
				if tt.rule != nil {
					assert.Contains(t, answer.Reason, *tt.rule)
				}
			}
			steps := f.detail(t).Steps
			require.Len(t, steps, 1)
			assert.Equal(t, journal.StepStatusFailed, steps[0].Status)
			assert.Zero(t, steps[0].Attempt)
			assert.Equal(t, int64(1), *steps[0].PolicyVersion)
			assert.Equal(t, tt.rule, steps[0].PolicyRule)
			spans := f.spans(t)
			require.Len(t, spans, 1)
			assert.Equal(t, "failed", spans[0].Status)
			assert.NotNil(t, spans[0].EndTime)
			first.die()

			// The next pass is denied too, and nothing says that the call ran.
			again := f.begin(t, tt.call(f.attach(t, "second")))
			assert.Equal(t, calls.ActionDeny, again.Action)
			assert.Contains(t, again.Reason, "the policy in Continua denies it")
			assert.Empty(t, f.detail(t).Gates)
		})
	}
}

// One approval runs one call: the next equal call of the same agent waits on a gate of its own. A
// new pass gets the recorded result, which needs no approval.
func TestThePolicyAsksForAnApproval(t *testing.T) {
	t.Parallel()
	for name, call := range map[string]func(*agent) *calls.Call{"an MCP tool": merge, "an SDK tool": charge, "an SDK step": refund} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, approvalPolicy)
			first := f.attach(t, "first")
			c := call(first)
			waiting := f.begin(t, c)
			require.Equal(t, calls.ActionWait, waiting.Action)
			assert.Equal(t, waiting.Gate.ID, f.begin(t, c).Gate.ID, "the begin, sent again")
			gate := f.onlyGate(t)
			assert.Equal(t, journal.GateKindApproval, gate.Kind)
			assert.Equal(t, f.run.ID, gate.OriginRunID)
			assert.Equal(t, int64(1), *gate.PolicyVersion)
			assert.Contains(t, *gate.PolicyRule, ".tools[0]")
			assert.Equal(t, journal.GateTimeoutDeny, gate.OnTimeout)
			assert.WithinDuration(t, gate.RequestedAt.Add(time.Hour), gate.ExpiresAt, time.Second)

			f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
			second := call(first)
			assert.Equal(t, calls.ActionWait, f.begin(t, second).Action, "the approval is for the other call")
			answer := f.claim(t, &waiting, c)
			require.Equal(t, calls.ActionExecute, answer.Action)
			f.complete(t, &answer, c.ClientCallID, `"done"`)
			assert.Equal(t, calls.ActionWait, f.begin(t, second).Action)
			first.die()

			got := f.begin(t, call(f.attach(t, "second")))
			assert.Equal(t, calls.ActionReplay, got.Action)
			assert.Len(t, f.detail(t).Gates, 2)
		})
	}
}

// A gate that nobody decided in time ends its call, however late the caller comes back: with its
// claim, or with its begin again.
func TestAnApprovalThatExpires(t *testing.T) {
	t.Parallel()
	for name, comeBack := range map[string]func(*testing.T, *fixture, *calls.Answer, *calls.Call) calls.Answer{
		"a claim":         func(t *testing.T, f *fixture, a *calls.Answer, c *calls.Call) calls.Answer { return f.claim(t, a, c) },
		"the begin again": func(t *testing.T, f *fixture, _ *calls.Answer, c *calls.Call) calls.Answer { return f.begin(t, c) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				f.usePolicy(t, approvalPolicy)
				first := f.attach(t, "first")
				c := merge(first)
				waiting := f.begin(t, c)
				time.Sleep(time.Hour + time.Minute)
				for range 2 {
					answer := comeBack(t, f, &waiting, c)
					assert.Equal(t, calls.ActionDeny, answer.Action)
					assert.Contains(t, answer.Reason, "nobody approved it in time")
					assert.Equal(t, journal.StepStatusFailed, answer.Step.Status)
				}
				assert.Equal(t, journal.GateStatusExpired, f.onlyGate(t).Status)
				assert.Equal(t, "failed", f.spans(t)[0].Status)
				assert.NotNil(t, f.spans(t)[0].EndTime)
				_, err := gates.Decide(context.Background(), f.engine, f.project, waiting.Gate.ID,
					&gates.Decision{ID: "late", Verdict: journal.GateVerdictApprove, DecidedBy: "local"})
				require.ErrorIs(t, err, journal.ErrGateConflict)
				first.die()

				// A new pass gets the rejection, and no new gate.
				assert.Equal(t, calls.ActionDeny, f.begin(t, merge(f.attach(t, "second"))).Action)
				f.onlyGate(t)
			})
		})
	}
}

// A claim that waits when the time of the gate passes gets the rejection then.
func TestAClaimWaitsUntilTheApprovalExpires(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		f.usePolicy(t, `{"defaults": {"verdict": "require_approval", "gate_timeout": "10s"}}`)
		c := merge(f.attach(t, "shim"))
		waiting := f.begin(t, c)
		answer, err := calls.Claim(context.Background(), f.engine, f.project, f.run.ID, waiting.Step.Seq,
			calls.Claimant{ClientCallID: c.ClientCallID, ExecutorID: c.ExecutorID}, time.Minute)
		require.NoError(t, err)
		assert.Equal(t, calls.ActionDeny, answer.Action)
		assert.Equal(t, journal.StepStatusFailed, answer.Step.Status)
		assert.Equal(t, journal.GateStatusExpired, answer.Gate.Status)
	})
}

func TestAnApprovalThatAllowsOnTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		f.usePolicy(t, `{"servers": {"github": {"default": {"verdict": "require_approval", "gate_timeout": "10s", "on_timeout": "allow"}}}}`)
		c := merge(f.attach(t, "shim"))
		waiting := f.begin(t, c)
		assert.Equal(t, calls.ActionWait, f.claim(t, &waiting, c).Action)
		time.Sleep(11 * time.Second)
		assert.Equal(t, calls.ActionExecute, f.claim(t, &waiting, c).Action)
		gate := f.onlyGate(t)
		assert.Equal(t, journal.GateStatusConsumed, gate.Status)
		assert.Nil(t, gate.PolicyRule, "a default decided")
	})
}

// A session of an agent that can be the same one gets a denial as it is. Nothing ran, so nothing can
// be lost.
func TestADenialForAnAgentThatCanBeTheSame(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, denyPolicy)
	group := "agent"
	attach := func(id string) *agent {
		a := f.attach(t, id)
		require.NoError(t, f.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
			_, err := tx.RegisterExecutor(ctx, &journal.Executor{ID: id, Kind: journal.ExecutorKindShim, Cwd: "/work", CaptureGroup: &group})
			return err
		}))
		return a
	}
	first := attach("first")
	f.begin(t, merge(first))
	first.die()
	answer := f.begin(t, merge(attach("second")))
	assert.Equal(t, calls.ActionDeny, answer.Action)
	assert.Contains(t, answer.Reason, "the policy in Continua denies it")
	assert.NotContains(t, answer.Reason, calls.MakeAgain)
}

// A replay gives a recorded result without an approval. A write that it does not have waits on one
// gate, which has the rule and its time, and a write that the policy denies on none. After the last
// recorded call, the policy decides alone.
func TestVerdictsInAReplay(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"github": {"tools": [
		{"match": "merge", "verdict": "deny", "when": {"path": "$.pr", "op": "==", "value": 13}},
		{"match": "merge", "verdict": "require_approval", "gate_timeout": "1h", "on_timeout": "deny"}]},
		"sdk": {"tools": [{"match": "search", "verdict": "require_approval"}]}}}`)
	recorder := f.attach(t, "recorder")
	c := recorder.mergeCall(`{"pr": 1}`)
	waiting := f.begin(t, c)
	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
	answer := f.claim(t, &waiting, c)
	f.complete(t, &answer, c.ClientCallID, `{"merged": 1}`)
	recorder.die()

	f.replay(t, 0)
	agent := f.attach(t, "agent")
	denied := f.begin(t, agent.mergeCall(`{"pr": 13}`))
	assert.Equal(t, calls.ActionDeny, denied.Action)
	assert.True(t, denied.Step.Diverged)
	assert.Empty(t, f.detail(t).Gates)

	miss := f.begin(t, agent.mergeCall(`{"pr": 2}`))
	require.Equal(t, calls.ActionWait, miss.Action)
	gate := f.onlyGate(t)
	assert.Equal(t, journal.GateKindDivergence, gate.Kind)
	assert.Equal(t, "servers.github.tools[1]", *gate.PolicyRule)
	assert.WithinDuration(t, gate.RequestedAt.Add(time.Hour), gate.ExpiresAt, time.Second)
	f.decide(t, &miss, gates.Decision{Verdict: journal.GateVerdictApprove})

	read := f.begin(t, agent.readCall(`{}`))
	require.Equal(t, calls.ActionWait, read.Action, "a read that misses is live, so the policy decides")
	assert.Equal(t, journal.GateKindApproval, read.Gate.Kind)
	assert.True(t, read.Step.Diverged)

	assert.Equal(t, calls.ActionReplay, f.begin(t, agent.mergeCall(`{"pr": 1}`)).Action)
	extra := f.begin(t, agent.mergeCall(`{"pr": 1}`))
	require.Equal(t, calls.ActionWait, extra.Action)
	assert.Equal(t, journal.GateKindApproval, extra.Gate.Kind)
}

// An armed replay and the policy hold one write with one gate.
func TestVerdictsBesideAnArmedReplay(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"github": {"tools": [
		{"match": "merge", "verdict": "deny", "when": {"path": "$.pr", "op": "==", "value": 13}},
		{"match": "merge", "verdict": "require_approval", "gate_timeout": "30m", "on_timeout": "allow"}]}}}`)
	recorder := f.attach(t, "recorder")
	f.begin(t, recorder.mergeCall(`{"pr": 1}`))
	recorder.die()
	f.fork(t, &calls.Fork{})

	assert.Equal(t, calls.ActionDeny, f.unboundWrite(t, "shim-1", "github", `{"pr": 13}`).Action)
	held := f.unboundWrite(t, "shim-2", "github", `{"pr": 2}`)
	require.Equal(t, calls.ActionWait, held.Action)
	assert.Equal(t, f.run.ID, held.Gate.OriginRunID)
	assert.Equal(t, "servers.github.tools[1]", *held.Gate.PolicyRule)
	assert.Equal(t, journal.GateTimeoutDeny, held.Gate.OnTimeout, "a write that can repeat a recorded one never runs on timeout")
	assert.WithinDuration(t, held.Gate.RequestedAt.Add(24*time.Hour), held.Gate.ExpiresAt, time.Second)
}

// approved runs a call after an approval, and lets its agent die before the result.
func (f *fixture) approved(t *testing.T, a *agent, c *calls.Call) {
	t.Helper()
	waiting := f.begin(t, c)
	require.Equal(t, calls.ActionWait, waiting.Action)
	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
	require.Equal(t, calls.ActionExecute, f.claim(t, &waiting, c).Action)
	a.die()
}

// An approved write that may have run waits on its in_doubt gate alone.
func TestAnApprovedWriteInDoubtHasOneGate(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, approvalPolicy)
	first := f.attach(t, "first")
	f.approved(t, first, merge(first))
	c := merge(f.attach(t, "second"))
	waiting := f.begin(t, c)
	assertInDoubt(t, &waiting, 1)
	assert.Nil(t, waiting.Gate.PolicyRule)
	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
	assert.Equal(t, calls.ActionExecute, f.claim(t, &waiting, c).Action)
	assert.Len(t, f.detail(t).Gates, 2, "the approval, and the gate in doubt")
}

// What runs again with the arguments that a user approved keeps the approval: an idempotent write
// in doubt, and a read.
func TestARetryKeepsItsApproval(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"defaults": {"verdict": "require_approval"}, "servers": {"github": {"tools": [{"match": "merge", "idempotent": true}]}}}`)
	first := f.attach(t, "first")
	read := first.readCall(`{}`)
	waiting := f.begin(t, read)
	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
	require.Equal(t, calls.ActionExecute, f.claim(t, &waiting, read).Action)
	f.approved(t, first, merge(first))

	second := f.attach(t, "second")
	for _, c := range []*calls.Call{second.readCall(`{}`), merge(second)} {
		answer := f.begin(t, c)
		assert.Equal(t, calls.ActionExecute, answer.Action)
		assert.Equal(t, int64(2), answer.Step.Attempt)
	}
	assert.Len(t, f.detail(t).Gates, 2)
}

// An approval is for the arguments that the user saw. A named read with other arguments gets a gate
// of its own, and an idempotent write whose ignored arguments changed waits as one in doubt.
func TestARetryWithOtherArgumentsGetsItsOwnVerdict(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"defaults": {"verdict": "require_approval"}, "servers": {"sdk": {"tools": [
		{"match": "charge", "idempotent": true, "ignore_args": ["$.note"]}]}}}`)
	first := f.attach(t, "first")
	fetch := withReadHint(first.stepCall("fetch", `{"at": 1}`))
	waiting := f.begin(t, fetch)
	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"at": 7}`)})
	require.Equal(t, calls.ActionExecute, f.claim(t, &waiting, fetch).Action)
	f.approved(t, first, first.toolCall("charge", `{"amount": 1, "note": "a"}`))

	second := f.attach(t, "second")
	other := f.begin(t, withReadHint(second.stepCall("fetch", `{"at": 2}`)))
	require.Equal(t, calls.ActionWait, other.Action)
	assert.Equal(t, journal.GateKindApproval, other.Gate.Kind)
	assert.JSONEq(t, `{"at": 2}`, string(other.Gate.Input.Value))
	inDoubt := f.begin(t, second.toolCall("charge", `{"amount": 1, "note": "b"}`))
	assertInDoubt(t, &inDoubt, 2)
}

// The edits of an approval are for the arguments that they changed.
func TestAReadThatRunsAgainWithOtherArgumentsDropsTheEdits(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"sdk": {"tools": [{"match": "fetch", "effect": "read", "verdict": "require_approval",
		"when": {"path": "$.at", "op": "==", "value": 1}}, {"match": "fetch", "effect": "read"}]}}}`)
	first := f.attach(t, "first")
	c := first.stepCall("fetch", `{"at": 1}`)
	waiting := f.begin(t, c)
	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"at": 7}`)})
	assert.JSONEq(t, `{"at": 7}`, string(f.claim(t, &waiting, c).Value))
	first.die()
	again := f.begin(t, f.attach(t, "second").stepCall("fetch", `{"at": 2}`))
	assert.Equal(t, calls.ActionExecute, again.Action)
	assert.JSONEq(t, `{"at": 2}`, string(again.Value))
	assert.Equal(t, "servers.sdk.tools[1]", *again.Step.PolicyRule)
}

// The effect comes from the rule, then from the SDK, then from the hint of a trusted server.
func TestTheEffectOfACall(t *testing.T) {
	t.Parallel()
	const doc = `{"servers": {
		"github": {"tools": [{"match": "get", "effect": "read"}]},
		"trusted": {"trust_annotations": true, "tools": [{"match": "set", "effect": "write"}]},
		"sdk": {"tools": [{"match": "w", "effect": "write"}, {"match": "r", "effect": "read"}]}}}`
	const read, write = journal.StepEffectRead, journal.StepEffectWrite
	for _, tt := range []struct {
		name, server, tool string // no server is an SDK tool
		noPolicy           bool
		hint               journal.StepEffect
		want               journal.StepEffect
	}{
		{name: "a rule", server: "github", tool: "get", want: read},
		{name: "a hint that nobody trusts", server: "github", tool: "list", hint: read, want: write},
		{name: "a hint without a policy", server: "trusted", tool: "list", hint: read, noPolicy: true, want: write},
		{name: "a trusted hint", server: "trusted", tool: "list", hint: read, want: read},
		{name: "a trusted server without a hint", server: "trusted", tool: "list", want: write},
		{name: "a rule over a trusted hint", server: "trusted", tool: "set", hint: read, want: write},
		{name: "a server with the name sdk", server: "sdk", tool: "r", hint: read, want: write},
		{name: "an SDK read", tool: "x", hint: read, want: read},
		{name: "an SDK read without a policy", tool: "x", hint: read, noPolicy: true, want: read},
		{name: "an SDK tool", tool: "x", want: write},
		{name: "a rule over an SDK read", tool: "w", hint: read, want: write},
		{name: "a rule over an SDK write", tool: "r", hint: write, want: read},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			if !tt.noPolicy {
				f.usePolicy(t, doc)
			}
			c := f.attach(t, "agent").toolCall(tt.tool, `{}`)
			if tt.server != "" {
				c.Kind, c.Server = journal.StepKindMCP, &tt.server
			}
			if tt.hint != "" {
				c.EffectHint = &tt.hint
			}
			assert.Equal(t, tt.want, f.begin(t, c).Step.Effect)
		})
	}
}

// A call that ran as a read by the hint of its server, and has no such hint now, may have written.
// So it does not run again by itself.
func TestAReadWhoseHintIsGoneIsInDoubt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"github": {"trust_annotations": true}}}`)
	first := f.attach(t, "first")
	require.Equal(t, calls.ActionExecute, f.begin(t, withReadHint(merge(first))).Action)
	first.die()

	second := f.attach(t, "second")
	assert.Equal(t, calls.ActionExecute, f.begin(t, withReadHint(merge(second))).Action, "a read runs again")
	second.die()

	third := f.begin(t, merge(f.attach(t, "third")))
	assertInDoubt(t, &third, 1)
	assert.Equal(t, journal.StepEffectWrite, f.detail(t).Steps[0].Effect)
}

// A policy that cannot be read fails the calls that need it, and only those.
func TestAnUnreadableVerdictFailsTheCall(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"github": {"tools": [{"match": "merge", "verdict": "ask"}]}}}`)
	agent := f.attach(t, "agent")
	_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, merge(agent))
	require.ErrorIs(t, err, calls.ErrInvalidPolicy)
	assert.ErrorContains(t, err, "servers.github.tools[0].verdict")
	assert.Empty(t, f.detail(t).Steps)
	other, tool := agent.mergeCall(`{"x": 1}`), "close"
	other.Tool = &tool
	assert.Equal(t, calls.ActionExecute, f.begin(t, other).Action)
}

// No rule is for a model call, so no default stops it.
func TestAModelCallHasNoVerdict(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"defaults": {"verdict": "deny"}}`)
	c := f.attach(t, "agent").stepCall("ask", `{}`)
	c.Kind = journal.StepKindModel
	assert.Equal(t, calls.ActionExecute, f.begin(t, c).Action)
}
