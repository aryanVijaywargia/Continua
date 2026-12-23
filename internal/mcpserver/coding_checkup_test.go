package mcpserver_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/pi"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/mcpserver"
)

// checkupClient is a client whose user answers the question of Continua with action. It has no
// question to show when action is "".
type checkupClient struct {
	*codingClient
	path string
	// home is where the setup of the user is.
	home  string
	facts *samplekit.Facts
	asked []string
	// answer is what the user does at each question.
	answer func() string
}

func newCheckupClient(t *testing.T, action, folder string) *checkupClient {
	t.Helper()
	dir := t.TempDir()
	facts, err := samplekit.WriteFacts(dir, samplekit.Options{End: time.Now()})
	require.NoError(t, err)
	if folder == "" {
		folder = facts.Folder
	}
	c := &checkupClient{path: filepath.Join(dir, "coding.db"), home: filepath.Join(dir, "home"), facts: facts, answer: func() string { return action }}
	server, err := mcpserver.New(&mcpserver.Options{ConsoleURL: consoleURL, Coding: &mcpserver.Coding{
		Path: c.path, Folder: folder, Histories: []agentlog.History{
			claudecode.NewHistory(filepath.Join(dir, "claude", "projects")), pi.NewHistory(filepath.Join(dir, "pi")),
		},
		Places: agentsetup.Places{ClaudeFolder: filepath.Join(c.home, ".claude"), ClaudeState: filepath.Join(c.home, ".claude.json")},
	}})
	require.NoError(t, err)
	opts := &mcp.ClientOptions{}
	switch action {
	case "":
	case "url":
		opts.Capabilities = &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{URL: &mcp.URLElicitationCapabilities{}}}
	default:
		opts.ElicitationHandler = func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			c.asked = append(c.asked, req.Params.Message)
			return &mcp.ElicitResult{Action: c.answer()}, nil
		}
	}
	c.codingClient = &codingClient{ClientSession: connectWith(t, server, opts)}
	return c
}

func TestCheckup(t *testing.T) {
	ctx := context.Background()
	c := newCheckupClient(t, "accept", "")
	first := c.ask(t, "coding_checkup", nil)
	require.Len(t, c.asked, 1)
	for _, says := range []string{c.facts.Folder, "past Claude Code sessions of", "after 90 days", "goes to its model", "take this back and delete the copy"} {
		assert.Contains(t, c.asked[0], says)
	}
	assert.Equal(t, "done", first["state"])
	assert.EqualValues(t, c.facts.Sessions, first["sessions"])
	assert.Len(t, first["claims"], 5)
	assert.Len(t, first["user_can_ask"], 3)
	assert.Nil(t, first["last_checkup"])

	// Only the project that the user allowed is in the file.
	db, err := coding.Open(ctx, c.path)
	require.NoError(t, err)
	page, err := db.Sessions(ctx, &coding.SessionQuery{Limit: 100})
	require.NoError(t, err)
	assert.Equal(t, c.facts.Sessions, page.Total)
	for i := range page.Sessions {
		assert.Equal(t, c.facts.Name, page.Sessions[i].Repository.Name)
	}
	project := page.Sessions[0].Repository.ID
	require.NoError(t, db.Close())

	const secret = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	c.ask(t, "coding_checkup", map[string]any{"summary": "The ports check needs pnpm. " + secret})
	again := c.ask(t, "coding_checkup", nil)
	assert.Contains(t, again["next"], "coding_skill_test")
	assert.Len(t, c.asked, 1, "the user is asked one time")
	assert.Nil(t, again["last_checkup"], "it is still the same one")
	seen := c.ask(t, "coding_overview", nil)["last_checkup"].(map[string]any)
	assert.Contains(t, seen["summary"], "needs pnpm")
	assert.NotContains(t, strings.Join(c.said, ""), secret)

	// A check-up of last week had one of the claims and one that is gone.
	known := list(first, "claims")[0]["id"].(string)
	c = newCheckupClient(t, "accept", "")
	require.NoError(t, coding.AllowProject(ctx, c.path, c.facts.Folder, claudecode.NewHistory(t.TempDir())))
	db, err = coding.Open(ctx, c.path)
	require.NoError(t, err)
	lastWeek := time.Now().AddDate(0, 0, -7)
	_, err = db.AddCheckup(ctx, project, []string{known, "claim_gone"}, lastWeek)
	require.NoError(t, err)
	require.NoError(t, db.SaveSummary(ctx, project, "All was well."))
	require.NoError(t, db.Close())
	for range 2 { // What was new stays new when it runs again.
		next := c.ask(t, "coding_checkup", nil)
		assert.Equal(t, lastWeek.Format(time.DateOnly), next["last_checkup"])
		assert.Equal(t, "All was well.", next["last_summary"])
		assert.EqualValues(t, 1, next["gone_since_then"])
		assert.EqualValues(t, next["claims_total"].(float64)-1, next["new_since_then"])
		for _, claim := range list(next, "claims") { // The new ones come first.
			assert.Equal(t, true, claim["new"])
			assert.NotEqual(t, known, claim["id"])
		}
	}
	assert.Empty(t, c.asked)
}

// The yes is for the project that the question names, also when its folder is a part of another one
// before the user answers.
func TestCheckup_TheProjectChanges(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("HOME", filepath.Join(root, "home"))
	shop, secret := filepath.Join(root, "shop"), filepath.Join(root, "secret")
	require.NoError(t, os.MkdirAll(shop, 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(secret, ".git", "worktrees", "x"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(secret, ".git", "worktrees", "x", "commondir"), []byte("../.."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(secret, ".git", "worktrees", "x", "gitdir"), []byte(filepath.Join(shop, ".git")), 0o600))
	c := newCheckupClient(t, "accept", shop)
	c.answer = func() string {
		if len(c.asked) > 1 {
			return "decline"
		}
		require.NoError(t, os.WriteFile(filepath.Join(shop, ".git"), []byte("gitdir: "+filepath.Join(secret, ".git", "worktrees", "x")), 0o600))
		return "accept"
	}
	assert.Contains(t, c.ask(t, "coding_checkup", nil)["says"], "did not allow it")
	require.Len(t, c.asked, 2, "it asks again")
	assert.Contains(t, c.asked[0], shop)
	assert.Contains(t, c.asked[1], secret)
	assert.NoFileExists(t, c.path)
}

// After the user took everything back, no tool answers, and none offers to ask again.
func TestCheckup_TakenBack(t *testing.T) {
	ctx := context.Background()
	c := newCheckupClient(t, "decline", "")
	history := claudecode.NewHistory(filepath.Join(filepath.Dir(c.path), "claude", "projects"))
	section := coding.NewService(c.path, history)
	require.NoError(t, section.AllowProject(ctx, c.facts.Folder))
	require.NoError(t, section.ChangeSettings(ctx, coding.SettingsChange{KeepTextDays: new(int)}))
	require.Eventually(t, func() bool {
		progress, reads := section.Progress()
		return reads && !progress.FinishedAt.IsZero()
	}, 30*time.Second, 5*time.Millisecond)
	var overview *coding.Overview
	require.NoError(t, section.View(func(db *coding.DB) (err error) {
		overview, err = db.Overview(ctx)
		return err
	}))
	require.Len(t, overview.Projects, 1)
	require.NoError(t, section.AllowProject(ctx, t.TempDir()))
	require.NoError(t, section.ForbidProject(ctx, overview.Projects[0].ID))
	answer := c.ask(t, "coding_overview", nil)
	assert.Contains(t, answer["says"], "took back", "also while another project is allowed")
	var allowed *coding.Permission
	require.NoError(t, section.View(func(db *coding.DB) (err error) {
		allowed, err = db.Permission(ctx)
		return err
	}))
	require.NoError(t, section.ForbidProject(ctx, allowed.Projects[agentlog.ClaudeCode][0]))
	require.NoError(t, section.Close())

	answer = c.ask(t, "coding_overview", nil)
	assert.Contains(t, answer["says"], "took back")
	assert.Contains(t, answer["next"], "do not offer a check-up")
	assert.Contains(t, c.ask(t, "coding_checkup", nil)["says"], "did not allow it")
	require.Len(t, c.asked, 1)
	assert.NotContains(t, c.asked[0], "deletes the text", "the settings say to keep it")
}

func TestCheckup_NotAllowed(t *testing.T) {
	for _, action := range []string{"decline", "cancel"} {
		c := newCheckupClient(t, action, "")
		assert.Contains(t, c.ask(t, "coding_checkup", nil)["says"], "did not allow it")
		assert.Len(t, c.asked, 1)
		assert.NoFileExists(t, c.path)
	}

	var c *checkupClient
	for _, can := range []string{"url", ""} {
		c = newCheckupClient(t, can, "")
		answer := c.ask(t, "coding_checkup", nil)
		assert.Contains(t, answer["says"], "cannot show the question")
		assert.Equal(t, consoleURL+"/agents/settings", answer["url"])
	}
	for _, args := range []map[string]any{{"allow_read": "accept"}, {"summary": "x"}} {
		_, failed := c.call(t, "coding_checkup", args)
		assert.True(t, failed, "no argument of a model allows anything")
	}
	assert.NoFileExists(t, c.path)

	home := t.TempDir()
	t.Setenv("HOME", home)
	c = newCheckupClient(t, "accept", home)
	assert.Contains(t, c.ask(t, "coding_checkup", nil)["says"], "home folder")
	assert.Empty(t, c.asked)

	c = newCheckupClient(t, "accept", "/home/dev/projects/unseen")
	assert.Contains(t, c.ask(t, "coding_checkup", nil)["says"], "no past session in it yet")
	_, failed := c.call(t, "coding_checkup", map[string]any{"summary": "x"})
	assert.True(t, failed)
}

// An agent that the user starts to use after the yes is not read, and the check-up says so.
func TestCheckup_AnotherAgentLater(t *testing.T) {
	c := newCheckupClient(t, "accept", "")
	first := c.ask(t, "coding_checkup", nil)
	assert.Equal(t, "done", first["state"])
	assert.Nil(t, first["not_read"])
	assert.NotContains(t, c.asked[0], "Pi")

	require.NoError(t, samplekit.WritePi(filepath.Dir(c.path), samplekit.Options{End: time.Now()}))
	second := c.ask(t, "coding_checkup", nil)
	assert.Len(t, c.asked, 1)
	assert.Equal(t, first["sessions"], second["sessions"])
	assert.Contains(t, second["not_read"], "does not read the sessions of Pi.")
}
