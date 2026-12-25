package skillsuite

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/continua-ai/continua/internal/coding/skilltest"
)

// markName is in each folder with results, and has the name of the model. Only a folder with it is ours to delete.
const markName = "made-by-continua"

// ErrChanged is for a skill that the person changed during its test.
var ErrChanged = errors.New("the skill was changed during the test, so new runs would not belong to the old ones; the next start is a new test, or goes on when the skill is as it was before")

// isModel is for the full name of a model. Behind a short one can be another model tomorrow.
var isModel = regexp.MustCompile(`^claude-[a-z0-9.-]*\d[a-z0-9.-]*$`)

// Check proves the checks of the test on the project as it is now, and that its runs can be locked in. It touches no
// results, so it can run during a test.
func (t *Test) Check(ctx context.Context) error {
	release, err := skilltest.Hold(filepath.Join(t.Folder, checkLockName))
	if err != nil {
		return fmt.Errorf("check the test: %w", err)
	}
	defer func() { _ = release() }()
	return noteCheck(ctx, t.Folder, t.Suite, t.Skill, t.check(ctx))
}

func (t *Test) check(ctx context.Context) error {
	if err := t.canStart(ctx); err != nil {
		return err
	}
	folder := checksIn(t.Runs)
	if err := takeAway(folder); err != nil { // From a check that was killed.
		return err
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return fmt.Errorf("make the folder of the check: %w", err)
	}
	defer func() { _ = takeAway(folder) }()
	project := filepath.Join(folder, "project")
	if err := t.copyProject(ctx, project); err != nil {
		return err
	}
	_, err := t.prove(ctx, project, filepath.Join(folder, "copy"))
	return err
}

// checksIn is the folder for the copies of a check, beside that of the runs.
func checksIn(runs string) string { return filepath.Join(filepath.Dir(runs), hash(runs, "check")) }

// Prepare makes the copy of the project that all runs start from, and proves the checks on it. A test that was stopped
// goes on with the copy that it has, also with isAgain, so that no run is lost. After a finished one, and one that can't
// go on, isAgain starts a new one. Without it, the report of a finished test comes back. No other process can use the
// test until Close.
func (t *Test) Prepare(ctx context.Context, isAgain bool) (report *Report, err error) {
	if err := t.canStart(ctx); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(t.Folder, 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the test: %w", err)
	}
	if t.release, err = skilltest.Hold(filepath.Join(t.Folder, lockName)); err != nil {
		return nil, err
	}
	report, err = t.choose(isAgain)
	if err != nil || report != nil {
		return report, err
	}
	// Copies from a test that was killed.
	if err := takeAway(t.Runs); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(t.Runs, 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the runs: %w", err)
	}
	if err := os.MkdirAll(t.Folder, 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the test: %w", err)
	}
	if err := os.WriteFile(filepath.Join(t.Folder, markName), []byte(t.Model), 0o600); err != nil {
		return nil, fmt.Errorf("make the folder of the test: %w", err)
	}
	done, err := t.done()
	if err != nil {
		return nil, err
	}
	if done == 0 { // A copy from before a stop can be older than the project.
		if err := t.copyProject(ctx, t.project); err != nil {
			return nil, err
		}
	} else {
		t.Say(fmt.Sprintf("This goes on with the test from before: %d runs are done, with the project as it was then.", done))
	}
	t.Say("Getting the packages that the project needs. This can take a minute.")
	// Of the folder of the project itself, because Git ignores these packages. A test that goes on takes them as they are now.
	if t.supplies, err = skilltest.Supply(ctx, t.Suite.Project, t.project, t.Home, filepath.Join(t.Runs, hash(t.Folder, "supplies")), t.Suite.Skill, t.Skill.Text); err != nil {
		return nil, err
	}
	if err := t.supplies.Complete(ctx, t.project); err != nil { // Or each run would seem to have changed these files.
		return nil, err
	}
	if len(t.supplies.About) > 0 {
		t.Say(fmt.Sprintf("To build and test the project the runs also get %s. The rest of your home folder stays closed for them. "+
			"As in any session in this project, the agent can read its packages, also private ones, and what it reads goes to the model.", list(t.supplies.About)))
	}
	if private := t.supplies.Private; len(private) > 0 {
		t.Say(fmt.Sprintf("These packages are private or not from a public server: %s.", list(private)))
	}
	if len(t.supplies.Missing) > 0 {
		t.Say(fmt.Sprintf("What the runs do not get, on both sides: %s.", list(t.supplies.Missing)))
	}
	t.lines, err = t.prove(ctx, t.project, filepath.Join(t.Runs, hash(t.Folder, "without")))
	if err == nil {
		t.lines = slices.DeleteFunc(t.lines, func(line string) bool { return slices.Contains(t.supplies.Known, line) })
		if len(t.lines) == 0 {
			err = errNoLine
		}
	}
	return nil, noteCheck(ctx, filepath.Dir(t.Folder), t.Suite, t.Skill, err)
}

// These are the files beside a test that one process at a time holds: for its runs, and for a check.
const lockName, checkLockName = "lock", "check.lock"

// Close lets other processes use the test. What Prepare made goes away when no run was done after it.
func (t *Test) Close() error {
	if t.release == nil {
		return nil
	}
	defer func() { _ = t.release() }()
	if t.project == "" {
		return nil
	}
	if done, err := t.done(); err != nil || done > 0 {
		return err
	}
	return errors.Join(takeAway(t.Folder), takeAway(t.Runs))
}

// canStart looks for what makes a test impossible, before any copy.
func (t *Test) canStart(ctx context.Context) error {
	if !isModel.MatchString(t.Model) {
		return fmt.Errorf("%q is not the full name of a model, such as claude-opus-5-6", t.Model)
	}
	switch project := t.Suite.Project; { // The copies would have the answers, or each other.
	case isIn(project, t.Home):
		return fmt.Errorf("%w: the project %s has your home folder in it", ErrSuite, project)
	case isIn(project, t.Data):
		return fmt.Errorf("%w: the project %s has the data folder of Continua in it, %s, where the right answers are. "+
			"Start Continua with CONTINUA_HOME set to a folder outside the project, and save the test there", ErrSuite, project, t.Data)
	case isIn(project, t.Runs):
		return fmt.Errorf("%w: the project %s has %s in it, where the copies for the runs are", ErrSuite, project, t.Runs)
	}
	if _, err := skilltest.State(ctx, t.Suite.Project); err != nil {
		return fmt.Errorf("%w: the project needs Git and at least one commit: %w", ErrSuite, err)
	}
	if !t.Skill.IsPersonal || !t.isLink() {
		return nil
	}
	for _, folder := range []string{t.Home, t.Suite.Project, t.Data, t.Person.Config} {
		if isIn(t.Skill.Folder, folder) {
			return fmt.Errorf("%w: the folder of the skill is a link to %s, which has %s in it", ErrSuite, t.Skill.Folder, folder)
		}
	}
	names, err := filesOf(t.Skill.Folder)
	if err != nil {
		return fmt.Errorf("read the skill: %w", err)
	}
	for name := range names {
		if name != "SKILL.md" && !leftovers.MatchString(name) {
			return fmt.Errorf("%w: %s is a link, and the lock lets no run read the other files of the skill there, such as %s. Put the folder of the skill itself in that place",
				ErrSuite, filepath.Join(t.Person.Config, "skills", t.Skill.Name), name)
		}
	}
	return nil
}

// isLink is true when the folder of a personal skill, or one above it, is a link.
func (t *Test) isLink() bool {
	return t.Skill.Folder != filepath.Join(t.Person.Config, "skills", t.Skill.Name)
}

// prove does all that can fail before the first run. It returns the lines by which a run without the skill shows that it
// saw it. without is a place for a copy for that side, which goes away.
func (t *Test) prove(ctx context.Context, project, without string) ([]string, error) {
	if err := t.Suite.Prove(ctx, project); err != nil {
		return nil, err
	}
	defer func() { _ = takeAway(without) }()
	if _, err := skilltest.Copy(ctx, project, without, t.Suite.Skill); err != nil {
		return nil, err
	}
	for _, with := range []bool{false, true} {
		lock := t.lock(without, with)
		if err := lock.Check(); err != nil {
			return nil, err
		}
		if _, err := lock.Settings(skilltest.AnyTemp); err != nil {
			return nil, err
		}
	}
	return t.Skill.linesIn(ctx, without)
}

func (t *Test) lock(run string, with bool) *skilltest.Lock {
	lock := &skilltest.Lock{Run: run, Home: t.Home, Person: t.Person, Closed: []string{t.Suite.Project, t.Data}, Supplies: t.supplies}
	if t.Skill.IsPersonal && !with {
		lock.Off = t.Skill.Name
		if t.isLink() {
			lock.Closed = append(lock.Closed, t.Skill.Folder)
		}
	}
	return lock
}

// choose finds the folder of the runs. Each new start has its own, whose name is made from all that must stay the same.
func (t *Test) choose(isAgain bool) (*Report, error) {
	last, err := t.last()
	if err != nil {
		return nil, err
	}
	root := t.Folder
	place := func(n int) {
		t.Folder = root
		t.place(n)
	}
	if last == 0 {
		place(1)
		return nil, nil //nolint:nilnil // There is no report yet.
	}
	place(last)
	report, why, err := t.end()
	if report != nil || why != "" { // No run starts from its copy of the project, which a kill can have left.
		if err := t.forgetProject(); err != nil {
			return nil, err
		}
	}
	switch {
	case err != nil:
		return nil, err
	case report != nil && !isAgain:
		return report, nil
	case why != "" && !isAgain:
		return nil, fmt.Errorf("%w: %s", skilltest.ErrOver, why)
	case report != nil, why != "":
		place(last + 1)
		return nil, nil //nolint:nilnil // As above.
	}
	if _, err := os.Stat(t.project); errors.Is(err, fs.ErrNotExist) { // Somebody deleted it.
		place(last + 1)
	}
	return nil, nil //nolint:nilnil // As above.
}

// place goes from the folder of the test to that of its nth start.
func (t *Test) place(n int) {
	is := []string{t.Suite.mark(), t.Skill.Mark, t.Model, strconv.Itoa(n)}
	if t.Suite.isSmall(t.Thorough) {
		is = append(is, "small")
	}
	t.Folder = filepath.Join(t.Folder, hash(is...))
	t.project = filepath.Join(t.Folder, "project")
}

// last is the number of the last start that has a run, or 0.
func (t *Test) last() (n int, err error) {
	for ; ; n++ {
		at := *t
		at.place(n + 1)
		if done, err := at.done(); err != nil || done == 0 {
			return n, err
		}
	}
}

// end is the report of a finished test, or why one can't go on, or nothing.
func (t *Test) end() (report *Report, why string, err error) {
	for _, name := range []string{resultName, overName} {
		data, err := os.ReadFile(filepath.Join(t.Folder, name)) //nolint:gosec // G304: in the folder of Continua.
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, "", fmt.Errorf("read the last result: %w", err)
		}
		if name == overName {
			return nil, string(data), nil
		}
		report = &Report{}
		if json.Unmarshal(data, report) != nil || report.Model == "" {
			return nil, "the file with its result is damaged", nil
		}
		if report.Verdict != nil {
			for i := range report.Verdict.Tasks { // One from before the small test.
				task := &report.Verdict.Tasks[i]
				task.RunsWithout = cmp.Or(task.RunsWithout, task.Runs)
			}
		}
		return report, "", nil
	}
	return nil, "", nil
}

// done counts the runs of the test, without those that Claude Code could not do, such as before a sign-in.
func (t *Test) done() (n int, err error) {
	logs, err := globIn(t.Folder, "*.jsonl")
	if err != nil {
		return 0, err
	}
	for _, name := range logs {
		data, err := os.ReadFile(name) //nolint:gosec // G304: in the folder of Continua.
		if err != nil {
			return 0, fmt.Errorf("read the results: %w", err)
		}
		_, results, _ := bytes.Cut(data, []byte("\n")) // The first line says which test it is.
		for line := range bytes.Lines(results) {
			var r skilltest.Result
			if json.Unmarshal(line, &r) == nil && !r.Broken.IsPause() {
				n++
			}
		}
	}
	return n, nil
}

// globIn is filepath.Glob in a folder whose own name can have signs of a pattern.
func globIn(folder, pattern string) ([]string, error) {
	names, err := fs.Glob(os.DirFS(folder), pattern)
	for i, name := range names {
		names[i] = filepath.Join(folder, filepath.FromSlash(name))
	}
	return names, err
}

// copyProject copies under another name first, so that a stop in the middle leaves no half copy.
func (t *Test) copyProject(ctx context.Context, to string) error {
	half := to + ".half"
	if err := errors.Join(takeAway(half), takeAway(to), takeAway(rulesOf(to))); err != nil {
		return err
	}
	copied, err := skilltest.Copy(ctx, t.Suite.Project, half, "")
	if err != nil {
		return err
	}
	if !t.Skill.IsPersonal {
		if _, err := os.Stat(filepath.Join(half, ".claude", "skills", t.Skill.Name, "SKILL.md")); err != nil {
			return fmt.Errorf("%w: a copy of the project does not have the skill, because its folder is a link to a place outside of the project or to one that Git ignores", ErrSuite)
		}
	}
	if len(copied.LeftOut) > 0 {
		t.Say(fmt.Sprintf("Not in the copies, because they can hold a secret or lead out of the project: %s", list(copied.LeftOut)))
	}
	if len(copied.Cleaned) > 0 {
		t.Say(fmt.Sprintf("In the copies an x is in the place of the keys in this code, so a test that needs one of them fails on both sides: %s", list(copied.Cleaned)))
	}
	if err := skilltest.SaveRules(ctx, t.Suite.Project, half, rulesOf(to)); err != nil {
		return err
	}
	return os.Rename(half, to)
}

// rulesOf is the place of the ignore rules beside a copy of a project.
func rulesOf(copied string) string { return copied + ".rules" }

// forgetProject takes away the copy that the runs start from.
func (t *Test) forgetProject() error {
	return errors.Join(takeAway(t.project), takeAway(rulesOf(t.project)))
}

func list(names []string) string {
	const most = 8
	text := ""
	for i, name := range names[:min(len(names), most)] {
		if i > 0 {
			text += ", "
		}
		text += name
	}
	if len(names) > most {
		text += fmt.Sprintf(" and %d more", len(names)-most)
	}
	return text
}

// isIn says if path is the folder or in it.
func isIn(folder, path string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && filepath.IsLocal(rel)
}

// isSameSkill looks at a personal skill, which each run reads from its own folder. One of the project is in the copy.
func (t *Test) isSameSkill() error {
	if !t.Skill.IsPersonal {
		return nil
	}
	err := t.readAgain()
	if err != nil { // An editor can take a file away for a moment while it writes it.
		time.Sleep(time.Second)
		err = t.readAgain()
	}
	return err
}

func (t *Test) readAgain() error {
	folder, err := filepath.EvalSymlinks(filepath.Join(t.Person.Config, "skills", t.Skill.Name))
	if err != nil {
		return fmt.Errorf("read the skill: %w", err)
	}
	mark, err := markOf(folder)
	if err != nil {
		return fmt.Errorf("read the skill: %w", err)
	}
	if folder != t.Skill.Folder || mark != t.Skill.Mark {
		return ErrChanged
	}
	return nil
}
