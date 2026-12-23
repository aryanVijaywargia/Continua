package answers

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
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
	claimed := make([]bool, len(known))
	for name, advice := range a.byName {
		of := slices.DeleteFunc(slices.Clone(files[skillOf{agentlog.ClaudeCode, name}]), func(item *agentsetup.Item) bool {
			return item.Skill.OnlyUser || filepath.Base(item.File) != "SKILL.md" // The other ones are command files.
		})
		advice.CanTest = len(of) > 0
		var results []tested
		for i := range known {
			j := slices.IndexFunc(of, func(item *agentsetup.Item) bool { return isAbout(&known[i], item) })
			if j < 0 {
				continue
			}
			claimed[i] = true
			advice.Tests = append(advice.Tests, known[i].Name)
			if of[j].IsOff { // Codex can still have one of this name.
				continue
			}
			for j := range known[i].Results {
				if r := &known[i].Results[j]; r.HasVerdict() && !r.SkillChanged {
					results = append(results, tested{r, known[i].Skill, known[i].LongTest(&r.Report)})
				}
			}
		}
		a.showed(advice, results, len(of) > 1)
	}
	// A skill can be switched off, gone, or one that only the user starts. Its results stay, without a fact.
	for i := range known {
		test := &known[i]
		if claimed[i] || !isIn(scope.Projects, test.Project) && (test.Skill == nil || !test.Skill.IsPersonal) {
			continue
		}
		if advice := a.byName[test.SkillName]; advice != nil {
			advice.Tests = append(advice.Tests, test.Name)
		} else {
			a.OtherTests = append(a.OtherTests, test.Name)
		}
	}
	return nil
}

func isIn(projects []coding.Repository, folder string) bool {
	return slices.ContainsFunc(projects, func(p coding.Repository) bool { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
		return p.Path == folder || realPath(p.Path) == folder
	})
}

func realPath(folder string) string {
	if place, err := filepath.EvalSymlinks(folder); err == nil {
		return place
	}
	return folder
}

// tested is a result of a skill. Two projects can have one of the same name.
type tested struct {
	*skillsuite.Result
	skill *skillsuite.Skill
	// longTest starts the thorough test, when it can say more.
	longTest string
}

// rank is lower for a result that counts more: of the test as it is now, and then of a long test, which sees more than a
// small one.
func (t *tested) rank() (rank int) {
	if t.TestChanged {
		rank += 2
	}
	if t.IsSmall() {
		rank++
	}
	return rank
}

// showed adds the best result of each model, and the last one of these.
func (a *adviser) showed(advice *SkillAdvice, results []tested, areSeveral bool) {
	if len(results) == 0 {
		return
	}
	slices.SortFunc(results, func(x, y tested) int {
		return cmp.Or(cmp.Compare(x.skill.Folder, y.skill.Folder), cmp.Compare(x.Model, y.Model), cmp.Compare(x.rank(), y.rank()), y.FinishedAt.Compare(x.FinishedAt))
	})
	results = slices.CompactFunc(results, func(x, y tested) bool { return x.skill.Folder == y.skill.Folder && x.Model == y.Model })
	advice.Facts = slices.DeleteFunc(advice.Facts, func(f SkillFact) bool { //nolint:gocritic // hugeParam: slices.DeleteFunc takes it by value.
		return f.Agent == agentlog.ClaudeCode && f.Kind == SkillNoResult
	})
	for _, r := range results {
		is := testWords[r.Verdict.Word]
		if r.longTest != "" && r.Verdict.Word != verdict.Helps {
			is.do = strings.TrimSpace(is.do + " This was a small test, which can miss a smaller benefit. Before you delete a skill that you like, do the long one: " + command(r.longTest) + ".")
		}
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
		return test.SkillName == filepath.Base(folder) && (item.Project == "" || realPath(item.Project) == test.Project)
	}
	place, err := filepath.EvalSymlinks(folder)
	return err == nil && place == test.Skill.Folder
}
