package journal_test

import (
	"context"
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
		input := putPayload(ctx, t, tx, `{"pr":7}`)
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
		edited := putPayload(ctx, t, tx, `{"pr":8}`)
		want.Status = journal.GateStatusConsumed
		want.Decision = &journal.GateDecision{
			ID: "d1", Verdict: journal.GateVerdictUseRecorded, Scope: journal.GateScopeOnce, EditedInput: &edited,
			SuppliedOutput: &edited, CandidateSeq: ptr(int64(3)), Comment: ptr("same PR"), DecidedBy: "local", DecidedAt: tx.Now(),
		}
		want.RunID, want.Seq = holder.RunID, holder.Seq
		want.ConsumedRunID, want.ConsumedSeq = &holder.RunID, &holder.Seq
		got, err := tx.UpdateGate(ctx, want, journal.GateStatusPending)
		require.NoError(t, err)
		assert.Equal(t, *want, got)
		got, err = tx.Gate(ctx, want.ID)
		require.NoError(t, err)
		assert.Equal(t, *want, got)
		_, err = tx.UpdateGate(ctx, &journal.Gate{ID: uuid.New(), Status: journal.GateStatusExpired, RunID: retry.ID, Seq: 1}, journal.GateStatusPending)
		assert.ErrorIs(t, err, journal.ErrNotFound)
	})

	for _, run := range []journal.Run{origin, retry} {
		detail, err := f.j.GetRun(ctx, f.project, run.ID)
		require.NoError(t, err)
		assert.Equal(t, []journal.Gate{*want}, detail.Gates)
	}
}

// Of two decisions on a gate, and of two claims of it, the first wins. The second fails
// and changes nothing.
func TestUpdateGateNeedsTheExpectedStatus(t *testing.T) {
	t.Parallel()
	for _, verdict := range []journal.GateVerdict{
		journal.GateVerdictApprove, journal.GateVerdictUseRecorded, journal.GateVerdictSupplyResult, journal.GateVerdictGoLive,
	} {
		t.Run(string(verdict), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t)
			run := f.createRun(t, nil)
			var pending journal.Gate
			f.write(t, func(ctx context.Context, tx *journal.Tx) {
				step, err := tx.InsertStep(ctx, newStep(run.ID, "a"))
				require.NoError(t, err)
				pending, err = tx.InsertGate(ctx, newGate(f.project, &step))
				require.NoError(t, err)
			})
			decided := func(status journal.GateStatus, verdict journal.GateVerdict, id string) journal.Gate {
				g := pending
				g.Status = status
				g.Decision = &journal.GateDecision{
					ID: id, Verdict: verdict, Scope: journal.GateScopeOnce, DecidedBy: "local", DecidedAt: pending.RequestedAt,
				}
				return g
			}
			approved := decided(journal.GateStatusApproved, verdict, "d1")
			consumed := approved
			consumed.Status, consumed.ConsumedRunID, consumed.ConsumedSeq = journal.GateStatusConsumed, &run.ID, ptr(int64(1))
			otherClaim := consumed
			otherClaim.ConsumedSeq = ptr(int64(2))

			tests := []struct {
				name    string
				gate    journal.Gate
				from    journal.GateStatus
				want    journal.Gate
				wantErr error
			}{
				{name: "claim before the decision", gate: consumed, from: journal.GateStatusApproved, want: pending, wantErr: journal.ErrGateConflict},
				{name: "first decision", gate: approved, from: journal.GateStatusPending, want: approved},
				{
					name: "second decision", gate: decided(journal.GateStatusRejected, journal.GateVerdictReject, "d2"),
					from: journal.GateStatusPending, want: approved, wantErr: journal.ErrGateConflict,
				},
				{name: "first claim", gate: consumed, from: journal.GateStatusApproved, want: consumed},
				{name: "second claim", gate: otherClaim, from: journal.GateStatusApproved, want: consumed, wantErr: journal.ErrGateConflict},
			}
			for _, tt := range tests {
				err := f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
					_, err := tx.UpdateGate(ctx, &tt.gate, tt.from)
					return err
				})
				require.ErrorIs(t, err, tt.wantErr, tt.name)
				got, err := f.j.GetGate(ctx, f.project, pending.ID)
				require.NoError(t, err)
				assert.Equal(t, tt.want, got, tt.name)
			}
		})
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
