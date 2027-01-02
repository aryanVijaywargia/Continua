package supervisor_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	engineschema "github.com/aryanvijaywargia/continua/db/schema/engine"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// The tests that wait for the start grace run in a synctest bubble: its clock moves only
// when every goroutine waits, so time.Sleep there takes no time and cannot be too short.
const grace = 3 * time.Second

// fixture is an SQLite file with one run, as the last owner of its engine left it. The
// executors shim-a and shim-b are registered, and each has a running write and a running
// read step.
type fixture struct {
	db      *sqlite.Store
	path    string
	project uuid.UUID
	run     uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	f := &fixture{db: openStore(t, path), path: path}
	project, err := f.db.GetOrCreateProjectByName(ctx, "engine")
	require.NoError(t, err)
	f.project = project.ID
	f.write(t, func(tx *journal.Tx) {
		run, _, err := tx.CreateRun(ctx, &journal.Run{
			ProjectID: f.project, Origin: journal.RunOriginGateway, Name: "agent",
			Status: journal.RunStatusOpen, Mode: journal.RunModeLive,
		}, func() (uuid.UUID, error) {
			trace, err := tx.Platform.UpsertTrace(ctx, &store.UpsertTraceParams{
				ProjectID: f.project, TraceID: "engine", Status: "running",
			})
			return trace.ID, err
		})
		require.NoError(t, err)
		f.run = run.ID
		for _, id := range []string{"shim-a", "shim-b"} {
			_, err := tx.RegisterExecutor(ctx, &journal.Executor{ID: id, Kind: journal.ExecutorKindShim, Cwd: "/work"})
			require.NoError(t, err)
		}
	})
	f.begin(t, "a write", ptr("shim-a"), journal.StepEffectWrite)
	f.begin(t, "a read", ptr("shim-a"), journal.StepEffectRead)
	f.begin(t, "b write", ptr("shim-b"), journal.StepEffectWrite)
	f.begin(t, "b read", ptr("shim-b"), journal.StepEffectRead)
	return f
}

func openStore(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	db, err := sqlite.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	return db
}

// supervise returns a supervisor on db that closes before db does.
func supervise(t *testing.T, db *sqlite.Store) *supervisor.Supervisor {
	t.Helper()
	s := supervisor.New(db, grace)
	t.Cleanup(s.Close)
	return s
}

// write runs fn in one journal transaction, as an owner of the engine does.
func (f *fixture) write(t *testing.T, fn func(*journal.Tx)) {
	t.Helper()
	require.NoError(t, journal.New(f.db).WithTx(context.Background(), func(_ context.Context, tx *journal.Tx) error {
		fn(tx)
		return nil
	}))
}

// begin adds a running step that executorID runs, or the server itself when it is nil.
func (f *fixture) begin(t *testing.T, key string, executorID *string, effect journal.StepEffect) {
	t.Helper()
	f.write(t, func(tx *journal.Tx) {
		_, err := tx.InsertStep(context.Background(), &journal.Step{
			RunID: f.run, StepKey: key, Kind: journal.StepKindMCP, Effect: effect, Status: journal.StepStatusRunning,
			ExecutorID: executorID, UndoState: journal.UndoStateNone, SpanID: key,
		})
		require.NoError(t, err)
	})
}

// inDoubt returns the keys of the in_doubt steps, and checks that every other step runs.
func (f *fixture) inDoubt(t *testing.T) []string {
	t.Helper()
	run, err := journal.New(f.db).GetRun(context.Background(), f.project, f.run)
	require.NoError(t, err)
	keys := []string{}
	for i := range run.Steps {
		step := &run.Steps[i]
		if step.Status == journal.StepStatusInDoubt {
			keys = append(keys, step.StepKey)
			continue
		}
		assert.Equal(t, journal.StepStatusRunning, step.Status, step.StepKey)
	}
	return keys
}

// exec runs a statement of the test on the file.
func (f *fixture) exec(t *testing.T, query string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.db.WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
		_, err := tx.ExecContext(ctx, query)
		return err
	}))
}

func attach(t *testing.T, s *supervisor.Supervisor, executorID string) (detach func()) {
	t.Helper()
	detach, err := s.Attach(context.Background(), executorID)
	require.NoError(t, err)
	return detach
}

func ptr[T any](v T) *T { return &v }

// When the start grace ends, the write steps of the executors that did not attach again
// become in_doubt, and no step before that. A step that the last server ran itself has no
// executor to wait for.
func TestStartGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.begin(t, "server write", nil, journal.StepEffectWrite)
		s := supervise(t, f.db)
		// A server that has run for a while without an engine request.
		time.Sleep(time.Hour)
		assert.Empty(t, f.inDoubt(t))

		attach(t, s, "shim-a")
		started := time.Now()
		assert.Equal(t, []string{"server write"}, f.inDoubt(t))
		assert.Equal(t, supervisor.LivenessLive, s.Liveness("shim-a"))
		assert.Equal(t, supervisor.LivenessUnknown, s.Liveness("shim-b"))

		time.Sleep(grace - time.Nanosecond)
		synctest.Wait()
		assert.Equal(t, []string{"server write"}, f.inDoubt(t))
		assert.Equal(t, supervisor.LivenessUnknown, s.Liveness("shim-b"))

		liveness, err := s.AwaitLiveness(context.Background(), "shim-b")
		require.NoError(t, err)
		assert.Equal(t, supervisor.LivenessGone, liveness)
		assert.Equal(t, grace, time.Since(started))
		// Gone means that the steps are marked already.
		assert.Equal(t, []string{"b write", "server write"}, f.inDoubt(t))
		assert.Equal(t, supervisor.LivenessLive, s.Liveness("shim-a"))
	})
}

// A run is inactive while none of its agents is attached (#910). Until the end of the start grace the
// agents of the last server can come back, so only a run that was silent for long is.
func TestARunIsInactiveWithoutItsAgent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		f := newFixture(t)
		f.exec(t, "DELETE FROM engine_steps")
		f.write(t, func(tx *journal.Tx) {
			_, err := tx.RegisterExecutor(ctx, &journal.Executor{
				ID: "shim-a", Kind: journal.ExecutorKindShim, Cwd: "/work", RunID: &f.run, RunBinding: journal.RunBindingConnection,
			})
			require.NoError(t, err)
		})
		s := supervise(t, f.db)
		status := func() journal.RunStatus {
			reads, err := s.Journal(ctx)
			require.NoError(t, err)
			run, err := reads.GetRun(ctx, f.project, f.run)
			require.NoError(t, err)
			return run.Status
		}
		assert.Equal(t, journal.RunStatusOpen, status(), "no agent of this server is known yet")
		attach(t, s, "shim-b")
		assert.Equal(t, journal.RunStatusOpen, status(), "shim-a can still come back")
		time.Sleep(grace)
		synctest.Wait()
		assert.Equal(t, journal.RunStatusInactive, status())
		detach := attach(t, s, "shim-a")
		time.Sleep(time.Hour)
		assert.Equal(t, journal.RunStatusOpen, status(), "an agent that thinks for an hour")
		detach()
		assert.Equal(t, journal.RunStatusInactive, status())
	})
}

// After the start grace, the end of an executor's last attachment marks its write steps
// before detach returns.
func TestDropAfterTheGraceMarksAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		s := supervise(t, f.db)
		first, second := attach(t, s, "shim-a"), attach(t, s, "shim-a")
		attach(t, s, "shim-b")
		time.Sleep(grace)
		synctest.Wait()
		dropped := time.Now()

		first()
		first()
		assert.Equal(t, supervisor.LivenessLive, s.Liveness("shim-a"), "a second detach of one attachment counts once")
		assert.Empty(t, f.inDoubt(t))
		second()
		assert.Equal(t, []string{"a write"}, f.inDoubt(t))
		assert.Equal(t, supervisor.LivenessGone, s.Liveness("shim-a"))
		assert.Equal(t, supervisor.LivenessLive, s.Liveness("shim-b"))
		assert.Zero(t, time.Since(dropped))

		attach(t, s, "shim-a")
		assert.Equal(t, supervisor.LivenessLive, s.Liveness("shim-a"))
	})
}

// A drop during the start grace marks nothing then: an executor that attaches again
// before the grace ends keeps its steps, and one that does not loses them at its end.
func TestDropDuringTheGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		s := supervise(t, f.db)
		for _, id := range []string{"shim-a", "shim-b"} {
			attach(t, s, id)()
			assert.Equal(t, supervisor.LivenessUnknown, s.Liveness(id))
		}
		assert.Empty(t, f.inDoubt(t))
		attach(t, s, "shim-a")

		time.Sleep(grace)
		synctest.Wait()
		assert.Equal(t, []string{"b write"}, f.inDoubt(t))
		assert.Equal(t, supervisor.LivenessLive, s.Liveness("shim-a"))
		assert.Equal(t, supervisor.LivenessGone, s.Liveness("shim-b"))
	})
}

// A wait on an executor's liveness ends as soon as the executor attaches, or the caller
// or the server gives up.
func TestAwaitLiveness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		s := supervise(t, f.db)
		type answer struct {
			liveness supervisor.Liveness
			err      error
		}
		await := func(ctx context.Context, executorID string) <-chan answer {
			got := make(chan answer, 1)
			go func() {
				liveness, err := s.AwaitLiveness(ctx, executorID)
				got <- answer{liveness, err}
			}()
			synctest.Wait()
			return got
		}
		started := time.Now()
		cancelled, cancel := context.WithCancel(context.Background())
		attaches, leaves, stays := await(context.Background(), "shim-a"), await(cancelled, "shim-b"), await(context.Background(), "shim-b")
		assert.Empty(t, attaches)

		attach(t, s, "shim-a")
		assert.Equal(t, answer{supervisor.LivenessLive, nil}, <-attaches)
		cancel()
		assert.Equal(t, answer{supervisor.LivenessUnknown, context.Canceled}, <-leaves)
		s.Stop()
		assert.Equal(t, answer{supervisor.LivenessUnknown, supervisor.ErrStopping}, <-stays)
		assert.Zero(t, time.Since(started))
	})
}

// A server that stops ends the attachments itself, so their end says nothing about the
// executors: their steps stay running for the next owner.
func TestStopMarksNothing(t *testing.T) {
	for name, wait := range map[string]time.Duration{"during the grace": 0, "after the grace": grace} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t)
				s := supervise(t, f.db)
				detachA, detachB := attach(t, s, "shim-a"), attach(t, s, "shim-b")
				time.Sleep(wait)
				synctest.Wait()

				s.Stop()
				<-s.Stopping()
				detachA()
				detachB()
				s.Close()
				time.Sleep(time.Hour)
				assert.Empty(t, f.inDoubt(t))
				assert.ErrorIs(t, s.Start(context.Background()), supervisor.ErrStopping)
			})
		})
	}
}

// While the database refuses the marking, the executor's liveness is unknown, so no caller
// takes a running step of a gone executor for a live one. The supervisor tries again. An
// executor that attached again in the meantime keeps its steps.
func TestMarkingTriesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		s := supervise(t, f.db)
		detachA, detachB := attach(t, s, "shim-a"), attach(t, s, "shim-b")
		time.Sleep(grace)
		synctest.Wait()
		f.exec(t, "CREATE TRIGGER refuse BEFORE UPDATE ON engine_steps BEGIN SELECT RAISE(ABORT, 'refused'); END")

		go detachA()
		go detachB()
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Equal(t, supervisor.LivenessUnknown, s.Liveness("shim-a"))
		assert.Empty(t, f.inDoubt(t))

		attach(t, s, "shim-b")
		f.exec(t, "DROP TRIGGER refuse")
		liveness, err := s.AwaitLiveness(context.Background(), "shim-a")
		require.NoError(t, err)
		assert.Equal(t, supervisor.LivenessGone, liveness)
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Equal(t, []string{"a write"}, f.inDoubt(t))
		assert.Equal(t, supervisor.LivenessLive, s.Liveness("shim-b"))
	})
}

// While the database refuses the marking at the end of the start grace, an executor that
// did not attach is unknown and not gone: its steps still look as if they run.
func TestGraceEndMarkingTriesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		s := supervise(t, f.db)
		f.exec(t, "CREATE TRIGGER refuse BEFORE UPDATE ON engine_steps BEGIN SELECT RAISE(ABORT, 'refused'); END")
		require.NoError(t, s.Start(context.Background()))
		time.Sleep(grace + time.Minute)
		synctest.Wait()
		assert.Equal(t, supervisor.LivenessUnknown, s.Liveness("shim-a"))
		assert.Empty(t, f.inDoubt(t))

		f.exec(t, "DROP TRIGGER refuse")
		liveness, err := s.AwaitLiveness(context.Background(), "shim-a")
		require.NoError(t, err)
		assert.Equal(t, supervisor.LivenessGone, liveness)
		assert.Equal(t, []string{"a write", "b write"}, f.inDoubt(t))
	})
}

// One supervisor at a time owns the engine of a file. Another one cannot write or attach,
// and marks nothing, but it reads. It takes over when the owner closes.
func TestOneOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		f := newFixture(t)
		owner, other := supervise(t, f.db), supervise(t, openStore(t, f.path))
		attach(t, owner, "shim-a")
		attach(t, owner, "shim-b")
		time.Sleep(grace)
		synctest.Wait()

		assert.ErrorIs(t, other.Start(ctx), supervisor.ErrOwnedElsewhere)
		assert.ErrorIs(t, other.WithTx(ctx, func(context.Context, *journal.Tx) error {
			t.Error("a process that does not own the engine must not write")
			return nil
		}), supervisor.ErrOwnedElsewhere)
		_, err := other.Attach(ctx, "shim-a")
		assert.ErrorIs(t, err, supervisor.ErrOwnedElsewhere)
		_, err = other.AwaitLiveness(ctx, "shim-a")
		assert.ErrorIs(t, err, supervisor.ErrOwnedElsewhere)
		reads, err := other.Journal(ctx)
		require.NoError(t, err)
		executor, err := reads.Executor(ctx, "shim-a")
		require.NoError(t, err)
		assert.Equal(t, "shim-a", executor.ID)
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Empty(t, f.inDoubt(t))

		owner.Close()
		// The new owner gives the executors its own grace.
		attach(t, other, "shim-a")
		assert.Empty(t, f.inDoubt(t))
		time.Sleep(grace)
		synctest.Wait()
		assert.Equal(t, []string{"b write"}, f.inDoubt(t))
	})
}

// An attachment needs a registered executor. An engine that could not start gives the
// owner lock back.
func TestAttachAndStartErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	s := supervise(t, f.db)
	_, err := s.Attach(ctx, "shim-c")
	require.ErrorIs(t, err, journal.ErrNotFound)
	assert.Equal(t, supervisor.LivenessUnknown, s.Liveness("shim-c"))
	s.Close()

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	failed := supervise(t, f.db)
	require.ErrorIs(t, failed.Start(cancelled), context.Canceled)
	require.NoError(t, supervise(t, openStore(t, f.path)).Start(ctx))
}

// setEngineVersion records version as the version of the file's engine tables. Version 0
// stands for an older continua.
func setEngineVersion(t *testing.T, f *fixture, version int) {
	t.Helper()
	f.exec(t, `INSERT INTO schema_versions (component, version) VALUES ('engine', `+strconv.Itoa(version)+`)
		ON CONFLICT (component) DO UPDATE SET version = excluded.version`)
}

// knownVersion returns the version of the engine tables of this continua.
func knownVersion(t *testing.T) int {
	t.Helper()
	migrations, err := fs.Glob(engineschema.Migrations, "*.sql")
	require.NoError(t, err)
	return len(migrations)
}

func engineVersion(t *testing.T, path string) (version int, recorded bool) {
	t.Helper()
	versions, err := sqlite.SchemaVersions(context.Background(), path)
	require.NoError(t, err)
	version, recorded = versions["engine"]
	return version, recorded
}

// The first read after an upgrade migrates the engine tables of the older continua. It
// does not start the engine: another process can own it afterwards.
func TestReadMigratesOlderTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	f := &fixture{db: openStore(t, path), path: path}
	setEngineVersion(t, f, 0)

	s := supervise(t, f.db)
	reads, err := s.Journal(ctx)
	require.NoError(t, err)
	_, err = reads.Executor(ctx, "shim-a")
	require.ErrorIs(t, err, journal.ErrNotFound)
	version, _ := engineVersion(t, path)
	assert.Equal(t, knownVersion(t), version)
	require.NoError(t, supervise(t, openStore(t, path)).Start(ctx))
}

// A process that does not own the engine never migrates its tables, and the error says
// both things. Newer tables fail in every process.
func TestReadInAnotherProcessDoesNotMigrate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	require.NoError(t, supervise(t, f.db).Start(ctx))
	setEngineVersion(t, f, 0)

	_, err := supervise(t, openStore(t, f.path)).Journal(ctx)
	require.ErrorIs(t, err, journal.ErrSchemaOutdated)
	require.ErrorIs(t, err, supervisor.ErrOwnedElsewhere)
	version, _ := engineVersion(t, f.path)
	assert.Zero(t, version)

	setEngineVersion(t, f, 99)
	_, err = supervise(t, openStore(t, f.path)).Journal(ctx)
	require.ErrorIs(t, err, journal.ErrSchemaTooNew)
}

// A server that has used the engine tables does not trust what it knew when it takes the
// engine over: a newer continua can have migrated them in the meantime. It then refuses
// to write and to read, and does not keep the owner lock.
func TestTakeoverRefusesNewerTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	older := supervise(t, f.db)
	reads, err := older.Journal(ctx)
	require.NoError(t, err)
	_, err = reads.Executor(ctx, "shim-a")
	require.NoError(t, err)
	setEngineVersion(t, f, 99)

	require.ErrorIs(t, older.Start(ctx), journal.ErrSchemaTooNew)
	_, err = older.Journal(ctx)
	require.ErrorIs(t, err, journal.ErrSchemaTooNew)
	setEngineVersion(t, f, knownVersion(t))
	require.NoError(t, supervise(t, openStore(t, f.path)).Start(ctx))
}

// Reads and a start in three processes meet on the tables of an older continua. The moment
// in which one of them migrates is no reason for another to fail: none answers that the
// tables are outdated or that another process owns the engine.
func TestMigrationsTakeTurns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	f := &fixture{db: openStore(t, path), path: path}
	setEngineVersion(t, f, 0)

	read := func(s *supervisor.Supervisor) error {
		_, err := s.Journal(ctx)
		return err
	}
	start := func(s *supervisor.Supervisor) error { return s.Start(ctx) }
	calls := map[*supervisor.Supervisor]func(*supervisor.Supervisor) error{
		supervise(t, openStore(t, path)): read,
		supervise(t, openStore(t, path)): read,
		supervise(t, openStore(t, path)): start,
	}

	// A writer holds up the first migration until one of the calls has the owner lock.
	results := make(chan error, len(calls))
	require.NoError(t, f.db.WithEngineTx(ctx, func(*sql.Tx, store.Tx) error {
		for s, call := range calls {
			go func() { results <- call(s) }()
		}
		awaitOwnerLock(t, path)
		return nil
	}))
	for range calls {
		assert.NoError(t, <-results)
	}
	version, _ := engineVersion(t, path)
	assert.Equal(t, knownVersion(t), version)
}

// awaitOwnerLock waits until a process took the owner lock of the file at path, the
// first time: a start that has it waits next for the file's writer.
func awaitOwnerLock(t *testing.T, path string) {
	t.Helper()
	// The name of the lock must not change: versions of continua share it.
	assert.Eventually(t, func() bool {
		_, err := os.Stat(path + ".lock-62026121601")
		return err == nil
	}, 10*time.Second, time.Millisecond)
}

// A request that waits while another one starts the engine ends with its own context.
func TestStartEndsWithItsRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	s := supervise(t, f.db)
	cancelled, cancel := context.WithCancel(ctx)
	started := make(chan error, 1)
	require.NoError(t, openStore(t, f.path).WithEngineTx(ctx, func(*sql.Tx, store.Tx) error {
		go func() { started <- s.Start(ctx) }()
		awaitOwnerLock(t, f.path)
		cancel()
		assert.ErrorIs(t, s.Start(cancelled), context.Canceled)
		return nil
	}))
	require.NoError(t, <-started)
}

// A read on a file without engine tables leaves it without them.
func TestReadCreatesNoTable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	reads, err := supervise(t, openStore(t, path)).Journal(ctx)
	require.NoError(t, err)
	_, err = reads.Executor(ctx, "shim-a")
	require.ErrorIs(t, err, journal.ErrNotFound)
	_, recorded := engineVersion(t, path)
	assert.False(t, recorded)
}

// Stop ends a start, and a migration before a read, that waits for another process: the
// server must not wait for them to stop (#688).
func TestStopEndsTheWaitOfAStart(t *testing.T) {
	t.Parallel()
	calls := map[string]func(context.Context, *supervisor.Supervisor) error{
		"start": func(ctx context.Context, s *supervisor.Supervisor) error { return s.Start(ctx) },
		"migration before a read": func(ctx context.Context, s *supervisor.Supervisor) error {
			_, err := s.Journal(ctx)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "continua.db")
			f := &fixture{db: openStore(t, path), path: path}
			setEngineVersion(t, f, 0)
			s := supervise(t, f.db)

			ended := make(chan error, 1)
			// Another process writes, so the migration of the engine tables waits.
			require.NoError(t, openStore(t, path).WithEngineTx(ctx, func(*sql.Tx, store.Tx) error {
				go func() { ended <- call(ctx, s) }()
				awaitOwnerLock(t, path)
				s.Stop()
				select {
				case err := <-ended:
					assert.ErrorIs(t, err, supervisor.ErrStopping)
				case <-time.After(10 * time.Second):
					t.Error("Stop must end the wait")
				}
				return nil
			}))
		})
	}
}

// lockTheFile holds SQLite's write lock on the file at path, outside the write gate, as a
// sqlite3 shell in a transaction does, until release.
func lockTheFile(t *testing.T, path string) (release func()) {
	t.Helper()
	ctx := context.Background()
	shell, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	conn, err := shell.Conn(ctx)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE")
	require.NoError(t, err)
	return func() {
		_, err := conn.ExecContext(ctx, "ROLLBACK")
		assert.NoError(t, err)
		assert.NoError(t, conn.Close())
		assert.NoError(t, shell.Close())
	}
}

// While another program holds SQLite's write lock, the first engine writes wait for one
// start. When it gives up after busy_timeout, they fail with it at once, not one after
// another. Once the lock is free, a write starts the engine (#688).
func TestWritesThatWaitForAStartFailWithIt(t *testing.T) {
	t.Parallel()
	// busyTimeout is how long a start waits for SQLite's write lock.
	const busyTimeout = 5 * time.Second
	const writes = 4
	ctx := context.Background()
	f := newFixture(t)
	s := supervise(t, f.db)
	release := lockTheFile(t, f.path)

	ended := make(chan time.Time, writes)
	for range writes {
		go func() {
			err := s.WithTx(ctx, func(context.Context, *journal.Tx) error {
				t.Error("no write may run while another program holds the write lock")
				return nil
			})
			var busy *store.ConflictError
			assert.ErrorAs(t, err, &busy)
			ended <- time.Now()
		}()
	}
	first := <-ended
	last := first
	for range writes - 1 {
		last = <-ended
	}
	assert.Less(t, last.Sub(first), busyTimeout, "a second start would wait busy_timeout again")

	release()
	require.NoError(t, s.WithTx(ctx, func(context.Context, *journal.Tx) error { return nil }))
}

// putPayload stores a payload that no row references. Payloads of other names have other
// hashes.
func (f *fixture) putPayload(t *testing.T, name string) {
	t.Helper()
	value := fmt.Sprintf(`{%q:%q}`, name, strings.Repeat("x", journal.InlineLimit))
	prepared, err := journal.PreparePayload(json.RawMessage(value))
	require.NoError(t, err)
	f.write(t, func(tx *journal.Tx) {
		_, err := tx.PutPayload(context.Background(), prepared)
		require.NoError(t, err)
	})
}

// payloads counts the payloads in the file.
func (f *fixture) payloads(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, f.db.ReadDB().QueryRow("SELECT count(*) FROM engine_payloads").Scan(&n))
	return n
}

// The owner deletes the payloads that no row references when the engine starts, and then
// every 24 hours (#684). A server that only reads deletes none.
func TestOwnerDeletesUnreferencedPayloads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		f := newFixture(t)
		f.putPayload(t, "before the start")
		s := supervise(t, f.db)
		_, err := s.Journal(ctx)
		require.NoError(t, err)
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Equal(t, 1, f.payloads(t))

		require.NoError(t, s.Start(ctx))
		synctest.Wait()
		assert.Zero(t, f.payloads(t))

		f.putPayload(t, "after the start")
		time.Sleep(23 * time.Hour)
		synctest.Wait()
		assert.Equal(t, 1, f.payloads(t))
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Zero(t, f.payloads(t))
	})
}

// The owner records the expiry of a gate when it is due, which ends the span of the gate: of a gate
// that expired before the engine started, of one that waits, and of one that opened after that and
// expires before it. Nothing but a read of the gates looks at them.
func TestOwnerRecordsGateExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		f := newFixture(t)
		open := func(write func(context.Context, func(context.Context, *journal.Tx) error) error, seq int64, timeout time.Duration) {
			require.NoError(t, write(ctx, func(ctx context.Context, tx *journal.Tx) error {
				_, err := tx.InsertGate(ctx, &journal.Gate{
					ProjectID: f.project, Kind: journal.GateKindApproval, Status: journal.GateStatusPending, RunID: f.run,
					Seq: seq, OriginRunID: f.run, OnTimeout: journal.GateTimeoutDeny, ExpiresAt: tx.Now().Add(timeout),
				})
				return err
			}))
		}
		ended := func() (ends []time.Duration) {
			rows, err := f.db.ReadDB().QueryContext(ctx,
				"SELECT duration_ms FROM spans WHERE status = 'completed' ORDER BY duration_ms")
			require.NoError(t, err)
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var ms int64
				require.NoError(t, rows.Scan(&ms))
				ends = append(ends, time.Duration(ms)*time.Millisecond)
			}
			require.NoError(t, rows.Err())
			return ends
		}
		open(journal.New(f.db).WithTx, 1, time.Minute)
		time.Sleep(time.Hour)
		s := supervise(t, f.db)
		assert.Empty(t, ended())

		require.NoError(t, s.Start(ctx))
		synctest.Wait()
		assert.Equal(t, []time.Duration{time.Minute}, ended(), "the span ends when the gate expired")

		open(s.WithTx, 2, 24*time.Hour)
		open(s.WithTx, 3, 30*time.Minute)
		time.Sleep(30 * time.Minute)
		synctest.Wait()
		assert.Equal(t, []time.Duration{time.Minute, 30 * time.Minute}, ended())
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		assert.Equal(t, []time.Duration{time.Minute, 30 * time.Minute, 24 * time.Hour}, ended())
	})
}

// The owner records every expiry of the time without an owner, also when one transaction does not.
func TestOwnerRecordsManyGateExpiries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		f := newFixture(t)
		const gates = 250
		require.NoError(t, journal.New(f.db).WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
			for range gates {
				if _, err := tx.InsertGate(ctx, &journal.Gate{
					ProjectID: f.project, Kind: journal.GateKindApproval, Status: journal.GateStatusPending, RunID: f.run,
					Seq: 1, OriginRunID: f.run, OnTimeout: journal.GateTimeoutDeny, ExpiresAt: tx.Now().Add(time.Minute),
				}); err != nil {
					return err
				}
			}
			return nil
		}))
		time.Sleep(48 * time.Hour)
		require.NoError(t, supervise(t, f.db).Start(ctx))
		time.Sleep(time.Second)
		synctest.Wait()
		var expired, ended int
		require.NoError(t, f.db.ReadDB().QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM engine_gates WHERE status = 'expired'),
			(SELECT count(*) FROM spans WHERE status = 'completed')`).Scan(&expired, &ended))
		assert.Equal(t, gates, expired)
		assert.Equal(t, gates, ended)
	})
}
