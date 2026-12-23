package opencode

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog/readtest"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

func TestHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, samplekit.WriteOpenCode(dir, samplekit.Options{}))
	readtest.Same(t, "sample", NewHistory(Places{
		Data: filepath.Join(dir, "opencode"), Config: filepath.Join(dir, "opencode-config"),
	}))
}

// A quick look takes the numbers of an old session from before. A full one finds what it missed.
func TestHistory_OldSessionChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, samplekit.WriteOpenCode(dir, samplekit.Options{}))
	history := NewHistory(Places{Data: filepath.Join(dir, "opencode")})
	rows := func(all bool) (sum int64) {
		files, err := history.Files(all)
		require.NoError(t, err)
		for i := range files {
			sum += files[i].Size
		}
		return sum
	}
	before := rows(true)

	db, err := sql.Open("sqlite", filepath.Join(dir, "opencode", "opencode.db"))
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO session_message SELECT 'msg_later', session_id, type, seq + 1000, time_created, time_updated, data FROM session_message LIMIT 1`)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	require.Equal(t, before, rows(false))
	require.Equal(t, before+1, rows(true))
}
