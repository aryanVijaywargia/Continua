package changetest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/skilltest"
)

// Place is where the tests are on this computer. The pages and the command ask it the same, so no page offers a test that
// the command does not start.
type Place struct {
	Home   string
	Person *skilltest.Person
	// Data is the folder of Continua, which no run may read.
	Data string

	why error // Why no test can start here.
	// apart has what skilltest.Apart said about each project.
	apart map[string]error
}

// PlaceOf reads the settings of the person. data is the folder of Continua.
func PlaceOf(data string) *Place {
	p := &Place{Data: data}
	if place, err := filepath.EvalSymlinks(data); err == nil { // The lock closes paths, not links to them.
		p.Data = place
	}
	home, err := os.UserHomeDir()
	if err == nil {
		p.Home, err = filepath.EvalSymlinks(home)
	}
	if err == nil {
		p.Person, err = skilltest.ReadPerson(os.Environ(), p.Home)
	}
	if err != nil {
		p.why = fmt.Errorf("%w: %w", ErrNoTest, err)
	}
	return p
}

// runs is the folder of the copies for the test of a change.
func (p *Place) runs(change *coding.SetupChange) string {
	return skillsuite.RunsIn(p.Home, folderOf(p.Data, change))
}

// canHold finds what would stop each run of a test, before there is a copy. runs is the folder for the copies.
func (p *Place) canHold(ctx context.Context, change *coding.SetupChange, runs string) error {
	if p.why != nil {
		return p.why
	}
	project := change.Project
	for _, folder := range []string{p.Home, runs} { // The copies would have each other.
		if skilltest.IsWithin(project, folder) {
			return fmt.Errorf("%w: the project %s has %s in it", ErrNoTest, project, folder)
		}
	}
	why, isKnown := p.apart[project]
	if !isKnown {
		why = skilltest.Apart(ctx, project, p.Data)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p.apart == nil {
			p.apart = map[string]error{}
		}
		p.apart[project] = why
	}
	if why != nil {
		return fmt.Errorf("%w: the copies of the project could get data of Continua, which is in %s: %w", ErrNoTest, p.Data, why)
	}
	lock := &skilltest.Lock{Run: filepath.Join(runs, "1", "copy"), Home: p.Home, Person: p.Person, Closed: []string{project, p.Data}}
	from := project
	isPaused, err := isPaused(folderOf(p.Data, change))
	if err != nil {
		return err
	}
	if isPaused { // It has its copies already, with the instructions and settings from its start.
		from = lock.Run
	}
	if err := lock.CanHold(from); err != nil {
		return fmt.Errorf("%w: %w", ErrNoTest, err)
	}
	if isPaused {
		return nil
	}
	if err := canBeWithout(change); err != nil && !errors.Is(err, ErrNoTest) {
		return fmt.Errorf("%w: %w", ErrNoTest, err)
	} else if err != nil {
		return err
	}
	return nil
}

// isPaused reports whether a test has runs and no end.
func isPaused(folder string) (bool, error) {
	last, err := lastStart(folder)
	if err != nil || last == 0 {
		return false, err
	}
	started := filepath.Join(folder, strconv.Itoa(last))
	report, why, err := endOf(started)
	if err != nil || report != nil || why != "" {
		return false, err
	}
	done, err := runsIn(started)
	return done > 0, err
}

// instructionFiles are those in which Claude Code can find the line.
var instructionFiles = []string{"CLAUDE.md", "AGENTS.md", filepath.Join(".claude", "CLAUDE.md"), "CLAUDE.local.md"}

// canBeWithout tries to take the line out of copies of only the files with instructions.
func canBeWithout(change *coding.SetupChange) error {
	name, err := nameOfFile(change)
	if err != nil {
		return err
	}
	folder, err := os.MkdirTemp("", "c-")
	if err != nil {
		return fmt.Errorf("make a folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(folder) }()
	for _, file := range append([]string{name}, instructionFiles...) {
		text, err := os.ReadFile(filepath.Join(change.Project, file)) //nolint:gosec // G304: the instructions of the person.
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		to := filepath.Join(folder, file)
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(to), 0o700), os.WriteFile(to, text, 0o600)); err != nil {
			return fmt.Errorf("copy %s: %w", file, err)
		}
	}
	return takeOut(change, folder, name)
}

// nameOfFile is the name in the project of the file with the line.
func nameOfFile(change *coding.SetupChange) (string, error) {
	name, err := filepath.Rel(change.Project, change.Edit.File)
	if err != nil || !filepath.IsLocal(name) {
		return "", fmt.Errorf("%w: the line is in a file outside of the project", ErrNoTest)
	}
	return name, nil
}

// takeOut takes the line out of a copy of the project. name is that of its file.
func takeOut(change *coding.SetupChange, folder, name string) error {
	undo := *change.Edit
	undo.Project, undo.File = folder, filepath.Join(folder, name)
	if err := undo.Undo(); err != nil {
		return fmt.Errorf("take the line out of the copy: %w", err)
	}
	for _, file := range instructionFiles {
		// The same line for another agent can be in its own file, and Claude Code can read that too.
		if err := agentsetup.Advice(folder, filepath.Join(folder, file), change.Name).Undo(); err != nil {
			return fmt.Errorf("look for the line in a copy of %s: %w", file, err)
		}
		if text, err := os.ReadFile(filepath.Join(folder, file)); err == nil && strings.Contains(string(text), lineOf(change)) { //nolint:gosec // G304: in the copy.
			return fmt.Errorf("%w: the line is in %s one more time, so no run can be without it", ErrNoTest, file)
		}
	}
	return nil
}
