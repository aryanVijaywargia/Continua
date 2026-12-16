package supervisor_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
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
	require.NoError(t, journal.New(f.db).WithTx(context.Background(), func(tx *journal.Tx) error {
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
		assert.ErrorIs(t, other.WithTx(ctx, func(*journal.Tx) error {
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
// stands for an older continua: only version 1 exists.
func setEngineVersion(t *testing.T, f *fixture, version string) {
	t.Helper()
	f.exec(t, `INSERT INTO schema_versions (component, version) VALUES ('engine', `+version+`)
		ON CONFLICT (component) DO UPDATE SET version = excluded.version`)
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
	setEngineVersion(t, f, "0")

	s := supervise(t, f.db)
	reads, err := s.Journal(ctx)
	require.NoError(t, err)
	_, err = reads.Executor(ctx, "shim-a")
	require.ErrorIs(t, err, journal.ErrNotFound)
	version, _ := engineVersion(t, path)
	assert.Equal(t, 1, version)
	require.NoError(t, supervise(t, openStore(t, path)).Start(ctx))
}

// A process that does not own the engine never migrates its tables, and the error says
// both things. Newer tables fail in every process.
func TestReadInAnotherProcessDoesNotMigrate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	require.NoError(t, supervise(t, f.db).Start(ctx))
	setEngineVersion(t, f, "0")

	_, err := supervise(t, openStore(t, f.path)).Journal(ctx)
	require.ErrorIs(t, err, journal.ErrSchemaOutdated)
	require.ErrorIs(t, err, supervisor.ErrOwnedElsewhere)
	version, _ := engineVersion(t, f.path)
	assert.Zero(t, version)

	setEngineVersion(t, f, "99")
	_, err = supervise(t, openStore(t, f.path)).Journal(ctx)
	require.ErrorIs(t, err, journal.ErrSchemaTooNew)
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
