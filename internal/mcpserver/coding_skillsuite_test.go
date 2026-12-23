package mcpserver_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/verdict"
	"github.com/continua-ai/continua/internal/mcpserver"
)

func putFile(t *testing.T, folder, name, text string) {
	t.Helper()
	path := filepath.Join(folder, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

// aSkillTest is a test as an agent writes it, without the project.
func aSkillTest() map[string]any {
	tasks := make([]any, 8)
	for i := range tasks {
		file := fmt.Sprintf("notes/%d.md", i)
		tasks[i] = map[string]any{
			"name": fmt.Sprintf("note-%d", i), "ask": "Write the notes to " + file + ".",
			"checks": []any{map[string]any{"file": file, "matches": "(?m)^Changed: "}},
			"right":  map[string]any{file: "Changed: the crane\n"}, "wrong": map[string]any{file: "- crane\n"},
		}
	}
	return map[string]any{"skill": "release-notes", "promise": "Notes have the form of the team.", "tasks": tasks}
}

func TestCodingSkillTest(t *testing.T) {
	// The lock of a test closes /tmp, so the home folder can't be there.
	here, err := filepath.Abs("../coding/skilltest/testdata")
	require.NoError(t, err)
	home, err := os.MkdirTemp(here, "home")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	project := filepath.Join(home, "harbor-api")
	putFile(t, project, "README.md", "A harbor.\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=dev", "-c", "user.email=dev@example.com", "commit", "-q", "-m", "Start"}} {
		said, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", project}, args...)...).CombinedOutput()
		require.NoError(t, err, string(said))
	}
	putFile(t, home, ".claude/skills/release-notes/SKILL.md", "---\nname: release-notes\ndescription: Write release notes\n---\nStart each line about a change with the word Changed and a colon.\n")

	putFile(t, home, ".claude/skills/style/SKILL.md", "---\nname: style\ndescription: Write short sentences\n---\nWrite short sentences.\n")

	data := filepath.Join(home, ".continua")
	facts, err := samplekit.WriteFacts(data, samplekit.Options{End: time.Now()})
	require.NoError(t, err)
	require.NoError(t, filepath.WalkDir(filepath.Join(data, "claude"), func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		return os.WriteFile(name, bytes.ReplaceAll(text, []byte(facts.Folder), []byte(project)), 0o600)
	}))
	path := importHistory(t, data)
	server, err := mcpserver.New(&mcpserver.Options{ConsoleURL: consoleURL, Coding: &mcpserver.Coding{
		Path: path, Folder: project, Places: agentsetup.Places{ClaudeFolder: filepath.Join(home, ".claude")},
	}})
	require.NoError(t, err)
	c := &codingClient{ClientSession: connect(t, server)}
	const tool = "coding_skill_test"

	none := c.ask(t, tool, nil)
	assert.Empty(t, list(none, "tests"))
	assert.Contains(t, none["next"], "guide")
	guide := c.ask(t, tool, map[string]any{"guide": true})["guide"]
	assert.Contains(t, guide, "Call `coding_skill_test` with a `name`")
	assert.NotContains(t, guide, "%s")
	assert.NotContains(t, guide, "test.json")

	test := aSkillTest()
	saved := c.ask(t, tool, map[string]any{"name": "notes", "test": test})
	assert.Equal(t, true, saved["works"], saved["problem"])
	assert.Equal(t, "continua skills test notes", saved["command"])
	assert.Contains(t, saved["next"], "Never start it yourself")
	assert.Contains(t, saved["on_both_sides"], "the skill style")
	folder := filepath.Join(data, skillsuite.FolderName, "notes")
	assert.FileExists(t, filepath.Join(folder, skillsuite.FileName))

	test["tasks"].([]any)[0].(map[string]any)["wrong"] = map[string]any{"notes/0.md": "Changed: too good\n"}
	saved = c.ask(t, tool, map[string]any{"name": "notes", "test": test})
	assert.Equal(t, false, saved["works"])
	assert.Contains(t, saved["problem"], "note-0")
	assert.Nil(t, saved["command"])

	for says, args := range map[string]map[string]any{
		"needs a name":                 {"test": test},
		"not the name of a test":       {"name": "../notes", "test": test},
		"must be an object":            {"name": "notes", "test": []any{1}},
		"unknown field":                {"name": "notes", "test": map[string]any{"skil": "a"}},
		"the one that you work in":     {"name": "notes", "test": changedTest(test, "project", home)},
		"another test has the name":    {"name": "notes", "test": changedTest(test, "skill", "pdf")},
		"offset must not be negative":  {"offset": -1},
		"is not the name of a skill f": {"name": "notes", "test": changedTest(test, "skill", "../../x")},
	} {
		text, failed := c.call(t, tool, args)
		assert.True(t, failed, says)
		assert.Contains(t, text, says)
	}

	report, err := json.Marshal(skillsuite.Report{
		Skill: "release-notes", Model: "claude-opus-5-6", FinishedAt: time.Now(), Runs: 32, Versions: []string{"2.1.357"},
		Verdict: &skillsuite.Verdict{Word: verdict.CantTell, First: verdict.CantTell, PassedWith: 0.6, PassedWithout: 0.5, Low: -0.2, High: 0.4},
	})
	require.NoError(t, err)
	putFile(t, folder, "0123abcd/made-by-continua", "")
	putFile(t, folder, "0123abcd/result.json", string(report))
	// A test of another project is no business of this agent.
	elsewhere, err := json.Marshal(changedTest(test, "project", home))
	require.NoError(t, err)
	putFile(t, data, skillsuite.FolderName+"/other/"+skillsuite.FileName, string(elsewhere))
	known := list(c.ask(t, tool, nil), "tests")
	require.Len(t, known, 1)
	assert.Equal(t, []any{"notes", "release-notes", "invalid"}, []any{known[0]["name"], known[0]["skill"], known[0]["state"]})
	assert.Contains(t, known[0]["why"], "note-0", "what the last check found")
	assert.Nil(t, known[0]["command"])
	result := list(known[0], "results")[0]
	assert.Equal(t, "cant_tell", result["verdict"])
	assert.Contains(t, result["older"], "was changed after")
	assert.Len(t, list(c.ask(t, tool, map[string]any{"name": "release-notes"}), "tests"), 1)
	assert.Empty(t, list(c.ask(t, tool, map[string]any{"name": "pdf"}), "tests"))
}

func changedTest(test map[string]any, key string, value any) map[string]any {
	changed := map[string]any{key: value}
	for k, v := range test {
		if k != key {
			changed[k] = v
		}
	}
	return changed
}
