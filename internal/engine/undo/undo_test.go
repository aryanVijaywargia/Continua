package undo_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	"github.com/aryanvijaywargia/continua/internal/engine/undo"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// policyDoc says how to undo each tool of the tests. The tool send has no rule.
const policyDoc = `{"servers": {"github": {"tools": [
	{"match": "merge", "undo": {"tool": "revert", "args": {"pr": "{{args.pr}}"}}},
	{"match": "tag", "undo": {"server": "git", "tool": "untag", "args": {"pr": "{{args.pr}}"}}},
	{"match": "label", "idempotent": true, "undo": {"tool": "unlabel", "args": {"pr": "{{args.pr}}"}}},
	{"match": "pay", "verdict": "require_approval", "undo": {"tool": "refund", "args": {"pr": "{{args.pr}}"}}},
	{"match": "invite", "undo": {"manual": "Remove the person from the team."}},
	{"match": "deploy", "undo": {"tool": "rollback", "args": {"pr": "{{args.pr}}"}, "idempotent": true}},
	{"match": "delete", "undo": "irreversible"}
]}}}`

// fixture is a run with a policy and one live shim of the server github.
type fixture struct {
	db      *sql.DB
	engine  *supervisor.Supervisor
	project uuid.UUID
	run     journal.Run
	calls   int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	project, err := db.GetOrCreateProjectByName(ctx, "undo")
	require.NoError(t, err)
	f := &fixture{db: db.ReadDB(), engine: supervisor.New(db, time.Millisecond), project: project.ID}
	t.Cleanup(f.engine.Close)
	f.tx(t, func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(policyDoc))
		return err
	})
	f.run, err = calls.CreateRun(ctx, f.engine, &journal.Run{ProjectID: f.project, Origin: journal.RunOriginGateway, Name: "agent"}, nil)
	require.NoError(t, err)
	_, err = f.engine.AwaitLiveness(ctx, "nobody") // the start grace ended
	require.NoError(t, err)
	f.attach(t, shim("shim", "github", "/work", "a"))
	return f
}

func (f *fixture) tx(t *testing.T, fn func(context.Context, *journal.Tx) error) {
	t.Helper()
	require.NoError(t, f.engine.WithTx(context.Background(), fn))
}

func shim(id, server, cwd, hash string) *journal.Executor {
	return &journal.Executor{ID: id, Kind: journal.ExecutorKindShim, Server: &server, Cwd: cwd, UpstreamSHA256: &hash}
}

func (f *fixture) attach(t *testing.T, e *journal.Executor) (die func()) {
	t.Helper()
	f.tx(t, func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.RegisterExecutor(ctx, e)
		return err
	})
	die, err := f.engine.Attach(context.Background(), e.ID)
	require.NoError(t, err)
	require.True(t, f.engine.Polls(e.ID))
	t.Cleanup(die)
	return die
}

// begin starts a write of the shim, which has a pull request number of its own.
func (f *fixture) begin(t *testing.T, tool string) (*calls.Call, journal.Step) {
	t.Helper()
	f.calls++
	server := "github"
	c := &calls.Call{
		ClientCallID: fmt.Sprint("call-", f.calls), ExecutorID: "shim", PassID: "pass", Occurrence: 1,
		Kind: journal.StepKindMCP, Server: &server, Tool: &tool, Args: json.RawMessage(fmt.Sprintf(`{"pr":%d}`, f.calls)),
	}
	answer, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, c)
	require.NoError(t, err)
	require.Equal(t, calls.ActionExecute, answer.Action)
	return c, answer.Step
}

func (f *fixture) complete(t *testing.T, c *calls.Call, seq int64) {
	t.Helper()
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(`{"content":[]}`)})
	require.NoError(t, err)
}

// write runs a write to its end.
func (f *fixture) write(t *testing.T, tool string) {
	t.Helper()
	c, st := f.begin(t, tool)
	f.complete(t, c, st.Seq)
}

func from(seq int64) *undo.Selection { return &undo.Selection{From: &seq} }

func (f *fixture) preview(t *testing.T, sel *undo.Selection) undo.Plan {
	t.Helper()
	plan, err := undo.Preview(context.Background(), f.engine, f.project, f.run.ID, sel)
	require.NoError(t, err)
	return plan
}

func (f *fixture) start(t *testing.T, sel *undo.Selection, acknowledged bool) undo.Plan {
	t.Helper()
	plan, err := undo.Start(context.Background(), f.engine, f.project, f.run.ID, sel, acknowledged)
	require.NoError(t, err)
	assert.Equal(t, plan.Preview, !f.sameAsCurrent(t, &plan), "Start returns the stored plan, or a preview")
	return plan
}

func (f *fixture) sameAsCurrent(t *testing.T, plan *undo.Plan) bool {
	t.Helper()
	return assert.ObjectsAreEqual(f.current(t), *plan)
}

func (f *fixture) current(t *testing.T) undo.Plan {
	t.Helper()
	plan, err := undo.Current(context.Background(), f.engine, f.project, f.run.ID)
	require.NoError(t, err)
	return plan
}

func (f *fixture) settle(seq int64, outcome undo.Outcome) (undo.Plan, error) {
	return undo.Settle(context.Background(), f.engine, f.project, f.run.ID, seq, outcome, nil)
}

func (f *fixture) settled(t *testing.T, seq int64, outcome undo.Outcome) undo.Plan {
	t.Helper()
	plan, err := f.settle(seq, outcome)
	require.NoError(t, err)
	return plan
}

// end gives the compensation of the step this status, as its executor does.
func (f *fixture) end(t *testing.T, seq int64, status journal.StepStatus) {
	t.Helper()
	f.tx(t, func(ctx context.Context, tx *journal.Tx) error {
		record, err := tx.UndoRecord(ctx, f.run.ID)
		if err != nil {
			return err
		}
		c := record.Compensations[seq]
		c.Status = status
		if status == journal.StepStatusFailed {
			message := "connection refused"
			c.Error = &message
		}
		_, err = tx.UpdateStep(ctx, &c)
		return err
	})
}

func (f *fixture) detail(t *testing.T) journal.RunDetail {
	t.Helper()
	reads, err := f.engine.Journal(context.Background())
	require.NoError(t, err)
	detail, err := reads.GetRun(context.Background(), f.project, f.run.ID)
	require.NoError(t, err)
	return detail
}

// states returns the items as "seq:state", in the order of the plan.
func states(plan *undo.Plan) []string {
	out := make([]string, 0, len(plan.Items))
	for _, item := range plan.Items {
		out = append(out, fmt.Sprintf("%d:%s", item.Step.Seq, item.State))
	}
	return out
}

func assertStates(t *testing.T, plan undo.Plan, want ...string) { //nolint:gocritic // a test helper
	t.Helper()
	assert.Equal(t, append([]string{}, want...), states(&plan))
}

// The step that completed last is undone first, also when it began first (#602).
func TestAPlanHasTheReverseOfTheCompletionOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	slow, first := f.begin(t, "merge")
	f.write(t, "merge")
	f.write(t, "merge")
	f.complete(t, slow, first.Seq)

	before := f.detail(t)
	assertStates(t, f.preview(t, from(1)), "1:planned", "3:planned", "2:planned")
	assert.Equal(t, before, f.detail(t), "a preview writes nothing")
	assertStates(t, f.current(t))

	plan := f.start(t, from(1), false)
	assertStates(t, plan, "1:queued", "3:queued", "2:queued")
	compensation := plan.Items[0].Compensation
	require.NotNil(t, compensation)
	assert.Equal(t, journal.StepKindUndo, compensation.Kind)
	assert.Equal(t, journal.StepStatusPending, compensation.Status)
	assert.Equal(t, "undo:1", compensation.StepKey)
	assert.Equal(t, "revert", *compensation.Tool)
	assert.JSONEq(t, `{"pr":1}`, string(compensation.Input.Value))
	assert.Equal(t, int64(1), *compensation.CompensatesSeq)
	assert.Equal(t, journal.UndoStateQueued, f.detail(t).Steps[0].UndoState)
}

// The same request again plans nothing: while the plan waits, and after it ended (#602).
func TestASecondUndoOfTheSameStepsPlansNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	f.write(t, "merge")
	first := f.start(t, from(1), false)
	steps := f.detail(t)
	assert.Equal(t, first, f.start(t, from(1), false))
	assert.Equal(t, first.Items, f.preview(t, from(1)).Items)
	assert.Equal(t, steps, f.detail(t))

	f.end(t, 2, journal.StepStatusCompleted)
	f.end(t, 1, journal.StepStatusCompleted)
	steps = f.detail(t)
	assertStates(t, f.start(t, from(1), false), "2:done", "1:done")
	assertStates(t, f.preview(t, from(1)), "2:done", "1:done")
	assert.Equal(t, steps, f.detail(t))
}

// Only the writes that had an effect are in a plan.
func TestTheStepsOfASelection(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.write(t, "merge") // 1
	failed, st := f.begin(t, "merge")
	message := "no such pull request"
	_, err := calls.Complete(ctx, f.engine, f.project, f.run.ID, st.Seq, &calls.Completion{ClientCallID: failed.ClientCallID, Error: &message})
	require.NoError(t, err)
	abandoned, st := f.begin(t, "merge")
	_, err = calls.Abandon(ctx, f.engine, f.project, f.run.ID, st.Seq, abandoned.ClientCallID, nil)
	require.NoError(t, err)
	f.write(t, "merge") // 4
	f.write(t, "merge") // 5

	assertStates(t, f.preview(t, from(1)), "5:planned", "4:planned", "1:planned")
	assertStates(t, f.preview(t, from(2)), "5:planned", "4:planned")
	assertStates(t, f.preview(t, from(6)))
	assertStates(t, f.preview(t, &undo.Selection{Seqs: []int64{1, 5, 1}}), "5:planned", "1:planned")
	zero, one := int64(0), int64(1)
	for _, sel := range []*undo.Selection{
		{}, {From: &zero}, {From: &one, Seqs: []int64{1}}, {Seqs: []int64{1, 2}}, {Seqs: []int64{3}}, {Seqs: []int64{99}},
	} {
		_, err := undo.Preview(ctx, f.engine, f.project, f.run.ID, sel)
		require.ErrorIs(t, err, undo.ErrInvalidRequest)
		_, err = undo.Start(ctx, f.engine, f.project, f.run.ID, sel, true)
		require.ErrorIs(t, err, undo.ErrInvalidRequest)
	}
	_, err = undo.Start(ctx, f.engine, uuid.New(), f.run.ID, from(1), true)
	require.ErrorIs(t, err, journal.ErrNotFound)
	_, err = undo.Preview(ctx, f.engine, uuid.New(), f.run.ID, from(1))
	require.ErrorIs(t, err, journal.ErrNotFound)

	// A compensation is no step to undo.
	f.start(t, &undo.Selection{Seqs: []int64{5}}, false)
	f.end(t, 5, journal.StepStatusCompleted)
	assertStates(t, f.preview(t, from(5)), "5:done")
}

// A plan with steps that nothing can undo starts only when the user saw them.
func TestWhatCannotBeUndoneNeedsAnAcknowledgement(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")  // 1
	f.write(t, "delete") // 2
	f.write(t, "send")   // 3
	want := []string{"3:cannot_undo", "2:cannot_undo", "1:planned"}
	plan := f.start(t, from(1), false)
	assert.True(t, plan.Preview)
	assertStates(t, plan, want...)
	assert.Contains(t, plan.Items[0].Reason, "does not say how")
	assert.Contains(t, plan.Items[1].Reason, "nothing can undo")
	assertStates(t, f.current(t))
	plan = f.start(t, from(2), true)
	assert.True(t, plan.Preview, "there is nothing to do")

	plan = f.start(t, from(1), true)
	assert.False(t, plan.Preview)
	assertStates(t, plan, "3:cannot_undo", "2:cannot_undo", "1:queued")
	_, err := f.settle(2, undo.OutcomeDone)
	require.ErrorIs(t, err, undo.ErrConflict)
	f.end(t, 1, journal.StepStatusCompleted)
	plan = f.start(t, from(1), false)
	assert.False(t, plan.Preview, "the user acknowledged them before")
	assert.False(t, plan.Open())
}

// A user ticks what they undid by hand.
func TestAManualItem(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	f.write(t, "invite")
	plan := f.start(t, from(1), false)
	assertStates(t, plan, "2:manual", "1:queued")
	assert.Nil(t, plan.Items[0].Compensation)
	_, err := f.settle(2, undo.OutcomeRetry)
	require.ErrorIs(t, err, undo.ErrConflict)

	note := "removed in the settings"
	plan, err = undo.Settle(context.Background(), f.engine, f.project, f.run.ID, 2, undo.OutcomeDone, &note)
	require.NoError(t, err)
	assertStates(t, plan, "2:done", "1:queued")
	assert.Equal(t, &note, plan.Items[0].Note)
	assert.Equal(t, journal.UndoStateDone, f.detail(t).Steps[1].UndoState)
	assert.Equal(t, plan, f.settled(t, 2, undo.OutcomeDone), "the same tick again")
	_, err = f.settle(2, undo.OutcomeSkipped)
	require.ErrorIs(t, err, undo.ErrConflict)
}

// A failed compensation stops the plan until the user retries it, did it by hand or skips it.
func TestAFailedCompensation(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		outcome      undo.Outcome
		want         string
		compensation journal.StepStatus
		again        string
	}{
		{undo.OutcomeRetry, "2:queued", journal.StepStatusPending, "2:queued"},
		{undo.OutcomeDone, "2:done", journal.StepStatusFailed, "2:done"},
		{undo.OutcomeSkipped, "2:skipped", journal.StepStatusFailed, "2:planned"},
	} {
		t.Run(string(tt.outcome), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.write(t, "merge")
			f.write(t, "merge")
			seq := f.start(t, from(1), false).Items[0].Compensation.Seq
			f.end(t, 2, journal.StepStatusRunning)
			_, err := f.settle(2, tt.outcome)
			if tt.outcome == undo.OutcomeRetry {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, undo.ErrRunning)
			}
			assertStates(t, f.current(t), "2:running", "1:queued")

			f.end(t, 2, journal.StepStatusFailed)
			plan := f.current(t)
			assertStates(t, plan, "2:failed", "1:queued")
			assert.Equal(t, "connection refused", plan.Items[0].Reason)
			assert.True(t, plan.Items[0].Blocks)
			assert.False(t, plan.Items[1].Blocks)
			plan = f.settled(t, 2, tt.outcome)
			assertStates(t, plan, tt.want, "1:queued")
			assert.Equal(t, seq, plan.Items[0].Compensation.Seq, "a step has one compensation")
			assert.Equal(t, tt.compensation, plan.Items[0].Compensation.Status)
			assert.Equal(t, plan, f.settled(t, 2, tt.outcome), "the same outcome again")

			f.end(t, 1, journal.StepStatusCompleted)
			assertStates(t, f.preview(t, from(1)), tt.again, "1:done")
		})
	}
}

// A user can skip a step that waits. A new request after the plan ended undoes it.
func TestASkippedStepCanBeUndoneLater(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	f.write(t, "merge")
	seq := f.start(t, from(1), false).Items[0].Compensation.Seq
	plan := f.settled(t, 2, undo.OutcomeSkipped)
	assertStates(t, plan, "2:skipped", "1:queued")
	assert.Equal(t, journal.StepStatusAbandoned, plan.Items[0].Compensation.Status)
	assert.Equal(t, journal.UndoStateAvailable, f.detail(t).Steps[1].UndoState)
	assertStates(t, f.start(t, from(1), false), "2:skipped", "1:queued")
	_, err := f.settle(2, undo.OutcomeRetry)
	require.ErrorIs(t, err, undo.ErrConflict)

	f.end(t, 1, journal.StepStatusCompleted)
	plan = f.start(t, from(1), false)
	assertStates(t, plan, "2:queued")
	assert.Equal(t, seq, plan.Items[0].Compensation.Seq)
	assert.Equal(t, journal.StepStatusPending, plan.Items[0].Compensation.Status)
	assert.Equal(t, journal.UndoStateQueued, f.detail(t).Steps[1].UndoState)
}

// A fork after the undo of the later writes starts only when that undo ended, or the user skipped
// it (#605).
func TestAForkAfterTheUndoOfTheLaterSteps(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, tool := range []string{"merge", "merge", "invite", "delete", "merge"} {
		f.write(t, tool)
	}
	fork := func(through int64) error {
		run, err := calls.ForkRun(context.Background(), f.engine, f.project, f.run.ID,
			&calls.Fork{ThroughSeq: &through, UndoAfter: true})
		if err == nil {
			assert.Equal(t, journal.RunStatusArmed, run.Status)
		}
		return err
	}
	refused := func(why string) {
		t.Helper()
		require.ErrorIs(t, fork(1), undo.ErrNotEnded, why)
	}
	refused("nobody asked for the undo")
	require.NoError(t, fork(5), "no step is after the fork")
	_, err := calls.ForkRun(context.Background(), f.engine, f.project, f.run.ID, &calls.Fork{ThroughSeq: ptr[int64](1)})
	require.NoError(t, err, "without undo_after nothing waits")

	assertStates(t, f.start(t, from(2), true), "5:queued", "4:cannot_undo", "3:manual", "2:queued")
	refused("the undo waits for an executor")
	f.end(t, 5, journal.StepStatusFailed)
	refused("one undo failed")
	f.settled(t, 5, undo.OutcomeSkipped)
	refused("step 3 waits for the user")
	f.settled(t, 3, undo.OutcomeDone)
	refused("step 2 is not undone")
	f.end(t, 2, journal.StepStatusCompleted)
	require.NoError(t, fork(1), "step 1 is not after the fork")
	require.ErrorIs(t, fork(0), undo.ErrNotEnded, "step 1 is after it")

	f.start(t, &undo.Selection{Seqs: []int64{5}}, false)
	refused("a new undo of the skipped step started")
}

// A write whose call may still change something holds up the fork, and one that nothing can undo
// does not.
func TestAForkAfterAWriteThatNobodyUndid(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	fork := func() error {
		_, err := calls.ForkRun(context.Background(), f.engine, f.project, f.run.ID,
			&calls.Fork{ThroughSeq: new(int64), UndoAfter: true})
		return err
	}
	f.write(t, "delete")
	require.NoError(t, fork(), "nothing can undo it")
	f.write(t, "merge")
	plan := f.start(t, from(2), false)
	assert.False(t, plan.Items[0].Settled)
	plan = f.settled(t, 2, undo.OutcomeSkipped)
	assert.True(t, plan.Items[0].Settled)
	f.write(t, "merge")
	f.start(t, from(4), false)
	f.settled(t, 4, undo.OutcomeDone)
	plan = f.preview(t, from(1))
	assertStates(t, plan, "4:done", "2:planned", "1:cannot_undo")
	assert.True(t, plan.Items[1].Settled, "the user skipped it in an earlier undo")
	require.NoError(t, fork())

	c, step := f.begin(t, "delete")
	require.ErrorIs(t, fork(), undo.ErrNotEnded, "the call runs")
	f.complete(t, c, step.Seq)
	require.NoError(t, fork())
}

// A later call that waits for a decision holds up the fork while its caller is there: an approval
// runs it after the undo. A caller that is gone cannot come back to it after the fork.
func TestAForkWhileALaterCallWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	type waiting struct {
		*fixture
		die     func()
		gate    uuid.UUID
		fork    func(through int64) error
		decide  func(t *testing.T, v journal.GateVerdict)
		claim   func() (calls.Answer, error)
		abandon func(t *testing.T)
	}
	wait := func(t *testing.T) *waiting {
		t.Helper()
		f := newFixture(t)
		w := &waiting{fixture: f, die: f.attach(t, shim("other", "github", "/work", "a"))}
		server, tool := "github", "pay"
		answer, err := calls.Begin(ctx, f.engine, f.project, f.run.ID, &calls.Call{
			ClientCallID: "pay", ExecutorID: "other", PassID: "other pass", Occurrence: 1,
			Kind: journal.StepKindMCP, Server: &server, Tool: &tool, Args: json.RawMessage(`{"pr":1}`),
		})
		require.NoError(t, err)
		require.Equal(t, calls.ActionWait, answer.Action)
		w.gate = answer.Gate.ID
		w.fork = func(through int64) error {
			_, err := calls.ForkRun(ctx, f.engine, f.project, f.run.ID, &calls.Fork{ThroughSeq: &through, UndoAfter: true})
			return err
		}
		w.decide = func(t *testing.T, v journal.GateVerdict) {
			t.Helper()
			_, err := gates.Decide(ctx, f.engine, f.project, w.gate, &gates.Decision{ID: "d", Verdict: v, DecidedBy: "test"})
			require.NoError(t, err)
		}
		w.claim = func() (calls.Answer, error) {
			return calls.Claim(ctx, f.engine, f.project, f.run.ID, 1, calls.Claimant{ClientCallID: "pay", ExecutorID: "other"}, 0)
		}
		w.abandon = func(t *testing.T) {
			t.Helper()
			_, err := calls.Abandon(ctx, f.engine, f.project, f.run.ID, 1, "pay", nil)
			require.NoError(t, err)
		}
		return w
	}
	refused := func(t *testing.T, err error, text string) {
		t.Helper()
		require.ErrorIs(t, err, undo.ErrNotEnded)
		require.ErrorContains(t, err, text)
	}
	t.Run("approved", func(t *testing.T) {
		t.Parallel()
		w := wait(t)
		refused(t, w.fork(0), "decide on it first")
		require.NoError(t, w.fork(1), "it is not after the fork")
		w.decide(t, journal.GateVerdictApprove)
		refused(t, w.fork(0), "is approved")
		answer, err := w.claim()
		require.NoError(t, err)
		require.Equal(t, calls.ActionExecute, answer.Action)
		refused(t, w.fork(0), "undo or skip step 1")
	})
	t.Run("rejected", func(t *testing.T) {
		t.Parallel()
		w := wait(t)
		w.decide(t, journal.GateVerdictReject)
		require.NoError(t, w.fork(0), "also when its agent did not ask yet")
	})
	t.Run("given up by an agent that is there", func(t *testing.T) {
		t.Parallel()
		w := wait(t)
		w.abandon(t)
		refused(t, w.fork(0), "decide on it first")
		w.decide(t, journal.GateVerdictApprove)
		require.NoError(t, w.fork(0), "maybe the agent does not make the call again")
	})
	t.Run("the run ended", func(t *testing.T) {
		t.Parallel()
		w := wait(t)
		_, err := calls.EndRun(ctx, w.engine, w.project, w.run.ID, &calls.RunEnd{Status: journal.RunStatusCompleted})
		require.NoError(t, err)
		require.NoError(t, w.fork(0))
	})
	t.Run("the agent comes back after the fork", func(t *testing.T) {
		t.Parallel()
		w := wait(t)
		w.die()
		require.NoError(t, w.fork(0))
		w.decide(t, journal.GateVerdictApprove)
		back, err := w.engine.Attach(ctx, "other")
		require.NoError(t, err)
		t.Cleanup(back)
		answer, err := w.claim()
		require.NoError(t, err)
		require.Equal(t, calls.ActionDeny, answer.Action)
	})
}

// More steps join a plan that is in progress.
func TestARequestJoinsThePlanInProgress(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	f.write(t, "merge")
	assertStates(t, f.start(t, &undo.Selection{Seqs: []int64{1}}, false), "1:queued")
	assertStates(t, f.start(t, from(2), false), "2:queued", "1:queued")
	_, err := f.settle(3, undo.OutcomeDone)
	require.ErrorIs(t, err, undo.ErrConflict, "a compensation is not in the plan")
	_, err = f.settle(99, undo.OutcomeDone)
	require.ErrorIs(t, err, journal.ErrNotFound)
	_, err = f.settle(1, "later")
	require.ErrorIs(t, err, undo.ErrInvalidRequest)
}

// A write that may have run comes first and holds up the plan until its result arrives, or the
// user settles it.
func TestAWriteInDoubt(t *testing.T) {
	t.Parallel()
	inDoubt := func(t *testing.T) (*fixture, *calls.Call, int64) {
		t.Helper()
		f := newFixture(t)
		c, st := f.begin(t, "merge")
		f.write(t, "merge")
		plan := f.preview(t, from(1))
		assertStates(t, plan, "1:in_doubt", "2:planned")
		assert.Equal(t, []bool{true, false}, []bool{plan.Items[0].Blocks, plan.Items[1].Blocks})
		message := "the connection broke"
		_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, st.Seq,
			&calls.Completion{ClientCallID: c.ClientCallID, Error: &message, OutcomeUnknown: true})
		require.NoError(t, err)
		assertStates(t, f.start(t, from(1), false), "1:in_doubt", "2:queued")
		return f, c, st.Seq
	}
	t.Run("the result arrives", func(t *testing.T) {
		t.Parallel()
		f, c, seq := inDoubt(t)
		_, err := f.settle(seq, undo.OutcomeRetry)
		require.ErrorIs(t, err, undo.ErrConflict, "it has no compensation to run again")
		f.complete(t, c, seq)
		plan := f.current(t)
		assertStates(t, plan, "1:queued", "2:queued")
		if assert.NotNil(t, plan.Items[0].Compensation, "the completion queued it") {
			assert.Equal(t, journal.StepStatusPending, plan.Items[0].Compensation.Status)
		}
		assert.Equal(t, journal.UndoStateQueued, plan.Items[0].Step.UndoState)
		assert.Equal(t, plan, f.start(t, from(1), false))
	})
	t.Run("nothing can undo it", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.write(t, "merge")
		c, st := f.begin(t, "delete")
		assertStates(t, f.start(t, from(1), false), "2:in_doubt", "1:queued")
		_, err := f.settle(st.Seq, undo.OutcomeDone)
		require.ErrorIs(t, err, undo.ErrRunning, "the call can still take effect")
		f.complete(t, c, st.Seq)
		plan := f.current(t)
		assertStates(t, plan, "2:cannot_undo", "1:queued")
		assert.True(t, plan.Items[0].Blocks, "nobody acknowledged it")
		f.end(t, 1, journal.StepStatusCompleted)
		plan = f.current(t)
		assert.True(t, plan.Open())
		plan = f.settled(t, st.Seq, undo.OutcomeSkipped)
		assert.False(t, plan.Open())
	})
	t.Run("it did not run", func(t *testing.T) {
		t.Parallel()
		f, c, seq := inDoubt(t)
		message := "refused"
		_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, seq,
			&calls.Completion{ClientCallID: c.ClientCallID, Error: &message})
		require.NoError(t, err)
		assertStates(t, f.current(t), "1:skipped", "2:queued")
	})
	for _, outcome := range []undo.Outcome{undo.OutcomeDone, undo.OutcomeSkipped} {
		t.Run("the user says "+string(outcome), func(t *testing.T) {
			t.Parallel()
			f, c, seq := inDoubt(t)
			assertStates(t, f.settled(t, seq, outcome), "1:"+string(outcome), "2:queued")
			f.complete(t, c, seq)
			plan := f.current(t)
			assertStates(t, plan, "1:"+string(outcome), "2:queued")
			assert.Nil(t, plan.Items[0].Compensation)
			want := map[undo.Outcome]journal.UndoState{
				undo.OutcomeDone: journal.UndoStateDone, undo.OutcomeSkipped: journal.UndoStateAvailable,
			}
			assert.Equal(t, want[outcome], plan.Items[0].Step.UndoState)
		})
	}
}

// A write in doubt can run again after the user undid it by hand. Then its effect is there again,
// so a new request undoes it.
func TestAWriteThatRanAgainAfterItsUndo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	lose := func(t *testing.T, tool string) (f *fixture, again *calls.Call, seq int64) {
		t.Helper()
		f = newFixture(t)
		c, st := f.begin(t, tool)
		message := "the connection broke"
		_, err := calls.Complete(ctx, f.engine, f.project, f.run.ID, st.Seq,
			&calls.Completion{ClientCallID: c.ClientCallID, Error: &message, OutcomeUnknown: true})
		require.NoError(t, err)
		f.start(t, from(1), false)
		assertStates(t, f.settled(t, st.Seq, undo.OutcomeDone), "1:done")
		again = &calls.Call{
			ClientCallID: "again", ExecutorID: "shim", PassID: "pass-2", Occurrence: 1,
			Kind: c.Kind, Server: c.Server, Tool: c.Tool, Args: c.Args,
		}
		return f, again, st.Seq
	}
	undoAgain := func(t *testing.T, f *fixture, again *calls.Call, seq int64) {
		t.Helper()
		assertStates(t, f.preview(t, from(1)), "1:in_doubt")
		f.complete(t, again, seq)
		plan := f.current(t)
		assertStates(t, plan, "1:done")
		assert.NotEmpty(t, plan.Items[0].Reason)
		assert.False(t, plan.Items[0].Settled, "it has an effect again")
		assert.Equal(t, journal.UndoStateAvailable, plan.Items[0].Step.UndoState)
		assertStates(t, f.preview(t, from(1)), "1:planned")
		plan = f.start(t, from(1), false)
		assertStates(t, plan, "1:queued")
		assert.Equal(t, plan, f.start(t, from(1), false))
	}
	t.Run("because it is idempotent", func(t *testing.T) {
		t.Parallel()
		f, again, seq := lose(t, "label")
		answer, err := calls.Begin(ctx, f.engine, f.project, f.run.ID, again)
		require.NoError(t, err)
		require.Equal(t, calls.ActionExecute, answer.Action)
		undoAgain(t, f, again, seq)
	})
	t.Run("after a decision", func(t *testing.T) {
		t.Parallel()
		f, again, seq := lose(t, "merge")
		fork := func() error {
			_, err := calls.ForkRun(ctx, f.engine, f.project, f.run.ID, &calls.Fork{ThroughSeq: new(int64), UndoAfter: true})
			return err
		}
		require.NoError(t, fork())
		answer, err := calls.Begin(ctx, f.engine, f.project, f.run.ID, again)
		require.NoError(t, err)
		require.Equal(t, calls.ActionWait, answer.Action)
		require.ErrorContains(t, fork(), "decide on it first", "an approval runs the write again")
		_, err = gates.Decide(ctx, f.engine, f.project, answer.Gate.ID,
			&gates.Decision{ID: "yes", Verdict: journal.GateVerdictApprove, DecidedBy: "test"})
		require.NoError(t, err)
		require.NoError(t, fork(), "maybe nobody takes the approval")
		answer, err = calls.Claim(ctx, f.engine, f.project, f.run.ID, seq,
			calls.Claimant{ClientCallID: again.ClientCallID, ExecutorID: again.ExecutorID}, time.Second)
		require.NoError(t, err)
		require.Equal(t, calls.ActionExecute, answer.Action)
		require.ErrorIs(t, fork(), undo.ErrNotEnded, "it runs")
		assert.Nil(t, f.preview(t, from(1)).Items[0].Gate, "the gate decided already")
		undoAgain(t, f, again, seq)
	})
}

// A skip is about the run of the call that the user knew of. The same call, made again, holds up
// a fork until somebody decides on it.
func TestAWriteThatRanAgainAfterItsUndoWasSkipped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	assertSettled := func(want bool) {
		t.Helper()
		_, err := calls.ForkRun(ctx, f.engine, f.project, f.run.ID, &calls.Fork{ThroughSeq: new(int64), UndoAfter: true})
		if want {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, undo.ErrNotEnded)
		}
		assert.Equal(t, want, f.preview(t, from(1)).Items[0].Settled)
	}
	c, st := f.begin(t, "label")
	message := "the connection broke"
	_, err := calls.Complete(ctx, f.engine, f.project, f.run.ID, st.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &message, OutcomeUnknown: true})
	require.NoError(t, err)
	f.start(t, from(1), false)
	assertSettled(false)
	f.settled(t, st.Seq, undo.OutcomeSkipped)
	assertSettled(true)

	again := *c
	again.ClientCallID, again.PassID = "again", "pass-2"
	answer, err := calls.Begin(ctx, f.engine, f.project, f.run.ID, &again)
	require.NoError(t, err)
	require.Equal(t, calls.ActionExecute, answer.Action)
	assertStates(t, f.preview(t, from(1)), "1:in_doubt")
	assertSettled(false)
	f.complete(t, &again, st.Seq)
	assertStates(t, f.preview(t, from(1)), "1:planned")
	assertSettled(false)
	f.start(t, from(1), false)
	f.settled(t, st.Seq, undo.OutcomeSkipped)
	assertSettled(true)
}

// An attempt that did not go upstream is none: the one before it is still the last that ran.
func TestAnAttemptThatDidNotGoUpstream(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	decide := func(t *testing.T, f *fixture, again *calls.Call, d gates.Decision) calls.Answer { //nolint:gocritic // a test helper
		t.Helper()
		answer, err := calls.Begin(ctx, f.engine, f.project, f.run.ID, again)
		require.NoError(t, err)
		require.Equal(t, calls.ActionWait, answer.Action)
		d.ID, d.DecidedBy = again.ClientCallID, "test"
		_, err = gates.Decide(ctx, f.engine, f.project, answer.Gate.ID, &d)
		require.NoError(t, err)
		answer, err = calls.Claim(ctx, f.engine, f.project, f.run.ID, answer.Step.Seq,
			calls.Claimant{ClientCallID: again.ClientCallID, ExecutorID: again.ExecutorID}, time.Second)
		require.NoError(t, err)
		return answer
	}
	for _, ticked := range []bool{true, false} {
		t.Run(fmt.Sprintf("undone by hand before: %t", ticked), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			c, st := f.begin(t, "merge")
			message := "the connection broke"
			_, err := calls.Complete(ctx, f.engine, f.project, f.run.ID, st.Seq,
				&calls.Completion{ClientCallID: c.ClientCallID, Error: &message, OutcomeUnknown: true})
			require.NoError(t, err)
			f.start(t, from(1), false)
			want := "1:queued"
			if ticked {
				f.settled(t, st.Seq, undo.OutcomeDone)
				want = "1:done"
			}
			f.attach(t, bound(shim("other", "github", "/other", "b"), f.run.ID))
			for i := range 2 { // each abandoned attempt leaves the first one
				again := *c
				again.ClientCallID, again.ExecutorID, again.PassID = fmt.Sprint("again-", i), "other", "pass-2"
				answer := decide(t, f, &again, gates.Decision{Verdict: journal.GateVerdictApprove})
				require.Equal(t, calls.ActionExecute, answer.Action)
				require.NoError(t, calls.Withdraw(ctx, f.engine, f.project, "other", again.ClientCallID))
			}
			last := *c
			last.ClientCallID, last.ExecutorID, last.PassID = "last", "other", "pass-2"
			decide(t, f, &last, gates.Decision{Verdict: journal.GateVerdictSupplyResult, Result: json.RawMessage(`{"content":[]}`)})

			plan := f.current(t)
			assertStates(t, plan, want)
			assert.Empty(t, plan.Items[0].Reason)
			assert.Equal(t, ptr("shim"), plan.Items[0].Step.RanExecutorID)
			assert.Equal(t, st.StartedAt, plan.Items[0].Step.RanAt)
			assert.Equal(t, plan, f.start(t, from(1), false))
		})
	}
}

// The item of a write in doubt names its gate only while the gate waits for a decision.
func TestTheGateOfAnItem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	c, st := f.begin(t, "merge")
	message := "the connection broke"
	_, err := calls.Complete(ctx, f.engine, f.project, f.run.ID, st.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &message, OutcomeUnknown: true})
	require.NoError(t, err)
	assert.Nil(t, f.preview(t, from(1)).Items[0].Gate)
	c.ClientCallID, c.PassID = "again", "pass-2"
	answer, err := calls.Begin(ctx, f.engine, f.project, f.run.ID, c)
	require.NoError(t, err)
	require.Equal(t, calls.ActionWait, answer.Action)
	assert.Equal(t, &answer.Gate.ID, f.preview(t, from(1)).Items[0].Gate)
	_, err = gates.Decide(ctx, f.engine, f.project, answer.Gate.ID,
		&gates.Decision{ID: "no", Verdict: journal.GateVerdictReject, DecidedBy: "test"})
	require.NoError(t, err)
	assert.Nil(t, f.preview(t, from(1)).Items[0].Gate)
}

// A call that waits for an approval did not run, so a plan has no item for it: not while it
// waits, not after it was withdrawn, and not after an equal call took its gate over (#589).
func TestACallThatWaitsForAnApprovalIsNotInThePlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.write(t, "merge")
	server, tool := "github", "pay"
	call := func(id string) *calls.Call {
		return &calls.Call{
			ClientCallID: id, ExecutorID: "shim", PassID: "pass", Occurrence: 1,
			Kind: journal.StepKindMCP, Server: &server, Tool: &tool, Args: json.RawMessage(`{"pr":9}`),
		}
	}
	wait := func(id string) calls.Answer {
		answer, err := calls.Begin(ctx, f.engine, f.project, f.run.ID, call(id))
		require.NoError(t, err)
		require.Equal(t, calls.ActionWait, answer.Action)
		assertStates(t, f.preview(t, from(1)), "1:planned")
		return answer
	}
	first := wait("pay-1")
	require.NoError(t, calls.Withdraw(ctx, f.engine, f.project, "shim", "pay-1"))
	assertStates(t, f.preview(t, from(1)), "1:planned")
	second := wait("pay-2")
	require.Equal(t, first.Gate.ID, second.Gate.ID)

	_, err := gates.Decide(ctx, f.engine, f.project, second.Gate.ID,
		&gates.Decision{ID: "yes", Verdict: journal.GateVerdictApprove, DecidedBy: "test"})
	require.NoError(t, err)
	assertStates(t, f.preview(t, from(1)), "1:planned")
	answer, err := calls.Claim(ctx, f.engine, f.project, f.run.ID, second.Step.Seq,
		calls.Claimant{ClientCallID: "pay-2", ExecutorID: "shim"}, time.Second)
	require.NoError(t, err)
	require.Equal(t, calls.ActionExecute, answer.Action)
	f.complete(t, call("pay-2"), second.Step.Seq)
	assertStates(t, f.preview(t, from(1)), fmt.Sprintf("%d:planned", second.Step.Seq), "1:planned")
}

// A step stays in the plan when its call turns out to have failed: the same request finds it.
func TestTheSameStepsAfterACallFailed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	c, st := f.begin(t, "merge")
	sel := &undo.Selection{Seqs: []int64{1, st.Seq}}
	assertStates(t, f.start(t, sel, false), "2:in_doubt", "1:queued")
	message := "refused"
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, st.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &message})
	require.NoError(t, err)
	assertStates(t, f.start(t, sel, false), "2:skipped", "1:queued")
}

// An undo is no call of the agent, so it does not keep the run of a connection open.
func TestAnUndoIsNoCallOfTheAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	lastEnd := func() (end time.Time) {
		f.tx(t, func(ctx context.Context, tx *journal.Tx) (err error) {
			end, err = tx.LastStepEnd(ctx, f.run.ID)
			return err
		})
		return end
	}
	before := lastEnd()
	f.start(t, from(1), false)
	require.NotNil(t, f.settled(t, 1, undo.OutcomeSkipped).Items[0].Compensation.EndedAt)
	assert.Equal(t, before, lastEnd())
}

// Clicks at the same moment queue one compensation for each step.
func TestRacingRequests(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for range 3 {
		f.write(t, "merge")
	}
	var clicks sync.WaitGroup
	for range 10 {
		clicks.Go(func() {
			_, err := undo.Start(context.Background(), f.engine, f.project, f.run.ID, from(1), false)
			assert.NoError(t, err)
		})
	}
	clicks.Wait()
	assert.Len(t, f.detail(t).Steps, 6)
}

// The steps of a replay served recorded results, so only those that it ran itself are undone.
func TestTheUndoOfAReplay(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge")
	fork, err := calls.ForkRun(context.Background(), f.engine, f.project, f.run.ID, &calls.Fork{})
	require.NoError(t, err)
	f.run = fork
	f.calls = 0
	f.attach(t, bound(shim("agent", "github", "/work", "a"), fork.ID))
	server, tool := "github", "merge"
	call := calls.Call{
		ClientCallID: "replayed", ExecutorID: "agent", PassID: "pass-2", Occurrence: 1, Kind: journal.StepKindMCP,
		Server: &server, Tool: &tool, Args: json.RawMessage(`{"pr":1}`),
	}
	answer, err := calls.Begin(context.Background(), f.engine, f.project, fork.ID, &call)
	require.NoError(t, err)
	require.Equal(t, calls.ActionReplay, answer.Action)
	f.write(t, "merge")
	assertStates(t, f.preview(t, from(1)), "2:planned")
}

// A write of a replay that waits on its gate did not run, and can still run. It never ends when
// somebody cancels the run, so it does not hold up a fork then.
func TestAForkAfterAWriteThatNeverRan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.write(t, "merge")
	replay, err := calls.ForkRun(ctx, f.engine, f.project, f.run.ID, &calls.Fork{})
	require.NoError(t, err)
	f.attach(t, bound(shim("agent", "github", "/work", "a"), replay.ID))
	server, tool := "github", "merge"
	answer, err := calls.Begin(ctx, f.engine, f.project, replay.ID, &calls.Call{
		ClientCallID: "other", ExecutorID: "agent", PassID: "pass-2", Occurrence: 1, Kind: journal.StepKindMCP,
		Server: &server, Tool: &tool, Args: json.RawMessage(`{"pr":99}`),
	})
	require.NoError(t, err)
	require.Equal(t, calls.ActionWait, answer.Action)
	fork := func() error {
		_, err := calls.ForkRun(ctx, f.engine, f.project, replay.ID, &calls.Fork{ThroughSeq: new(int64), UndoAfter: true})
		return err
	}
	require.ErrorContains(t, fork(), "decide on it first")
	_, err = gates.Decide(ctx, f.engine, f.project, answer.Gate.ID,
		&gates.Decision{ID: "live", Verdict: journal.GateVerdictGoLive, DecidedBy: "test"})
	require.NoError(t, err)
	require.ErrorContains(t, fork(), "is approved")
	_, err = calls.EndRun(ctx, f.engine, f.project, replay.ID, &calls.RunEnd{Status: journal.RunStatusCancelled})
	require.NoError(t, err)
	require.NoError(t, fork())
}

func bound(e *journal.Executor, run uuid.UUID) *journal.Executor {
	e.RunID, e.RunBinding = &run, journal.RunBindingFixed
	return e
}

// A compensation that may have run waits for the user, who can also settle it in the plan. That ends
// its gate and its span.
func TestACompensationInDoubt(t *testing.T) {
	t.Parallel()
	for outcome, want := range map[undo.Outcome]struct {
		state string
		ended journal.StepStatus
	}{
		undo.OutcomeRetry:   {"1:queued", journal.StepStatusPending},
		undo.OutcomeDone:    {"1:done", journal.StepStatusCompleted},
		undo.OutcomeSkipped: {"1:skipped", journal.StepStatusFailed},
	} {
		t.Run(string(outcome), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.write(t, "merge")
			f.start(t, from(1), false)
			work := f.poll(t, "shim")
			f.finish(t, work, lost)
			assertStates(t, f.current(t), "1:in_doubt")
			gate := *f.current(t).Items[0].Gate
			plan := f.settled(t, 1, outcome)
			assertStates(t, plan, want.state)
			assert.Equal(t, want.ended, plan.Items[0].Compensation.Status)
			assert.Equal(t, journal.GateStatusCancelled, f.gate(t, gate).Status)
			_, ended, _ := f.span(t, &work.Step)
			assert.Equal(t, outcome != undo.OutcomeRetry, ended)
		})
	}
}

// Only a live executor with the upstream and the working directory of the run counts.
func TestWhichExecutorCanRunACompensation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "merge") // 1, undone by github
	f.write(t, "tag")   // 2, undone by git
	live := func() []bool {
		plan := f.preview(t, from(1))
		assert.Equal(t, !*plan.Items[0].Live || !*plan.Items[1].Live, plan.NeedsCLI())
		return []bool{*plan.Items[0].Live, *plan.Items[1].Live}
	}
	assert.Equal(t, []bool{false, true}, live(), "the run has no executor of git")

	bind := func(e *journal.Executor) func() {
		return f.attach(t, bound(e, f.run.ID))
	}
	die := bind(shim("git-1", "git", "/work", "g"))
	assert.Equal(t, []bool{true, true}, live())
	die()
	assert.Equal(t, []bool{false, true}, live())
	for i, other := range []*journal.Executor{
		{Kind: journal.ExecutorKindCLI, Cwd: "/work", UpstreamSHA256: ptr("g")},
		shim("", "git", "/other", "g"), shim("", "git", "/work", "h"), shim("", "github", "/work", "g"),
		{Kind: journal.ExecutorKindShim, Server: ptr("git"), Cwd: "/work"},
	} {
		other.ID = fmt.Sprint("other-", i)
		f.attach(t, other)
		assert.Equal(t, []bool{false, true}, live(), "executor %d is another one", i)
	}
	f.attach(t, shim("git-2", "git", "/work", "g"))
	assert.Equal(t, []bool{true, true}, live())
	bind(shim("git-3", "git", "/elsewhere", "g"))
	assert.Equal(t, []bool{false, true}, live(), "the run used two gits that differ, so nobody knows which one to use")
}

// A later pass that only gets the recorded result does not become the one that ran the call.
func TestTheExecutorThatRanTheCall(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	die := f.attach(t, bound(shim("old", "github", "/work", "old"), f.run.ID))
	server, tool := "github", "merge"
	call := &calls.Call{
		ClientCallID: "first", ExecutorID: "old", PassID: "pass", Occurrence: 1, Kind: journal.StepKindMCP,
		Server: &server, Tool: &tool, Args: json.RawMessage(`{"pr":1}`),
	}
	_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, call)
	require.NoError(t, err)
	f.complete(t, call, 1)
	live := func() bool { return *f.preview(t, from(1)).Items[0].Live }
	assert.True(t, live())

	die()
	f.attach(t, bound(shim("new", "github", "/other", "new"), f.run.ID))
	call.ClientCallID, call.ExecutorID, call.PassID = "second", "new", "pass-2"
	answer, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, call)
	require.NoError(t, err)
	require.Equal(t, calls.ActionReplay, answer.Action)
	step := f.preview(t, from(1)).Items[0].Step
	assert.Equal(t, []*string{ptr("new"), ptr("old")}, []*string{step.ExecutorID, step.RanExecutorID})
	assert.False(t, live(), "only the shim that did not run it is live")
	f.attach(t, shim("old-2", "github", "/work", "old"))
	assert.True(t, live())
}

func ptr[T any](v T) *T { return &v }
