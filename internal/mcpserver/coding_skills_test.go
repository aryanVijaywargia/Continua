package mcpserver_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/mcpserver"
)

func TestCodingSkills(t *testing.T) {
	path, facts := codingFile(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	for name, text := range map[string]string{
		"release-notes": "---\ndescription: Write release notes from the commits\n---\nRead [the style](references/style.md).\n",
		"pdf-forms":     "---\ndescription: Fill in PDF forms\n---\n",
		"new-one":       "---\ndescription: New\n---\n",
	} {
		folder := filepath.Join(home, ".claude", "skills", name)
		require.NoError(t, os.MkdirAll(folder, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte(text), 0o600))
	}
	server, err := mcpserver.New(&mcpserver.Options{ConsoleURL: consoleURL, Coding: &mcpserver.Coding{
		Path: path, Folder: facts.Folder, Places: agentsetup.Places{ClaudeFolder: filepath.Join(home, ".claude"), ClaudeState: filepath.Join(home, ".claude.json")},
	}})
	require.NoError(t, err)
	c := &codingClient{ClientSession: connect(t, server)}

	found := c.ask(t, "coding_skills", nil)
	groups := map[string]string{}
	for _, skill := range list(found, "skills") {
		groups[skill["name"].(string)] = skill["group"].(string)
	}
	assert.Equal(t, map[string]string{"release-notes": "fix", "pdf-forms": "try_without"}, groups)
	assert.Contains(t, found["fine"], "new-one")
	assert.Contains(t, found["url"], "/agents/skills")

	one := c.ask(t, "coding_skills", map[string]any{"name": "release-notes"})
	skill := list(one, "skills")[0]
	assert.Equal(t, []any{"~/.claude/skills/release-notes/SKILL.md"}, skill["files"])
	assert.Contains(t, skill["facts"].([]any)[0].(map[string]any)["says"], "`references/style.md`")
	assert.NotEmpty(t, skill["models"])
	text, failed := c.call(t, "coding_skills", map[string]any{"name": "unknown"})
	assert.True(t, failed)
	assert.Contains(t, text, "no skill")
	assert.NotContains(t, c.said[0]+c.said[1], "heliotrope", "it is of another project")
}
