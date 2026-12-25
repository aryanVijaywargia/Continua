package coding

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckoutIn(t *testing.T) {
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

	require.NoError(t, os.Mkdir(at("plain"), 0o700))
	assert.Nil(t, CheckoutIn(at("plain")))
	assert.Nil(t, CheckoutIn(at("not there")))

	git(root, "init", "-q", "-b", "main", "shop")
	shop := at("shop")
	git(shop, "commit", "-q", "--allow-empty", "-m", "Start")
	assert.Nil(t, CheckoutIn(shop), "the line reaches everybody")
	git(shop, "checkout", "-q", "-b", "fix/tides")
	assert.Equal(t, &Checkout{Branch: "fix/tides"}, CheckoutIn(shop))
	git(shop, "pack-refs", "--all")
	assert.Equal(t, &Checkout{Branch: "fix/tides"}, CheckoutIn(shop), "main is in packed-refs")
	git(shop, "checkout", "-q", "--detach")
	assert.Equal(t, &Checkout{}, CheckoutIn(shop))

	git(shop, "checkout", "-q", "main")
	git(shop, "worktree", "add", "-q", at("shop-2"), "fix/tides")
	assert.Equal(t, &Checkout{Branch: "main", Worktrees: true}, CheckoutIn(shop))
	require.NoError(t, os.RemoveAll(at("shop-2")))
	assert.Nil(t, CheckoutIn(shop), "somebody deleted it without Git")

	// The server says which one is the main branch.
	git(shop, "branch", "-q", "trunk")
	git(shop, "update-ref", "refs/remotes/origin/trunk", "main")
	git(shop, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	assert.Equal(t, &Checkout{Branch: "main"}, CheckoutIn(shop))
	git(shop, "checkout", "-q", "trunk")
	assert.Nil(t, CheckoutIn(shop))

	git(root, "init", "-q", "-b", "develop", "own")
	assert.Nil(t, CheckoutIn(at("own")), "it has no other branch")

	// A bare repository with its worktrees beside it has no working copy in the folder of the project.
	require.NoError(t, os.Mkdir(at("bare"), 0o700))
	git(shop, "clone", "-q", "--bare", shop, at("bare/.bare"))
	require.NoError(t, os.WriteFile(at("bare/.git"), []byte("gitdir: ./.bare\n"), 0o600))
	git(at("bare"), "worktree", "add", "-q", "fix", "fix/tides")
	assert.Nil(t, CheckoutIn(at("bare")))
}
