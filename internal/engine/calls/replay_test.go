package calls_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// record makes the call in the fixture's run, runs it and completes it with the result.
func (f *fixture) record(t *testing.T, c *calls.Call, result string) journal.Step {
	t.Helper()
	answer := f.begin(t, c)
	require.Equal(t, calls.ActionExecute, answer.Action)
	return f.complete(t, &answer, c.ClientCallID, result)
}

// replay forks the fixture's run through the step through (all of them for 0), and makes the
// fork the fixture's run. The fork keeps the mode replay and the policy version of its source
// from the start.
func (f *fixture) replay(t *testing.T, through int64) journal.Run {
	t.Helper()
	source := f.run
	fork := &calls.Fork{}
	if through > 0 {
		fork.ThroughSeq = &through
	}
	run, err := calls.ForkRun(context.Background(), f.engine, f.project, source.ID, fork)
	require.NoError(t, err)
	f.run = run
	return source
}

// gate returns the gate that the answer waits on, as the inbox shows it.
func (f *fixture) gateOf(t *testing.T, answer *calls.Answer) journal.Gate {
	t.Helper()
	require.Equal(t, calls.ActionWait, answer.Action)
	reads, err := f.engine.Journal(context.Background())
	require.NoError(t, err)
	g, err := reads.GetGate(context.Background(), f.project, answer.Gate.ID)
	require.NoError(t, err)
	return g
}

func TestAReplayServesTheRecordedResults(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	first := f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	third := f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 3}`)
	source := f.replay(t, 0)

	agent := f.attach(t, "agent")
	for _, want := range []struct {
		args, result string
		seq          int64
	}{
		{`{"pr": 1}`, `{"merged": 1}`, first.Seq},
		{`{"pr": 1}`, `{"merged": 3}`, third.Seq},
		{`{"pr": 2}`, `{"merged": 2}`, 2},
	} {
		answer := f.begin(t, agent.mergeCall(want.args))
		require.Equal(t, calls.ActionReplay, answer.Action, want.args)
		assert.JSONEq(t, want.result, string(answer.Value))
		assert.Equal(t, journal.StepStatusReplayed, answer.Step.Status)
		assert.Equal(t, source.ID, *answer.Step.SourceRunID)
		assert.Equal(t, want.seq, *answer.Step.SourceSeq)
		assert.False(t, answer.Step.Resumed)
		assert.Zero(t, answer.Step.Attempt)
	}

	// Each recorded step is consumed: an equal call is an extra call, the fork frontier.
	extra := agent.mergeCall(`{"pr": 1}`)
	answer := f.begin(t, extra)
	require.Equal(t, calls.ActionExecute, answer.Action)
	assert.False(t, answer.Step.Diverged)
	f.complete(t, &answer, extra.ClientCallID, `{"merged": 4}`)

	spans := f.spans(t)
	require.Len(t, spans, 4)
	for _, span := range spans[:3] {
		assert.Equal(t, "completed", span.Status)
		assert.NotNil(t, span.EndTime)
		assert.True(t, span.HasOutput)
		// A replayed step adds nothing to the cost of the fork (the compare view shows it).
		require.NotNil(t, span.TotalCost)
		assert.Zero(t, *span.TotalCost)
		assert.Nil(t, span.PromptTokens)
	}
}

func TestAReplayedResultOfAnotherPassIsResumed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.replay(t, 0)

	first := f.attach(t, "first")
	replayed := f.begin(t, first.mergeCall(`{"pr": 1}`))
	require.Equal(t, calls.ActionReplay, replayed.Action)
	first.die()

	// A new pass of the replay run resumes its steps, as in a live run: the recorded result
	// that the first pass got, and not a new call.
	second := f.attach(t, "second")
	answer := f.begin(t, second.mergeCall(`{"pr": 1}`))
	require.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, replayed.Step.Seq, answer.Step.Seq)
	assert.True(t, answer.Step.Resumed)
	assert.JSONEq(t, `{"merged": 1}`, string(answer.Value))
}

func TestChangedArgumentsOfAWriteOpenADivergenceGate(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	recorded := f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	f.replay(t, 0)

	agent := f.attach(t, "agent")
	c := agent.mergeCall(`{"pr": 9}`)
	answer := f.begin(t, c)
	gate := f.gateOf(t, &answer)
	assert.Equal(t, journal.GateKindDivergence, gate.Kind)
	assert.Equal(t, journal.GateStatusPending, gate.Status)
	assert.Equal(t, []int64{recorded.Seq, 2}, gate.Candidates)
	assert.Equal(t, f.run.ID, gate.RunID)
	assert.Equal(t, f.run.ID, gate.OriginRunID)
	assert.Equal(t, answer.Step.Seq, gate.Seq)
	assert.Equal(t, answer.Step.ArgsHash, gate.ArgsHash)
	assert.Equal(t, journal.GateTimeoutDeny, gate.OnTimeout)
	assert.Equal(t, journal.StepStatusAwaitingGate, answer.Step.Status)
	assert.Equal(t, gate.ID, *answer.Step.GateID)
	assert.True(t, answer.Step.Diverged)
	assert.Nil(t, answer.Value)

	// The begin again waits on the same gate, and makes nothing new.
	again := f.begin(t, c)
	assert.Equal(t, calls.ActionWait, again.Action)
	assert.Equal(t, gate.ID, again.Gate.ID)
	assert.Len(t, f.detail(t).Steps, 1)
	assert.Len(t, f.detail(t).Gates, 1)

	// A gate does not consume a recorded step: the call with the recorded arguments gets it.
	hit := f.begin(t, agent.mergeCall(`{"pr": 1}`))
	assert.Equal(t, calls.ActionReplay, hit.Action)
}

// A use_recorded decision consumes the recorded step that it picks: a decision on another gate
// cannot pick it, and a later call with its arguments does not get it (#592).
func TestUseRecordedConsumesTheRecordedStep(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	for _, pr := range []string{"1", "2", "3"} {
		f.record(t, recorder.mergeCall(`{"pr": `+pr+`}`), `{"merged": `+pr+`}`)
	}
	f.replay(t, 0)

	agent := f.attach(t, "agent")
	waiting := make([]journal.Gate, 0, 2)
	for _, args := range []string{`{"pr": 8}`, `{"pr": 9}`} {
		answer := f.begin(t, agent.mergeCall(args))
		gate := f.gateOf(t, &answer)
		require.Equal(t, []int64{1, 2, 3}, gate.Candidates, args)
		waiting = append(waiting, gate)
	}
	candidate := int64(3)
	decide := func(g *journal.Gate, id string) error {
		_, err := gates.Decide(context.Background(), f.engine, f.project, g.ID, &gates.Decision{
			ID: id, Verdict: journal.GateVerdictUseRecorded, CandidateSeq: &candidate, DecidedBy: "local",
		})
		return err
	}
	require.NoError(t, decide(&waiting[0], "d1"))
	require.ErrorIs(t, decide(&waiting[1], "d2"), gates.ErrInvalidDecision, "the first decision took step 3")
	assert.Equal(t, journal.GateStatusPending, f.gateOf(t, &calls.Answer{Action: calls.ActionWait, Gate: &waiting[1]}).Status)

	answer := f.begin(t, agent.mergeCall(`{"pr": 3}`))
	gate := f.gateOf(t, &answer)
	assert.Equal(t, journal.GateKindDivergence, gate.Kind, "no hit: step 3 is used")
	assert.Equal(t, []int64{1, 2}, gate.Candidates)
}

func TestAMissOfAReplay(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		call func(*agent) *calls.Call
		// want is the action: wait for a divergence gate with no candidates, or execute as
		// a diverged step.
		want calls.Action
	}{
		{
			name: "an unknown tool waits",
			call: func(a *agent) *calls.Call {
				c := a.mergeCall(`{"pr": 1}`)
				tool := "close"
				c.Tool = &tool
				return c
			},
			want: calls.ActionWait,
		},
		{
			name: "a step with other arguments waits",
			call: func(a *agent) *calls.Call { return a.stepCall("refund", `{"amount": 9}`) },
			want: calls.ActionWait,
		},
		{
			name: "a read runs",
			call: func(a *agent) *calls.Call { return a.readCall(`{"q": "other"}`) },
			want: calls.ActionExecute,
		},
		{
			name: "a model call runs",
			call: func(a *agent) *calls.Call {
				c := a.mergeCall(`{"messages": ["other"]}`)
				c.Kind, c.Server, c.Tool = journal.StepKindModel, nil, nil
				return c
			},
			want: calls.ActionExecute,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			recorder := f.attach(t, "recorder")
			f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
			f.record(t, recorder.readCall(`{"q": "x"}`), `{"hits": 1}`)
			f.record(t, recorder.stepCall("refund", `{"amount": 1}`), `{"refunded": 1}`)
			f.replay(t, 0)

			answer := f.begin(t, tt.call(f.attach(t, "agent")))
			require.Equal(t, tt.want, answer.Action)
			assert.True(t, answer.Step.Diverged)
			if tt.want == calls.ActionWait {
				gate := f.gateOf(t, &answer)
				assert.Equal(t, journal.GateKindDivergence, gate.Kind)
				if answer.Step.StepName != nil {
					assert.Equal(t, []int64{3}, gate.Candidates, "the step of the name")
				} else {
					assert.Empty(t, gate.Candidates)
				}
			}
		})
	}
}

func TestTheReplaySetEndsAtThroughSeq(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	f.replay(t, 1)

	agent := f.attach(t, "agent")
	// Step 2 is not in the set, which has step 1 left.
	assert.Equal(t, calls.ActionWait, f.begin(t, agent.mergeCall(`{"pr": 2}`)).Action)
	assert.Equal(t, calls.ActionReplay, f.begin(t, agent.mergeCall(`{"pr": 1}`)).Action)
	// The set is used up: from here the fork runs live.
	assert.Equal(t, calls.ActionExecute, f.begin(t, agent.mergeCall(`{"pr": 2}`)).Action)
}

func TestARecordedErrorIsReplayed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	c := recorder.mergeCall(`{"pr": 1}`)
	answer := f.begin(t, c)
	refused := "the branch is protected"
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &refused})
	require.NoError(t, err)
	f.replay(t, 0)

	replayed := f.begin(t, f.attach(t, "agent").mergeCall(`{"pr": 1}`))
	assert.Equal(t, calls.ActionDeny, replayed.Action)
	assert.Equal(t, refused, replayed.Reason)
	assert.Equal(t, journal.StepStatusFailed, replayed.Step.Status)
	assert.Equal(t, answer.Step.Seq, *replayed.Step.SourceSeq)
}

func TestAWriteInDoubtKeepsTheReplaySetOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	c := recorder.mergeCall(`{"pr": 2}`)
	answer := f.begin(t, c)
	lost := "the upstream died"
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &lost, OutcomeUnknown: true})
	require.NoError(t, err)
	f.replay(t, 0)

	agent := f.attach(t, "agent")
	assert.Equal(t, calls.ActionReplay, f.begin(t, agent.mergeCall(`{"pr": 1}`)).Action)
	// The write in doubt may have run in the source, so neither it nor another write runs.
	for _, args := range []string{`{"pr": 2}`, `{"pr": 3}`} {
		assert.Equal(t, calls.ActionWait, f.begin(t, agent.mergeCall(args)).Action, args)
	}
}

func TestAMissingCallNeedsNoAction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	f.replay(t, 0)

	assert.Equal(t, calls.ActionReplay, f.begin(t, f.attach(t, "agent").mergeCall(`{"pr": 1}`)).Action)
	run, err := calls.EndRun(context.Background(), f.engine, f.project, f.run.ID,
		&calls.RunEnd{Status: journal.RunStatusCompleted})
	require.NoError(t, err)
	assert.Equal(t, journal.RunStatusCompleted, run.Status)
	assert.Empty(t, f.detail(t).Gates)
}

func TestAReplayOfADeletedRunNeverRunsAWrite(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	source := f.replay(t, 0)
	agent := f.attach(t, "agent")
	replayed := f.begin(t, agent.mergeCall(`{"pr": 1}`))
	require.Equal(t, calls.ActionReplay, replayed.Action)

	// Trace retention deletes the source run with its trace.
	f.exec(t, fmt.Sprintf(`DELETE FROM traces WHERE id = '%s'`, source.TraceID))
	assert.Nil(t, f.detail(t).SourceRunID)

	// The replay set is unknown now: no write runs, not even one that the source made, and not
	// after the calls that the run replayed.
	for _, args := range []string{`{"pr": 1}`, `{"pr": 2}`} {
		answer := f.begin(t, agent.mergeCall(args))
		gate := f.gateOf(t, &answer)
		assert.Equal(t, journal.GateKindDivergence, gate.Kind, args)
		assert.Empty(t, gate.Candidates, args)
	}
	// A read runs.
	assert.Equal(t, calls.ActionExecute, f.begin(t, agent.readCall(`{"q": "x"}`)).Action)
	// The step that replayed a result keeps it.
	again := f.begin(t, agent.mergeCall(`{"pr": 1}`))
	assert.Equal(t, calls.ActionWait, again.Action)
	assert.Equal(t, journal.StepStatusReplayed, f.detail(t).Steps[0].Status)
}

func TestARunThatWentLiveMatchesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.replay(t, 0)
	f.exec(t, fmt.Sprintf(`UPDATE engine_runs SET replay_released = 1 WHERE id = '%s'`, f.run.ID))

	answer := f.begin(t, f.attach(t, "agent").mergeCall(`{"pr": 1}`))
	assert.Equal(t, calls.ActionExecute, answer.Action)
	assert.False(t, answer.Step.Diverged)
}

// toolCall returns the agent's next call of the SDK tool, a write.
func (a *agent) toolCall(tool, args string) *calls.Call {
	c := a.mergeCall(args)
	c.Kind, c.Server, c.Tool = journal.StepKindTool, nil, &tool
	return c
}

// usePolicy stores the policy and makes a new run, which keeps it, the fixture's run.
func (f *fixture) usePolicy(t *testing.T, doc string) {
	t.Helper()
	require.NoError(t, f.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(doc))
		return err
	}))
	run, err := calls.CreateRun(context.Background(), f.engine, f.newRun(), nil)
	require.NoError(t, err)
	f.run = run
}

// chargePolicy ignores the request id of the SDK tool charge.
const chargePolicy = `{"servers": {"sdk": {"tools": [{"match": "charge", "ignore_args": ["$.request_id"]}]}}}`

func TestIgnoredArgumentsMatch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"version": 1, "servers": {"sdk": {"tools": [
		{"match": "get_*|charge", "ignore_args": ["$.request_id", "$.labels[1]"]},
		{"match": "*", "ignore_args": ["$.amount"]}
	]}}}`)
	recorder := f.attach(t, "recorder")
	recorded := f.record(t, recorder.toolCall("charge", `{"amount": 1, "request_id": "a", "labels": ["x", "t1"]}`), `{"charged": 1}`)
	f.replay(t, 0)

	agent := f.attach(t, "agent")
	// The first rule that names the tool decides: "*" does not, for charge.
	miss := agent.toolCall("charge", `{"amount": 2, "request_id": "a", "labels": ["x", "t1"]}`)
	assert.Equal(t, calls.ActionWait, f.begin(t, miss).Action)
	answer := f.begin(t, agent.toolCall("charge", `{"amount": 1, "request_id": "b", "labels": ["x", "t2"]}`))
	require.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, recorded.Seq, *answer.Step.SourceSeq)
	assert.Equal(t, *recorded.ArgsHash, *answer.Step.ArgsHash)
	assert.Equal(t, recorded.StepKey, answer.Step.StepKey)
}

// An MCP call hashes all its arguments: the shim counts its calls by their key before it
// begins one, and does not know the policy. A rule for a server, also one named sdk, changes
// nothing. A second call with another request id is another call, and the first one, whose
// answer was lost, is still owed to its equal call.
func TestAnMCPCallHashesAllItsArguments(t *testing.T) {
	t.Parallel()
	for _, recordFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("the lost answer recorded first %v", recordFirst), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, `{"servers": {
				"github": {"tools": [{"match": "merge", "ignore_args": ["$.request_id"]}]},
				"sdk": {"tools": [{"match": "merge", "ignore_args": ["$.request_id"]}]}
			}}`)
			a := f.attach(t, "a")
			first := a.mergeCall(`{"pr": 1, "request_id": "a"}`)
			answer := f.begin(t, first)
			require.Equal(t, calls.ActionExecute, answer.Action)
			lost := func() {
				undelivered := true
				_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
					&calls.Completion{ClientCallID: first.ClientCallID, Result: json.RawMessage(`{"merged":1}`), Undelivered: &undelivered})
				require.NoError(t, err)
			}
			if recordFirst {
				lost()
			}
			other := f.begin(t, a.mergeCall(`{"pr": 1, "request_id": "b"}`))
			assert.Equal(t, calls.ActionExecute, other.Action)
			assert.NotEqual(t, *answer.Step.ArgsHash, *other.Step.ArgsHash)
			assert.NotEqual(t, answer.Step.StepKey, other.Step.StepKey)
			if !recordFirst {
				lost()
			}
			again := f.begin(t, a.mergeCall(`{"pr": 1, "request_id": "a"}`))
			assert.Equal(t, calls.ActionReplay, again.Action, "the lost result, and no second write")
			assert.Equal(t, answer.Step.Seq, again.Step.Seq)
		})
	}
}

// A run keeps the policy that was active when it was made: a rule stored later does not make
// a recorded call look new to a new pass.
func TestAPolicyChangeKeepsTheKeysOfARun(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {}}`)
	p1 := f.attach(t, "p1")
	recorded := f.record(t, p1.toolCall("charge", `{"amount": 1, "request_id": "a"}`), `{"charged": 1}`)
	p1.die()
	require.NoError(t, f.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(chargePolicy))
		return err
	}))

	p2 := f.attach(t, "p2")
	answer := f.begin(t, p2.toolCall("charge", `{"amount": 1, "request_id": "a"}`))
	assert.Equal(t, calls.ActionReplay, answer.Action, "the recorded write does not run again")
	assert.Equal(t, recorded.Seq, answer.Step.Seq)

	// A new run keeps the new version.
	run, err := calls.CreateRun(context.Background(), f.engine, f.newRun(), nil)
	require.NoError(t, err)
	require.NotNil(t, run.PolicyVersion)
	assert.Equal(t, int64(2), *run.PolicyVersion)
}

// A replay hashes the calls as its source did, by the policy version of the source.
func TestAReplayKeepsThePolicyOfItsSource(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, chargePolicy)
	recorded := f.record(t, f.attach(t, "recorder").toolCall("charge", `{"amount": 1, "request_id": "a"}`), `{"charged": 1}`)
	require.NoError(t, f.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(`{"servers": {}}`))
		return err
	}))
	f.replay(t, 0)
	answer := f.begin(t, f.attach(t, "agent").toolCall("charge", `{"amount": 1, "request_id": "b"}`))
	require.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, recorded.Seq, *answer.Step.SourceSeq)
}

func TestAnInvalidPolicyFailsTheCall(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"sdk": {"tools": [{"match": "charge", "ignore_args": ["request_id"]}]}}}`)
	agent := f.attach(t, "agent")
	_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, agent.toolCall("charge", `{}`))
	assert.ErrorIs(t, err, calls.ErrInvalidPolicy)
	assert.Empty(t, f.detail(t).Steps)
	// A call that no rule names does not use the rule.
	assert.Equal(t, calls.ActionExecute, f.begin(t, agent.toolCall("refund", `{}`)).Action)
}

// A write of a replay run that waits on a gate may run once somebody decides: a replay of
// that run does not run it beside.
func TestAReplayOfAReplayKeepsAGatedWrite(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.replay(t, 0) // R1
	first := f.attach(t, "first")
	require.Equal(t, calls.ActionWait, f.begin(t, first.mergeCall(`{"pr": 9}`)).Action)
	require.Equal(t, calls.ActionReplay, f.begin(t, first.mergeCall(`{"pr": 1}`)).Action)
	f.replay(t, 0) // R2 replays R1
	second := f.attach(t, "second")
	require.Equal(t, calls.ActionReplay, f.begin(t, second.mergeCall(`{"pr": 1}`)).Action)
	answer := f.begin(t, second.mergeCall(`{"pr": 9}`))
	assert.Equal(t, calls.ActionWait, answer.Action)
	assert.Equal(t, calls.ActionWait, f.begin(t, second.mergeCall(`{"pr": 10}`)).Action, "the replay set stays open")
}

// Equal calls of passes at the same time get one recorded result, and the others wait.
func TestEqualCallsAtTheSameTimeGetOneRecordedResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	f.replay(t, 0)
	agents := []*agent{f.attach(t, "x1"), f.attach(t, "x2"), f.attach(t, "x3"), f.attach(t, "x4")}
	actions := make([]calls.Action, len(agents))
	var wg sync.WaitGroup
	for i, a := range agents {
		c := a.mergeCall(`{"pr": 1}`)
		wg.Go(func() {
			answer, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, c)
			assert.NoError(t, err)
			actions[i] = answer.Action
		})
	}
	wg.Wait()
	replayed := 0
	for _, action := range actions {
		assert.NotEqual(t, calls.ActionExecute, action)
		if action == calls.ActionReplay {
			replayed++
		}
	}
	assert.Equal(t, 1, replayed, "%v", actions)
}

// replayCases is the number of programs of the replay property test.
const replayCases = 200

// replayItem is one call of a random program: a write of the MCP tool merge or close, a read
// of the SDK, a write of the SDK step refund, or a write of the SDK tool charge, whose
// request_id the policy ignores. Two items are equal calls when they are equal.
type replayItem struct {
	kind string
	n    int
}

func (it replayItem) write() bool { return it.kind != "read" }

// call returns the agent's next call of the item. Each call of charge has a new request_id.
// The agent counts the occurrences of a call key as the run has it: the policy leaves the
// request_id of charge out.
func (it replayItem) call(a *agent) *calls.Call {
	args := fmt.Sprintf(`{"n": %d}`, it.n)
	var c *calls.Call
	switch it.kind {
	case "read":
		c = a.readCall(args)
	case "refund":
		c = a.stepCall("refund", args)
	case "charge":
		c = a.toolCall("charge", fmt.Sprintf(`{"n": %d, "request_id": %q}`, it.n, uuid.NewString()))
	default:
		c = a.mergeCall(args)
		c.Tool = &it.kind
	}
	key := fmt.Sprint("item ", it)
	if it.kind == "refund" {
		key = "refund" // the key of a step is its name
	}
	a.occurrence[key]++
	c.Occurrence = a.occurrence[key]
	return c
}

// recorded is a step of the source run as the test made it. open is a write without an
// outcome: in doubt, or waiting on a gate. Otherwise result is the result, or the error of a
// failed call.
type recorded struct {
	item   replayItem
	seq    int64
	result string
	failed bool
	open   bool
}

// replayed is the answer to one call of the replay run.
type replayed struct {
	item   replayItem
	answer calls.Answer
}

// toyUpstream counts the calls that went upstream. Sessions use it at the same time.
type toyUpstream struct{ writes, reads atomic.Int64 }

// run begins the call, sends it upstream when continua says so, and ends it: with the result,
// as failed, or as in doubt.
func (u *toyUpstream) run(f *fixture, it replayItem, c *calls.Call, result string, failed, unknown bool) (calls.Answer, error) {
	answer, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, c)
	if err != nil || answer.Action != calls.ActionExecute {
		return answer, err
	}
	if it.write() {
		u.writes.Add(1)
	} else {
		u.reads.Add(1)
	}
	completion := &calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(result)}
	if failed || unknown {
		completion = &calls.Completion{ClientCallID: c.ClientCallID, Error: &result, OutcomeUnknown: unknown}
	}
	_, err = calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq, completion)
	return answer, err
}

// TestAReplayRunsNoWriteWithoutADecision records random programs, then replays each with
// random changes: other order, other arguments, other tools, calls left out and calls added,
// a replay set that ends early, and a source run that is deleted. Some sources have writes in
// doubt, and some are replay runs with writes that wait on a gate. The replay runs in one to
// three passes, each a restart of the agent with one or two sessions at the same time. Nobody
// decides a gate.
//
// The oracle is the rule of the design (3.2, 3.3), on what the test made and saw: a step of
// the set is left until a step of the replay consumes it, and a write without an outcome is
// left for good. A write may reach the upstream only when nothing is left, and never when the
// source was deleted. A hit serves the oldest unconsumed outcome of an equal call, once.
func TestAReplayRunsNoWriteWithoutADecision(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.exec(t, "PRAGMA synchronous = OFF") // no power cuts here
	f.usePolicy(t, `{"servers": {"sdk": {"tools": [{"match": "charge", "ignore_args": ["$.request_id"]}]}}}`)
	kinds := []string{"merge", "close", "read", "refund", "charge"}
	var guardedWrites, frontierWrites, hits, gates, adoptions, deniedHits, chains int64
	for seed := range uint64(replayCases) {
		random := rand.New(rand.NewPCG(seed, 590))
		item := func() replayItem { return replayItem{kinds[random.IntN(len(kinds))], random.IntN(3)} }
		program := make([]replayItem, 1+random.IntN(8))
		for i := range program {
			program[i] = item()
		}
		run, err := calls.CreateRun(context.Background(), f.engine, f.newRun(), nil)
		require.NoError(t, err)
		f.run = run

		// The source: a live recording, or a replay run that waits on gates.
		var recordings []recorded
		var upstream toyUpstream
		recorder := f.attach(t, fmt.Sprintf("recorder-%d", seed))
		if random.IntN(5) == 0 {
			chains++
			anchor := replayItem{"close", 99} // the replay never calls it, so its set stays open
			_, err := upstream.run(f, anchor, anchor.call(recorder), `{"anchor": true}`, false, false)
			require.NoError(t, err)
			f.replay(t, 0)
			recorder = f.attach(t, fmt.Sprintf("replayer-%d", seed))
			for i, it := range program {
				result := fmt.Sprintf(`{"seed": %d, "item": %d}`, seed, i)
				answer, err := upstream.run(f, it, it.call(recorder), result, false, false)
				require.NoError(t, err)
				if it.write() {
					require.Equal(t, calls.ActionWait, answer.Action, "seed %d", seed)
					recordings = append(recordings, recorded{item: it, seq: answer.Step.Seq, open: true})
				} else {
					require.Equal(t, calls.ActionExecute, answer.Action, "seed %d", seed)
					recordings = append(recordings, recorded{item: it, seq: answer.Step.Seq, result: result})
				}
			}
		} else {
			// The same call is denied until somebody finds out what is true. For a step that is
			// each step of the name.
			doubted := map[replayItem]bool{}
			doubtKey := func(it replayItem) replayItem {
				if it.kind == "refund" {
					it.n = 0
				}
				return it
			}
			for i, it := range program {
				if doubted[doubtKey(it)] {
					continue
				}
				result := fmt.Sprintf(`{"seed": %d, "item": %d}`, seed, i)
				failed, unknown := it.write() && random.IntN(10) == 0, it.write() && random.IntN(10) == 0
				answer, err := upstream.run(f, it, it.call(recorder), result, failed, unknown)
				require.NoError(t, err)
				require.Equal(t, calls.ActionExecute, answer.Action, "seed %d: %v %v: %s", seed, program, it, answer.Reason)
				doubted[doubtKey(it)] = unknown
				recordings = append(recordings, recorded{item: it, seq: answer.Step.Seq, result: result, failed: failed, open: unknown})
			}
		}
		require.Len(t, f.detail(t).Steps, len(recordings), "seed %d: the test knows each step of the source", seed)

		through := int64(0)
		if random.IntN(2) == 0 {
			through = recordings[random.IntN(len(recordings))].seq
			recordings = slices.DeleteFunc(recordings, func(r recorded) bool { return r.seq > through })
		}
		source := f.replay(t, through)
		deleted := random.IntN(10) == 0
		if deleted {
			f.exec(t, fmt.Sprintf(`DELETE FROM traces WHERE id = '%s'`, source.TraceID))
		}

		// The changed program, in passes. A pass after the first is a restart: it makes again
		// a part of the calls of the pass before.
		changed := slices.Clone(program)
		if random.IntN(2) == 0 {
			random.Shuffle(len(changed), func(i, j int) { changed[i], changed[j] = changed[j], changed[i] })
		}
		for i := range changed {
			switch random.IntN(5) {
			case 0:
				changed[i] = item() // other arguments or another tool
			case 1:
				changed[i].kind = "delete" // a tool that the source never called
			}
		}
		changed = changed[:random.IntN(len(changed)+1)] // missing calls
		for range random.IntN(4) {
			changed = append(changed, item()) // extra calls
		}
		passes := 1 + random.IntN(3)
		var answers []replayed
		var mu sync.Mutex
		var before []replayItem
		for pass := range passes {
			share := changed[len(changed)*pass/passes : len(changed)*(pass+1)/passes]
			todo := append(slices.Clone(before[:random.IntN(len(before)+1)]), share...)
			before = todo
			sessions := make([][]replayItem, 1+random.IntN(2))
			for i, it := range todo {
				sessions[i%len(sessions)] = append(sessions[i%len(sessions)], it)
			}
			var wg sync.WaitGroup
			for s, items := range sessions {
				agent := f.attach(t, fmt.Sprintf("agent-%d-%d-%d", seed, pass, s))
				wg.Go(func() {
					defer agent.die()
					for _, it := range items {
						answer, err := upstream.run(f, it, it.call(agent), `{"live": true}`, false, false)
						if !assert.NoError(t, err, "seed %d", seed) {
							return
						}
						mu.Lock()
						answers = append(answers, replayed{it, answer})
						mu.Unlock()
					}
				})
			}
			wg.Wait()
		}

		// The oracle. The journal writes one step at a time, so a step's seq orders it after
		// every step that it could see.
		consumers := map[int64]map[int64]bool{} // recorded seq: the steps that consumed it
		for _, r := range answers {
			if q := r.answer.Step.SourceSeq; q != nil {
				if consumers[*q] == nil {
					consumers[*q] = map[int64]bool{}
				}
				consumers[*q][r.answer.Step.Seq] = true
			}
		}
		consumedBefore := func(seq int64, q int64) bool {
			for consumer := range consumers[q] {
				if consumer < seq {
					return true
				}
			}
			return false
		}
		guardedAt := func(seq int64) bool {
			if deleted {
				return true
			}
			for _, r := range recordings {
				if r.open || !consumedBefore(seq, r.seq) {
					return true
				}
			}
			return false
		}
		bySeq := map[int64]recorded{}
		for _, r := range recordings {
			bySeq[r.seq] = r
		}
		for q, steps := range consumers {
			assert.Len(t, steps, 1, "seed %d: recorded step %d is served once", seed, q)
		}
		// The step for which each gate opened, and its call. A later step with the gate took it over.
		opened := map[uuid.UUID]replayed{}
		for _, r := range answers {
			if g := r.answer.Gate; g != nil {
				if first, ok := opened[g.ID]; !ok || r.answer.Step.Seq < first.answer.Step.Seq {
					opened[g.ID] = r
				}
			}
		}
		for _, r := range answers {
			a, seq := r.answer, r.answer.Step.Seq
			guarded := guardedAt(seq)
			// The oldest equal outcome that no step before this one consumed.
			var hit *recorded
			for _, rec := range recordings {
				if !deleted && rec.item == r.item && !rec.open && !consumedBefore(seq, rec.seq) {
					hit = &rec
					break
				}
			}
			switch {
			case a.Step.SourceSeq != nil:
				rec, ok := bySeq[*a.Step.SourceSeq]
				require.True(t, ok, "seed %d: step %d serves a step outside the set", seed, seq)
				require.False(t, deleted, "seed %d", seed)
				if rec.failed {
					require.Equal(t, calls.ActionDeny, a.Action, "seed %d", seed)
					require.Equal(t, rec.result, a.Reason, "seed %d", seed)
					deniedHits++
				} else {
					require.Equal(t, calls.ActionReplay, a.Action, "seed %d", seed)
					require.JSONEq(t, rec.result, string(a.Value), "seed %d", seed)
				}
				// A resumed step is one of a pass before, which a step of the same name can
				// get with other arguments (otherArguments).
				if !a.Step.Resumed {
					require.Equal(t, rec.item, r.item, "seed %d: step %d serves another call", seed, seq)
					require.NotNil(t, hit, "seed %d", seed)
					require.Equal(t, hit.seq, rec.seq, "seed %d: step %d serves the oldest equal outcome", seed, seq)
					hits++
				}
			case a.Step.Resumed:
				// A step of a pass before. What it was given is checked where it was made.
			case hit != nil:
				require.Failf(t, "a miss", "seed %d: step %d did not get recorded step %d", seed, seq, hit.seq)
			case a.Action == calls.ActionWait:
				first := opened[a.Gate.ID]
				require.Equal(t, first.item, r.item, "seed %d: step %d took over the gate of another call", seed, seq)
				require.True(t, guardedAt(first.answer.Step.Seq), "seed %d: step %d waits after the set is used up", seed, seq)
				if first.answer.Step.Seq != seq {
					adoptions++
				}
				require.True(t, r.item.write(), "seed %d: a read waits", seed)
				require.Equal(t, journal.GateKindDivergence, a.Gate.Kind, "seed %d", seed)
				gates++
			default:
				require.Equal(t, calls.ActionExecute, a.Action, "seed %d: step %d", seed, seq)
				require.Equal(t, guarded, a.Step.Diverged, "seed %d: step %d", seed, seq)
			}
			if a.Action == calls.ActionExecute && r.item.write() {
				if guarded {
					guardedWrites++
				} else {
					frontierWrites++
				}
			}
		}
		pending := journal.GateStatusPending
		reads, err := f.engine.Journal(context.Background())
		require.NoError(t, err)
		list, err := reads.ListGates(context.Background(), journal.GateFilter{
			ProjectID: f.project, Status: &pending, RunID: &f.run.ID, Limit: 100,
		})
		require.NoError(t, err)
		for _, g := range list.Gates {
			require.Nil(t, g.Decision)
			require.Equal(t, journal.GateKindDivergence, g.Kind)
		}
	}
	assert.Zero(t, guardedWrites, "writes that reached the upstream with no decision while the replay set had steps")
	// The cases cover every branch.
	t.Logf("hits %d (denied %d), gates %d (taken over %d), writes at the fork frontier %d, replays of replays %d",
		hits, deniedHits, gates, adoptions, frontierWrites, chains)
	for _, n := range []int64{hits, deniedHits, gates, adoptions, frontierWrites, chains} {
		assert.Positive(t, n)
	}
}

func TestAReplayListsTheToolsOfItsSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	require.NoError(t, calls.PutToolCatalog(ctx, f.engine, f.project, f.run.ID, "github", json.RawMessage(`{"tools":["merge"]}`)))
	get := func(server string) (string, error) {
		catalog, err := calls.ToolCatalog(ctx, f.engine, f.project, f.run.ID, server, true)
		return string(catalog), err
	}
	_, err := get("github")
	require.ErrorIs(t, err, journal.ErrNotFound, "a live run does not replay")

	source := f.replay(t, 0)
	require.NoError(t, calls.PutToolCatalog(ctx, f.engine, f.project, f.run.ID, "github", json.RawMessage(`{"tools":["new"]}`)))
	catalog, err := get("github")
	require.NoError(t, err)
	assert.JSONEq(t, `{"tools":["merge"]}`, catalog)
	_, err = get("slack")
	require.ErrorIs(t, err, journal.ErrNotFound, "no snapshot of the server")
	_, err = calls.ToolCatalog(ctx, f.engine, uuid.New(), f.run.ID, "github", true)
	require.ErrorIs(t, err, journal.ErrNotFound, "another project")

	f.exec(t, fmt.Sprintf(`UPDATE engine_runs SET replay_released = 1 WHERE id = '%s'`, f.run.ID))
	_, err = get("github")
	require.ErrorIs(t, err, journal.ErrNotFound, "a run that went live")
	f.exec(t, fmt.Sprintf(`UPDATE engine_runs SET replay_released = 0 WHERE id = '%s'`, f.run.ID))
	f.exec(t, fmt.Sprintf(`DELETE FROM traces WHERE id = '%s'`, source.TraceID))
	_, err = get("github")
	require.ErrorIs(t, err, journal.ErrNotFound, "a deleted source")
}
