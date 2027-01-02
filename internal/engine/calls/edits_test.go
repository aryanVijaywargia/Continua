package calls_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// editPolicy asks for an approval of each merge, and denies the one of pull request 13.
const editPolicy = `{"servers": {"github": {"tools": [
	{"match": "merge", "verdict": "deny", "when": {"path": "$.pr", "op": "==", "value": 13}},
	{"match": "merge", "verdict": "require_approval", "undo": {"tool": "revert", "args": {"pr": "{{args.pr}}"}}}
]}}}`

func edits(args string) gates.Decision {
	return gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(args)}
}

func scoped(scope journal.GateScope) gates.Decision {
	return gates.Decision{Verdict: journal.GateVerdictApprove, Scope: scope}
}

// runApproved makes a call that waits for an approval, decides it, and runs it to its end.
func (f *fixture) runApproved(t *testing.T, c *calls.Call, d gates.Decision) calls.Answer {
	t.Helper()
	waiting := f.begin(t, c)
	require.Equal(t, calls.ActionWait, waiting.Action, waiting.Reason)
	require.Equal(t, journal.GateKindApproval, waiting.Gate.Kind)
	f.decide(t, &waiting, d)
	answer := f.claim(t, &waiting, c)
	require.Equal(t, calls.ActionExecute, answer.Action, answer.Reason)
	f.complete(t, &answer, c.ClientCallID, `{"done": true}`)
	return answer
}

// The step keeps the arguments of the agent with their hash, and has the edited ones as those that
// ran. So an equal call finds the recorded result: of the next agent, and of a fork.
func TestAStepHasTheOriginalAndTheEffectiveArguments(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, editPolicy)
	first := f.attach(t, "first")
	c := first.mergeCall(`{"pr": 9}`)
	hash := *f.begin(t, c).Step.ArgsHash
	answer := f.runApproved(t, c, edits(`{"pr": 8}`))
	assert.JSONEq(t, `{"pr": 8}`, string(answer.Value))

	st := f.detail(t).Steps[0]
	assert.JSONEq(t, `{"pr":9}`, string(st.Input.Value))
	assert.JSONEq(t, `{"pr":8}`, string(st.EffectiveInput.Value))
	assert.Equal(t, hash, *st.ArgsHash)
	assert.JSONEq(t, `{"pr":8}`, string(st.UndoSpec.Args.Value), "the undo is of what ran")
	first.die()

	second := f.attach(t, "second")
	again := f.begin(t, second.mergeCall(`{"pr": 9}`))
	assert.Equal(t, calls.ActionReplay, again.Action)
	assert.NotNil(t, again.Step.EffectiveInput)
	edited := f.begin(t, second.mergeCall(`{"pr": 8}`))
	assert.Equal(t, calls.ActionWait, edited.Action, "nobody approved a call with the edited arguments")
	second.die()

	f.replay(t, 1)
	hit := f.begin(t, f.attach(t, "fork").mergeCall(`{"pr": 9}`))
	assert.Equal(t, calls.ActionReplay, hit.Action)
	assert.JSONEq(t, `{"done":true}`, string(hit.Value))
	require.NotNil(t, hit.Step.EffectiveInput)
	assert.JSONEq(t, `{"pr":8}`, string(hit.Step.EffectiveInput.Value))
}

// An output that a fork puts in the place of the recorded one is not of the edited arguments.
func TestAnOverrideOfAnEditedStepHasNoEdits(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, editPolicy)
	f.runApproved(t, f.attach(t, "first").mergeCall(`{"pr": 9}`), edits(`{"pr": 8}`))
	f.fork(t, &calls.Fork{Overrides: []calls.Override{{Seq: 1, Output: json.RawMessage(`"mine"`)}}})
	hit := f.begin(t, f.attach(t, "fork").mergeCall(`{"pr": 9}`))
	assert.JSONEq(t, `"mine"`, string(hit.Value))
	assert.Nil(t, hit.Step.EffectiveInput)
}

// The agent dies after it claimed an approval with edits. The write may have run, so the next equal
// call waits, and an approval there runs the edited arguments again and never those of the agent.
func TestAnEditedApprovalInDoubt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, editPolicy)
	first := f.attach(t, "first")
	c := first.mergeCall(`{"pr": 9}`)
	waiting := f.begin(t, c)
	f.decide(t, &waiting, edits(`{"pr": 8}`))
	require.Equal(t, calls.ActionExecute, f.claim(t, &waiting, c).Action)
	first.die()

	next := f.attach(t, "second").mergeCall(`{"pr": 9}`)
	inDoubt := f.begin(t, next)
	assertInDoubt(t, &inDoubt, 1)
	assert.JSONEq(t, `{"pr": 8}`, string(f.gateOf(t, &inDoubt).Input.Value))
	f.decide(t, &inDoubt, gates.Decision{Verdict: journal.GateVerdictApprove})
	answer := f.claim(t, &inDoubt, next)
	require.Equal(t, calls.ActionExecute, answer.Action)
	assert.JSONEq(t, `{"pr": 8}`, string(answer.Value))
	st := f.complete(t, &answer, next.ClientCallID, `{}`)
	assert.JSONEq(t, `{"pr":8}`, string(st.UndoSpec.Args.Value))
}

// An idempotent call that broke off runs again with no gate, and with the edits of its approval.
func TestAnIdempotentCallRunsAgainWithTheEdits(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"github": {"tools": [{"match": "merge", "verdict": "require_approval", "idempotent": true}]}}}`)
	first := f.attach(t, "first")
	c := first.mergeCall(`{"pr": 9}`)
	waiting := f.begin(t, c)
	f.decide(t, &waiting, edits(`{"pr": 8}`))
	require.Equal(t, calls.ActionExecute, f.claim(t, &waiting, c).Action)
	first.die()
	again := f.begin(t, f.attach(t, "second").mergeCall(`{"pr": 9}`))
	require.Equal(t, calls.ActionExecute, again.Action)
	assert.JSONEq(t, `{"pr": 8}`, string(again.Value))
	assert.NotNil(t, again.Step.EffectiveInput)
}

// An approval lets nothing run that the policy denies, also with edits: the decision is refused, and
// the gate still waits.
func TestEditsThatThePolicyDenies(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, editPolicy)
	c := f.attach(t, "agent").mergeCall(`{"pr": 9}`)
	waiting := f.begin(t, c)
	d := edits(`{"pr": 13}`)
	d.ID, d.DecidedBy = "d", "local"
	_, err := gates.Decide(context.Background(), f.engine, f.project, waiting.Gate.ID, &d)
	require.ErrorIs(t, err, gates.ErrInvalidDecision)
	assert.ErrorContains(t, err, "servers.github.tools[0], version 1")
	assert.Equal(t, journal.GateStatusPending, f.gateOf(t, &waiting).Status)
	f.decide(t, &waiting, edits(`{"pr": 8}`))
	assert.Equal(t, calls.ActionExecute, f.claim(t, &waiting, c).Action)
}

// A call of a run with a later policy takes the decision over. That policy denies the edited
// arguments, so neither these nor those of the agent run.
func TestEditsThatALaterPolicyDenies(t *testing.T) {
	t.Parallel()
	for name, rule := range map[string]string{
		"asks for an approval": `{"match": "merge", "verdict": "require_approval"}`,
		"allows the call":      `{"match": "merge"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, mergePolicy(askPolicy))
			held := f.asked(t, "first")
			decideGate(t, f, f.project, held.Gate.ID, edits(`{"pr": 2}`))
			f.usePolicy(t, `{"servers": {"github": {"tools": [
				{"match": "merge", "verdict": "deny", "when": {"path": "$.pr", "op": "==", "value": 2}}, `+rule+`]}}}`)
			c := f.connect(t, &journal.Executor{ID: "second"})
			call, answer := c.held(`{"pr": 1}`)
			require.Equal(t, held.Gate.ID, answer.Gate.ID)
			for range 2 {
				denied, err := c.claim(call, &answer)
				require.NoError(t, err)
				assert.Equal(t, calls.ActionDeny, denied.Action)
				assert.Contains(t, denied.Reason, "a person edited its arguments, and the policy in Continua denies the edited ones")
			}
			st := f.step(t, f.project, &answer)
			assert.Equal(t, journal.StepStatusFailed, st.Status)
			assert.Zero(t, st.Attempt)

			_, next := c.call(`{"pr": 1}`, nil)
			if next.Action == calls.ActionWait {
				assert.NotEqual(t, held.Gate.ID, next.Gate.ID)
			}
		})
	}
}

// A read whose edited arguments make a write is a write: it never runs again in silence.
func TestAnEditThatMakesAReadAWrite(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		edited string
		want   journal.StepEffect
	}{{`{"dry": false}`, journal.StepEffectWrite}, {`{"dry": true, "n": 1}`, journal.StepEffectRead}} {
		f := newFixture(t, shortGrace)
		f.usePolicy(t, `{"servers": {"github": {"tools": [
			{"match": "merge", "verdict": "require_approval", "effect": "read", "when": {"path": "$.dry", "op": "==", "value": true}},
			{"match": "merge", "verdict": "require_approval"}]}}}`)
		c := f.attach(t, "agent").mergeCall(`{"dry": true}`)
		waiting := f.begin(t, c)
		require.Equal(t, journal.StepEffectRead, waiting.Step.Effect)
		f.decide(t, &waiting, edits(tt.edited))
		assert.Equal(t, tt.want, f.claim(t, &waiting, c).Step.Effect, tt.edited)
	}
}

// An approval for the run and the arguments lets the next equal call run with no gate, and no other
// one.
func TestAnApprovalForTheRunCoversEqualCalls(t *testing.T) {
	t.Parallel()
	for name, call := range map[string]func(a *agent, n string) *calls.Call{
		"an MCP tool": func(a *agent, n string) *calls.Call { return a.mergeCall(`{"pr": ` + n + `}`) },
		"an SDK tool": func(a *agent, n string) *calls.Call { return a.toolCall("charge", `{"amount": `+n+`}`) },
		"an SDK step": func(a *agent, n string) *calls.Call { return a.stepCall("refund", `{"amount": `+n+`}`) },
	} {
		for _, scope := range []journal.GateScope{journal.GateScopeOnce, journal.GateScopeRunToolArgs, journal.GateScopeRunTool} {
			t.Run(name+" "+string(scope), func(t *testing.T) {
				t.Parallel()
				f := newFixture(t, shortGrace)
				f.usePolicy(t, approvalPolicy)
				agent := f.attach(t, "agent")
				first := f.runApproved(t, call(agent, "1"), scoped(scope))

				action := func(covered bool) calls.Action {
					if covered {
						return calls.ActionExecute
					}
					return calls.ActionWait
				}
				second := f.begin(t, call(agent, "1"))
				assert.Equal(t, action(scope != journal.GateScopeOnce), second.Action)
				other := f.begin(t, call(agent, "2"))
				assert.Equal(t, action(scope == journal.GateScopeRunTool), other.Action)
				if second.Action == calls.ActionExecute {
					assert.Nil(t, second.Step.GateID)
					assert.Contains(t, f.spanMetadata(t, second.Step.SpanID), first.Step.GateID.String(), "the span names the approval")
				}
			})
		}
	}
}

func (f *fixture) spanMetadata(t *testing.T, id string) string {
	t.Helper()
	spans := f.spans(t)
	i := slices.IndexFunc(spans, func(s store.SpanSummary) bool { return s.SpanID == id })
	require.GreaterOrEqual(t, i, 0)
	payload, err := f.db.GetSpanPayload(context.Background(), store.BoundScope(f.project), f.run.TraceID, spans[i].ID)
	require.NoError(t, err)
	return string(payload.Metadata)
}

// The approval stays for the run when the agent starts again in it.
func TestAnApprovalForTheRunOutlivesTheAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, approvalPolicy)
	first := f.attach(t, "first")
	f.runApproved(t, merge(first), scoped(journal.GateScopeRunToolArgs))
	first.die()
	second := f.attach(t, "second")
	require.Equal(t, calls.ActionReplay, f.begin(t, merge(second)).Action)
	assert.Equal(t, calls.ActionExecute, f.begin(t, merge(second)).Action)
}

// An approval for the run covers nothing in another run: not in a fork of it, and not in the run of
// a call that takes the decision over.
func TestAnApprovalForTheRunIsForNoOtherRun(t *testing.T) {
	t.Parallel()
	t.Run("a new run", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, approvalPolicy)
		f.runApproved(t, merge(f.attach(t, "agent")), scoped(journal.GateScopeRunTool))
		_, other := f.connect(t, &journal.Executor{ID: "other"}).held(`{"pr": 1}`)
		assert.Equal(t, journal.GateStatusPending, other.Gate.Status)
	})
	t.Run("a fork", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, approvalPolicy)
		f.runApproved(t, merge(f.attach(t, "agent")), scoped(journal.GateScopeRunTool))
		f.replay(t, 0)
		fork := f.attach(t, "fork")
		require.Equal(t, calls.ActionReplay, f.begin(t, merge(fork)).Action)
		assert.Equal(t, calls.ActionWait, f.begin(t, merge(fork)).Action)
	})
	t.Run("a decision that moves", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, mergePolicy(askPolicy))
		held := f.asked(t, "first")
		decideGate(t, f, f.project, held.Gate.ID, scoped(journal.GateScopeRunToolArgs))
		c := f.connect(t, &journal.Executor{ID: "second"})
		call, answer := c.held(`{"pr": 1}`)
		require.Equal(t, held.Gate.ID, answer.Gate.ID)
		assert.Equal(t, journal.GateScopeOnce, f.gateOf(t, &answer).Decision.Scope)
		claimed, err := c.claim(call, &answer)
		require.NoError(t, err)
		require.Equal(t, calls.ActionExecute, claimed.Action)
		c.end(call, &claimed, calls.Completion{Result: json.RawMessage(`{}`)})
		_, next := c.held(`{"pr": 1}`)
		assert.NotEqual(t, held.Gate.ID, next.Gate.ID)
	})
	t.Run("a decision that stays", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, approvalPolicy)
		agent := f.attach(t, "agent")
		c := merge(agent)
		waiting := f.begin(t, c)
		f.decide(t, &waiting, scoped(journal.GateScopeRunToolArgs))
		f.giveUp(t, waiting.Step.Seq, c)
		f.runTaken(t, merge(agent), waiting.Gate.ID)
		assert.Equal(t, calls.ActionExecute, f.begin(t, merge(agent)).Action)
	})
}

// runTaken makes a call that takes over the decided gate, and runs it.
func (f *fixture) runTaken(t *testing.T, c *calls.Call, gate uuid.UUID) {
	t.Helper()
	answer := f.begin(t, c)
	require.Equal(t, gate, answer.Gate.ID)
	claimed := f.claim(t, &answer, c)
	require.Equal(t, calls.ActionExecute, claimed.Action)
	f.complete(t, &claimed, c.ClientCallID, `{}`)
}

// An approval for the run stands only for the approval of the policy. A write in doubt, and what the
// replay of a run holds, still wait, and another rule asks for itself.
func TestAnApprovalForTheRunSkipsNoOtherGate(t *testing.T) {
	t.Parallel()
	t.Run("a write in doubt", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, approvalPolicy)
		first := f.attach(t, "first")
		f.runApproved(t, merge(first), scoped(journal.GateScopeRunTool))
		require.Equal(t, calls.ActionExecute, f.begin(t, merge(first)).Action)
		first.die()
		second := f.attach(t, "second")
		require.Equal(t, calls.ActionReplay, f.begin(t, merge(second)).Action)
		inDoubt := f.begin(t, merge(second))
		assertInDoubt(t, &inDoubt, 2)
	})
	t.Run("a divergence", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, approvalPolicy)
		recorder := f.attach(t, "recorder")
		f.runApproved(t, recorder.mergeCall(`{"pr": 5}`), gates.Decision{Verdict: journal.GateVerdictApprove})
		f.replay(t, 0)
		agent := f.attach(t, "agent")
		c := agent.mergeCall(`{"pr": 6}`)
		waiting := f.begin(t, c)
		require.Equal(t, journal.GateKindDivergence, waiting.Gate.Kind)
		d := scoped(journal.GateScopeRunToolArgs)
		d.ID, d.DecidedBy = "d", "local"
		_, err := gates.Decide(context.Background(), f.engine, f.project, waiting.Gate.ID, &d)
		assert.ErrorIs(t, err, gates.ErrInvalidDecision)
	})
	t.Run("an armed replay", func(t *testing.T) {
		t.Parallel()
		f, _ := heldFixture(t)
		f.usePolicy(t, approvalPolicy)
		c := f.connect(t, &journal.Executor{ID: "agent"})
		call, held := c.held(`{"pr": 1}`)
		require.NotEqual(t, held.Gate.RunID, held.Gate.OriginRunID)
		decideGate(t, f, f.project, held.Gate.ID, scoped(journal.GateScopeRunToolArgs))
		claimed, err := c.claim(call, &held)
		require.NoError(t, err)
		c.end(call, &claimed, calls.Completion{Result: json.RawMessage(`{}`)})
		_, next := c.held(`{"pr": 1}`)
		assert.NotEqual(t, held.Gate.ID, next.Gate.ID)
	})
	t.Run("another rule", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, `{"servers": {"github": {"tools": [
			{"match": "merge", "verdict": "deny", "when": {"path": "$.pr", "op": "==", "value": 13}},
			{"match": "merge", "verdict": "require_approval", "when": {"path": "$.pr", "op": "==", "value": 7}},
			{"match": "merge", "verdict": "require_approval"}]}}}`)
		agent := f.attach(t, "agent")
		f.runApproved(t, merge(agent), scoped(journal.GateScopeRunTool))
		assert.Equal(t, calls.ActionExecute, f.begin(t, agent.mergeCall(`{"pr": 2}`)).Action)
		assert.Equal(t, calls.ActionWait, f.begin(t, agent.mergeCall(`{"pr": 7}`)).Action)
		assert.Equal(t, calls.ActionDeny, f.begin(t, agent.mergeCall(`{"pr": 13}`)).Action)
	})
	t.Run("a rule that nobody can evaluate", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, `{"servers": {"github": {"tools": [
			{"match": "merge", "verdict": "require_approval", "when": {"path": "$.amount", "op": ">", "value": 1000}},
			{"match": "merge", "verdict": "require_approval"}]}}}`)
		agent := f.attach(t, "agent")
		f.runApproved(t, agent.mergeCall(`{"amount": 5}`), scoped(journal.GateScopeRunTool))
		assert.Equal(t, calls.ActionExecute, f.begin(t, agent.mergeCall(`{"amount": 6}`)).Action)
		assert.Equal(t, calls.ActionWait, f.begin(t, agent.mergeCall(`{"amount": 5000}`)).Action)
		assert.Equal(t, calls.ActionWait, f.begin(t, agent.mergeCall(`{"amount": 5, "amount": 5000}`)).Action)
		// The rule for large amounts can be for this one: the tool may read the text as a number.
		text := agent.mergeCall(`{"amount": "5000"}`)
		waiting := f.begin(t, text)
		require.Equal(t, calls.ActionWait, waiting.Action)
		// An approval of exactly these arguments still covers the same ones.
		f.decide(t, &waiting, scoped(journal.GateScopeRunToolArgs))
		claimed := f.claim(t, &waiting, text)
		f.complete(t, &claimed, text.ClientCallID, `{}`)
		assert.Equal(t, calls.ActionExecute, f.begin(t, agent.mergeCall(`{"amount": "5000"}`)).Action)
	})
	t.Run("arguments that the hash leaves out", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, `{"servers": {"sdk": {"tools": [{"match": "charge", "verdict": "require_approval", "ignore_args": ["$.note"]}]}}}`)
		agent := f.attach(t, "agent")
		f.runApproved(t, agent.toolCall("charge", `{"amount": 1, "note": "a"}`), scoped(journal.GateScopeRunToolArgs))
		assert.Equal(t, calls.ActionExecute, f.begin(t, agent.toolCall("charge", `{"amount": 1, "note": "a"}`)).Action)
		assert.Equal(t, calls.ActionWait, f.begin(t, agent.toolCall("charge", `{"amount": 1, "note": "b"}`)).Action)
	})
}

// Two servers can have one name. The approval is for the one that the user saw, also after an agent
// with the other one got the recorded result of the approved call.
func TestAnApprovalForTheRunIsForOneUpstream(t *testing.T) {
	t.Parallel()
	for _, taken := range []bool{false, true} {
		f := newFixture(t, shortGrace)
		f.usePolicy(t, approvalPolicy)
		first := f.attach(t, "first")
		f.runApproved(t, merge(first), scoped(journal.GateScopeRunTool))
		other := f.attach(t, "other")
		require.NoError(t, f.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
			_, err := tx.RegisterExecutor(ctx, &journal.Executor{ID: other.id, Kind: journal.ExecutorKindShim, Cwd: "/other"})
			return err
		}))
		if taken {
			first.die()
			require.Equal(t, calls.ActionReplay, f.begin(t, merge(other)).Action)
		}
		assert.Equal(t, calls.ActionWait, f.begin(t, merge(other)).Action, "taken: %v", taken)
		if !taken {
			assert.Equal(t, calls.ActionExecute, f.begin(t, merge(first)).Action)
		}
	}
}
