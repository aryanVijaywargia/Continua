package skilltest

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMissingModule(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	gitIn(t, project, "init", "-q")
	gitIn(t, project, "config", "user.name", "Tester")
	gitIn(t, project, "config", "user.email", "tester@example.com")
	hash := "h1:" + strings.Repeat("A", 43) + "=\n"
	for name, text := range map[string]string{
		"go.mod":          "module example.com/ships\n\ngo 1.24\n\nrequire example.com/none v1.2.3\n",
		"go.sum":          "example.com/none v1.2.3 " + hash + "example.com/none v1.2.3/go.mod " + hash,
		"far/far.go":      "package far\n\nimport _ \"example.com/none/sail\"\n",
		"near/near.go":    "package near\n",
		"tests/a.go":      "package tests\n",
		"tests/a_test.go": "package tests\n\nimport _ \"example.com/ships/far\"\n",
		"web/a.ts":        "",
	} {
		put(t, project, name, text)
	}
	require.NoError(t, os.MkdirAll(filepath.Join(project, "vendor", "bin"), 0o700))
	require.NoError(t, os.Symlink("../../far", filepath.Join(project, "vendor", "bin", "tool"))) // Of no use to Go.
	gitIn(t, project, "add", ".")
	gitIn(t, project, "commit", "-q", "-m", "Work")
	old := strings.TrimSpace(gitIn(t, project, "rev-parse", "HEAD"))
	put(t, project, "far/far.go", "package far\n")
	gitIn(t, project, "commit", "-q", "-a", "-m", "Without it")
	place := filepath.Join(t.TempDir(), "place")
	for name, want := range map[string]string{
		"far/far.go": "example.com/none v1.2.3", "tests/a.go": "example.com/none v1.2.3", "near/near.go": "", "new/a.go": "", "web/a.ts": "",
	} {
		module, err := MissingModule(t.Context(), project, old, []string{name}, place)
		require.NoError(t, err)
		assert.Equal(t, want, module, name)
		assert.NoDirExists(t, place)
	}
	module, err := MissingModule(t.Context(), project, "HEAD", []string{"far/far.go"}, place)
	require.NoError(t, err)
	assert.Empty(t, module, "it looks at the commit")
	module, err = MissingModule(t.Context(), project, "0000000", []string{"far/far.go"}, place)
	require.NoError(t, err, "the copy says what is wrong with a commit")
	assert.Empty(t, module)
	assert.Empty(t, gitIn(t, project, "status", "--porcelain"))
}

// TestMissingModule_CanWork has commits that lack a module and can be tested anyway.
func TestMissingModule_CanWork(t *testing.T) {
	t.Parallel()
	hash := "h1:" + strings.Repeat("A", 43) + "=\n"
	for name, files := range map[string]map[string]string{
		"without a C compiler": {"a/a.go": "package a\n", "a/c.go": "//go:build cgo\n\npackage a\n\nimport _ \"example.com/none\"\n"},
		"its vendor is a link": {"a/a.go": "package a\n\nimport _ \"example.com/none\"\n", "vendor": ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			project := t.TempDir()
			gitIn(t, project, "init", "-q")
			gitIn(t, project, "config", "user.name", "Tester")
			gitIn(t, project, "config", "user.email", "tester@example.com")
			files["go.mod"] = "module example.com/ships\n\ngo 1.24\n\nrequire example.com/none v1.2.3\n"
			files["go.sum"] = "example.com/none v1.2.3 " + hash + "example.com/none v1.2.3/go.mod " + hash
			for name, text := range files {
				if name == "vendor" {
					require.NoError(t, os.Symlink("third", filepath.Join(project, name)))
					continue
				}
				put(t, project, name, text)
			}
			gitIn(t, project, "add", ".")
			gitIn(t, project, "commit", "-q", "-m", "Work")
			module, err := MissingModule(t.Context(), project, "HEAD", []string{"a/a.go"}, filepath.Join(t.TempDir(), "place"))
			require.NoError(t, err)
			assert.Empty(t, module)
		})
	}
}

// TestMissingModule_LeavesNothing has a project that Go gives up on at once. Its second process must not write after that.
func TestMissingModule_LeavesNothing(t *testing.T) {
	t.Parallel()
	project, base := t.TempDir(), t.TempDir()
	gitIn(t, project, "init", "-q")
	gitIn(t, project, "config", "user.name", "Tester")
	gitIn(t, project, "config", "user.email", "tester@example.com")
	put(t, project, "go.mod", "module example.com/ships\n\ngo 1.24\n")
	put(t, project, "go.work", "go 1.24\n\nuse (\n\t.\n\t./gone\n)\n")
	put(t, project, "a/a.go", "package a\n")
	gitIn(t, project, "add", ".")
	gitIn(t, project, "commit", "-q", "-m", "Work")
	for i := range 5 {
		module, err := MissingModule(t.Context(), project, "HEAD", []string{"a/a.go"}, filepath.Join(base, strconv.Itoa(i)))
		require.NoError(t, err)
		assert.Empty(t, module)
	}
	time.Sleep(300 * time.Millisecond)
	left, err := os.ReadDir(base)
	require.NoError(t, err)
	assert.Empty(t, left)
}

func TestLacksModule(t *testing.T) {
	t.Parallel()
	for output, want := range map[string]string{
		"a.go:8:2: example.com/None/v5@v5.3.1: module lookup disabled by GOPROXY=off\nFAIL":                "example.com/None/v5 v5.3.1",
		"go: example.com/a@v1.0.0 requires\n\texample.com/b@v1.2.3: module lookup disabled by GOPROXY=off": "example.com/b v1.2.3",
		"go: downloading example.com/c v1.0.0\nc.go:3:8: module lookup disabled by GOPROXY=off":            "example.com/c v1.0.0",
		"c.go:3:8: module lookup disabled by GOPROXY=off":                                                  "",
	} {
		name, isLacking := LacksModule(output)
		assert.True(t, isLacking)
		assert.Equal(t, want, name)
	}
	_, isLacking := LacksModule("go: downloading example.com/c v1.0.0\nok")
	assert.False(t, isLacking)
}

// TestNotWhole has modules that Go found, and that the runs would not get.
func TestNotWhole(t *testing.T) {
	t.Parallel()
	modules, copied := t.TempDir(), t.TempDir()
	put(t, modules, "cache/download/example.com/!none/@v/v1.2.3.ziphash", "h1:one=")
	put(t, copied, "go.sum", "example.com/None v1.2.3 h1:one=\nexample.com/None v1.2.3/go.mod h1:mod=\nexample.com/other v1.0.0 h1:two=\n")
	sums := []string{filepath.Join(copied, "go.sum"), filepath.Join(copied, "go.work.sum")}
	for listed, want := range map[string]string{
		"needs example.com/None v1.2.3 " + modules + "/example.com/!none@v1.2.3/a": "",
		"needs example.com/None v1.2.4 " + modules + "/example.com/!none@v1.2.4":   "example.com/None v1.2.4",
		"needs example.com/other v1.0.0 " + modules + "/example.com/other@v1.0.0":  "example.com/other v1.0.0",
		"needs example.com/other v1.0.0 " + copied + "/vendor/example.com/other":   "",
		"needs example.com/ships  " + copied:                                       "",
	} {
		assert.Equal(t, want, notWhole(copied, modules, []byte("x\n"+listed+"\n"), sums), listed)
	}
}
