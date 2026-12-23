package skillsuite

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

//go:embed guide.md
var guide string

// FolderName is the folder of all tests in the one of Continua.
const FolderName = "skill-tests"

// Guide says how to write a test. It is for the person's agent. data is the folder of Continua.
func Guide(data string) string {
	return strings.Replace(guide, "%s", filepath.Join(data, FolderName), 1)
}

// resultFolder is the name of a folder with results. Nothing else beside a test is ours to delete.
var resultFolder = regexp.MustCompile(`^[0-9a-f]{8}$`)

// Results are the folders with what all tests came to. data is the folder of Continua.
func Results(data string) (folders []string, err error) {
	root := filepath.Join(data, FolderName)
	tests, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look for the skill tests: %w", err)
	}
	for _, test := range tests {
		if !test.IsDir() { // A link leads to a folder of the person.
			continue
		}
		entries, err := os.ReadDir(filepath.Join(root, test.Name()))
		if err != nil {
			return nil, fmt.Errorf("look for the skill tests: %w", err)
		}
		for _, entry := range entries {
			if entry.IsDir() && resultFolder.MatchString(entry.Name()) {
				folders = append(folders, filepath.Join(root, test.Name(), entry.Name()))
			}
		}
	}
	return folders, nil
}

// ForgetAll deletes the results of all tests, with the texts of the projects in them. The tests themselves stay,
// because the person or their agent wrote them.
func ForgetAll(data string) error {
	folders, err := Results(data)
	if err != nil {
		return err
	}
	for _, folder := range folders {
		if err := takeAway(folder); err != nil {
			return fmt.Errorf("delete the results of the skill tests: %w", err)
		}
	}
	return nil
}
