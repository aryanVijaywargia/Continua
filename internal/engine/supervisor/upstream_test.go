package supervisor_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// A person with a copy of the SQLite file cannot test guesses of a weak secret in the command of an
// MCP server: what the file has needs a key that is not in it. That includes the hashes that a
// version before stored.
func TestTheHashOfAnUpstreamIsSealed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	sum := sha256.Sum256([]byte("server\x00--password=hunter2"))
	guess := hex.EncodeToString(sum[:])
	for _, run := range []*uuid.UUID{nil, &f.run} { // the second leaves copies of the first in the file
		var binding journal.RunBinding
		if run != nil {
			binding = journal.RunBindingFixed
		}
		for i := range 40 {
			f.write(t, func(tx *journal.Tx) {
				id := "old"
				if i > 0 {
					id += strconv.Itoa(i)
				}
				_, err := tx.RegisterExecutor(ctx, &journal.Executor{
					ID: id, Kind: journal.ExecutorKindShim, Cwd: "/work", UpstreamSHA256: &guess, RunID: run, RunBinding: binding,
				})
				require.NoError(t, err)
			})
		}
	}
	f.write(t, func(tx *journal.Tx) {
		require.NoError(t, tx.WithdrawCall(ctx, "old", "call"))
	})
	before, err := journal.New(f.db).Executor(ctx, "old")
	require.NoError(t, err)
	s := supervise(t, f.db)
	sealed, err := s.SealUpstream(ctx, guess)
	require.NoError(t, err)
	assert.Regexp(t, "^hmac:[0-9a-f]{64}$", sealed)
	assert.NotContains(t, sealed, guess)

	stored := func() string {
		old, err := journal.New(f.db).Executor(ctx, "old")
		require.NoError(t, err)
		return *old.UpstreamSHA256
	}
	assert.Equal(t, sealed, stored(), "the hash of a version before")
	after, err := journal.New(f.db).Executor(ctx, "old")
	require.NoError(t, err)
	before.UpstreamSHA256 = &sealed
	assert.Equal(t, before, after, "the rest of the executor")
	var withdrawn int
	require.NoError(t, f.db.ReadDB().QueryRow("SELECT count(*) FROM engine_withdrawn_calls WHERE executor_id = 'old'").Scan(&withdrawn))
	assert.Equal(t, 1, withdrawn)

	keyFile := filepath.Join(filepath.Dir(f.path), "engine-upstream.key")
	info, err := os.Stat(keyFile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	key, err := os.ReadFile(keyFile)
	require.NoError(t, err)
	for _, file := range []string{f.path, f.path + "-wal"} {
		content, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.NotContains(t, string(content), string(key), file)
		assert.NotContains(t, string(content), guess, file)
	}

	s.Close()
	again, err := supervise(t, f.db).SealUpstream(ctx, guess)
	require.NoError(t, err)
	assert.Equal(t, sealed, again, "the same key after a restart")
	assert.Equal(t, sealed, stored(), "it is not sealed twice")

	other := newFixture(t)
	elsewhere, err := supervise(t, other.db).SealUpstream(ctx, guess)
	require.NoError(t, err)
	assert.NotEqual(t, sealed, elsewhere, "each data folder has its own key")
}

func TestADamagedUpstreamKeyStopsTheEngine(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(f.path), "engine-upstream.key"), []byte("short"), 0o600))
	require.ErrorContains(t, supervise(t, f.db).Start(context.Background()), "engine-upstream.key is damaged")
}
