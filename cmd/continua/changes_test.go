package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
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
	require.NoError(t, os.WriteFile(filepath.Join(home, "bin", "claude"), []byte("#!/bin/sh\ncase \"$*\" in *'Try the checks.') echo \"$ANTHROPIC_BASE_URL\" >> \"$HOME/tried\";; *) echo started >> \"$HOME/started\";; esac\nexit 1\n"), 0o700)) //nolint:gosec // G306: a program.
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
	assert.Contains(t, out, "That is 8 runs: every task with the line and without it.")
	assert.Contains(t, out, "So 24 runs are the most.")
	assert.NotContains(t, out, "most likely not show")
	assert.NoFileExists(t, filepath.Join(home, "started"), "no run starts without a yes")
	assert.NoFileExists(t, filepath.Join(home, "tried"), "nobody can say yes, so no check is tried")
	assert.NoDirExists(t, filepath.Join(w.Data, changetest.FolderName, w.Change.ID(), "1"), "no copy of the project stays")

	out, err = run(w.Change.ID(), "--yes")
	require.ErrorContains(t, err, "Claude Code does not work in a closed folder, so no run could: it ended before it ran a command, and did not say why. No run was started")
	assert.NotContains(t, out, "Copying")
	assert.NotContains(t, out, "These earlier tasks", "nobody is asked about runs that can't work")
	assert.NoFileExists(t, filepath.Join(home, "started"))
	tried, err := os.ReadFile(filepath.Join(home, "tried"))
	require.NoError(t, err)
	assert.Regexp(t, `^http://127\.0\.0\.1:\d+\n$`, string(tried), "only the script was asked, and once")

	// What a test came to can still be read when its requests are gone.
	db, err := coding.Open(t.Context(), filepath.Join(w.Data, "coding.db"))
	require.NoError(t, err)
	for _, session := range []string{"s0", "s1"} {
		require.NoError(t, db.DeleteSession(t.Context(), session))
	}
	require.NoError(t, db.Close())
	_, err = run(w.Change.ID())
	require.ErrorContains(t, err, "Continua found only 2")

	// Small commits take the place of the requests that are missing.
	for _, message := range []string{"Add a discount to the cart", "Round the price of the cart\n\nTo two digits.", "Show the tax in the cart"} {
		w.Write(t, "more.go", "package cart\n\n"+strings.Repeat("// "+message[:9]+"\n", 3))
		w.Commit(t, 0, message)
	}
	out, err = run(w.Change.ID())
	require.ErrorContains(t, err, "--yes starts it without asking")
	assert.Regexp(t, `s3 +request +.* +Add part 4 to the cart\n`, out)
	assert.Contains(t, out, "Too few earlier sessions tell how often the problem comes up")
	id := regexp.MustCompile(`([0-9a-f]{8})  commit .* Round the price of the cart \.\.\.\n`).FindStringSubmatch(out)
	require.NotNil(t, id, out)
	out, err = run(w.Change.ID(), "--skip", id[1])
	require.ErrorContains(t, err, "--yes starts it without asking")
	assert.NotContains(t, out, "Round the price")
	assert.Contains(t, out, "Add a discount to the cart")
	_, err = run(w.Change.ID(), "--skip", id[1]+",s3", "--skip", "s2")
	require.ErrorContains(t, err, "Continua found only 2 without those that you leave out")
	_, err = run(w.Change.ID(), "--skip", "abcdef1")
	require.ErrorContains(t, err, "--skip abcdef1: no request")
	w.Forget(t, 3)

	result := filepath.Join(w.Data, changetest.FolderName, w.Change.ID(), "1", "result.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(result), 0o700))
	require.NoError(t, os.WriteFile(result, []byte("{\"line\":\"For tests, builds and lint: start the command with `set -o pipefail`.\",\"verdict\":{\"problem\":\"gone\",\"kept\":4},\"requests\":[{},{},{},{}]}"), 0o600))
	out, err = run(w.Change.ID())
	require.NoError(t, err)
	assert.Contains(t, out, "The line works")
	_, err = run(w.Change.ID(), "--again")
	require.ErrorIs(t, err, changetest.ErrNoTest)
}
