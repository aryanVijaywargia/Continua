package answers

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/coding"
)

// A plugin goes only as a whole, and only when nothing of it was used.
func TestCleanUp_Plugins(t *testing.T) {
	ctx, dir, s := context.Background(), t.TempDir(), newMadeUpSetup(t)
	const connectorID = "1b2c3d4e-0000-4000-8000-0123456789ab"
	story := samplekit.Story{Folder: s.project}
	for i := range 25 {
		session := samplekit.StorySession{
			Name: fmt.Sprint(i), Before: time.Duration(25-i) * 48 * time.Hour,
			Skills: []string{
				"kit:icons: Draws icons", "kit:poster: Draws posters", "hooked:rules: Has a hook", "partly:used: Used", "partly:unused: Not used",
				"typed:unused: Not used", "app-skills:pdf: Comes with the app", "twice:one: In two plugins", "elsewhere:x: Only on in one project",
			},
			Tools: []string{"mcp__plugin_kit_board__list", "mcp__" + connectorID + "__find", "mcp__claude_ai_Calendar__list"},
			Turns: []samplekit.StoryTurn{{Prompt: "Look around.", Answer: "Done."}},
		}
		switch {
		case i < 21:
			session.Skills = append(session.Skills, "gone:one: Not there any more")
		case i == 21:
			session.Turns[0].Steps = []samplekit.StoryStep{{Tool: "Skill", Input: map[string]any{"skill": "partly:used"}, Output: "Launching skill: partly:used"}}
		case i == 22:
			session.Turns = append(session.Turns, samplekit.StoryTurn{
				Prompt: "<command-message>typed:go</command-message>\n<command-name>/typed:go</command-name>\n<command-args>now</command-args>", Answer: "Done.",
			})
		}
		story.Sessions = append(story.Sessions, session)
	}
	require.NoError(t, samplekit.WriteStories(dir, samplekit.Options{End: time.Now()}, story))
	db, err := coding.Open(ctx, filepath.Join(dir, "coding.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	_, err = db.ReadOnce(ctx, claudecode.NewHistory(filepath.Join(dir, "claude", "projects")))
	require.NoError(t, err)
	service := coding.NewService(filepath.Join(dir, "coding.db"), claudecode.NewHistory(t.TempDir()))
	require.NoError(t, service.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	require.NoError(t, service.Close())

	installed, enabled, offers := "", "", ""
	for _, key := range []string{"kit@shop", "hooked@shop", "partly@shop", "typed@shop", "gone@shop", "twice@shop", "twice@other", "elsewhere@shop"} {
		installed += fmt.Sprintf(`,%q: [{"scope": "user", "installPath": %q}]`, key, filepath.Join(s.root, "cache", key))
		if key != "elsewhere@shop" {
			enabled += fmt.Sprintf(`,%q: true`, key)
		}
		name, _, _ := strings.Cut(key, "@")
		s.write(t, "cache/"+key+"/.claude-plugin/plugin.json", fmt.Sprintf(`{"name": %q}`, name))
		offers += fmt.Sprintf(`,{"name": %q, "source": {"source": "github", "repo": "x/y"}}`, name)
	}
	for _, market := range []string{"shop", "other"} {
		s.write(t, ".claude/plugins/marketplaces/"+market+"/.claude-plugin/marketplace.json", `{"plugins": [`+offers[1:]+`]}`)
	}
	s.write(t, "cache/hooked@shop/hooks/hooks.json", `{"hooks": {}}`)
	s.write(t, "cache/typed@shop/commands/go.md", "Go.")
	s.write(t, ".claude/plugins/installed_plugins.json", `{"version": 2, "plugins": {`+installed[1:]+`}}`)
	const start = "{\n  \"enabledPlugins\": {"
	settings := start + enabled[1:] + "}\n}\n"
	s.write(t, ".claude/settings.json", settings)

	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, s.project)}
	look := func() (shown []string, unused []SetupItem) {
		c, err := CleanUp(ctx, db, scope)
		require.NoError(t, err)
		for i := range c.Items {
			if c.Items[i].Reason == SetupUnused {
				unused = append(unused, c.Items[i])
			}
		}
		return shownItems(unused), unused
	}
	shown, items := look()
	assert.Equal(t, []string{
		"unused mcp_server harbor: The MCP server `claude_ai_Calendar` was there in 25 sessions over 48 days, and no Claude Code session used it. | It comes from claude.ai. Type /mcp in Claude Code to switch it off.",
		"unused plugin : The plugin `elsewhere` was there in 25 sessions over 48 days with one skill, and no session used anything of it. | Type /plugin in Claude Code to switch it off.",
		"unused plugin : The plugin `kit` was there in 25 sessions over 48 days with 2 skills and one MCP server, and no session used anything of it. | Continua switches it off in `~/.claude/settings.json`. The plugin stays installed, and new sessions start without it, except in a project whose own settings switch it on.",
	}, shown)

	skills := func() (*SkillList, map[string]*SkillAdvice) {
		list, err := Skills(ctx, db, scope, &coding.Filter{}, time.Now())
		require.NoError(t, err)
		return list, skillsNamed(list)
	}
	_, byName := skills()
	assert.Equal(t, SkillFact{
		Kind: SkillUnused, Agent: agentlog.ClaudeCode, Says: items[2].Says,
		Do: "Switch the whole plugin off and see if you miss it. One click brings it back.",
	}, byName["kit:icons"].Facts[0])
	assert.True(t, byName["kit:poster"].CleanUp)
	assert.Equal(t, SkillTryWithout, byName["elsewhere:x"].Group)
	assert.False(t, byName["elsewhere:x"].CleanUp, "only the user can switch it off")
	assert.Equal(t, SkillNotOpened, byName["partly:unused"].Facts[0].Kind)
	assert.Equal(t, SkillInUse, byName["partly:used"].Facts[0].Kind)

	results, err := ChangeSetup(ctx, db, scope, SwitchOff, []string{items[2].ID})
	require.NoError(t, err)
	require.Empty(t, results[0].Problem)
	assert.Contains(t, s.read(t, ".claude/settings.json"), `"kit@shop": false`)
	list, byName := skills()
	assert.Subset(t, list.Off, []string{"kit:icons", "kit:poster"})
	assert.NotContains(t, byName, "kit:icons")
	shown, _ = look()
	assert.Len(t, shown, 2)
	results, err = ChangeSetup(ctx, db, scope, BringBack, []string{results[0].Change})
	require.NoError(t, err)
	require.Empty(t, results[0].Problem)
	assert.Equal(t, settings, s.read(t, ".claude/settings.json"))

	kept, err := ChangeSetup(ctx, db, scope, Keep, []string{items[2].ID})
	require.NoError(t, err)
	_, byName = skills()
	assert.Equal(t, SkillFine, byName["kit:icons"].Group)
	assert.Equal(t, "No session used the plugin `kit`, and you said that you keep it.", byName["kit:icons"].Facts[0].Says)
	_, err = ChangeSetup(ctx, db, scope, BringBack, []string{kept[0].Change})
	require.NoError(t, err)

	claims, err := Claims(ctx, db, scope, &coding.Filter{}, string(coding.HabitUnused))
	require.NoError(t, err)
	require.Len(t, claims, 1, "a suggestion is never about one part of a plugin, or about a name that nobody knows")
	assert.Contains(t, claims[0].Says, "claude_ai_Calendar")

	// Without the text of the prompts nobody knows which commands the user typed.
	hide := true
	err = db.ChangeSettings(ctx, coding.SettingsChange{HideText: &hide})
	require.NoError(t, err)
	shown, _ = look()
	assert.Len(t, shown, 3, "Claude Code lists all that these have")
	s.write(t, "cache/kit@shop/commands/old/secret.md", "x")
	shown, _ = look()
	assert.Len(t, shown, 2)
}
