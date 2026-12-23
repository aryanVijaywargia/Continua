package coding

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/antigravity"
	"github.com/continua-ai/continua/internal/agentlog/opencode"
	"github.com/continua-ai/continua/internal/agentlog/pi"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

// wholeSample is the made-up history of an agent whose sessions are read whole at each change.
type wholeSample struct {
	write func(dir string, options samplekit.Options) error
	open  func(dir string) agentlog.History
	// tokens are those of all answers of all sessions: a fork adds only its own.
	tokens int64
}

var wholeSamples = map[agentlog.Agent]wholeSample{
	agentlog.OpenCode: {samplekit.WriteOpenCode, func(dir string) agentlog.History {
		return opencode.NewHistory(opencode.Places{Data: filepath.Join(dir, "opencode"), Config: filepath.Join(dir, "opencode-config")})
	}, 19_417},
	agentlog.Antigravity: {samplekit.WriteAntigravity, func(dir string) agentlog.History {
		return antigravity.NewHistory(filepath.Join(dir, "gemini"))
	}, 15_470},
	agentlog.Pi: {samplekit.WritePi, func(dir string) agentlog.History {
		return pi.NewHistory(filepath.Join(dir, "pi"))
	}, 17_437},
}

func TestImporter_WholeHistories(t *testing.T) {
	t.Parallel()
	for agent, sample := range wholeSamples {
		t.Run(string(agent), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			require.NoError(t, sample.write(dir, samplekit.Options{}))
			path := filepath.Join(t.TempDir(), "coding.db")
			db, err := Open(context.Background(), path)
			require.NoError(t, err)
			keepText(t, db)
			im := newImporter(db, []agentlog.History{sample.open(dir)})
			importOnce(t, im)
			require.Zero(t, im.state().FilesFailed)

			var tokens int64
			require.NoError(t, db.file.ReadDB().QueryRow(
				`SELECT sum(input_tokens + cache_write_tokens + cache_read_tokens + output_tokens) FROM sessions`).Scan(&tokens))
			assert.Equal(t, sample.tokens, tokens)
			assertActivity(t, db)

			before := dump(t, db)
			importOnce(t, im)
			assert.Equal(t, before, dump(t, db), "the same histories again")
			importOnce(t, newImporter(db, []agentlog.History{sample.open(dir)}))
			assert.Equal(t, before, dump(t, db), "after a restart")
			require.NoError(t, db.write(context.Background(), func(q *codingsqlite.Queries) error { return q.ReadAllAgain(context.Background()) }))
			importOnce(t, newImporter(db, []agentlog.History{sample.open(dir)}))
			assert.Equal(t, before, dump(t, db), "every session from its start again")
			require.NoError(t, db.Close())
			assert.Empty(t, filesWith(t, path, samplekit.NeverStored))
		})
	}
}

// OpenCode changes a row when a command ends, and adds rows. The rows in the store are then those of one
// read at the end.
func TestImporter_ARowOfADatabaseChanges(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, samplekit.WriteOpenCode(dir, samplekit.Options{}))
	open := wholeSamples[agentlog.OpenCode].open
	db := openTestDB(t)
	keepText(t, db)
	im := newImporter(db, []agentlog.History{open(dir)})
	importOnce(t, im)
	mark := func() (mark string) {
		require.NoError(t, db.file.ReadDB().QueryRow(`SELECT steps.mark FROM steps JOIN texts ON texts.source = steps.source AND texts.n = steps.seq
			WHERE texts.role = 'step_title' AND texts.text = 'npm run docs'`).Scan(&mark))
		return mark
	}
	require.Equal(t, "no_result", mark())

	history, err := sql.Open("sqlite", filepath.Join(dir, "opencode", "opencode.db"))
	require.NoError(t, err)
	at := samplekit.DefaultEnd.UnixMilli()
	_, err = history.Exec(`UPDATE part SET time_updated = ?1, data = json_set(data, '$.state.status', 'completed', '$.state.output', 'Docs are ready',
		'$.state.metadata.exit', 0, '$.state.time.end', ?1) WHERE data LIKE '%npm run docs%'`, at)
	require.NoError(t, err)
	_, err = history.Exec(`UPDATE session SET time_updated = ?`, at)
	require.NoError(t, err)
	require.NoError(t, history.Close())
	importOnce(t, im)
	assert.Equal(t, "ok", mark())

	once := openTestDB(t)
	keepText(t, once)
	importOnce(t, newImporter(once, []agentlog.History{open(dir)}))
	assert.Equal(t, dump(t, once), dump(t, db))
}
