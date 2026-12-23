package skillsuite

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
func (s *Suite) Find(config string) (*Skill, error) {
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

// markOf is a hash of the names and texts of all files in a folder.
func markOf(folder string) (string, error) {
	names, err := filesOf(folder)
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, 2*len(names))
	for _, name := range sorted(names) {
		text, err := os.ReadFile(filepath.Join(folder, filepath.FromSlash(name))) //nolint:gosec // G304: in the skill.
		if err != nil {
			return "", err
		}
		parts = append(parts, name, string(text))
	}
	return hash(parts...), nil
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
// model. project is the folder that the copies are made from.
func (s *Suite) Prove(project string) error {
	start, wrong := startOf(project), []string{}
	for i := range s.Tasks {
		t := &s.Tasks[i]
		if t.grade(answer(nil, start)) == "" {
			wrong = append(wrong, t.Name+": all checks hold before anybody did the task")
		}
		if why := t.grade(answer(t.Right, start)); why != "" {
			wrong = append(wrong, t.Name+": the right answer fails: "+why)
		}
		if t.grade(answer(t.Wrong, start)) == "" {
			wrong = append(wrong, t.Name+": the wrong answer passes, so the checks do not see what is wrong with it")
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("%w:\n- %s", ErrSuite, strings.Join(wrong, "\n- "))
	}
	return nil
}

// linesIn looks for the lines of the skill in a copy without it, and returns those that only the skill has.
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
	lines := linesOf(k.Text, func(yield func(string) bool) {
		for name := range names {
			if text, err := readIn(root, name); ctx.Err() != nil || err == nil && !yield(text) {
				return
			}
		}
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("%w: the skill has no line of its own of 40 letters or more, so nobody could see that a run without it read it", skilltest.ErrLock)
	}
	return lines, nil
}
