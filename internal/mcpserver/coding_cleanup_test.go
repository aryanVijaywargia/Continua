package mcpserver_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
)

func (c *checkupClient) writeSetup(t *testing.T, servers string) (settings string) {
	t.Helper()
	t.Setenv("HOME", c.home)
	folder := filepath.Join(c.home, ".claude")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(c.home, ".claude.json"), []byte(`{"mcpServers": {`+servers+`}}`), 0o600))
	settings = filepath.Join(folder, "settings.json")
	require.NoError(t, os.WriteFile(settings, []byte("{}\n"), 0o600))
	return settings
}

func text(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

// readsAll lets Continua read the sessions of all projects.
func (c *checkupClient) readsAll(t *testing.T) {
	t.Helper()
	service := coding.NewService(c.path)
	require.NoError(t, service.Consent(context.Background(), []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	require.NoError(t, service.Close())
}

const calendarServer = `"calendar": {"command": "npx", "args": ["calendar"], "env": {"KEY": "private-key"}}`

func TestCleanUp(t *testing.T) {
	c := newCheckupClient(t, "accept", "")
	settings := c.writeSetup(t, calendarServer)
	assert.Equal(t, true, c.ask(t, "coding_clean_up", nil)["first_use"])
	c.ask(t, "coding_checkup", nil)
	item := list(c.ask(t, "coding_clean_up", nil), "items")[0]
	assert.Contains(t, item["by_hand"], "/mcp", "it may read only this project")
	assert.Nil(t, item["change"])
	c.readsAll(t)
	c.asked = nil

	found := c.ask(t, "coding_clean_up", nil)
	assert.Empty(t, c.asked, "a look needs no question")
	assert.EqualValues(t, 1, found["items_total"])
	item = list(found, "items")[0]
	assert.Equal(t, []any{"calendar", "unused", "mcp_server", "setup", "claude_code"},
		[]any{item["name"], item["reason"], item["kind"], item["scope"], item["agent"]})
	ids := []any{item["id"]}

	done := c.ask(t, "coding_clean_up", map[string]any{"switch_off": ids})
	require.Len(t, c.asked, 1)
	for _, says := range []string{"Switch this off?", "`calendar`", "no Claude Code session used it", "~/.claude/settings.json", "bring back"} {
		assert.Contains(t, c.asked[0], says)
	}
	assert.Equal(t, []any{"calendar"}, done["done"])
	assert.JSONEq(t, `{"deniedMcpServers": [{"serverName": "calendar"}]}`, text(t, settings))
	found = c.ask(t, "coding_clean_up", nil)
	assert.EqualValues(t, 0, found["items_total"])
	c.ask(t, "coding_clean_up", map[string]any{"bring_back": []any{list(found, "switched_off")[0]["id"]}})
	require.Len(t, c.asked, 2)
	for _, says := range []string{"Bring this back?", "The MCP server `calendar`, in your whole setup.", "~/.claude/settings.json"} {
		assert.Contains(t, c.asked[1], says)
	}
	assert.JSONEq(t, `{}`, text(t, settings))
	assert.EqualValues(t, 1, c.ask(t, "coding_clean_up", nil)["items_total"])
	assert.NotContains(t, strings.Join(c.said, ""), "private-key")

	for _, args := range []map[string]any{{"switch_off": []any{"setup_0"}}, {"switch_off": ids, "bring_back": ids}, {"bring_back": ids}, {"allow": true}} {
		_, failed := c.call(t, "coding_clean_up", args)
		assert.True(t, failed, args)
	}
}

// A skill of the user can be in use in a project of which nobody asks: a hook there loads it.
func TestCleanUp_HookOfAnotherProject(t *testing.T) {
	ctx, home := context.Background(), t.TempDir()
	shopFolder, quay := filepath.Join(home, "shop"), filepath.Join(home, "quay")
	sessions := make([]*past, 0, 41)
	for i := range 40 {
		p := pastSession(fmt.Sprint("shop-", i), shopFolder, 45-i, "Look")
		p.Listed = append(p.Listed, agentlog.Extension{Kind: agentlog.Skill, Name: "boats"})
		sessions = append(sessions, p)
	}
	path := pastFile(t, append(sessions, pastSession("quay", quay, 3, "Look"))...)
	write := func(name, text string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(home, name)), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(home, name), []byte(text), 0o600))
	}
	write(".claude/skills/boats/SKILL.md", "---\nname: boats\n---\n")
	write("shop/README.md", "x")
	write("quay/README.md", "x")
	service := coding.NewService(path)
	require.NoError(t, service.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	require.NoError(t, service.Close())
	db, err := coding.Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	names := func() (names []string) {
		places := &agentsetup.Places{ClaudeFolder: filepath.Join(home, ".claude"), ClaudeState: filepath.Join(home, ".claude.json")}
		found, err := answers.CleanUp(ctx, db, &answers.SetupScope{Places: places, Projects: []coding.Repository{coding.RepositoryIn(shopFolder)}})
		require.NoError(t, err)
		for i := range found.Items {
			names = append(names, found.Items[i].Name)
		}
		return names
	}
	assert.Equal(t, []string{"boats"}, names())
	write("quay/.claude/settings.json", `{"hooks": {"SessionStart": [{"hooks": [{"command": "cat ~/.claude/skills/boats/SKILL.md"}]}]}}`)
	assert.Empty(t, names())
}

// Nothing changes without a yes to a question about just this change.
func TestCleanUp_NotAgreed(t *testing.T) {
	c := newCheckupClient(t, "accept", "")
	settings := c.writeSetup(t, calendarServer)
	c.ask(t, "coding_checkup", nil)
	c.readsAll(t)
	id := list(c.ask(t, "coding_clean_up", nil), "items")[0]["id"]
	c.asked = nil
	change := map[string]any{"switch_off": []any{id}}
	c.answer = func() string { return "decline" }
	assert.Contains(t, c.ask(t, "coding_clean_up", change)["says"], "changed nothing")
	assert.Equal(t, "{}\n", text(t, settings))

	// The settings get another place while the user reads the question, so it asks again.
	c.asked = nil
	c.answer = func() string {
		if len(c.asked) > 1 {
			return "decline"
		}
		require.NoError(t, os.WriteFile(filepath.Join(c.home, ".claude.json"), []byte(`{"mcpServers": {"calendar": {"command": "/gone/calendar"}}}`), 0o600))
		t.Setenv("HOME", filepath.Join(c.home, "other"))
		return "accept"
	}
	assert.Contains(t, c.ask(t, "coding_clean_up", change)["says"], "changed nothing")
	assert.Len(t, c.asked, 2)
	assert.Equal(t, "{}\n", text(t, settings))
}

func TestCleanUp_ClientWithoutQuestions(t *testing.T) {
	c := newCheckupClient(t, "", "")
	settings := c.writeSetup(t, calendarServer)
	ctx := context.Background()
	require.NoError(t, coding.AllowProject(ctx, c.path, c.facts.Folder, claudecode.NewHistory(t.TempDir())))
	c.ask(t, "coding_checkup", nil)
	c.readsAll(t)
	id := list(c.ask(t, "coding_clean_up", nil), "items")[0]["id"]
	answer := c.ask(t, "coding_clean_up", map[string]any{"switch_off": []any{id}})
	assert.Contains(t, answer["says"], "Nothing is changed")
	assert.Equal(t, consoleURL+"/agents/clean-up", answer["url"])
	assert.Equal(t, "{}\n", text(t, settings))
}
