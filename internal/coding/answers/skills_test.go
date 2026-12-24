package answers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/verdict"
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
				"plan:apply: <!-- made by a tool -->", "plan:good: Says when", "artifact-design: Comes with the agent", "anthropic-skills:pdf: Comes with the app",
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
	s.write(t, "harbor/.claude/skills/release/SKILL.md", about("Makes a release")+"Run `make notes`, then read [the rules](references/rules.md).\n")
	s.write(t, "harbor/.claude/skills/rare/SKILL.md", about("Moves the database"))
	s.write(t, "harbor/.claude/skills/started/SKILL.md", about("Plans the week"))
	s.write(t, "harbor/.claude/skills/lost/SKILL.md", about("Checks a contract"))
	s.write(t, "harbor/.claude/skills/lost-too/SKILL.md", about("Checks"))
	s.write(t, "harbor/.claude/skills/bare/SKILL.md", "Text.\n")
	s.write(t, "harbor/.claude/commands/plan/apply.md", "<!-- made by a tool -->\nApply the plan.\n")
	s.write(t, "harbor/.claude/skills/hidden/SKILL.md", "<!-- made by a tool -->\n<!-- twice -->\n---\ndescription: Hides the plan\n---\nHide it.\n")
	s.write(t, ".claude/commands/plan/good.md", about("Says when"))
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
		"fix hidden: no_description too_early",
		"fix plan:apply: no_description not_opened",
		"try_without bare: unused no_description",
		"try_without lost-too: unused",
		"try_without pdf-forms: unused",
		"fine started: user_starts",
		"fine rare: in_use",
		"fine wanted-short: in_use",
		"fine by-hand: user_starts",
		"fine new-one: too_early",
		"fine plan:good: not_opened",
		"fine tide-tables: too_early",
	}, got)
	byName := skillsNamed(list)
	release := byName["release"]
	assert.Equal(t, "It says to run `make notes`. That failed in 10 sessions, the last time on "+day(time.Now())+": a command, script or target was not found.", release.Facts[0].Says)
	assert.Len(t, release.Facts[0].Proof, 3)
	assert.Equal(t, "It sends the agent to the file `references/rules.md` in line 4, and that file is not there.", release.Facts[1].Says)
	assert.Equal(t, "Correct line 4 of `~/harbor/.claude/skills/release/SKILL.md`, or ask your agent to do it.", release.Facts[1].Do)
	assert.Equal(t, "The agent opened it itself in 10 of 30 sessions. That does not show whether it helps.", release.Facts[2].Says)
	assert.Equal(t, []string{"~/harbor/.claude/skills/release/SKILL.md"}, release.Files)
	assert.Contains(t, byName["lost"].Facts[0].Says, "in 8 sessions so far. Before that it saw the description, and opened the skill in 1 session.")
	assert.Contains(t, byName["bare"].Facts[1].Says, "It has no description, so the agent saw only its name in the last 30 sessions")
	assert.True(t, byName["pdf-forms"].CleanUp)
	require.Len(t, list.Notes, 1)
	assert.Contains(t, list.Notes[0].Says, "only the name of 3 of your 10 skills")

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

	// No session shows what a hook loads.
	require.Equal(t, SkillTryWithout, byName["lost-too"].Group)
	s.write(t, "harbor/.claude/settings.json", `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "cat .claude/skills/lost-too/SKILL.md"}]}]}}`)
	loaded := skillsNamed(look(&coding.Filter{}))["lost-too"]
	assert.Equal(t, SkillFine, loaded.Group)
	assert.Equal(t, "Nobody opened it in 30 sessions, but a hook, a subagent or your instructions can load it, and no session shows that.", loaded.Facts[0].Says)

	// While Continua still reads, it calls nothing unused.
	scope.Reading = true
	for _, skill := range look(&coding.Filter{}).Skills {
		assert.NotEqual(t, SkillTryWithout, skill.Group, skill.Name)
	}
}

// A skill that one agent uses is no skill to try without, and a filter for that agent has only its facts.
// TestSkills_Commands has command files, which Claude Code lists as skills, and skills without a file.
func TestSkills_Commands(t *testing.T) {
	db, scope, _ := openSkills(t)
	list, err := Skills(context.Background(), db, scope, &coding.Filter{}, time.Now())
	require.NoError(t, err)
	skills := skillsNamed(list)
	apply := skills["plan:apply"]
	require.NotNil(t, apply)
	assert.Equal(t, SkillFix, apply.Group)
	assert.Equal(t, SkillNoDescription, apply.Facts[0].Kind)
	assert.Contains(t, apply.Facts[0].Do, "Write a `description` at the start of `~/harbor/.claude/commands/plan/apply.md`")
	hidden := skills["hidden"]
	require.NotNil(t, hidden)
	assert.Contains(t, hidden.Facts[0].Says, "It has a description, but a comment stands before it.")
	assert.Equal(t, "Move the comment at the start of `~/harbor/.claude/skills/hidden/SKILL.md` below the part with the description.", hidden.Facts[0].Do)
	assert.False(t, apply.CleanUp)
	require.NotNil(t, skills["plan:good"])
	assert.Equal(t, SkillFine, skills["plan:good"].Group)
	assert.Equal(t, []string{"~/.claude/commands/plan/good.md"}, skills["plan:good"].Files)
	assert.Equal(t, &SkillOrigin{}, skills["plan:good"].Origin)
	require.Len(t, apply.Origin.Projects, 1)
	assert.Equal(t, scope.Projects[0].ID, apply.Origin.Projects[0].ID)
	assert.ElementsMatch(t, []string{"artifact-design", "anthropic-skills:pdf"}, list.BuiltIn)
}

func TestSkills_TwoAgents(t *testing.T) {
	now := time.Now()
	look := func(agents ...agentlog.Agent) *SkillAdvice {
		a := adviser{now: now, filter: &coding.Filter{Agents: agents}, byName: map[string]*SkillAdvice{}}
		a.skill(&coding.SkillSeen{Agent: agentlog.Codex, Name: "notes", Listed: 20, Opened: 20, ByAgent: 20, FirstListed: now, LastOpened: now}, nil)
		if a.isPicked(agentlog.ClaudeCode) {
			a.skill(&coding.SkillSeen{Agent: agentlog.ClaudeCode, Name: "notes", Listed: 20, FirstListed: now}, nil)
		}
		a.settle(&Cleaning{Items: []SetupItem{{Agent: agentlog.ClaudeCode, Kind: string(agentlog.Skill), Name: "notes", Reason: SetupUnused, Says: "x"}}})
		return &a.list().Skills[0]
	}
	both := look()
	assert.Equal(t, SkillWorthATest, both.Group)
	assert.Equal(t, []string{SkillNoResult, SkillUnused}, []string{both.Facts[0].Kind, both.Facts[1].Kind})
	codex := look(agentlog.Codex)
	assert.Equal(t, SkillWorthATest, codex.Group)
	assert.Len(t, codex.Facts, 1)
}

func TestStartTokens(t *testing.T) {
	item := func(skill *agentsetup.Skill) *agentsetup.Item {
		skill.Description = "Writes the notes of a release."
		return &agentsetup.Item{Name: "notes", Skill: skill}
	}
	onlyName := func(model string) *coding.SkillSeen {
		return &coding.SkillSeen{OnlyName: []coding.OnlyName{{Model: model}}}
	}
	for _, tt := range []struct {
		name string
		item *agentsetup.Item
		seen *coding.SkillSeen
		want int
	}{
		{"name and description", item(&agentsetup.Skill{}), &coding.SkillSeen{}, 9},
		{"only the user starts it", item(&agentsetup.Skill{OnlyUser: true}), &coding.SkillSeen{}, 0},
		{"the user wants only the name", item(&agentsetup.Skill{OnlyName: true}), &coding.SkillSeen{}, 2},
		{"all sessions had only the name", item(&agentsetup.Skill{}), onlyName(""), 2},
		{"one model had only the name", item(&agentsetup.Skill{}), onlyName("small"), 9},
	} {
		assert.Equal(t, tt.want, startTokens(tt.item, tt.seen), tt.name)
	}
}

// The user's own skill goes before that of a project, and no file is known for one of a plugin. A command that is
// gone has a colon in its name too when it was in a subfolder.
func TestOrigins(t *testing.T) {
	const agent = agentlog.ClaudeCode
	a := adviser{projects: map[string]coding.Repository{"/shop": {ID: "shop"}, "/shop-tree": {ID: "shop"}}, byName: map[string]*SkillAdvice{}}
	for _, name := range []string{"both", "off", "tree", "kit:logo", "plan:old", "gone"} {
		a.of(name)
	}
	a.origins(map[skillOf][]*agentsetup.Item{
		{agent, "both"}:          {{Project: "/shop"}},
		{agentlog.Codex, "both"}: {{}},
		{agent, "off"}:           {{IsOff: true}, {Project: "/shop"}},
		{agent, "tree"}:          {{Project: "/shop"}, {Project: "/shop-tree"}},
	}, &agentsetup.Setup{Plugins: []agentsetup.Plugin{{Name: "kit"}}})
	shop := &SkillOrigin{Projects: []coding.Repository{{ID: "shop"}}}
	for name, want := range map[string]*SkillOrigin{"both": {}, "off": shop, "tree": shop, "kit:logo": {Plugin: "kit"}, "plan:old": nil, "gone": nil} {
		assert.Equal(t, want, a.byName[name].Origin, name)
	}
}

// Two projects can have a skill of the same name, and only one of them is broken.
func TestSkills_TwoProjects(t *testing.T) {
	ctx := context.Background()
	db, scope, s := openSkills(t)
	s.write(t, "harbor/.claude/skills/twin/SKILL.md", "---\ndescription: x\n---\nRead [it](references/a.md).\n")
	s.write(t, "harbor/.claude/skills/twin/references/a.md", "x")
	s.write(t, "quay/.claude/skills/twin/SKILL.md", "---\ndescription: x\n---\nRead [it](references/a.md).\n")
	s.write(t, "quay/.claude/skills/release/SKILL.md", "---\ndescription: x\n---\nRun `make notes`.\n")
	scope.Projects = append(scope.Projects, coding.Repository{ID: "quay", Name: "quay", Path: filepath.Join(s.root, "quay")})
	list, err := Skills(ctx, db, scope, &coding.Filter{}, time.Now())
	require.NoError(t, err)
	byName := skillsNamed(list)
	twin := byName["twin"]
	assert.Equal(t, []string{"~/harbor/.claude/skills/twin/SKILL.md", "~/quay/.claude/skills/twin/SKILL.md"}, twin.Files)
	assert.Len(t, twin.Origin.Projects, 2)
	assert.Equal(t, SkillGone, twin.Facts[0].Kind)
	assert.Equal(t, "Correct line 4 of `~/quay/.claude/skills/twin/SKILL.md`, or ask your agent to do it.", twin.Facts[0].Do)
	assert.NotEqual(t, SkillGone, twin.Facts[1].Kind)
	assert.Equal(t, SkillCommandFails, byName["release"].Facts[0].Kind)
	assert.NotEqual(t, SkillCommandFails, byName["release"].Facts[1].Kind, "it did not run in the other project")

	// A hook of one project loads a skill that the other one has too.
	s.write(t, "quay/.claude/skills/lost-too/SKILL.md", "---\ndescription: x\n---\n")
	s.write(t, "harbor/.claude/settings.json", `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "cat .claude/skills/lost-too/SKILL.md"}]}]}}`)
	list, err = Skills(ctx, db, scope, &coding.Filter{}, time.Now())
	require.NoError(t, err)
	assert.Equal(t, SkillFine, skillsNamed(list)["lost-too"].Group)
	assert.True(t, skillsNamed(list)["lost-too"].HiddenUse)
	assert.False(t, twin.HiddenUse)
	assert.Contains(t, skillsNamed(list)["lost-too"].Facts[0].Says, "but a hook, a subagent or your instructions can load it")
	cleaning, err := CleanUp(ctx, db, scope)
	require.NoError(t, err)
	at := slices.IndexFunc(cleaning.Items, func(item SetupItem) bool { return item.Name == "lost-too" })
	require.GreaterOrEqual(t, at, 0, "the clean-up can still suggest the one of the other project")
	assert.Equal(t, "quay", cleaning.Items[at].Project.ID)

	// With the target back, the old failures say nothing.
	s.write(t, "harbor/Makefile", "notes:\n\techo\n")
	list, err = Skills(ctx, db, scope, &coding.Filter{Projects: []string{"quay"}}, time.Now())
	require.NoError(t, err)
	assert.Equal(t, "No session of this project had it.", skillsNamed(list)["lost"].Facts[0].Says)
	list, err = Skills(ctx, db, scope, &coding.Filter{}, time.Now())
	require.NoError(t, err)
	for _, fact := range skillsNamed(list)["release"].Facts {
		assert.NotEqual(t, SkillCommandFails, fact.Kind)
	}
}

// TestSkills_Tested has a test for a skill that agents open often.
// TestTested_Rank has the order in which results of one model count.
func TestTested_Rank(t *testing.T) {
	long, small := &skillsuite.Verdict{}, &skillsuite.Verdict{Small: &verdict.SmallCount{}}
	ranks := make([]int, 0, 4)
	for _, r := range []skillsuite.Result{
		{Report: skillsuite.Report{Verdict: long}}, {Report: skillsuite.Report{Verdict: small}},
		{Report: skillsuite.Report{Verdict: long}, TestChanged: true}, {Report: skillsuite.Report{Verdict: small}, TestChanged: true},
	} {
		ranks = append(ranks, (&tested{Result: &r}).rank())
	}
	assert.Equal(t, []int{0, 1, 2, 3}, ranks)
}

func TestSkills_Tested(t *testing.T) {
	db, scope, s := openSkills(t)
	scope.Data = t.TempDir()
	name := "release"
	folder := filepath.Join(scope.Data, skillsuite.FolderName, "one")
	put := func(name string, value any) {
		text, err := json.Marshal(value)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(folder, name)), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(folder, name), text, 0o600))
	}
	suite := &skillsuite.Suite{Skill: name, Project: s.project, Promise: "Good releases."}
	for kind, n := range map[verdict.RequestKind]int{verdict.Named: 6, verdict.Unnamed: 6, verdict.Near: 8} {
		for i := range n {
			suite.Requests = append(suite.Requests, skillsuite.Request{Kind: kind, Ask: fmt.Sprintf("%s %d", kind, i)})
		}
	}
	skill, err := suite.Find(s.places.ClaudeFolder)
	require.NoError(t, err)
	put(skillsuite.FileName, suite)
	result := func(id, model, mark string, word verdict.Word, age time.Duration) {
		put(id+"/made-by-continua", "")
		put(id+"/result.json", skillsuite.Report{Skill: name, Project: s.project, SkillMark: mark, Model: model, FinishedAt: time.Now().Add(-age), Verdict: &skillsuite.Verdict{Word: word}})
	}
	look := func() *SkillAdvice {
		list, err := Skills(t.Context(), db, scope, &coding.Filter{}, time.Now())
		require.NoError(t, err)
		return skillsNamed(list)[name]
	}
	kinds := func(advice *SkillAdvice) (kinds []string) {
		for i := range advice.Facts {
			if strings.HasPrefix(advice.Facts[i].Kind, "test_") {
				kinds = append(kinds, advice.Facts[i].Kind)
			}
		}
		return kinds
	}
	assert.Empty(t, kinds(look()))

	result("0a", "claude-opus-5-6", "of an older skill", verdict.Helps, 0)
	assert.Empty(t, kinds(look()), "the skill was another one")
	result("0a", "claude-opus-5-6", skill.Mark, verdict.NotNeeded, time.Hour)
	advice := look()
	assert.Equal(t, []string{SkillNotNeeded}, kinds(advice))
	fact := advice.Facts[slices.IndexFunc(advice.Facts, func(f SkillFact) bool { return f.Kind == SkillNotNeeded })]
	assert.Contains(t, fact.Says, "The agent does these tasks as well without the skill. That is from a test with `claude-opus-5-6` on ")
	assert.NotEmpty(t, fact.Do)
	assert.False(t, slices.ContainsFunc(advice.Facts, func(f SkillFact) bool { return f.Kind == SkillNoResult }))

	// It is no skill to go without when it helps another model.
	s.write(t, "harbor/.claude/skills/release/SKILL.md", "---\ndescription: Makes a release\n---\nText.\n")
	skill, err = suite.Find(s.places.ClaudeFolder)
	require.NoError(t, err)
	result("0a", "claude-opus-5-6", skill.Mark, verdict.NotNeeded, time.Hour)
	assert.Equal(t, SkillTryWithout, look().Group)
	result("0b", "claude-haiku-5-5", skill.Mark, verdict.Helps, time.Hour)
	advice = look()
	assert.ElementsMatch(t, []string{SkillHelps, SkillNotNeeded}, kinds(advice))
	assert.Equal(t, SkillFine, advice.Group)

	// A long test counts more than a newer small one, which says how to do the long one.
	small := &skillsuite.Verdict{Word: verdict.NotNeeded, Small: &verdict.SmallCount{Right: 6}, Tasks: make([]skillsuite.TaskCount, 6)}
	put("0c/made-by-continua", "")
	put("0c/result.json", skillsuite.Report{Skill: name, SkillMark: skill.Mark, Model: "claude-haiku-5-5", FinishedAt: time.Now(), Verdict: small})
	assert.ElementsMatch(t, []string{SkillHelps, SkillNotNeeded}, kinds(look()))
	require.NoError(t, os.RemoveAll(filepath.Join(folder, "0b")))
	advice = look()
	assert.Equal(t, []string{SkillNotNeeded, SkillNotNeeded}, kinds(advice))
	assert.Contains(t, advice.Facts[0].Says, "The skill is not needed for these tasks.")
	assert.Contains(t, advice.Facts[0].Do, "do the long one: `continua skills test one --model claude-haiku-5-5 --thorough`.")
	require.NoError(t, os.RemoveAll(filepath.Join(folder, "0c")))
	result("0b", "claude-haiku-5-5", skill.Mark, verdict.Helps, time.Hour)
	require.NoError(t, os.WriteFile(filepath.Join(folder, "0a", "result.json"), []byte("{"), 0o600))
	advice = look()
	assert.Equal(t, []string{SkillHelps}, kinds(advice), "a broken file hides nothing else")
	assert.Equal(t, []any{[]string{"one"}, true}, []any{advice.Tests, advice.CanTest})
	list, err := Skills(t.Context(), db, scope, &coding.Filter{}, time.Now())
	require.NoError(t, err)
	assert.Empty(t, skillsNamed(list)["rare"].Tests)
	assert.False(t, skillsNamed(list)["plan:good"].CanTest, "it is a command file")
	require.NoError(t, os.WriteFile(filepath.Join(folder, skillsuite.FileName), []byte("{"), 0o600))
	assert.Equal(t, []string{"one"}, look().Tests, "its result says which skill it is about")

	// Without its skill there is no advice, but the result stays.
	put(skillsuite.FileName, suite)
	require.NoError(t, os.RemoveAll(skill.Folder))
	list, err = Skills(t.Context(), db, scope, &coding.Filter{}, time.Now())
	require.NoError(t, err)
	if advice := skillsNamed(list)[name]; advice != nil {
		assert.Equal(t, []string{"one"}, advice.Tests)
		assert.Empty(t, kinds(advice))
	} else {
		assert.Equal(t, []string{"one"}, list.OtherTests)
	}
}
