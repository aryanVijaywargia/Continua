package journal_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/journal"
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
		err := f.j.WithTx(ctx, func(tx *journal.Tx) error {
			st := newStep(run.ID, tt.stepKey)
			st.ClientCallID = &tt.clientCallID
			_, err := tx.InsertStep(ctx, st)
			return err
		})
		assert.ErrorContains(t, err, "UNIQUE constraint failed", tt.name)
	}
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
		want.Seq = 1
		assert.Equal(t, *want, got)
		assert.Equal(t, inputJSON, string(got.Input.Value))
		assert.Equal(t, int64(len(inputJSON)), got.Input.Size)

		output := putPayload(ctx, t, tx, `{"merged":true}`)
		gateID := uuid.New()
		want.Status, want.Output, want.IsError = journal.StepStatusCompleted, &output, true
		want.PassID, want.Occurrence, want.Resumed = ptr("pass-2"), ptr(int64(2)), true
		want.GateID, want.Error = &gateID, ptr("slow")
		want.UndoState, want.UndoSpec = journal.UndoStateAvailable, json.RawMessage(`{"tool":"revert","args":{"note":"<a> & <b>"}}`)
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
