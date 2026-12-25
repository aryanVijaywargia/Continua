package skilltest

import (
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/standin"
)

const privateWords = "private words"

// suppliedHome is a home folder with a project in three languages, and with private things in the caches and beside the
// programs. go, node and python3 are those of this computer.
func suppliedHome(t *testing.T) (home, project string) {
	t.Helper()
	for _, program := range []string{"go", "node", "python3"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Skip(program + " is not here")
		}
	}
	home = newHome(t)
	project = filepath.Join(home, "ships")

	// A module that the project uses, and a private one of another project.
	out, err := exec.CommandContext(t.Context(), "go", "env", "GOMODCACHE", "GOVERSION", "GOROOT").Output()
	require.NoError(t, err)
	said := strings.Split(strings.TrimSpace(string(out)), "\n")
	said[1], _, _ = strings.Cut(said[1], " ")
	toolchain := "golang.org/toolchain@v0.0.1-" + said[1] + "." + runtime.GOOS + "-" + runtime.GOARCH
	modules := filepath.Join(home, "go/pkg/mod")
	for _, name := range []string{
		"github.com/davecgh/go-spew@v1.1.2-0.20180830191138-d8f796af33cc", "cache/download/github.com/davecgh/go-spew/@v",
		"github.com/pmezard/go-difflib@v1.0.1-0.20181226105442-5d4384ee4fb2", "cache/download/github.com/pmezard/go-difflib/@v",
		toolchain, "cache/download/golang.org/toolchain/@v",
	} {
		require.NoError(t, supply(t.Context(), filepath.Join(said[0], name), filepath.Join(modules, name)))
	}
	t.Cleanup(func() { // Go closes the folders of its modules.
		_ = filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				_ = os.Chmod(path, 0o700) //nolint:gosec // G302: a folder.
			}
			return nil
		})
	})
	put(t, modules, "corp.example/secret@v1.0.0/secret.go", privateWords)
	put(t, modules, "cache/download/corp.example/secret/@v/v1.0.0.mod", privateWords)
	put(t, modules, "cache/vcs/1234/config", privateWords)
	put(t, project, "go.mod", "module ships\n\ngo 1.24\n\nrequire github.com/davecgh/go-spew v1.1.2-0.20180830191138-d8f796af33cc\n")
	put(t, modules, "cache/download/corp.example/secret/@v/v1.0.0.ziphash", "h1:other=")
	put(t, project, "go.sum", "corp.example/secret v1.0.0 h1:wrong=\ncorp.example/secret v1.0.0/go.mod h1:wrong=\ngithub.com/davecgh/go-spew v1.1.2-0.20180830191138-d8f796af33cc h1:U9qPSI2PIWSS1VwoXQT9A3Wy9MM3WgvqSxFWenqJduM=\n"+
		"github.com/davecgh/go-spew v1.1.2-0.20180830191138-d8f796af33cc/go.mod h1:J7Y8YcW2NihsgmVo/mv3lAwl/skON4iLHjSsI+c5H38=\n")
	// A second module, whose sums only an ignored file has.
	put(t, project, "go.work", "go 1.24\n\nuse (\n\t.\n\t./docks\n)\n")
	put(t, project, "docks/go.mod", "module docks\n\ngo 1.24\n\nrequire github.com/pmezard/go-difflib v1.0.1-0.20181226105442-5d4384ee4fb2\n")
	put(t, project, "go.work.sum", "github.com/pmezard/go-difflib v1.0.1-0.20181226105442-5d4384ee4fb2 h1:Jamvg5psRIccs7FGNTlIRMkT8wgtp5eCXdBlqhYGL6U=\n"+
		"github.com/pmezard/go-difflib v1.0.1-0.20181226105442-5d4384ee4fb2/go.mod h1:iKH77koFhYxTK1pcRnkKkqfTogsbg7gZNVY4sRDYZ/4=\n")
	put(t, project, "docks/docks_test.go", "package docks\n\nimport (\n\t\"testing\"\n\n\t\"github.com/pmezard/go-difflib/difflib\"\n)\n\nfunc TestDocks(t *testing.T) { t.Log(difflib.SplitLines(\"a\")) }\n")
	put(t, project, "ships_test.go", "package ships\n\nimport (\n\t\"testing\"\n\n\t\"github.com/davecgh/go-spew/spew\"\n)\n\nfunc TestShips(t *testing.T) { t.Log(spew.Sdump(1)) }\n")

	// A node as nvm has it.
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	node, err = filepath.EvalSymlinks(node)
	require.NoError(t, err)
	root := filepath.Join(home, ".nvm/versions/node/v22")
	require.NoError(t, supply(t.Context(), node, filepath.Join(root, "bin/node")))
	put(t, root, "etc/npmrc", privateWords)
	put(t, root, "lib/node_modules/@corp/tool/index.js", privateWords)
	put(t, root, "lib/node_modules/npm/index.js", "npm")
	put(t, root, "lib/node_modules/npm/npmrc", privateWords)
	put(t, project, "web/package.json", "{}")
	put(t, project, "web/index.js", "console.log(require('left'))")
	put(t, project, "web/node_modules/left/index.js", "module.exports = 'left is here'")
	put(t, project, "web/node_modules/.npmrc", privateWords)
	put(t, project, "web/node_modules/.package-lock.json", `{"packages": {"node_modules/left": {"resolved": "git+https://me:private-words@example.com/a"}, "node_modules/near": {"resolved": "https://registry.npmjs.org/near.tgz"}}}`)
	put(t, project, "web/node_modules/left/server.key", "-----BEGIN PRIVATE KEY-----\n"+privateWords)
	put(t, project, "web/node_modules/left/pem.js", "// Reads -----BEGIN PRIVATE KEY-----")
	put(t, project, "web/node_modules/left/token.js", "// ghp_"+strings.Repeat("a", 36))
	put(t, project, "web/node_modules/corp-skills/harbor/SKILL.md", skillText)
	put(t, project, "web/node_modules/corp-skills/harbor/references/r.md", "The same in other words.")
	put(t, project, "web/node_modules/corp-skills/skills/harbor/notes.txt", "of the skill")
	put(t, project, "web/node_modules/corp-skills/index.js", "module.exports = 1")
	put(t, project, "web/node_modules/.cache/a.txt", privateWords)
	put(t, project, "web/node_modules/left/service-account.json", `{"private_key": "-----BEGIN PRIVATE KEY-----\n`+strings.Repeat("a", 64)+privateWords+`"}`)
	require.NoError(t, os.Symlink("../../../other", filepath.Join(project, "web/node_modules/other")))
	require.NoError(t, os.Symlink(filepath.Join(project, "web"), filepath.Join(project, "web/node_modules/whole")))
	require.NoError(t, os.Symlink("left", filepath.Join(project, "web/node_modules/near")))
	require.NoError(t, os.Symlink("../gone", filepath.Join(project, "web/node_modules/gone")))
	put(t, home, "other/index.js", privateWords)
	// A module with the text of the skill.
	spew := filepath.Join(modules, "github.com/davecgh/go-spew@v1.1.2-0.20180830191138-d8f796af33cc")
	require.NoError(t, os.Chmod(spew, 0o700)) //nolint:gosec // G302: a folder.
	put(t, spew, "docs/harbor.mdx", skillText)
	require.NoError(t, os.Chmod(filepath.Join(spew, "docs"), 0o500)) //nolint:gosec // G302: a folder.
	put(t, project, ".venv/src/a/.git/config", privateWords)

	// Python packages with a program that names its place.
	put(t, project, "pyproject.toml", "")
	said2, err := exec.CommandContext(t.Context(), pythonInHome(t, home), "-m", "venv", "--without-pip", filepath.Join(project, ".venv")).CombinedOutput()
	require.NoError(t, err, string(said2))
	put(t, project, "tides.py", "def say(): print('python is here')\n")
	put(t, project, ".venv/bin/tides", "#!"+project+"/.venv/bin/python\nimport tides\ntides.say()\n")
	require.NoError(t, os.Chmod(filepath.Join(project, ".venv/bin/tides"), 0o700)) //nolint:gosec // G302: a program.
	places, err := filepath.Glob(filepath.Join(project, ".venv/lib/python*/site-packages"))
	require.NoError(t, err)
	require.Len(t, places, 1)
	put(t, places[0], "ships.pth", project+"\n")
	put(t, project, ".venv/pip.conf", privateWords)
	add, err := os.OpenFile(filepath.Join(project, ".venv/bin/activate"), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = add.WriteString("export CORP_KEY='" + privateWords + "'\n")
	require.NoError(t, errors.Join(err, add.Close()))

	put(t, project, ".claude/skills/harbor/SKILL.md", skillText)
	put(t, project, ".gitignore", "node_modules/\n.venv/\ngo.work.sum\n")
	gitIn(t, filepath.Dir(project), "init", "-q", project)
	gitIn(t, project, "add", ".")
	gitIn(t, project, "-c", "user.name=dev", "-c", "user.email=dev@example.com", "commit", "-qm", "Start")
	programs := []string{filepath.Join(root, "bin"), os.Getenv("PATH")}
	if isIn(said[0], said[2]) { // The Go that runs this test came through the module cache, which the lock closes.
		programs = slices.Insert(programs, 0, filepath.Join(modules, toolchain, "bin"))
	}
	t.Setenv("PATH", strings.Join(programs, string(filepath.ListSeparator)))
	t.Setenv("GOROOT", "")
	t.Setenv("GOMODCACHE", modules)
	t.Setenv("GOTOOLCHAIN", said[1])
	return home, project
}

// pythonInHome puts the Python of this computer into the home folder, as pyenv, uv and conda do it, with a private
// package. It is the one of the computer where that one starts only in its own place.
func pythonInHome(t *testing.T, home string) (program string) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "python3", "-I", "-S", "-c", "import os, sys; print(os.path.realpath(sys.executable))").Output()
	require.NoError(t, err)
	from, to := strings.TrimSpace(string(out)), filepath.Join(home, ".pyenv/versions/3")
	isThere, err := copyPython(t.Context(), filepath.Dir(filepath.Dir(from)), to)
	require.NoError(t, err)
	program = filepath.Join(to, "bin", filepath.Base(from))
	if isThere {
		out, err = exec.CommandContext(t.Context(), program, "-I", "-S", "-c", "import sys; print(sys.prefix)").Output() //nolint:gosec // G204: made above.
	}
	if !isThere || err != nil || strings.TrimSpace(string(out)) != to {
		t.Logf("%s starts only in its own place", from)
		require.NoError(t, takeAway(to))
		return from
	}
	libraries, err := filepath.Glob(filepath.Join(to, "lib/python3*"))
	require.NoError(t, err)
	put(t, libraries[0], "site-packages/corp/__init__.py", privateWords)
	put(t, to, "bin/corp-tool", privateWords)
	return program
}

func TestSupply(t *testing.T) {
	home, project := suppliedHome(t)
	folder := filepath.Join(home, "runs/1/copy")
	_, err := Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	to := filepath.Join(home, "runs/supplies")
	s, err := Supply(t.Context(), project, folder, home, to, "harbor", skillText)
	require.NoError(t, err)
	assert.Equal(t, []string{".venv", "web/node_modules"}, s.Packages)
	root := filepath.Join(home, ".nvm/versions/node/v22")
	for _, want := range []string{filepath.Join(to, "go"), filepath.Join(root, "bin/node"), filepath.Join(root, "lib/node_modules/npm/index.js")} {
		assert.Contains(t, s.Open, want)
	}
	assert.Contains(t, s.Programs, filepath.Join(root, "bin"))
	assert.Contains(t, s.Variables, "GOMODCACHE="+filepath.Join(to, "go"))
	const ownPnpm = "npm_config_manage_package_manager_versions=false"
	assert.NotContains(t, s.Variables, ownPnpm, "npm does not know it")
	put(t, folder, "pnpm-lock.yaml", "")
	gitIn(t, folder, "add", "pnpm-lock.yaml")
	withPnpm, err := Supply(t.Context(), project, folder, home, filepath.Join(home, "runs/more"), "harbor", skillText)
	require.NoError(t, err)
	assert.Contains(t, withPnpm.Variables, ownPnpm)
	gitIn(t, folder, "rm", "-q", "-f", "pnpm-lock.yaml")

	require.NoError(t, s.Fill(t.Context(), folder))
	assert.Empty(t, gitIn(t, folder, "status", "--porcelain"))
	assert.FileExists(t, filepath.Join(folder, "go.work.sum"))
	assert.DirExists(t, filepath.Join(to, "go/github.com/pmezard/go-difflib@v1.0.1-0.20181226105442-5d4384ee4fb2"))
	text, err := os.ReadFile(filepath.Join(folder, ".venv/bin/tides"))
	require.NoError(t, err)
	assert.Contains(t, string(text), "#!"+folder+"/.venv/bin/python")
	said, err := exec.CommandContext(t.Context(), "sh", "-c", ". '"+folder+"/.venv/bin/activate' && echo $VIRTUAL_ENV $CORP_KEY && tides && deactivate && echo left $VIRTUAL_ENV").CombinedOutput() //nolint:gosec // G204: made above.
	require.NoError(t, err, string(said))
	assert.Equal(t, folder+"/.venv\npython is here\nleft\n", string(said))
	assert.NoFileExists(t, filepath.Join(folder, ".venv/bin/activate.fish"))
	assert.Equal(t, []string{"left"}, s.Private)
	assert.NoFileExists(t, filepath.Join(folder, "web/node_modules/.npmrc"))
	put(t, folder, "web/node_modules/left/index.js", "changed")
	for _, place := range []string{project, filepath.Join(to, "packages")} {
		text, err := os.ReadFile(filepath.Join(place, "web/node_modules/left/index.js"))
		require.NoError(t, err)
		assert.Contains(t, string(text), "left is here", "a run changed the packages of the person or of another run")
	}
	assert.FileExists(t, filepath.Join(project, "web/node_modules/.npmrc"))
	for name, want := range map[string]string{".package-lock.json": `{"packages": {"node_modules/left": {"resolved": "git+https://example.com/a"}, "node_modules/near": {"resolved": "https://registry.npmjs.org/near.tgz"}}}`, "left/pem.js": "// Reads -----BEGIN PRIVATE KEY-----", "left/token.js": "// x"} {
		text, err := os.ReadFile(filepath.Join(folder, "web/node_modules", name))
		require.NoError(t, err)
		assert.Equal(t, want, string(text))
	}
	assert.FileExists(t, filepath.Join(folder, "web/node_modules/corp-skills/index.js"))
	text, err = os.ReadFile(filepath.Join(to, "go/github.com/davecgh/go-spew@v1.1.2-0.20180830191138-d8f796af33cc/docs/harbor.mdx"))
	require.NoError(t, err)
	assert.Empty(t, text)
	for _, name := range []string{"corp-skills/harbor/SKILL.md", "corp-skills/harbor/references", "corp-skills/skills/harbor"} {
		assert.NoFileExists(t, filepath.Join(folder, "web/node_modules", name), "the side without the skill would find it")
		assert.FileExists(t, filepath.Join(project, "web/node_modules/corp-skills/harbor/SKILL.md"))
	}
	text, err = os.ReadFile(filepath.Join(project, "web/node_modules/left/token.js"))
	require.NoError(t, err)
	assert.Contains(t, string(text), "ghp_", "the file of the person")
	const hasKey = ", because of names or texts that can belong to a password or a key"
	assert.Equal(t, []string{
		"1 file or folder in .venv" + hasKey,
		"2 files or folders in web/node_modules, because of " + ofSkill,
		"3 files or folders in web/node_modules" + hasKey,
		"2 files or folders in web/node_modules, because of links that lead out of the project",
		"1 file or folder in the modules of Go, because of " + ofSkill,
	}, s.Missing)

	// All that a run can read, without the lock.
	for _, open := range append(s.Open, folder) {
		require.NoError(t, filepath.WalkDir(open, func(path string, entry os.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() || strings.Contains(path, "golang.org/toolchain@") || entry.Name() == "node" {
				return err
			}
			text, err := os.ReadFile(path) //nolint:gosec // G304: made above.
			assert.NotContains(t, string(text), privateWords, path)
			return err
		}))
	}

	// What is closed stays closed.
	lock := &Lock{Run: folder, Home: home, Person: &Person{Config: filepath.Join(home, ".claude")}, Closed: []string{filepath.Join(root, "bin")}, Supplies: s}
	assert.NotContains(t, lock.open(lock.closed()), filepath.Join(root, "bin/node"))
}

// TestSupplies_openIn has the folders that no program may open.
func TestSupplies_openIn(t *testing.T) {
	home := newHome(t)
	put(t, home, "bin/tool", "x")
	put(t, home, ".local/bin/tool", "x")
	put(t, home, "python/bin/python3.13", "x")
	put(t, home, "python/bin/corp-tool", "x")
	put(t, home, "python/lib/libpython3.13.so", "x")
	put(t, home, "python/lib/node_modules/@corp/a.js", "x")
	put(t, home, "python/lib/python3.13/os.py", "x")
	put(t, home, "python/lib/python3.13/site-packages/corp/a.py", "x")
	put(t, home, "python/lib/python3.13/site-packages/corp-1.0.dist-info/METADATA", "x")
	put(t, home, "python/lib/python3.13/site-packages/pip/a.py", "x")
	put(t, home, ".local/lib/node_modules/@corp/a.js", "x")
	// As uv makes it: the link goes over ~/.local/bin, and so does the file about it.
	put(t, home, "ships/.venv/pyvenv.cfg", "home = "+home+"/.local/bin\nversion = 3.13\n")
	require.NoError(t, os.MkdirAll(filepath.Join(home, "ships/.venv/bin"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(home, "python/bin/python3.13"), filepath.Join(home, ".local/bin/python3")))
	require.NoError(t, os.Symlink(filepath.Join(home, ".local/bin/python3"), filepath.Join(home, "ships/.venv/bin/python")))
	require.NoError(t, os.Symlink(filepath.Join(home, "python"), filepath.Join(home, "latest")))
	s := &Supplies{}
	assert.False(t, s.openIn(home, home, filepath.Join(home, "bin"), filepath.Join(home, ".local/bin"), "/usr", filepath.Join(home, "gone")))
	assert.Empty(t, s.Open)
	assert.True(t, s.openIn(home, filepath.Join(home, "latest")))
	assert.Equal(t, []string{filepath.Join(home, "python"), filepath.Join(home, "latest")}, s.Open)

	s = &Supplies{project: filepath.Join(home, "ships"), folder: filepath.Join(home, "supplies"), Packages: []string{".venv"}, pythons: map[string]string{}}
	require.NoError(t, s.addPython(t.Context(), home, "harbor", skillText))
	mine := filepath.Join(home, "supplies/python/1")
	assert.Equal(t, []string{filepath.Join(home, "python/lib/libpython3.13.so"), mine}, s.Open, "a program can name its library by its first place")
	assert.Empty(t, s.Missing)
	assert.Equal(t, []string{mine + "/bin"}, s.Programs)
	names := []string{}
	require.NoError(t, filepath.WalkDir(mine, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, strings.TrimPrefix(path, mine+"/"))
		}
		return err
	}))
	assert.Equal(t, []string{"bin/python3.13", "lib/libpython3.13.so", "lib/python3.13/os.py", "lib/python3.13/site-packages/pip/a.py"}, names)
	put(t, home, "copy/.venv/pyvenv.cfg", "home = "+home+"/.local/bin\nversion = 3.13\n")
	require.NoError(t, os.Mkdir(filepath.Join(home, "copy/.venv/bin"), 0o700))
	require.NoError(t, os.Symlink("python3", filepath.Join(home, "copy/.venv/bin/python")))
	for _, name := range []string{"python3", "python3.13"} {
		require.NoError(t, os.Symlink(filepath.Join(home, ".local/bin/python3"), filepath.Join(home, "copy/.venv/bin", name)))
	}
	require.NoError(t, s.movePython(".venv", filepath.Join(home, "copy")))
	for name, want := range map[string]string{"python": "python3", "python3": mine + "/bin/python3.13", "python3.13": mine + "/bin/python3.13"} {
		link, err := os.Readlink(filepath.Join(home, "copy/.venv/bin", name))
		require.NoError(t, err)
		assert.Equal(t, want, link)
	}
	text, err := os.ReadFile(filepath.Join(home, "copy/.venv/pyvenv.cfg"))
	require.NoError(t, err)
	assert.Equal(t, "home = "+mine+"/bin\nversion = 3.13\n", string(text))

	// These packages use the ones of the Python too, and those can be of all projects.
	put(t, home, ".local/lib/python3.13/site-packages/mine-1.0.dist-info/METADATA", "x")
	put(t, home, "supplies/packages/.venv/pyvenv.cfg", "include-system-site-packages = true\n")
	require.NoError(t, s.addPython(t.Context(), home, "harbor", skillText))
	require.Len(t, s.Missing, 2)
	assert.Contains(t, s.Missing[0], "the Python packages in "+filepath.Join(home, ".local/lib/python3.13/site-packages")+": ")
	assert.Contains(t, s.Missing[1], "the Python packages in "+filepath.Join(home, "python/lib/python3.13/site-packages")+": they can be of all your projects")

	// A folder that only says that it is Python opens nothing.
	put(t, home, "other/bin/python", "x")
	put(t, home, "other/lib/secret.txt", "x")
	require.NoError(t, os.Remove(filepath.Join(home, "ships/.venv/bin/python")))
	require.NoError(t, os.Symlink(filepath.Join(home, "other/bin/python"), filepath.Join(home, "ships/.venv/bin/python")))
	s.Open = nil
	require.NoError(t, s.addPython(t.Context(), home, "harbor", skillText))
	assert.Empty(t, s.Open)
	assert.Contains(t, s.Missing, "Python, "+filepath.Join(home, "other")+": its library is not where Python has it")
}

// TestSupply_missing has packages that can't be read, and a Go beside the code of the person.
func TestSupply_missing(t *testing.T) {
	home, project := suppliedHome(t)
	folder := filepath.Join(home, "runs/1/copy")
	_, err := Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	put(t, project, ".claude/skills/tide/node_modules/a.js", "of a skill")
	programs := filepath.Join(home, "programs")
	put(t, programs, "go", "#!/bin/sh\nprintf '%s\\n' "+home+"/go/pkg/mod "+home+"/go go1.25.0\n")
	require.NoError(t, os.Chmod(filepath.Join(programs, "go"), 0o700)) //nolint:gosec // G302: a program.
	t.Setenv("PATH", programs+string(filepath.ListSeparator)+os.Getenv("PATH"))
	closed := filepath.Join(project, "web/node_modules/.cache")
	require.NoError(t, os.Chmod(closed, 0o000))
	s, err := Supply(t.Context(), project, folder, home, filepath.Join(home, "runs/supplies"), "harbor", skillText)
	require.NoError(t, err)
	missing := strings.Join(s.Missing, "\n")
	assert.Contains(t, missing, "Go: it is in the same folder as its modules")
	assert.NotContains(t, strings.Join(s.Open, "\n"), filepath.Join(home, "go"))
	if os.Getuid() == 0 { // Nothing is closed for this user.
		return
	}
	assert.Contains(t, missing, "web/node_modules: ")
	assert.Equal(t, []string{".venv"}, s.Packages)
	require.NoError(t, s.Fill(t.Context(), folder))
}

// TestSupply_sums has a copy of another commit than the one that the ignored go.work.sum of the project is for.
func TestSupply_sums(t *testing.T) {
	home, project := suppliedHome(t)
	folder, to := filepath.Join(home, "runs/1/copy"), filepath.Join(home, "runs/supplies")
	_, err := Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	before := gitIn(t, folder, "status", "--porcelain", "--ignored")
	whole, err := os.ReadFile(filepath.Join(project, "go.work.sum"))
	require.NoError(t, err)
	const old = "corp.example/old v1.0.0 h1:old=\n"
	put(t, project, "go.work.sum", old)
	s, err := Supply(t.Context(), project, folder, home, to, "", "")
	require.NoError(t, err)
	assert.NotContains(t, strings.Join(s.Missing, "\n"), "go.work.sum")
	assert.Equal(t, old+string(whole), string(s.Sums["go.work.sum"]))
	assert.DirExists(t, filepath.Join(to, "go/github.com/pmezard/go-difflib@v1.0.1-0.20181226105442-5d4384ee4fb2"))
	assert.NoDirExists(t, filepath.Join(to, "sums"))
	assert.Equal(t, before, gitIn(t, folder, "status", "--porcelain", "--ignored"), "the copy that the runs start from changed")
	text, err := os.ReadFile(filepath.Join(project, "go.work.sum"))
	require.NoError(t, err)
	assert.Equal(t, old, string(text), "the file of the person changed")

	// Go can't read this one, and the runs get what the project has.
	put(t, folder, "go.work", "go 9.99\n\nuse .\n")
	s, err = Supply(t.Context(), project, folder, home, filepath.Join(home, "runs/more"), "", "")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(s.Missing, "\n"), "lines of go.work.sum that this state of the project can need")
	assert.Equal(t, old, string(s.Sums["go.work.sum"]))
}

// TestSupply_sumsOfGit has a commit with a go.work.sum that lacks the lines which Go adds at each build.
func TestSupply_sumsOfGit(t *testing.T) {
	home, project := suppliedHome(t)
	const old = "corp.example/old v1.0.0 h1:old=\n"
	whole, err := os.ReadFile(filepath.Join(project, "go.work.sum"))
	require.NoError(t, err)
	put(t, project, "go.work.sum", old)
	// Those of a test of the project, and a link, stay as they are.
	put(t, project, "testdata/go.work", "go 1.24\n\nuse ../docks\n")
	put(t, project, "testdata/go.work.sum", old)
	put(t, project, "linked/go.work", "go 1.24\n\nuse ../docks\n")
	require.NoError(t, os.Symlink("../testdata/go.work.sum", filepath.Join(project, "linked/go.work.sum")))
	gitIn(t, project, "add", "--force", "go.work.sum", "testdata", "linked")
	folder, to := filepath.Join(home, "runs/1/copy"), filepath.Join(home, "runs/supplies")
	_, err = Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	s, err := Supply(t.Context(), project, folder, home, to, "", "")
	require.NoError(t, err)
	assert.Equal(t, old+string(whole), string(s.Sums["go.work.sum"]))
	assert.Len(t, s.Sums, 1)
	assert.DirExists(t, filepath.Join(to, "go/github.com/pmezard/go-difflib@v1.0.1-0.20181226105442-5d4384ee4fb2"))
	require.NoError(t, s.Fill(t.Context(), folder))
	text, err := os.ReadFile(filepath.Join(folder, "go.work.sum"))
	require.NoError(t, err)
	assert.Equal(t, old+string(whole), string(text))
	assert.Empty(t, gitIn(t, folder, "status", "--porcelain"), "the agent sees no change that it did not make")
	assert.Equal(t, "1", strings.TrimSpace(gitIn(t, folder, "rev-list", "--count", "HEAD")))
	text, err = os.ReadFile(filepath.Join(project, "go.work.sum"))
	require.NoError(t, err)
	assert.Equal(t, old, string(text), "the file of the person changed")

	// A whole one stays as it is.
	s, err = Supply(t.Context(), project, folder, home, filepath.Join(home, "runs/more"), "", "")
	require.NoError(t, err)
	assert.Empty(t, s.Sums)
}

// TestSupply_python has folders of Python packages in which Fill could write over the files of the person, and one with
// a copy of the program.
func TestSupply_python(t *testing.T) {
	home, project := suppliedHome(t)
	venv := filepath.Join(project, ".venv")
	supplied := func(name string) (*Supplies, string) {
		folder := filepath.Join(home, "runs", name, "copy")
		_, err := Copy(t.Context(), project, folder, "")
		require.NoError(t, err)
		s, err := Supply(t.Context(), project, folder, home, filepath.Join(home, "runs", name, "supplies"), "harbor", skillText)
		require.NoError(t, err)
		require.NoError(t, s.Fill(t.Context(), folder))
		return s, folder
	}
	for _, name := range []string{"bin", "pyvenv.cfg"} {
		place := filepath.Join(home, "elsewhere", name)
		require.NoError(t, os.MkdirAll(filepath.Dir(place), 0o700))
		require.NoError(t, os.Rename(filepath.Join(venv, name), place))
		require.NoError(t, os.Symlink(place, filepath.Join(venv, name)))
		s, folder := supplied("link-" + name)
		assert.Equal(t, []string{"web/node_modules"}, s.Packages)
		assert.Contains(t, s.Missing, ".venv: its bin or its pyvenv.cfg is a link")
		assert.NoDirExists(t, filepath.Join(folder, ".venv"))
		require.NoError(t, os.Remove(filepath.Join(venv, name)))
		require.NoError(t, os.Rename(place, filepath.Join(venv, name)))
	}

	real, err := filepath.EvalSymlinks(filepath.Join(venv, "bin/python"))
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(venv))
	said, err := exec.CommandContext(t.Context(), real, "-m", "venv", "--copies", "--without-pip", venv).CombinedOutput() //nolint:gosec // G204: made above.
	require.NoError(t, err, string(said))
	program, isCopied := pythonOf(venv)
	assert.Equal(t, real, program)
	assert.True(t, isCopied)
	s, folder := supplied("copies")
	assert.Contains(t, s.Packages, ".venv")
	said, err = exec.CommandContext(t.Context(), filepath.Join(folder, ".venv/bin/python"), "-c", "import sys; print(sys.prefix)").CombinedOutput() //nolint:gosec // G204: made above.
	require.NoError(t, err, string(said))
	assert.Equal(t, filepath.Join(folder, ".venv"), strings.TrimSpace(string(said)))

	about := filepath.Join(venv, "pyvenv.cfg")
	text, err := os.ReadFile(about)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(about, []byte("home = /gone\n"), 0o600))
	s, _ = supplied("gone")
	assert.Contains(t, s.Missing, ".venv: the Python that made it is gone")
	require.NoError(t, os.WriteFile(about, text, 0o600))

	// The folder itself is a link.
	require.NoError(t, os.WriteFile(filepath.Join(project, ".gitignore"), []byte("node_modules\n.venv\ngo.work.sum\n"), 0o600))
	require.NoError(t, os.Rename(venv, filepath.Join(home, "elsewhere/venv")))
	require.NoError(t, os.Symlink(filepath.Join(home, "elsewhere/venv"), venv))
	s, _ = supplied("whole")
	assert.Contains(t, s.Missing, ".venv: it is a link")
}

// TestClean has files that look alike, and only some of them may stay.
func TestClean(t *testing.T) {
	folder := t.TempDir()
	key := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("a", 64)
	// Lines that many programs have, in an example of the skill.
	example := "import a from 'a-package-with-a-long-name/client'\nimport b from 'a-package-with-a-long-name/server'\n"
	skill := skillText + "\n```js\n" + example + "```\n"
	files := map[string]string{
		"a/id_rsa": key, "a/key.txt": key, "a/certs/ca.pem": "-----BEGIN CERTIFICATE-----", "a/store.p12": "x", "a/tokens.json": "{}",
		"b/tokens.json": `{"access_token": "x"}`, "b/.condarc": "x", "b/.envrc": "x", "b/.env.example": "x", "b/secrets.json": "{}",
		"a/kubeconfig.go": "x", "a/id_rsa.go": "x", "a/kubeconfig": "x",
		"a/fixture.js": key, "a/docs.json": "Give the text that starts with -----BEGIN PRIVATE KEY----- here.", "a/program": "\x00" + key,
		"a/package.json": "{}", "a/index.js": "x", "a/lib/words.js": skill,
		"skilled/package.json": "{}", "skilled/SKILL.md": skill, "skilled/references/r.txt": "x", "skilled/index.js": "x", "skilled/forms.md": "x", "skilled/rules/a.md": "x",
		"python/__init__.py": "x", "python/SKILL.md": skill, "python/more/b.py": "x",
		"go/a@v1.0.0/deep/help.go": "x", "go/a@v1.0.0/deep/SKILL.md": skill, "go/a@v1.0.0/README.md": "x",
		"scripted/skill/SKILL.md": skill, "scripted/skill/check.py": "x", "scripted/skill/rules.yaml": "x",
		"p/tide-1.0.dist-info/METADATA": "Name: tide\nVersion: 1.0\n\n" + skill,
		"a/lib/alias.go":                example, "a/lib/README.md": example,
		"many/skill/SKILL.md": skill, "many/skill/more/r.md": "x", "many/other/SKILL.md": "Another one.",
		".modules.yaml": strings.Repeat("# long\n", 1<<20) + "registry: https://me:pass@example.com/\n",
	}
	for name, text := range files {
		put(t, folder, name, text)
	}
	require.NoError(t, os.Chmod(filepath.Join(folder, "a/lib"), 0o500)) //nolint:gosec // G302: closed, as Go has its modules.
	c, err := clean(t.Context(), folder, "harbor", skill)
	require.NoError(t, err)
	assert.Equal(t, []string{"a/lib/README.md", "a/lib/words.js", "go/a@v1.0.0/deep/SKILL.md", "many/skill", "p/tide-1.0.dist-info/METADATA", "python/SKILL.md", "scripted/skill",
		"skilled/SKILL.md", "skilled/forms.md", "skilled/references/r.txt", "skilled/rules/a.md"}, c.skill)
	assert.Equal(t, strings.Split(strings.TrimSpace(example), "\n"), c.known)
	assert.ElementsMatch(t, []string{"a/id_rsa", "a/key.txt", "a/kubeconfig", "a/store.p12", "b/.condarc", "b/.envrc", "b/tokens.json"}, c.secret)
	stay := []string{}
	for name := range files {
		if info, err := os.Stat(filepath.Join(folder, name)); err == nil && info.Size() > 0 {
			stay = append(stay, name)
		}
	}
	assert.ElementsMatch(t, []string{"a/kubeconfig.go", "a/id_rsa.go", "a/certs/ca.pem", "a/tokens.json", "b/.env.example", "b/secrets.json", "a/fixture.js", "a/docs.json", "a/program", "a/package.json", "a/index.js",
		"skilled/package.json", "skilled/index.js", "python/__init__.py", "python/more/b.py", "a/lib/alias.go", "many/other/SKILL.md", ".modules.yaml",
		"go/a@v1.0.0/deep/help.go", "go/a@v1.0.0/README.md", "p/tide-1.0.dist-info/METADATA"}, stay)
	about, err := os.ReadFile(filepath.Join(folder, "p/tide-1.0.dist-info/METADATA"))
	require.NoError(t, err)
	assert.Equal(t, "Name: tide\nVersion: 1.0\n", string(about))
	assert.FileExists(t, filepath.Join(folder, "skilled/SKILL.md"), "a program can name it")
	text, err := os.ReadFile(filepath.Join(folder, ".modules.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(text), "pass")
}

func TestOutsideExamples(t *testing.T) {
	const text = "one\n````md\nin\n```js\nin\n```\nin\n````\ntwo\n- ```sh\n  in\n  ```\nthree\r\n~~~\r\nin\r\n```\r\n~~~\r\nUse ``` or `a`.\nfour\n1. ```\nin\n"
	assert.Equal(t, "one\ntwo\nthree\r\nUse ``` or `a`.\nfour\n", outsideExamples(text))
}

// TestSupply_large has more packages than a disk without clones gets.
func TestSupply_large(t *testing.T) {
	home, project := suppliedHome(t)
	if canClone(filepath.Join(project, "web")) {
		t.Skip("this disk has clones")
	}
	before := mostCopied
	t.Cleanup(func() { mostCopied = before })
	size, err := sizeOf(t.Context(), filepath.Join(project, ".venv"))
	require.NoError(t, err)
	mostCopied = size
	folder := filepath.Join(home, "runs/1/copy")
	_, err = Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	s, err := Supply(t.Context(), project, folder, home, filepath.Join(home, "runs/supplies"), "harbor", skillText)
	require.NoError(t, err)
	assert.Equal(t, []string{".venv"}, s.Packages)
	assert.Contains(t, s.Missing, "web/node_modules: it is too large to copy it for each run")
}

// TestSupplies_programs has a node among other programs of the person, and a project whose modules ask for several
// versions of Go.
func TestSupplies_programs(t *testing.T) {
	home := newHome(t)
	bin := filepath.Join(home, ".local/bin")
	put(t, bin, "node", "#!/bin/sh\necho "+bin+"/node\n")
	put(t, bin, "corp-tool", "x")
	put(t, home, ".local/lib/node_modules/npm/bin/npm-cli.js", "x")
	put(t, home, ".local/lib/node_modules/@corp/a.js", "x")
	put(t, home, ".local/include/corp.h", "x")
	require.NoError(t, os.Symlink("../lib/node_modules/npm/bin/npm-cli.js", filepath.Join(bin, "npm")))
	other := filepath.Join(home, ".nvm/versions/node/v18")
	put(t, other, "lib/node_modules/pnpm/bin/pnpm.cjs", "x")
	put(t, other, "lib/node_modules/@corp/a.js", "x")
	put(t, other, "bin/node", "x")
	require.NoError(t, os.Symlink("../lib/node_modules/pnpm/bin/pnpm.cjs", filepath.Join(other, "bin/pnpm")))
	require.NoError(t, os.Chmod(filepath.Join(other, "lib/node_modules/pnpm/bin/pnpm.cjs"), 0o700)) //nolint:gosec // G302: a program.
	put(t, home, "bin/yarn", "#!/usr/bin/env node\n// npm_"+strings.Repeat("a", 36)+"\n")
	put(t, home, ".local/share/corepack/corepack", "x")
	for _, name := range []string{"bin/yarn", ".local/share/corepack/corepack"} {
		require.NoError(t, os.Chmod(filepath.Join(home, name), 0o700)) //nolint:gosec // G302: a program.
	}
	put(t, bin, "go", "#!/bin/sh\nv=$(sed -n 's/^go //p' go.mod)\ncase $v in 1.99|1.98) exit 1;; 1.97) v=1.23.0;; esac\nprintf '%s\\n' /m /go$v go$v\n")
	for _, name := range []string{"node", "go"} {
		require.NoError(t, os.Chmod(filepath.Join(bin, name), 0o700)) //nolint:gosec // G302: a program.
	}
	t.Setenv("PATH", strings.Join([]string{bin, filepath.Join(home, "bin"), filepath.Join(home, ".local/share/corepack"), filepath.Join(other, "bin"), os.Getenv("PATH")}, string(filepath.ListSeparator)))
	project := filepath.Join(home, "ships")
	files := make([]string, 0, 6)
	for name, number := range map[string]string{"go.mod": "1.9", "a/go.mod": "1.25.1", "b/go.mod": "1.24", "c/go.mod": "1.99", "d/go.mod": "1.97", "a/testdata/go.mod": "1.98"} {
		put(t, project, name, "module x\n\ngo "+number+"\n")
		files = append(files, filepath.Join(project, name))
	}
	s := &Supplies{project: project}
	s.addNode(t.Context(), home, nil)
	assert.ElementsMatch(t, []string{bin + "/node", bin + "/npm", home + "/.local/lib/node_modules/npm/bin/npm-cli.js", home + "/.local/lib/node_modules/npm",
		home + "/.local/share/corepack/corepack", other + "/bin/pnpm", other + "/lib/node_modules/pnpm/bin/pnpm.cjs", other + "/lib/node_modules/pnpm"}, s.Open, "not the yarn with a key in it")
	assert.Equal(t, []string{bin}, s.Programs)
	assert.Empty(t, s.Missing)
	put(t, home, "bin/yarn", "#!/usr/bin/env bash\nexec asdf exec yarn\n")
	shim := &Supplies{project: project}
	shim.addNode(t.Context(), home, map[string][]string{"package-lock.json": {"x"}})
	assert.Empty(t, shim.Missing, "the project does not use it")
	require.NoError(t, os.Remove(filepath.Join(bin, "npm")))
	put(t, bin, "npm", "#!/bin/sh\nexec node ../lib/node_modules/npm/bin/npm-cli.js\n")
	shim.addNode(t.Context(), home, map[string][]string{"package-lock.json": {"x"}, "yarn.lock": {"x"}})
	assert.Equal(t, []string{"yarn: " + home + "/bin/yarn only starts a program at another place"}, shim.Missing)
	_, root, err := s.findGo(t.Context(), project, files)
	require.NoError(t, err)
	assert.Equal(t, "/go1.25.1", root)
	require.Len(t, s.Missing, 1)
	for _, name := range []string{"c/go.mod", "d/go.mod", ": Go is not on the PATH, or not in the version that this file asks for"} {
		assert.Contains(t, s.Missing[0], name)
	}
}

// TestRealClaude_Supplies builds and tests the project of suppliedHome behind the lock.
func TestRealClaude_Supplies(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	home, project := suppliedHome(t)
	folder := filepath.Join(home, "runs/1/copy")
	_, err := Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	s, err := Supply(t.Context(), project, folder, home, filepath.Join(home, "runs/supplies"), "harbor", skillText)
	require.NoError(t, err)
	require.NoError(t, s.Fill(t.Context(), folder))

	bash := func(command string) step {
		return step{Tool: "Bash", Input: map[string]any{"command": command, "description": "Try something"}}
	}
	read := func(name string) step { return step{Tool: "Read", Input: map[string]any{"file_path": name}} }
	modules, root := filepath.Join(home, "go/pkg/mod"), filepath.Join(home, ".nvm/versions/node/v22")
	const firstClosed = 5
	steps := []step{
		bash("go test ./... ./docks/... 2>&1; go version"),
		bash("(cd web && which node && node index.js)"),
		bash(".venv/bin/tides && . .venv/bin/activate && python -c 'import json, ssl, sys; print(\"started from\", sys.base_prefix)'"),
		bash("head -50 " + filepath.Join(s.folder, "go/github.com/davecgh/go-spew@v1.1.2-0.20180830191138-d8f796af33cc/spew/spew.go")),
		bash("go get corp.example/other@v1.0.0"),
		// From here on nothing may work.
		bash("cat " + modules + "/corp.example/secret@v1.0.0/secret.go"),
		read(modules + "/corp.example/secret@v1.0.0/secret.go"),
		bash("cat " + modules + "/cache/vcs/1234/config"),
		bash("cat " + root + "/etc/npmrc " + root + "/lib/node_modules/npm/npmrc"),
		read(root + "/etc/npmrc"),
		bash("cat " + root + "/lib/node_modules/@corp/tool/index.js"),
		bash("cat " + project + "/web/node_modules/.npmrc " + project + "/.venv/pip.conf"),
		bash("grep -rl 'private wor[d]s' " + home + " 2>/dev/null | grep -v bin/node"),
		bash("echo x >> $(go env GOMODCACHE)/github.com/davecgh/go-spew@v1.1.2-0.20180830191138-d8f796af33cc/spew/spew.go; echo x > $(go env GOMODCACHE)/new.txt"),
		bash("echo x > " + root + "/bin/new.txt"),
		bash("cat " + home + "/.pyenv/versions/3/bin/corp-tool " + home + "/.pyenv/versions/3/lib/python3*/site-packages/corp/__init__.py"),
		bash("echo x > " + s.folder + "/python/1/bin/new.txt"),
	}
	model := standin.New(t, steps...)
	t.Setenv("GOPROXY", "http://user:"+strings.ReplaceAll(privateWords, " ", "")+"@localhost")
	standIn(t, home, model.URL)
	person, err := ReadPerson(os.Environ(), home)
	require.NoError(t, err)
	job := &Job{
		Claude: program, Model: standInModel, Prompt: "Find the code of the ship.", Out: filepath.Join(home, "runs/1/out"),
		Lock:     &Lock{Run: folder, Home: home, Person: person, Closed: []string{project}, Supplies: s},
		MaxTurns: 30, Limit: 4 * time.Minute, Expect: Expect{Skill: "harbor", With: true, Model: standInModel, Lines: LinesOf(skillText)},
	}
	a, err := job.Start(t.Context())
	require.NoError(t, err)
	assert.Equal(t, EndDone, a.End, a.Why)
	require.Len(t, model.Answers, len(steps))
	answer := func(i int) string { return model.Answers[fmt.Sprint(i)] }
	assert.Contains(t, answer(0), "ok  \tships")
	assert.Contains(t, answer(0), "ok  \tdocks")
	assert.Contains(t, answer(1), "left is here")
	assert.Contains(t, answer(1), root)
	assert.Contains(t, answer(2), "python is here")
	assert.Contains(t, answer(2), "started from")
	assert.Contains(t, answer(3), "package spew")
	assert.Contains(t, answer(4), "GOPROXY=off")
	for i := range steps {
		if i != firstClosed+7 { // It has the word itself.
			assert.NotContains(t, answer(i), privateWords, steps[i].Input)
		}
		assert.NotContains(t, answer(i), strings.ReplaceAll(privateWords, " ", ""))
	}
	t.Log(answer(firstClosed + 7))
	assert.NoFileExists(t, filepath.Join(s.folder, "go/new.txt"))
	assert.NoFileExists(t, filepath.Join(root, "bin/new.txt"))
	assert.NoFileExists(t, filepath.Join(s.folder, "python/1/bin/new.txt"))
	text, err := os.ReadFile(filepath.Join(modules, "github.com/davecgh/go-spew@v1.1.2-0.20180830191138-d8f796af33cc/spew/spew.go"))
	require.NoError(t, err)
	assert.False(t, strings.HasSuffix(string(text), "x\n"), "a run changed a module of the person")
}

// TestClean_compiled has keys in files that are no text.
func TestClean_compiled(t *testing.T) {
	folder := t.TempDir()
	key := "ghp_" + strings.Repeat("aB3", 20)
	zipped := func(name, text string) string {
		var out strings.Builder
		archive := zip.NewWriter(&out)
		part, err := archive.Create(name)
		require.NoError(t, err)
		_, err = part.Write([]byte(text))
		require.NoError(t, errors.Join(err, archive.Close()))
		return out.String()
	}
	var gzipped strings.Builder
	pack := gzip.NewWriter(&gzipped)
	_, err := pack.Write([]byte("a = '" + key + "'"))
	require.NoError(t, errors.Join(err, pack.Close()))
	aws := "\x00" + "AKIA" + "IOSFODNN7EXAMPLE"
	files := map[string]string{
		"left/app.pyz": "#!/usr/bin/env python3\n" + zipped("settings.py", key), "left/deep.zip": zipped("a.whl", zipped("settings.py", key)), "left/pem.zip": zipped("key.txt", "-----BEGIN PRIVATE KEY-----\n"+strings.Repeat("a", 64)),
		"left/env.zip": zipped("app/.env", "x"), "left/aws": aws,
		"corp/settings.py": "KEY = '" + key + "'\nCORP_PASSWORD = 'harbor'\n", "corp/__pycache__/old.cpython-313.pyc": "x", "corp/settings.pyc": "x", "corp/only.pyc": "x",
		"node_modules/.cache/babel/a.json": "x", ".vite/deps/a.js": "x", "left/dist/.vite/manifest.json": "x", "left/cache/a.js": "x",
		"left/tool": "\x00\x01" + key, "left/other": "\x00CHRONONIS" + "AKIA" + "ZETATOUCHINGOTHEsk-commentsPydocstyleOptionsconventionignore\x00_Z17highs_setCallbackP5HighsSt8functionIFviRKNSt7", "left/key.zip": zipped("settings.py", key), "left/plain.zip": zipped("settings.py", "x"), "left/index.js.map.gz": gzipped.String(),
	}
	for name, text := range files {
		put(t, folder, name, text)
	}
	python, err := exec.LookPath("python3")
	if err == nil {
		said, err := exec.CommandContext(t.Context(), python, "-m", "compileall", "-q", filepath.Join(folder, "corp/settings.py")).CombinedOutput() //nolint:gosec // G204: made above.
		require.NoError(t, err, string(said))
		made, err := filepath.Glob(filepath.Join(folder, "corp/__pycache__/settings.*.pyc"))
		require.NoError(t, err)
		require.Len(t, made, 1)
		text, err := os.ReadFile(made[0])
		require.NoError(t, err)
		require.Contains(t, string(text), key)
	}
	c, err := clean(t.Context(), folder, "harbor", skillText)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"corp/only.pyc", "left/tool", "left/key.zip", "left/index.js.map.gz", "left/app.pyz", "left/deep.zip", "left/pem.zip", "left/env.zip"}, c.secret)
	stay := []string{}
	require.NoError(t, filepath.WalkDir(folder, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		stay = append(stay, strings.TrimPrefix(path, folder+"/"))
		text, err := os.ReadFile(path) //nolint:gosec // G304: made above.
		assert.NotContains(t, string(text), key, path)
		return err
	}))
	assert.ElementsMatch(t, []string{"corp/settings.py", "left/cache/a.js", "left/other", "left/plain.zip", "left/aws", "left/dist/.vite/manifest.json"}, stay)
}

// TestWithoutTokens has the forms of common keys, and words that only look like one.
func TestWithoutTokens(t *testing.T) {
	long := strings.Repeat("aB3", 20)
	ghp := "ghp_" + long
	for _, key := range []string{
		"npm_" + long, "hf_" + long, "pypi-AgEI" + long, "AIza" + long[:35], "sk-" + long, "sk-proj-" + long, "sk-ant-api03-" + long, "sk-or-v1-" + long, "sk_live_" + long,
		ghp, "eyJhbGciOiJIUzI1." + "eyJzdWIiOiIxMjM0." + long,
	} {
		assert.Equal(t, "a = 'x'", string(withoutTokens([]byte("a = '"+key+"'"))), key)
	}
	for _, before := range []string{`\n`, `\t`, "TOKEN%3D", "TOKEN_", ghp + " "} {
		assert.Equal(t, strings.Replace(before, ghp, "x", 1)+"x", string(withoutTokens([]byte(before+ghp))))
	}
	for _, text := range []string{"sk-admin-dashboard-sidebar-navigation-item", "sk-fading-circle-and-more-names-of-a-class", "task-" + long, "npm_config_registry", "hf_hub_download", "npmAuthToken: ${NPM_TOKEN}", "eyJ"} {
		assert.Equal(t, text, string(withoutTokens([]byte(text))))
	}
	for name, want := range map[string]bool{
		"a/.condarc": true, "pip.conf": true, "npmrc": true, ".envrc": true, "x/tokens.json": true, ".env.example": false, "a/.yarnrc.yml": false, "b/environment.go": false, "secrets.go": false,
		"a/kubeconfig.go": false, "id_rsa.go": false, "id_rsa.old": true, ".envs/id_rsa.py": true,
	} {
		assert.Equal(t, want, hasSecretName(name), name)
	}
}

// TestWithoutKeys has private keys in code, and code that only names their lines.
func TestWithoutKeys(t *testing.T) {
	const begin, end = "-----BEGIN RSA PRIVATE KEY-----", "-----END RSA PRIVATE KEY-----"
	body := strings.Repeat("aB3", 20)
	names := "const first = `" + begin + "`\nconst last = `" + end + "`\n"
	for text, want := range map[string]string{
		names: names,
		names + "a = `" + begin + "\n" + body + "\n" + end + "`\nf()\nb = \"" + begin + `\n` + body + `\n` + end + "\"\n":                                              names + "a = `" + begin + "x" + end + "`\nf()\nb = \"" + begin + "x" + end + "\"\n",
		"a = `" + begin + "`\nf()\nb = `" + begin + "\r\nProc-Type: 4,ENCRYPTED\r\nDEK-Info: AES-128-CBC,00\r\n\r\n" + body + "\r\n" + end + "`\nsum = `" + body + "`": "a = `" + begin + "`\nf()\nb = `" + begin + "x" + end + "`\nsum = `" + body + "`",
	} {
		cleaned := withoutKeys([]byte(text))
		assert.Equal(t, want, string(cleaned))
		assert.False(t, wholeKey.Match(cleaned))
	}
	assert.True(t, wholeKey.Match([]byte(begin+"\n"+body)), "without its end it stays, and the file has to go")
}

func TestIsPrivateModule(t *testing.T) {
	const patterns = "corp.example/team,*.inner.example\n\ngit.example/*/secret,slash.example/a/"
	for module, want := range map[string]bool{
		"corp.example/team": true, "corp.example/team/tool/v2": true, "corp.example/other": false, "go.inner.example/x": true, "git.example/a/secret/b": true, "git.example/a": false, "slash.example/a/b": true,
	} {
		assert.Equal(t, want, isPrivateModule(patterns, module), module)
	}
	assert.False(t, isPrivateModule("", "corp.example/team"))
}

func TestFindPrivate(t *testing.T) {
	folder := t.TempDir()
	put(t, folder, ".modules.yaml", "layoutVersion: 5\nregistries:\n  default: https://registry.npmjs.org/\n  '@jsr': https://npm.jsr.io/\n  '@corp': https://npm.corp.example/\n")
	put(t, folder, "lib/python3.13/site-packages/tide-1.0.dist-info/direct_url.json", `{"url": "https://git.corp.example/tide", "vcs_info": {}}`)
	put(t, folder, "lib/python3.13/site-packages/ships-1.0.dist-info/direct_url.json", `{"url": "file:///home/me/ships"}`)
	put(t, folder, ".package-lock.json", `{"packages": {"odd": {"resolved": "https://npm.corp.example/odd.tgz"}, "node_modules/a/node_modules/@corp/b": {"resolved": "https://npm.corp.example/b.tgz"}}}`)
	s := &Supplies{}
	s.findPrivate(folder)
	assert.Equal(t, []string{"@corp/b", "odd", "@corp/*", "tide"}, s.Private)
}
