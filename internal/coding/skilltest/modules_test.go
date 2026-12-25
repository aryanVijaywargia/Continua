package skilltest

import (
	"path/filepath"
	"strings"
	"testing"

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
