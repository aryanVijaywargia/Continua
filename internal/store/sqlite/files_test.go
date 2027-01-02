package sqlite_test

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// holdOpenEnv names the file that TestHelperHoldsTheFileOpen keeps open.
const holdOpenEnv = "CONTINUA_TEST_HOLD_OPEN"

// TestHelperHoldsTheFileOpen is the other process of TestInUse: it opens a store on the
// file that holdOpenEnv names, prints "open", and closes the store when its stdin closes.
func TestHelperHoldsTheFileOpen(t *testing.T) {
	path := os.Getenv(holdOpenEnv)
	if path == "" {
		t.Skip("the process that TestInUse starts")
	}
	s, err := sqlite.Open(context.Background(), path)
	require.NoError(t, err)
	_, err = os.Stdout.WriteString("open\n")
	require.NoError(t, err)
	_, err = bufio.NewReader(os.Stdin).ReadString('\n')
	require.Error(t, err, "the parent closes stdin and writes nothing")
	require.NoError(t, s.Close())
}

// InUse reports a file that any connection has open, idle or not, in this process or
// another, and does not create a file (#467).
func TestInUse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	requireInUse := func(want bool, msg string) {
		t.Helper()
		inUse, err := sqlite.InUse(ctx, path)
		require.NoError(t, err, msg)
		require.Equal(t, want, inUse, msg)
	}

	requireInUse(false, "a file that does not exist")
	require.NoFileExists(t, path)

	s, err := sqlite.Open(ctx, path)
	require.NoError(t, err)
	requireInUse(true, "an open store")
	require.NoError(t, s.Close())
	requireInUse(false, "a closed store")

	reader := openFile(t, path)
	var tables int
	require.NoError(t, reader.QueryRow("SELECT count(*) FROM sqlite_schema").Scan(&tables))
	requireInUse(true, "an idle connection")
	require.NoError(t, reader.Close())
	requireInUse(false, "a closed connection")

	holder := exec.Command(os.Args[0], "-test.run=^TestHelperHoldsTheFileOpen$")
	holder.Env = append(os.Environ(), holdOpenEnv+"="+path)
	stdin, err := holder.StdinPipe()
	require.NoError(t, err)
	stdout, err := holder.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, holder.Start())
	opened, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "open\n", opened)
	requireInUse(true, "a store in another process")
	require.NoError(t, stdin.Close())
	require.NoError(t, holder.Wait())
	requireInUse(false, "the other process closed its store")

	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("not a database "), 512), 0o600))
	requireInUse(false, "a file that is not a database")
}

// Delete deletes the file, its WAL and its shared-memory file, and no other file in the
// directory: it keeps the write gate's file. While a store has the file open it refuses
// and deletes nothing. A file that is not a database goes too (#467).
func TestDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "continua.db")
	others := []string{"continua.db.bak", "continua.db-old", "other.db", "notes.txt"}
	for _, name := range others {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("keep"), 0o600))
	}

	s := openStore(t, path)
	_, err := s.CreateProject(ctx, "p")
	require.NoError(t, err)
	before := testutil.DirNames(t, dir)
	require.Contains(t, before, "continua.db-wal")
	require.Contains(t, before, "continua.db-shm")
	require.ErrorIs(t, sqlite.Delete(ctx, path), sqlite.ErrInUse)
	assert.Equal(t, before, testutil.DirNames(t, dir), "a refused delete deletes nothing")

	require.NoError(t, s.Close())
	require.NoError(t, sqlite.Delete(ctx, path))
	remain := append([]string{"continua.db.write.lock"}, others...)
	assert.ElementsMatch(t, remain, testutil.DirNames(t, dir))

	require.NoError(t, sqlite.Delete(ctx, path), "a file that does not exist")
	assert.ElementsMatch(t, remain, testutil.DirNames(t, dir))

	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("not a database "), 512), 0o600))
	require.NoError(t, sqlite.Delete(ctx, path), "a file that is not a database")
	assert.ElementsMatch(t, remain, testutil.DirNames(t, dir))
}

// Sizes counts the file and its WAL, and 0 for a file that does not exist.
func TestSizes(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "continua.db")
	file, wal, err := sqlite.Sizes(path)
	require.NoError(t, err)
	assert.Zero(t, file)
	assert.Zero(t, wal)

	s := openStore(t, path)
	_, err = s.CreateProject(context.Background(), "p")
	require.NoError(t, err)
	file, wal, err = sqlite.Sizes(path)
	require.NoError(t, err)
	assert.Positive(t, file)
	assert.Positive(t, wal, "a write before a checkpoint is in the WAL")
}

// SchemaVersions reads the versions that Open recorded, from a file that no connection
// has open, and creates no file. An empty file has no version yet.
func TestSchemaVersions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	_, err := sqlite.SchemaVersions(ctx, path)
	require.Error(t, err)
	require.NoFileExists(t, path)

	require.NoError(t, os.WriteFile(path, nil, 0o600))
	versions, err := sqlite.SchemaVersions(ctx, path)
	require.NoError(t, err)
	assert.Empty(t, versions, "an empty file")
	require.NoError(t, os.Remove(path))

	s, err := sqlite.Open(ctx, path)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	versions, err = sqlite.SchemaVersions(ctx, path)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"platform": platformVersion(t)}, versions)
	assert.ElementsMatch(t, []string{"continua.db", "continua.db.write.lock"}, testutil.DirNames(t, filepath.Dir(path)),
		"SchemaVersions leaves no WAL or shared-memory file")
}
