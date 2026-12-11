package pg_test

import (
	"context"
	"testing"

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
