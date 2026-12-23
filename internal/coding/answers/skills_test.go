package answers

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/coding"
)

// openSkills returns 30 sessions over 58 days in a project whose skills differ in what the user can do.
func openSkills(t *testing.T) (*coding.DB, *SetupScope, *madeUpSetup) {
	t.Helper()
	ctx, dir := context.Background(), t.TempDir()
	const folder = "/home/dev/harbor"
	story := samplekit.Story{Folder: folder}
	for i := range 30 {
		named := func(name, about string, isShown bool) string {
			if isShown {
				return name + ": " + about
			}
			return name
		}
		session := samplekit.StorySession{
			Name: fmt.Sprint(i), Before: time.Duration(2*i) * 24 * time.Hour,
			Skills: []string{
				"release: Makes a release", "pdf-forms: Fills forms", "rare: Moves the database", "started: Plans the week",
				named("lost", "Checks a contract", i >= 8), named("lost-too", "Checks", i >= 8), named("bare", "", false), named("wanted-short", "x", i >= 8),
			},
		}
		turn := samplekit.StoryTurn{Prompt: fmt.Sprintf("Do part %d", i), Answer: "Done."}
		open := func(skill string) {
			turn.Steps = append(turn.Steps, samplekit.StoryStep{Tool: "Skill", Input: map[string]any{"skill": skill}, Output: "Launching skill: " + skill, Took: time.Second})
		}
		switch {
		case i%3 == 0:
			open("release")
			turn.Steps = append(turn.Steps, samplekit.StoryStep{
				Tool: "Bash", Input: map[string]any{"command": "make notes"}, Output: "make: *** No rule to make target 'notes'.  Stop.", Took: time.Second, Failed: true,
			})
		case i == 20:
			open("rare")
			open("lost")
		case i == 10:
			open("wanted-short")
		case i == 4 || i == 5:
			turn.Prompt = "<command-message>started</command-message>\n<command-name>/started</command-name>"
		}
		session.Turns = []samplekit.StoryTurn{turn}
		if i >= 25 {
			session.Skills = append(session.Skills, "removed: Is gone now")
		}
		story.Sessions = append(story.Sessions, session)
	}
	require.NoError(t, samplekit.WriteStories(dir, samplekit.Options{End: time.Now()}, story))
	db, err := coding.Open(ctx, filepath.Join(dir, "coding.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	_, err = db.ReadOnce(ctx, claudecode.NewHistory(filepath.Join(dir, "claude", "projects")))
	require.NoError(t, err)

	s := newMadeUpSetup(t)
	about := func(text string) string { return "---\ndescription: " + text + "\n---\n" }
	s.write(t, ".claude/settings.json", `{"skillOverrides": {"wanted-short": "name-only"}}`)
	s.write(t, ".claude/skills/wanted-short/SKILL.md", about("x"))
	s.write(t, ".claude/skills/new-one/SKILL.md", about("New"))
	s.write(t, ".claude/skills/by-hand/SKILL.md", "---\ndescription: x\ndisable-model-invocation: true\n---\n")
	s.write(t, "harbor/.claude/skills/release/SKILL.md", about("Makes a release")+"Run `make notes`, then read [the rules](rules.md).\n")
	s.write(t, "harbor/.claude/skills/rare/SKILL.md", about("Moves the database"))
	s.write(t, "harbor/.claude/skills/started/SKILL.md", about("Plans the week"))
	s.write(t, "harbor/.claude/skills/lost/SKILL.md", about("Checks a contract"))
	s.write(t, "harbor/.claude/skills/lost-too/SKILL.md", about("Checks"))
	s.write(t, "harbor/.claude/skills/bare/SKILL.md", "Text.\n")
	out, err := exec.Command("git", "-C", s.project, "add", ".").CombinedOutput()
	require.NoError(t, err, string(out))
	service := coding.NewService(filepath.Join(dir, "coding.db"), claudecode.NewHistory(t.TempDir()))
	require.NoError(t, service.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	require.NoError(t, service.Close())
	return db, &SetupScope{Places: &s.places, Projects: harborIn(s.project, folder)}, s
}

func skillsNamed(list *SkillList) map[string]*SkillAdvice {
	byName := map[string]*SkillAdvice{}
	for i := range list.Skills {
		byName[list.Skills[i].Name] = &list.Skills[i]
	}
	return byName
}

func TestSkills(t *testing.T) {
	ctx := context.Background()
	db, scope, s := openSkills(t)
	look := func(filter *coding.Filter) *SkillList {
		list, err := Skills(ctx, db, scope, filter, time.Now())
		require.NoError(t, err)
		return list
	}
	list := look(&coding.Filter{})
	got := make([]string, 0, len(list.Skills))
	for i := range list.Skills {
		skill := &list.Skills[i]
		line := string(skill.Group) + " " + skill.Name + ":"
		for _, fact := range skill.Facts {
			line += " " + fact.Kind
		}
		got = append(got, line)
	}
	assert.Equal(t, []string{
		"fix release: command_fails gone not_tested",
		"fix lost: only_name in_use",
		"try_without bare: unused no_description",
		"try_without lost-too: unused",
		"try_without pdf-forms: unused",
		"fine started: user_starts",
		"fine rare: in_use",
		"fine wanted-short: in_use",
		"fine by-hand: user_starts",
		"fine new-one: too_early",
		"fine tide-tables: too_early",
	}, got)
	byName := skillsNamed(list)
	release := byName["release"]
	assert.Equal(t, "It says to run `make notes`. That failed in 10 sessions, the last time on "+day(time.Now())+": a command, script or target was not found.", release.Facts[0].Says)
	assert.Len(t, release.Facts[0].Proof, 3)
	assert.Equal(t, "It sends the agent to the file `rules.md` in line 4, and that file is not there.", release.Facts[1].Says)
	assert.Equal(t, "Correct line 4 of `.claude/skills/release/SKILL.md`, or ask your agent to do it.", release.Facts[1].Do)
	assert.Equal(t, "The agent opened it itself in 10 of 30 sessions. That does not show whether it helps.", release.Facts[2].Says)
	assert.Equal(t, []string{".claude/skills/release/SKILL.md"}, release.Files)
	assert.Contains(t, byName["lost"].Facts[0].Says, "in 8 sessions so far. Before that it saw the description, and opened the skill in 1 session.")
	assert.Contains(t, byName["bare"].Facts[1].Says, "It has no description, so the agent saw only its name in the last 30 sessions")
	assert.True(t, byName["pdf-forms"].CleanUp)
	require.Len(t, list.Notes, 1)
	assert.Contains(t, list.Notes[0].Says, "only the name of 3 of your 8 skills")

	// What the user corrects or keeps is no task any more.
	s.write(t, "harbor/.claude/skills/release/SKILL.md", "---\ndescription: x\n---\nRun `make test`.\n")
	cleaning, err := CleanUp(ctx, db, scope)
	require.NoError(t, err)
	at := slices.IndexFunc(cleaning.Items, func(item SetupItem) bool { return item.Name == "pdf-forms" })
	_, err = ChangeSetup(ctx, db, scope, Keep, []string{cleaning.Items[at].ID})
	require.NoError(t, err)
	byName = skillsNamed(look(&coding.Filter{}))
	assert.Equal(t, SkillWorthATest, byName["release"].Group)
	assert.Equal(t, SkillFine, byName["pdf-forms"].Group)
	assert.Equal(t, SkillKept, byName["pdf-forms"].Facts[0].Kind)

	// What they switch off is not in the list.
	s.write(t, "harbor/.claude/settings.local.json", `{"skillOverrides": {"rare": "off"}}`)
	assert.NotContains(t, skillsNamed(look(&coding.Filter{})), "rare")
	assert.Empty(t, look(&coding.Filter{Agents: []agentlog.Agent{agentlog.Codex}}).Skills)

	// While Continua still reads, it calls nothing unused.
	scope.Reading = true
	for _, skill := range look(&coding.Filter{}).Skills {
		assert.NotEqual(t, SkillTryWithout, skill.Group, skill.Name)
	}
}
