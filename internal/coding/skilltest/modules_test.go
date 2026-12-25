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
