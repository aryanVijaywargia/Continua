package skillsuite

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

// State says how far a test is.
type State string

// The states of a test, as in the contract.
const (
	// Invalid is a test that can't start: its file has a fault, its skill is gone, or its checks do not work.
	Invalid State = "invalid"
	// Ready is a test without any run.
	Ready State = "ready"
	// Started has runs that can go on. It can be running now.
	Started State = "started"
	// Over is a test that can't go on.
	Over State = "over"
	// Finished has a report of the test and the skill as they are now, and nothing newer.
	Finished State = "finished"
	// Changed has only reports of another test or skill than those of now.
	Changed State = "changed"
)

// Known is a test in the folder of Continua.
type Known struct {
	Name string
	// SkillName and Project are what its file says, or its last result when nobody can read the file.
	SkillName, Project string
	// Suite is nil for a file with a fault, and Skill when it is not there.
	Suite *Suite
	Skill *Skill
	State State
	// Why is a sentence about the state, or "" when it says all itself.
	Why string
	// Model is the one of the runs that State is about, or "" when there are none. Thorough says the same of the kind.
	Model    string
	Thorough bool
	// Done is how many runs a test without a report has.
	Done int
	// Results has the last report of each model, the newest first. One about the skill and the test as they are now goes
	// before a newer one from before a change. An opening check does not take the place of a verdict, and a small test
	// not that of a thorough one.
	Results []Result
}

// Result is a report, and what is another one since then.
type Result struct {
	Report
	SkillChanged, TestChanged bool
}

// HasVerdict is false for a test that only looked if the agent opens the skill, and for one without an answer.
func (r *Result) HasVerdict() bool { return r.Verdict != nil && r.Verdict.Word != verdict.NotTested }

// IsSmall is true for a test with few runs, which finds only a large difference.
func (r *Report) IsSmall() bool { return r.Verdict != nil && r.Verdict.Small != nil }

// Command starts the test, goes on with the runs that State is about, or checks a test that can't start.
func (k *Known) Command() string {
	if k.State == Invalid { // It says what is wrong now, and starts no run.
		return "continua skills check " + k.Name
	}
	command := "continua skills test " + k.Name
	if k.Model != "" && k.Model != Model {
		command += " --model " + k.Model
	}
	if k.Thorough {
		command += " --thorough"
	}
	if k.State == Finished || k.State == Over {
		command += " --again"
	}
	return command
}

// Again starts a new test like the one of a result.
func (k *Known) Again(r *Result) string {
	if r.Verdict != nil && !r.IsSmall() {
		return k.long(&r.Report) + " --again"
	}
	return fmt.Sprintf("continua skills test %s --model %s --again", k.Name, r.Model)
}

// LongTest starts the thorough test after a small one, or goes on with it. It is "" when the long one would not say more, or
// has said it.
func (k *Known) LongTest(r *Report) string {
	if r.Verdict == nil || !r.Verdict.wantsMore() {
		return ""
	}
	for i := range k.Results { // It is done, and shows its result beside this one.
		if is := &k.Results[i]; is.Model == r.Model && is.HasVerdict() && !is.IsSmall() && !is.SkillChanged && !is.TestChanged {
			return ""
		}
	}
	return k.long(r)
}

func (k *Known) long(r *Report) string {
	return fmt.Sprintf("continua skills test %s --model %s --thorough", k.Name, r.Model)
}

// Runs are those that Command takes.
func (k *Known) Runs() Runs { return k.Suite.Runs(k.Thorough) }

// List reads all tests in the folder of Continua. config is the folder of Claude Code with the skills of the person.
func List(data, config string) ([]Known, error) {
	files, err := globIn(filepath.Join(data, FolderName), "*/"+FileName)
	if err != nil {
		return nil, err
	}
	marks := map[string]string{} // Several tests can be about one skill, and it can be large.
	mark := func(folder string) (string, error) {
		if known, ok := marks[folder]; ok {
			return known, nil
		}
		is, err := markOf(folder)
		if err == nil {
			marks[folder] = is
		}
		return is, err
	}
	tests := make([]Known, 0, len(files))
	for _, file := range files {
		folder := filepath.Dir(file)
		k := Known{Name: filepath.Base(folder)}
		if err := k.read(folder, config, mark); err != nil { // One broken file hides no other test.
			k.State, k.Why = Invalid, err.Error()
		}
		tests = append(tests, k)
	}
	return tests, nil
}

// read looks at one test. The error says why nobody can start it.
func (k *Known) read(folder, config string, mark func(string) (string, error)) error {
	reports, models, unread := reportsIn(folder)
	var wrong error
	if k.Suite, wrong = readSuite(folder); wrong == nil {
		k.SkillName, k.Project = k.Suite.Skill, k.Suite.Project
		k.Skill, wrong = k.Suite.find(config, mark)
	} else if k.SkillName, k.Project = aboutOf(folder); k.SkillName == "" && len(reports) > 0 {
		k.SkillName, k.Project = reports[0].Skill, reports[0].Project
	}
	if k.Project != "" {
		k.Project = realPath(k.Project)
	}
	k.keep(reports)
	if err := cmp.Or(wrong, unread); err != nil {
		return err
	}
	k.State = Ready
	if len(k.Results) > 0 {
		k.State = Changed
	}
	var last time.Time
	for _, model := range models {
		for _, thorough := range []bool{true, false} {
			if err := k.look(&Test{Suite: k.Suite, Skill: k.Skill, Model: model, Thorough: thorough, Folder: folder}, &last); err != nil {
				return err
			}
			if !k.Suite.isSmall(false) { // A check of the opening has only one kind.
				break
			}
		}
	}
	return lastCheck(folder, k.Suite, k.Skill)
}

// look takes the state of the runs of one model, when they are about the test and the skill as they are now. Runs that can
// go on matter most, and then the last ones.
func (k *Known) look(t *Test, last *time.Time) error {
	n, err := t.last()
	if err != nil || n == 0 {
		return err
	}
	t.place(n)
	info, err := os.Stat(filepath.Join(t.Folder, markName))
	if err != nil {
		return fmt.Errorf("read the test %s: %w", k.Name, err)
	}
	report, why, err := t.end()
	if err != nil {
		return err
	}
	state, at, done := Finished, info.ModTime(), 0
	switch {
	case report != nil:
		at = report.FinishedAt
	case why != "":
		state = Over
	default:
		state = Started
	}
	if state != Finished {
		if done, err = t.done(); err != nil {
			return err
		}
	}
	if k.State == Started && state != Started || (k.State == Started || state != Started) && at.Before(*last) {
		return nil
	}
	k.State, k.Why, k.Model, k.Thorough, k.Done, *last = state, why, t.Model, t.Thorough && k.Suite.isSmall(false), done, at
	return nil
}

// keep sets Results.
func (k *Known) keep(reports []Report) {
	for i := range reports {
		k.Results = append(k.Results, Result{
			Report:       reports[i],
			SkillChanged: k.Skill == nil || reports[i].SkillMark != k.Skill.Mark, TestChanged: k.Suite == nil || reports[i].SuiteMark != k.Suite.mark(),
		})
	}
	rank := func(r *Result) int {
		switch {
		case r.SkillChanged:
			return 2
		case r.TestChanged:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(k.Results, func(a, b Result) int { return cmp.Compare(rank(&a), rank(&b)) }) //nolint:gocritic // hugeParam: a few.
	type kind struct {
		model               string
		hasVerdict, isSmall bool
	}
	has := map[kind]bool{}
	k.Results = slices.DeleteFunc(k.Results, func(r Result) bool { //nolint:gocritic // As above.
		is := kind{r.Model, r.HasVerdict(), r.IsSmall()}
		isOld := has[is]
		has[is] = true
		return isOld
	})
	slices.SortStableFunc(k.Results, func(a, b Result) int { return b.FinishedAt.Compare(a.FinishedAt) }) //nolint:gocritic // As above.
}

// reportsIn reads all reports of a test, the newest first, and the models that have runs. A damaged one is left out.
func reportsIn(folder string) (reports []Report, models []string, err error) {
	marks, err := globIn(folder, "*/"+markName)
	if err != nil {
		return nil, nil, err
	}
	for _, mark := range marks {
		model, err := os.ReadFile(mark) //nolint:gosec // G304: in the folder of Continua.
		if err != nil {
			return reports, nil, fmt.Errorf("read the results: %w", err)
		}
		models = append(models, string(model))
		report, _, err := (&Test{Folder: filepath.Dir(mark)}).end()
		if err != nil {
			return reports, nil, err
		}
		if report != nil {
			reports = append(reports, *report)
		}
	}
	slices.SortFunc(reports, func(a, b Report) int { return b.FinishedAt.Compare(a.FinishedAt) }) //nolint:gocritic // hugeParam: a few.
	slices.Sort(models)
	return reports, slices.Compact(models), nil
}

// aboutOf is the skill and the project in a file that has a fault, as far as anybody can read it.
func aboutOf(folder string) (skill, project string) {
	file, err := os.Open(filepath.Join(folder, FileName)) //nolint:gosec // G304: in the folder of Continua.
	if err != nil {
		return "", ""
	}
	defer func() { _ = file.Close() }()
	text := json.NewDecoder(io.LimitReader(file, mostSuite))
	if start, err := text.Token(); err != nil || start != json.Delim('{') {
		return "", ""
	}
	for text.More() {
		name, err := text.Token()
		if err != nil {
			break
		}
		var value json.RawMessage
		if text.Decode(&value) != nil {
			break
		}
		switch name { // A value of another kind leaves it empty.
		case "skill":
			_ = json.Unmarshal(value, &skill)
		case "project":
			_ = json.Unmarshal(value, &project)
		}
	}
	return skill, project
}

// checkedName is the file with what the last check of a test found. It is not there after a check without a fault.
const checkedName = "check.txt"

// noteCheck keeps the fault that a check found for the list, with a mark of what was checked, and returns it.
func noteCheck(ctx context.Context, folder string, s *Suite, skill *Skill, fault error) error {
	name := filepath.Join(folder, checkedName)
	switch {
	case ctx.Err() != nil: // The check did not come to its end.
		return fault
	case fault != nil:
		return errors.Join(fault, replaceFile(folder, checkedName, []byte(hash(s.mark(), skill.Mark)+"\n"+fault.Error())))
	}
	if err := os.Remove(name); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// lastCheck is the fault that the last check found with the test and the skill as they are now. It has the day, because
// the project can be another one since then.
func lastCheck(folder string, s *Suite, skill *Skill) error {
	name := filepath.Join(folder, checkedName)
	text, err := os.ReadFile(name) //nolint:gosec // G304: in the folder of Continua.
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if mark, fault, _ := strings.Cut(string(text), "\n"); mark == hash(s.mark(), skill.Mark) {
		info, err := os.Stat(name)
		if err != nil {
			return err
		}
		return fmt.Errorf("the check on %s found: %s", info.ModTime().Format("2 January 2006"), fault)
	}
	return nil
}

// readSuite reads the file of a test. Its project is the real path, because the lock closes paths, not links to them.
func readSuite(folder string) (*Suite, error) {
	info, err := os.Stat(filepath.Join(folder, FileName))
	if err != nil {
		return nil, err
	}
	if info.Size() > mostSuite {
		return nil, fmt.Errorf("%w: the file is too large", ErrSuite)
	}
	text, err := os.ReadFile(filepath.Join(folder, FileName)) //nolint:gosec // G304: in the folder of Continua.
	if err != nil {
		return nil, err
	}
	suite, err := Parse(text)
	if err != nil {
		return nil, err
	}
	project, err := filepath.EvalSymlinks(suite.Project)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: the folder %s of the project is not there", ErrSuite, suite.Project)
	}
	if err != nil {
		return nil, fmt.Errorf("the project of the test: %w", err)
	}
	suite.Project = project
	return suite, nil
}
