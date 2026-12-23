package skillsuite

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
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

// ForgetAll deletes what all tests came to, with the texts of the projects in it. The tests themselves stay, because
// the person or their agent wrote them. It says if there was anything. data is the folder of Continua.
func ForgetAll(data string) (wasThere bool, err error) {
	results, err := filepath.Glob(filepath.Join(data, FolderName, "*", "*"))
	if err != nil {
		return false, err
	}
	for _, name := range results {
		if filepath.Base(name) == FileName {
			continue
		}
		if err := os.RemoveAll(name); err != nil {
			return wasThere, fmt.Errorf("delete the results of the skill tests: %w", err)
		}
		wasThere = true
	}
	return wasThere, nil
}
