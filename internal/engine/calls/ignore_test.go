package calls_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// ignoreRequestID leaves the request_id of the MCP tool github/merge out of its key.
const ignoreRequestID = `{"servers": {"github": {"tools": [{"match": "merge", "ignore_args": ["$.request_id"]}]}}}`

// shimAgent is an executor that keys its calls as the contract tells a caller to: by the ignore_args of
// the run of its last call, and by those of a run_changed.
type shimAgent struct {
	*agent
	t       *testing.T
	run     uuid.UUID
	ignored []string
	made    map[string]int64
	// moved counts the answers run_changed.
	moved int
	// pass is the pass of the calls, or "".
	pass string
	// resolve sends the calls without a run.
	resolve bool
}

func (f *fixture) shim(t *testing.T, id string) *shimAgent {
	t.Helper()
	return &shimAgent{agent: f.attach(t, id), t: t, run: f.run.ID, ignored: []string{}, made: map[string]int64{}}
}

// unfixed is a shim that no run is fixed for.
func (f *fixture) unfixed(t *testing.T, e *journal.Executor) *shimAgent {
	t.Helper()
	return &shimAgent{agent: f.connect(t, e).agent, t: t, ignored: []string{}, made: map[string]int64{}, resolve: true}
}

// try begins a merge with these arguments until its key is the one of its run.
func (a *shimAgent) try(args string) (*calls.Call, calls.Answer, error) {
	a.t.Helper()
	c := a.mergeCall(args)
	c.ConfirmsErrors = true
	if a.pass != "" {
		c.PassID = a.pass
	}
	for range 5 {
		c.IgnoreArgs = a.ignored
		key, err := c.Key()
		require.NoError(a.t, err)
		c.OccurrenceRunID = nil
		if a.run != uuid.Nil {
			run := a.run
			c.OccurrenceRunID = &run
		}
		c.Occurrence = a.made[a.run.String()+key] + 1
		var answer calls.Answer
		if a.resolve {
			answer, err = calls.Resolve(context.Background(), a.f.engine, a.f.project, c)
		} else {
			answer, err = calls.Begin(context.Background(), a.f.engine, a.f.project, a.f.run.ID, c)
		}
		var changed *calls.RunChangedError
		if errors.As(err, &changed) {
			require.NotNil(a.t, changed.IgnoreArgs, "a caller that says its paths learns those of the run")
			a.run, a.ignored = changed.RunID, changed.IgnoreArgs
			a.moved++
			continue
		}
		if err == nil {
			a.run = answer.Step.RunID
			a.made[a.run.String()+key]++
			assert.Equal(a.t, key, answer.Step.StepKey[:len(key)], "the caller has the key of the server")
		}
		return c, answer, err
	}
	require.Fail(a.t, "the call finds no key")
	return nil, calls.Answer{}, nil
}

func (a *shimAgent) merge(args string) (*calls.Call, calls.Answer) {
	a.t.Helper()
	c, answer, err := a.try(args)
	require.NoError(a.t, err)
	return c, answer
}

func (a *shimAgent) end(c *calls.Call, answer *calls.Answer, end calls.Completion) {
	a.t.Helper()
	end.ClientCallID = c.ClientCallID
	_, err := calls.Complete(context.Background(), a.f.engine, a.f.project, answer.Step.RunID, answer.Step.Seq, &end)
	require.NoError(a.t, err)
}

func mergeArgs(id string) string { return fmt.Sprintf(`{"pr": 1, "request_id": %q}`, id) }

// The first call of a session learns the ignored arguments of its run before it gets a step, and the
// step keeps all its arguments (#753).
func TestIgnoredArgumentsOfAnMCPCall(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, ignoreRequestID)
	p1 := f.shim(t, "p1")
	first := p1.mergeCall(mergeArgs("a"))
	first.IgnoreArgs = []string{}
	_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, first)
	var changed *calls.RunChangedError
	require.ErrorAs(t, err, &changed)
	assert.Equal(t, f.run.ID, changed.RunID)
	assert.Equal(t, []string{"$.request_id"}, changed.IgnoreArgs)
	assert.Empty(t, f.detail(t).Steps, "a call with another key gets no step")

	c, answer := p1.merge(mergeArgs("a"))
	require.Equal(t, calls.ActionExecute, answer.Action)
	assert.Equal(t, 1, p1.moved)
	reads, err := f.engine.Journal(context.Background())
	require.NoError(t, err)
	input, err := reads.Value(context.Background(), *answer.Step.Input)
	require.NoError(t, err)
	assert.JSONEq(t, mergeArgs("a"), string(input))
	p1.end(c, &answer, calls.Completion{Result: json.RawMessage(`{"merged": 1}`)})
	_, other := p1.merge(`{"pr": 2, "request_id": "a"}`)
	assert.Equal(t, calls.ActionExecute, other.Action)
	_, second := p1.merge(mergeArgs("b"))
	assert.Equal(t, calls.ActionExecute, second.Action, "the agent has the first result, so it wants a second write")
	assert.Equal(t, 1, p1.moved, "the session knows the key from now on")
	p1.die()

	// The next agent process gets the recorded results.
	p2 := f.shim(t, "p2")
	_, again := p2.merge(mergeArgs("c"))
	require.Equal(t, calls.ActionReplay, again.Action)
	assert.Equal(t, answer.Step.Seq, again.Step.Seq)
	_, lost := p2.merge(mergeArgs("d"))
	assert.Equal(t, calls.ActionWait, lost.Action, "the second write may have run")
}

// The answer of a write is lost, and the agent makes the write again with a new request id. In no
// order does the retry run: the end of the first call can be recorded before the retry or after it.
func TestALostAnswerWithIgnoredArguments(t *testing.T) {
	t.Parallel()
	undelivered := true
	for _, recordFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("the lost answer recorded first %v", recordFirst), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, ignoreRequestID)
			a := f.shim(t, "a")
			c, answer := a.merge(mergeArgs("a"))
			require.Equal(t, calls.ActionExecute, answer.Action)
			lost := func() {
				a.end(c, &answer, calls.Completion{Result: json.RawMessage(`{"merged": 1}`), Undelivered: &undelivered})
			}
			if recordFirst {
				lost()
				_, again := a.merge(mergeArgs("b"))
				assert.Equal(t, calls.ActionReplay, again.Action)
				assert.Equal(t, answer.Step.Seq, again.Step.Seq)
				assert.NotEmpty(t, again.Reason, "the agent hears that the call did not run")
				return
			}
			// Another session of the agent makes it while the first write has no end.
			b := f.shim(t, "b")
			b.pass = c.PassID
			a.end(c, &answer, calls.Completion{Undelivered: &undelivered})
			type outcome struct {
				answer calls.Answer
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				_, again, err := b.try(mergeArgs("b"))
				done <- outcome{again, err}
			}()
			select {
			case <-done:
				require.Fail(t, "the retry has an answer before the first call has its end")
			case <-time.After(300 * time.Millisecond):
			}
			lost()
			again := <-done
			require.NoError(t, again.err)
			assert.Equal(t, calls.ActionReplay, again.answer.Action)
			assert.Equal(t, answer.Step.Seq, again.answer.Step.Seq)
		})
	}
}

// A caller that does not say its paths counts and holds its calls by all their arguments.
func TestACallerThatDoesNotKnowIgnoredArguments(t *testing.T) {
	t.Parallel()
	t.Run("it makes the first MCP call of the run", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, ignoreRequestID)
		old := f.attach(t, "old")
		f.record(t, old.mergeCall(mergeArgs("a")), `{"merged": 1}`)
		assert.Equal(t, calls.ActionExecute, f.begin(t, old.mergeCall(mergeArgs("b"))).Action, "another call")
		old.die()
		// The run keeps that, also for a caller that knows them.
		next := f.shim(t, "next")
		_, answer := next.merge(mergeArgs("a"))
		assert.Equal(t, calls.ActionReplay, answer.Action)
		assert.Zero(t, next.moved)
		_, answer = next.merge(mergeArgs("c"))
		assert.Equal(t, calls.ActionExecute, answer.Action)
	})
	t.Run("a newer one made the first MCP call", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.usePolicy(t, ignoreRequestID)
		_, answer := f.shim(t, "new").merge(mergeArgs("a"))
		require.Equal(t, calls.ActionExecute, answer.Action)
		old := f.attach(t, "old")
		_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, old.mergeCall(mergeArgs("a")))
		require.ErrorIs(t, err, calls.ErrIgnoreArgs)
		assert.Len(t, f.detail(t).Steps, 1, "the refused call has no step")
		other := old.mergeCall(`{}`)
		tool := "close"
		other.Tool = &tool
		assert.Equal(t, calls.ActionExecute, f.begin(t, other).Action, "a tool without ignored arguments")
	})
}

// A run from before #753 has steps with the hashes of all their arguments. The migration keeps its
// calls comparable, so its restart and its replay run nothing twice.
func TestARunFromBeforeIgnoredArguments(t *testing.T) {
	t.Parallel()
	for _, replay := range []bool{false, true} {
		t.Run(fmt.Sprintf("replay %v", replay), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, ignoreRequestID)
			f.exec(t, `UPDATE engine_runs SET mcp_ignore_args = 0`) // as the migration does
			old := f.attach(t, "old")
			f.record(t, old.mergeCall(mergeArgs("a")), `{"merged": 1}`)
			f.record(t, old.mergeCall(mergeArgs("b")), `{"merged": 2}`)
			old.die()
			if replay {
				f.replay(t, 0)
			}
			next := f.shim(t, "next")
			for i, id := range []string{"b", "a"} {
				_, answer := next.merge(mergeArgs(id))
				require.Equal(t, calls.ActionReplay, answer.Action)
				assert.JSONEq(t, fmt.Sprintf(`{"merged": %d}`, 2-i), string(answer.Value))
			}
		})
	}
}

// A replay ignores what its source ignored, also when the policy changed since.
func TestAReplayOfIgnoredArguments(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, ignoreRequestID)
	recorder := f.shim(t, "recorder")
	c, recorded := recorder.merge(mergeArgs("a"))
	recorder.end(c, &recorded, calls.Completion{Result: json.RawMessage(`{"merged": 1}`)})
	require.NoError(t, f.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(`{"servers": {}}`))
		return err
	}))
	_, same := recorder.merge(`{"pr": 2, "request_id": "a"}`)
	require.Equal(t, calls.ActionExecute, same.Action)
	assert.Equal(t, 1, recorder.moved, "a change of the policy changes no key of the run")

	f.fork(t, &calls.Fork{ThroughSeq: through(1)})
	_, hit := f.shim(t, "agent").merge(mergeArgs("b"))
	require.Equal(t, calls.ActionReplay, hit.Action)
	assert.Equal(t, recorded.Step.Seq, *hit.Step.SourceSeq)
}

// The policy changes between two runs of an agent whose session follows its traces. A write of the
// first run whose answer is lost is found from the second one by the arguments that count there, and
// the session learns the key of each run.
func TestALostAnswerInARunWithAnotherPolicy(t *testing.T) {
	t.Parallel()
	const none = `{"servers": {}}`
	undelivered := true
	for _, tt := range []struct {
		name, first, second string
		retry               string
		want                calls.Action
	}{
		{"ignored in the first run", ignoreRequestID, none, "b", calls.ActionReplay},
		{"ignored in the second run", none, ignoreRequestID, "a", calls.ActionReplay},
		{"ignored in the second run, and changed", none, ignoreRequestID, "b", calls.ActionExecute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, tt.first)
			group := "agent"
			connect := func(id string) *shimAgent {
				a := f.unfixed(t, &journal.Executor{ID: id, CaptureGroup: &group})
				a.pass = group
				return a
			}
			one := connect("one")
			begin := func(a *shimAgent, args string, trace int) (*calls.Call, calls.Answer) {
				t.Helper()
				c := a.mergeCall(args)
				c.PassID, c.Trace, c.ConfirmsErrors = group, traced(trace), true
				for range 5 {
					c.IgnoreArgs, c.Occurrence, c.OccurrenceRunID = a.ignored, 1, nil
					if a.run != uuid.Nil {
						c.OccurrenceRunID = &a.run
					}
					answer, err := calls.Resolve(context.Background(), f.engine, f.project, c)
					var changed *calls.RunChangedError
					if errors.As(err, &changed) {
						a.run, a.ignored = changed.RunID, changed.IgnoreArgs
						continue
					}
					require.NoError(t, err)
					return c, answer
				}
				require.Fail(t, "the call finds no key")
				return nil, calls.Answer{}
			}
			c, answer := begin(one, mergeArgs("a"), 1)
			require.Equal(t, calls.ActionExecute, answer.Action)
			one.end(c, &answer, calls.Completion{Result: json.RawMessage(`{"merged": 1}`), Undelivered: &undelivered})
			f.usePolicy(t, tt.second)
			_, again := begin(connect("two"), mergeArgs(tt.retry), 2)
			assert.Equal(t, tt.want, again.Action)
			if tt.want == calls.ActionReplay {
				assert.Equal(t, answer.Step.RunID, again.Step.RunID)
			} else {
				assert.NotEqual(t, answer.Step.RunID, again.Step.RunID)
			}
		})
	}
}

// The policy of the run with the lost answer cannot be read any more. Then nothing tells whether the retry
// in another run is an equal call, so it does not run.
func TestALostAnswerInARunWithADamagedPolicy(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, ignoreRequestID)
	group, undelivered := "agent", true
	begin := func(id string, trace int) (*shimAgent, *calls.Call, calls.Answer, error) {
		a := f.unfixed(t, &journal.Executor{ID: id, CaptureGroup: &group})
		c := a.mergeCall(mergeArgs(id))
		c.PassID, c.Trace, c.IgnoreArgs = group, traced(trace), []string{"$.request_id"}
		answer, err := calls.Resolve(context.Background(), f.engine, f.project, c)
		return a, c, answer, err
	}
	one, c, answer, err := begin("one", 1)
	require.NoError(t, err)
	one.end(c, &answer, calls.Completion{Result: json.RawMessage(`{"merged": 1}`), Undelivered: &undelivered})
	f.usePolicy(t, ignoreRequestID)
	f.exec(t, `UPDATE engine_policy SET doc = '{"servers": {"github": {"tools": [{"match": "merge", "ignore_args": ["$..x"]}]}}}' WHERE version = 1`)
	_, _, _, err = begin("two", 2)
	assert.ErrorIs(t, err, calls.ErrInvalidPolicy)
}

// A user decides that a write in doubt runs again. It runs with the arguments that the gate
// shows, also with the ignored ones of the first call, and the answer says so to the caller.
func TestTheArgumentsOfAWriteThatRunsAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, ignoreRequestID)
	a := f.shim(t, "a")
	c, first := a.merge(mergeArgs("a"))
	lost := "the answer is lost"
	a.end(c, &first, calls.Completion{Error: &lost, OutcomeUnknown: true})
	c, waits := a.merge(mergeArgs("b"))
	require.Equal(t, calls.ActionWait, waits.Action)
	require.Equal(t, journal.GateKindInDoubt, waits.Gate.Kind)
	decideGate(t, f, f.project, waits.Gate.ID, gates.Decision{Verdict: journal.GateVerdictApprove})
	claimed, err := calls.Claim(context.Background(), f.engine, f.project, waits.Step.RunID, waits.Step.Seq,
		calls.Claimant{ClientCallID: c.ClientCallID, ExecutorID: a.id}, 0)
	require.NoError(t, err)
	require.Equal(t, calls.ActionExecute, claimed.Action, claimed.Reason)
	reads, err := f.engine.Journal(context.Background())
	require.NoError(t, err)
	input, err := reads.Value(context.Background(), *claimed.Step.Input)
	require.NoError(t, err)
	if claimed.Step.EffectiveInput != nil {
		input, err = reads.Value(context.Background(), *claimed.Step.EffectiveInput)
		require.NoError(t, err)
	}
	assert.JSONEq(t, string(claimed.Value), string(input), "the recorded arguments are those that run")
	assert.JSONEq(t, mergeArgs("a"), string(input))
	shown, err := reads.Value(context.Background(), *waits.Gate.Input)
	require.NoError(t, err)
	assert.JSONEq(t, string(shown), string(input))
}

// A write in doubt of an idempotent tool runs again without a gate. It runs with the request id that may
// have run: a tool can be idempotent only because it knows the id again, and a new one would run the
// write twice.
func TestAnIdempotentWriteRunsAgainWithItsRequestID(t *testing.T) {
	t.Parallel()
	const charge = `{"match": "merge", "idempotent": true, "ignore_args": ["$.request_id"]}`
	for _, server := range []string{"github", "sdk"} {
		t.Run(server, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, fmt.Sprintf(`{"servers": {%q: {"tools": [%s]}}}`, server, charge))
			a := f.shim(t, "a")
			begin := func(id string) (*calls.Call, calls.Answer) {
				if server == "sdk" {
					c := a.toolCall("merge", mergeArgs(id))
					return c, f.begin(t, c)
				}
				return a.merge(mergeArgs(id))
			}
			c, first := begin("a")
			lost := "the answer is lost"
			a.end(c, &first, calls.Completion{Error: &lost, OutcomeUnknown: true})
			_, again := begin("b")
			require.Equal(t, calls.ActionExecute, again.Action)
			assert.Equal(t, first.Step.Seq, again.Step.Seq)
			assert.JSONEq(t, mergeArgs("a"), string(again.Value))
			assert.Equal(t, first.Step.Input, again.Step.Input, "the step shows what runs")
		})
	}
}

// An approval is for the arguments that its gate shows, the ignored ones too: also from a run that
// ignores others.
func TestAnApprovalAndIgnoredArguments(t *testing.T) {
	t.Parallel()
	const ask = `{"servers": {"github": {"tools": [{"match": "merge", "verdict": "require_approval", "gate_timeout": "1h"%s}]}}}`
	ignoring, plain := fmt.Sprintf(ask, `, "ignore_args": ["$.request_id"]`), fmt.Sprintf(ask, "")
	for _, tt := range []struct {
		name, first, second, retry string
		covered                    bool
	}{
		{"the same", ignoring, ignoring, "a", true},
		{"another request id", ignoring, ignoring, "b", false},
		{"the same, ignored in the second run only", plain, ignoring, "a", true},
		{"another request id, ignored in the second run only", plain, ignoring, "b", false},
		{"the same, ignored in the first run only", ignoring, plain, "a", true},
		{"another request id, ignored in the first run only", ignoring, plain, "b", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, tt.first)
			one := f.unfixed(t, &journal.Executor{ID: "one"})
			c, held := one.merge(mergeArgs("a"))
			require.Equal(t, calls.ActionWait, held.Action)
			require.NoError(t, calls.Withdraw(context.Background(), f.engine, f.project, one.id, c.ClientCallID))
			decideGate(t, f, f.project, held.Gate.ID, gates.Decision{Verdict: journal.GateVerdictApprove})

			f.usePolicy(t, tt.second)
			_, answer := f.unfixed(t, &journal.Executor{ID: "two"}).merge(mergeArgs(tt.retry))
			require.Equal(t, calls.ActionWait, answer.Action)
			assert.Equal(t, tt.covered, answer.Gate.ID == held.Gate.ID)
		})
	}
}

// An approval of these arguments for the rest of the run is for the ignored ones too, as they were
// shown. One of the tool covers them all.
func TestAnApprovalForTheRunAndIgnoredArguments(t *testing.T) {
	t.Parallel()
	for _, scope := range []journal.GateScope{journal.GateScopeRunToolArgs, journal.GateScopeRunTool} {
		t.Run(string(scope), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, `{"servers": {"github": {"tools": [{"match": "merge", "verdict": "require_approval", "ignore_args": ["$.request_id"]}]}}}`)
			a := f.shim(t, "a")
			approved := func(id string) *calls.Answer {
				c, answer := a.merge(mergeArgs(id))
				if answer.Action == calls.ActionWait {
					return nil
				}
				require.Equal(t, calls.ActionExecute, answer.Action)
				a.end(c, &answer, calls.Completion{Result: json.RawMessage(`{}`)})
				return &answer
			}
			c, held := a.merge(mergeArgs("a"))
			f.decide(t, &held, scoped(scope))
			ran := f.claim(t, &held, c)
			require.Equal(t, calls.ActionExecute, ran.Action)
			a.end(c, &ran, calls.Completion{Result: json.RawMessage(`{}`)})
			assert.NotNil(t, approved("a"))
			assert.Equal(t, scope == journal.GateScopeRunTool, approved("b") != nil)
		})
	}
}

// A person edited the arguments of a write, and its answer is lost. A retry with another request id
// sends the edited ones again.
func TestEditedArgumentsAndIgnoredOnesInDoubt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"github": {"tools": [{"match": "merge", "verdict": "require_approval", "ignore_args": ["$.request_id"]}]}}}`)
	a := f.shim(t, "a")
	c, held := a.merge(mergeArgs("a"))
	const edited = `{"pr": 7, "request_id": "a"}`
	f.decide(t, &held, edits(edited))
	ran := f.claim(t, &held, c)
	require.Equal(t, calls.ActionExecute, ran.Action)
	lost, undelivered := "the answer is lost", true
	a.end(c, &ran, calls.Completion{Error: &lost, OutcomeUnknown: true, Undelivered: &undelivered})
	again, doubt := a.merge(mergeArgs("b"))
	require.Equal(t, calls.ActionWait, doubt.Action)
	require.Equal(t, journal.GateKindInDoubt, doubt.Gate.Kind)
	require.Equal(t, ran.Step.Seq, doubt.Step.Seq)
	f.decide(t, &doubt, gates.Decision{Verdict: journal.GateVerdictApprove})
	rerun := f.claim(t, &doubt, again)
	require.Equal(t, calls.ActionExecute, rerun.Action, rerun.Reason)
	assert.JSONEq(t, edited, string(rerun.Value))
}

// An armed replay holds a write that its set has, by the arguments that count in the source.
func TestAnArmedReplayAndIgnoredArguments(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		f.usePolicy(t, ignoreRequestID)
		recorder := f.shim(t, "recorder")
		c, recorded := recorder.merge(mergeArgs("a"))
		recorder.end(c, &recorded, calls.Completion{Result: json.RawMessage(`{"merged": 1}`)})
		recorder.die()
		f.fork(t, &calls.Fork{})
		fork := f.run.ID
		time.Sleep(time.Hour + time.Minute) // it holds only a write that equals a step of its set
		f.usePolicy(t, `{"servers": {}}`)
		_, answer := f.unfixed(t, &journal.Executor{ID: "other"}).merge(mergeArgs("b"))
		require.Equal(t, calls.ActionWait, answer.Action)
		assert.Equal(t, fork, answer.Gate.OriginRunID)
		_, answer = f.unfixed(t, &journal.Executor{ID: "another"}).merge(`{"pr": 9}`)
		assert.Equal(t, calls.ActionExecute, answer.Action)
	})
}
