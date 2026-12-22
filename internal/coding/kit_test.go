package coding

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/codex"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

// read imports what is in the history folder of dir now, as one round of the importer does.
func read(t *testing.T, db *DB, dir string) {
	t.Helper()
	im := newImporter(db, []agentlog.History{
		claudecode.NewHistory(filepath.Join(dir, "claude", "projects")), codex.NewHistory(filepath.Join(dir, "codex")),
	})
	more, err := im.once(context.Background(), true, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.False(t, more)
	require.Zero(t, im.state().FilesFailed)
}

// keepText keeps the text for ever: the sample kit's sessions are always of the same days.
func keepText(t *testing.T, db *DB) {
	t.Helper()
	require.NoError(t, db.ChangeSettings(context.Background(), SettingsChange{KeepTextDays: ptr(0)}))
}

// query runs a query and passes each row to scan.
func query(t *testing.T, db *DB, scan func(func(...any) error) error, sql string, args ...any) {
	t.Helper()
	rows, err := db.file.ReadDB().Query(sql, args...)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		require.NoError(t, scan(rows.Scan))
	}
	require.NoError(t, rows.Err())
}

func at(us int64) time.Time { return time.UnixMicro(us).UTC() }

// runOf returns what is stored of one file, in the words of the answer sheet.
func runOf(t *testing.T, db *DB, session, subagent string) samplekit.Run {
	t.Helper()
	var run samplekit.Run
	query(t, db, func(scan func(...any) error) error {
		var r samplekit.Request
		var start, end int64
		err := scan(&r.RecordID, &r.PromptID, &r.Prompt, &start, &end, &r.Inherited)
		r.At, r.Length = at(start), at(end).Sub(at(start))
		run.Requests = append(run.Requests, r)
		return err
	}, `SELECT r.record_id, coalesce(r.prompt_id, ''), t.text, r.started_at, r.ended_at,
			coalesce(o.session <> f.session, 0)
		FROM requests r JOIN sources f ON f.id = r.source JOIN sessions s ON s.id = f.session
		JOIN messages m ON m.id = r.message LEFT JOIN sources o ON o.id = m.counted_in
		JOIN texts t ON t.source = r.source AND t.role = 'prompt' AND t.n = r.number
		WHERE s.public_id = ? AND f.subagent_id = ? ORDER BY r.number`, session, subagent)
	query(t, db, func(scan func(...any) error) error {
		var step samplekit.Step
		var start, end int64
		var check samplekit.Check
		k := &step.Tokens
		err := scan(&step.SourceID, &step.Kind, &step.Name, &start, &end, &step.HasResult, &step.Mark,
			&k.Input, &k.CacheWrite, &k.CacheRead, &k.Output, &step.CountedIn, &check.Tool, &check.Verdict, &check.FeedsPipe)
		step.At, step.Inherited = at(start), step.CountedIn != ""
		if step.HasResult {
			step.Took = at(end).Sub(step.At)
		}
		if check.Tool != "" {
			check.Unmarked = check.Verdict == "failed" && step.Mark == "ok"
			check.FeedsPipe = check.FeedsPipe && check.Unmarked
			step.Check = &check
		}
		run.Steps = append(run.Steps, step)
		return err
	}, `SELECT p.source_id, p.kind, p.name, p.started_at, coalesce(p.ended_at, 0), p.kind = 'TOOL' AND p.ended_at IS NOT NULL,
			coalesce(p.mark, ''), p.input_tokens, p.cache_write_tokens, p.cache_read_tokens, p.output_tokens,
			coalesce(CASE WHEN o.session <> f.session THEN c.public_id END, ''),
			coalesce(k.check_tool, ''), coalesce(k.check_verdict, ''), coalesce(k.feeds_pipe, 0)
		FROM steps p LEFT JOIN commands k ON k.source = p.source AND k.seq = p.seq JOIN sources f ON f.id = p.source JOIN sessions s ON s.id = f.session
		JOIN messages m ON m.id = p.message LEFT JOIN sources o ON o.id = m.counted_in LEFT JOIN sessions c ON c.id = o.session
		WHERE s.public_id = ? AND f.subagent_id = ? ORDER BY p.seq`, session, subagent)
	return run
}

// assertSubagents compares the tree of subagents and what each of them did.
func assertSubagents(t *testing.T, db *DB, session *samplekit.Session) {
	t.Helper()
	want := make([]samplekit.Subagent, 0, len(session.Subagents))
	var got []samplekit.Subagent
	for _, subagent := range session.Subagents {
		s := *subagent
		s.File, s.Run = "", samplekit.Run{}
		want = append(want, s)
		assert.Equal(t, subagent.Run, runOf(t, db, session.ID, subagent.ID), session.Scenario)
	}
	query(t, db, func(scan func(...any) error) error {
		var s samplekit.Subagent
		err := scan(&s.ID, &s.Name, &s.Task, &s.StartedBy, &s.ParentID)
		got = append(got, s)
		return err
	}, `WITH started AS (
			SELECT f.*, coalesce(f.started_by, (SELECT p.source_id FROM steps p JOIN sources q ON q.id = p.source
				WHERE q.session = f.session AND q.id <> f.id AND p.started_subagent = f.subagent_id)) AS call FROM sources f)
		SELECT f.subagent_id, coalesce(f.subagent_name, ''), t.text, f.call, coalesce(parent.subagent_id, '')
		FROM started f JOIN sessions s ON s.id = f.session
		JOIN texts t ON t.source = f.id AND t.role = 'task'
		LEFT JOIN (steps JOIN sources parent ON parent.id = steps.source)
			ON steps.source_id = f.call AND parent.session = f.session
		WHERE s.public_id = ? AND f.subagent_id <> ''`, session.ID)
	assert.ElementsMatch(t, want, got, session.Scenario)
}

// assertKit compares the store with the answer sheet.
func assertKit(t *testing.T, db *DB, answers *samplekit.Answers) {
	t.Helper()
	for _, want := range answers.Sessions {
		got := samplekit.Session{ID: want.ID}
		query(t, db, func(scan func(...any) error) error {
			return scan(&got.Title, &got.Branch, &got.Folder, &got.Version, &got.ContinuedFrom, &got.ParentFileMissing)
		}, `SELECT coalesce(t.text, ''), coalesce(b.text, ''), r.path, s.agent_version, coalesce(c.public_id, ''), f.id IS NULL
			FROM sessions s JOIN repositories r ON r.id = s.repository LEFT JOIN sessions c ON c.id = s.continued_from
			LEFT JOIN sources f ON f.session = s.id AND f.subagent_id = ''
			LEFT JOIN texts t ON t.source = f.id AND t.role = 'title' LEFT JOIN texts b ON b.source = f.id AND b.role = 'branch'
			WHERE s.public_id = ?`, want.ID)
		branch := want.Branch
		if want.ParentFileMissing {
			branch = "" // It is a text of the main file.
		}
		assert.Equal(t, samplekit.Session{
			ID: want.ID, Title: want.Title, Branch: branch, Folder: want.Folder, Version: want.Version,
			ContinuedFrom: want.ContinuedFrom, ParentFileMissing: want.ParentFileMissing,
		}, got, want.Scenario)
		assert.Equal(t, want.Main, runOf(t, db, want.ID, ""), want.Scenario)
		assertSubagents(t, db, want)
		var tokens samplekit.Tokens
		require.NoError(t, db.file.ReadDB().QueryRow(`SELECT input_tokens, cache_write_tokens, cache_read_tokens, output_tokens
			FROM sessions WHERE public_id = ?`, want.ID).Scan(&tokens.Input, &tokens.CacheWrite, &tokens.CacheRead, &tokens.Output))
		assert.Equal(t, want.Tokens(), tokens, want.Scenario)
	}
	var stored int
	require.NoError(t, db.file.ReadDB().QueryRow("SELECT count(*) FROM sessions").Scan(&stored))
	assert.Equal(t, len(answers.Sessions), stored)

	var unknown []samplekit.Unknown
	query(t, db, func(scan func(...any) error) error {
		var u samplekit.Unknown
		err := scan(&u.Level, &u.Name, &u.Count)
		unknown = append(unknown, u)
		return err
	}, "SELECT level, name, sum(count) FROM unknowns GROUP BY level, name")
	assert.ElementsMatch(t, answers.Unknown, unknown)

	var skipped int
	require.NoError(t, db.file.ReadDB().QueryRow("SELECT sum(skipped_lines) FROM sources").Scan(&skipped))
	assert.Equal(t, answers.Skipped, skipped)

	extensions := map[[2]string]samplekit.Extension{}
	for _, count := range []struct {
		sql string
		add func(*samplekit.Extension, int, int)
	}{
		{"SELECT kind, name, count(*), 0 FROM listed_extensions GROUP BY 1, 2",
			func(e *samplekit.Extension, sessions, _ int) { e.ListedSessions = sessions }},
		{`SELECT 'skill', skill, count(DISTINCT source), count(*) FROM steps WHERE skill IS NOT NULL GROUP BY 2`,
			func(e *samplekit.Extension, sessions, uses int) { e.UsedSessions, e.Uses = sessions, uses }},
		{`SELECT 'skill', l.name, count(DISTINCT l.source), count(DISTINCT l.source) FROM listed_extensions l
			WHERE l.invoked_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM steps WHERE source = l.source AND skill = l.name) GROUP BY 2`,
			func(e *samplekit.Extension, sessions, uses int) { e.UsedSessions, e.Uses = sessions, uses }},
		{`SELECT 'mcp_server', substr(name, 6, instr(substr(name, 6), '__') - 1), count(DISTINCT source), count(*)
			FROM steps WHERE name LIKE 'mcp\_\_%' ESCAPE '\' GROUP BY 2`,
			func(e *samplekit.Extension, sessions, uses int) { e.UsedSessions, e.Uses = sessions, uses }},
	} {
		query(t, db, func(scan func(...any) error) error {
			var key [2]string
			var sessions, uses int
			err := scan(&key[0], &key[1], &sessions, &uses)
			e := extensions[key]
			e.Kind, e.Name = key[0], key[1]
			count.add(&e, sessions, uses)
			extensions[key] = e
			return err
		}, count.sql)
	}
	got := make([]samplekit.Extension, 0, len(extensions))
	for _, e := range extensions {
		got = append(got, e)
	}
	slices.SortFunc(got, func(a, b samplekit.Extension) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
	})
	assert.Equal(t, answers.Extensions, got)
}

// The sample kit gives what its answer sheet says, reading it twice changes nothing, and what
// an agent adds or writes again shows after the next read as if all was read once.
func TestImporter_TheSampleKit(t *testing.T) {
	t.Parallel()
	for name, kit := range sampleKits {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testSampleKit(t, kit.write, kit.advance)
		})
	}
}

type writeKit func(dir string, options samplekit.Options) (*samplekit.Answers, error)

var sampleKits = map[string]struct{ write, advance writeKit }{
	"Claude Code": {samplekit.Write, samplekit.Advance},
	"Codex":       {samplekit.WriteCodex, samplekit.AdvanceCodex},
}

func testSampleKit(t *testing.T, write, advance writeKit) {
	t.Helper()
	dir := t.TempDir()
	answers, err := write(dir, samplekit.Options{})
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(context.Background(), path)
	require.NoError(t, err)
	keepText(t, db)
	read(t, db, dir)
	assertKit(t, db, answers)
	for _, text := range answers.MustNotStore {
		assert.Empty(t, filesWith(t, path, text), text)
	}

	before := dump(t, db)
	read(t, db, dir)
	assert.Equal(t, before, dump(t, db), "the same files again")
	require.NoError(t, db.write(context.Background(), func(q *codingsqlite.Queries) error { return q.ReadAllAgain(context.Background()) }))
	read(t, db, dir)
	assert.Equal(t, before, dump(t, db), "every file from its start again")

	answers, err = advance(dir, samplekit.Options{})
	require.NoError(t, err)
	read(t, db, dir)
	assertKit(t, db, answers)
	once := openTestDB(t)
	keepText(t, once)
	read(t, once, dir)
	assert.Equal(t, dump(t, once), dump(t, db), "what changed was read later")
	assertActivity(t, db)
	require.NoError(t, db.Close())
	for _, text := range answers.MustNotStore {
		assert.Empty(t, filesWith(t, path, text), text)
	}
}

// An agent writes a line at a time, and Continua can look after each half line. The rows are
// those of a read of the whole file.
func TestImporter_GrowingFiles(t *testing.T) {
	t.Parallel()
	from, dir := t.TempDir(), t.TempDir()
	for _, kit := range sampleKits {
		_, err := kit.write(from, samplekit.Options{})
		require.NoError(t, err)
	}
	var paths []string
	require.NoError(t, filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			paths = append(paths, path)
		}
		return err
	}))
	require.NotEmpty(t, paths)
	db := openTestDB(t)
	keepText(t, db)
	const rounds = 12
	for i := 1; i <= rounds; i++ {
		for _, path := range paths {
			if filepath.Ext(path) == ".zst" && i < rounds {
				continue // An agent writes such a file at once, and renames it.
			}
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			name, err := filepath.Rel(from, path)
			require.NoError(t, err)
			to := filepath.Join(dir, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(to), 0o700))
			require.NoError(t, os.WriteFile(to, data[:len(data)*i/rounds], 0o600))
			// The times of the files are in the rows.
			require.NoError(t, os.Chtimes(to, start, start.Add(time.Duration(i)*time.Second)))
		}
		read(t, db, dir)
	}
	whole := openTestDB(t)
	keepText(t, whole)
	read(t, whole, dir)
	assert.Equal(t, dump(t, whole), dump(t, db))
}
