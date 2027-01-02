package gates_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

type fixture struct {
	engine  *supervisor.Supervisor
	project uuid.UUID
	run     journal.Run
	steps   int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	project, err := db.GetOrCreateProjectByName(ctx, "gates")
	require.NoError(t, err)
	f := &fixture{engine: supervisor.New(db, time.Hour), project: project.ID}
	t.Cleanup(f.engine.Close)
	f.run = f.newRun(t)
	return f
}

func (f *fixture) newRun(t *testing.T) journal.Run {
	t.Helper()
	run, err := calls.CreateRun(context.Background(), f.engine,
		&journal.Run{ProjectID: f.project, Origin: journal.RunOriginGateway, Name: "agent"}, nil)
	require.NoError(t, err)
	return run
}

// write runs fn in one journal transaction and fails the test on an error.
func (f *fixture) write(t *testing.T, fn func(context.Context, *journal.Tx) error) {
	t.Helper()
	require.NoError(t, f.engine.WithTx(context.Background(), fn))
}

// insertStep inserts a step of run that waits on a gate.
func (f *fixture) insertStep(ctx context.Context, tx *journal.Tx, runID uuid.UUID) (journal.Step, error) {
	f.steps++
	key := fmt.Sprintf("github/merge#%d", f.steps)
	return tx.InsertStep(ctx, &journal.Step{
		RunID: runID, StepKey: key, PassID: ptr("p1"), Occurrence: ptr(int64(f.steps)), Kind: journal.StepKindMCP,
		Server: ptr("github"), Tool: ptr("merge"), ArgsHash: ptr("ab12"), Effect: journal.StepEffectWrite,
		Status: journal.StepStatusAwaitingGate, ClientCallID: ptr(key), UndoState: journal.UndoStateNone, SpanID: key,
	})
}

// openGate opens a pending gate of this kind on a new step of the fixture's run, which
// expires after ttl.
func (f *fixture) openGate(t *testing.T, kind journal.GateKind, ttl time.Duration) journal.Gate {
	t.Helper()
	var gate journal.Gate
	f.write(t, func(ctx context.Context, tx *journal.Tx) error {
		step, err := f.insertStep(ctx, tx, f.run.ID)
		if err != nil {
			return err
		}
		gate, err = tx.InsertGate(ctx, &journal.Gate{
			ProjectID: f.project, Kind: kind, Status: journal.GateStatusPending, RunID: step.RunID, Seq: step.Seq,
			OriginRunID: step.RunID, Server: step.Server, Tool: step.Tool, ArgsHash: step.ArgsHash,
			Candidates: []int64{3, 5}, OnTimeout: journal.GateTimeoutDeny, ExpiresAt: tx.Now().Add(ttl),
		})
		return err
	})
	return gate
}

func (f *fixture) gate(t *testing.T, id uuid.UUID) journal.Gate {
	t.Helper()
	reads, err := f.engine.Journal(context.Background())
	require.NoError(t, err)
	g, err := reads.GetGate(context.Background(), f.project, id)
	require.NoError(t, err)
	return g
}

func (f *fixture) decide(g *journal.Gate, d gates.Decision) (journal.Gate, error) {
	d.DecidedBy = "local"
	return gates.Decide(context.Background(), f.engine, f.project, g.ID, &d)
}

func ptr[T any](v T) *T { return &v }

// Of two different decisions on a gate the first wins. The second fails with the gate
// and the first decision, and changes nothing.
func TestTheFirstDecisionWins(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		first, second gates.Decision
		want          journal.GateStatus
	}{
		{
			name:  "approve, then reject",
			first: gates.Decision{ID: "d1", Verdict: journal.GateVerdictApprove}, second: gates.Decision{ID: "d2", Verdict: journal.GateVerdictReject},
			want: journal.GateStatusApproved,
		},
		{
			name:  "reject, then approve",
			first: gates.Decision{ID: "d1", Verdict: journal.GateVerdictReject}, second: gates.Decision{ID: "d2", Verdict: journal.GateVerdictApprove},
			want: journal.GateStatusRejected,
		},
		{
			name:  "the same verdict with another id",
			first: gates.Decision{ID: "d1", Verdict: journal.GateVerdictApprove}, second: gates.Decision{ID: "d2", Verdict: journal.GateVerdictApprove},
			want: journal.GateStatusApproved,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			g := f.openGate(t, journal.GateKindApproval, time.Hour)
			first, err := f.decide(&g, tt.first)
			require.NoError(t, err)
			assert.Equal(t, tt.want, first.Status)
			assert.Equal(t, &journal.GateDecision{
				ID: tt.first.ID, Verdict: tt.first.Verdict, Scope: journal.GateScopeOnce, DecidedBy: "local",
				DecidedAt: first.Decision.DecidedAt,
			}, first.Decision)

			_, err = f.decide(&g, tt.second)
			var conflict *gates.ConflictError
			require.ErrorAs(t, err, &conflict)
			assert.ErrorIs(t, err, journal.ErrGateConflict)
			assert.Equal(t, first, conflict.Gate)
			assert.Equal(t, first, f.gate(t, g.ID))
		})
	}
}

// The same decision id again is the same decision: it returns the gate and changes
// nothing, whatever else the request says, also after a claim consumed the gate.
func TestARepeatedDecisionIsANoOp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	g := f.openGate(t, journal.GateKindApproval, time.Hour)
	first, err := f.decide(&g, gates.Decision{ID: "d1", Verdict: journal.GateVerdictApprove, Comment: ptr("ship it")})
	require.NoError(t, err)

	again, err := f.decide(&g, gates.Decision{ID: "d1", Verdict: journal.GateVerdictReject})
	require.NoError(t, err)
	assert.Equal(t, first, again)
	assert.Equal(t, first, f.gate(t, g.ID))

	f.write(t, func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.UpdateGate(ctx, g.ID, journal.GateStatusApproved, func(g *journal.Gate) {
			g.Status, g.ConsumedRunID, g.ConsumedSeq = journal.GateStatusConsumed, &g.RunID, &g.Seq
		})
		return err
	})
	consumed := f.gate(t, g.ID)
	again, err = f.decide(&g, gates.Decision{ID: "d1", Verdict: journal.GateVerdictApprove})
	require.NoError(t, err)
	assert.Equal(t, consumed, again)
}

// A decision reads the gate in its own transaction. A gate that a retried call adopted
// after the decider read it keeps its new holder.
func TestADecisionKeepsTheHolderOfAnAdoption(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	g := f.openGate(t, journal.GateKindApproval, time.Hour)
	copied := f.gate(t, g.ID)
	retry := f.newRun(t)
	var holder journal.Step
	f.write(t, func(ctx context.Context, tx *journal.Tx) (err error) {
		if holder, err = f.insertStep(ctx, tx, retry.ID); err != nil {
			return err
		}
		_, err = tx.UpdateGate(ctx, g.ID, journal.GateStatusPending, func(g *journal.Gate) { g.RunID, g.Seq = holder.RunID, holder.Seq })
		return err
	})

	decided, err := f.decide(&copied, gates.Decision{ID: "d1", Verdict: journal.GateVerdictApprove})
	require.NoError(t, err)
	assert.Equal(t, journal.GateStatusApproved, decided.Status)
	assert.Equal(t, []any{holder.RunID, holder.Seq, f.run.ID}, []any{decided.RunID, decided.Seq, decided.OriginRunID})
	assert.Equal(t, decided, f.gate(t, g.ID))
}

// A decision on a gate whose time passed records the expiry and fails with the gate,
// also after a cancel of its run. A decision on a cancelled gate fails too.
func TestADecisionOnAClosedGate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	expired := f.openGate(t, journal.GateKindApproval, 0)
	cancelled := f.openGate(t, journal.GateKindApproval, time.Hour)
	// The cancel of the run leaves the gate that expired before it expired.
	_, err := calls.EndRun(context.Background(), f.engine, f.project, f.run.ID, &calls.RunEnd{Status: journal.RunStatusCancelled})
	require.NoError(t, err)
	assert.Equal(t, journal.GateStatusExpired, f.gate(t, expired.ID).Status)

	for g, want := range map[*journal.Gate]journal.GateStatus{
		&expired: journal.GateStatusExpired, &cancelled: journal.GateStatusCancelled,
	} {
		_, err := f.decide(g, gates.Decision{ID: "d1", Verdict: journal.GateVerdictApprove})
		var conflict *gates.ConflictError
		require.ErrorAs(t, err, &conflict)
		assert.Equal(t, want, conflict.Gate.Status)
		assert.Nil(t, conflict.Gate.Decision)
	}
	f.write(t, func(ctx context.Context, tx *journal.Tx) error {
		stored, err := tx.Gate(ctx, expired.ID)
		assert.Equal(t, journal.GateStatusExpired, stored.Status, "the decision wrote the expiry")
		return err
	})
}

// A decision fits its verdict and its gate, and stores its values.
func TestDecisionsAndTheirGates(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		kind     journal.GateKind
		decision gates.Decision
		want     *journal.GateDecision
		wantErr  error
	}{
		{
			name: "approve with edits", kind: journal.GateKindApproval,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": 8}`), Scope: journal.GateScopeOnce},
			want: &journal.GateDecision{
				Verdict: journal.GateVerdictApprove, Scope: journal.GateScopeOnce,
				EditedInput: &journal.PayloadRef{Value: json.RawMessage(`{"pr":8}`), Size: 8},
			},
		},
		{
			name: "use a recorded result", kind: journal.GateKindDivergence,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictUseRecorded, CandidateSeq: ptr(int64(5))},
			want:     &journal.GateDecision{Verdict: journal.GateVerdictUseRecorded, Scope: journal.GateScopeOnce, CandidateSeq: ptr(int64(5))},
		},
		{
			name: "supply a result", kind: journal.GateKindInDoubt,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictSupplyResult, Result: json.RawMessage(`"done"`)},
			want: &journal.GateDecision{
				Verdict: journal.GateVerdictSupplyResult, Scope: journal.GateScopeOnce,
				SuppliedOutput: &journal.PayloadRef{Value: json.RawMessage(`"done"`), Size: 6},
			},
		},
		{
			name: "run a call in doubt live", kind: journal.GateKindInDoubt,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictApprove},
			want:     &journal.GateDecision{Verdict: journal.GateVerdictApprove, Scope: journal.GateScopeOnce},
		},
		{
			name: "a call in doubt with edits", kind: journal.GateKindInDoubt,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": 8}`)},
			wantErr:  gates.ErrInvalidDecision,
		},
		{
			name: "go live on a call in doubt", kind: journal.GateKindInDoubt,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictGoLive}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "go live", kind: journal.GateKindDivergence, decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictGoLive},
			want: &journal.GateDecision{Verdict: journal.GateVerdictGoLive, Scope: journal.GateScopeOnce},
		},
		{
			name: "a replay choice on an approval gate", kind: journal.GateKindApproval,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictGoLive}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "a step that is no candidate", kind: journal.GateKindDivergence,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictUseRecorded, CandidateSeq: ptr(int64(4))},
			wantErr:  gates.ErrInvalidDecision,
		},
		{
			name: "use_recorded without a step", kind: journal.GateKindDivergence,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictUseRecorded}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "supply_result without a result", kind: journal.GateKindInDoubt,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictSupplyResult}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "a reject with edits", kind: journal.GateKindApproval,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictReject, EditedArgs: json.RawMessage(`{}`)},
			wantErr:  gates.ErrInvalidDecision,
		},
		{
			name: "no decision id", kind: journal.GateKindApproval,
			decision: gates.Decision{Verdict: journal.GateVerdictApprove}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "an unknown verdict", kind: journal.GateKindApproval,
			decision: gates.Decision{ID: "d", Verdict: "maybe"}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "edits that also cover later calls", kind: journal.GateKindApproval,
			decision: gates.Decision{
				ID: "d", Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": 8}`), Scope: journal.GateScopeRunToolArgs,
			},
			wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "edits that are no object", kind: journal.GateKindApproval,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`[8]`)},
			wantErr:  gates.ErrInvalidDecision,
		},
		{
			name: "edits of a divergence", kind: journal.GateKindDivergence,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": 8}`)},
			want: &journal.GateDecision{
				Verdict: journal.GateVerdictApprove, Scope: journal.GateScopeOnce,
				EditedInput: &journal.PayloadRef{Value: json.RawMessage(`{"pr":8}`), Size: 8},
			},
		},
		{
			name: "a rejection of later calls", kind: journal.GateKindApproval,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictReject, Scope: journal.GateScopeRunToolArgs}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "later calls of a gate without a policy", kind: journal.GateKindApproval,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictApprove, Scope: journal.GateScopeRunToolArgs}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "later calls of a divergence", kind: journal.GateKindDivergence,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictApprove, Scope: journal.GateScopeRunTool}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "later calls of one in doubt", kind: journal.GateKindInDoubt,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictApprove, Scope: journal.GateScopeRunToolArgs}, wantErr: gates.ErrInvalidDecision,
		},
		{
			name: "an unknown scope", kind: journal.GateKindApproval,
			decision: gates.Decision{ID: "d", Verdict: journal.GateVerdictApprove, Scope: "forever"}, wantErr: gates.ErrInvalidDecision,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			g := f.openGate(t, tt.kind, time.Hour)
			got, err := f.decide(&g, tt.decision)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Equal(t, g, f.gate(t, g.ID), "the gate stays pending")
				return
			}
			require.NoError(t, err)
			tt.want.ID, tt.want.DecidedBy, tt.want.DecidedAt = "d", "local", got.Decision.DecidedAt
			assert.Equal(t, tt.want, got.Decision)
			assert.Equal(t, journal.GateStatusApproved, got.Status)
		})
	}
}

// A gate of another project is not found.
func TestADecisionInAnotherProject(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	g := f.openGate(t, journal.GateKindApproval, time.Hour)
	d := gates.Decision{ID: "d1", Verdict: journal.GateVerdictApprove, DecidedBy: "local"}
	_, err := gates.Decide(context.Background(), f.engine, uuid.New(), g.ID, &d)
	require.ErrorIs(t, err, journal.ErrNotFound)
	_, err = gates.Wait(context.Background(), f.engine, uuid.New(), g.ID, time.Hour)
	require.ErrorIs(t, err, journal.ErrNotFound)
	assert.Equal(t, g, f.gate(t, g.ID))
}

// A commit that changes a gate closes the channel of GateChanges, so a wait wakes for a
// decision without polling; a commit that changes no gate, or a decision that fails,
// does not close it.
func TestGateChangesWakeWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	g := f.openGate(t, journal.GateKindApproval, time.Hour)

	changes := f.engine.GateChanges()
	f.newRun(t)
	_, err := f.decide(&g, gates.Decision{ID: "d1", Verdict: journal.GateVerdictUseRecorded, CandidateSeq: ptr(int64(3))})
	require.ErrorIs(t, err, gates.ErrInvalidDecision)
	select {
	case <-changes:
		t.Fatal("no gate changed")
	default:
	}
	_, err = f.decide(&g, gates.Decision{ID: "d1", Verdict: journal.GateVerdictApprove})
	require.NoError(t, err)
	select {
	case <-changes:
	default:
		t.Fatal("the decision changed the gate")
	}
}

// A wait returns the gate once it is decided, cancelled or expired, and the pending gate
// when its time is up or the server stops. It ends with the caller's context.
func TestWait(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const long = time.Minute

	t.Run("decided", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		g := f.openGate(t, journal.GateKindApproval, time.Hour)
		waited, parked := make(chan journal.Gate), gates.Parked(g.ID)
		go func() {
			got, err := gates.Wait(ctx, f.engine, f.project, g.ID, long)
			assert.NoError(t, err)
			waited <- got
		}()
		<-parked
		decided, err := f.decide(&g, gates.Decision{ID: "d1", Verdict: journal.GateVerdictReject})
		require.NoError(t, err)
		assert.Equal(t, decided, <-waited)
	})

	t.Run("cancelled with its run", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		g := f.openGate(t, journal.GateKindApproval, time.Hour)
		waited, parked := make(chan journal.Gate), gates.Parked(g.ID)
		go func() {
			got, err := gates.Wait(ctx, f.engine, f.project, g.ID, long)
			assert.NoError(t, err)
			waited <- got
		}()
		<-parked
		_, err := calls.EndRun(ctx, f.engine, f.project, f.run.ID, &calls.RunEnd{Status: journal.RunStatusCancelled})
		require.NoError(t, err)
		assert.Equal(t, journal.GateStatusCancelled, (<-waited).Status)
	})

	t.Run("expired", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		g := f.openGate(t, journal.GateKindApproval, 50*time.Millisecond)
		got, err := gates.Wait(ctx, f.engine, f.project, g.ID, long)
		require.NoError(t, err)
		assert.Equal(t, journal.GateStatusExpired, got.Status)
		assert.False(t, time.Now().Before(g.ExpiresAt))
	})

	t.Run("time is up", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		g := f.openGate(t, journal.GateKindApproval, time.Hour)
		got, err := gates.Wait(ctx, f.engine, f.project, g.ID, 20*time.Millisecond)
		require.NoError(t, err)
		assert.Equal(t, g, got)
	})

	t.Run("the server stops", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		g := f.openGate(t, journal.GateKindApproval, time.Hour)
		f.engine.Stop()
		got, err := gates.Wait(ctx, f.engine, f.project, g.ID, long)
		require.NoError(t, err)
		assert.Equal(t, g, got)
	})

	t.Run("the request ends", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		g := f.openGate(t, journal.GateKindApproval, time.Hour)
		ended, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		_, err := gates.Wait(ended, f.engine, f.project, g.ID, long)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

// A divergence gate does not consume its candidates: a later hit can use one first. A decision
// that picks a used one fails, and one that picks an unused one wins (#592).
func TestUseRecordedTakesAnUnusedStep(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	g := f.openGate(t, journal.GateKindDivergence, time.Hour)
	source := uuid.New()
	f.write(t, func(ctx context.Context, tx *journal.Tx) error {
		st, err := f.insertStep(ctx, tx, f.run.ID)
		if err != nil {
			return err
		}
		st.Status, st.SourceRunID, st.SourceSeq = journal.StepStatusReplayed, &source, ptr(int64(3))
		_, err = tx.UpdateStep(ctx, &st)
		return err
	})

	_, err := f.decide(&g, gates.Decision{ID: "d1", Verdict: journal.GateVerdictUseRecorded, CandidateSeq: ptr(int64(3))})
	require.ErrorIs(t, err, gates.ErrInvalidDecision)
	assert.Equal(t, journal.GateStatusPending, f.gate(t, g.ID).Status)
	decided, err := f.decide(&g, gates.Decision{ID: "d2", Verdict: journal.GateVerdictUseRecorded, CandidateSeq: ptr(int64(5))})
	require.NoError(t, err)
	assert.Equal(t, journal.GateStatusApproved, decided.Status)
	assert.Equal(t, int64(5), *decided.Decision.CandidateSeq)
}
