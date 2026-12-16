package journal_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	engineschema "github.com/continua-ai/continua/db/schema/engine"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// fixture is a journal on a new SQLite file with one project.
type fixture struct {
	path    string
	db      *sqlite.Store
	j       *journal.Store
	project uuid.UUID
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "continua.db")
	db := openStore(t, path)
	project, err := db.GetOrCreateProjectByName(context.Background(), "journal")
	require.NoError(t, err)
	return fixture{path: path, db: db, j: journal.New(db), project: project.ID}
}

func openStore(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	db, err := sqlite.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	return db
}

// write runs fn in one journal transaction and fails the test on an error.
func (f fixture) write(t *testing.T, fn func(context.Context, *journal.Tx)) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.j.WithTx(ctx, func(tx *journal.Tx) error {
		fn(ctx, tx)
		return nil
	}))
}

// newRun returns the run that a create of a live gateway run needs, with its trace.
func newRun(ctx context.Context, tx *journal.Tx, project uuid.UUID) (*journal.Run, error) {
	trace, err := tx.Platform.UpsertTrace(ctx, &store.UpsertTraceParams{
		ProjectID: project, TraceID: uuid.NewString(), Status: "running",
	})
	return &journal.Run{
		ProjectID: project, Origin: journal.RunOriginGateway, Name: "agent", Status: journal.RunStatusOpen,
		Mode: journal.RunModeLive, TraceID: trace.ID,
	}, err
}

// createRun creates a run that change adjusts.
func (f fixture) createRun(t *testing.T, change func(*journal.Run)) journal.Run {
	t.Helper()
	var run journal.Run
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		r, err := newRun(ctx, tx, f.project)
		require.NoError(t, err)
		if change != nil {
			change(r)
		}
		created := false
		run, created, err = tx.CreateRun(ctx, r)
		require.NoError(t, err)
		require.True(t, created)
	})
	return run
}

// engineTables returns the names of the engine tables in the file.
func engineTables(t *testing.T, db *sqlite.Store) []string {
	t.Helper()
	rows, err := db.ReadDB().QueryContext(context.Background(),
		`SELECT name FROM sqlite_schema WHERE type = 'table' AND name LIKE 'engine\_%' ESCAPE '\' ORDER BY name`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		names = append(names, name)
	}
	require.NoError(t, rows.Err())
	return names
}

// engineVersion returns the version of the component "engine", and whether the file
// records one.
func engineVersion(t *testing.T, path string) (int, bool) {
	t.Helper()
	versions, err := sqlite.SchemaVersions(context.Background(), path)
	require.NoError(t, err)
	version, ok := versions["engine"]
	return version, ok
}

// A read on a file that no engine write touched finds nothing and creates no engine
// table (#457).
func TestReadsOnAFreshFileCreateNoTable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	id := uuid.New()
	tests := []struct {
		name    string
		read    func() (any, error)
		want    any
		wantErr error
	}{
		{"get a run", func() (any, error) { return f.j.GetRun(ctx, f.project, id) }, journal.RunDetail{}, journal.ErrNotFound},
		{"list runs", func() (any, error) { return f.j.ListRuns(ctx, journal.RunFilter{ProjectID: f.project, Limit: 10}) }, journal.RunList{}, nil},
		{"get a gate", func() (any, error) { return f.j.GetGate(ctx, f.project, id) }, journal.Gate{}, journal.ErrNotFound},
		{"list gates", func() (any, error) { return f.j.ListGates(ctx, journal.GateFilter{ProjectID: f.project, Limit: 10}) }, journal.GateList{}, nil},
		{"count gates", func() (any, error) { return f.j.CountGates(ctx, journal.GateFilter{ProjectID: f.project}) }, 0, nil},
		{"get a payload", func() (any, error) { return f.j.Payload(ctx, "00") }, json.RawMessage(nil), journal.ErrNotFound},
		{"get an executor", func() (any, error) { return f.j.Executor(ctx, "shim-1") }, journal.Executor{}, journal.ErrNotFound},
		{"get the active policy", func() (any, error) { return f.j.ActivePolicy(ctx) }, journal.Policy{}, journal.ErrNotFound},
	}
	for _, tt := range tests {
		got, err := tt.read()
		require.ErrorIs(t, err, tt.wantErr, tt.name)
		assert.Equal(t, tt.want, got, tt.name)
	}

	assert.Empty(t, engineTables(t, f.db))
	_, recorded := engineVersion(t, f.path)
	assert.False(t, recorded)
}

// The first write creates the engine tables and records their version, once, also when
// the first writes race: in one process, and in two processes on the same file. The
// migration has no IF NOT EXISTS, so a second creation would fail a write.
func TestRacingFirstWritesCreateTheTablesOnce(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		stores int
	}{
		{name: "one server", stores: 1},
		{name: "two servers on one file", stores: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t)
			require.Empty(t, engineTables(t, f.db))
			journals := []*journal.Store{f.j}
			for len(journals) < tt.stores {
				journals = append(journals, journal.New(openStore(t, f.path)))
			}

			const writes = 8
			errs := make([]error, writes)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range writes {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					errs[i] = journals[i%len(journals)].WithTx(ctx, func(tx *journal.Tx) error {
						run, err := newRun(ctx, tx, f.project)
						if err != nil {
							return err
						}
						_, _, err = tx.CreateRun(ctx, run)
						return err
					})
				}()
			}
			close(start)
			wg.Wait()
			for _, err := range errs {
				require.NoError(t, err)
			}

			assert.Equal(t, []string{
				"engine_executors", "engine_gates", "engine_payloads", "engine_policy", "engine_runs", "engine_steps",
			}, engineTables(t, f.db))
			migrations, err := fs.Glob(engineschema.Migrations, "*.sql")
			require.NoError(t, err)
			version, recorded := engineVersion(t, f.path)
			assert.True(t, recorded)
			assert.Equal(t, len(migrations), version)
			runs, err := f.j.ListRuns(ctx, journal.RunFilter{ProjectID: f.project, Limit: writes})
			require.NoError(t, err)
			assert.Equal(t, writes, runs.Total)
		})
	}
}

// A journal that has written nothing reads what another process wrote to the file.
func TestReadAfterAnotherProcessCreatedTheTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	reader := journal.New(openStore(t, f.path))
	run := f.createRun(t, nil)

	got, err := reader.GetRun(ctx, f.project, run.ID)
	require.NoError(t, err)
	assert.Equal(t, run, got.Run)
}

// Deleting a project deletes its runs, steps and gates. An executor that was bound to
// one of its runs stays, unbound.
func TestDeletingAProjectDeletesItsJournal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		step, err := tx.InsertStep(ctx, newStep(run.ID, "github/merge:1"))
		require.NoError(t, err)
		_, err = tx.InsertGate(ctx, newGate(f.project, &step))
		require.NoError(t, err)
		_, err = tx.RegisterExecutor(ctx, &journal.Executor{ID: "shim-1", Kind: journal.ExecutorKindShim, Cwd: "/w", RunID: &run.ID})
		require.NoError(t, err)
	})

	require.NoError(t, f.db.DeleteProject(ctx, f.project))
	for _, table := range []string{"engine_runs", "engine_steps", "engine_gates"} {
		var rows int
		require.NoError(t, f.db.ReadDB().QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&rows))
		assert.Zero(t, rows, table)
	}
	executor, err := f.j.Executor(ctx, "shim-1")
	require.NoError(t, err)
	assert.Nil(t, executor.RunID)
}
