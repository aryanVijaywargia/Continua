package answers

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

type madeUpSetup struct {
	root, project string
	places        agentsetup.Places
}

func (s *madeUpSetup) write(t *testing.T, name, text string) {
	t.Helper()
	path := filepath.Join(s.root, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func (s *madeUpSetup) read(t *testing.T, name string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(s.root, name))
	require.NoError(t, err)
	return string(text)
}

const madeUpRules = `# Rules

- Run the linter before each commit, please, always.
- Use tabs in Go files and spaces in the web files.
- Run the linter before each commit, please, always!
- Use tabs in Go files and spaces in the web files.
- Start the server with ` + "`make serve`" + `.
`

func newMadeUpSetup(t *testing.T) *madeUpSetup {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("HOME", root)
	s := &madeUpSetup{root: root, project: filepath.Join(root, "harbor"), places: agentsetup.Places{
		ClaudeFolder: filepath.Join(root, ".claude"), ClaudeState: filepath.Join(root, ".claude.json"),
		CodexFolder: filepath.Join(root, ".codex"), SharedSkills: filepath.Join(root, ".agents", "skills"),
	}}
	s.write(t, ".claude/settings.json", "{\n  \"env\": {\"KEY\": \"private-key\"}\n}\n")
	s.write(t, ".claude.json", `{"mcpServers": {"calendar": {"command": "npx", "args": ["calendar"]},
		"calendar-2": {"command": "npx", "args": ["calendar"]},
		"notes": {"command": "npx", "args": ["notes"], "env": {"TOKEN": "private-token"}}, "notes-2": {"command": "npx", "args": ["notes"], "env": {"TOKEN": "private-token"}},
		"db": {"command": "/gone/db"}}}`)
	s.write(t, "harbor/.claude/skills/pdf-forms/SKILL.md", "---\nname: pdf-forms\ndescription: Fills forms\n---\n")
	s.write(t, "harbor/.claude/skills/tide-tables/SKILL.md", "---\nname: tide-tables\ndescription: Used\n---\n")
	s.write(t, "harbor/Makefile", "test:\n\tgo test ./...\n")
	s.write(t, "harbor/CLAUDE.md", madeUpRules)
	out, err := exec.Command("git", "-C", s.project, "init", "-q").CombinedOutput()
	require.NoError(t, err, string(out))
	return s
}

// openAllowed returns the facts, of which Continua may read all sessions, or only those of the project
// with the facts.
func openAllowed(t *testing.T, all bool) (*coding.DB, *samplekit.Facts) {
	t.Helper()
	ctx, dir := context.Background(), t.TempDir()
	db, facts := openFactsIn(t, dir)
	service := coding.NewService(filepath.Join(dir, "coding.db"), claudecode.NewHistory(t.TempDir()))
	if all {
		require.NoError(t, service.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	} else {
		require.NoError(t, service.AllowProject(ctx, facts.Folder))
	}
	require.NoError(t, service.Close())
	return db, facts
}

func harborIn(folder, stored string) []coding.Repository {
	return []coding.Repository{{ID: coding.RepositoryIn(stored).ID, Name: "harbor", Path: folder}}
}

func shownItems(items []SetupItem) (shown []string) {
	for i := range items {
		item := &items[i]
		shown = append(shown, fmt.Sprintf("%s %s %s: %s | %s%s", item.Reason, item.Kind, item.Project.Name, item.Says, item.Change, item.ByHand))
	}
	return shown
}

func TestCleanUp(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	look := func() *Cleaning {
		c, err := CleanUp(ctx, db, scope)
		require.NoError(t, err)
		return c
	}
	change := func(action SetupAction, ids ...string) {
		t.Helper()
		results, err := ChangeSetup(ctx, db, scope, action, ids)
		require.NoError(t, err)
		require.Len(t, results, len(ids))
		for _, result := range results {
			require.Empty(t, result.Problem, result.Name)
			require.NotEmpty(t, result.Name)
		}
	}
	const (
		inUser  = "Continua switches it off in `~/.claude/settings.json`. The server stays set up, and new sessions in all your projects start without it. A server with the same name in any other project is off then too."
		inRules = "Continua takes the rule out of `~/harbor/CLAUDE.md` and keeps it to bring it back. The file belongs to the repository, so Git shows the change."
	)
	first := look()
	assert.ElementsMatch(t, []string{
		"unused mcp_server : The MCP server `calendar` was there in 30 sessions in all your projects over 46 days, and no Claude Code session used it. | " + inUser,
		"unused skill harbor: The skill `pdf-forms` was there in 24 sessions over 46 days, and no Claude Code session used it. | Continua switches it off in `~/harbor/.claude/settings.local.json`. The files of the skill stay, and new sessions start without it.",
		"double mcp_server : The MCP server `notes-2` is the same server as `notes`: both start the same program or have the same address. | " + inUser,
		"missing mcp_server : The MCP server `db` cannot start: its program `/gone/db` is not there any more. | " + inUser,
		"double rule harbor: The rule “Run the linter before each commit, please, always!” is in line 5 of CLAUDE.md and also in line 3 of CLAUDE.md, so the agent reads it two times. | " + inRules,
		"double rule harbor: The rule “Use tabs in Go files and spaces in the web files.” is in line 6 of CLAUDE.md and also in line 4 of CLAUDE.md, so the agent reads it two times. | " + inRules,
		"old_rule rule harbor: The rule “Start the server with `make serve`.” in line 7 of CLAUDE.md names `make serve`, which this project does not have any more. | " + inRules + " If the rule still matters, ask your agent to correct it instead.",
	}, shownItems(first.Items))
	assert.Empty(t, first.Done)
	files := []string{".claude/settings.json", ".claude.json", "harbor/CLAUDE.md"}
	before := map[string]string{}
	for _, file := range files {
		before[file] = s.read(t, file)
	}

	// One yes for all of them, also for rules that are beside each other.
	ids := make([]string, 0, len(first.Items))
	for i := range first.Items {
		ids = append(ids, first.Items[i].ID)
	}
	change(SwitchOff, ids...)
	after := look()
	assert.Empty(t, after.Items)
	assert.Len(t, after.Done, len(ids))
	assert.JSONEq(t, `{"env": {"KEY": "private-key"}, "deniedMcpServers": [{"serverName": "calendar"}, {"serverName": "notes-2"}, {"serverName": "db"}]}`,
		s.read(t, ".claude/settings.json"))
	assert.JSONEq(t, `{"skillOverrides": {"pdf-forms": "off"}}`, s.read(t, "harbor/.claude/settings.local.json"))
	assert.Equal(t, "# Rules\n\n- Run the linter before each commit, please, always.\n- Use tabs in Go files and spaces in the web files.\n", s.read(t, "harbor/CLAUDE.md"))
	assert.Equal(t, before[".claude.json"], s.read(t, ".claude.json"))

	// The habit is answered, so it is no suggestion.
	claims, err := Claims(ctx, db, scope, &coding.Filter{}, string(coding.HabitUnused))
	require.NoError(t, err)
	assert.Empty(t, claims)
	// What Continua keeps to undo it has nothing else of the files.
	changes, err := db.SetupChanges(ctx)
	require.NoError(t, err)
	assert.NotContains(t, fmt.Sprintf("%+v", changes), "private")

	// All comes back, the last first, and the files are as they were.
	ids = make([]string, 0, len(after.Done))
	for i := range after.Done {
		ids = append(ids, after.Done[i].ID)
	}
	change(BringBack, ids...)
	assert.Equal(t, shownItems(first.Items), shownItems(look().Items))
	for _, file := range files {
		assert.Equal(t, before[file], s.read(t, file), file)
	}
	assert.NoFileExists(t, filepath.Join(s.project, ".claude", "settings.local.json"))
	claims, err = Claims(ctx, db, scope, &coding.Filter{}, string(coding.HabitUnused))
	require.NoError(t, err)
	assert.Len(t, claims, 2)

	// What the user keeps is no suggestion, until they want to see it again.
	kept := first.Items[0].ID
	change(Keep, kept)
	now := look()
	assert.Len(t, now.Items, len(first.Items)-1)
	require.Len(t, now.Done, 1)
	assert.Equal(t, coding.SetupKept, now.Done[0].State)
	change(BringBack, now.Done[0].ID)
	assert.Len(t, look().Items, len(first.Items))
}

// A hook can put the text of a skill into a session, and then no history shows a use of it.
func TestCleanUp_SkillOfAHook(t *testing.T) {
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	hasSkill := func() bool {
		c, err := CleanUp(context.Background(), db, scope)
		require.NoError(t, err)
		has := slices.ContainsFunc(c.Items, func(item SetupItem) bool { return item.Name == "pdf-forms" })
		claims, err := Claims(context.Background(), db, scope, &coding.Filter{}, string(coding.HabitUnused))
		require.NoError(t, err)
		assert.Equal(t, has, slices.ContainsFunc(claims, func(c Claim) bool { return c.Extension.Name == "pdf-forms" }))
		return has
	}
	require.True(t, hasSkill())
	s.write(t, "harbor/.claude/settings.json", `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "node $CLAUDE_PROJECT_DIR/.claude/hooks/prompt.js"}]}]}}`)
	s.write(t, "harbor/.claude/hooks/prompt.js", "const rules = require('../skills/skill-rules.json')\n")
	require.True(t, hasSkill())
	s.write(t, "harbor/.claude/skills/skill-rules.json", `{"pdf-forms": {"words": ["form"]}}`)
	assert.False(t, hasSkill())
}

// Something that the user switched on again themselves is no switched-off thing any more, and one
// that Continua cannot change says why.
func TestCleanUp_ChangedSince(t *testing.T) {
	ctx := context.Background()
	db, _ := openAllowed(t, true)
	s := newMadeUpSetup(t)
	scope := &SetupScope{Places: &s.places}
	do := func(action SetupAction, id string) SetupResult {
		results, err := ChangeSetup(ctx, db, scope, action, []string{id})
		require.NoError(t, err)
		return results[0]
	}
	c, err := CleanUp(ctx, db, scope)
	require.NoError(t, err)
	require.Len(t, c.Items, 3)
	assert.Equal(t, []string{"db", "notes-2", "calendar"}, []string{c.Items[0].Name, c.Items[1].Name, c.Items[2].Name})
	calendar := c.Items[2].ID
	require.Empty(t, do(SwitchOff, calendar).Problem)
	assert.Equal(t, "It is not there any more. Look again.", do(SwitchOff, calendar).Problem)
	s.write(t, ".claude/settings.json", "{}")
	c, err = CleanUp(ctx, db, scope)
	require.NoError(t, err)
	assert.Empty(t, c.Done)
	assert.Equal(t, calendar, c.Items[2].ID)

	s.write(t, ".claude/settings.json", "{ // a comment\n}")
	c, err = CleanUp(ctx, db, scope)
	require.NoError(t, err)
	assert.Equal(t, "Switch it off in the settings of Claude Code, because Continua cannot change that file safely.", c.Items[2].ByHand)
	assert.Equal(t, "Continua does not change the file that has it.", do(SwitchOff, calendar).Problem)
	assert.Equal(t, "{ // a comment\n}", s.read(t, ".claude/settings.json"))
}

// When Continua may read only one project, it does not know what the others use.
func TestCleanUp_OneProject(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, false)
	s := newMadeUpSetup(t)
	s.write(t, ".claude/skills/pdf-forms/SKILL.md", "---\nname: pdf-forms\ndescription: Fills forms\n---\n")
	require.NoError(t, os.RemoveAll(filepath.Join(s.project, ".claude")))
	s.write(t, "harbor/CLAUDE.md", "")
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	c, err := CleanUp(ctx, db, scope)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"unused mcp_server : The MCP server `calendar` was there in 30 sessions in all your projects over 46 days, and no Claude Code session used it. | " +
			"Type /mcp in Claude Code to switch it off in one project. Continua does not switch it off everywhere, because it may not read the sessions of your other projects.",
		"unused skill harbor: The skill `pdf-forms` was there in 24 sessions over 46 days, and no Claude Code session used it. | Continua switches it off in `~/harbor/.claude/settings.local.json`. " +
			"The files of the skill stay, and new sessions start without it. It stays on in your other projects, because Continua does not know if they use it.",
	}, shownItems(c.Items)[2:])
	results, err := ChangeSetup(ctx, db, scope, SwitchOff, []string{c.Items[3].ID})
	require.NoError(t, err)
	require.Empty(t, results[0].Problem)
	assert.JSONEq(t, `{"skillOverrides": {"pdf-forms": "off"}}`, s.read(t, "harbor/.claude/settings.local.json"))
	c, err = CleanUp(ctx, db, scope)
	require.NoError(t, err)
	assert.Len(t, c.Items, 3)
	require.Len(t, c.Done, 1)
	assert.Equal(t, "harbor", c.Done[0].Project.Name)

	// Another project does not see it, and the page still can bring it back.
	none := &SetupScope{Places: &s.places}
	c, err = CleanUp(ctx, db, none)
	require.NoError(t, err)
	assert.Empty(t, c.Done)
	none.Others, none.Reading = true, true
	c, err = CleanUp(ctx, db, none)
	require.NoError(t, err)
	require.Len(t, c.Done, 1)
	assert.Equal(t, coding.RepositoryIn(s.project), c.Done[0].Project)
	assert.False(t, slices.ContainsFunc(c.Items, func(item SetupItem) bool { return item.Reason == SetupUnused }), "not all is read")
	require.NoError(t, os.RemoveAll(s.root))
	results, err = ChangeSetup(ctx, db, none, BringBack, []string{c.Done[0].ID})
	require.NoError(t, err)
	assert.Empty(t, results[0].Problem)
}

// The same rule three times has two items, and each one comes back to its place, in any order.
func TestCleanUp_EqualRules(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	const rule = "- Run the linter before each commit, please, always.\n"
	const text = "# A\n\n" + rule + "- b\n" + rule + "- c\n" + rule + "- d"
	s.write(t, "harbor/CLAUDE.md", text)
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	rules := func() (ids []string, done []SetupItem) {
		c, err := CleanUp(ctx, db, scope)
		require.NoError(t, err)
		for i := range c.Items {
			if c.Items[i].Kind == KindRule {
				ids = append(ids, c.Items[i].ID)
			}
		}
		return ids, c.Done
	}
	change := func(action SetupAction, ids ...string) (changes []string) {
		results, err := ChangeSetup(ctx, db, scope, action, ids)
		require.NoError(t, err)
		for _, result := range results {
			require.Empty(t, result.Problem)
			changes = append(changes, result.Change)
		}
		return changes
	}
	for _, order := range [][2]int{{0, 1}, {1, 0}} {
		ids, _ := rules()
		require.Len(t, ids, 2)
		changes := change(SwitchOff, ids[0], ids[1], ids[0])
		require.Len(t, changes, 2, "one time for each id")
		assert.Equal(t, "# A\n\n"+rule+"- b\n- c\n- d", s.read(t, "harbor/CLAUDE.md"))
		change(BringBack, changes[order[0]])
		change(BringBack, changes[order[1]])
		assert.Equal(t, text, s.read(t, "harbor/CLAUDE.md"))
		_, done := rules()
		assert.Empty(t, done)
	}
	// One after the other, where the second has the id that the first one had.
	ids, _ := rules()
	once := ids[0]
	first := change(SwitchOff, once)
	ids, _ = rules()
	require.Len(t, ids, 1)
	stale, err := ChangeSetup(ctx, db, scope, SwitchOff, []string{once})
	require.NoError(t, err)
	assert.NotEmpty(t, stale[0].Problem, "a second click takes no other rule")
	second := change(SwitchOff, ids[0])
	_, done := rules()
	assert.Len(t, done, 2)
	change(BringBack, first[0])
	change(BringBack, second[0])
	assert.Equal(t, text, s.read(t, "harbor/CLAUDE.md"))

	// To keep the others takes no way back away.
	ids, _ = rules()
	first = change(SwitchOff, ids[0])
	ids, _ = rules()
	kept := change(Keep, ids[0])
	change(BringBack, first[0])
	assert.Equal(t, text, s.read(t, "harbor/CLAUDE.md"))
	change(BringBack, kept[0])

	ids, _ = rules()
	kept = change(Keep, ids...)
	assert.Equal(t, kept[0], kept[1], "one change for both")
	ids, _ = rules()
	assert.Empty(t, ids, "it is the same rule")
	change(BringBack, kept[0])
	ids, _ = rules()
	assert.Len(t, ids, 2)
}

// A rule can be a part of another one that went after it.
func TestCleanUp_RuleInRule(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	const list = "- Before you push a branch, do all of these things\n  - Read the diff one more time\n"
	const text = "# A\n\n" + list + "- b\n" + list + "  - Start `make serve`\n- d\n"
	s.write(t, "harbor/CLAUDE.md", text)
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	off := func() string {
		c, err := CleanUp(ctx, db, scope)
		require.NoError(t, err)
		at := slices.IndexFunc(c.Items, func(item SetupItem) bool { return item.Kind == KindRule })
		require.GreaterOrEqual(t, at, 0)
		results, err := ChangeSetup(ctx, db, scope, SwitchOff, []string{c.Items[at].ID})
		require.NoError(t, err)
		require.Empty(t, results[0].Problem)
		return results[0].Change
	}
	part, whole := off(), off()
	assert.Equal(t, "# A\n\n"+list+"- b\n- d\n", s.read(t, "harbor/CLAUDE.md"))
	results, err := ChangeSetup(ctx, db, scope, BringBack, []string{part})
	require.NoError(t, err)
	assert.Equal(t, "It is a part of another rule that is switched off too. Bring back that one first.", results[0].Problem)
	results, err = ChangeSetup(ctx, db, scope, BringBack, []string{part, whole})
	require.NoError(t, err)
	assert.Empty(t, results[0].Problem+results[1].Problem)
	assert.Equal(t, text, s.read(t, "harbor/CLAUDE.md"))
}

// Codex has the switch of a skill of one project in the file for all of them.
func TestCleanUp_CodexSkill(t *testing.T) {
	ctx := context.Background()
	db, _ := openAllowed(t, true)
	s := newMadeUpSetup(t)
	s.write(t, "harbor/.agents/skills/tides/SKILL.md", "---\nname: tides\ndescription: x\n---\n")
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, s.project)}
	setup := agentsetup.Read(&s.places, []string{s.project})
	at := slices.IndexFunc(setup.Items, func(item agentsetup.Item) bool { return item.Name == "tides" })
	c := cleaner{setup: setup, projects: map[string]coding.Repository{s.project: scope.Projects[0]}}
	added := c.add(&setup.Items[at], setup.Items[at].Off, SetupUnused, "", "")
	assert.Equal(t, "harbor", added.Project.Name)
	assert.Equal(t, "Continua switches it off in `~/.codex/config.toml`. The files of the skill stay, and new sessions start without it.", added.Change)
	_, err := db.SwitchOff(ctx, &added.change)
	require.NoError(t, err)
	done := func(scope *SetupScope) []SetupItem {
		c, err := CleanUp(ctx, db, scope)
		require.NoError(t, err)
		return c.Done
	}
	require.Len(t, done(scope), 1)
	assert.Empty(t, done(&SetupScope{Places: &s.places}), "no other project sees its name")
	s.write(t, ".codex/config.toml", "model = \"x\"\n")
	assert.Empty(t, done(scope), "the user switched it on again")
}

// Two requests at the same time make one change, and it can be undone.
func TestCleanUp_AtTheSameTime(t *testing.T) {
	ctx := context.Background()
	db, _ := openAllowed(t, true)
	s := newMadeUpSetup(t)
	scope := &SetupScope{Places: &s.places}
	before := s.read(t, ".claude/settings.json")
	c, err := CleanUp(ctx, db, scope)
	require.NoError(t, err)
	changes := make(chan string, 8)
	var all sync.WaitGroup
	for range cap(changes) {
		all.Go(func() {
			results, err := ChangeSetup(ctx, db, scope, SwitchOff, []string{c.Items[0].ID})
			if assert.NoError(t, err) && results[0].Problem == "" {
				changes <- results[0].Change
			}
		})
	}
	all.Wait()
	require.Len(t, changes, 1)
	stored, err := db.SetupChanges(ctx)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	change := <-changes
	results, err := ChangeSetup(ctx, db, scope, BringBack, []string{change, "change_99"})
	require.NoError(t, err)
	assert.Empty(t, results[0].Problem)
	assert.Equal(t, "Continua knows no such change. Look again.", results[1].Problem)
	results, err = ChangeSetup(ctx, db, scope, BringBack, []string{change})
	require.NoError(t, err)
	assert.Equal(t, "It is back already. Look again.", results[0].Problem)
	assert.Equal(t, before, s.read(t, ".claude/settings.json"))
}

// One that fails stops no other one.
func TestCleanUp_OneFails(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	c, err := CleanUp(ctx, db, scope)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(filepath.Join(s.project, "CLAUDE.md"), 0o400))
	ids := make([]string, len(c.Items))
	for i := range c.Items {
		ids[i] = c.Items[i].ID
	}
	results, err := ChangeSetup(ctx, db, scope, SwitchOff, ids)
	require.NoError(t, err)
	for i, result := range results {
		assert.Equal(t, c.Items[i].ID, result.ID)
		assert.Equal(t, c.Items[i].Kind == KindRule, result.Problem == "Continua may not write the file: permission denied.", result.Name)
	}
	c, err = CleanUp(ctx, db, scope)
	require.NoError(t, err)
	assert.Len(t, c.Done, 4)
}

// What no session uses is a claim only when CleanUp suggests to switch it off, for the same projects.
func TestClaims_UnusedIsWhatCanGo(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	about := func(setup *SetupScope, projects ...string) []string {
		claims, err := Claims(ctx, db, setup, &coding.Filter{Projects: projects}, string(coding.HabitUnused))
		require.NoError(t, err)
		names := make([]string, 0, len(claims))
		for i := range claims {
			names = append(names, claims[i].About())
			_, err := FindClaim(ctx, db, setup, claims[i].ID)
			require.NoError(t, err)
		}
		slices.Sort(names)
		return names
	}
	here := harborIn(s.project, facts.Folder)
	assert.Equal(t, []string{"calendar", "pdf-forms"}, about(&SetupScope{Places: &s.places, Projects: here}))
	assert.Equal(t, []string{"calendar"}, about(&SetupScope{Places: &s.places}), "the folder of the sessions is not on this machine")
	assert.Equal(t, []string{"calendar"}, about(&SetupScope{Places: &s.places}, here[0].ID))
	assert.Empty(t, about(nil), "nothing says what the user can switch off")
	assert.Empty(t, about(&SetupScope{Places: &s.places, Projects: here, Reading: true}), "a session that is not read yet can use it")

	// What the user keeps, also when they said so in a project that is not in the question.
	found, err := CleanUp(ctx, db, &SetupScope{Places: &s.places, Projects: here})
	require.NoError(t, err)
	at := slices.IndexFunc(found.Items, func(item SetupItem) bool { return item.Name == "calendar" })
	_, err = db.KeepSetup(ctx, &coding.SetupChange{Item: found.Items[at].ID, Agent: agentlog.ClaudeCode, Kind: found.Items[at].Kind, Name: "calendar", Project: "/home/dev/other"})
	require.NoError(t, err)
	assert.Equal(t, []string{"pdf-forms"}, about(&SetupScope{Places: &s.places, Projects: here, Others: true}))

	// A server that no file sets up, such as one of the Claude app, and one that is off already.
	s.write(t, ".claude.json", "{}")
	s.write(t, "harbor/.claude/settings.local.json", `{"skillOverrides": {"pdf-forms": "off"}}`)
	assert.Empty(t, about(&SetupScope{Places: &s.places, Projects: here}))
}
