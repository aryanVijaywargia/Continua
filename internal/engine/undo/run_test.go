package undo_test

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
	"github.com/continua-ai/continua/internal/engine/undo"
)

// poll asks once for a compensation of the server github, and does not wait.
func (f *fixture) poll(t *testing.T, executorID string) *undo.Work {
	t.Helper()
	work, err := undo.Poll(context.Background(), f.engine, executorID, []string{"github"}, 0)
	require.NoError(t, err)
	return work
}

// end completes the compensation as its executor does.
func (f *fixture) finish(t *testing.T, work *undo.Work, c calls.Completion) journal.Step { //nolint:gocritic // a test helper
	t.Helper()
	c.ClientCallID = *work.Step.ClientCallID
	st, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, work.Step.Seq, &c)
	require.NoError(t, err)
	return st
}

var (
	undone = calls.Completion{Result: json.RawMessage(`{"content":[]}`)}
	lost   = calls.Completion{Error: ptr("the connection broke"), OutcomeUnknown: true}
)

func (f *fixture) span(t *testing.T, st *journal.Step) (status string, ended bool, parent string) {
	t.Helper()
	require.NoError(t, f.db.QueryRowContext(context.Background(),
		`SELECT status, end_time IS NOT NULL, coalesce(parent_span_id, '') FROM spans WHERE span_id = ?`, st.SpanID).
		Scan(&status, &ended, &parent))
	return status, ended, parent
}

// The compensations run one at a time, the last call first, and each one once.
func TestTheCompensationsOfAPlan(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	f.write(t, "merge")
	assert.Nil(t, f.poll(t, "shim"), "nobody asked for an undo")
	f.start(t, from(1), false)

	work := f.poll(t, "shim")
	require.NotNil(t, work)
	st := work.Step
	assert.Equal(t, int64(2), *st.CompensatesSeq)
	assert.Equal(t, "undo:"+f.run.ID.String()+":2", work.IdempotencyKey())
	assert.JSONEq(t, `{"pr":2}`, string(work.Args))
	assert.Equal(t, []any{"github", "revert", journal.StepStatusRunning, int64(1)}, []any{*st.Server, *st.Tool, st.Status, st.Attempt})
	assertStates(t, f.current(t), "2:running", "1:queued")
	status, ended, parent := f.span(t, &st)
	assert.Equal(t, []any{"running", false}, []any{status, ended})
	assert.Equal(t, f.detail(t).Steps[1].SpanID, parent, "the span of the step that it undoes")

	again := f.poll(t, "shim")
	require.NotNil(t, again, "the answer to the first poll can be lost")
	assert.Equal(t, work, again)
	f.attach(t, shim("shim-2", "github", "/work", "a"))
	assert.Nil(t, f.poll(t, "shim-2"), "one at a time")

	f.finish(t, work, undone)
	assertStates(t, f.current(t), "2:done", "1:queued")
	status, ended, _ = f.span(t, &st)
	assert.Equal(t, []any{"completed", true}, []any{status, ended})
	work = f.poll(t, "shim-2")
	require.NotNil(t, work)
	assert.Equal(t, int64(1), *work.Step.CompensatesSeq)
	f.finish(t, work, undone)
	f.finish(t, work, undone) // sent again
	plan := f.current(t)
	assertStates(t, plan, "2:done", "1:done")
	assert.False(t, plan.Open())
	for _, item := range plan.Items {
		assert.Equal(t, journal.UndoStateDone, item.Step.UndoState)
	}
	assert.Nil(t, f.poll(t, "shim"))
	assert.Equal(t, plan, f.start(t, from(1), false), "a second click does nothing")
}

// A compensation goes only to the upstream and the working directory of the run.
func TestWhoGetsACompensation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	f.start(t, from(1), false)
	for name, other := range map[string]*journal.Executor{
		"directory": shim("directory", "github", "/other", "a"),
		"command":   shim("command", "github", "/work", "b"),
		"server":    shim("server", "git", "/work", "a"),
	} {
		f.attach(t, other)
		work, err := undo.Poll(context.Background(), f.engine, name, []string{"github", "git"}, 0)
		require.NoError(t, err)
		assert.Nil(t, work, name)
	}
	work, err := undo.Poll(context.Background(), f.engine, "shim", []string{"git"}, 0)
	require.NoError(t, err)
	assert.Nil(t, work, "it does not ask for this server")
	cli := shim("cli", "github", "/work", "a")
	cli.Kind = journal.ExecutorKindCLI
	die := f.attach(t, cli)
	assert.NotNil(t, f.poll(t, "cli"))

	die()
	_, err = undo.Poll(context.Background(), f.engine, "cli", []string{"github"}, 0)
	require.ErrorIs(t, err, undo.ErrNotAttached)
	_, err = undo.Poll(context.Background(), f.engine, "nobody", []string{"github"}, 0)
	require.ErrorIs(t, err, journal.ErrNotFound)
}

// A poll wakes when a compensation is ready: after a request, and when the item before it ends.
func TestAPollWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	c, st := f.begin(t, "merge")
	got := make(chan *undo.Work, 1)
	go func() {
		work, err := undo.Poll(context.Background(), f.engine, "shim", []string{"github"}, time.Minute)
		assert.NoError(t, err)
		got <- work
	}()
	assertStates(t, f.start(t, from(1), false), "2:in_doubt", "1:queued")
	select {
	case <-got:
		t.Fatal("the plan waits for the call that has not ended")
	case <-time.After(50 * time.Millisecond):
	}
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, st.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: ptr("refused")})
	require.NoError(t, err)
	select {
	case work := <-got:
		require.NotNil(t, work)
		assert.Equal(t, int64(1), *work.Step.CompensatesSeq)
	case <-time.After(10 * time.Second):
		t.Fatal("the poll did not wake")
	}
}

// A lost compensation runs again by itself only when that is safe, with the same key, and three
// times at most.
func TestALostCompensation(t *testing.T) {
	t.Parallel()
	ways := map[string]func(t *testing.T, f *fixture, work *undo.Work, die func()){
		"its executor died":      func(_ *testing.T, _ *fixture, _ *undo.Work, die func()) { die() },
		"its connection is lost": func(t *testing.T, f *fixture, work *undo.Work, _ func()) { f.finish(t, work, lost) },
	}
	for way, lose := range ways {
		t.Run("idempotent: "+way, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.write(t, "deploy")
			f.start(t, from(1), false)
			key := ""
			for attempt := range int64(3) {
				id := uuid.NewString()
				die := f.attach(t, shim(id, "github", "/work", "a"))
				work := f.poll(t, id)
				require.NotNil(t, work, "attempt %d", attempt+1)
				assert.Equal(t, attempt+1, work.Step.Attempt)
				if attempt > 0 {
					assert.Equal(t, key, work.IdempotencyKey())
				}
				key = work.IdempotencyKey()
				lose(t, f, work, die)
			}
			assertStates(t, f.current(t), "1:in_doubt")
			assert.NotNil(t, f.current(t).Items[0].Gate)
			assert.Nil(t, f.poll(t, "shim"))
		})
		t.Run("not idempotent: "+way, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.write(t, "merge")
			f.start(t, from(1), false)
			die := f.attach(t, shim("second", "github", "/work", "a"))
			work := f.poll(t, "second")
			lose(t, f, work, die)

			plan := f.current(t)
			assertStates(t, plan, "1:in_doubt")
			require.NotNil(t, plan.Items[0].Gate)
			assert.Nil(t, f.poll(t, "shim"), "it does not run again")
			gate := f.gate(t, *plan.Items[0].Gate)
			assert.Equal(t, []any{journal.GateKindInDoubt, journal.GateStatusPending, work.Step.Seq, "revert"},
				[]any{gate.Kind, gate.Status, gate.Seq, *gate.Tool})
			_, err := calls.EndRun(context.Background(), f.engine, f.project, f.run.ID, &calls.RunEnd{Status: journal.RunStatusCancelled})
			require.NoError(t, err)
			assert.Equal(t, journal.GateStatusPending, f.gate(t, gate.ID).Status, "the end of the run does not end the undo")

			f.finish(t, work, undone)
			assertStates(t, f.current(t), "1:done")
			assert.Equal(t, journal.GateStatusCancelled, f.gate(t, gate.ID).Status, "the late result says what is true")
		})
	}
}

func (f *fixture) gate(t *testing.T, id uuid.UUID) journal.Gate {
	t.Helper()
	reads, err := f.engine.Journal(context.Background())
	require.NoError(t, err)
	gate, err := reads.GetGate(context.Background(), f.project, id)
	require.NoError(t, err)
	return gate
}

// A decision on the gate of a compensation takes effect at once: no call waits for it.
func TestTheDecisionOnACompensation(t *testing.T) {
	t.Parallel()
	for verdict, want := range map[journal.GateVerdict]struct {
		state string
		step  journal.UndoState
		gate  journal.GateStatus
	}{
		journal.GateVerdictApprove:      {"1:queued", journal.UndoStateQueued, journal.GateStatusConsumed},
		journal.GateVerdictSupplyResult: {"1:done", journal.UndoStateDone, journal.GateStatusConsumed},
		journal.GateVerdictReject:       {"1:failed", journal.UndoStateFailed, journal.GateStatusRejected},
	} {
		t.Run(string(verdict), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.write(t, "merge")
			f.start(t, from(1), false)
			work := f.poll(t, "shim")
			f.finish(t, work, lost)
			id := *f.current(t).Items[0].Gate
			d := &gates.Decision{ID: "d", Verdict: verdict, DecidedBy: "test"}
			if verdict == journal.GateVerdictSupplyResult {
				d.Result = json.RawMessage(`{"reverted":true}`)
			}
			for range 2 { // the same decision again changes nothing
				gate, err := gates.Decide(context.Background(), f.engine, f.project, id, d)
				require.NoError(t, err)
				assert.Equal(t, want.gate, gate.Status)
			}
			plan := f.current(t)
			assertStates(t, plan, want.state)
			assert.Equal(t, want.step, plan.Items[0].Step.UndoState)
			assert.Nil(t, plan.Items[0].Gate)
			_, ended, _ := f.span(t, &work.Step)
			assert.Equal(t, verdict != journal.GateVerdictApprove, ended)
			again := f.poll(t, "shim")
			assert.Equal(t, verdict == journal.GateVerdictApprove, again != nil)
			if again != nil {
				assert.Equal(t, int64(1), again.Step.Attempt)
				_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, work.Step.Seq,
					&calls.Completion{ClientCallID: *work.Step.ClientCallID, Result: undone.Result})
				require.ErrorIs(t, err, calls.ErrNotHeld, "the attempt before it")
			}
		})
	}
}

// A failed compensation stops the plan, and a retry runs it again with its span open.
func TestAFailedRunOfACompensation(t *testing.T) {
	t.Parallel()
	for name, failed := range map[string]calls.Completion{
		"an error":        {Error: ptr("the server is not there")},
		"an error result": {Result: json.RawMessage(`{"content":[],"isError":true}`), IsError: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.write(t, "deploy")
			f.write(t, "deploy")
			f.start(t, from(1), false)
			work := f.poll(t, "shim")
			f.finish(t, work, failed)
			plan := f.current(t)
			assertStates(t, plan, "2:failed", "1:queued")
			assert.NotEmpty(t, plan.Items[0].Reason)
			assert.Equal(t, journal.UndoStateFailed, plan.Items[0].Step.UndoState)
			status, ended, _ := f.span(t, &work.Step)
			assert.Equal(t, []any{"failed", true}, []any{status, ended})
			assert.Nil(t, f.poll(t, "shim"), "the plan stopped")

			f.settled(t, 2, undo.OutcomeRetry)
			again := f.poll(t, "shim")
			require.NotNil(t, again)
			assert.Equal(t, work.IdempotencyKey(), again.IdempotencyKey())
			status, ended, _ = f.span(t, &work.Step)
			assert.Equal(t, []any{"running", false}, []any{status, ended})
			f.finish(t, again, undone)
			assertStates(t, f.current(t), "2:done", "1:queued")
			assert.False(t, f.current(t).Items[0].Compensation.IsError)
		})
	}
}

// The other ends of a call do nothing to a compensation.
func TestACompensationIsNoCallOfAnAgent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.write(t, "merge")
	f.start(t, from(1), false)
	work := f.poll(t, "shim")
	_, err := calls.Abandon(ctx, f.engine, f.project, f.run.ID, work.Step.Seq, *work.Step.ClientCallID)
	require.ErrorIs(t, err, calls.ErrNotHeld)
	require.NoError(t, calls.Withdraw(ctx, f.engine, f.project, "shim", *work.Step.ClientCallID))
	f.finish(t, work, calls.Completion{Undelivered: ptr(true)})
	assertStates(t, f.current(t), "1:running")
	_, err = f.settle(1, undo.OutcomeSkipped)
	require.ErrorIs(t, err, undo.ErrRunning)
}
