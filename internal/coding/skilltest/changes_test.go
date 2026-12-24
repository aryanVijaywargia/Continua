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
	plain := commit("Add a discount to the cart (#12)\n\nIt is a percentage.\n\nCo-Authored-By: Somebody <a@example.com>\nCloses #11\nPart of #9, #10 and #12.", map[string]string{"cart.go": text + "d\ne\nf\n"})
	tested := commit("Round the price of the cart", map[string]string{"price.go": text, "price_test.go": text})
	lines := func(n int) string { return strings.Repeat("a\n", n) }
	good := map[string]string{}
	for message, one := range map[string]map[string]string{
		"Release the lock when a worker stops":               {"lock.go": text},
		"Merged price lists sort faster now":                 {"clock.ts": text, "package-lock.json": lines(9000)},
		"Sort the carts by name\n\nnon-goals: the tax of it": {"blocks/sort.go": text, "README.md": lines(20)},
	} {
		good[commit(message, one)] = message
	}
	commit("Sort it\n\nWith a long text", map[string]string{"sort.go": text})
	for message, one := range map[string]map[string]string{
		"Explain the cart in words":                                        {"README.md": text},
		"Test the cart some more":                                          {"cart_test.go": text},
		"Fix it":                                                           {"fix.go": text},
		"Bump the version of the cart":                                     {"bump.go": text},
		"chore: bump version to 1.2.3":                                     {"bump.go": text},
		"chore(release): publish version 1.2.3":                            {"bump.go": text},
		"Revert the discount of the cart":                                  {"revert.go": text},
		"Address review comments from the team":                            {"review.go": text},
		"Apply suggestions from code review":                               {"review.go": text},
		"Port the fix from the other repository":                           {"port.go": text},
		"Write the whole shop at once":                                     {"shop.go": lines(201)},
		"Write a new editor for the blocks":                                {"src/blocks/editor.ts": lines(400), "src/a.ts": text},
		"Add all of the prices as data":                                    {"data.json": lines(800), "data.go": text},
		"Show a picture of the cart":                                       {"cart.png": "\x00\x01", "picture.go": text},
		"Make the types of the shop anew":                                  {"dist/types.js": text},
		"Change nothing at all in here":                                    {},
		"Log in with ghp_" + strings.Repeat("a1B2", 9) + " for now":        {"login.go": text},
		"Tell a long story of the cart\n\n" + strings.Repeat("word ", 700): {"story.go": text},
	} {
		commit(message, one)
	}
	run("mv", "sort.go", "sorted.go")
	run("commit", "-q", "-m", "Give the file with the sort another name")
	renamed := run("rev-parse", "HEAD")
	good[renamed] = "Give the file with the sort another name"
	run("checkout", "-q", "-b", "other", root)
	far := commit("Show the tax in the cart", map[string]string{"tax.go": text})
	commit("Leave the cart half done here", map[string]string{"half.go": text})
	run("update-ref", "refs/remotes/origin/main", far)
	run("checkout", "-q", "main")

	changes, err := SmallChanges(t.Context(), project)
	require.NoError(t, err)
	byID := map[string]SmallChange{}
	for _, c := range changes {
		if message, isGood := good[c.ID]; isGood {
			assert.Equal(t, message, c.Text)
			assert.NotEmpty(t, c.Files)
			delete(good, c.ID)
			continue
		}
		assert.WithinDuration(t, time.Now(), c.At, time.Minute)
		c.At = time.Time{}
		byID[c.ID] = c
	}
	assert.Empty(t, good, "these are tasks too")
	const about = "Add a discount to the cart\n\nIt is a percentage."
	assert.Equal(t, map[string]SmallChange{
		plain:  {ID: plain, Parent: root, Text: about, Files: []string{"cart.go"}},
		tested: {ID: tested, Parent: plain, Text: "Round the price of the cart", HasTest: true, Files: []string{"price.go", "price_test.go"}},
		far:    {ID: far, Parent: root, Text: "Show the tax in the cart", Files: []string{"tax.go"}},
	}, byID)

	assert.Equal(t, about, ChangeText(t.Context(), project, plain))
	assert.Empty(t, ChangeText(t.Context(), project, strings.Repeat("0", 40)))
	assert.Empty(t, ChangeText(t.Context(), project, "--all"))
}

func TestChangeText(t *testing.T) {
	t.Parallel()
	for _, good := range []string{
		"Merge tag lists before saving", "Merge main config with the defaults", "Revert button does nothing on click", "Bump the font size of headings",
		"Release version lock on shutdown", "Show review comments next to the line", "feat(pr): list PR comments in the panel", "1.5 seconds is too short here",
	} {
		assert.Equal(t, good, changeText(good))
	}
	for _, bad := range []string{
		"Merge branch 'main' into cart", "Merge pull request #1 from a/b", "Merge remote-tracking branch 'origin/main'", "Revert \"Add a discount to it\"",
		"Bump react from 18.2 to 18.3", "chore: bump version to 1.2.3", "Bump the version of the cart", "chore(release): publish version 1.2.3", "Release v1.2.3 of the shop",
		"[WIP] parser of the cart", "Address PR feedback on the parser", "Address feedback from the review", "Repair what the review found", "chore(deps): update all of it",
	} {
		assert.Empty(t, changeText(bad), bad)
	}
	assert.Equal(t, "Add a discount to the cart\n\n* Read it\n\n* Show it", changeText("Add a discount to the cart (#3)\n\n* Read it\n\nCo-Authored-By: A <a@example.com>\nClaude-Session: https://example.com/1\n* Show it\n\nClaude-Session: https://example.com/1\n"))
}

// TestSmallChanges_Partial has a clone that loads old files when somebody needs them. Continua does not make it load any.
func TestSmallChanges_Partial(t *testing.T) {
	t.Parallel()
	from, project := t.TempDir(), filepath.Join(t.TempDir(), "clone")
	run := func(args ...string) string {
		t.Helper()
		said, err := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=dev", "-c", "user.email=dev@example.com"}, args...)...).CombinedOutput() //nolint:gosec // G204: a made-up project.
		require.NoError(t, err, string(said))
		return strings.TrimSpace(string(said))
	}
	run("-C", from, "init", "-q")
	run("-C", from, "config", "uploadpack.allowFilter", "true")
	for i, message := range []string{"Begin the shop with a cart", "Add a discount to the cart", "Round the price of the cart"} {
		require.NoError(t, os.WriteFile(filepath.Join(from, "cart.go"), []byte(strings.Repeat("a\n", 4*(i+1))), 0o600))
		run("-C", from, "add", ".")
		run("-C", from, "commit", "-q", "-m", message)
	}
	run("clone", "-q", "--filter=blob:none", "file://"+from, project)
	packs := func() []string {
		found, err := filepath.Glob(filepath.Join(project, ".git", "objects", "pack", "*.pack"))
		require.NoError(t, err)
		return found
	}
	before := packs()
	_, err := SmallChanges(t.Context(), project)
	require.Error(t, err)
	_, err = CopyOld(t.Context(), project, run("-C", project, "rev-parse", "HEAD~1"), filepath.Join(t.TempDir(), "copy"))
	require.ErrorContains(t, err, "take the project from Git")
	assert.Equal(t, before, packs())
}
