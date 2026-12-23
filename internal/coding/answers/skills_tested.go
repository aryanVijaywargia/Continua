package answers

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

// testWords has the kind of the fact for each answer of a test, and what to do about it. The sentence itself is the
// one of the test.
var testWords = map[verdict.Word]struct{ kind, do string }{
	verdict.Helps:     {SkillHelps, ""},
	verdict.Hurts:     {SkillHurts, "Switch it off, or ask your agent to repair it and test it again."},
	verdict.NotNeeded: {SkillNotNeeded, "Try to work without it. Other tasks can still need it, so think of what the test did not try."},
	verdict.CantTell:  {SkillCantTell, ""},
}

// tests adds what the tests showed about the skills as they are now. A result from before a change says nothing about
// the skill of today, so that one is worth a test again.
func (a *adviser) tests(scope *SetupScope, files map[skillOf][]*agentsetup.Item) error {
	if scope.Data == "" || !a.isPicked(agentlog.ClaudeCode) {
		return nil
	}
	known, err := skillsuite.List(scope.Data, scope.Places.ClaudeFolder)
	if err != nil {
		return err
	}
	for name, advice := range a.byName {
		of := slices.DeleteFunc(slices.Clone(files[skillOf{agentlog.ClaudeCode, name}]), func(item *agentsetup.Item) bool {
			return item.Skill.OnlyUser || filepath.Base(item.File) != "SKILL.md" // The other ones are command files.
		})
		advice.CanTest = len(of) > 0
		var results []tested
		for i := range known {
			if !slices.ContainsFunc(of, func(item *agentsetup.Item) bool { return isAbout(&known[i], item) }) {
				continue
			}
			advice.Tests = append(advice.Tests, known[i].Name)
			for j := range known[i].Results {
				if r := &known[i].Results[j]; r.HasVerdict() && !r.SkillChanged {
					results = append(results, tested{r, known[i].Skill})
				}
			}
		}
		a.showed(advice, results, len(of) > 1)
	}
	return nil
}

// tested is a result of a skill. Two projects can have one of the same name.
type tested struct {
	*skillsuite.Result
	skill *skillsuite.Skill
}

// showed adds the last result of each model.
func (a *adviser) showed(advice *SkillAdvice, results []tested, areSeveral bool) {
	if len(results) == 0 {
		return
	}
	slices.SortFunc(results, func(x, y tested) int {
		return cmp.Or(cmp.Compare(x.skill.Folder, y.skill.Folder), cmp.Compare(x.Model, y.Model), y.FinishedAt.Compare(x.FinishedAt))
	})
	results = slices.CompactFunc(results, func(x, y tested) bool { return x.skill.Folder == y.skill.Folder && x.Model == y.Model })
	advice.Facts = slices.DeleteFunc(advice.Facts, func(f SkillFact) bool { //nolint:gocritic // hugeParam: slices.DeleteFunc takes it by value.
		return f.Agent == agentlog.ClaudeCode && f.Kind == SkillNoResult
	})
	for _, r := range results {
		is := testWords[r.Verdict.Word]
		says := fmt.Sprintf("%s That is from a test with %s on %s.", r.Verdict.Says()[0], command(r.Model), day(r.FinishedAt))
		if areSeveral {
			says += fmt.Sprintf(" It is about the skill in %s.", command(shownFile("", r.skill.Folder)))
		}
		advice.Facts = append(advice.Facts, SkillFact{Kind: is.kind, Agent: agentlog.ClaudeCode, Do: is.do, Says: says})
	}
}

// isAbout reports whether a test is about the skill in a file. When its own skill can't be found, the names decide.
func isAbout(test *skillsuite.Known, item *agentsetup.Item) bool {
	folder := filepath.Dir(item.File)
	if test.Skill == nil {
		return test.SkillName == filepath.Base(folder) && (item.Project == "" || item.Project == test.Project)
	}
	place, err := filepath.EvalSymlinks(folder)
	return err == nil && place == test.Skill.Folder
}
