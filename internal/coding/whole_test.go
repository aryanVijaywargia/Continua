package coding

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/antigravity"
	"github.com/continua-ai/continua/internal/agentlog/cursor"
	"github.com/continua-ai/continua/internal/agentlog/grok"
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
	agentlog.Grok: {samplekit.WriteGrok, func(dir string) agentlog.History {
		return grok.NewHistory(filepath.Join(dir, "grok", "sessions"))
	}, 19_417},
	agentlog.Cursor: {samplekit.WriteCursor, func(dir string) agentlog.History {
		return cursor.NewHistory(filepath.Join(dir, "cursor", "projects"))
	}, 0},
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

// piLines writes a session of Pi with some skills and requests. Without ids it is one of an old version.
func piLines(t *testing.T, name string, skills, requests int, withIDs bool) {
	t.Helper()
	at := samplekit.DefaultEnd.Add(-time.Hour)
	var lines strings.Builder
	n := 0
	add := func(kind string, fields map[string]any) {
		n++
		at = at.Add(time.Second)
		fields["type"], fields["timestamp"] = kind, at.Format(time.RFC3339Nano)
		if withIDs {
			fields["id"] = fmt.Sprintf("e%d", n)
		}
		require.NoError(t, json.NewEncoder(&lines).Encode(fields))
	}
	add("session", map[string]any{"cwd": "/home/dev/projects/tide-clock"})
	var listed strings.Builder
	for i := range skills {
		fmt.Fprintf(&listed, "<skill><name>a-long-skill-name-%d</name><description>Help.</description></skill>", i)
	}
	add("message", map[string]any{"message": map[string]any{"role": "system", "sections": map[string]any{"skills": listed.String()}}})
	for i := range requests {
		add("message", map[string]any{"message": map[string]any{"role": "user", "content": fmt.Sprintf("prompt %d", i+1), "timestamp": at.UnixMicro()}})
		add("message", map[string]any{"message": map[string]any{
			"role": "assistant", "model": "made-up-1", "usage": map[string]any{"input": 100 + i, "output": 10},
			"content": []any{map[string]any{"type": "text", "text": "Done."}, map[string]any{"type": "toolCall", "name": "read", "arguments": map[string]any{"path": "a.go"}}},
		}})
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
	require.NoError(t, os.WriteFile(name, []byte(lines.String()), 0o600))
}

// The rows of a session that grew are those of one read, also when a long list of skills is before them.
// A session without ids, and with times in another unit, is read too.
func TestImporter_AWholeSessionGrows(t *testing.T) {
	t.Parallel()
	for _, skills := range []int{1, 60} {
		for _, withIDs := range []bool{true, false} {
			t.Run(fmt.Sprint(skills, withIDs), func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				name := filepath.Join(dir, "--tide--", "2026-01-01_one.jsonl")
				grown, once := openTestDB(t), openTestDB(t)
				keepText(t, grown)
				keepText(t, once)
				im := newImporter(grown, []agentlog.History{pi.NewHistory(dir)})
				for _, requests := range []int{20, 22} {
					piLines(t, name, skills, requests, withIDs)
					importOnce(t, im)
					require.Zero(t, im.state().FilesFailed)
				}
				importOnce(t, newImporter(once, []agentlog.History{pi.NewHistory(dir)}))
				assert.Equal(t, dump(t, once), dump(t, grown))
				var input, requests int64
				require.NoError(t, grown.file.ReadDB().QueryRow(`SELECT sum(input_tokens), (SELECT count(*) FROM requests) FROM sessions`).Scan(&input, &requests))
				assert.Equal(t, []int64{2431, 22}, []int64{input, requests})
			})
		}
	}
}
