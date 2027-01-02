package calls_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// idle is the time without a call after which a connection starts a new run.
const idle = 10 * time.Minute

// connection is an agent that does not know the runs of its calls. It counts its calls for
// the run of the last one, and again when the server says that the run is another one, as
// the shim does.
type connection struct {
	*agent
	t *testing.T
	// pass is the pass of the calls. "" is one of the connection itself.
	pass    string
	project uuid.UUID
	run     uuid.UUID
	// made counts the calls by run and arguments, and moved the answers that named another run.
	made  map[string]int64
	moved int
	// otherRuns is how many more runs can turn out to have an equal write that the agent
	// cancelled while a call is on its way.
	otherRuns int
	// lose is nil, or reports whether the answer of a begin is lost: then the begin goes again.
	lose func() bool
	// old is a shim that does not say whether the agent got a recorded error.
	old bool
}

// connect registers e and attaches it. Its directory is /work unless it has one.
func (f *fixture) connect(t *testing.T, e *journal.Executor) *connection {
	t.Helper()
	ctx := context.Background()
	e.Kind, e.Cwd = journal.ExecutorKindShim, cmp.Or(e.Cwd, "/work")
	_, err := calls.RegisterExecutor(ctx, f.engine, f.project, e)
	require.NoError(t, err)
	detach, err := f.engine.Attach(ctx, e.ID)
	require.NoError(t, err)
	t.Cleanup(detach)
	return &connection{
		agent: &agent{f: f, id: e.ID, occurrence: map[string]int64{}, die: detach},
		t:     t, project: f.project, made: map[string]int64{},
	}
}

func (c *connection) count(args string) string { return c.run.String() + args }

// try makes a call of github/merge with a trace context, which can be nil.
func (c *connection) try(args string, tc *calls.TraceContext) (*calls.Call, calls.Answer, error) {
	call := c.mergeCall(args)
	call.Trace, call.ConfirmsErrors = tc, !c.old
	if c.pass != "" {
		call.PassID = c.pass
	}
	for range c.otherRuns + 2 {
		call.Occurrence, call.OccurrenceRunID = c.made[c.count(args)]+1, nil
		if c.run != uuid.Nil {
			run := c.run
			call.OccurrenceRunID = &run
		}
		answer, err := calls.Resolve(context.Background(), c.f.engine, c.project, call)
		for c.lose != nil && c.lose() {
			answer, err = calls.Resolve(context.Background(), c.f.engine, c.project, call)
		}
		var changed *calls.RunChangedError
		if errors.As(err, &changed) {
			c.run = changed.RunID
			c.moved++
			continue
		}
		if err == nil {
			c.run = answer.Step.RunID
			c.made[c.count(args)]++
		}
		return call, answer, err
	}
	require.Fail(c.t, "the call moves from run to run")
	return nil, calls.Answer{}, nil
}

func (c *connection) call(args string, tc *calls.TraceContext) (*calls.Call, calls.Answer) {
	c.t.Helper()
	call, answer, err := c.try(args, tc)
	require.NoError(c.t, err)
	return call, answer
}

func (c *connection) end(call *calls.Call, answer *calls.Answer, end calls.Completion) {
	c.t.Helper()
	end.ClientCallID = call.ClientCallID
	_, err := calls.Complete(context.Background(), c.f.engine, c.project, answer.Step.RunID, answer.Step.Seq, &end)
	require.NoError(c.t, err)
}

func (c *connection) loseAnswer(call *calls.Call, answer *calls.Answer) {
	c.t.Helper()
	lost := "the answer is lost"
	c.end(call, answer, calls.Completion{Error: &lost, OutcomeUnknown: true})
}

func (f *fixture) newRunOn(t *testing.T, project uuid.UUID, tc *calls.TraceContext, process *journal.Process) journal.Run {
	t.Helper()
	r := f.newRun()
	r.ProjectID, r.Process = project, process
	run, err := calls.CreateRun(context.Background(), f.engine, r, tc)
	require.NoError(t, err)
	return run
}

func (f *fixture) endRun(t *testing.T, project, run uuid.UUID) {
	t.Helper()
	_, err := calls.EndRun(context.Background(), f.engine, project, run, &calls.RunEnd{Status: journal.RunStatusCancelled})
	require.NoError(t, err)
}

func (f *fixture) otherProject(t *testing.T) uuid.UUID {
	t.Helper()
	project, err := f.db.GetOrCreateProjectByName(context.Background(), "other")
	require.NoError(t, err)
	return project.ID
}

// traced is the trace context of a call in trace n, which no run has unless a test creates it.
func traced(n int) *calls.TraceContext {
	return &calls.TraceContext{Traceparent: fmt.Sprintf("00-%032x-00f067aa0ba902b7-01", n)}
}

func named(run uuid.UUID) *calls.TraceContext {
	return &calls.TraceContext{Baggage: "continua.run=" + run.String()}
}

// With 10 minutes between two calls the second one starts a new run, in which the calls count
// from 1 again (#584). A result still goes to the run of its call.
func TestAnIdleConnectionStartsANewRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		c := f.connect(t, &journal.Executor{ID: "shim"})
		lateCall, late := c.call(`{}`, nil)
		time.Sleep(idle - time.Second)
		_, second := c.call(`{}`, nil)
		assert.Equal(t, late.Step.RunID, second.Step.RunID)
		assert.EqualValues(t, 2, *second.Step.Occurrence)

		time.Sleep(idle)
		_, third := c.call(`{}`, nil)
		assert.NotEqual(t, late.Step.RunID, third.Step.RunID)
		assert.EqualValues(t, 1, *third.Step.Occurrence)
		assert.Regexp(t, `#1$`, third.Step.StepKey)
		assert.Equal(t, 1, c.moved)

		c.end(lateCall, &late, calls.Completion{Result: json.RawMessage(`"late"`)})
		f.run.ID = late.Step.RunID
		assert.Equal(t, journal.StepStatusCompleted, f.detail(t).Steps[0].Status)

		_, fourth := c.call(`{}`, nil)
		assert.Equal(t, third.Step.RunID, fourth.Step.RunID)
		assert.EqualValues(t, 2, *fourth.Step.Occurrence)
	})
}

// A call that takes long is no idle time: the 10 minutes start at its end.
func TestALongCallIsNotIdleTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		c := f.connect(t, &journal.Executor{ID: "shim"})
		call, first := c.call(`{}`, nil)
		time.Sleep(3 * idle)
		c.end(call, &first, calls.Completion{Result: json.RawMessage(`1`)})
		time.Sleep(idle - time.Second)
		_, second := c.call(`{}`, nil)
		assert.Equal(t, first.Step.RunID, second.Step.RunID)
		time.Sleep(idle)
		_, third := c.call(`{}`, nil)
		assert.NotEqual(t, first.Step.RunID, third.Step.RunID)
	})
}

// A fixed run has no idle time, and no trace without a run changes it.
func TestAFixedRunStays(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		process := journal.Process{PID: 41, StartTime: 7}
		run := f.newRunOn(t, f.project, nil, &process)
		for _, e := range []*journal.Executor{
			{ID: "environment", RunID: &run.ID},
			{ID: "process chain", PIDChain: []journal.Process{{PID: 43, StartTime: 9}, process, {PID: 1}}},
		} {
			c := f.connect(t, e)
			for _, tc := range []*calls.TraceContext{nil, traced(1), nil, traced(2)} {
				_, answer := c.call(`{}`, tc)
				assert.Equal(t, run.ID, answer.Step.RunID, e.ID)
				time.Sleep(2 * idle)
			}
		}
	})
}

// The trace context of a call says which run it joins, but only a trace that has a run, or
// the first one without a run, changes the run. An agent can start a trace for each call.
func TestTraceContextsOfAConnection(t *testing.T) {
	t.Parallel()
	const none = 0
	// The traces 1, 2 and 3 have no run. Trace 8 has run x, and -9 is the baggage of run y.
	for _, tt := range []struct {
		name   string
		fixed  bool
		traces []int
		want   string
	}{
		{name: "no trace", traces: []int{none, none}, want: "aa"},
		{name: "one trace", traces: []int{1, 1}, want: "aa"},
		{name: "a new trace for each call", traces: []int{1, 2, 3}, want: "aaa"},
		{name: "a trace for some calls", traces: []int{1, none, 1, none}, want: "aaaa"},
		{name: "a trace after the first call", traces: []int{none, 1, none, 2}, want: "abbb"},
		{name: "a trace with a run", traces: []int{none, 8, none, 1}, want: "axxx"},
		{name: "baggage", traces: []int{none, -9, none, 1, 8, -9}, want: "ayyyxy"},
		{name: "a fixed run", fixed: true, traces: []int{none, 1, 8, none, -9, 2}, want: "ffxfyf"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			x, y := f.newRunOn(t, f.project, traced(8), nil), f.newRunOn(t, f.project, nil, nil)
			e := &journal.Executor{ID: "shim"}
			names := map[uuid.UUID]string{x.ID: "x", y.ID: "y", f.run.ID: "f"}
			if tt.fixed {
				e.RunID = &f.run.ID
			}
			c := f.connect(t, e)
			var got strings.Builder
			next := 'a'
			for _, trace := range tt.traces {
				tc := traced(trace)
				switch trace {
				case none:
					tc = nil
				case -9:
					tc = named(y.ID)
				}
				_, answer := c.call(`{}`, tc)
				run := answer.Step.RunID
				if names[run] == "" {
					names[run] = string(next)
					next++
				}
				got.WriteString(names[run])
			}
			assert.Equal(t, tt.want, got.String())
		})
	}
}

// A run that a call opens is on the trace of the call.
func TestARunJoinsTheFirstTrace(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	group := "41-7"
	c := f.connect(t, &journal.Executor{ID: "shim", CaptureGroup: &group})
	_, answer := c.call(`{}`, traced(1))
	f.run.ID = answer.Step.RunID
	f.run = f.detail(t).Run
	assert.Equal(t, fmt.Sprintf("%032x", 1), f.trace(t).TraceID)
	assert.Equal(t, &group, f.run.CaptureGroup)
}

// A trace context, and an executor, cannot reach a run of another project, and a run that
// ended gets no call.
func TestRunsThatACallCannotJoin(t *testing.T) {
	t.Parallel()
	process := journal.Process{PID: 41, StartTime: 7}
	for _, tt := range []struct {
		name     string
		executor func(run uuid.UUID) *journal.Executor
		trace    func(run uuid.UUID) *calls.TraceContext
		// other and ended are the errors for a run of another project and for one that ended. A
		// nil one is for a call that gets a new run.
		other, ended error
	}{
		{name: "baggage", trace: named, other: journal.ErrNotFound, ended: calls.ErrRunEnded},
		{name: "trace", trace: func(uuid.UUID) *calls.TraceContext { return traced(1) }, ended: calls.ErrRunEnded},
		{
			name:     "environment",
			executor: func(run uuid.UUID) *journal.Executor { return &journal.Executor{RunID: &run} },
			other:    calls.ErrOtherProject, ended: calls.ErrRunEnded,
		},
		{
			name:     "process chain",
			executor: func(uuid.UUID) *journal.Executor { return &journal.Executor{PIDChain: []journal.Process{process}} },
			other:    calls.ErrOtherProject, ended: calls.ErrRunEnded,
		},
	} {
		for _, ended := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, ended %t", tt.name, ended), func(t *testing.T) {
				t.Parallel()
				f := newFixture(t, shortGrace)
				project, want := f.otherProject(t), tt.other
				if ended {
					project, want = f.project, tt.ended
				}
				run := f.newRunOn(t, project, traced(1), &process)
				if ended {
					f.endRun(t, project, run.ID)
				}
				e, tc := &journal.Executor{}, (*calls.TraceContext)(nil)
				if tt.executor != nil {
					e = tt.executor(run.ID)
				}
				if tt.trace != nil {
					tc = tt.trace(run.ID)
				}
				e.ID = "shim"
				_, answer, err := f.connect(t, e).try(`{}`, tc)
				if want != nil {
					require.ErrorIs(t, err, want)
					return
				}
				require.NoError(t, err)
				assert.NotEqual(t, run.ID, answer.Step.RunID)
			})
		}
	}
}

// A run owns a trace that it took in like its own (#741): another agent process that sends the
// trace joins the run, and its equal write does not run again. That goes before the fixed run of the
// other agent, also after the run ended: else a restart under `continua run` ran the write twice.
func TestARunOwnsATraceThatItTookIn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	owner := f.connect(t, &journal.Executor{ID: "owner"})
	owner.call(`"first"`, traced(1))
	call, write := owner.call(`{}`, traced(2))
	owner.end(call, &write, calls.Completion{Result: json.RawMessage(`{"merged":true}`)})
	owner.die()

	fixed := f.newRunOn(t, f.project, nil, nil)
	other := f.connect(t, &journal.Executor{ID: "other", RunID: &fixed.ID})
	_, again := other.call(`{}`, traced(2))
	assert.Equal(t, calls.ActionReplay, again.Action)
	assert.Equal(t, write.Step.RunID, again.Step.RunID)
	_, untraced := other.call(`{}`, nil)
	assert.Equal(t, calls.ActionExecute, untraced.Action)
	assert.Equal(t, fixed.ID, untraced.Step.RunID)

	f.endRun(t, f.project, write.Step.RunID)
	for _, agent := range []*connection{other, f.connect(t, &journal.Executor{ID: "plain"})} {
		_, _, err := agent.try(`"next"`, traced(2))
		require.ErrorIs(t, err, calls.ErrRunEnded)
		assert.ErrorContains(t, err, "the trace of this call belongs to run "+write.Step.RunID.String()+", which is cancelled")
	}
	_, untraced = other.call(`"next"`, nil)
	assert.Equal(t, fixed.ID, untraced.Step.RunID)
}

// The connection of an executor belongs to one project too.
func TestAConnectionInTwoProjects(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	c := f.connect(t, &journal.Executor{ID: "shim"})
	_, first := c.call(`{}`, nil)
	c.project = f.otherProject(t)
	_, second := c.call(`{}`, nil)
	assert.NotEqual(t, first.Step.RunID, second.Step.RunID)
}

// After the run of the connection ended, the next call opens a new one.
func TestTheRunOfAConnectionEnds(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	c := f.connect(t, &journal.Executor{ID: "shim"})
	_, first := c.call(`{}`, nil)
	f.endRun(t, f.project, first.Step.RunID)
	_, second := c.call(`{}`, nil)
	assert.NotEqual(t, first.Step.RunID, second.Step.RunID)
	assert.EqualValues(t, 1, *second.Step.Occurrence)
}

// The process chain gives an executor the run of the nearest `continua run` (#584).
func TestProcessChain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	inner, outer := journal.Process{PID: 41, StartTime: 7}, journal.Process{PID: 40, StartTime: 5}
	innerRun, outerRun := f.newRunOn(t, f.project, nil, &inner), f.newRunOn(t, f.project, nil, &outer)
	tests := []struct {
		name  string
		run   *uuid.UUID
		chain []journal.Process
		want  *uuid.UUID
	}{
		{name: "nearest", chain: []journal.Process{{PID: 42, StartTime: 8}, inner, outer, {PID: 1}}, want: &innerRun.ID},
		{name: "above", chain: []journal.Process{{PID: 42, StartTime: 8}, outer}, want: &outerRun.ID},
		{name: "a later process with the pid", chain: []journal.Process{{PID: 41, StartTime: 8}}},
		{name: "another process with the start", chain: []journal.Process{{PID: 43, StartTime: 7}}},
		{name: "none"},
		{name: "environment first", run: &outerRun.ID, chain: []journal.Process{inner}, want: &outerRun.ID},
	}
	for _, tt := range tests {
		e, err := calls.RegisterExecutor(ctx, f.engine, f.project, &journal.Executor{
			ID: tt.name, Kind: journal.ExecutorKindShim, Cwd: "/work", RunID: tt.run, PIDChain: tt.chain,
		})
		require.NoError(t, err, tt.name)
		assert.Equal(t, tt.want, e.RunID, tt.name)
	}

	// A program can have one run after the other.
	f.endRun(t, f.project, innerRun.ID)
	next := f.newRunOn(t, f.project, nil, &inner)
	f.endRun(t, f.project, f.newRunOn(t, f.project, nil, &inner).ID)
	e, err := calls.RegisterExecutor(ctx, f.engine, f.project, &journal.Executor{
		ID: "again", Kind: journal.ExecutorKindShim, Cwd: "/work", PIDChain: []journal.Process{inner},
	})
	require.NoError(t, err)
	assert.Equal(t, next.ID, *e.RunID)
}

// A new agent process in the run of `continua run` resumes the calls of the one before, and
// two at the same time both run theirs.
func TestAgentsInOneFixedRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	process := journal.Process{PID: 41, StartTime: 7}
	run := f.newRunOn(t, f.project, nil, &process)
	agent := func(id string) *connection {
		return f.connect(t, &journal.Executor{ID: id, PIDChain: []journal.Process{process}})
	}
	first := agent("first")
	call, answer := first.call(`{}`, nil)
	first.end(call, &answer, calls.Completion{Result: json.RawMessage(`"one"`)})
	first.die()

	second := agent("second")
	_, answer = second.call(`{}`, nil)
	assert.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, run.ID, answer.Step.RunID)
	_, answer = second.call(`{"pr":2}`, nil)
	assert.Equal(t, calls.ActionExecute, answer.Action)
	_, answer = agent("third").call(`{"pr":2}`, nil)
	assert.Equal(t, calls.ActionExecute, answer.Action, "the second agent lives")
}

// No way to another run lets a write run beside an equal one whose outcome the agent does not
// know (#584): the retry goes to the run of that write.
func TestAWriteInDoubtIsFoundInEachRun(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		// leave makes the connection leave the run of the write, and returns the trace context
		// of the retry.
		leave func(f *fixture, c *connection, run uuid.UUID) *calls.TraceContext
	}{
		{"idle", func(_ *fixture, _ *connection, _ uuid.UUID) *calls.TraceContext {
			time.Sleep(idle)
			return nil
		}},
		{"another call after the idle time", func(_ *fixture, c *connection, run uuid.UUID) *calls.TraceContext {
			time.Sleep(idle)
			_, answer := c.call(`"other"`, nil)
			assert.NotEqual(c.t, run, answer.Step.RunID)
			return nil
		}},
		{"a new trace", func(*fixture, *connection, uuid.UUID) *calls.TraceContext { return traced(1) }},
		{"the trace of another run", func(f *fixture, c *connection, _ uuid.UUID) *calls.TraceContext {
			f.newRunOn(c.t, f.project, traced(1), nil)
			return traced(1)
		}},
		{"nothing changes", func(*fixture, *connection, uuid.UUID) *calls.TraceContext { return nil }},
	} {
		for _, detached := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, detached %t", tt.name, detached), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					f := newFixture(t, shortGrace)
					c := f.connect(t, &journal.Executor{ID: "shim"})
					call, write := c.call(`{}`, nil)
					if detached {
						// The connection to the server breaks, and the shim attaches again after the
						// server marked the write.
						c.die()
						time.Sleep(time.Second)
						f.run.ID = write.Step.RunID
						require.Equal(t, journal.StepStatusInDoubt, f.detail(t).Steps[0].Status)
						back, err := f.engine.Attach(context.Background(), c.id)
						require.NoError(t, err)
						t.Cleanup(back)
					} else {
						c.loseAnswer(call, &write)
					}
					run := write.Step.RunID
					tc := tt.leave(f, c, run)

					_, retry := c.call(`{}`, tc)
					assert.Equal(t, calls.ActionWait, retry.Action)
					assert.Equal(t, run, retry.Step.RunID)
					time.Sleep(idle)
					c.end(call, &write, calls.Completion{Result: json.RawMessage(`"late"`)})
					time.Sleep(idle)
					_, retry = c.call(`{}`, tc)
					assert.Equal(t, calls.ActionReplay, retry.Action)
					assert.Equal(t, run, retry.Step.RunID)
					assert.JSONEq(t, `"late"`, string(retry.Value))

					// It knows the outcome now, so the next call is a new one.
					time.Sleep(idle)
					_, next := c.call(`{}`, nil)
					assert.Equal(t, calls.ActionExecute, next.Action)
					assert.NotEqual(t, run, next.Step.RunID)
				})
			})
		}
	}
}

// The trace of a call brought the connection to the run of an earlier pass, which left a write
// in doubt. That one stays visible: no idle time lets a call without the trace leave the run.
func TestAWriteInDoubtOfAnEarlierPassAfterTheIdleTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		first := f.connect(t, &journal.Executor{ID: "first"})
		call, answer := first.call(`"other"`, traced(1))
		first.end(call, &answer, calls.Completion{Result: json.RawMessage(`1`)})
		_, write := first.call(`{}`, nil)
		first.die()
		time.Sleep(time.Second)

		second := f.connect(t, &journal.Executor{ID: "second"})
		second.call(`"other"`, traced(1))
		time.Sleep(idle)
		_, retry := second.call(`{}`, nil)
		assert.Equal(t, calls.ActionWait, retry.Action)
		assert.Equal(t, write.Step.RunID, retry.Step.RunID)

		time.Sleep(idle)
		_, other := second.call(`{}`, traced(2))
		assert.Equal(t, write.Step.RunID, other.Step.RunID, "the pass does not know the outcome")
		_, other = second.call(`"other"`, traced(2))
		assert.Equal(t, write.Step.RunID, other.Step.RunID, "the call with the new trace was no idle time")
		time.Sleep(idle)
		_, other = second.call(`"other"`, traced(2))
		assert.Equal(t, write.Step.RunID, other.Step.RunID, "the run took the trace in (#735)")
		time.Sleep(idle)
		_, other = second.call(`"other"`, traced(3))
		assert.NotEqual(t, write.Step.RunID, other.Step.RunID, "a new trace after the idle time")
	})
}

// The run of a write in doubt can end. Then the retry is refused, and does not run elsewhere.
func TestAWriteInDoubtInARunThatEnded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	c := f.connect(t, &journal.Executor{ID: "shim"})
	call, write := c.call(`{}`, nil)
	c.loseAnswer(call, &write)
	f.endRun(t, f.project, write.Step.RunID)
	_, _, err := c.try(`{}`, nil)
	require.ErrorIs(t, err, calls.ErrRunEnded)
	_, other := c.call(`"other"`, nil)
	assert.Equal(t, calls.ActionExecute, other.Action)
}

// A begin that is sent again stays in its run, also when the connection has another run by
// then. It would get a second step there.
func TestARepeatedBeginStaysInItsRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		c := f.connect(t, &journal.Executor{ID: "shim"})
		c.call(`"first"`, nil)
		call, answer := c.call(`{}`, nil)
		again := func() {
			got, err := calls.Resolve(context.Background(), f.engine, f.project, call)
			require.NoError(t, err)
			assert.Equal(t, answer.Step.RunID, got.Step.RunID)
			assert.Equal(t, answer.Step.Seq, got.Step.Seq)
		}
		again()
		time.Sleep(idle)
		again()
		time.Sleep(idle)
		_, other := c.call(`"other"`, nil)
		assert.NotEqual(t, answer.Step.RunID, other.Step.RunID)
		again()
	})
}

// A call that was counted for another run makes no step, and the run that it needs is there
// for the begin that follows. Two such calls at the same time make one run.
func TestACallCountedForAnotherRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		c := f.connect(t, &journal.Executor{ID: "shim"})
		_, first := c.call(`{}`, nil)
		time.Sleep(idle)
		counted := make([]*calls.Call, 2)
		changed := make([]*calls.RunChangedError, 2)
		for i := range counted {
			counted[i] = c.mergeCall(fmt.Sprint(i))
			counted[i].OccurrenceRunID = &first.Step.RunID
			_, err := calls.Resolve(context.Background(), f.engine, f.project, counted[i])
			require.ErrorAs(t, err, &changed[i])
		}
		assert.Equal(t, changed[0].RunID, changed[1].RunID)
		f.run.ID = changed[0].RunID
		assert.Empty(t, f.detail(t).Steps)
		for i, call := range counted {
			call.OccurrenceRunID = &changed[i].RunID
			answer, err := calls.Resolve(context.Background(), f.engine, f.project, call)
			require.NoError(t, err)
			assert.Equal(t, changed[0].RunID, answer.Step.RunID)
		}
	})
}

// TestRandomConnectionsRunNoWriteInDoubt checks the runs of a long connection from the side
// of the upstream (#584): whatever moves it to another run, no call goes upstream while the
// agent does not know the outcome of an equal one, and each run counts its calls from 1.
func TestRandomConnectionsRunNoWriteInDoubt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		f.exec(t, "PRAGMA synchronous = OFF")
		f.newRunOn(t, f.project, traced(8), nil)
		f.newRunOn(t, f.project, traced(9), nil)
		for seed := range modelSeeds(t) {
			random := rand.New(rand.NewPCG(seed, 584))
			c := f.connect(t, &journal.Executor{ID: fmt.Sprintf("shim %d", seed)})
			type made struct {
				call   *calls.Call
				answer calls.Answer
			}
			// doubt has the writes whose outcome is not known, by their arguments.
			doubt := map[string]made{}
			counts := map[uuid.UUID]map[string][]int64{}
			var log []string
			for step := range 40 {
				args := fmt.Sprint(random.IntN(2))
				var tc *calls.TraceContext
				switch random.IntN(5) {
				case 0:
					tc = traced(int(seed)*1000 + step + 100) // a new trace
				case 1:
					tc = traced(8 + random.IntN(2))
				}
				if random.IntN(3) == 0 {
					time.Sleep(idle)
					log = append(log, "idle")
				}
				if lost, ok := doubt[args]; ok && random.IntN(3) == 0 {
					c.end(lost.call, &lost.answer, calls.Completion{Result: json.RawMessage(`"late"`)})
					delete(doubt, args)
					log = append(log, "the late result of "+args)
				}
				call, answer := c.call(args, tc)
				log = append(log, fmt.Sprintf("%s in %+v: %s in %s, occurrence %d", args, tc, answer.Action, answer.Step.RunID, call.Occurrence))
				story := fmt.Sprintf("seed %d\n%s", seed, strings.Join(log, "\n"))
				run := counts[answer.Step.RunID]
				if run == nil {
					run = map[string][]int64{}
					counts[answer.Step.RunID] = run
				}
				run[args] = append(run[args], call.Occurrence)
				if _, unknown := doubt[args]; unknown {
					require.Equal(t, calls.ActionWait, answer.Action, story)
					continue
				}
				if answer.Action != calls.ActionExecute {
					continue
				}
				switch random.IntN(3) {
				case 0:
					c.loseAnswer(call, &answer)
					doubt[args] = made{call, answer}
					log = append(log, "its answer is lost")
				case 1:
					c.end(call, &answer, calls.Completion{Result: json.RawMessage(`1`)})
				}
			}
			for _, run := range counts {
				for _, occurrences := range run {
					want := make([]int64, len(occurrences))
					for i := range want {
						want[i] = int64(i + 1)
					}
					require.True(t, slices.Equal(want, occurrences), "seed %d: %v\n%s", seed, occurrences, strings.Join(log, "\n"))
				}
			}
			c.die()
		}
	})
}
