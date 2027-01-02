package journal_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// holdWriter takes the write connection, so every journal write waits until the returned
// function releases it. It runs in a synctest bubble.
func (f fixture) holdWriter(t *testing.T) (release func()) {
	t.Helper()
	free, held := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- f.db.WithTx(context.Background(), func(store.Tx) error {
			close(held)
			<-free
			return nil
		})
	}()
	<-held
	return func() {
		close(free)
		require.NoError(t, <-done)
	}
}

// writeAll runs n writes that wait at the same time, the i-th with write(ctx, tx, i), and
// returns their outcomes.
func (f fixture) writeAll(t *testing.T, n int, write func(context.Context, *journal.Tx, int) error) []error {
	t.Helper()
	release := f.holdWriter(t)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			errs[i] = f.j.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
				return write(ctx, tx, i)
			})
		})
	}
	synctest.Wait()
	release()
	wg.Wait()
	return errs
}

func (f fixture) insertRun(ctx context.Context, tx *journal.Tx) error {
	_, _, err := tx.CreateRun(ctx, newRun(f.project), newTrace(ctx, tx, f.project))
	return err
}

func TestWritesThatWaitCommitInGroups(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.createRun(t, nil)
		const writes = 150 // over the largest group
		transactions := make(map[store.Tx]int)
		for _, err := range f.writeAll(t, writes, func(ctx context.Context, tx *journal.Tx, _ int) error {
			transactions[tx.Platform]++
			return f.insertRun(ctx, tx)
		}) {
			require.NoError(t, err)
		}
		assert.Len(t, transactions, 2)
		assert.Equal(t, writes+1, f.count(t, "SELECT count(*) FROM engine_runs"))
	})
}

// The caller of a write that a transaction ran does not start another one for it.
func TestNoTransactionWithoutAWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)
	conn, err := f.db.WriteDB().Conn(ctx)
	require.NoError(t, err)
	commits := 0
	require.NoError(t, conn.Raw(func(driverConn any) error {
		driverConn.(sqlite.HookRegisterer).RegisterCommitHook(func() int32 {
			commits++
			return 0
		})
		return nil
	}))
	require.NoError(t, conn.Close())
	const writes = 100
	for range writes {
		f.write(t, func(ctx context.Context, tx *journal.Tx) { require.NoError(t, tx.TouchRun(ctx, run.ID)) })
	}
	// The last write returns before its caller could lead again.
	require.NoError(t, f.db.WithTx(ctx, func(store.Tx) error { return nil }))
	assert.Equal(t, writes+1, commits)
}

// A write that fails undoes its own rows, and no other write of its group.
func TestAFailedWriteLeavesItsGroupAlone(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.createRun(t, nil)
		refused := errors.New("refused")
		transactions := make(map[store.Tx]int)
		for i, err := range f.writeAll(t, 4, func(ctx context.Context, tx *journal.Tx, i int) error {
			transactions[tx.Platform]++
			return errors.Join(f.insertRun(ctx, tx), map[int]error{1: refused}[i])
		}) {
			if i == 1 {
				require.ErrorIs(t, err, refused)
			} else {
				require.NoError(t, err)
			}
		}
		assert.Len(t, transactions, 1)
		assert.Equal(t, 4, f.count(t, "SELECT count(*) FROM engine_runs"))
		assert.Equal(t, 4, f.count(t, "SELECT count(*) FROM traces"))
	})
}

// failCommits makes the commit of each transaction fail that inserts into table: a
// foreign key that SQLite checks at the commit has no parent row then.
func (f fixture) failCommits(t *testing.T, table string) {
	t.Helper()
	_, err := f.db.WriteDB().ExecContext(context.Background(), `
		CREATE TABLE commit_parent (id INTEGER PRIMARY KEY);
		CREATE TABLE commit_child (parent INTEGER REFERENCES commit_parent (id) DEFERRABLE INITIALLY DEFERRED);
		CREATE TRIGGER fail_commit AFTER INSERT ON `+table+`
			BEGIN INSERT INTO commit_child VALUES (1); END;`)
	require.NoError(t, err)
}

// The writes of a group stand or fall together with its commit: when it fails, no caller
// is told that its write happened, also not the one whose own rows were in order.
func TestAFailedCommitFailsEveryWriteOfTheGroup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		run := f.createRun(t, nil)
		f.failCommits(t, "engine_runs")
		transactions := make(map[store.Tx]int)
		for _, err := range f.writeAll(t, 5, func(ctx context.Context, tx *journal.Tx, i int) error {
			transactions[tx.Platform]++
			if i == 2 {
				return f.insertRun(ctx, tx)
			}
			return tx.TouchRun(ctx, run.ID)
		}) {
			require.ErrorContains(t, err, "FOREIGN KEY")
		}
		assert.Len(t, transactions, 1)
		assert.Equal(t, 1, f.count(t, "SELECT count(*) FROM engine_runs"))
		assert.Zero(t, f.count(t, "SELECT count(*) FROM engine_runs WHERE last_call_at IS NOT NULL"))

		// The write connection works afterwards.
		f.write(t, func(ctx context.Context, tx *journal.Tx) { require.NoError(t, tx.TouchRun(ctx, run.ID)) })
	})
}

// A caller that leaves while its write waits never runs it. One that leaves while the
// group runs does not stop it, and learns the real outcome.
func TestACallerThatLeaves(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.createRun(t, nil)
		waiting, leaveWaiting := context.WithCancel(context.Background())
		running, leaveRunning := context.WithCancel(context.Background())
		release := f.holdWriter(t)
		var wg sync.WaitGroup
		// The first of them leads the group, and leaves before the group begins.
		wg.Go(func() {
			err := f.j.WithTx(waiting, func(context.Context, *journal.Tx) error {
				t.Error("the write of a caller that left must not run")
				return nil
			})
			assert.ErrorIs(t, err, context.Canceled)
		})
		synctest.Wait()
		wg.Go(func() {
			assert.NoError(t, f.j.WithTx(running, func(ctx context.Context, tx *journal.Tx) error {
				leaveRunning()
				return f.insertRun(ctx, tx)
			}))
		})
		wg.Go(func() {
			assert.NoError(t, f.j.WithTx(context.Background(), f.insertRun))
		})
		synctest.Wait()
		leaveWaiting()
		synctest.Wait()
		release()
		wg.Wait()
		assert.Equal(t, 3, f.count(t, "SELECT count(*) FROM engine_runs"))
	})
}

// A panic stays with the caller whose write has the mistake: the goroutine that ran the
// group, and the other writes in it, go on.
func TestAPanicReachesItsOwnCaller(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.createRun(t, nil)
		release := f.holdWriter(t)
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() { assert.NoError(t, f.j.WithTx(context.Background(), f.insertRun)) })
		}
		synctest.Wait()
		wg.Go(func() {
			defer func() { assert.Contains(t, recover(), "a mistake") }()
			_ = f.j.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
				assert.NoError(t, f.insertRun(ctx, tx))
				panic("a mistake")
			})
			t.Error("WithTx returned")
		})
		synctest.Wait()
		release()
		wg.Wait()
		assert.Equal(t, 4, f.count(t, "SELECT count(*) FROM engine_runs"))
	})
}

// When no transaction can begin, each caller that waits gets the error.
func TestWritesFailWhenNoTransactionBegins(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createRun(t, nil)
	require.NoError(t, f.db.Close())
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { assert.Error(t, f.j.WithTx(context.Background(), f.insertRun)) })
	}
	wg.Wait()
}
