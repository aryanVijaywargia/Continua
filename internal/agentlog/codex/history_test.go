package codex

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

func thread(id, fields string) string {
	return `{"timestamp":"2026-03-14T09:00:00.000Z","type":"session_meta","payload":{"id":"` + id + `"` + fields + `}}` + "\n"
}

func writeThreads(t *testing.T, files map[string]string) *History {
	t.Helper()
	home := t.TempDir()
	for name, data := range files {
		path := filepath.Join(home, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	}
	return NewHistory(home)
}

func TestHistory_Files(t *testing.T) {
	t.Parallel()
	h := writeThreads(t, map[string]string{
		"sessions/2026/03/14/rollout-a-1.jsonl":      thread("a", ""),
		"archived_sessions/rollout-a-1.jsonl":        thread("a", ""), // While Codex moves it.
		"sessions/2026/03/15/rollout-b-a.jsonl":      thread("a", `,"history_base":{"thread_id":"a"}`),
		"sessions/2026/03/15/rollout-c-1.jsonl":      thread("child", `,"parent_thread_id":"a","source":{"subagent":{"thread_spawn":{"parent_thread_id":"a","agent_path":"/root/look_around","agent_role":"explorer"}}}`),
		"sessions/2026/03/15/rollout-d-1.jsonl":      thread("grandchild", `,"source":{"subagent":{"thread_spawn":{"parent_thread_id":"child"}}},"forked_from_id":"child"`),
		"sessions/2026/03/15/rollout-e-1.jsonl":      thread("guard", `,"parent_thread_id":"a","thread_source":"guardian_review"`),
		"sessions/2026/03/15/rollout-f-1.jsonl":      thread("fork", `,"forked_from_id":"a","source":"cli"`),
		"sessions/2026/03/15/rollout-g-1.jsonl":      `{"id":"very old","instructions":null}` + "\n",
		"sessions/2026/03/15/rollout-h-1.jsonl":      strings.TrimSuffix(thread("half", ""), "}}\n"),
		"sessions/2026/03/15/notes.jsonl":            thread("no", ""),
		"sessions/2026/03/rollout-elsewhere.txt":     "",
		"sessions/2026/03/14/x/rollout-deep.jsonl":   thread("deep", ""),
		"session_index.jsonl":                        "{}\n",
		"archived_sessions/rollout-put-away-1.jsonl": thread("away", ""),
	})
	files, err := h.Files(true)
	require.NoError(t, err)
	got := map[string]agentlog.Source{}
	for _, file := range files {
		got[filepath.Base(file.Path)] = file.Source
	}
	main := func(id, key, from string) agentlog.Source {
		s := agentlog.Source{Agent: agentlog.Codex, SessionID: id, Key: keyOf(key), MainKey: keyOf(key)}
		if from != "" {
			s.GoesOnFrom = keyOf(from)
		}
		return s
	}
	grandchild := func(source agentlog.Source) agentlog.Source {
		source.Parents = []string{keyOf("child")}
		return source
	}
	subagent := func(id string, about agentlog.Subagent) agentlog.Source {
		about.ID = id
		return agentlog.Source{Agent: agentlog.Codex, SessionID: "a", Key: keyOf(id), MainKey: keyOf("a"), Subagent: &about}
	}
	assert.Equal(t, map[string]agentlog.Source{
		"rollout-a-1.jsonl":        main("a", "a", ""),
		"rollout-b-a.jsonl":        main("a", "rollout-b-a.jsonl", "a"),
		"rollout-c-1.jsonl":        subagent("child", agentlog.Subagent{Name: "explorer", Task: "look around"}),
		"rollout-d-1.jsonl":        grandchild(subagent("grandchild", agentlog.Subagent{})),
		"rollout-e-1.jsonl":        subagent("guard", agentlog.Subagent{Name: "guardian_review"}),
		"rollout-f-1.jsonl":        main("fork", "fork", "a"),
		"rollout-put-away-1.jsonl": main("away", "away", ""),
	}, got)
	count, size := h.Count()
	assert.Equal(t, 9, count, "it does not open the files")
	assert.Positive(t, size)
}

// A file that Codex compressed or put away is the same file.
func TestHistory_TheKeyStays(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := samplekit.WriteCodex(dir, samplekit.Options{})
	require.NoError(t, err)
	h := NewHistory(filepath.Join(dir, "codex"))
	files, err := h.Files(true)
	require.NoError(t, err)
	i := 0
	for i < len(files) && !strings.HasSuffix(files[i].Path, ".zst") {
		i++
	}
	require.Less(t, i, len(files), "the kit has a compressed file")
	before := files[i].Source
	to := filepath.Join(dir, "codex", "archived_sessions", filepath.Base(files[i].Path))
	require.NoError(t, os.MkdirAll(filepath.Dir(to), 0o700))
	require.NoError(t, os.Rename(files[i].Path, to))
	files, err = h.Files(true)
	require.NoError(t, err)
	found := false
	for _, file := range files {
		if file.Path == to {
			found = true
			assert.Equal(t, before, file.Source)
		}
	}
	assert.True(t, found)
}

func TestHistory_NoFolder(t *testing.T) {
	t.Parallel()
	h := NewHistory(filepath.Join(t.TempDir(), "none"))
	files, err := h.Files(true)
	require.NoError(t, err)
	assert.Empty(t, files)
	count, _ := h.Count()
	assert.Zero(t, count)
}

// No content of a file stops the reader.
func FuzzReader(f *testing.F) {
	dir := f.TempDir()
	_, err := samplekit.WriteCodex(dir, samplekit.Options{})
	require.NoError(f, err)
	require.NoError(f, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".jsonl" {
			return err
		}
		data, err := os.ReadFile(path)
		f.Add(data)
		return err
	}))
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := newReader(mainFile, "", nil)
		require.NoError(t, err)
		for line := range bytes.Lines(data) {
			r.Line(line)
		}
		_, state, err := r.Batch()
		require.NoError(t, err)
		_, err = newReader(mainFile, state, nil)
		require.NoError(t, err)
	})
}
