package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding"
)

// continua demo --coding reads the made-up sessions, twice the same ones, and gives no consent.
func TestDemoCoding(t *testing.T) {
	setServeTestEnv(t, "")
	home, temporary := t.TempDir(), t.TempDir()
	t.Setenv("CONTINUA_HOME", home)
	t.Setenv("TMPDIR", temporary)
	path := filepath.Join(home, "coding.db")
	for range 2 {
		var out bytes.Buffer
		cmd := demoCmd()
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"--coding"})
		require.NoError(t, cmd.Execute())
		assert.Regexp(t, `^Read \d\d files with made-up sessions into `+regexp.QuoteMeta(path)+`\.\n`, out.String())
	}
	left, err := os.ReadDir(temporary)
	require.NoError(t, err)
	assert.Empty(t, left)
	db, err := coding.Open(context.Background(), path)
	require.NoError(t, err)
	defer db.Close()
	agents, err := db.Consents(context.Background())
	require.NoError(t, err)
	assert.Empty(t, agents)

	t.Setenv("DATABASE_URL", "postgres://nobody@127.0.0.1:1/none")
	cmd := demoCmd()
	cmd.SetArgs([]string{"--coding"})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	require.ErrorContains(t, cmd.Execute(), "needs SQLite")
}
