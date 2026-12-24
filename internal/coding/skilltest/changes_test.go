package skilltest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSmallChanges(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", project, "-c", "user.name=dev", "-c", "user.email=dev@example.com"}, args...)...)
		said, err := cmd.CombinedOutput()
		require.NoError(t, err, string(said))
		return strings.TrimSpace(string(said))
	}
	files := 0
	commit := func(message string, texts map[string]string) string {
		t.Helper()
		files++
		for name, text := range texts {
			require.NoError(t, os.MkdirAll(filepath.Join(project, filepath.Dir(name)), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(project, name), []byte(text+strings.Repeat("\n", files)), 0o600))
		}
		run("add", ".")
		run("commit", "-q", "--allow-empty", "--cleanup=verbatim", "-m", message)
		return run("rev-parse", "HEAD")
	}
	const text = "a\nb\nc\n"
	run("init", "-q", "-b", "main")
	require.False(t, IsRoot(t.Context(), project), "a project without a commit has no earlier work")
	root := commit("Begin the shop with a cart", map[string]string{"cart.go": text})
	require.True(t, IsRoot(t.Context(), project))
	plain := commit("Add a discount to the cart (#12)\n\nIt is a percentage.\n\nCo-Authored-By: Somebody <a@example.com>\nCloses #11", map[string]string{"cart.go": text + "d\ne\nf\n"})
	tested := commit("Round the price of the cart", map[string]string{"price.go": text, "price_test.go": text})
	for name, one := range map[string]map[string]string{
		"Explain the cart in words":                                        {"README.md": text},
		"Test the cart some more":                                          {"cart_test.go": text},
		"Fix it":                                                           {"fix.go": text},
		"Bump the version of the cart":                                     {"bump.go": text},
		"Revert the discount of the cart":                                  {"revert.go": text},
		"Write the whole shop at once":                                     {"shop.go": strings.Repeat("a\n", 201)},
		"Make the types of the shop anew":                                  {"dist/types.js": text},
		"Change nothing at all in here":                                    {},
		"Log in with ghp_" + strings.Repeat("a1B2", 9) + " for now":        {"login.go": text},
		"Tell a long story of the cart\n\n" + strings.Repeat("word ", 700): {"story.go": text},
	} {
		commit(name, one)
	}
	run("checkout", "-q", "-b", "other", root)
	far := commit("Show the tax in the cart", map[string]string{"tax.go": text})
	commit("Leave the cart half done here", map[string]string{"half.go": text})
	run("update-ref", "refs/remotes/origin/main", far)
	run("checkout", "-q", "main")

	changes, err := SmallChanges(t.Context(), project)
	require.NoError(t, err)
	byID := map[string]SmallChange{}
	for _, c := range changes {
		assert.WithinDuration(t, time.Now(), c.At, time.Minute)
		c.At = time.Time{}
		byID[c.ID] = c
	}
	const about = "Add a discount to the cart\n\nIt is a percentage."
	assert.Equal(t, map[string]SmallChange{
		plain:  {ID: plain, Parent: root, Text: about},
		tested: {ID: tested, Parent: plain, Text: "Round the price of the cart", HasTest: true},
		far:    {ID: far, Parent: root, Text: "Show the tax in the cart"},
	}, byID)

	assert.Equal(t, about, ChangeText(t.Context(), project, plain))
	assert.Empty(t, ChangeText(t.Context(), project, strings.Repeat("0", 40)))
	assert.Empty(t, ChangeText(t.Context(), project, "--all"))
}
