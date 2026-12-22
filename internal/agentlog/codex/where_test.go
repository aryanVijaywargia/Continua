package codex

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

func TestWhere(t *testing.T) {
	dir := t.TempDir()
	kit, err := samplekit.WriteCodex(dir, samplekit.Options{})
	require.NoError(t, err)
	folders := map[string]string{}
	for _, session := range kit.Sessions {
		folders[session.ID] = session.Folder
	}
	history := NewHistory(filepath.Join(dir, "codex"))
	files, err := history.Files(true)
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for i := range files {
		folder, err := history.Where(&files[i])
		require.NoError(t, err)
		if files[i].Source.Subagent == nil {
			assert.Equal(t, folders[files[i].Source.SessionID], folder, files[i].Path)
		} else {
			assert.NotEmpty(t, folder)
		}
	}
}
