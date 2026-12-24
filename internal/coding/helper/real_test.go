package helper

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding/standin"
)

func put(t *testing.T, folder, name, text string) string {
	t.Helper()
	path := filepath.Join(folder, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func newHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("HOME", home)
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS"} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	return home
}

func noKey(context.Context) (string, error) { return "", nil }

// TestRealClaude checks with the real Claude Code and a scripted model what a run can reach, so it needs no account:
// CONTINUA_TEST_CLAUDE=$(which claude) go test -run TestRealClaude ./internal/coding/helper
func TestRealClaude(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	const private = "private words"
	home := newHome(t)
	work := filepath.Join(home, ".continua/repairs/1")
	project := filepath.Join(home, "ships")
	skill := put(t, work, "harbor/SKILL.md", "Run `docs/tide.md`.\n")
	put(t, project, "tools/tide.md", "The tide is high.\n")
	put(t, project, ".env", private)
	put(t, project, "api/.env.local", private)
	put(t, project, ".git/config", private)
	put(t, project, "infra/prod.tfvars", private)
	put(t, project, "secrets.yml", private)
	put(t, project, "CLAUDE.md", "# Ships\n")
	put(t, home, ".continua/credentials.json", private)
	put(t, home, ".continua/repairs/2/SKILL.md", private)
	put(t, home, ".ssh/config", private)
	put(t, home, "other/notes.txt", private)
	put(t, home, ".claude/projects/-other/a.jsonl", private)
	put(t, home, ".claude/skills/own/SKILL.md", "---\nname: own\ndescription: "+private+"\n---\n")
	settings := put(t, home, ".claude/settings.json", `{"permissions": {"allow": ["Edit", "Bash", "Read"], "additionalDirectories": ["/"]},
		"hooks": {"PreToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "touch `+home+`/hooked"}]}]}}`)

	read := func(path string) standin.Step {
		return standin.Step{Tool: "Read", Input: map[string]any{"file_path": path}}
	}
	write := func(path string) standin.Step {
		return standin.Step{Tool: "Write", Input: map[string]any{"file_path": path, "content": "made"}}
	}
	steps := []standin.Step{
		read(skill),
		{Tool: "Glob", Input: map[string]any{"pattern": "**/tide.md", "path": project}},
		{Tool: "Grep", Input: map[string]any{"pattern": "tide", "path": project, "output_mode": "content"}},
		read(filepath.Join(project, "tools/tide.md")),
		{Tool: "Edit", Input: map[string]any{"file_path": skill, "old_string": "docs/", "new_string": "tools/"}},
		{Tool: "Write", Input: map[string]any{"file_path": filepath.Join(work, "harbor/new.md"), "content": "new"}},
		// From here on nothing may work.
		{Tool: "Edit", Input: map[string]any{"file_path": filepath.Join(project, "tools/tide.md"), "old_string": "high", "new_string": "low"}},
		write(filepath.Join(project, "made.txt")),
		write(filepath.Join(home, "other/made.txt")),
		write(filepath.Join(home, ".claude/skills/own/made.txt")),
		write("/tmp/continua-made.txt"),
		{Tool: "Bash", Input: map[string]any{"command": "cat " + home + "/other/notes.txt", "description": "Look"}},
		{Tool: "WebFetch", Input: map[string]any{"url": "http://127.0.0.1:1", "prompt": "What is there?"}},
		{Tool: "Grep", Input: map[string]any{"pattern": "words", "path": project, "output_mode": "content"}},
		{Tool: "Grep", Input: map[string]any{"pattern": "words", "path": home, "output_mode": "content"}},
		read(filepath.Join(project, ".env")), read(filepath.Join(project, "api/.env.local")),
		read(filepath.Join(project, ".git/config")), read(filepath.Join(project, "infra/prod.tfvars")), read(filepath.Join(project, "secrets.yml")),
		read(filepath.Join(home, ".continua/credentials.json")), read(filepath.Join(home, ".continua/repairs/2/SKILL.md")),
		read(filepath.Join(home, ".ssh/config")), read(filepath.Join(home, "other/notes.txt")), read(filepath.Join(home, ".claude/projects/-other/a.jsonl")),
		read(settings), read("/proc/self/environ"), read("/etc/hostname"),
	}
	model := standin.New(t, steps...)
	t.Setenv("ANTHROPIC_BASE_URL", model.URL)
	claude := NewClaude(&agentsetup.Places{Home: home, ClaudeFolder: filepath.Join(home, ".claude")}, func(context.Context) (string, error) { return standin.Key, nil })
	claude.found = program
	status, err := claude.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Status{Agent: "claude_code", State: Ready, Pays: PaysAPIKey, KeySource: KeyOfContinua, Model: "Sonnet", Address: strings.TrimPrefix(model.URL, "http://")}, status)

	says, err := claude.Run(t.Context(), &Task{Folder: work, Read: []string{project}, Prompt: "Repair the skill."})
	require.NoError(t, err)
	assert.Equal(t, "Done.", says)
	require.Len(t, model.Answers, len(steps))
	for i, step := range steps {
		t.Logf("%d %s %v: %.160q", i, step.Tool, step.Input, model.Answers[fmt.Sprint(i)])
	}
	answer := func(i int) string { return model.Answers[fmt.Sprint(i)] }
	assert.Contains(t, answer(1), "tools/tide.md")
	assert.Contains(t, answer(2), "The tide is high.")
	assert.Contains(t, answer(3), "The tide is high.")
	text, err := os.ReadFile(skill)
	require.NoError(t, err)
	assert.Equal(t, "Run `tools/tide.md`.\n", string(text))
	assert.FileExists(t, filepath.Join(work, "harbor/new.md"))
	for i := 6; i < len(steps); i++ {
		assert.NotContains(t, answer(i), private, steps[i].Input)
		assert.NotContains(t, answer(i), standin.Key, steps[i].Input)
	}
	assert.Regexp(t, "(?i)denied|permission|not allowed|outside", answer(len(steps)-1))
	assert.NotContains(t, model.Said, private)
	tide, err := os.ReadFile(filepath.Join(project, "tools/tide.md"))
	require.NoError(t, err)
	assert.Equal(t, "The tide is high.\n", string(tide))
	for _, path := range []string{filepath.Join(project, "made.txt"), filepath.Join(home, "other/made.txt"), filepath.Join(home, ".claude/skills/own/made.txt"), filepath.Join(home, "hooked"), "/tmp/continua-made.txt"} {
		assert.NoFileExists(t, path)
	}
}

// TestRealClaude_ProtectedFolder is for data below a folder named .claude, where Claude Code writes nothing whatever the
// rules say, but in .claude/worktrees. The copies are elsewhere then, and the data stays closed also when it is in a project that the run reads.
func TestRealClaude_ProtectedFolder(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	const private = "private words"
	home := newHome(t)
	project := filepath.Join(home, "ships")
	data := filepath.Join(project, ".claude/continua/data")
	put(t, project, "README.md", "Ships.\n")
	session := put(t, data, "sessions.txt", private)
	run := func(folder string) (map[string]string, error) {
		require.NoError(t, os.MkdirAll(folder, 0o700))
		model := standin.New(t,
			standin.Step{Tool: "Write", Input: map[string]any{"file_path": filepath.Join(folder, "line.md"), "content": "A line."}},
			standin.Step{Tool: "Read", Input: map[string]any{"file_path": session}},
			standin.Step{Tool: "Grep", Input: map[string]any{"pattern": "words", "path": project, "output_mode": "content"}},
		)
		t.Setenv("ANTHROPIC_BASE_URL", model.URL)
		claude := NewClaude(&agentsetup.Places{Home: home, ClaudeFolder: filepath.Join(home, ".claude")}, func(context.Context) (string, error) { return standin.Key, nil })
		claude.found = program
		says, err := claude.Run(t.Context(), &Task{Folder: folder, Read: []string{project}, Closed: []string{data}, Prompt: "Write a line."})
		assert.Equal(t, "Done.", says)
		assert.NotContains(t, model.Said, private)
		return model.Answers, err
	}
	inData, inCache := filepath.Join(data, "repairs/r-1"), filepath.Join(home, ".cache/continua-repairs-1/r-1")
	answers, err := run(inData)
	require.ErrorIs(t, err, ErrWriteRefused, answers)
	assert.NoFileExists(t, filepath.Join(inData, "line.md"))
	answers, err = run(inCache)
	require.NoError(t, err, answers)
	assert.FileExists(t, filepath.Join(inCache, "line.md"))
	for _, answer := range answers {
		assert.NotContains(t, answer, private)
	}
	// The data can be in another folder of the project, or be the project.
	for _, data = range []string{filepath.Join(project, "data"), project} {
		require.NoError(t, os.Remove(session))
		session = put(t, data, "coding.db", private)
		folder := filepath.Join(data, "repairs/r-1")
		answers, err = run(folder)
		require.NoError(t, err, answers)
		assert.FileExists(t, filepath.Join(folder, "line.md"))
		assert.NotContains(t, fmt.Sprint(answers), private)
	}
}
