package claudecode

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Files finds the files of sessions and subagents and nothing else. A quick look sees new
// files and live ones, and a full look also a change of an old one.
func TestHistory_Files(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	write := func(path, text string, age time.Duration) {
		t.Helper()
		path = filepath.Join(folder, filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		require.NoError(t, os.Chtimes(path, time.Time{}, time.Now().Add(-age)))
	}
	h := NewHistory(folder)
	sizes := func(all bool) map[string]int64 {
		t.Helper()
		files, err := h.Files(all)
		require.NoError(t, err)
		sizes := make(map[string]int64, len(files))
		for i := range files {
			source := &files[i].Source
			name := source.SessionID
			if source.Subagent != nil {
				name += "/" + source.Subagent.ID
			}
			assert.Equal(t, source.Subagent == nil, source.Key == source.MainKey, name)
			sizes[name] = files[i].Size
		}
		return sizes
	}
	write("notes.txt", "x", 0)
	write("shop/memory/a.md", "x", 0)
	write("shop/live.jsonl", "1", time.Minute)
	write("cafe/old.jsonl", "1", 48*time.Hour)
	write("shop/live/tool-results/r.txt", "x", 0)
	write("shop/live/subagents/agent-a.jsonl", "1", time.Minute)
	write("shop/live/subagents/deep/agent-b.jsonl", "1", time.Minute)
	write("shop/live/subagents/other.jsonl", "x", 0)
	assert.Equal(t, map[string]int64{"live": 1, "old": 1, "live/a": 1, "live/b": 1}, sizes(false))

	write("shop/live.jsonl", "12", 0)
	write("cafe/old.jsonl", "12", 0)
	write("shop/new.jsonl", "1", 0)
	write("kiosk/first.jsonl", "1", 0)
	require.NoError(t, os.Remove(filepath.Join(folder, "shop", "live", "subagents", "agent-a.jsonl")))
	assert.Equal(t, map[string]int64{"live": 2, "old": 1, "new": 1, "first": 1, "live/b": 1}, sizes(false))
	assert.Equal(t, int64(2), sizes(true)["old"])

	// Count finds the same files and opens nothing, also not what a subagent is for.
	count, bytes := h.Count()
	assert.Equal(t, 5, count)
	assert.Equal(t, int64(7), bytes)
	require.NoError(t, os.MkdirAll(filepath.Join(folder, "shop", "live", "subagents", "deep", "agent-b.meta.json"), 0o700))
	count, _ = NewHistory(folder).Count()
	assert.Equal(t, 5, count)

	none, err := NewHistory(filepath.Join(folder, "none")).Files(true)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// What cannot be read does not hide the rest.
func TestHistory_Checked(t *testing.T) {
	h := NewHistory(t.TempDir())
	assert.True(t, h.Checked("2.1.355"))
	assert.False(t, h.Checked("2.1.292"), "its subagents have too few output tokens")
	assert.False(t, h.Checked("2.1.999"), "nobody compared it yet")
}

func TestHistory_AFolderThatCannotBeRead(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(folder, "shop"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "shop", "a.jsonl"), nil, 0o600))
	if err := os.Symlink("loop", filepath.Join(folder, "loop")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	h := NewHistory(folder)
	for _, all := range []bool{true, false} {
		files, err := h.Files(all)
		require.Error(t, err)
		assert.Len(t, files, 1)
	}
}
