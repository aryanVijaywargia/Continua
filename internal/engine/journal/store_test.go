package journal_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	engineschema "github.com/aryanvijaywargia/continua/db/schema/engine"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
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
	require.NoError(t, f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		fn(ctx, tx)
		return nil
	}))
}

// newRun returns an open live gateway run.
func newRun(project uuid.UUID) *journal.Run {
	return &journal.Run{
		ProjectID: project, Origin: journal.RunOriginGateway, Name: "agent", Status: journal.RunStatusOpen,
		Mode: journal.RunModeLive,
	}
}

// newTrace returns the function that creates a run's trace in tx.
func newTrace(ctx context.Context, tx *journal.Tx, project uuid.UUID) func() (uuid.UUID, error) {
	return func() (uuid.UUID, error) {
		trace, err := tx.Platform.UpsertTrace(ctx, &store.UpsertTraceParams{
			ProjectID: project, TraceID: uuid.NewString(), Status: "running",
		})
		return trace.ID, err
	}
}

// putPayload prepares and stores value.
func putPayload(ctx context.Context, t *testing.T, tx *journal.Tx, value string) journal.PayloadRef {
	t.Helper()
	prepared, err := journal.PreparePayload(json.RawMessage(value))
	require.NoError(t, err)
	ref, err := tx.PutPayload(ctx, prepared)
	require.NoError(t, err)
	return ref
}

// count returns the number of rows that query counts.
func (f fixture) count(t *testing.T, query string) int {
	t.Helper()
	var n int
	require.NoError(t, f.db.ReadDB().QueryRowContext(context.Background(), query).Scan(&n))
	return n
}

// setEngineVersion records version as the file's engine schema version.
func (f fixture) setEngineVersion(t *testing.T, version int) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.db.WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO schema_versions (component, version) VALUES ('engine', ?)
			ON CONFLICT (component) DO UPDATE SET version = excluded.version`, version)
		return err
	}))
}

// createRun creates a run that change adjusts.
func (f fixture) createRun(t *testing.T, change func(*journal.Run)) journal.Run {
	t.Helper()
	var run journal.Run
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		r := newRun(f.project)
		if change != nil {
			change(r)
		}
		var created bool
		var err error
		run, created, err = tx.CreateRun(ctx, r, newTrace(ctx, tx, f.project))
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
		{"get a run by key", func() (any, error) { return f.j.RunByKey(ctx, f.project, "agent", "k") }, journal.Run{}, journal.ErrNotFound},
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
		assert.Equal(t, tt.wantErr != nil, errors.Is(err, store.ErrNotFound), tt.name)
		assert.Equal(t, tt.want, got, tt.name)
	}

	assert.Empty(t, engineTables(t, f.db))
	_, recorded := engineVersion(t, f.path)
	assert.False(t, recorded)
}

// The runs of a file from before #753 have hashes of all the arguments, and keep them. A new run does not
// know yet which it has.
func TestOldRunsIgnoreNoArgumentsOfMCPCalls(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	old := f.createRun(t, func(*journal.Run) {})
	for _, statement := range []string{
		`ALTER TABLE engine_unread_answers DROP COLUMN executor_id`,
		`ALTER TABLE engine_unread_answers DROP COLUMN read_at`,
		`ALTER TABLE engine_runs DROP COLUMN mcp_ignore_args`,
		`UPDATE schema_versions SET version = 13 WHERE component = 'engine'`,
	} {
		_, err := f.db.WriteDB().ExecContext(ctx, statement)
		require.NoError(t, err)
	}
	j := journal.New(f.db)
	require.NoError(t, j.Migrate(ctx))
	before, err := j.GetRun(ctx, f.project, old.ID)
	require.NoError(t, err)
	require.NotNil(t, before.MCPIgnoreArgs)
	assert.False(t, *before.MCPIgnoreArgs)
	assert.Nil(t, f.createRun(t, func(*journal.Run) {}).MCPIgnoreArgs)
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
					errs[i] = journals[i%len(journals)].WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
						_, _, err := tx.CreateRun(ctx, newRun(f.project), newTrace(ctx, tx, f.project))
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
				"engine_denied_calls", "engine_executors", "engine_gates", "engine_pass_calls", "engine_payloads", "engine_policy",
				"engine_run_traces", "engine_runs", "engine_steps", "engine_taken_calls", "engine_undo_items",
				"engine_unread_answers", "engine_withdrawn_calls",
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

// A file with older engine tables migrates to the same schema as a new one: no migration
// rebuilds a table and loses the indexes or the trigger of an earlier one (#584, #684).
func TestOlderEngineTablesMigrateToTheSameSchema(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	names, err := fs.Glob(engineschema.Migrations, "*.sql")
	require.NoError(t, err)
	schema := func(t *testing.T, from int) []string {
		t.Helper()
		f := newFixture(t)
		older := fstest.MapFS{}
		for _, name := range names[:from] {
			body, err := fs.ReadFile(engineschema.Migrations, name)
			require.NoError(t, err)
			older[name] = &fstest.MapFile{Data: body}
		}
		require.NoError(t, f.db.MigrateComponent(ctx, "engine", older))
		f.createRun(t, nil) // the first write applies the newer migrations
		version, _ := engineVersion(t, f.path)
		require.Equal(t, len(names), version)
		rows, err := f.db.ReadDB().QueryContext(ctx, "SELECT type, name, coalesce(sql, '') FROM sqlite_schema ORDER BY type, name")
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		var objects []string
		for rows.Next() {
			var kind, name, sql string
			require.NoError(t, rows.Scan(&kind, &name, &sql))
			objects = append(objects, kind+" "+name+": "+sql)
		}
		require.NoError(t, rows.Err())
		return objects
	}
	latest := schema(t, len(names))
	assert.Contains(t, strings.Join(latest, "\n"), "trigger engine_runs_ai_threads_delete")
	for from := len(names) - 2; from < len(names); from++ {
		assert.Equal(t, latest, schema(t, from), "from version %d", from)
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

// The first read of a server only reads: inside an open platform write it does not wait
// for the write connection, whatever version the engine tables have. It does not migrate
// older tables; the next write does.
func TestFirstReadDoesNotWaitForAWriter(t *testing.T) {
	t.Parallel()
	migrations, err := fs.Glob(engineschema.Migrations, "*.sql")
	require.NoError(t, err)
	known := len(migrations)
	tests := []struct {
		name string
		// create creates the engine tables before the read.
		create bool
		// version, when it is set, replaces the recorded version.
		version      *int
		wantErr      error
		wantWriteErr error
	}{
		{name: "no tables", wantErr: journal.ErrNotFound},
		{name: "current tables", create: true},
		{name: "older tables", version: ptr(0), wantErr: journal.ErrSchemaOutdated},
		{name: "newer tables", create: true, version: ptr(known + 1), wantErr: sqlite.ErrSchemaTooNew, wantWriteErr: sqlite.ErrSchemaTooNew},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			run := journal.Run{ID: uuid.New()}
			if tt.create {
				run = f.createRun(t, nil)
			}
			if tt.version != nil {
				f.setEngineVersion(t, *tt.version)
			}

			restarted := journal.New(f.db)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			require.NoError(t, f.db.WithTx(ctx, func(store.Tx) error {
				got, err := restarted.GetRun(ctx, f.project, run.ID)
				require.ErrorIs(t, err, tt.wantErr)
				if tt.wantErr == nil {
					assert.Equal(t, run, got.Run)
				}
				return nil
			}))
			if tt.version != nil {
				version, _ := engineVersion(t, f.path)
				assert.Equal(t, *tt.version, version, "a read must not migrate")
			}

			require.ErrorIs(t, restarted.WithTx(ctx, func(context.Context, *journal.Tx) error { return nil }), tt.wantWriteErr)
			if tt.wantWriteErr == nil {
				version, _ := engineVersion(t, f.path)
				assert.Equal(t, known, version)
			}
		})
	}
}

// A step and its span commit together, and neither stays when the transaction fails.
func TestAStepAndItsSpanCommitTogether(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)
	write := func(key string, result error) error {
		return f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
			step, err := tx.InsertStep(ctx, newStep(run.ID, key))
			require.NoError(t, err)
			require.NoError(t, tx.Platform.UpsertSpan(ctx, &store.UpsertSpanParams{
				ProjectID: f.project, TraceID: run.TraceID, SpanID: step.SpanID, Name: "merge", Type: "tool",
				Status: "running", Level: "default", StartTime: tx.Now(),
			}))
			return result
		})
	}

	failed := errors.New("upstream refused")
	require.ErrorIs(t, write("a", failed), failed)
	assert.Zero(t, f.count(t, "SELECT count(*) FROM engine_steps"))
	assert.Zero(t, f.count(t, "SELECT count(*) FROM spans"))

	require.NoError(t, write("a", nil))
	assert.Equal(t, 1, f.count(t, "SELECT count(*) FROM engine_steps"))
	assert.Equal(t, 1, f.count(t, "SELECT count(*) FROM spans"))
}

// The queries on the open steps search the status index, on a new file and with the
// planner statistics of a file whose steps are almost all completed. The start sweep
// looks for the running steps of executors that are gone, and an executor polls for the
// compensations of its servers.
func TestOpenStepQueriesSearchTheStatusIndex(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)
	const search = "SEARCH engine_steps USING INDEX idx_engine_steps_status "
	tests := []struct {
		name, query, plan string
		args              []any
	}{
		{
			name:  "executors with running steps",
			query: "SELECT DISTINCT executor_id FROM engine_steps WHERE status = 'running' AND executor_id IS NOT NULL",
			plan:  "SEARCH engine_steps USING COVERING INDEX idx_engine_steps_status (status=? AND executor_id>?)",
		},
		{
			name: "executors with running write steps",
			query: "SELECT DISTINCT CAST(executor_id AS TEXT) AS executor_id FROM engine_steps " +
				"WHERE status = 'running' AND effect = 'write' AND executor_id IS NOT NULL",
			plan: search + "(status=? AND executor_id>?)",
		},
		{
			name:  "running write steps of a gone executor",
			query: "SELECT * FROM engine_steps WHERE status = 'running' AND effect = 'write' AND executor_id IS ?",
			plan:  search + "(status=? AND executor_id=?)",
			args:  []any{"shim-1"},
		},
		{
			name:  "running steps of an executor",
			query: "SELECT * FROM engine_steps WHERE status = ? AND executor_id = ?",
			plan:  search + "(status=? AND executor_id=?)",
			args:  []any{"running", "shim-1"},
		},
		{
			name:  "undo poll",
			query: "SELECT * FROM engine_steps WHERE kind = 'undo' AND status = ? AND server IN (?, ?)",
			plan:  search + "(status=?)",
			args:  []any{"pending", "github", "stripe"},
		},
	}
	check := func(file string) {
		for _, tt := range tests {
			var id, parent, notUsed int
			var plan string
			require.NoError(t, f.db.ReadDB().QueryRowContext(ctx, "EXPLAIN QUERY PLAN "+tt.query, tt.args...).
				Scan(&id, &parent, &notUsed, &plan))
			assert.Equal(t, tt.plan, plan, "%s, %s", tt.name, file)
		}
	}
	check("new file")

	require.NoError(t, f.db.WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
		_, err := tx.ExecContext(ctx, `
			WITH RECURSIVE n (seq) AS (SELECT 1 UNION ALL SELECT seq + 1 FROM n WHERE seq < 2000)
			INSERT INTO engine_steps (run_id, seq, step_key, kind, effect, status, executor_id, span_id)
			SELECT ?, seq, seq, 'mcp', 'write', iif(seq = 2000, 'running', 'completed'), 'shim-1', seq FROM n`, run.ID.String())
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "ANALYZE")
		return err
	}))
	check("with statistics")
}

// Each begin looks for the steps that it resumes or that hold it up. An agent can make one
// call thousands of times in a run, so these queries do not read every step with its key.
func TestBeginQueriesSearchAnIndex(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)
	require.NoError(t, f.db.WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
		_, err := tx.ExecContext(ctx, `
			WITH RECURSIVE n (seq) AS (SELECT 1 UNION ALL SELECT seq + 1 FROM n WHERE seq < 2000)
			INSERT INTO engine_steps (run_id, seq, step_key, pass_id, occurrence, kind, effect, status, executor_id, span_id)
			SELECT ?, seq, 'poll#' || seq, 'pass', seq, 'mcp', 'write', 'completed', 'shim', seq FROM n`, run.ID.String())
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "ANALYZE")
		return err
	}))
	// The statistics are of a file with one run and no executor. A file keeps them while it grows.
	var source strings.Builder
	for _, name := range []string{"steps", "executors", "runs", "gates"} {
		queries, err := os.ReadFile("../../../db/platform/queries/engine/" + name + ".sql")
		require.NoError(t, err)
		source.Write(queries)
	}
	const (
		steps    = "SEARCH engine_steps USING INDEX "
		bySeq    = steps + "sqlite_autoindex_engine_steps_1 (run_id=? AND seq=?)"
		keyRange = "step_key>? AND step_key<?)"

		passCalls = "SEARCH engine_pass_calls USING PRIMARY KEY (run_id=? AND pass_id=? AND called=? AND began=?"
	)
	for _, tt := range []struct {
		query string
		want  []string
	}{
		{"ListStepsByOccurrence :many", []string{steps + "idx_engine_steps_occurrence (run_id=? AND occurrence=? AND " + keyRange}},
		{"ListOpenWrites :many", []string{steps + "idx_engine_steps_open (run_id=? AND " + keyRange}},
		{"ListStepsDenied :many", []string{bySeq, "idx_engine_denied_calls_pass (pass_id=? AND run_id=?)"}},
		{"ListStepsOwed :many", []string{bySeq, "idx_engine_denied_calls_pass (pass_id=? AND run_id=?)"}},
		{"ListUnsettledCalls :many", []string{
			// Few steps of all runs are in doubt.
			steps + "idx_engine_steps_status (status=?)", "idx_engine_denied_calls_pass (pass_id=?)", bySeq,
		}},
		{"NextPassWithOutcomes :one", []string{steps + "idx_engine_steps_outcome (run_id=? AND pass_id>?)"}},
		{"GetOldestOutcome :one", []string{
			steps + "idx_engine_steps_outcome (run_id=? AND pass_id=? AND args_hash=? AND tool=? AND step_name=?)",
		}},
		{"ListLastOutcomes :many", []string{
			"SEARCH last USING INDEX idx_engine_steps_outcome (run_id=? AND pass_id=? AND args_hash=? AND tool=? AND step_name=?)",
		}},
		{"GetPassCall :one", []string{"SEARCH engine_pass_calls USING COVERING INDEX idx_engine_pass_calls_pass (pass_id=? AND called=? AND args_hash=? AND run_id=? AND began=?)"}},
		{"ListOtherRunsOfCall :many", []string{"idx_engine_pass_calls_pass (pass_id=? AND called=? AND args_hash=?)"}},
		{"ListOtherKeyingsOfPass :many", []string{"idx_engine_pass_calls_pass (pass_id=? AND called=?)", "sqlite_autoindex_engine_runs_1 (id=?)"}},
		{"ListKeyingsOfGates :many", []string{"idx_engine_gates_adopt (server=? AND tool=?)", "sqlite_autoindex_engine_runs_1 (id=?)"}},
		// Few recorded results are on their way to an agent, and a project can have many runs.
		{"ListUnreadStepsOfOtherRuns :many", []string{
			"SCAN engine_unread_answers\n" + steps + "sqlite_autoindex_engine_steps_3 (run_id=? AND client_call_id=?)",
		}},
		// Each write asks for these two, so they do not read the steps of a long run.
		{"ListUnreadSteps :many", []string{
			"SEARCH engine_unread_answers USING PRIMARY KEY (run_id=?)\n" + steps + "sqlite_autoindex_engine_steps_3 (run_id=? AND client_call_id=?)",
		}},
		{"ListReadSteps :many", []string{
			"SEARCH engine_unread_answers USING PRIMARY KEY (run_id=?)\n" + steps + "sqlite_autoindex_engine_steps_3 (run_id=? AND client_call_id=?)",
		}},
		{"CountReplayedWrites :one", []string{steps + "idx_engine_steps_match (run_id=? AND"}},
		{"GetPassCallWithAnyArgs :one", []string{passCalls + ")"}},
		{"ListStepsOfCall :many", []string{steps + "idx_engine_steps_call (client_call_id=? AND executor_id=?)"}},
		// A project can have many runs, and each call without a run id looks for its own.
		{"GetPassExecutor :one", []string{
			"SEARCH engine_executors USING INDEX idx_engine_executors_pass (pass_id=?)",
			"SEARCH engine_runs USING INDEX sqlite_autoindex_engine_runs_1 (id=?)",
		}},
		// Each read of a run looks for the runs that have an agent.
		{"ListRunsWithARunningStep :many", []string{steps + "idx_engine_steps_status (status=?)"}},
		{"GetRunByTakenTrace :one", []string{
			"SEARCH engine_run_traces USING INDEX sqlite_autoindex_engine_run_traces_1 (project_id=? AND external_trace_id=?)",
			"SEARCH engine_runs USING INDEX sqlite_autoindex_engine_runs_1 (id=?)",
		}},
	} {
		t.Run(tt.query, func(t *testing.T) {
			_, query, found := strings.Cut(source.String(), "-- name: "+tt.query+"\n")
			require.True(t, found)
			query, _, _ = strings.Cut(query, ";\n")
			query = strings.ReplaceAll(query, "sqlc.embed(engine_steps)", "engine_steps.*")
			arg := regexp.MustCompile(`sqlc\.n?arg\(\w+\)`)
			args := make([]any, len(arg.FindAllString(query, -1)))
			rows, err := f.db.ReadDB().QueryContext(ctx, "EXPLAIN QUERY PLAN "+arg.ReplaceAllString(query, "?"), args...)
			require.NoError(t, err)
			defer rows.Close()
			var plan []string
			for rows.Next() {
				var id, parent, notUsed int
				var detail string
				require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
				plan = append(plan, detail)
			}
			require.NoError(t, rows.Err())
			for _, want := range tt.want {
				assert.Contains(t, strings.Join(plan, "\n"), want)
			}
			assert.NotContains(t, strings.ReplaceAll(strings.Join(plan, "\n"), "SCAN engine_unread_answers", ""), "SCAN")
			if strings.HasPrefix(tt.query, "GetOldestOutcome") || strings.HasPrefix(tt.query, "ListLastOutcomes") {
				assert.NotContains(t, strings.Join(plan, "\n"), "TEMP B-TREE", "the index has the order")
			}
		})
	}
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
		_, err = tx.RegisterExecutor(ctx, &journal.Executor{ID: "shim-1", Kind: journal.ExecutorKindShim, Cwd: "/w", RunID: &run.ID, RunBinding: journal.RunBindingFixed})
		require.NoError(t, err)
	})

	require.NoError(t, f.db.DeleteProject(ctx, f.project))
	for _, table := range []string{"engine_runs", "engine_steps", "engine_gates"} {
		assert.Zero(t, f.count(t, "SELECT count(*) FROM "+table), table)
	}
	executor, err := f.j.Executor(ctx, "shim-1")
	require.NoError(t, err)
	assert.Nil(t, executor.RunID)
	assert.Empty(t, executor.RunBinding)
}
