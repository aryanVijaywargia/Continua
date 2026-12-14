package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/testutil"
)

// reset deletes the SQLite file in CONTINUA_HOME and its WAL, shared-memory and lock
// files, and no other file: not the other files in the home, and not a continua.db
// outside it. It changes nothing while a server has the file open, without --yes on a
// stdin that is not a terminal, or until the user answers y (#467).
func TestReset(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	runDemoCommand(t)
	path := filepath.Join(home, "continua.db")
	outside := filepath.Join(filepath.Dir(home), "continua.db")
	others := []string{"continua.db.bak", "notes.txt"}
	require.NoError(t, os.WriteFile(outside, []byte("keep"), 0o600))
	for _, name := range others {
		require.NoError(t, os.WriteFile(filepath.Join(home, name), []byte("keep"), 0o600))
	}
	_, stop := startServer(t, serveOptions{out: &bytes.Buffer{}})
	withServer := testutil.DirNames(t, home)
	require.Contains(t, withServer, "continua.db-wal")

	_, err := runCommand(t, strings.NewReader("y\n"), "reset", "--yes")
	require.EqualError(t, err, "a server or another program has "+path+
		" open: stop it, then run continua reset again")
	assert.Equal(t, withServer, testutil.DirNames(t, home), "reset must delete nothing while the server runs")

	stop()
	before := testutil.DirNames(t, home)
	require.Contains(t, before, "continua.db")
	_, err = runCommand(t, strings.NewReader("y\n"), "reset")
	require.EqualError(t, err, "reset asks before it deletes, and stdin is not a terminal: "+
		"run continua reset --yes to delete without asking")
	assert.Equal(t, before, testutil.DirNames(t, home))

	for _, answer := range []string{"", "\n", "n\n", "no\n", "yes please\n"} {
		var out bytes.Buffer
		require.NoError(t, runReset(context.Background(), strings.NewReader(answer), true, &out, false))
		assert.Contains(t, out.String(), "Delete "+path+" (")
		assert.Contains(t, out.String(), ") and every trace in it? This cannot be undone. [y/N] Nothing deleted.\n")
		assert.Equal(t, before, testutil.DirNames(t, home), "answer %q", answer)
	}

	var out bytes.Buffer
	require.NoError(t, runReset(context.Background(), strings.NewReader("Y\n"), true, &out, false))
	assert.Contains(t, out.String(), "Deleted "+path+". The next start creates an empty file.\n")
	assert.ElementsMatch(t, others, testutil.DirNames(t, home))
	assert.FileExists(t, outside)

	runDemoCommand(t)
	resetOut, err := runCommand(t, strings.NewReader(""), "reset", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "Deleted "+path+". The next start creates an empty file.\n", resetOut)
	assert.ElementsMatch(t, others, testutil.DirNames(t, home))
	resetOut, err = runCommand(t, strings.NewReader(""), "reset", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "Nothing to reset: "+path+" does not exist.\n", resetOut)
	assert.FileExists(t, outside)

	t.Setenv("DATABASE_URL", "postgres://continua@127.0.0.1:1/continua")
	_, err = runCommand(t, strings.NewReader(""), "reset", "--yes")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DATABASE_URL is set: continua does not delete a Postgres database")
}
