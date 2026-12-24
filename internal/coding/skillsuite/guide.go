package skillsuite

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/coding/skilltest"
)

//go:embed guide.md
var guide string

// FolderName is the folder of all tests in the one of Continua.
const FolderName = "skill-tests"

// ChangesFolder is the folder of the tests of changes, see internal/coding/changetest. All of it is of Continua.
const ChangesFolder = "change-tests"

// Guide says how to write a test. It is for the person's agent. data is the folder of Continua.
func Guide(data string) string {
	return strings.Replace(guide, "%s", fmt.Sprintf(`Write it to `+"`%s/<name>/test.json`"+`. The folder is outside of the project on purpose, so that no run finds the
answers. Choose a short name of small letters, digits and dashes. Then run `+"`continua skills check <name>`"+`, which costs
nothing, and repair what it says.
`, filepath.Join(data, FolderName)), 1)
}

// ToolGuide is Guide for an agent that has a tool to save the test.
func ToolGuide(tool string) string {
	return strings.Replace(guide, "%s", fmt.Sprintf(`Call `+"`%s`"+` with a `+"`name`"+` (small letters, digits and dashes) and the `+"`test`"+`. It saves the test outside of the
project, so that no run finds the answers, and tries its checks, which costs nothing. Repair what it says and call it
again with the same name.
`, tool), 1)
}

// Results are the folders with what all tests came to. data is the folder of Continua.
func Results(data string) (folders []string, err error) {
	marks, err := globIn(filepath.Join(data, FolderName), "*/*/"+markName)
	for _, mark := range marks {
		folders = append(folders, filepath.Dir(mark))
	}
	return folders, err
}

// AllTests are the tests that a person has, held so that none can start or go on.
type AllTests struct {
	// leftovers are the results, with the texts of the projects in them, and copies of projects that a killed test left.
	leftovers []string
	release   []func() error
}

// HoldAll takes hold of all tests until Release. While one runs, the error is skilltest.ErrBusy.
func HoldAll(data string) (all *AllTests, err error) {
	if place, err := filepath.EvalSymlinks(data); err == nil { // As a test finds its own folder.
		data = place
	}
	results, err := Results(data)
	if err != nil {
		return nil, err
	}
	files, err := globIn(filepath.Join(data, FolderName), "*/"+FileName)
	if err != nil {
		return nil, err
	}
	home, homeErr := os.UserHomeDir()
	if homeErr == nil {
		home, homeErr = filepath.EvalSymlinks(home)
	}
	all = &AllTests{leftovers: results}
	tests := map[string]bool{}
	for _, name := range slices.Concat(files, results) { // A check leaves no results, and a test can be deleted before them.
		tests[filepath.Dir(name)] = true
	}
	for _, test := range sorted(tests) {
		if checked := filepath.Join(test, checkedName); isThere(checked) {
			all.leftovers = append(all.leftovers, checked)
		}
		hasResults := slices.ContainsFunc(results, func(folder string) bool { return filepath.Dir(folder) == test })
		for _, name := range []string{lockName, checkLockName} {
			release, err := skilltest.Hold(filepath.Join(test, name))
			if errors.Is(err, fs.ErrPermission) && !hasResults { // Nothing can run in it, and nothing is to delete.
				continue
			}
			if err != nil {
				all.Release()
				return nil, fmt.Errorf("the skill test %s: %w", filepath.Base(test), err)
			}
			all.release = append(all.release, release)
		}
		if homeErr != nil { // Nobody knows where copies of a killed test could be.
			continue
		}
		runs := RunsIn(home, test)
		for _, folder := range []string{runs, checksIn(runs)} {
			if isThere(folder) {
				all.leftovers = append(all.leftovers, folder)
			}
		}
	}
	if err := all.holdChanges(data, home); err != nil {
		all.Release()
		return nil, err
	}
	return all, nil
}

// holdChanges does the same with the tests of changes. home is empty when nobody knows it.
func (a *AllTests) holdChanges(data, home string) error {
	locks, err := globIn(filepath.Join(data, ChangesFolder), "change_*/"+lockName)
	if err != nil {
		return err
	}
	for _, lock := range locks {
		test := filepath.Dir(lock)
		release, err := skilltest.Hold(lock)
		if err != nil {
			return fmt.Errorf("the test of %s: %w", filepath.Base(test), err)
		}
		a.release = append(a.release, release)
		starts, err := globIn(test, "[0-9]*")
		if err != nil {
			return err
		}
		a.leftovers = append(a.leftovers, starts...)
		if home == "" {
			continue
		}
		if runs := RunsIn(home, test); isThere(runs) {
			a.leftovers = append(a.leftovers, runs)
		}
	}
	return nil
}

func isThere(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}

// HasLeftovers says if Forget has something to delete.
func (a *AllTests) HasLeftovers() bool { return len(a.leftovers) > 0 }

// Forget deletes the results of all tests and what killed ones left. The tests themselves stay, because the person or
// their agent wrote them.
func (a *AllTests) Forget() error {
	for _, folder := range a.leftovers {
		if err := takeAway(folder); err != nil {
			return fmt.Errorf("delete the results of the tests: %w", err)
		}
	}
	return nil
}

// Release lets tests start again.
func (a *AllTests) Release() {
	for _, release := range a.release {
		_ = release()
	}
}
