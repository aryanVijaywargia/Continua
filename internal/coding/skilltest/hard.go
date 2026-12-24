package skilltest

import (
	"bytes"
	"context"
	"os"
	slashed "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Hard are the tests of a project that most likely can't pass in a run, as far as their code says it: those that open a port
// on this computer, and those with a made-up key, because no copy has one.
type Hard struct {
	project string
	files   []string
}

// mostCode is the size of the largest file in which FindHard looks for a key.
const mostCode = 1 << 20

// opensPort is in the code of tests that start a server, for git grep: of Go, of Node and of Python. The Git of a Mac knows
// only the signs of POSIX.
var opensPort = []struct {
	code  string
	files []string
}{
	{`httptest\.New(TLS|Unstarted)?Server\(|(^|[^[:alnum:]_.])net\.Listen|\.ListenAndServe(TLS)?\(`, []string{"*.go"}},
	{`createServer\(|\.listen\(|["']supertest["']`, []string{"*.test.*", "*.spec.*", "*__tests__/*", "*test/*", "*tests/*"}},
	{`HTTPServer\(|TCPServer\(|start_server\(|\.bind\(\(|(^|[^[:alnum:]_])(httpserver|live_server|aiohttp_server|aiohttp_client)([^[:alnum:]_]|$)`, []string{"*test_*.py", "*_test.py", "*conftest.py"}},
}

// FindHard looks in the files of the project as they are now, because that takes one look for all of its commits.
func FindHard(ctx context.Context, project string) *Hard {
	h := &Hard{project: project}
	helpers := []string{}
	add := func(name string) {
		h.files = append(h.files, name)
		// A package for tests, such as one with a stand-in for a server.
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") && slashed.Dir(name) != "." {
			helpers = append(helpers, regexp.QuoteMeta(slashed.Dir(name)))
		}
	}
	for _, one := range opensPort {
		// Git says no when it finds none.
		found, _ := git(ctx, project, append([]string{"grep", "-z", "-l", "-I", "-E", "-e", one.code, "--"}, one.files...)...)
		for name := range strings.SplitSeq(string(found), "\x00") {
			if name != "" {
				add(name)
			}
		}
		listed, _ := git(ctx, project, append([]string{"ls-files", "-z", "--"}, one.files...)...)
		for name := range strings.SplitSeq(string(listed), "\x00") {
			if name != "" && hasKeyInCode(filepath.Join(project, filepath.FromSlash(name))) {
				add(name)
			}
		}
	}
	slices.Sort(helpers)
	if helpers = slices.Compact(helpers); len(helpers) > 0 {
		found, _ := git(ctx, project, "grep", "-z", "-l", "-I", "-E", "-e", `^[[:space:]]*(import )?([[:alnum:]_.]+ )?"[^"]*/(`+strings.Join(helpers, "|")+`)"`, "--", "*_test.go")
		for name := range strings.SplitSeq(string(found), "\x00") {
			if name != "" {
				h.files = append(h.files, name)
			}
		}
	}
	return h
}

// Has reports whether the tests that ChecksOf chooses for these files are among them.
func (h *Hard) Has(files []string) bool {
	return slices.ContainsFunc(files, func(name string) bool {
		at, isGo := slashed.Dir(name), strings.HasSuffix(name, ".go")
		root, isIn := at, true
		switch {
		case isGo:
		case strings.HasSuffix(name, ".py"):
			root, isIn = pytestRoot(h.project, at)
		case scriptFile.MatchString(name):
			root, isIn = above(at, func(place string) bool { return checkScript(h.project, place) != "" })
		default:
			isIn = false
		}
		return isIn && slices.ContainsFunc(h.files, func(file string) bool {
			if isGo {
				return strings.HasSuffix(file, ".go") && slashed.Dir(file) == root
			}
			isPython := strings.HasSuffix(file, ".py")
			return isPython == strings.HasSuffix(name, ".py") && !strings.HasSuffix(file, ".go") && isIn && isInPlace(root, file)
		})
	})
}

// hasKeyInCode reports whether copyFile puts an x in the place of a key in this file.
func hasKeyInCode(name string) bool {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > mostCode {
		return false
	}
	text, err := os.ReadFile(name) //nolint:gosec // G304: a file that Git lists in the project of the person.
	return err == nil && !bytes.Equal(withoutKeys(withoutTokens(text)), text)
}

func isInPlace(folder, name string) bool { return folder == "." || strings.HasPrefix(name, folder+"/") }

// pytestRoot is the folder where pytest runs for the files in another one: where the project has its settings, or else
// where the first tests are.
func pytestRoot(folder, at string) (root string, isIn bool) {
	if root, isIn = above(at, func(place string) bool { return namesPytestIn(folder, place) }); isIn {
		return root, true
	}
	return above(at, func(place string) bool {
		return slices.ContainsFunc(pytests, func(name string) bool { return isFile(folder, place, name) })
	})
}

// pythonFor is the Python of the project for a folder in it, as a command there: its own when it has one, with its packages.
func pythonFor(folder, root string) string {
	command := ""
	above(root, func(place string) bool {
		for _, venv := range []string{".venv/bin/python", "venv/bin/python"} {
			if isFile(folder, place, venv) {
				name, err := filepath.Rel(filepath.FromSlash(root), filepath.FromSlash(slashed.Join(place, venv)))
				if err == nil {
					command = filepath.ToSlash(name)
				}
				return true
			}
		}
		return false
	})
	if command == "" {
		return "python3"
	}
	return command
}
