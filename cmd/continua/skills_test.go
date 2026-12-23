package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSkills(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the lock of Claude Code does not run on Windows")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	data, project := filepath.Join(home, ".continua"), filepath.Join(home, "shop")
	for name, value := range map[string]string{
		"HOME": home, "CONTINUA_HOME": data, "DATABASE_URL": "", "CLAUDE_CONFIG_DIR": "", "XDG_CACHE_HOME": "",
		"PATH": filepath.Join(home, "bin") + string(filepath.ListSeparator) + os.Getenv("PATH"),
	} {
		t.Setenv(name, value)
	}
	put := func(name, text string, mode os.FileMode) {
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
		require.NoError(t, os.WriteFile(name, []byte(text), mode))
	}
	put(filepath.Join(home, "bin", "claude"), "#!/bin/sh\necho started >> \"$HOME/started\"\nexit 1\n", 0o700)
	put(filepath.Join(project, ".claude/skills/house-notes/SKILL.md"), "---\nname: house-notes\ndescription: Notes.\n---\nEach line of the notes starts with the word Changed and a colon.\n", 0o600)
	said, err := exec.CommandContext(t.Context(), "git", "init", "-q", project).CombinedOutput()
	require.NoError(t, err, string(said))

	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := newRootCmd()
		cmd.SetArgs(append([]string{"skills"}, args...))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetIn(strings.NewReader(""))
		err := cmd.ExecuteContext(t.Context())
		return out.String(), err
	}
	out, err := run("guide")
	require.NoError(t, err)
	assert.Contains(t, out, filepath.Join(data, "skill-tests"))
	_, err = run("check", "../notes")
	require.ErrorContains(t, err, "not the name of a test")
	_, err = run("check", "notes")
	require.ErrorContains(t, err, "there is no test notes")

	tasks := make([]map[string]any, 0, 6)
	for i := range 6 {
		tasks = append(tasks, map[string]any{
			"name": fmt.Sprintf("n-%d", i), "ask": fmt.Sprintf("Write notes about version %d to n.md.", i),
			"checks": []any{map[string]any{"file": "n.md", "has": "Changed: "}},
			"right":  map[string]any{"n.md": "Changed: x"}, "wrong": map[string]any{"n.md": "x"},
		})
	}
	text, err := json.Marshal(map[string]any{"skill": "house-notes", "project": project, "promise": "Notes have one form.", "tasks": tasks})
	require.NoError(t, err)
	put(filepath.Join(data, "skill-tests", "notes", "test.json"), string(text), 0o600)
	out, err = run("check", "notes")
	require.NoError(t, err)
	assert.Contains(t, out, "24 to 96 runs")
	left, err := os.ReadDir(filepath.Join(data, "skill-tests", "notes"))
	require.NoError(t, err)
	assert.Len(t, left, 1, "a check leaves nothing")

	out, err = run("test", "notes")
	require.ErrorContains(t, err, "not a terminal")
	assert.Contains(t, out, `n.md has "Changed: "`)
	assert.NoFileExists(t, filepath.Join(home, "started"), "no run without a yes")

	put(filepath.Join(home, ".claude", "settings.json"), `{"sandbox":{"excludedCommands":["docker"]}}`, 0o600)
	_, err = run("test", "notes", "--yes")
	require.ErrorContains(t, err, "lets commands out of the sandbox")
	assert.NoFileExists(t, filepath.Join(home, "started"))
}
