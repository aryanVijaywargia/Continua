package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/changetest"
	"github.com/continua-ai/continua/internal/coding/madeup"
)

func TestChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the lock of Claude Code does not run on Windows")
	}
	home := madeup.Home(t, "../../internal/coding/skilltest/testdata")
	for name, value := range map[string]string{
		"HOME": home, "CONTINUA_HOME": filepath.Join(home, ".continua"), "DATABASE_URL": "", "CLAUDE_CONFIG_DIR": "", "XDG_CACHE_HOME": "",
		"PATH": filepath.Join(home, "bin") + string(filepath.ListSeparator) + os.Getenv("PATH"),
	} {
		t.Setenv(name, value)
	}
	require.NoError(t, os.MkdirAll(filepath.Join(home, "bin"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "bin", "claude"), []byte("#!/bin/sh\necho started >> \"$HOME/started\"\nexit 1\n"), 0o700)) //nolint:gosec // G306: a program.
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := newRootCmd()
		cmd.SetArgs(append([]string{"changes", "test"}, args...))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetIn(strings.NewReader(""))
		err := cmd.ExecuteContext(t.Context())
		return out.String(), err
	}
	_, err := run("change_1")
	require.ErrorContains(t, err, "Continua has no sessions of your coding agents")

	w := madeup.New(t, home, 4, nil)
	codex := *w.Change
	codex.Item, codex.Agent = "b", agentlog.Codex
	codex.Edit = agentsetup.Advice(w.Project, filepath.Join(w.Project, "AGENTS.md"), madeup.Line)
	codexID, err := w.DB.SwitchOff(t.Context(), &codex)
	require.NoError(t, err)
	w.Close(t)

	_, err = run("change_99")
	require.ErrorContains(t, err, "there is no change change_99")
	_, err = run(codexID)
	require.ErrorIs(t, err, changetest.ErrNoTest)
	require.ErrorContains(t, err, "this line is for Codex")

	out, err := run(w.Change.ID())
	require.ErrorContains(t, err, "--yes starts it without asking")
	assert.Contains(t, out, madeup.Line)
	assert.Contains(t, out, "Add part 2 to the cart\n")
	assert.Contains(t, out, "That is 8 runs, each one starts Claude Code once")
	assert.Contains(t, out, "so 24 runs are the most")
	assert.NotContains(t, out, "can't show the problem")
	assert.NoFileExists(t, filepath.Join(home, "started"), "nothing starts without a yes")
	assert.NoDirExists(t, filepath.Join(w.Data, changetest.FolderName, w.Change.ID(), "1"), "no copy of the project stays")

	out, err = run(w.Change.ID(), "--yes")
	require.Error(t, err, "this claude does not work")
	assert.Contains(t, out, "To go on later: continua changes test "+w.Change.ID())
	assert.FileExists(t, filepath.Join(home, "started"))

	// What a test came to can still be read when its requests are gone.
	db, err := coding.Open(t.Context(), filepath.Join(w.Data, "coding.db"))
	require.NoError(t, err)
	for _, session := range []string{"s0", "s1"} {
		require.NoError(t, db.DeleteSession(t.Context(), session))
	}
	require.NoError(t, db.Close())
	_, err = run(w.Change.ID())
	require.ErrorContains(t, err, "Continua found only 2")
	result := filepath.Join(w.Data, changetest.FolderName, w.Change.ID(), "1", "result.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(result), 0o700))
	require.NoError(t, os.WriteFile(result, []byte("{\"line\":\"For tests, builds and lint: start the command with `set -o pipefail`.\",\"verdict\":{\"problem\":\"gone\",\"kept\":4},\"requests\":[{},{},{},{}]}"), 0o600))
	out, err = run(w.Change.ID())
	require.NoError(t, err)
	assert.Contains(t, out, "The line works")
	_, err = run(w.Change.ID(), "--again")
	require.ErrorIs(t, err, changetest.ErrNoTest)
}

func TestFirstWords(t *testing.T) {
	assert.Equal(t, "a", firstWords("a"))
	assert.Equal(t, "a ...", firstWords("a\nb"))
	assert.Equal(t, strings.Repeat("ä", 90), firstWords(strings.Repeat("ä", 90)))
	assert.Equal(t, strings.Repeat("ä", 90)+" ...", firstWords(strings.Repeat("ä", 91)))
}
