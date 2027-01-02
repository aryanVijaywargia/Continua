package calls_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/proc"
	"github.com/aryanvijaywargia/continua/internal/engine/undo"
)

// fork forks the fixture's run, and makes the fork the fixture's run. It returns the source.
func (f *fixture) fork(t *testing.T, fork *calls.Fork) journal.Run {
	t.Helper()
	source := f.run
	run, err := calls.ForkRun(context.Background(), f.engine, f.project, source.ID, fork)
	require.NoError(t, err)
	f.run = run
	return source
}

func through(n int64) *int64 { return &n }

// self is the process of the test, which lives until the test ends.
func self(t *testing.T) journal.Process {
	t.Helper()
	info, err := proc.Read(os.Getpid())
	require.NoError(t, err)
	return journal.Process{PID: int64(os.Getpid()), StartTime: info.Start}
}

// unboundWrite makes a write to the server from the executor of a shim that nothing binds to a
// run, and returns its answer.
func (f *fixture) unboundWrite(t *testing.T, id, server, args string) calls.Answer {
	t.Helper()
	c := f.connect(t, &journal.Executor{ID: id}).mergeCall(args)
	c.Server = &server
	answer, err := calls.Resolve(context.Background(), f.engine, f.project, c)
	require.NoError(t, err)
	return answer
}

// A fork through step N serves the N recorded results, and then runs live (#592).
func TestAForkServesNRecordedResultsThenRunsLive(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {}}`)
	recorder := f.attach(t, "recorder")
	for _, pr := range []string{"1", "2", "3", "4"} {
		f.record(t, recorder.mergeCall(`{"pr": `+pr+`}`), `{"merged": `+pr+`}`)
	}
	source := f.fork(t, &calls.Fork{ThroughSeq: through(2)})
	assert.Equal(t, journal.RunStatusArmed, f.run.Status)
	assert.Equal(t, journal.RunModeReplay, f.run.Mode)
	assert.Equal(t, source.ID, *f.run.SourceRunID)
	assert.Equal(t, int64(2), *f.run.ReplayThroughSeq)
	assert.Equal(t, source.PolicyVersion, f.run.PolicyVersion)
	assert.NotEqual(t, source.TraceID, f.run.TraceID)

	var upstream toyUpstream
	agent := f.attach(t, "agent")
	for i, pr := range []string{"1", "2", "3", "4"} {
		it := replayItem{kind: "merge"}
		c := agent.mergeCall(`{"pr": ` + pr + `}`)
		answer, err := upstream.run(f, it, c, `{"merged": "live"}`, false, false)
		require.NoError(t, err)
		if i < 2 {
			require.Equal(t, calls.ActionReplay, answer.Action, pr)
			assert.JSONEq(t, `{"merged": `+pr+`}`, string(answer.Value))
			assert.Equal(t, int64(i+1), *answer.Step.SourceSeq)
			continue
		}
		assert.Equal(t, calls.ActionExecute, answer.Action, pr)
		assert.False(t, answer.Step.Diverged, pr)
	}
	assert.Equal(t, int64(2), upstream.writes.Load())
	assert.NotEqual(t, journal.RunStatusArmed, f.detail(t).Status, "the first call bound the fork")
}

// A fork through step 0 replays nothing: its first call runs live.
func TestAForkThroughZeroRunsLive(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.fork(t, &calls.Fork{ThroughSeq: through(0)})
	assert.Equal(t, calls.ActionExecute, f.begin(t, f.attach(t, "agent").mergeCall(`{"pr": 1}`)).Action)
}

// An override replaces the result of one recorded step, an error too. It is served once, to a
// call that hits its step, as the recorded result would be.
func TestAnOverrideReplacesOneRecordedResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 2}`)
	failing := recorder.mergeCall(`{"pr": 2}`)
	begun := f.begin(t, failing)
	refused := "refused"
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, begun.Step.Seq,
		&calls.Completion{ClientCallID: failing.ClientCallID, Error: &refused})
	require.NoError(t, err)
	f.fork(t, &calls.Fork{Overrides: []calls.Override{
		{Seq: 1, Output: json.RawMessage(`{"merged": "edited"}`)},
		{Seq: 3, Output: json.RawMessage(`{"merged": "fixed"}`)},
	}})
	require.Len(t, f.run.Overrides, 2)

	agent := f.attach(t, "agent")
	for _, want := range []struct {
		args, result string
		seq          int64
	}{
		{`{"pr": 2}`, `{"merged": "fixed"}`, 3},
		{`{"pr": 1}`, `{"merged": "edited"}`, 1},
		{`{"pr": 1}`, `{"merged": 2}`, 2},
	} {
		answer := f.begin(t, agent.mergeCall(want.args))
		require.Equal(t, calls.ActionReplay, answer.Action, want.args)
		assert.JSONEq(t, want.result, string(answer.Value), want.args)
		assert.Equal(t, want.seq, *answer.Step.SourceSeq)
		assert.Equal(t, journal.StepStatusReplayed, answer.Step.Status)
		assert.False(t, answer.Step.IsError)
		assert.Nil(t, answer.Step.Error)
	}
	assert.Equal(t, calls.ActionExecute, f.begin(t, agent.mergeCall(`{"pr": 1}`)).Action, "each step is used once")
}

func TestForksThatAreRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.abandon(t, recorder.mergeCall(`{"pr": 2}`))
	output, unknown := json.RawMessage(`{"merged": 0}`), calls.UnknownAgent
	tests := []struct {
		name string
		fork calls.Fork
	}{
		{name: "negative through_seq", fork: calls.Fork{ThroughSeq: through(-1)}},
		{name: "an unknown agent", fork: calls.Fork{CaptureGroup: &unknown}},
		{name: "seq 0", fork: calls.Fork{Overrides: []calls.Override{{Seq: 0, Output: output}}}},
		{name: "after through_seq", fork: calls.Fork{ThroughSeq: through(1), Overrides: []calls.Override{{Seq: 2, Output: output}}}},
		{name: "two overrides of a step", fork: calls.Fork{Overrides: []calls.Override{{Seq: 1, Output: output}, {Seq: 1, Output: output}}}},
		{name: "no output", fork: calls.Fork{Overrides: []calls.Override{{Seq: 1}}}},
		{name: "no step", fork: calls.Fork{Overrides: []calls.Override{{Seq: 9, Output: output}}}},
		{name: "no result", fork: calls.Fork{Overrides: []calls.Override{{Seq: 2, Output: output}}}},
	}
	for _, tt := range tests {
		_, err := calls.ForkRun(context.Background(), f.engine, f.project, f.run.ID, &tt.fork)
		assert.ErrorIs(t, err, calls.ErrInvalidFork, tt.name)
	}
	for _, project := range []uuid.UUID{f.project, f.otherProject(t)} {
		_, err := calls.ForkRun(context.Background(), f.engine, project, uuid.New(), &calls.Fork{})
		assert.ErrorIs(t, err, journal.ErrNotFound)
	}
	_, err := calls.ForkRun(context.Background(), f.engine, f.otherProject(t), f.run.ID, &calls.Fork{})
	assert.ErrorIs(t, err, journal.ErrNotFound, "a run of another project")
}

// `continua run --fork` sends its process: a fork that it sends again is the same fork, and its
// shims bind to it by their process chain.
func TestAForkOfAContinuaRunProcess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	process := journal.Process{PID: 77, StartTime: 9}
	source := f.fork(t, &calls.Fork{Process: &process})
	again, err := calls.ForkRun(ctx, f.engine, f.project, source.ID, &calls.Fork{Process: &process})
	require.NoError(t, err)
	assert.Equal(t, f.run.ID, again.ID)

	shim := f.connect(t, &journal.Executor{ID: "shim", PIDChain: []journal.Process{{PID: 78, StartTime: 10}, process}})
	assert.Equal(t, journal.RunStatusOpen, f.detail(t).Status, "the shim bound the fork")
	_, answer := shim.call(`{"pr": 1}`, nil)
	assert.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, f.run.ID, answer.Step.RunID)

	// A fork that ended is not sent again: the process forks anew.
	f.endRun(t, f.project, f.run.ID)
	next, err := calls.ForkRun(ctx, f.engine, f.project, source.ID, &calls.Fork{Process: &process})
	require.NoError(t, err)
	assert.NotEqual(t, f.run.ID, next.ID)
}

// While a replay is armed and no shim is bound to it, a write of a shim that nothing binds to a
// run, to a server of the source run, waits on an approval gate in its own run, and nothing goes
// upstream (#592). The arm ends when a caller binds the replay, or when it ends.
func TestAnArmedReplayHoldsTheWritesOfUnboundShims(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"bind", "finish", "release"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, shortGrace)
			f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
			source := f.run
			f.fork(t, &calls.Fork{})
			fork := f.run

			var upstream toyUpstream
			unbound := f.connect(t, &journal.Executor{ID: "unbound", PIDChain: []journal.Process{{PID: 5, StartTime: 1}}})
			call := func(server, args string) calls.Answer {
				c := unbound.mergeCall(args)
				c.Server = &server
				answer, err := calls.Resolve(ctx, f.engine, f.project, c)
				require.NoError(t, err)
				if answer.Action == calls.ActionExecute {
					upstream.writes.Add(1)
				}
				return answer
			}
			for _, args := range []string{`{"pr": 1}`, `{"pr": 2}`} {
				answer := call("github", args)
				require.Equal(t, calls.ActionWait, answer.Action, args)
				assert.Equal(t, journal.GateKindApproval, answer.Gate.Kind)
				assert.Equal(t, journal.GateStatusPending, answer.Gate.Status)
				assert.Equal(t, fork.ID, answer.Gate.OriginRunID, "the gate names the armed replay")
				assert.NotEqual(t, fork.ID, answer.Step.RunID, "the gate is in the run of the shim")
				assert.NotEqual(t, source.ID, answer.Step.RunID)
				assert.Equal(t, journal.StepStatusAwaitingGate, answer.Step.Status)
				assert.False(t, answer.Step.Diverged)
			}
			assert.Zero(t, upstream.writes.Load())
			assert.Equal(t, calls.ActionExecute, call("slack", `{"text": "hi"}`).Action, "a server that the source did not call")

			switch end {
			case "bind":
				f.connect(t, &journal.Executor{ID: "bound", RunID: &fork.ID})
			case "finish":
				_, err := calls.EndRun(ctx, f.engine, f.project, fork.ID, &calls.RunEnd{Status: journal.RunStatusCompleted})
				require.NoError(t, err)
			case "release":
				_, err := calls.ReleaseRun(ctx, f.engine, f.project, fork.ID)
				require.NoError(t, err)
			}
			assert.Equal(t, calls.ActionExecute, call("github", `{"pr": 3}`).Action)
		})
	}
}

// A compensation is no call that the replay makes, so its server is not held (#602).
func TestAnArmedReplayOfAnUndoneRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.usePolicy(t, `{"servers": {"github": {"tools": [{"match": "merge", "undo": {"server": "git", "tool": "revert", "args": {}}}]}}}`)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"content": []}`)
	first := int64(1)
	plan, err := undo.Start(context.Background(), f.engine, f.project, f.run.ID, &undo.Selection{From: &first}, false)
	require.NoError(t, err)
	require.NotNil(t, plan.Items[0].Compensation)
	f.fork(t, &calls.Fork{})
	answer := f.unboundWrite(t, "unbound", "git", `{}`)
	assert.Equal(t, calls.ActionExecute, answer.Action, "the source called no tool of git itself")
}

// A shim bound to a run, by CONTINUA_RUN_ID or by a trace that names the run, is not held.
func TestAnArmedReplayDoesNotHoldABoundShim(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	live := f.run
	f.fork(t, &calls.Fork{})

	fixed := f.connect(t, &journal.Executor{ID: "fixed", RunID: &live.ID})
	_, answer := fixed.call(`{"pr": 2}`, nil)
	assert.Equal(t, calls.ActionExecute, answer.Action)
	_, answer = f.connect(t, &journal.Executor{ID: "named"}).call(`{"pr": 3}`, named(live.ID))
	assert.Equal(t, calls.ActionExecute, answer.Action)
	assert.Equal(t, journal.RunStatusArmed, f.detail(t).Status)
}

// "Arm the next run": a fork for a capture group gets the next run of a shim of the group.
func TestAForkArmedForACaptureGroup(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	group := "pid:40:5"
	f.fork(t, &calls.Fork{CaptureGroup: &group})

	other := "pid:41:5"
	_, answer := f.connect(t, &journal.Executor{ID: "other", CaptureGroup: &other}).call(`{"pr": 1}`, nil)
	assert.Equal(t, calls.ActionWait, answer.Action, "a shim of another agent is held")

	shim := f.connect(t, &journal.Executor{ID: "member", CaptureGroup: &group})
	_, answer = shim.call(`{"pr": 1}`, nil)
	require.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, f.run.ID, answer.Step.RunID)
	assert.Equal(t, journal.RunStatusOpen, f.detail(t).Status)
	_, answer = shim.call(`{"pr": 2}`, nil)
	assert.Equal(t, calls.ActionExecute, answer.Action, "the set is used up")
	assert.Equal(t, f.run.ID, answer.Step.RunID)
}

func TestBindAndReleaseARun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	live := f.run
	f.fork(t, &calls.Fork{})

	process, launch := self(t), &journal.Launch{Argv: []string{"claude"}, Cwd: "/work"}
	bound, err := calls.BindRun(ctx, f.engine, f.project, f.run.ID, process, launch)
	require.NoError(t, err)
	assert.Equal(t, &process, bound.Process)
	assert.Equal(t, launch, bound.Launch)
	assert.Equal(t, journal.RunStatusArmed, bound.Status, "a shim binds it, not the process")
	again, err := calls.BindRun(ctx, f.engine, f.project, f.run.ID, process, nil)
	require.NoError(t, err)
	assert.Equal(t, bound, again)
	other := journal.Process{PID: process.PID, StartTime: process.StartTime + 1}
	_, err = calls.BindRun(ctx, f.engine, f.project, f.run.ID, other, nil)
	require.ErrorIs(t, err, calls.ErrNotArmed, "the run has a process that lives")
	_, err = calls.BindRun(ctx, f.engine, f.project, live.ID, process, nil)
	require.ErrorIs(t, err, calls.ErrNotArmed)

	released, err := calls.ReleaseRun(ctx, f.engine, f.project, f.run.ID)
	require.NoError(t, err)
	assert.True(t, released.ReplayReleased)
	again, err = calls.ReleaseRun(ctx, f.engine, f.project, f.run.ID)
	require.NoError(t, err)
	assert.Equal(t, released, again)
	_, err = calls.ReleaseRun(ctx, f.engine, f.project, live.ID)
	require.ErrorIs(t, err, calls.ErrNotReplay)

	f.run = live
	f.fork(t, &calls.Fork{})
	f.endRun(t, f.project, f.run.ID)
	_, err = calls.ReleaseRun(ctx, f.engine, f.project, f.run.ID)
	require.ErrorIs(t, err, calls.ErrRunEnded)
}

// An arm that nobody will bind holds nothing: one whose `continua run --fork` process is gone,
// one whose source run was deleted, and one whose replay set has no call of the server.
func TestAStaleArmHoldsNothing(t *testing.T) {
	t.Parallel()
	gone := journal.Process{PID: 1 << 30, StartTime: 1}
	tests := []struct {
		name         string
		fork         calls.Fork
		deleteSource bool
	}{
		{name: "a process that is gone", fork: calls.Fork{Process: &gone}},
		{name: "a source that was deleted", deleteSource: true},
		{name: "through step 0", fork: calls.Fork{ThroughSeq: through(0)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
			source := f.fork(t, &tt.fork)
			if tt.deleteSource {
				f.exec(t, fmt.Sprintf(`DELETE FROM traces WHERE id = '%s'`, source.TraceID))
			}
			for i, server := range []string{"github", "slack"} {
				answer := f.unboundWrite(t, fmt.Sprintf("shim %d", i), server, `{"pr": 2}`)
				assert.Equal(t, calls.ActionExecute, answer.Action, server)
			}
			assert.Equal(t, journal.RunStatusArmed, f.detail(t).Status)
		})
	}

	// The process of `continua run --fork` holds while it lives, and a new one can bind the run
	// when it is gone.
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	live := self(t)
	f.run = f.fork(t, &calls.Fork{Process: &live})
	assert.Equal(t, calls.ActionWait, f.unboundWrite(t, "shim", "github", `{"pr": 2}`).Action)
	f.fork(t, &calls.Fork{Process: &gone})
	bound, err := calls.BindRun(context.Background(), f.engine, f.project, f.run.ID, live, nil)
	require.NoError(t, err)
	assert.Equal(t, &live, bound.Process)
}

// A fork that nobody starts holds the writes of other agents for an hour, and not until a person
// ends it (#756). After that it holds only a write that would repeat a recorded one: the agent of
// the fork can have started without its CONTINUA_RUN_ID. An agent can still start on it later.
func TestAForkThatNobodyStarts(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		recorder := f.attach(t, "recorder")
		f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
		require.Equal(t, calls.ActionExecute, f.begin(t, recorder.mergeCall(`{"pr": 4}`)).Action)
		f.fork(t, &calls.Fork{})
		time.Sleep(59 * time.Minute)
		held := f.unboundWrite(t, "shim 1", "github", `{"pr": 2}`)
		assert.Equal(t, calls.ActionWait, held.Action)
		time.Sleep(2 * time.Minute)
		assert.Equal(t, calls.ActionExecute, f.unboundWrite(t, "shim 2", "github", `{"pr": 2}`).Action)
		assert.Equal(t, calls.ActionWait, f.unboundWrite(t, "shim 2b", "github", `{"pr": 1}`).Action, "a recorded write")
		assert.Equal(t, calls.ActionWait, f.unboundWrite(t, "shim 2c", "github", `{"pr": 4}`).Action, "it may have run")

		process := self(t)
		bound, err := calls.BindRun(context.Background(), f.engine, f.project, f.run.ID, process, nil)
		require.NoError(t, err)
		assert.Equal(t, journal.RunStatusArmed, bound.Status)
		assert.Equal(t, calls.ActionWait, f.unboundWrite(t, "shim 3", "github", `{"pr": 3}`).Action, "its agent starts")
	})
}

// A fork without through_seq replays the steps that its source has when it forks: a source that
// still runs does not add to the set.
func TestAForkReplaysTheStepsOfItsSourceAtTheFork(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	source := f.fork(t, &calls.Fork{})
	fork := f.run
	assert.Equal(t, int64(1), *fork.ReplayThroughSeq)

	f.run = source
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	f.run = fork
	agent := f.attach(t, "agent")
	assert.Equal(t, calls.ActionReplay, f.begin(t, agent.mergeCall(`{"pr": 1}`)).Action)
	assert.Equal(t, calls.ActionExecute, f.begin(t, agent.mergeCall(`{"pr": 2}`)).Action, "an extra call")
}

// A run that replayed and went live is not the replay of an armed fork: its unbound writes wait
// as those of a live run do.
func TestAnArmedReplayHoldsTheWritesOfAReleasedReplay(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	source := f.run
	group := "pid:40:5"
	f.fork(t, &calls.Fork{CaptureGroup: &group})
	shim := f.connect(t, &journal.Executor{ID: "member", CaptureGroup: &group})
	_, answer := shim.call(`{"pr": 1}`, nil)
	require.Equal(t, calls.ActionReplay, answer.Action)
	released := f.run
	_, err := calls.ReleaseRun(context.Background(), f.engine, f.project, released.ID)
	require.NoError(t, err)

	f.run = source
	f.fork(t, &calls.Fork{})
	_, answer = shim.call(`{"pr": 2}`, nil)
	require.Equal(t, calls.ActionWait, answer.Action)
	assert.Equal(t, released.ID, answer.Step.RunID)
	assert.Equal(t, f.run.ID, answer.Gate.OriginRunID)
}

// CONTINUA_RUN_ID, and the process of `continua run --fork`, bind an armed run only in the project
// of the shim: a shim of another project does not end the arm.
func TestAShimOfAnotherProjectDoesNotBindAFork(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	process := self(t)
	f.fork(t, &calls.Fork{Process: &process})
	register := func(project uuid.UUID, e *journal.Executor) {
		e.Kind, e.Cwd = journal.ExecutorKindShim, "/work"
		registered, err := calls.RegisterExecutor(context.Background(), f.engine, project, e)
		require.NoError(t, err)
		assert.Equal(t, f.run.ID, *registered.RunID)
	}
	other := f.otherProject(t)
	register(other, &journal.Executor{ID: "by id", RunID: &f.run.ID})
	register(other, &journal.Executor{ID: "by process", PIDChain: []journal.Process{process}})
	assert.Equal(t, journal.RunStatusArmed, f.detail(t).Status)
	register(f.project, &journal.Executor{ID: "its own", PIDChain: []journal.Process{process}})
	assert.Equal(t, journal.RunStatusOpen, f.detail(t).Status)
}

// The source can end while a write waits for an approval of the policy. The fork asks for that write
// itself, so it is no reason to hold the writes after it: the fork is at its live frontier.
func TestAForkOfARunThatWaitedForAnApproval(t *testing.T) {
	t.Parallel()
	for name, withdrawn := range map[string]bool{"killed": false, "after the hold": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, mergePolicy(askPolicy))
			source := f.attach(t, "source")
			f.record(t, source.stepCall("build", `{}`), `{"built": 1}`)
			c := source.mergeCall(`{"pr": 1}`)
			held := f.begin(t, c)
			require.Equal(t, calls.ActionWait, held.Action)
			if withdrawn {
				require.NoError(t, calls.Withdraw(context.Background(), f.engine, f.project, source.id, c.ClientCallID))
			}
			source.die()

			f.replay(t, 0)
			fork := f.attach(t, "fork")
			require.Equal(t, calls.ActionReplay, f.begin(t, fork.stepCall("build", `{}`)).Action)
			c = fork.mergeCall(`{"pr": 1}`)
			answer := f.begin(t, c)
			require.Equal(t, calls.ActionWait, answer.Action)
			assert.Equal(t, journal.GateKindApproval, answer.Gate.Kind)
			assert.Equal(t, held.Gate.ID, answer.Gate.ID, "the caller of the source is gone")
			f.decide(t, &answer, gates.Decision{Verdict: journal.GateVerdictApprove})
			require.Equal(t, calls.ActionExecute, f.claim(t, &answer, c).Action)
			assert.Equal(t, calls.ActionExecute, f.begin(t, fork.stepCall("deploy", `{}`)).Action)
		})
	}
}
