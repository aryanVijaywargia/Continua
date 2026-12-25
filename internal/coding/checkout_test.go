package coding

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckoutOf(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	git := func(folder string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=Dev", "-c", "user.email=dev@example.com"}, args...)...) //nolint:gosec // G204: a test.
		cmd.Dir = folder
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	at := func(name string) string { return filepath.Join(root, name) }
	checkoutIn := func(project string) *Checkout {
		return CheckoutOf(t.Context(), project, filepath.Join(project, "CLAUDE.md"))
	}

	require.NoError(t, os.Mkdir(at("plain"), 0o700))
	assert.Nil(t, checkoutIn(at("plain")))
	assert.Nil(t, checkoutIn(at("not there")))

	git(root, "init", "-q", "-b", "main", "shop")
	shop := at("shop")
	git(shop, "commit", "-q", "--allow-empty", "-m", "Start")
	assert.Nil(t, checkoutIn(shop), "the line reaches everybody")
	git(shop, "checkout", "-q", "-b", "fix/tides")
	assert.Equal(t, &Checkout{Branch: "fix/tides"}, checkoutIn(shop))
	git(shop, "pack-refs", "--all")
	assert.Equal(t, &Checkout{Branch: "fix/tides"}, checkoutIn(shop), "main is in packed-refs")
	git(shop, "checkout", "-q", "--detach")
	assert.Equal(t, &Checkout{}, checkoutIn(shop))

	git(shop, "checkout", "-q", "main")
	git(shop, "worktree", "add", "-q", at("shop-2"), "fix/tides")
	assert.Equal(t, &Checkout{Branch: "main", Worktrees: true}, checkoutIn(shop))
	require.NoError(t, os.Remove(at("shop-2/.git")))
	assert.Nil(t, checkoutIn(shop), "somebody deleted it without Git")

	require.NoError(t, os.Mkdir(at("shop/.claude"), 0o700))
	inFolder := func() *Checkout { return CheckoutOf(t.Context(), shop, at("shop/.claude/CLAUDE.md")) }
	git(shop, "checkout", "-q", "--detach")
	assert.Equal(t, &Checkout{}, inFolder())
	git(at("shop/.claude"), "init", "-q")
	assert.Nil(t, inFolder(), "it is in another repository")
	git(shop, "checkout", "-q", "main")

	// The server says which one is the main branch.
	git(shop, "branch", "-q", "trunk")
	git(shop, "update-ref", "refs/remotes/origin/trunk", "main")
	git(shop, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	assert.Equal(t, &Checkout{Branch: "main"}, checkoutIn(shop))
	git(shop, "checkout", "-q", "trunk")
	assert.Nil(t, checkoutIn(shop))

	git(root, "init", "-q", "-b", "develop", "own")
	assert.Nil(t, checkoutIn(at("own")), "it has no other branch")
	git(at("own"), "fetch", "-q", shop, "main:refs/remotes/upstream/main")
	assert.Equal(t, &Checkout{Branch: "develop"}, checkoutIn(at("own")), "the server has a main branch")
	git(at("own"), "pack-refs", "--all")
	assert.Equal(t, &Checkout{Branch: "develop"}, checkoutIn(at("own")))

	git(shop, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", shop, "lib")
	assert.Nil(t, checkoutIn(at("shop/lib")))
	git(at("shop/lib"), "worktree", "add", "-q", "-b", "more", at("lib-2"))
	assert.Equal(t, &Checkout{Branch: "trunk", Worktrees: true}, checkoutIn(at("shop/lib")))

	// A bare repository with its worktrees beside it has no working copy in the folder of the project.
	require.NoError(t, os.Mkdir(at("bare"), 0o700))
	git(shop, "clone", "-q", "--bare", shop, at("bare/.bare"))
	require.NoError(t, os.WriteFile(at("bare/.git"), []byte("gitdir: ./.bare\n"), 0o600))
	git(at("bare"), "worktree", "add", "-q", "fix", "fix/tides")
	assert.Nil(t, checkoutIn(at("bare")))

	over, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Nil(t, CheckoutOf(over, at("own"), at("own/CLAUDE.md")), "it waits for no disk")
}

// A home folder can be a repository with settings, and then a worktree of it is a project of its own.
func TestCheckoutOf_WorktreeOfTheHomeFolder(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("HOME", root)
	fix := filepath.Join(root, "dots-fix")
	for _, args := range [][]string{
		{"init", "-q", "-b", "laptop"},
		{"-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-q", "--allow-empty", "-m", "Start"},
		{"worktree", "add", "-q", "-b", "fix", fix},
	} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput() //nolint:gosec // G204: a test.
		require.NoError(t, err, string(out))
	}
	assert.Nil(t, CheckoutOf(t.Context(), fix, filepath.Join(fix, "CLAUDE.md")), "the open branch of the home folder is another one")
}
