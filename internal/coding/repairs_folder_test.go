package coding

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMakeRepairsFolder(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	cache := filepath.Join(home, "cache")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", cache)
	if place, err := os.UserCacheDir(); err != nil || place != cache {
		cache = filepath.Join(home, "Library", "Caches") // On a Mac.
	}
	made := func(t *testing.T, data string) string {
		t.Helper()
		folder, err := MakeRepairsFolder(data)
		require.NoError(t, err)
		assert.DirExists(t, folder)
		return folder
	}
	for _, name := range []string{".continua", "my.claude/data", "claude/git"} {
		assert.Equal(t, filepath.Join(home, name, "repairs"), made(t, filepath.Join(home, name)))
	}
	// The real path counts, and each Continua has its own folder.
	worktree := filepath.Join(home, "ships/.claude/worktrees/one")
	require.NoError(t, os.MkdirAll(worktree, 0o700))
	require.NoError(t, os.Symlink(worktree, filepath.Join(home, "linked")))
	places := map[string]bool{}
	for _, name := range []string{"ships/.claude/worktrees/one", "linked", "ships/.Claude/two", "ships/.git/x", ".config/git/x"} {
		data := filepath.Join(home, name)
		folder := made(t, data)
		assert.Equal(t, cache, filepath.Dir(folder), name)
		assert.NoDirExists(t, filepath.Join(data, "repairs"))
		places[folder] = true
		require.NoError(t, os.WriteFile(filepath.Join(folder, "copy.md"), []byte("Text."), 0o600))
	}
	assert.Len(t, places, 4)
	require.NoError(t, DeleteRepairsFolder(worktree))
	left, err := os.ReadDir(cache)
	require.NoError(t, err)
	assert.Len(t, left, 3)

	below := filepath.Join(home, ".claude/home")
	t.Setenv("HOME", below)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(below, "cache"))
	_, err = MakeRepairsFolder(filepath.Join(below, ".continua"))
	require.ErrorIs(t, err, ErrNoRepairsFolder)
}
