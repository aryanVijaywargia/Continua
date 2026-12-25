package skilltest

import (
	"encoding/json"
	"go/build"
	"os"
	slashed "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	scriptFile = regexp.MustCompile(`\.([cm]?[jt]sx?|vue|svelte)$`)
	// plainName is one that a shell takes as it is.
	plainName = regexp.MustCompile(`^[\w./@+-]+$`)
	// checkScripts are those of a package.json that check it, the best first.
	checkScripts = []string{"test", "typecheck", "lint", "build"}
	// noScript is in one that checks nothing, or that never ends.
	noScript = regexp.MustCompile(`(?i)no test specified|(^|[\s-])watch(all)?(\s|$)|\s-w(\s|$)|--ui\b|react-scripts test`)
	// usedModule is a folder in a go.work.
	usedModule = regexp.MustCompile(`(?m)^\s*(?:use\s+)?"?([\w./@+-]+)"?\s*(?://.*)?$`)
	// lockFiles have the program for each file that says which one a project uses. npm is for all others.
	lockFiles = [][2]string{{"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lock", "bun"}, {"bun.lockb", "bun"}, {"package-lock.json", "npm"}}
	// pytests are the files that say that a project uses pytest: by their name, or with its name in them.
	pytests     = []string{"conftest.py", "tests/conftest.py"}
	namesPytest = []string{"pyproject.toml", "setup.cfg", "tox.ini", "requirements.txt", "requirements-dev.txt"}
)

// ChecksOf are commands that check these files of a copy, as an agent could choose them: the tests of their Go packages, the
// test script of their package.json, and pytest. None means that nobody knows it here. The names have slashes.
func ChecksOf(folder string, files []string) (lines []string) {
	add := func(line string) {
		if !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	for _, name := range files {
		at := slashed.Dir(name)
		if !isPlainName(name) {
			continue
		}
		switch {
		case strings.HasSuffix(name, ".py"):
			if root, isIn := pytestRoot(folder, at); isIn {
				add(inPlace(root, pythonFor(folder, root)+" -m pytest -q"))
			}
		case scriptFile.MatchString(name):
			script := ""
			root, isIn := above(at, func(place string) bool { script = checkScript(folder, place); return script != "" })
			if isIn {
				program := "npm"
				above(root, func(place string) bool {
					i := slices.IndexFunc(lockFiles, func(m [2]string) bool { return isFile(folder, place, m[0]) })
					if i >= 0 {
						program = lockFiles[i][1]
					}
					return i >= 0
				})
				add(inPlace(root, program+" run "+script))
			}
		}
	}
	places, packages := goPackages(folder, files)
	for _, root := range places {
		command := "go test " + strings.Join(packages[root], " ")
		if !inWorkspace(folder, root) {
			command = "GOWORK=off " + command
		}
		add(inPlace(root, command))
	}
	return lines
}

func isPlainName(name string) bool {
	return plainName.MatchString(name) && !strings.HasPrefix(name, "-") && filepath.IsLocal(filepath.FromSlash(name))
}

// goPackages are the Go packages with these files, as arguments for go in the folder of their module. places are these folders.
func goPackages(folder string, files []string) (places []string, packages map[string][]string) {
	packages = map[string][]string{}
	for _, name := range files {
		at := slashed.Dir(name)
		if !strings.HasSuffix(name, ".go") || !isPlainName(name) {
			continue
		}
		root, isIn := above(at, func(place string) bool { return isFile(folder, place, "go.mod") })
		if !isIn || !hasGo(filepath.Join(folder, filepath.FromSlash(at))) || slices.Contains(strings.Split(at, "/"), "testdata") {
			continue
		}
		if !slices.Contains(places, root) {
			places = append(places, root)
		}
		one, err := filepath.Rel(filepath.FromSlash(root), filepath.FromSlash(at))
		if one = filepath.ToSlash(one); one != "." {
			one = "./" + one
		}
		if err == nil && !slices.Contains(packages[root], one) {
			packages[root] = append(packages[root], one)
		}
	}
	return places, packages
}

// hasGo reports whether a folder has Go files for this computer. It can be new, and then it has none before the commit.
func hasGo(folder string) bool {
	names, _ := filepath.Glob(filepath.Join(folder, "*.go")) // The pattern is a good one.
	return slices.ContainsFunc(names, func(name string) bool {
		is, err := build.Default.MatchFile(folder, filepath.Base(name))
		return err == nil && is
	})
}

// inWorkspace is false for a module that the go.work above it does not have. Go refuses to test it then.
func inWorkspace(folder, root string) bool {
	place, isIn := above(root, func(place string) bool { return isFile(folder, place, "go.work") })
	if !isIn {
		return true
	}
	text, err := os.ReadFile(filepath.Join(folder, filepath.FromSlash(place), "go.work")) //nolint:gosec // G304: in the copy.
	return err != nil || slices.ContainsFunc(usedModule.FindAllStringSubmatch(string(text), -1), func(use []string) bool {
		return slashed.Join(place, use[1]) == root
	})
}

// above looks from a folder up to the top of the project, which is ".".
func above(at string, is func(place string) bool) (place string, isIn bool) {
	for {
		if is(at) {
			return at, true
		}
		if at == "." {
			return "", false
		}
		at = slashed.Dir(at)
	}
}

func inPlace(at, command string) string {
	if at == "." {
		return command
	}
	return "(cd " + at + " && " + command + ")"
}

func isFile(folder, place, name string) bool {
	info, err := os.Stat(filepath.Join(folder, filepath.FromSlash(place), filepath.FromSlash(name)))
	return err == nil && info.Mode().IsRegular()
}

func namesPytestIn(folder, place string) bool {
	return isFile(folder, place, "pytest.ini") || slices.ContainsFunc(namesPytest, func(name string) bool {
		text, err := os.ReadFile(filepath.Join(folder, filepath.FromSlash(place), name)) //nolint:gosec // G304: in the copy.
		return err == nil && strings.Contains(string(text), "pytest")
	})
}

// checkScript is the name of the script in a package.json that checks the package, or "".
func checkScript(folder, place string) string {
	text, err := os.ReadFile(filepath.Join(folder, filepath.FromSlash(place), "package.json")) //nolint:gosec // G304: in the copy.
	var is struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err != nil || json.Unmarshal(text, &is) != nil {
		return ""
	}
	i := slices.IndexFunc(checkScripts, func(name string) bool { return is.Scripts[name] != "" && !noScript.MatchString(is.Scripts[name]) })
	if i < 0 {
		return ""
	}
	return checkScripts[i]
}
