package answers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

func do(t *testing.T, db *coding.DB, scope *SetupScope, action SetupAction, ids ...string) []SetupResult {
	t.Helper()
	results, err := ChangeSetup(context.Background(), db, scope, action, ids)
	require.NoError(t, err)
	return results
}

func TestAddAdvice(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	claims, err := Claims(ctx, db, scope, &coding.Filter{})
	require.NoError(t, err)
	var withChange, noFile []Claim
	for i := range claims {
		switch {
		case claims[i].Where == "":
			noFile = append(noFile, claims[i])
		case claims[i].Repository.ID == scope.Projects[0].ID:
			withChange = append(withChange, claims[i])
		}
	}
	require.NotEmpty(t, withChange)
	require.NotEmpty(t, noFile)
	claim := &withChange[0]
	assert.Equal(t, filepath.Join(s.project, "CLAUDE.md"), scope.FileFor(ctx, claim).Path)
	assert.Empty(t, scope.FileFor(ctx, &noFile[0]).Path)
	state := func() coding.DecisionState {
		again, err := FindClaim(ctx, db, scope, claim.ID)
		require.NoError(t, err)
		return again.Decision.State
	}

	// The page of a finding knows the id of the finding, and the others that of the claim.
	results := do(t, db, scope, AddAdvice, SubjectID(claim.ID), claim.ID, "claim_none", noFile[0].ID)
	require.Len(t, results, 4)
	assert.Empty(t, results[0].Problem)
	assert.NotEmpty(t, results[0].Change)
	assert.Equal(t, results[0].Change, results[1].Change, "one line for both")
	assert.NotEmpty(t, results[2].Problem)
	assert.NotEmpty(t, results[3].Problem)
	assert.Equal(t, madeUpRules+"\n"+agentsetup.AdviceHeading+"\n\n- "+claim.Change+"\n", s.read(t, "harbor/CLAUDE.md"))
	assert.Equal(t, coding.DecisionApplied, state())
	assert.Contains(t, do(t, db, scope, AddAdvice, claim.ID)[0].Problem, "CLAUDE.md has this sentence already.")
	assert.Empty(t, scope.FileFor(ctx, claim).Path, "it is there")

	cleaning, err := CleanUp(ctx, db, scope)
	require.NoError(t, err)
	require.Len(t, cleaning.Done, 1)
	assert.Equal(t, []string{KindAdvice, results[0].Change, "harbor"}, []string{cleaning.Done[0].Kind, cleaning.Done[0].ID, cleaning.Done[0].Project.Name})
	assert.Contains(t, cleaning.Done[0].Says, "Continua added it to `~/harbor/CLAUDE.md` on ")
	assert.Equal(t, []string{SubjectID(claim.ID)}, cleaning.Done[0].Answers)

	// The changes have it as the suggestion that the user took, and as nothing that is off.
	changes, err := db.Changes(ctx, &coding.Filter{})
	require.NoError(t, err)
	kinds := map[coding.ChangeKind]int{}
	for _, change := range changes {
		kinds[change.Kind]++
	}
	assert.Equal(t, 1, kinds[coding.ChangeSuggestion])
	assert.Zero(t, kinds[coding.ChangeSwitchedOff])

	assert.Empty(t, do(t, db, scope, BringBack, results[0].Change)[0].Problem)
	assert.Equal(t, madeUpRules, s.read(t, "harbor/CLAUDE.md"))
	assert.Empty(t, state())

	// Continua writes only in a project that it may read.
	none := *scope
	none.Projects = []coding.Repository{}
	assert.Empty(t, none.FileFor(ctx, claim).Path)
	assert.NotEmpty(t, do(t, db, &none, AddAdvice, claim.ID)[0].Problem)
	assert.Equal(t, madeUpRules, s.read(t, "harbor/CLAUDE.md"))
}

func TestFileForFinding(t *testing.T) {
	ctx := context.Background()
	s := newMadeUpSetup(t)
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, s.project)}
	finding := &coding.Finding{Agent: "claude_code", Repository: scope.Projects[0], Change: "Run `make check`."}
	assert.Equal(t, filepath.Join(s.project, "CLAUDE.md"), scope.FileForFinding(ctx, finding).Path)
	finding.Review.Verdict = "wrong"
	assert.Empty(t, scope.FileForFinding(ctx, finding).Path)
	finding.Review.Verdict = ""
	rules := filepath.Join(s.project, "CLAUDE.md")
	require.NoError(t, os.Remove(rules))
	s.write(t, "shared/CLAUDE.md", "# Shared\n")
	require.NoError(t, os.Symlink(filepath.Join(s.root, "shared/CLAUDE.md"), rules))
	assert.Empty(t, scope.FileForFinding(ctx, finding).Path, "it is a link to another place")
	require.NoError(t, os.Remove(rules))
	s.write(t, "harbor/AGENTS.md", "# Rules\n")
	require.NoError(t, os.Symlink("AGENTS.md", rules))
	assert.Equal(t, filepath.Join(s.project, "AGENTS.md"), scope.FileForFinding(ctx, finding).Path, "the line goes where the link leads")
	s.write(t, "dotfiles/claude.md", "# Mine\n")
	require.NoError(t, os.Symlink(filepath.Join(s.root, "dotfiles/claude.md"), filepath.Join(s.root, ".claude/CLAUDE.md")))
	assert.Equal(t, filepath.Join(s.root, "dotfiles/claude.md"), scope.FileFor(ctx, &Claim{Agent: "claude_code", Setup: true, Change: finding.Change, Where: "CLAUDE.md"}).Path)
}

func TestLineFile(t *testing.T) {
	ctx := context.Background()
	s := newMadeUpSetup(t)
	finding := &coding.Finding{Agent: "claude_code", Repository: harborIn(s.project, s.project)[0], Change: "Run `make check`."}
	// Each page asks anew.
	file := func() LineFile {
		scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, s.project)}
		return scope.FileForFinding(ctx, finding)
	}
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", s.project, "-c", "user.name=Dev", "-c", "user.email=dev@example.com"}, args...)...).CombinedOutput() //nolint:gosec // G204: a test.
		require.NoError(t, err, string(out))
	}
	assert.Equal(t, LineFile{Path: filepath.Join(s.project, "CLAUDE.md")}, file(), "no repository")
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "Start")
	require.NoError(t, os.Remove(filepath.Join(s.project, "CLAUDE.md")))
	assert.Equal(t, LineFile{Path: filepath.Join(s.project, "CLAUDE.md"), IsNew: true}, file(), "the main branch, and no worktree")

	git("checkout", "-q", "-b", "fix/tides")
	assert.Equal(t, &coding.Checkout{Branch: "fix/tides"}, file().Checkout)
	s.write(t, "harbor/.git/info/exclude", "CLAUDE.md\n")
	assert.Nil(t, file().Checkout, "Git ignores the file, so no commit takes it anywhere")
}

func TestInstructionsFor(t *testing.T) {
	s := newMadeUpSetup(t)
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, s.project)}
	file := func(claim *Claim) string {
		_, file := instructionsFor(claim, scope)
		return file
	}
	repository := scope.Projects[0]
	assert.Equal(t, filepath.Join(s.project, "CLAUDE.md"), file(&Claim{Agent: "claude_code", Repository: repository}))
	assert.Equal(t, filepath.Join(s.project, "AGENTS.md"), file(&Claim{Agent: "codex", Repository: repository}))
	assert.Equal(t, filepath.Join(s.root, ".claude", "CLAUDE.md"), file(&Claim{Agent: "claude_code", Setup: true}))
	assert.Equal(t, filepath.Join(s.root, ".codex", "AGENTS.md"), file(&Claim{Agent: "codex", Setup: true}))
	assert.Empty(t, file(&Claim{Agent: "opencode", Setup: true}))
	assert.Empty(t, file(&Claim{Agent: "claude_code", Repository: coding.Repository{ID: "another"}}))
	s.write(t, "kelp/.claude/CLAUDE.md", "# Kelp\n")
	scope.Projects = harborIn("/home/dev/.t3/scratch", s.project)
	assert.Empty(t, file(&Claim{Agent: "claude_code", Repository: repository}), "chats without a project")
	scope.Projects = harborIn(filepath.Join(s.root, "kelp"), s.project)
	assert.Equal(t, filepath.Join(s.root, "kelp", ".claude", "CLAUDE.md"), file(&Claim{Agent: "claude_code", Repository: repository}))
}

func TestSwitchOffSkills(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	s.write(t, ".claude/skills/pdf-forms/SKILL.md", "---\nname: pdf-forms\ndescription: Fills forms\n---\n")
	s.write(t, ".claude/skills/other-folder/SKILL.md", "---\nname: odd-name\ndescription: Odd\n---\n")
	s.write(t, "harbor/.claude/commands/ship.md", "Ship it.\n")
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	settings := s.read(t, ".claude/settings.json")
	inProject, inUser := filepath.Join(s.project, ".claude", "settings.local.json"), filepath.Join(s.root, ".claude", "settings.json")
	offFiles := func(name string) []string {
		list, err := Skills(ctx, db, scope, &coding.Filter{}, time.Now())
		require.NoError(t, err)
		at := slices.IndexFunc(list.Skills, func(skill SkillAdvice) bool { return skill.Name == name }) //nolint:gocritic // hugeParam: slices.IndexFunc takes it by value.
		require.GreaterOrEqual(t, at, 0, name)
		return list.Skills[at].OffFiles
	}
	assert.Equal(t, []string{inProject}, offFiles("tide-tables"))
	assert.ElementsMatch(t, []string{inProject, inUser}, offFiles("pdf-forms"))
	assert.Empty(t, offFiles("odd-name"), "only its user can switch it off")

	// tide-tables is in use, and pdf-forms is there two times.
	results := do(t, db, scope, SwitchOffSkills, "tide-tables", "pdf-forms", "odd-name", "ship", "none")
	require.Len(t, results, 6)
	names := make([]string, 0, len(results))
	var changes []string
	for _, result := range results {
		names = append(names, result.ID)
		if result.Problem == "" {
			changes = append(changes, result.Change)
		}
	}
	assert.Equal(t, []string{"tide-tables", "pdf-forms", "pdf-forms", "odd-name", "ship", "none"}, names)
	require.Len(t, changes, 3)
	assert.Equal(t, inProject, results[0].File)
	assert.ElementsMatch(t, []string{inProject, inUser}, []string{results[1].File, results[2].File})
	assert.Empty(t, results[3].File)
	assert.Contains(t, results[3].Problem, "/skills")
	assert.Contains(t, results[4].Problem, "command file")
	assert.Contains(t, results[5].Problem, "not there any more")
	assert.JSONEq(t, `{"skillOverrides": {"tide-tables": "off", "pdf-forms": "off"}}`, s.read(t, "harbor/.claude/settings.local.json"))
	assert.Contains(t, s.read(t, ".claude/settings.json"), "pdf-forms")
	assert.Equal(t, "It is off already.", do(t, db, scope, SwitchOffSkills, "tide-tables")[0].Problem)

	unused := func() int {
		claims, err := Claims(ctx, db, scope, &coding.Filter{}, string(coding.HabitUnused))
		require.NoError(t, err)
		return len(claims)
	}
	assert.Equal(t, 1, unused(), "that of pdf-forms is answered")
	for _, result := range do(t, db, scope, BringBack, changes...) {
		assert.Empty(t, result.Problem)
	}
	assert.Equal(t, 2, unused())
	assert.Equal(t, settings, s.read(t, ".claude/settings.json"))
	assert.NoFileExists(t, filepath.Join(s.project, ".claude", "settings.local.json"))
}

func TestSwitchOffServers(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	s.write(t, ".claude.json", `{"mcpServers": {"calendar": {"command": "npx"}, "my.db": {"command": "a"}, "my_db": {"command": "b"}}}`)
	s.write(t, "harbor/.mcp.json", `{"mcpServers": {"tides": {"command": "npx", "args": ["tides"]}}}`)
	projects := append(harborIn(s.project, facts.Folder), coding.Repository{ID: "shop", Name: "shop", Path: filepath.Join(s.root, "shop")})
	scope := &SetupScope{Places: &s.places, Projects: projects}
	failing := func(id, server string, project int) Claim {
		return Claim{
			ID: id, Kind: string(coding.HabitFailingExtension), Agent: "claude_code", Repository: projects[project],
			Extension: &Extension{Kind: "mcp_server", Name: server},
		}
	}
	skill := failing("claim_skill", "pdf-forms", 0)
	skill.Extension.Kind = "skill"
	claims := []Claim{
		failing("claim_a", "calendar", 0), failing("claim_b", "calendar", 1), failing("claim_c", "tides", 0), failing("claim_d", "tides", 1),
		failing("claim_e", "plugin_kit_board", 0), skill, failing("claim_f", "my_db", 0), failing("claim_gone", "calendar", 0),
	}
	claims[len(claims)-1].Repository.ID = "gone"
	items, err := serversOff(ctx, db, scope, claims)
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, "a b", items["claim_a"].change.Subject, "it goes from all projects")
	assert.Same(t, items["claim_a"], items["claim_b"])
	assert.Equal(t, filepath.Join(s.project, ".claude", "settings.local.json"), items["claim_c"].change.Edit.File)
	assert.Nil(t, items["claim_gone"])
	says, err := ServersOff(ctx, db, scope, claims)
	require.NoError(t, err)
	assert.Contains(t, says["claim_c"].Change, "Continua switches it off in `~/harbor/.claude/settings.local.json`.")
	assert.True(t, says["claim_a"].AllProjects)
	assert.False(t, says["claim_c"].AllProjects)

	change, err := items["claim_a"].do(ctx, db, SwitchOff)
	require.NoError(t, err)
	assert.Contains(t, s.read(t, ".claude/settings.json"), `"serverName": "calendar"`)
	items, err = serversOff(ctx, db, scope, claims)
	require.NoError(t, err)
	assert.Len(t, items, 1, "the other one is off")
	assert.Empty(t, do(t, db, scope, BringBack, change)[0].Problem)

	assert.NotEmpty(t, do(t, db, scope, SwitchOffServers, "claim_none")[0].Problem)

	// Continua may not read the sessions of the other projects, so only what belongs to this one can go.
	db, _ = openAllowed(t, false)
	items, err = serversOff(ctx, db, scope, claims)
	require.NoError(t, err)
	assert.Len(t, items, 1)
	assert.NotNil(t, items["claim_c"])
}
