package skillsuite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/coding/skilltest"
)

// Skill is the skill of a test, as it is on the disk.
type Skill struct {
	Name string
	// Folder is where its files really are.
	Folder string
	// IsPersonal is true for a skill that the person has in all projects.
	IsPersonal bool
	Text       string
	// Mark changes with each change of one of its files.
	Mark string
}

// Find looks for the skill in the project and in the folder of Claude Code, which is most often ~/.claude.
func (s *Suite) Find(config string) (*Skill, error) { return s.find(config, markOf) }

func (s *Suite) find(config string, markOf func(folder string) (string, error)) (*Skill, error) {
	var found []*Skill
	for _, place := range []struct {
		folder     string
		isPersonal bool
	}{{filepath.Join(s.Project, ".claude"), false}, {config, true}} {
		folder, err := filepath.EvalSymlinks(filepath.Join(place.folder, "skills", s.Skill))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("look for the skill: %w", err)
		}
		text, err := os.ReadFile(filepath.Join(folder, "SKILL.md")) //nolint:gosec // G304: a skill of the person.
		if err != nil {
			return nil, fmt.Errorf("read the skill: %w", err)
		}
		mark, err := markOf(folder)
		if err != nil {
			return nil, fmt.Errorf("read the skill: %w", err)
		}
		if onlyByPerson.MatchString(headOf(string(text))) {
			return nil, fmt.Errorf("%w: only you can start the skill %s, so an agent never opens it on its own", ErrSuite, s.Skill)
		}
		found = append(found, &Skill{Name: s.Skill, Folder: folder, IsPersonal: place.isPersonal, Text: string(text), Mark: mark})
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("%w: there is no skill %s in %s, and none in %s", ErrSuite, s.Skill, s.Project, config)
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("%w: the skill %s is in the project and in %s, so nobody could say which one was tested", ErrSuite, s.Skill, config)
}

// OnBothSides says what else can teach an agent the rules of the skill, also on the side without it, or "" when there is
// nothing. A test can't show what the skill adds to these.
func (t *Test) OnBothSides() string {
	others := []string{}
	for _, name := range []string{"CLAUDE.md", "CLAUDE.local.md", ".claude/CLAUDE.md", ".claude/rules"} {
		if isThere(filepath.Join(t.Suite.Project, filepath.FromSlash(name))) {
			others = append(others, name)
		}
	}
	for name, words := range map[string]string{"CLAUDE.md": "the person's own CLAUDE.md", "rules": "the person's own rules"} {
		if isThere(filepath.Join(t.Person.Config, name)) {
			others = append(others, words)
		}
	}
	slices.Sort(others)
	for _, folder := range []string{filepath.Join(t.Suite.Project, ".claude"), t.Person.Config} {
		skills, err := os.ReadDir(filepath.Join(folder, "skills"))
		if err != nil {
			continue
		}
		for _, skill := range skills {
			name := skill.Name()
			if _, err := os.Stat(filepath.Join(folder, "skills", name, "SKILL.md")); err == nil && name != t.Suite.Skill {
				others = append(others, "the skill "+name)
			}
		}
	}
	if len(others) == 0 {
		return ""
	}
	return "The side without the skill can still use " + strings.Join(others, ", ") + ". A rule that is there too makes no difference in this test."
}

// onlyByPerson is the setting of a skill that an agent can't open.
var onlyByPerson = regexp.MustCompile(`(?m)^disable-model-invocation:\s*["']?true\b`)

// headOf is the part of SKILL.md with its settings.
func headOf(text string) string {
	head, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(text), "---"), "\n---")
	return head
}

// markOf is a hash of the names and texts of all files in a folder, without what programs leave behind.
func markOf(folder string) (string, error) {
	names, err := filesOf(folder)
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, 2*len(names))
	for _, name := range sorted(names) {
		if leftovers.MatchString(name) {
			continue
		}
		sum, err := sumOf(filepath.Join(folder, filepath.FromSlash(name)))
		if err != nil {
			return "", err
		}
		parts = append(parts, name, sum)
	}
	return hash(parts...), nil
}

// sumOf is a hash of a file, or "" for what is no file, such as a link to a folder. A pipe would never end.
func sumOf(name string) (sum string, err error) {
	if info, err := os.Stat(name); err != nil || !info.Mode().IsRegular() {
		return "", err
	}
	file, err := os.Open(name) //nolint:gosec // G304: in the skill of the person.
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	of := sha256.New()
	_, err = io.Copy(of, file)
	return hex.EncodeToString(of.Sum(nil)), err
}

func sorted(names map[string]bool) []string {
	all := make([]string, 0, len(names))
	for name := range names {
		all = append(all, name)
	}
	slices.Sort(all)
	return all
}

// Prove looks if the checks of each task tell a good answer from a bad one. It runs nothing of the project and asks no
// model. project is the folder that the copies are made from,
// with its ignore rules beside it.
func (s *Suite) Prove(ctx context.Context, project string) error {
	wrong := []string{}
	for i := range s.Tasks {
		t := &s.Tasks[i]
		texts, ok := map[string]map[string]*string{}, true
		for side, files := range map[string]Files{"right": t.Right, "wrong": t.Wrong} {
			made, not := files.texts(startOf(project))
			for _, why := range not {
				wrong, ok = append(wrong, t.Name+", "+side+": "+why), false
			}
			var err error
			if texts[side], err = t.counting(ctx, project, made); err != nil {
				return err
			}
		}
		if !ok {
			continue
		}
		right, almost := texts["right"], texts["wrong"]
		for j := range t.Checks {
			c := &t.Checks[j]
			for _, place := range c.In {
				if folder := (&Check{In: []string{place + "/"}}); !strings.HasSuffix(place, "/") && (folder.isInAny(right) || folder.isInAny(almost) || isFolderIn(project, place)) {
					wrong, ok = append(wrong, fmt.Sprintf(`%s, check %d: %s is a folder, so write "%s/"`, t.Name, j+1, place, place)), false
				}
			}
			if ok && len(c.In) > 0 && !c.isInAny(right) && !c.isInAny(almost) {
				wrong = append(wrong, fmt.Sprintf("%s, check %d: neither the right nor the wrong answer has a file%s, so nobody can see if the check works", t.Name, j+1, c.inWords()))
			}
		}
		if t.grade(answer(nil, project)) == "" {
			wrong = append(wrong, t.Name+": all checks hold before anybody did the task")
		}
		if why := t.grade(answer(right, project)); why != "" {
			wrong = append(wrong, t.Name+": the right answer fails: "+why+t.hint(project, answer(right, project)))
		}
		if t.grade(answer(almost, project)) == "" {
			wrong = append(wrong, t.Name+": the wrong answer passes, so the checks do not see what is wrong with it")
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("%w:\n- %s", ErrSuite, strings.Join(wrong, "\n- "))
	}
	return nil
}

func isFolderIn(project, name string) bool {
	info, err := os.Stat(filepath.Join(project, filepath.FromSlash(name)))
	return err == nil && info.IsDir()
}

func (c *Check) isInAny(files map[string]*string) bool {
	for name, text := range files {
		if text != nil && c.isIn(name) {
			return true
		}
	}
	return false
}

// hint helps with a check that finds a text which the file had before the task, and may keep.
func (t *Task) hint(project string, o *outcome) string {
	for i := range t.Checks {
		c := &t.Checks[i]
		if c.look(o) == "" {
			continue
		}
		if before := answer(nil, project); c.File != "" && (c.Lacks != "" || c.MatchesNot != "") && c.look(before) != "" && before.had(c.File) {
			return `. The file had it before the task too. If some of it may stay, use "has" or "matches" with "most", the number that may be left`
		}
		break
	}
	return ""
}

// counting are the files of an answer that count as changes, as after a run.
func (t *Task) counting(ctx context.Context, project string, files map[string]*string) (map[string]*string, error) {
	made := make([]string, 0, len(files))
	for name := range files {
		if _, err := os.Lstat(filepath.Join(project, filepath.FromSlash(name))); errors.Is(err, fs.ErrNotExist) {
			made = append(made, name)
		}
	}
	out, err := leftOut(ctx, project, made, t.Checks)
	if err != nil {
		return nil, err
	}
	kept := maps.Clone(files)
	for name := range out {
		delete(kept, name)
	}
	return kept, nil
}

var errNoLine = fmt.Errorf("%w: the skill has no line of its own of 40 letters or more, so nobody could see that a run without it read it", skilltest.ErrLock)

// linesIn returns the lines by which a run without the skill shows that it saw it. Those that a file of the project has
// too say nothing. copied is a copy without the skill.
func (k *Skill) linesIn(ctx context.Context, copied string) ([]string, error) {
	names, err := filesOf(copied)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(copied)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	all := skilltest.LinesOf(k.Text)
	lines := slices.Clone(all)
	for _, name := range sorted(names) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		text, err := readIn(root, name)
		if err != nil {
			continue
		}
		isThere := func(line string) bool { return strings.Contains(text, line) }
		if found := len(all) - len(slices.DeleteFunc(slices.Clone(all), isThere)); found > 1 {
			return nil, fmt.Errorf("%w: %s has the text of the skill too, so the side without it could read it there", skilltest.ErrLock, name)
		}
		lines = slices.DeleteFunc(lines, isThere)
	}
	if len(lines) == 0 {
		return nil, errNoLine
	}
	return lines, nil
}
