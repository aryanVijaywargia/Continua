package pg_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// TryLock takes a session-level advisory lock, which Postgres binds to one connection:
// the lock must hold against every other session until unlock, and unlock must free
// it on that connection before the pool hands the connection out again.
func TestTryLock_HoldsTheLockUntilUnlock(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	const key = int64(7_246_301_399)

	other, err := pool.Acquire(ctx)
	require.NoError(t, err)
	defer other.Release()
	tryOther := func() bool {
		var locked bool
		require.NoError(t, other.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&locked))
		return locked
	}

	unlock, locked, err := s.TryLock(ctx, key)
	require.NoError(t, err)
	require.True(t, locked)

	_, lockedAgain, err := s.TryLock(ctx, key)
	require.NoError(t, err)
	assert.False(t, lockedAgain, "a second holder must not get the lock")
	assert.False(t, tryOther(), "another session must not get the lock")

	unlock()
	unlock() // A second call does nothing: the connection is already back in the pool.

	require.True(t, tryOther(), "unlock must free the lock")
	var unlocked bool
	require.NoError(t, other.QueryRow(ctx, "SELECT pg_advisory_unlock($1)", key).Scan(&unlocked))
	assert.True(t, unlocked)
}

// A store on NewReadOnlyPool reads, and Postgres refuses its writes.
func TestNewReadOnlyPool_RefusesWrites(t *testing.T) {
	ctx := context.Background()
	project := testutil.CreateProject(t, pg.New(testutil.TestDB(t)))
	pool, err := pg.NewReadOnlyPool(ctx, testutil.DatabaseURL(t))
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	reader := pg.New(pool)

	found, err := reader.GetProjectByName(ctx, project.Name)
	require.NoError(t, err)
	assert.Equal(t, project.ID, found.ID)
	_, err = reader.CreateProject(ctx, testutil.UniqueID("read-only"))
	var pgErr *pgconn.PgError
	require.True(t, errors.As(err, &pgErr), "want a Postgres error, got %v", err)
	assert.Equal(t, "25006", pgErr.Code, "read_only_sql_transaction")
}
