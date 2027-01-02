package calls_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// undoPolicy undoes github/merge and the SDK tool and step charge with their number and result.
const undoPolicy = `{"servers": {
	"github": {"tools": [{"match": "merge", "idempotent": true, "undo":
		{"tool": "revert", "args": {"pr": "{{args.pr}}", "sha": "{{result.sha}}"}}}]},
	"sdk": {"tools": [{"match": "charge|search", "undo":
		{"tool": "refund", "server": "bank", "args": {"id": "{{result.id}}", "of": "{{args.pr}}"}, "idempotent": true}}]}
}}`

const merged = `{"content": [], "structuredContent": {"sha": "abc"}}`

func requireNoUndo(t *testing.T, st *journal.Step) {
	t.Helper()
	assert.Equal(t, journal.UndoStateNone, st.UndoState)
	assert.Nil(t, st.UndoSpec)
}

// The undo of a write is filled when the write completes, from the policy version of its run. A
// policy that is stored later changes nothing: not the stored undo, and not that of the next
// write of the run (#601).
func TestALaterPolicyDoesNotChangeAnUndo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, undoPolicy)
	shim := f.attach(t, "shim")
	first := shim.mergeCall(`{"pr": 9007199254740993}`)
	stored := f.record(t, first, merged)
	require.NotNil(t, stored.UndoSpec)
	require.NotNil(t, stored.UndoSpec.Args)
	args := `{"pr":9007199254740993,"sha":"abc"}`
	assert.Equal(t, journal.UndoStateAvailable, stored.UndoState)
	assert.Equal(t, journal.UndoSpec{
		Server: "github", Tool: "revert", Args: &journal.PayloadRef{Value: json.RawMessage(args), Size: int64(len(args))},
		Idempotent: false, PolicyVersion: 1, PolicyRule: "servers.github.tools[0]",
	}, *stored.UndoSpec, "idempotent is false when the undo does not say it, also for an idempotent tool")

	require.NoError(t, f.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(`{"servers": {"github": {"tools": [{"match": "merge", "undo": "irreversible"}]}}}`))
		return err
	}))
	// The same completion again, with another result.
	answer := f.begin(t, first)
	assert.Equal(t, stored, f.complete(t, &answer, first.ClientCallID, `{"structuredContent": {"sha": "other"}}`))
	next := f.record(t, shim.mergeCall(`{"pr": 2}`), merged)
	assert.Equal(t, journal.UndoStateAvailable, next.UndoState)
	assert.Equal(t, int64(1), next.UndoSpec.PolicyVersion)
	assert.Equal(t, stored, f.detail(t).Steps[0])
}

// Which completed steps get an undo.
func TestTheUndoOfACompletion(t *testing.T) {
	t.Parallel()
	merge := func(a *agent) *calls.Call { return a.mergeCall(`{"pr":1}`) }
	failure := "connection refused"
	for _, tt := range []struct {
		name string
		call func(*agent) *calls.Call
		end  calls.Completion
		want journal.UndoState
		// args are the arguments of the undo, and reason a part of why there are none.
		args, reason string
		idempotent   bool
	}{
		{name: "an MCP tool", call: merge, end: calls.Completion{Result: json.RawMessage(merged)}, want: journal.UndoStateAvailable, args: `{"pr":1,"sha":"abc"}`},
		{
			name: "an SDK tool", call: func(a *agent) *calls.Call { return a.toolCall("charge", `{"pr":1}`) }, idempotent: true,
			end: calls.Completion{Result: json.RawMessage(`{"id":7}`)}, want: journal.UndoStateAvailable, args: `{"id":7,"of":1}`,
		},
		{
			name: "an SDK step", call: func(a *agent) *calls.Call { return a.stepCall("charge", `{"pr":1}`) }, idempotent: true,
			end: calls.Completion{Result: json.RawMessage(`{"id":7}`)}, want: journal.UndoStateAvailable, args: `{"id":7,"of":1}`,
		},
		{name: "a result without the value", call: merge, end: calls.Completion{Result: json.RawMessage(`{"content":[]}`)}, want: journal.UndoStateManual, reason: "{{result.sha}}"},
		{name: "an error result", call: merge, end: calls.Completion{Result: json.RawMessage(merged), IsError: true}, want: journal.UndoStateManual, reason: "reported an error"},
		{name: "a failed call", call: merge, end: calls.Completion{Error: &failure}, want: journal.UndoStateNone},
		{name: "a read", call: func(a *agent) *calls.Call { return a.readCall(`{"pr":1}`) }, end: calls.Completion{Result: json.RawMessage(`{"id":7}`)}, want: journal.UndoStateNone},
		{name: "a tool without a rule", call: func(a *agent) *calls.Call { return a.toolCall("merge", `{"pr":1}`) }, end: calls.Completion{Result: json.RawMessage(merged)}, want: journal.UndoStateNone},
		{
			name: "an MCP server named sdk", end: calls.Completion{Result: json.RawMessage(`{"structuredContent":{"id":7}}`)}, want: journal.UndoStateNone,
			call: func(a *agent) *calls.Call {
				c, server, tool := a.mergeCall(`{"pr":1}`), "sdk", "charge"
				c.Server, c.Tool = &server, &tool
				return c
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, undoPolicy)
			c := tt.call(f.attach(t, "shim"))
			answer := f.begin(t, c)
			requireNoUndo(t, &answer.Step)
			tt.end.ClientCallID = c.ClientCallID
			st, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq, &tt.end)
			require.NoError(t, err)
			if tt.want == journal.UndoStateNone {
				requireNoUndo(t, &st)
				return
			}
			require.NotNil(t, st.UndoSpec)
			assert.Equal(t, tt.want, st.UndoState)
			assert.Equal(t, tt.idempotent, st.UndoSpec.Idempotent)
			if tt.reason != "" {
				assert.Contains(t, st.UndoSpec.Reason, tt.reason)
				assert.Nil(t, st.UndoSpec.Args)
				return
			}
			require.NotNil(t, st.UndoSpec.Args)
			assert.Equal(t, tt.args, string(st.UndoSpec.Args.Value))
		})
	}
}

// A step that did not go upstream, and one that serves a recorded result, have nothing to undo.
func TestStepsWithoutAnEffectHaveNoUndo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, undoPolicy)
	shim := f.attach(t, "shim-1")
	abandoned := f.abandon(t, shim.mergeCall(`{"pr": 1}`))
	requireNoUndo(t, &abandoned)
	recorded := f.record(t, shim.mergeCall(`{"pr": 2}`), merged)
	shim.die()

	// A later pass that gets the result of the step does not change its undo.
	resumed := f.begin(t, f.attach(t, "shim-2").mergeCall(`{"pr": 2}`))
	require.Equal(t, calls.ActionReplay, resumed.Action)
	assert.Equal(t, recorded.UndoSpec, resumed.Step.UndoSpec)

	f.replay(t, 0)
	replayed := f.begin(t, f.attach(t, "agent").mergeCall(`{"pr": 2}`))
	require.Equal(t, calls.ActionReplay, replayed.Action)
	assert.Equal(t, journal.StepStatusReplayed, replayed.Step.Status)
	requireNoUndo(t, &replayed.Step)
}

// A write in doubt has no undo until its outcome is known: its late result, or the result of
// the call that ran it again. The undo is that of the run that completed it.
func TestTheUndoOfAWriteInDoubt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, undoPolicy)
	shim := f.attach(t, "shim-1")
	broke := "the stream broke"
	lose := func(c *calls.Call) calls.Answer {
		answer := f.begin(t, c)
		st, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
			&calls.Completion{ClientCallID: c.ClientCallID, Error: &broke, OutcomeUnknown: true})
		require.NoError(t, err)
		assert.Equal(t, journal.StepStatusInDoubt, st.Status)
		requireNoUndo(t, &st)
		return answer
	}
	late, again := shim.mergeCall(`{"pr": 1}`), shim.mergeCall(`{"pr": 2}`)
	lateAnswer, againAnswer := lose(late), lose(again)

	st := f.complete(t, &lateAnswer, late.ClientCallID, merged)
	require.NotNil(t, st.UndoSpec)
	assert.Equal(t, `{"pr":1,"sha":"abc"}`, string(st.UndoSpec.Args.Value))

	// The policy says that the tool is idempotent, so the next call runs the step again.
	retry := shim.mergeCall(`{"pr": 2}`)
	answer := f.begin(t, retry)
	require.Equal(t, calls.ActionExecute, answer.Action)
	require.Equal(t, againAnswer.Step.Seq, answer.Step.Seq)
	requireNoUndo(t, &answer.Step)
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
		&calls.Completion{ClientCallID: again.ClientCallID, Result: json.RawMessage(merged)})
	require.ErrorIs(t, err, calls.ErrNotHeld, "the call that lost the step")
	st = f.complete(t, &answer, retry.ClientCallID, `{"structuredContent": {"sha": "def"}}`)
	require.NotNil(t, st.UndoSpec)
	assert.Equal(t, `{"pr":2,"sha":"def"}`, string(st.UndoSpec.Args.Value))
}

// A named step that a later pass ran again with other arguments undoes what that pass sent.
func TestTheUndoOfAStepThatRanAgainWithOtherArguments(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, undoPolicy)
	first := f.attach(t, "sdk-1")
	read, write := journal.StepEffectRead, journal.StepEffectWrite
	c := first.stepCall("charge", `{"pr":1}`)
	c.EffectHint = &read
	f.begin(t, c)
	first.die()

	c = f.attach(t, "sdk-2").stepCall("charge", `{"pr":2}`)
	c.EffectHint = &write
	st := f.record(t, c, `{"id":7}`)
	assert.Equal(t, int64(2), st.Attempt)
	require.NotNil(t, st.UndoSpec)
	assert.Equal(t, `{"id":7,"of":2}`, string(st.UndoSpec.Args.Value))
}

// doubtPolicy has the undo of undoPolicy for a tool that is not idempotent, so a write in doubt
// waits for a decision.
const doubtPolicy = `{"servers": {"github": {"tools": [
	{"match": "merge", "undo": {"tool": "revert", "args": {"pr": "{{args.pr}}", "sha": "{{result.sha}}"}}}
]}}}`

// The undo of a call that a user approved with edits is for the edited arguments: those went
// upstream. They stay the arguments of the call when it was lost, and a user approves it again.
func TestTheUndoUsesTheEditedArguments(t *testing.T) {
	t.Parallel()
	for _, lost := range []bool{false, true} {
		f := newFixture(t, shortGrace)
		f.usePolicy(t, doubtPolicy)
		f.record(t, f.attach(t, "recorder").mergeCall(`{"pr":1}`), merged)
		f.replay(t, 0)
		agent := f.attach(t, "agent")
		c := agent.mergeCall(`{"pr":9}`)
		answer := f.begin(t, c)
		f.decide(t, &answer, gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr":5}`)})
		answer = f.claim(t, &answer, c)
		if lost {
			agent.die()
			c = f.attach(t, "next").mergeCall(`{"pr":9}`)
			answer = f.begin(t, c)
			f.decide(t, &answer, gates.Decision{Verdict: journal.GateVerdictApprove})
			answer = f.claim(t, &answer, c)
		}
		assert.JSONEq(t, `{"pr":5}`, string(answer.Value))
		st := f.complete(t, &answer, c.ClientCallID, merged)
		require.NotNil(t, st.UndoSpec)
		assert.Equal(t, `{"pr":5,"sha":"abc"}`, string(st.UndoSpec.Args.Value))
	}
}

// A result that a user supplies for a write in doubt says that the write ran, so its undo is
// stored. The decision can come before the claim, or while the claim waits.
func TestASuppliedResultOfAWriteInDoubtStoresTheUndo(t *testing.T) {
	t.Parallel()
	supply := gates.Decision{Verdict: journal.GateVerdictSupplyResult, Result: json.RawMessage(merged)}
	for _, waits := range []bool{false, true} {
		for _, policy := range []bool{true, false} {
			f := newFixture(t, shortGrace)
			if policy {
				f.usePolicy(t, doubtPolicy)
			}
			_, c, waiting := f.inDoubt(t, merge)
			var answer calls.Answer
			if waits {
				claimed := make(chan error, 1)
				go func() {
					var err error
					answer, err = calls.Claim(context.Background(), f.engine, f.project, f.run.ID, waiting.Step.Seq,
						calls.Claimant{ClientCallID: c.ClientCallID, ExecutorID: c.ExecutorID}, 10*time.Second)
					claimed <- err
				}()
				f.decide(t, &waiting, supply)
				require.NoError(t, <-claimed)
			} else {
				f.decide(t, &waiting, supply)
				answer = f.claim(t, &waiting, c)
			}
			assert.Equal(t, calls.ActionReplay, answer.Action)
			assert.Equal(t, journal.StepStatusCompleted, answer.Step.Status)
			if !policy {
				requireNoUndo(t, &answer.Step)
				continue
			}
			assert.Equal(t, journal.UndoStateAvailable, answer.Step.UndoState)
			require.NotNil(t, answer.Step.UndoSpec)
			assert.Equal(t, `{"pr":1,"sha":"abc"}`, string(answer.Step.UndoSpec.Args.Value))
		}
	}
}

// The step of a divergence gate did not run, so its supplied or recorded result has no undo.
func TestADecidedResultOfACallThatDidNotRunHasNoUndo(t *testing.T) {
	t.Parallel()
	first := int64(1)
	for _, decision := range []gates.Decision{
		{Verdict: journal.GateVerdictSupplyResult, Result: json.RawMessage(merged)},
		{Verdict: journal.GateVerdictUseRecorded, CandidateSeq: &first},
	} {
		f := newFixture(t, shortGrace)
		f.usePolicy(t, doubtPolicy)
		f.record(t, f.attach(t, "recorder").mergeCall(`{"pr":1}`), merged)
		f.replay(t, 0)
		c := f.attach(t, "agent").mergeCall(`{"pr":9}`)
		waiting := f.begin(t, c)
		f.decide(t, &waiting, decision)
		answer := f.claim(t, &waiting, c)
		assert.Equal(t, calls.ActionReplay, answer.Action)
		requireNoUndo(t, &answer.Step)
	}
}

// Large arguments of an undo are stored by hash, and retention keeps them while their step is
// there. A result over the limit of the journal still fills the undo: the caller sent all of it.
func TestTheUndoOfLargeValues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, undoPolicy)
	shim := f.attach(t, "shim")
	sha := strings.Repeat("s", journal.InlineLimit)
	st := f.record(t, shim.mergeCall(`{"pr":1}`), `{"structuredContent":{"sha":"`+sha+`"}}`)
	require.NotNil(t, st.UndoSpec)
	require.NotEmpty(t, st.UndoSpec.Args.SHA256)
	assert.NotEqual(t, st.Output.SHA256, st.UndoSpec.Args.SHA256)

	reads, err := f.engine.Journal(ctx)
	require.NoError(t, err)
	_, err = reads.DeleteUnreferencedPayloads(ctx)
	require.NoError(t, err)
	args, err := reads.Value(ctx, *st.UndoSpec.Args)
	require.NoError(t, err)
	assert.Equal(t, `{"pr":1,"sha":"`+sha+`"}`, string(args))

	huge := strings.Repeat("x", journal.MaxPayloadBytes)
	st = f.record(t, shim.mergeCall(`{"pr":2}`), `{"log":"`+huge+`","structuredContent":{"sha":"abc"}}`)
	assert.True(t, st.Output.Truncated)
	require.NotNil(t, st.UndoSpec)
	assert.Equal(t, `{"pr":2,"sha":"abc"}`, string(st.UndoSpec.Args.Value))
	st = f.record(t, shim.mergeCall(`{"pr":3}`), `{"structuredContent":{"sha":"`+huge+`"}}`)
	assert.Equal(t, journal.StepStatusCompleted, st.Status)
	assert.Equal(t, journal.UndoStateManual, st.UndoState)
	assert.Contains(t, st.UndoSpec.Reason, "over 8 MiB")
}

// SQLite's JSON functions refuse JSON that nests deeper than 1000 levels, and Go reads 10000. Such
// a value is stored by hash, so it fails neither the begin nor the completion.
func TestDeepValues(t *testing.T) {
	t.Parallel()
	for _, depth := range []int{400, 996, 1000, 1200, 9000} {
		tree := `{"tree":` + strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth) + `}`
		text, err := json.Marshal(tree)
		require.NoError(t, err)
		for name, result := range map[string]string{
			"structured": `{"structuredContent":` + tree + `}`,
			"text":       `{"content":[{"type":"text","text":` + string(text) + `}]}`,
		} {
			for _, undo := range []string{``, `, "undo": {"tool": "put", "args": {"tree": "{{result.tree}}"}}`} {
				t.Run(fmt.Sprintf("%d levels, %s, undo %t", depth, name, undo != ""), func(t *testing.T) {
					t.Parallel()
					f := newFixture(t, shortGrace)
					f.usePolicy(t, `{"servers": {"github": {"tools": [{"match": "merge"`+undo+`}]}}}`)
					c := f.attach(t, "shim").mergeCall(tree)
					st := f.record(t, c, result)
					assert.Equal(t, journal.StepStatusCompleted, st.Status)
					assert.Equal(t, st, f.detail(t).Steps[0])
					assert.Equal(t, result, string(f.begin(t, c).Value))
					if undo == "" {
						requireNoUndo(t, &st)
						return
					}
					require.Equal(t, journal.UndoStateAvailable, st.UndoState)
					reads, err := f.engine.Journal(context.Background())
					require.NoError(t, err)
					_, err = reads.DeleteUnreferencedPayloads(context.Background())
					require.NoError(t, err)
					args, err := reads.Value(context.Background(), *st.UndoSpec.Args)
					require.NoError(t, err)
					assert.Equal(t, tree, string(args))
				})
			}
		}
	}
}

// A completion stores its result also when the undo cannot be read, and a user then undoes the
// step by hand.
func TestAnUndoThatCannotBeReadFailsNoCompletion(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ policy, broken, reason string }{
		"a bad template": {
			policy: `{"servers": {"github": {"tools": [{"match": "merge", "undo": {"tool": "revert", "args": {"a": "{{b}}"}}}]}}}`,
			reason: "cannot read the undo of the policy rule",
		},
		"an unreadable document":        {policy: undoPolicy, broken: `UPDATE engine_policy SET doc = '{"version": 2}'`, reason: "could not read what the policy says"},
		"a policy version that is gone": {policy: undoPolicy, broken: `DELETE FROM engine_policy`, reason: "could not read what the policy says"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, tt.policy)
			c := f.attach(t, "shim").mergeCall(`{"pr":1}`)
			answer := f.begin(t, c)
			if tt.broken != "" {
				f.exec(t, tt.broken)
			}
			st := f.complete(t, &answer, c.ClientCallID, merged)
			assert.Equal(t, journal.StepStatusCompleted, st.Status)
			assert.JSONEq(t, merged, string(st.Output.Value))
			assert.Equal(t, journal.UndoStateManual, st.UndoState)
			require.NotNil(t, st.UndoSpec)
			assert.Contains(t, st.UndoSpec.Reason, tt.reason)
			assert.Equal(t, int64(1), st.UndoSpec.PolicyVersion)
		})
	}
}
