package journal_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// Registering an executor again updates every field and keeps the time of the first
// registration. Without a run it keeps its binding, and without a pass its pass.
func TestRegisterExecutor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)

	first := &journal.Executor{ID: "shim-1", Kind: journal.ExecutorKindShim, Cwd: "/work", PIDChain: []journal.Process{}}
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		got, err := tx.RegisterExecutor(ctx, first)
		require.NoError(t, err)
		first.RegisteredAt, first.UpdatedAt = tx.Now(), tx.Now()
		assert.Equal(t, *first, got)
	})

	want := &journal.Executor{
		ID: "shim-1", Kind: journal.ExecutorKindShim, Server: ptr("github"),
		UpstreamArgv: []string{"npx", "-y", "server-github"}, UpstreamURL: ptr("https://mcp.example/github"),
		UpstreamSHA256: ptr(strings.Repeat("ab", 32)), Cwd: "/other",
		PIDChain:     []journal.Process{{PID: 41, StartTime: 1_700_000_000_000}, {PID: 1, StartTime: 1_600_000_000_000}},
		ClientInfo:   &journal.ClientInfo{Name: "claude-code", Version: "2.1"},
		CaptureGroup: ptr("pid:41"), RunID: &run.ID, RunBinding: journal.RunBindingFixed, PassID: ptr("pass-1"),
		RegisteredAt: first.RegisteredAt,
	}
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		got, err := tx.RegisterExecutor(ctx, want)
		require.NoError(t, err)
		want.UpdatedAt = tx.Now()
		assert.Equal(t, *want, got)
	})
	// The shim registers again after a reconnect and does not know its run: it stays
	// bound to the run that the server chose.
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		again := *want
		again.RunID, again.RunBinding, again.PassID = nil, "", nil
		got, err := tx.RegisterExecutor(ctx, &again)
		require.NoError(t, err)
		want.UpdatedAt = tx.Now()
		assert.Equal(t, *want, got)
	})
	got, err := f.j.Executor(ctx, "shim-1")
	require.NoError(t, err)
	assert.Equal(t, *want, got)
	_, err = f.j.Executor(ctx, "shim-2")
	assert.ErrorIs(t, err, journal.ErrNotFound)
}

// A new executor of a pass finds the newest executor of the pass with the run of a trace
// context or of a connection in its project. A fixed run is the executor's own, and is not
// passed on.
func TestPassExecutor(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		f := newFixture(t)
		first, second := f.createRun(t, nil), f.createRun(t, nil)
		project, err := f.db.GetOrCreateProjectByName(ctx, "other")
		require.NoError(t, err)
		other := f.createRun(t, func(r *journal.Run) { r.ProjectID = project.ID })
		register := func(id, pass string, run *journal.Run, binding journal.RunBinding) {
			time.Sleep(time.Second)
			e := &journal.Executor{ID: id, Kind: journal.ExecutorKindShim, Cwd: "/work", PassID: &pass}
			if run != nil {
				e.RunID, e.RunBinding = &run.ID, binding
			}
			f.write(t, func(ctx context.Context, tx *journal.Tx) {
				_, err := tx.RegisterExecutor(ctx, e)
				require.NoError(t, err)
			})
		}
		newest := func(pass string) (string, error) {
			var id string
			err := f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
				e, err := tx.PassExecutor(ctx, f.project, pass)
				id = e.ID
				return err
			})
			return id, err
		}
		register("context", "pass-1", &first, journal.RunBindingContext)
		got, err := newest("pass-1")
		require.NoError(t, err)
		assert.Equal(t, "context", got)

		register("connection", "pass-1", &second, journal.RunBindingConnection)
		register("fixed", "pass-1", &first, journal.RunBindingFixed)
		register("no run", "pass-1", nil, "")
		register("other pass", "pass-2", &first, journal.RunBindingConnection)
		register("other project", "pass-1", &other, journal.RunBindingConnection)
		got, err = newest("pass-1")
		require.NoError(t, err)
		assert.Equal(t, "connection", got)

		_, err = newest("pass-3")
		assert.ErrorIs(t, err, journal.ErrNotFound)
	})
}

// Each policy document is a new version, and the highest one is active. A document that
// is not JSON is refused.
func TestPolicyVersions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		_, err := tx.ActivePolicy(ctx)
		assert.ErrorIs(t, err, journal.ErrNotFound)
		_, err = tx.PutPolicy(ctx, json.RawMessage(`{"version":1}`))
		require.NoError(t, err)
	})
	var want journal.Policy
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		got, err := tx.PutPolicy(ctx, json.RawMessage(`{"version":1,"defaults":{"verdict":"deny"}}`))
		require.NoError(t, err)
		want = journal.Policy{Version: 2, Doc: json.RawMessage(`{"version":1,"defaults":{"verdict":"deny"}}`), CreatedAt: tx.Now()}
		assert.Equal(t, want, got)
	})
	assert.Error(t, f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(`{"version":`))
		return err
	}))
	got, err := f.j.ActivePolicy(ctx)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}
