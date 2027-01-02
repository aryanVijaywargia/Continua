package journal_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/proc"
)

// An open run without a connected agent is inactive (#910). A server that knows its agents says so at
// once, and one that does not know them yet 10 minutes after the last call.
func TestAnOpenRunWithoutAnAgentIsInactive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	self, err := proc.Read(os.Getpid())
	if err != nil {
		t.Skip("this system does not tell when a process started")
	}
	add := func(change func(r *journal.Run)) uuid.UUID {
		return f.createRun(t, func(r *journal.Run) {
			r.Status = journal.RunStatusOpen
			change(r)
		}).ID
	}
	lastCall := func(ago time.Duration) func(*journal.Run) {
		return func(r *journal.Run) { r.LastCallAt = ptr(time.Now().Add(-ago)) }
	}
	process := func(start int64) func(*journal.Run) {
		return func(r *journal.Run) {
			lastCall(time.Hour)(r)
			r.Process = &journal.Process{PID: int64(os.Getpid()), StartTime: start}
		}
	}
	connected, left := add(lastCall(time.Hour)), add(lastCall(time.Hour))
	called, silent := add(lastCall(time.Minute)), add(func(*journal.Run) {})
	running, waits := add(lastCall(time.Hour)), add(lastCall(time.Hour))
	goesOn, killed := add(process(self.Start)), add(process(self.Start+1))
	ended := add(func(r *journal.Run) { r.Status = journal.RunStatusFailed })
	armed := add(func(r *journal.Run) { r.Status = journal.RunStatusArmed })
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		for id, run := range map[string]uuid.UUID{"here": connected, "gone": left} {
			_, err := tx.RegisterExecutor(ctx, &journal.Executor{
				ID: id, Kind: journal.ExecutorKindShim, Cwd: "/work", RunID: &run, RunBinding: journal.RunBindingConnection,
			})
			require.NoError(t, err)
		}
		step := newStep(running, "a")
		step.Status = journal.StepStatusRunning
		_, err := tx.InsertStep(ctx, step)
		require.NoError(t, err)
		held, err := tx.InsertStep(ctx, newStep(waits, "a"))
		require.NoError(t, err)
		_, err = tx.InsertGate(ctx, newGate(f.project, &held))
		require.NoError(t, err)
	})

	for _, tt := range []struct {
		name      string
		connected journal.Connected
		inactive  []uuid.UUID
	}{
		{"no server", nil, []uuid.UUID{connected, left, running, killed}},
		{
			"the agents come back", func() ([]string, bool) { return []string{"here"}, false },
			[]uuid.UUID{left, running, killed},
		},
		{
			"all are here", func() ([]string, bool) { return []string{"here"}, true },
			[]uuid.UUID{left, called, silent, killed},
		},
		{"none is here", func() ([]string, bool) { return nil, true }, []uuid.UUID{connected, left, called, silent, killed}},
	} {
		want := map[uuid.UUID]journal.RunStatus{
			ended: journal.RunStatusFailed, armed: journal.RunStatusArmed, waits: journal.RunStatusWaitingGate,
		}
		for _, id := range []uuid.UUID{connected, left, called, silent, running, goesOn, killed} {
			want[id] = journal.RunStatusOpen
		}
		for _, id := range tt.inactive {
			want[id] = journal.RunStatusInactive
		}
		j := journal.New(f.db)
		j.SetConnected(tt.connected)

		assertRunStatuses(t, j, f.project, want, tt.name)
		ids := make([]uuid.UUID, 0, len(want))
		for id := range want {
			ids = append(ids, id)
		}
		statuses, err := j.RunStatuses(ctx, ids)
		require.NoError(t, err)
		assert.Equal(t, want, statuses, tt.name)
	}
	stored, err := f.j.Run(ctx, left)
	require.NoError(t, err)
	assert.Equal(t, journal.RunStatusOpen, stored.Status, "a call can still join the run")
}
