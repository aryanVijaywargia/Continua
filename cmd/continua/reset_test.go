package main

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/testutil"
)

// reset deletes the SQLite file in CONTINUA_HOME and its WAL and shared-memory files, and
// no other file: not the write-lock file, not the other files in the home, and not a
// continua.db outside it. It changes nothing while a server has the file open, without
// --yes on a stdin that is not a terminal, or until the user answers y. A file that is
// not a database goes too (#467).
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

	remain := append([]string{"continua.db.write.lock"}, others...)
	var out bytes.Buffer
	require.NoError(t, runReset(context.Background(), strings.NewReader("Y\n"), true, &out, false))
	assert.Contains(t, out.String(), "Deleted "+path+". The next start creates an empty file.\n")
	assert.ElementsMatch(t, remain, testutil.DirNames(t, home))
	assert.FileExists(t, outside)

	runDemoCommand(t)
	resetOut, err := runCommand(t, strings.NewReader(""), "reset", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "Deleted "+path+". The next start creates an empty file.\n", resetOut)
	assert.ElementsMatch(t, remain, testutil.DirNames(t, home))
	resetOut, err = runCommand(t, strings.NewReader(""), "reset", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "Nothing to reset: "+path+" does not exist.\n", resetOut)
	assert.FileExists(t, outside)

	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("not a database "), 512), 0o600))
	resetOut, err = runCommand(t, strings.NewReader(""), "reset", "--yes")
	require.NoError(t, err)
	assert.Equal(t, "Deleted "+path+". The next start creates an empty file.\n", resetOut)
	assert.ElementsMatch(t, remain, testutil.DirNames(t, home))

	t.Setenv("DATABASE_URL", "postgres://continua@127.0.0.1:1/continua")
	_, err = runCommand(t, strings.NewReader(""), "reset", "--yes")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DATABASE_URL is set: continua does not delete a Postgres database")
}

// A reset that stdin cannot confirm refuses before it opens the file, whose WAL SQLite
// would otherwise move into it (#467). A character device that is not a terminal, such
// as the null device of a cron job, cannot confirm either (#665).
func TestResetWithoutConfirmationTouchesNothing(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	runDemoCommand(t)
	path := filepath.Join(home, "continua.db")
	leaveWAL(t, path)
	before := readFiles(t, path, path+"-wal")

	null, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, null.Close()) })
	for _, in := range []io.Reader{strings.NewReader("y\n"), null} {
		_, err := runCommand(t, in, "reset")
		require.ErrorContains(t, err, "stdin is not a terminal")
		assert.Equal(t, before, readFiles(t, path, path+"-wal"))
		assert.NoFileExists(t, path+"-shm")
	}
}

// leaveWAL leaves the SQLite file at path with a WAL that holds a commit and no
// connection, as a crash of the server would.
func leaveWAL(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=wal_autocheckpoint(0)")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec("UPDATE projects SET name = name")
	require.NoError(t, err)
	files := readFiles(t, path, path+"-wal")
	// The last connection moves the WAL into the file as it closes, and deletes it.
	require.NoError(t, db.Close())
	require.NoFileExists(t, path+"-wal")
	for name, content := range files {
		require.NoError(t, os.WriteFile(name, content, 0o600))
	}
}

func readFiles(t *testing.T, paths ...string) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte, len(paths))
	for _, path := range paths {
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		files[path] = content
	}
	return files
}

// reset also deletes the file of the coding agents section, and none of the two files while
// one of them is open. doctor reports it.
func TestReset_DeletesTheCodingFile(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	runDemoCommand(t)
	ctx := context.Background()
	platform, path := filepath.Join(home, "continua.db"), filepath.Join(home, "coding.db")
	out, err := runCommand(t, nil, "doctor")
	require.NoError(t, err)
	assert.NotContains(t, out, "Coding:")

	section := coding.NewService(path)
	require.NoError(t, section.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	_, err = runCommand(t, strings.NewReader(""), "reset", "--yes")
	require.EqualError(t, err, "a server or another program has "+path+" open: stop it, then run continua reset again")
	assert.FileExists(t, platform)

	require.NoError(t, section.Close())
	out, err = runCommand(t, nil, "doctor")
	require.NoError(t, err)
	assert.Regexp(t, `Coding:   `+regexp.QuoteMeta(path)+`, [\d.]+ KB, coding schema 21\n`, out)
	var asked bytes.Buffer
	require.NoError(t, runReset(ctx, strings.NewReader("y\n"), true, &asked, false))
	assert.Contains(t, asked.String(), ") and every trace in it, and "+path+" (")
	assert.Contains(t, asked.String(), ") and every session of your coding agents in it, with the way back for what you switched off in their setup? This cannot be undone. [y/N] ")
	assert.Contains(t, asked.String(), "Deleted "+path+".\n")
	assert.ElementsMatch(t, []string{"continua.db.write.lock", "coding.db.write.lock"}, testutil.DirNames(t, home))
}
