package journal_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// newStep returns a running write step with the given key.
func newStep(runID uuid.UUID, key string) *journal.Step {
	return &journal.Step{
		RunID: runID, StepKey: key, PassID: ptr("pass-1"), Occurrence: ptr(int64(1)), Kind: journal.StepKindMCP,
		Server: ptr("github"), Tool: ptr("merge"), ArgsHash: ptr("ab12"), Effect: journal.StepEffectWrite,
		Status: journal.StepStatusRunning, ClientCallID: ptr("call-" + key), UndoState: journal.UndoStateNone,
		SpanID: "span-" + key,
	}
}

// A step gets the run's next seq when it begins, and the next completion order when it
// completes, in the order of completion. Undo runs in reverse of that order.
func TestStepsGetSeqAndCompletionOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	run := f.createRun(t, nil)
	other := f.createRun(t, nil)
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		insert := func(runID uuid.UUID, key string, status journal.StepStatus) journal.Step {
			st := newStep(runID, key)
			st.Status = status
			got, err := tx.InsertStep(ctx, st)
			require.NoError(t, err)
			return got
		}
		complete := func(st *journal.Step) journal.Step {
			st.Status = journal.StepStatusCompleted
			got, err := tx.UpdateStep(ctx, st)
			require.NoError(t, err)
			return got
		}
		a := insert(run.ID, "a", journal.StepStatusRunning)
		b := insert(run.ID, "b", journal.StepStatusRunning)
		// Another run counts for itself.
		x := insert(other.ID, "x", journal.StepStatusCompleted)
		assert.Equal(t, []int64{1, 2, 1}, []int64{a.Seq, b.Seq, x.Seq})
		assert.Equal(t, ptr(int64(1)), x.CompletionOrder)
		assert.Nil(t, a.CompletionOrder)

		b = complete(&b)
		a = complete(&a)
		c := insert(run.ID, "c", journal.StepStatusCompleted)
		assert.Equal(t, []*int64{ptr(int64(2)), ptr(int64(1)), ptr(int64(3))},
			[]*int64{a.CompletionOrder, b.CompletionOrder, c.CompletionOrder})
		// A completed step keeps its order.
		b.UndoState = journal.UndoStateDone
		b = complete(&b)
		assert.Equal(t, ptr(int64(1)), b.CompletionOrder)
	})
}

// A run has one step per step key and per client call id, so a repeated begin finds the
// step that the first one made.
func TestStepKeysAreUniqueInTheRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	run := f.createRun(t, nil)
	other := f.createRun(t, nil)
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		first, err := tx.InsertStep(ctx, newStep(run.ID, "a"))
		require.NoError(t, err)

		byCall, err := tx.StepByClientCallID(ctx, run.ID, "call-a")
		require.NoError(t, err)
		assert.Equal(t, first, byCall)
		byKey, err := tx.StepByKey(ctx, run.ID, "a")
		require.NoError(t, err)
		assert.Equal(t, first, byKey)
		_, err = tx.StepByKey(ctx, other.ID, "a")
		assert.ErrorIs(t, err, journal.ErrNotFound)
	})
	tests := []struct {
		name         string
		stepKey      string
		clientCallID string
	}{
		{name: "step key", stepKey: "a", clientCallID: "call-b"},
		{name: "client call id", stepKey: "b", clientCallID: "call-a"},
	}
	for _, tt := range tests {
		ctx := context.Background()
		err := f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
			st := newStep(run.ID, tt.stepKey)
			st.ClientCallID = &tt.clientCallID
			_, err := tx.InsertStep(ctx, st)
			return err
		})
		assert.ErrorContains(t, err, "UNIQUE constraint failed", tt.name)
	}
}

// Only the running write steps of the named executor become in_doubt. No executor names
// the steps that the server itself ran.
func TestMarkInDoubt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	run := f.createRun(t, nil)
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		for _, step := range []struct {
			key      string
			executor *string
			effect   journal.StepEffect
			status   journal.StepStatus
		}{
			{"a write", ptr("shim-a"), journal.StepEffectWrite, journal.StepStatusRunning},
			{"a read", ptr("shim-a"), journal.StepEffectRead, journal.StepStatusRunning},
			{"a done", ptr("shim-a"), journal.StepEffectWrite, journal.StepStatusCompleted},
			{"a gate", ptr("shim-a"), journal.StepEffectWrite, journal.StepStatusAwaitingGate},
			{"b write", ptr("shim-b"), journal.StepEffectWrite, journal.StepStatusRunning},
			{"c read", ptr("shim-c"), journal.StepEffectRead, journal.StepStatusRunning},
			{"server write", nil, journal.StepEffectWrite, journal.StepStatusRunning},
		} {
			st := newStep(run.ID, step.key)
			st.ExecutorID, st.Effect, st.Status = step.executor, step.effect, step.status
			_, err := tx.InsertStep(ctx, st)
			require.NoError(t, err)
		}
		inDoubt := func() []string {
			var keys []string
			for _, key := range []string{"a write", "a read", "a done", "a gate", "b write", "c read", "server write"} {
				st, err := tx.StepByKey(ctx, run.ID, key)
				require.NoError(t, err)
				if st.Status == journal.StepStatusInDoubt {
					keys = append(keys, key)
				}
			}
			return keys
		}

		executors, err := tx.RunningExecutors(ctx)
		require.NoError(t, err)
		assert.Equal(t, []string{"shim-a", "shim-b", "shim-c"}, executors)
		marked, err := tx.MarkInDoubt(ctx, ptr("shim-a"))
		require.NoError(t, err)
		assert.Equal(t, int64(1), marked)
		assert.Equal(t, []string{"a write"}, inDoubt())
		marked, err = tx.MarkInDoubt(ctx, nil)
		require.NoError(t, err)
		assert.Equal(t, int64(1), marked)
		assert.Equal(t, []string{"a write", "server write"}, inDoubt())
		executors, err = tx.RunningExecutors(ctx)
		require.NoError(t, err)
		assert.Equal(t, []string{"shim-a", "shim-b", "shim-c"}, executors, "the reads of shim-a and shim-c still run")
	})
}

// Every field of a step reads back as it was written, at insert and after an update. An
// inline value and an undo spec keep their bytes: <, > and & are not escaped, so the size
// stays right.
func TestStepRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	source := f.createRun(t, nil)
	run := f.createRun(t, nil)

	var want *journal.Step
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		const inputJSON = `{"pr":7,"title":"<b>a && b</b>"}`
		input := putPayload(ctx, t, tx, inputJSON)
		want = newStep(run.ID, "a")
		want.StepName, want.Input, want.EffectiveInput = ptr("merge"), &input, &input
		want.JSONRPCID, want.ExecutorID, want.Attempt = ptr("3"), ptr("shim-1"), 1
		want.SourceRunID, want.SourceSeq, want.Diverged = &source.ID, ptr(int64(4)), true
		want.PolicyVersion, want.PolicyRule = ptr(int64(2)), ptr("servers.github.tools[0]")
		want.StartedAt = ptr(tx.Now())
		got, err := tx.InsertStep(ctx, want)
		require.NoError(t, err)
		want.Seq, want.RanExecutorID, want.RanAt = 1, want.ExecutorID, want.StartedAt
		assert.Equal(t, *want, got)
		assert.Equal(t, inputJSON, string(got.Input.Value))
		assert.Equal(t, int64(len(inputJSON)), got.Input.Size)
		got, err = tx.Step(ctx, run.ID, 1)
		require.NoError(t, err)
		assert.Equal(t, *want, got)

		output := putPayload(ctx, t, tx, `{"merged":true}`)
		gateID := uuid.New()
		want.Status, want.Output, want.IsError = journal.StepStatusCompleted, &output, true
		want.PassID, want.Occurrence, want.Resumed = ptr("pass-2"), ptr(int64(2)), true
		want.GateID, want.Error = &gateID, ptr("slow")
		want.UndoState, want.UndoSpec = journal.UndoStateAvailable, &journal.UndoSpec{
			Server: "github", Tool: "revert", Args: ptr(putPayload(ctx, t, tx, `{"note":"<a> & <b>"}`)), Idempotent: true,
			Instruction: "<c> & <d>", Reason: "<e>", PolicyVersion: 2, PolicyRule: "servers.github.tools[0]",
		}
		want.EndedAt = ptr(tx.Now().Add(time.Second))
		got, err = tx.UpdateStep(ctx, want)
		require.NoError(t, err)
		want.CompletionOrder = ptr(int64(1))
		assert.Equal(t, *want, got)

		got, err = tx.Step(ctx, run.ID, 1)
		require.NoError(t, err)
		assert.Equal(t, *want, got)
		_, err = tx.Step(ctx, run.ID, 2)
		assert.ErrorIs(t, err, journal.ErrNotFound)
	})
	detail, err := f.j.GetRun(ctx, f.project, run.ID)
	require.NoError(t, err)
	assert.Equal(t, []journal.Step{*want}, detail.Steps)
}

// EndStep stores the end of a call, and answers with the step as it reads back. What it does not
// store stays as it was.
func TestEndStep(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	run := f.createRun(t, nil)
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		for i, end := range []struct {
			key   string
			order *int64
			set   func(st *journal.Step)
		}{
			{key: "a", order: ptr(int64(1)), set: func(st *journal.Step) {
				st.Status, st.Output = journal.StepStatusCompleted, ptr(putPayload(ctx, t, tx, `{"merged":true}`))
				st.UndoState, st.UndoSpec = journal.UndoStateAvailable, &journal.UndoSpec{Server: "github", Tool: "revert"}
			}},
			{key: "b", set: func(st *journal.Step) { st.Status, st.Error = journal.StepStatusFailed, ptr("refused") }},
			{key: "c", order: ptr(int64(2)), set: func(st *journal.Step) {
				st.Status, st.Output, st.IsError = journal.StepStatusCompleted, ptr(putPayload(ctx, t, tx, `{}`)), true
			}},
		} {
			st := newStep(run.ID, end.key)
			st.Input, st.ExecutorID, st.Attempt = ptr(putPayload(ctx, t, tx, `{"pr":7}`)), ptr("shim-1"), 1
			st.StartedAt = ptr(tx.Now())
			want, err := tx.InsertStep(ctx, st)
			require.NoError(t, err)
			end.set(&want)
			want.EndedAt = ptr(tx.Now().Add(time.Second))
			got, err := tx.EndStep(ctx, &want)
			require.NoError(t, err)
			want.CompletionOrder = end.order
			assert.Equal(t, want, got)
			got, err = tx.Step(ctx, run.ID, int64(i+1))
			require.NoError(t, err)
			assert.Equal(t, want, got)
		}
		missing := newStep(run.ID, "d")
		missing.Seq = 9
		_, err := tx.EndStep(ctx, missing)
		assert.ErrorIs(t, err, journal.ErrNotFound)
	})
}
