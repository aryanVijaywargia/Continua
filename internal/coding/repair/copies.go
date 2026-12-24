package repair

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/coding/helper"
	"github.com/continua-ai/continua/internal/coding/skilltest"
)

const (
	maxFile = 1 << 20
	// maxFiles and maxBytes are for one skill. What is over them stays out of the copy.
	maxFiles = 300
	maxBytes = 8 << 20
	// maxChanged is more than a person looks through.
	maxChanged = 100
)

// skillCopy is a skill in the folder of the agent.
type skillCopy struct {
	answers.RepairTarget
	// from is the folder of the skill, and to that of the copy. main is the name of the file with the skill.
	from, to, main string
	// before has the files as they were, by their path in the folder.
	before map[string][]byte
	// left are those that are not in the copy.
	left []string
}

// skillJob is the repair of skills.
type skillJob struct {
	targets []answers.RepairTarget
	copies  []skillCopy
}

func (j *skillJob) prepare(folder string) (err error) {
	j.copies, err = copySkills(j.targets, folder)
	return err
}

func (j *skillJob) task(string) *helper.Task {
	task := &helper.Task{Prompt: promptFor(j.copies)}
	for i := range j.copies {
		task.Read = append(task.Read, j.copies[i].Read...)
	}
	return task
}

func (j *skillJob) result(_, says string) (*coding.Repair, error) {
	end := &coding.Repair{Says: shownPaths(says, j.copies)}
	for i := range j.copies {
		files, err := j.copies[i].changed()
		if err != nil {
			return nil, err
		}
		end.Files = append(end.Files, files...)
	}
	if len(end.Files) > maxChanged {
		return nil, helper.Problem(fmt.Sprintf("The agent changed %d files, which is too much for a repair, so Continua took nothing of it.", len(end.Files)))
	}
	return end, nil
}

var notInNames = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// copySkills puts a copy of each skill into the folder. A command file goes alone: beside it are other commands.
func copySkills(targets []answers.RepairTarget, folder string) ([]skillCopy, error) {
	copies := make([]skillCopy, 0, len(targets))
	for i := range targets {
		c := skillCopy{RepairTarget: targets[i], from: filepath.Dir(targets[i].File), main: filepath.Base(targets[i].File), before: map[string][]byte{}}
		c.to = filepath.Join(folder, fmt.Sprintf("%d-%s", i+1, strings.Trim(notInNames.ReplaceAllString(c.Skill, "-"), ".-")))
		if c.Project != "" && !agentsetup.IsInside(c.Project, c.File) {
			return nil, fmt.Errorf("copy the skill %s: %w", c.Skill, agentsetup.ErrOutside)
		}
		if err := c.fill(); err != nil {
			return nil, fmt.Errorf("copy the skill %s: %w", c.Skill, err)
		}
		copies = append(copies, c)
	}
	return copies, nil
}

func (c *skillCopy) fill() error {
	if c.main != "SKILL.md" {
		return c.put(c.main)
	}
	size := 0
	return filepath.WalkDir(c.from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(c.from, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == "node_modules" || entry.Name() == ".venv" {
				c.left = append(c.left, name)
				return fs.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		isMain := name == c.main
		if !isMain && (skilltest.IsSecret(name) || !info.Mode().IsRegular() || info.Size() > maxFile || len(c.before) >= maxFiles || size+int(info.Size()) > maxBytes) {
			c.left = append(c.left, name)
			return nil
		}
		size += int(info.Size())
		return c.put(name)
	})
}

func (c *skillCopy) put(name string) error {
	path := filepath.Join(c.from, name)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return fmt.Errorf("%w: %s", agentsetup.ErrUnknownForm, name)
	}
	data, err := os.ReadFile(path) //nolint:gosec // G304: a file of a skill of the user.
	if err != nil {
		return err
	}
	to := filepath.Join(c.to, name)
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	c.before[name] = data
	return os.WriteFile(to, data, 0o600)
}

// leftOut is true for a file, or a folder with it, that is not in the copy: the agent can't know what is there.
func (c *skillCopy) leftOut(name string) bool {
	return slices.ContainsFunc(c.left, func(left string) bool {
		return name == left || strings.HasPrefix(name, left+string(filepath.Separator))
	})
}

// changed compares the copy with what it was. What the agent deleted stays in the skill.
func (c *skillCopy) changed() (files []coding.RepairFile, err error) {
	err = filepath.WalkDir(c.to, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(c.to, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || c.leftOut(name) || c.main != "SKILL.md" && name != c.main {
			return nil
		}
		if info.Size() > maxFile {
			return helper.Problem(fmt.Sprintf("The agent wrote a very large file, %s, so Continua took nothing of its work.", name))
		}
		data, err := os.ReadFile(path) //nolint:gosec // G304: in our own folder.
		if err != nil {
			return err
		}
		before, wasThere := c.before[name]
		if wasThere && bytes.Equal(before, data) || !utf8.Valid(data) || !utf8.Valid(before) {
			return nil
		}
		after := string(data)
		file := coding.RepairFile{Skill: c.Skill, Replacement: agentsetup.Replacement{File: filepath.Join(c.from, name), Project: c.Project, After: &after}}
		if wasThere {
			text := string(before)
			file.Before = &text
		}
		files = append(files, file)
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // It deleted its copy.
	}
	return files, err
}
