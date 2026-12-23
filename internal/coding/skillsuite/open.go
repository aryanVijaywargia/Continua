package skillsuite

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/continua-ai/continua/internal/coding/skilltest"
)

// Model is the one of a test when the person does not name another.
const Model = "claude-opus-5-6"

// testName is a name, not a path.
var testName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ErrNoTest is for a name without a test.
var ErrNoTest = errors.New("there is no such test")

func checkName(name string) error {
	if !testName.MatchString(name) {
		return fmt.Errorf("%q is not the name of a test: it has small letters, digits and dashes", name)
	}
	return nil
}

// Open reads a test in the folder of Continua, with the skill and the settings of the person as they are now. What it
// returns can be checked. For the runs it needs the program of Claude Code and Do.
func Open(data, name string) (*Test, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if place, err := filepath.EvalSymlinks(data); err == nil { // The lock closes paths, not links to them.
		data = place
	}
	folder := filepath.Join(data, FolderName, name)
	suite, err := readSuite(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s does not have a %s", ErrNoTest, folder, FileName)
	}
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return nil, err
	}
	person, err := skilltest.ReadPerson(os.Environ(), home)
	if err != nil {
		return nil, err
	}
	skill, err := suite.Find(person.Config)
	if err != nil {
		return nil, err
	}
	return &Test{
		Suite: suite, Skill: skill, Model: Model, Home: home, Person: person, Data: data, Folder: folder,
		Runs: RunsIn(home, folder), Say: func(string) {},
	}, nil
}

// Save writes the file of a test for the agent of the person. It never takes the place of a test of another project or
// skill, and it does not touch results.
func Save(data, name string, suite *Suite) error {
	if err := checkName(name); err != nil {
		return err
	}
	folder := filepath.Join(data, FolderName, name)
	if info, err := os.Lstat(folder); err == nil && !info.IsDir() {
		return fmt.Errorf("%w: %s is a link or a file, not the folder of a test, take a new name", ErrSuite, folder)
	}
	if _, err := os.Stat(filepath.Join(folder, FileName)); err == nil {
		switch skill, project := aboutOf(folder); {
		case skill == "":
			return fmt.Errorf("%w: there is a file for %s that nobody can read, take a new name", ErrSuite, name)
		case skill != suite.Skill || realPath(project) != realPath(suite.Project):
			return fmt.Errorf("%w: another test has the name %s, take a new one", ErrSuite, name)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read the test: %w", err)
	}
	text, err := json.MarshalIndent(suite, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return fmt.Errorf("save the test: %w", err)
	}
	if err := replaceFile(folder, FileName, append(text, '\n')); err != nil {
		return fmt.Errorf("save the test: %w", err)
	}
	return nil
}

// replaceFile writes a whole file or nothing. A link in its place goes away, and what it leads to stays as it is.
func replaceFile(folder, name string, text []byte) error {
	half, err := os.CreateTemp(folder, name+".*.half")
	if err != nil {
		return err
	}
	_, err = half.Write(text)
	if err = errors.Join(err, half.Close()); err == nil {
		err = os.Rename(half.Name(), filepath.Join(folder, name))
	}
	if err != nil {
		return errors.Join(err, os.Remove(half.Name()))
	}
	return nil
}

// realPath is a folder without links and a slash at its end, or as it is when it is not there.
func realPath(folder string) string {
	if place, err := filepath.EvalSymlinks(folder); err == nil {
		return place
	}
	return filepath.Clean(folder)
}
