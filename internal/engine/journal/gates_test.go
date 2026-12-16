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

// newGate returns a pending approval gate on step.
func newGate(project uuid.UUID, step *journal.Step) *journal.Gate {
	return &journal.Gate{
		ProjectID: project, Kind: journal.GateKindApproval, Status: journal.GateStatusPending,
		RunID: step.RunID, Seq: step.Seq, OriginRunID: step.RunID, Server: step.Server, Tool: step.Tool,
		ArgsHash: step.ArgsHash, OnTimeout: journal.GateTimeoutDeny, ExpiresAt: time.UnixMicro(4_000_000_000_000_000).UTC(),
	}
}

// Every field of a gate reads back as it was written, when it opens, when it is decided
// and when a call of another run adopts and claims it. Both runs list it: the run that
// opened it and the run that holds it.
func TestGateRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	origin := f.createRun(t, nil)
	retry := f.createRun(t, nil)

	var want *journal.Gate
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		step, err := tx.InsertStep(ctx, newStep(origin.ID, "a"))
		require.NoError(t, err)
		input, err := tx.PutPayload(ctx, json.RawMessage(`{"pr":7}`))
		require.NoError(t, err)
		want = newGate(f.project, &step)
		want.Kind, want.Input, want.Candidates = journal.GateKindDivergence, &input, []int64{3, 5}
		want.PolicyVersion, want.PolicyRule = ptr(int64(2)), ptr("servers.github.tools[0]")
		got, err := tx.InsertGate(ctx, want)
		require.NoError(t, err)
		want.ID, want.RequestedAt = got.ID, tx.Now()
		assert.Equal(t, *want, got)
	})

	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		holder, err := tx.InsertStep(ctx, newStep(retry.ID, "a"))
		require.NoError(t, err)
		edited, err := tx.PutPayload(ctx, json.RawMessage(`{"pr":8}`))
		require.NoError(t, err)
		want.Status = journal.GateStatusConsumed
		want.Decision = &journal.GateDecision{
			ID: "d1", Verdict: journal.GateVerdictUseRecorded, Scope: journal.GateScopeOnce, EditedInput: &edited,
			SuppliedOutput: &edited, CandidateSeq: ptr(int64(3)), Comment: ptr("same PR"), DecidedBy: "local", DecidedAt: tx.Now(),
		}
		want.RunID, want.Seq = holder.RunID, holder.Seq
		want.ConsumedRunID, want.ConsumedSeq = &holder.RunID, &holder.Seq
		got, err := tx.UpdateGate(ctx, want)
		require.NoError(t, err)
		assert.Equal(t, *want, got)
		got, err = tx.Gate(ctx, want.ID)
		require.NoError(t, err)
		assert.Equal(t, *want, got)
		_, err = tx.UpdateGate(ctx, &journal.Gate{ID: uuid.New(), Status: journal.GateStatusExpired, RunID: retry.ID, Seq: 1})
		assert.ErrorIs(t, err, journal.ErrNotFound)
	})

	for _, run := range []journal.Run{origin, retry} {
		detail, err := f.j.GetRun(ctx, f.project, run.ID)
		require.NoError(t, err)
		assert.Equal(t, []journal.Gate{*want}, detail.Gates)
	}
}

// A gate belongs to one project, and the list and the count take the same filters.
func TestListAndCountGates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	other, err := f.db.GetOrCreateProjectByName(ctx, "other")
	require.NoError(t, err)
	runs := []journal.Run{f.createRun(t, nil), f.createRun(t, nil)}
	var gates []journal.Gate
	for i, run := range runs {
		f.write(t, func(ctx context.Context, tx *journal.Tx) {
			step, err := tx.InsertStep(ctx, newStep(run.ID, "a"))
			require.NoError(t, err)
			g := newGate(f.project, &step)
			if i == 1 {
				g.Kind, g.Status = journal.GateKindInDoubt, journal.GateStatusRejected
			}
			gate, err := tx.InsertGate(ctx, g)
			require.NoError(t, err)
			gates = append(gates, gate)
		})
	}

	tests := []struct {
		name   string
		filter journal.GateFilter
		want   []journal.Gate
	}{
		{name: "newest first", want: []journal.Gate{gates[1], gates[0]}},
		{name: "status", filter: journal.GateFilter{Status: ptr(journal.GateStatusPending)}, want: gates[:1]},
		{name: "kind", filter: journal.GateFilter{Kind: ptr(journal.GateKindInDoubt)}, want: gates[1:]},
		{name: "run", filter: journal.GateFilter{RunID: &runs[0].ID}, want: gates[:1]},
		{name: "no match", filter: journal.GateFilter{RunID: &runs[0].ID, Status: ptr(journal.GateStatusRejected)}, want: []journal.Gate{}},
		{name: "other project", filter: journal.GateFilter{ProjectID: other.ID}, want: []journal.Gate{}},
	}
	for _, tt := range tests {
		if tt.filter.ProjectID == uuid.Nil {
			tt.filter.ProjectID = f.project
		}
		count, err := f.j.CountGates(ctx, tt.filter)
		require.NoError(t, err, tt.name)
		assert.Equal(t, len(tt.want), count, tt.name)
		tt.filter.Limit = 10
		list, err := f.j.ListGates(ctx, tt.filter)
		require.NoError(t, err, tt.name)
		assert.Equal(t, journal.GateList{Gates: tt.want, Total: len(tt.want)}, list, tt.name)
	}

	got, err := f.j.GetGate(ctx, f.project, gates[0].ID)
	require.NoError(t, err)
	assert.Equal(t, gates[0], got)
	_, err = f.j.GetGate(ctx, other.ID, gates[0].ID)
	assert.ErrorIs(t, err, journal.ErrNotFound)
}
