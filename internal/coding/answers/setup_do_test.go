package answers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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
	assert.True(t, scope.CanAdd(claim))
	assert.False(t, scope.CanAdd(&noFile[0]))
	refused := *claim
	refused.Kind = string(coding.HabitRefused)
	assert.False(t, scope.CanAdd(&refused), "it asks the user to write the line")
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
	assert.False(t, scope.CanAdd(claim), "it is there")

	cleaning, err := CleanUp(ctx, db, scope)
	require.NoError(t, err)
	require.Len(t, cleaning.Done, 1)
	assert.Equal(t, []string{KindAdvice, results[0].Change, "harbor"}, []string{cleaning.Done[0].Kind, cleaning.Done[0].ID, cleaning.Done[0].Project.Name})
	assert.Contains(t, cleaning.Done[0].Says, "Continua added it to CLAUDE.md on ")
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
	assert.False(t, none.CanAdd(claim))
	assert.NotEmpty(t, do(t, db, &none, AddAdvice, claim.ID)[0].Problem)
	assert.Equal(t, madeUpRules, s.read(t, "harbor/CLAUDE.md"))
}

func TestCanAddOf(t *testing.T) {
	s := newMadeUpSetup(t)
	scope := &SetupScope{Places: &s.places, Projects: harborIn(s.project, s.project)}
	finding := &coding.Finding{Agent: "claude_code", Repository: scope.Projects[0], Change: "Run `make check`."}
	assert.True(t, scope.CanAddOf(finding))
	finding.Review.Verdict = "wrong"
	assert.False(t, scope.CanAddOf(finding))
	finding.Review.Verdict = ""
	rules := filepath.Join(s.project, "CLAUDE.md")
	require.NoError(t, os.Remove(rules))
	s.write(t, "shared/CLAUDE.md", "# Shared\n")
	require.NoError(t, os.Symlink(filepath.Join(s.root, "shared/CLAUDE.md"), rules))
	assert.False(t, scope.CanAddOf(finding), "it is a link to another place")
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
