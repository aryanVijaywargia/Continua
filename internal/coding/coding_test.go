package coding

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	codingschema "github.com/continua-ai/continua/db/schema/coding"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/filelock"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// start is recent, because old text is not stored.
var start = time.Now().UTC().Truncate(time.Hour).AddDate(0, 0, -7)

// turn is a prompt and its answer, which calls one command. Two sessions with an equal turn
// have a copy of each other's.
type turn struct {
	name string
	// at is the minute of the prompt.
	at int
}

// tokensOfTurn differ from turn to turn, so a sum shows which turns are in it.
func tokensOfTurn(name string) agentlog.Tokens {
	n := int64(1) << (name[len(name)-1] - '0')
	return agentlog.Tokens{Input: n, CacheWrite: 10 * n, CacheRead: 100 * n, Output: 1000 * n}
}

// costOfFirstTurn is in billionths of a dollar. That of the turn n is 2^n times as much.
const costOfFirstTurn = 1*2000 + 10*2500 + 100*100 + 1000*10_000

// batchOf returns turns as a reader finds them, the first with this number.
func batchOf(first int, turns ...turn) *agentlog.Batch {
	batch := &agentlog.Batch{Folder: "/home/dev/shop", Version: "1.0.0", Versions: []string{"1.0.0"}}
	for i, turn := range turns {
		number, at := first+i, start.Add(time.Duration(turn.at)*time.Minute)
		seq := int64(2*number - 1)
		batch.Records += 4
		batch.KnownRecords += 4
		batch.Requests = append(batch.Requests, agentlog.Request{
			Number: number, RecordID: "prompt-" + turn.name, CopyKey: "prompt-" + turn.name, Answer: "answer-" + turn.name, Typed: true,
			Start: at, End: at.Add(3 * time.Second), FirstSeq: seq,
		})
		batch.Steps = append(batch.Steps,
			agentlog.Step{
				Seq: seq, Request: number, SourceID: "answer-" + turn.name, Kind: agentlog.Answer, Name: "claude-sonnet-5-6",
				Message: "answer-" + turn.name, Start: at.Add(time.Second), End: at.Add(time.Second), Tokens: tokensOfTurn(turn.name),
			},
			agentlog.Step{
				Seq: seq + 1, Request: number, SourceID: "call-" + turn.name, Kind: agentlog.Tool, Name: "Bash", Command: true,
				Message: "answer-" + turn.name, Start: at.Add(time.Second), End: at.Add(3 * time.Second), Mark: agentlog.OK,
			})
		batch.Commands = append(batch.Commands, agentlog.Command{
			Seq: seq + 1, Text: "go test ./" + turn.name,
			CheckTool: "go test", CheckVerdict: "passed",
		})
		batch.Texts = append(batch.Texts,
			agentlog.Text{Role: agentlog.Prompt, N: int64(number), At: at, Text: "do " + turn.name},
			agentlog.Text{Role: agentlog.Output, N: seq, At: at, Text: "done " + turn.name, Append: true})
	}
	return batch
}

func mainFile(id string) *agentlog.Source {
	return &agentlog.Source{Agent: agentlog.ClaudeCode, Key: "key-" + id, SessionID: id, MainKey: "key-" + id}
}

func codexFile(id string) *agentlog.Source {
	source := mainFile(id)
	source.Agent = agentlog.Codex
	return source
}

func subagentFile(session string) *agentlog.Source {
	return &agentlog.Source{
		Agent: agentlog.ClaudeCode, Key: "key-" + session + "-sub", SessionID: session, MainKey: "key-" + session,
		Subagent: &agentlog.Subagent{ID: "sub", Name: "Explore", Task: "look", StartedBy: "call-t1"},
	}
}

// emptyFile returns a new file with the whole schema. The migrations take most of a second with the
// race detector, so they run once and not in each test.
var emptyFile = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "coding")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "coding.db")
	db, err := Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func openTestDB(t *testing.T) *DB {
	t.Helper()
	empty, err := emptyFile()
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "coding.db")
	require.NoError(t, os.WriteFile(path, empty, 0o600))
	db, err := Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	return db
}

// store stores the whole file, in place of what was stored of it.
func store(t *testing.T, db *DB, source *agentlog.Source, batch *agentlog.Batch) {
	t.Helper()
	require.NoError(t, db.Import(context.Background(), source, func(u *Update) error {
		if err := u.Reset(); err != nil {
			return err
		}
		return u.Apply(batch, 0, &Position{Offset: 100, Size: 100, ModTime: start, ReaderVersion: 1})
	}))
}

// dump returns every row of the file in words that do not depend on the order of the
// imports, which picks the rowids.
func dump(t *testing.T, db *DB) []string {
	t.Helper()
	var lines []string
	for _, query := range []string{
		`SELECT 'session', s.public_id, s.repository, s.agent_version, s.first_unshared_at, s.last_message_at, s.shares_messages,
			s.started_at, s.last_activity_at, s.length_us, s.longest_command_us, s.input_tokens, s.cache_write_tokens,
			s.cache_read_tokens, s.output_tokens, s.cost_nanos, s.request_count, s.step_count, c.public_id, s.inherited_steps,
			s.failed_check_seq, s.failed_again, s.failed_again_seq
			FROM sessions s LEFT JOIN sessions c ON c.id = s.continued_from ORDER BY 2`,
		`SELECT 'source', s.public_id, f.subagent_id, f.subagent_name, f.started_by, f.read_offset, f.fingerprint, f.file_size,
			f.modified_at, f.reader_version, f.reader_state, f.repository, f.agent_version, f.records, f.known_records, f.skipped_lines
			FROM sources f JOIN sessions s ON s.id = f.session ORDER BY 2, 3`,
		`SELECT 'message', f.file_key, m.key, m.at, o.file_key FROM messages m JOIN sources f ON f.id = m.source
			LEFT JOIN sources o ON o.id = m.counted_in ORDER BY 2, 3`,
		`SELECT 'request', f.file_key, r.number, r.record_id, r.prompt_id, r.typed, m.key, r.started_at, r.ended_at, r.first_seq
			FROM requests r JOIN sources f ON f.id = r.source LEFT JOIN messages m ON m.id = r.message ORDER BY 2, 3`,
		`SELECT 'step', f.file_key, p.seq, p.request, p.source_id, p.kind, p.name, m.key, p.started_at, p.ended_at, p.mark,
			p.is_command, p.input_tokens, p.cache_write_tokens, p.cache_read_tokens, p.output_tokens, p.started_subagent, p.skill
			FROM steps p JOIN sources f ON f.id = p.source LEFT JOIN messages m ON m.id = p.message ORDER BY 2, 3`,
		`SELECT 'command', f.file_key, c.seq, c.command, c.program, c.subcommand, c.normalized, c.evidence, c.exit_code,
			c.error_class, c.check_tool, c.check_verdict, c.feeds_pipe, c.reads_only, c.check_version
			FROM commands c JOIN sources f ON f.id = c.source ORDER BY 2, 3`,
		`SELECT 'listed', f.file_key, l.kind, l.name FROM listed_extensions l JOIN sources f ON f.id = l.source ORDER BY 2, 3, 4`,
		`SELECT 'text', f.file_key, t.role, t.n, t.at, t.state, t.text, t.original_bytes, t.cut, t.masked
			FROM texts t JOIN sources f ON f.id = t.source ORDER BY 2, 3, 4`,
		`SELECT 'unknown', f.file_key, n.level, n.name, n.count, n.first_version FROM unknowns n
			JOIN sources f ON f.id = n.source ORDER BY 2, 3, 4`,
		`SELECT 'version', f.file_key, v.version FROM source_versions v JOIN sources f ON f.id = v.source ORDER BY 2, 3`,
		`SELECT 'repository', id, name, path FROM repositories ORDER BY 2`,
	} {
		rows, err := db.file.ReadDB().Query(query)
		require.NoError(t, err, query)
		columns, err := rows.Columns()
		require.NoError(t, err)
		for rows.Next() {
			values := make([]sql.NullString, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			require.NoError(t, rows.Scan(targets...))
			line := make([]string, len(values))
			for i, value := range values {
				if line[i] = value.String; !value.Valid {
					line[i] = "NULL"
				}
			}
			lines = append(lines, strings.Join(line, "|"))
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
	}
	return lines
}

// sessionLine says how a session counts: its turns by their output tokens, its requests and
// steps, and the session that it continues.
func sessionLine(t *testing.T, db *DB, id string) string {
	t.Helper()
	var output, turns, requests, steps, inherited, minutes int64
	var continued sql.NullString
	require.NoError(t, db.file.ReadDB().QueryRow(`
		SELECT s.output_tokens / 1000, s.cost_nanos / ?, s.request_count, s.step_count, s.inherited_steps, c.public_id, s.started_at / 60000000
		FROM sessions s LEFT JOIN sessions c ON c.id = s.continued_from WHERE s.public_id = ?`, costOfFirstTurn, id).
		Scan(&output, &turns, &requests, &steps, &inherited, &continued, &minutes))
	assert.Equal(t, output, turns, "the cost is that of the same turns")
	return fmt.Sprintf("turns %b, %d requests, %d steps, %d inherited from %q, starts at %d",
		output, requests, steps, inherited, continued.String, minutes-start.Unix()/60)
}

// Three sessions, each a copy of the one before and one more turn, count each message once,
// in the session that wrote it, in whatever order the files are read.
func TestOwner_AChainInEachOrder(t *testing.T) {
	t.Parallel()
	files := map[string][]turn{
		"b-first":  {{"t1", 0}},
		"c-second": {{"t1", 0}, {"t2", 60}},
		"a-third":  {{"t1", 0}, {"t2", 60}, {"t3", 120}},
	}
	var want []string
	for _, order := range [][]string{
		{"b-first", "c-second", "a-third"}, {"b-first", "a-third", "c-second"}, {"c-second", "b-first", "a-third"},
		{"c-second", "a-third", "b-first"}, {"a-third", "b-first", "c-second"}, {"a-third", "c-second", "b-first"},
	} {
		db := openTestDB(t)
		for _, id := range order {
			store(t, db, mainFile(id), batchOf(1, files[id]...))
		}
		assert.Equal(t, `turns 10, 1 requests, 2 steps, 0 inherited from "", starts at 0`, sessionLine(t, db, "b-first"), "%v", order)
		assert.Equal(t, `turns 100, 1 requests, 2 steps, 2 inherited from "b-first", starts at 60`, sessionLine(t, db, "c-second"), "%v", order)
		assert.Equal(t, `turns 1000, 1 requests, 2 steps, 4 inherited from "c-second", starts at 120`, sessionLine(t, db, "a-third"), "%v", order)
		got := dump(t, db)
		if want == nil {
			want = got
		}
		assert.Equal(t, want, got, "%v", order)

		// The same files again change nothing.
		for _, id := range order {
			store(t, db, mainFile(id), batchOf(1, files[id]...))
		}
		assert.Equal(t, want, dump(t, db), "%v again", order)
	}
}

// Each case also holds when the files are read in the other order and line by line.
func TestOwner(t *testing.T) {
	t.Parallel()
	type file struct {
		source *agentlog.Source
		turns  []turn
	}
	tests := []struct {
		name  string
		files []file
		want  map[string]string
	}{
		{
			name: "a fork: the session that went on first owns the start",
			files: []file{
				{mainFile("z-origin"), []turn{{"t1", 0}, {"t2", 10}}},
				{mainFile("a-fork"), []turn{{"t1", 0}, {"t3", 60}}},
			},
			want: map[string]string{
				"z-origin": `turns 110, 2 requests, 4 steps, 0 inherited from "", starts at 0`,
				"a-fork":   `turns 1000, 1 requests, 2 steps, 2 inherited from "z-origin", starts at 60`,
			},
		},
		{
			name: "two equal files: the smaller id owns them, and the other keeps its times",
			files: []file{
				{mainFile("b"), []turn{{"t1", 5}, {"t2", 10}}},
				{mainFile("a"), []turn{{"t1", 5}, {"t2", 10}}},
			},
			want: map[string]string{
				"a": `turns 110, 2 requests, 4 steps, 0 inherited from "", starts at 5`,
				"b": `turns 0, 0 requests, 0 steps, 4 inherited from "a", starts at 5`,
			},
		},
		{
			name: "a subagent that starts with a copy of its parent: the main file owns it",
			files: []file{
				{mainFile("a"), []turn{{"t1", 0}, {"t2", 30}}},
				{subagentFile("a"), []turn{{"t1", 0}, {"t3", 1}}},
			},
			want: map[string]string{"a": `turns 1110, 2 requests, 6 steps, 0 inherited from "", starts at 0`},
		},
		{
			name: "a copy of a session with its subagent",
			files: []file{
				{mainFile("b"), []turn{{"t1", 0}}},
				{subagentFile("b"), []turn{{"t2", 1}}},
				{mainFile("a"), []turn{{"t1", 0}, {"t3", 30}}},
				{subagentFile("a"), []turn{{"t2", 1}}},
			},
			want: map[string]string{
				"b": `turns 110, 1 requests, 4 steps, 0 inherited from "", starts at 0`,
				"a": `turns 1000, 1 requests, 2 steps, 2 inherited from "b", starts at 30`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			forward, backward, byTurn := openTestDB(t), openTestDB(t), openTestDB(t)
			for i := range tt.files {
				store(t, forward, tt.files[i].source, batchOf(1, tt.files[i].turns...))
				last := tt.files[len(tt.files)-1-i]
				store(t, backward, last.source, batchOf(1, last.turns...))
			}
			// All files grow at the same time.
			for i := range 2 {
				for _, file := range tt.files {
					if i < len(file.turns) {
						require.NoError(t, byTurn.Import(context.Background(), file.source, func(u *Update) error {
							to := &Position{Offset: int64(100 * (i + 1) / len(file.turns)), Size: 100, ModTime: start, ReaderVersion: 1}
							return u.Apply(batchOf(i+1, file.turns[i]), int64(100*i/len(file.turns)), to)
						}))
					}
				}
			}
			for id, want := range tt.want {
				assert.Equal(t, want, sessionLine(t, forward, id), id)
			}
			assert.Equal(t, dump(t, forward), dump(t, backward))
			assert.Equal(t, dump(t, forward), dump(t, byTurn))
		})
	}
}

// Many sessions that copy each other, read in parts and in a random order, have the owners
// that they have when each file is read whole.
func TestOwner_RandomCopies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for seed := range uint64(25) {
		random := rand.New(rand.NewPCG(seed, 0))
		files := make([][]turn, 0, 7)
		for i := range cap(files) {
			var turns []turn
			if i > 0 {
				copied := files[random.IntN(i)]
				turns = slices.Clone(copied[:random.IntN(len(copied)+1)])
			}
			for j := range random.IntN(3) {
				turns = append(turns, turn{fmt.Sprintf("s%d-t%d", i, j), 100*i + random.IntN(100)})
			}
			files = append(files, append(turns, turn{fmt.Sprintf("s%d-t9", i), 100*i + 100})[:max(1, len(turns))])
		}
		whole, parts := openTestDB(t), openTestDB(t)
		order := make([]int, 0, 32)
		for i, turns := range files {
			store(t, whole, mainFile(fmt.Sprint(i)), batchOf(1, turns...))
			order = append(order, slices.Repeat([]int{i}, len(turns))...)
		}
		random.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		read := make([]int, len(files))
		for _, i := range order {
			n, turns := read[i], files[i]
			read[i]++
			require.NoError(t, parts.Import(ctx, mainFile(fmt.Sprint(i)), func(u *Update) error {
				return u.Apply(batchOf(n+1, turns[n]), int64(100*n/len(turns)),
					&Position{Offset: int64(100 * (n + 1) / len(turns)), Size: 100, ModTime: start, ReaderVersion: 1})
			}))
		}
		require.Equal(t, dump(t, whole), dump(t, parts), "seed %d", seed)

		var counted, messages int64
		require.NoError(t, whole.file.ReadDB().QueryRow("SELECT sum(request_count) FROM sessions").Scan(&counted))
		require.NoError(t, whole.file.ReadDB().QueryRow("SELECT count(DISTINCT record_id) FROM requests").Scan(&messages))
		require.Equal(t, messages, counted, "each prompt counts once, seed %d", seed)
		assertActivity(t, parts)
	}
}

// A file that is written again without its copied start gives the messages back to nobody:
// each still counts once, and the sessions that shared them are as if it never had them.
func TestImport_AFileThatLosesItsCopies(t *testing.T) {
	t.Parallel()
	want, got := openTestDB(t), openTestDB(t)
	store(t, want, mainFile("a"), batchOf(1, turn{"t1", 0}))
	store(t, want, mainFile("b"), batchOf(1, turn{"t2", 60}))
	store(t, want, mainFile("c"), batchOf(1, turn{"t1", 0}, turn{"t3", 90}))

	store(t, got, mainFile("b"), batchOf(1, turn{"t1", 0}))
	store(t, got, mainFile("a"), batchOf(1, turn{"t1", 0}))
	store(t, got, mainFile("c"), batchOf(1, turn{"t1", 0}, turn{"t3", 90}))
	store(t, got, mainFile("b"), batchOf(1, turn{"t2", 60}))
	assert.Equal(t, dump(t, want), dump(t, got))
}

// One Update can remove messages twice. The sessions that shared any of them get new owners.
func TestImport_RemovesTwice(t *testing.T) {
	t.Parallel()
	want, got := openTestDB(t), openTestDB(t)
	next := batchOf(1, turn{"t3", 30})
	for _, db := range []*DB{want, got} {
		store(t, db, mainFile("b"), batchOf(1, turn{"t1", 0}, turn{"t2", 60}))
	}
	store(t, want, mainFile("a"), next)

	command := batchOf(1, turn{"t1", 0})
	command.Steps, command.Commands, command.Texts, command.Requests[0].Answer = nil, nil, command.Texts[:1], ""
	command.Records, command.KnownRecords = 0, 0
	store(t, got, mainFile("a"), batchOf(1, turn{"t1", 0}))
	next.Dropped = []int{1}
	require.NoError(t, got.Import(context.Background(), mainFile("a"), func(u *Update) error {
		if err := u.Reset(); err != nil {
			return err
		}
		if err := u.Apply(command, 0, &Position{Offset: 50}); err != nil {
			return err
		}
		return u.Apply(next, 50, &Position{Offset: 100, Size: 100, ModTime: start, ReaderVersion: 1})
	}))
	assert.Equal(t, dump(t, want), dump(t, got))
}

// The folder and the version of a session without a main file are those of its first
// subagent, in whatever order the files are read.
func TestImport_DescribesASessionWithoutAMainFile(t *testing.T) {
	t.Parallel()
	first, second := subagentFile("a"), subagentFile("a")
	second.Key, second.Subagent.ID = "key-a-sub2", "sub2"
	other := batchOf(1, turn{"t2", 1})
	other.Folder, other.Version = "/home/dev/other", "2.0.0"
	forward, backward := openTestDB(t), openTestDB(t)
	store(t, forward, first, batchOf(1, turn{"t1", 0}))
	store(t, forward, second, other)
	store(t, backward, second, other)
	store(t, backward, first, batchOf(1, turn{"t1", 0}))
	assert.Equal(t, dump(t, forward), dump(t, backward))
	var version string
	require.NoError(t, forward.file.ReadDB().QueryRow("SELECT agent_version FROM sessions").Scan(&version))
	assert.Equal(t, "1.0.0", version)
}

// Two sessions that went on at the same moment: the one that ended first owns the start,
// also when the other one is read later line by line.
func TestOwner_TheSameFirstMessage(t *testing.T) {
	t.Parallel()
	// a ends first when both are read whole, and last after its third turn.
	a, b := []turn{{"t1", 0}, {"t2", 10}, {"t4", 90}}, []turn{{"t1", 0}, {"t3", 10}, {"t5", 60}}
	whole, parts := openTestDB(t), openTestDB(t)
	store(t, whole, mainFile("a"), batchOf(1, a...))
	store(t, whole, mainFile("b"), batchOf(1, b...))
	for i := range 3 {
		for id, turns := range map[string][]turn{"a": a, "b": b} {
			require.NoError(t, parts.Import(context.Background(), mainFile(id), func(u *Update) error {
				to := &Position{Offset: int64(100 * (i + 1) / 3), Size: 100, ModTime: start, ReaderVersion: 1}
				return u.Apply(batchOf(i+1, turns[i]), int64(100*i/3), to)
			}))
		}
	}
	assert.Contains(t, sessionLine(t, whole, "b"), "3 requests")
	assert.Equal(t, dump(t, whole), dump(t, parts))
}

// The session that another one continues does not depend on how the file is cut into parts,
// also when all messages have one time.
func TestOwner_ContinuedFromAtOneTime(t *testing.T) {
	t.Parallel()
	files := map[string][]turn{
		"x": {{"t1", 0}, {"t3", 0}},
		"y": {{"t1", 0}, {"t2", 0}, {"t4", 0}},
		"c": {{"t1", 0}, {"t2", 0}, {"t5", 0}},
	}
	whole, parts := openTestDB(t), openTestDB(t)
	for _, id := range []string{"x", "y", "c"} {
		turns := files[id]
		store(t, whole, mainFile(id), batchOf(1, turns...))
		for i := range turns {
			require.NoError(t, parts.Import(context.Background(), mainFile(id), func(u *Update) error {
				to := &Position{Offset: int64(100 * (i + 1) / len(turns)), Size: 100, ModTime: start, ReaderVersion: 1}
				return u.Apply(batchOf(i+1, turns[i]), int64(100*i/len(turns)), to)
			}))
		}
	}
	assert.Equal(t, dump(t, whole), dump(t, parts))
}

// A file that is empty now leaves nothing behind, and is read from its start later.
func TestReset_LeavesNothing(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	store(t, db, mainFile("a"), batchOf(1, turn{"t1", 0}))
	require.NoError(t, db.Import(context.Background(), mainFile("a"), func(u *Update) error { return u.Reset() }))
	position, err := db.Position(context.Background(), mainFile("a").Key)
	require.NoError(t, err)
	assert.Zero(t, position.Offset)
	for _, line := range dump(t, db) {
		assert.NotContains(t, line, "shop")
	}
}

// Two servers can read one file. The second one to store a part finds that the position
// moved, and stores nothing.
func TestApply_FailsAtAnotherPosition(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	store(t, db, mainFile("a"), batchOf(1, turn{"t1", 0}))
	before := dump(t, db)
	err := db.Import(context.Background(), mainFile("a"), func(u *Update) error {
		return u.Apply(batchOf(1, turn{"t1", 0}), 0, &Position{Offset: 100})
	})
	require.ErrorIs(t, err, ErrMoved)
	assert.Equal(t, before, dump(t, db))
}

func TestApply_DropsARequest(t *testing.T) {
	t.Parallel()
	want, got := openTestDB(t), openTestDB(t)
	next := batchOf(1, turn{"t2", 1})
	store(t, want, mainFile("a"), next)

	command := batchOf(1, turn{"t1", 0})
	command.Steps, command.Commands, command.Texts = nil, nil, command.Texts[:1]
	command.Requests[0].Answer, command.Records, command.KnownRecords = "", 0, 0
	ctx := context.Background()
	require.NoError(t, got.Import(ctx, mainFile("a"), func(u *Update) error {
		return u.Apply(command, 0, &Position{Offset: 50})
	}))
	assert.Contains(t, sessionLine(t, got, "a"), "1 requests, 0 steps")
	next.Dropped = []int{1}
	require.NoError(t, got.Import(ctx, mainFile("a"), func(u *Update) error {
		return u.Apply(next, 50, &Position{Offset: 100, Size: 100, ModTime: start, ReaderVersion: 1})
	}))
	assert.Equal(t, dump(t, want), dump(t, got))
}

// The same name in two folders is two sessions, and what they share counts once.
func TestImport_TheSameNameInTwoFolders(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	store(t, db, mainFile("a"), batchOf(1, turn{"t1", 0}))
	moved := mainFile("a")
	moved.Key, moved.MainKey = "0123456789", "0123456789"
	store(t, db, moved, batchOf(1, turn{"t1", 0}, turn{"t2", 1}))
	assert.Contains(t, sessionLine(t, db, "a"), "turns 10,")
	assert.Contains(t, sessionLine(t, db, "a-01234567"), "turns 100,")
}

// The names of the files pick the owner of equal files, not the order in which they are read.
func TestOwner_EqualFilesInTwoFolders(t *testing.T) {
	t.Parallel()
	for _, keys := range [][]string{{"key-1", "key-2"}, {"key-2", "key-1"}} {
		db := openTestDB(t)
		for _, key := range keys {
			source := mainFile("a")
			source.Key, source.MainKey = key, key
			store(t, db, source, batchOf(1, turn{"t1", 0}))
		}
		var owner string
		require.NoError(t, db.file.ReadDB().QueryRow("SELECT main_key FROM sessions WHERE request_count = 1").Scan(&owner))
		assert.Equal(t, "key-1", owner, "%v", keys)
	}
}

// filesWith returns which of the files of the database hold text.
func filesWith(t *testing.T, path, text string) []string {
	t.Helper()
	var found []string
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		data, err := os.ReadFile(name)
		if !os.IsNotExist(err) {
			require.NoError(t, err)
		}
		if strings.Contains(string(data), text) {
			found = append(found, filepath.Base(name))
		}
	}
	return found
}

func ptr[T any](v T) *T { return &v }

// privateBatch has a canary in each kind of private text.
func privateBatch() *agentlog.Batch {
	batch := batchOf(1, turn{"t1", 0})
	batch.Commands = []agentlog.Command{{
		Seq: 2, Text: "canary run canary", Evidence: "a canary",
	}}
	batch.Folder = "/home/dev/canary-folder"
	for _, role := range []agentlog.Role{
		agentlog.Title, agentlog.Branch, agentlog.Prompt, agentlog.StepTitle, agentlog.Input, agentlog.Output,
	} {
		batch.Texts = append(batch.Texts, agentlog.Text{Role: role, N: 1, At: start, Text: "a canary " + strings.Repeat("in the text ", 500)})
	}
	return batch
}

func TestService_HidingTheTextRemovesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "coding.db")
	s := NewService(path)
	require.NoError(t, s.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	source := subagentFile("a")
	source.Subagent.Task = "a canary task"
	store(t, s.db, mainFile("a"), privateBatch())
	store(t, s.db, source, privateBatch())
	require.NotEmpty(t, filesWith(t, path, "canary"))
	before := sessionLine(t, s.db, "a")

	require.NoError(t, s.ChangeSettings(ctx, SettingsChange{HideText: ptr(true)}))
	assert.Empty(t, filesWith(t, path, "canary"))
	assert.Equal(t, before, sessionLine(t, s.db, "a"), "the numbers stay")

	// What comes later is not stored, and a restart changes nothing.
	store(t, s.db, mainFile("b"), privateBatch())
	assert.Empty(t, filesWith(t, path, "canary"))
	require.NoError(t, s.Close())
	assert.Empty(t, filesWith(t, path, "canary"))
	s = NewService(path)
	s.Start(ctx)
	require.NoError(t, s.Err())
	settings, err := s.db.Settings(ctx)
	require.NoError(t, err)
	assert.Equal(t, Settings{HideText: true, KeepTextDays: 90}, settings)
	assert.Empty(t, filesWith(t, path, "canary"))

	// Showing the text again makes the reader start again at each file.
	require.NoError(t, s.ChangeSettings(ctx, SettingsChange{HideText: ptr(false)}))
	position, err := s.db.Position(ctx, mainFile("a").Key)
	require.NoError(t, err)
	assert.Zero(t, position.ReaderVersion)
	// A part that a reader found before the changes does not count as read.
	require.ErrorIs(t, s.db.Import(ctx, mainFile("a"), func(u *Update) error {
		return u.Apply(batchOf(2, turn{"t2", 1}), 100, &Position{Offset: 200, ReaderVersion: 1})
	}), ErrMoved)
	require.NoError(t, s.Close())
}

// A request that ends while the text is removed does not stop the removal.
func TestFinishRemoval_GoesOnWithoutTheRequest(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(context.Background(), path)
	require.NoError(t, err)
	store(t, db, mainFile("a"), privateBatch())
	require.NoError(t, db.write(context.Background(), func(q *codingsqlite.Queries) error {
		return changeSettings(context.Background(), q, SettingsChange{HideText: ptr(true)})
	}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, db.finishRemoval(ctx))
	assert.Empty(t, filesWith(t, path, "canary"))
	require.NoError(t, db.Close())
}

// Two processes can remove text from one file. The note that the bytes are gone comes before
// another process can write, or it would also count for text that this one removes after the
// rebuild.
func TestFinishRemoval_KeepsOtherWritersOut(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(context.Background(), path)
	require.NoError(t, err)
	gate := path + ".write.lock"
	require.FileExists(t, gate)
	ran := false
	require.NoError(t, db.file.Rebuild(context.Background(), func(*sql.Tx) error {
		ran = true
		_, err := filelock.TryLock(gate)
		assert.ErrorIs(t, err, filelock.ErrLocked)
		return nil
	}))
	assert.True(t, ran)
	require.NoError(t, db.Close())
}

// A crash after the text left the tables and before the file was rebuilt leaves the bytes
// in the file. The next start removes them.
func TestOpen_FinishesTheRemovalOfText(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(ctx, path)
	require.NoError(t, err)
	store(t, db, mainFile("a"), privateBatch())
	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		return changeSettings(ctx, db.writeQ.WithTx(tx), SettingsChange{HideText: ptr(true)})
	}))
	require.NoError(t, db.Close())
	require.NotEmpty(t, filesWith(t, path, "canary"))

	db, err = Open(ctx, path)
	require.NoError(t, err)
	assert.Empty(t, filesWith(t, path, "canary"))
	require.NoError(t, db.Close())
}

func TestStore_MasksSecrets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(ctx, path)
	require.NoError(t, err)
	// Built here, so that no scanner takes this file for a leak.
	key := "sk" + "_live_" + strings.Repeat("a1b2", 6)
	batch := batchOf(1, turn{"t1", 0})
	batch.Folder = "/home/dev/" + key
	batch.Commands = []agentlog.Command{{Seq: 2, Text: "K=" + key + " " + key + " " + key, Evidence: key}}
	for _, role := range []agentlog.Role{
		agentlog.Title, agentlog.Branch, agentlog.Prompt, agentlog.StepTitle, agentlog.Input, agentlog.Output,
	} {
		batch.Texts = append(batch.Texts, agentlog.Text{Role: role, N: 1, At: start, Text: "KEY=" + key + " mail ann@example.com"})
	}
	store(t, db, mainFile("a"), batch)
	assert.Empty(t, filesWith(t, path, key))
	assert.NotEmpty(t, filesWith(t, path, "ann@example.com"), "personal data stays: it never leaves this machine")
	require.NoError(t, db.Close())
	db, err = Open(ctx, path)
	require.NoError(t, err)
	assert.Empty(t, filesWith(t, path, key))
	require.NoError(t, db.Close())
	assert.Empty(t, filesWith(t, path, key))
}

// The words of a command keep no part of a secret either.
func TestStore_MasksSecretsInTheWordsOfACommand(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	batch := batchOf(1, turn{"t1", 0})
	// Built here, so that no scanner takes this file for a leak.
	secrets := []string{
		"glpat" + "-" + strings.Repeat("Ab3x", 5), "AKIA" + strings.Repeat("Q7ZX", 4), "ghp" + "_" + strings.Repeat("a1B2c3", 6),
	}
	batch.Commands = []agentlog.Command{{Seq: 2, Text: "./deploy " + strings.Join(secrets, " ") + " 'token=" + secrets[0] + "' 42"}}
	store(t, db, mainFile("a"), batch)
	var words string
	require.NoError(t, db.file.ReadDB().QueryRow("SELECT command || ' ' || program || ' ' || coalesce(subcommand, '') || ' ' || normalized FROM commands").Scan(&words))
	assert.Contains(t, words, "deploy")
	for _, secret := range secrets {
		for i := 5; i+4 <= len(secret); i += 4 {
			assert.NotContains(t, words, secret[i:i+4])
		}
	}
}

func TestService_TheFileLivesAsLongAsTheConsent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "home", "coding.db")
	s := NewService(path)
	s.Start(ctx)
	require.NoError(t, s.Err())
	assert.NoFileExists(t, path)
	require.ErrorIs(t, s.ChangeSettings(ctx, SettingsChange{HideText: ptr(true)}), ErrNoConsent)
	assert.NoFileExists(t, path)

	// A page that is closed meanwhile does not leave a file without a consent.
	closed, cancel := context.WithCancel(ctx)
	cancel()
	require.NoError(t, s.Consent(closed, []agentlog.Agent{"codex", agentlog.ClaudeCode}, SettingsChange{HideText: ptr(true), KeepTextDays: ptr(30)}))
	settings, err := s.db.Settings(ctx)
	require.NoError(t, err)
	assert.Equal(t, Settings{HideText: true, KeepTextDays: 30}, settings)
	// A second consent replaces the first one and keeps the settings.
	require.NoError(t, s.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	agents, err := s.db.Consents(ctx)
	require.NoError(t, err)
	assert.Equal(t, []agentlog.Agent{agentlog.ClaudeCode}, agents)
	settings, err = s.db.Settings(ctx)
	require.NoError(t, err)
	assert.Equal(t, Settings{HideText: true, KeepTextDays: 30}, settings)

	// Another program that has the file open keeps it, and the section goes on.
	other, err := Open(ctx, path)
	require.NoError(t, err)
	require.Error(t, s.DeleteAll(ctx))
	require.NoError(t, s.ChangeSettings(ctx, SettingsChange{KeepTextDays: ptr(90)}))
	require.NoError(t, other.Close())

	// A skill test that runs keeps all, too.
	test := filepath.Join(filepath.Dir(path), "skill-tests", "notes")
	require.NoError(t, os.MkdirAll(test, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(test, "test.json"), []byte("{}"), 0o600))
	if runtime.GOOS != "windows" { // It has no lock there, and no test runs there.
		release, err := skilltest.Hold(filepath.Join(test, "lock"))
		require.NoError(t, err)
		require.ErrorIs(t, s.DeleteAll(ctx), skilltest.ErrBusy)
		require.NoError(t, s.ChangeSettings(ctx, SettingsChange{KeepTextDays: ptr(30)}))
		require.NoError(t, release())
	}

	require.NoError(t, s.DeleteAll(ctx))
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		assert.NoFileExists(t, name)
	}
	require.NoError(t, s.DeleteAll(ctx), "nothing is left to delete")
	require.NoError(t, s.Close())
}

func TestService_AFileThatCannotOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "coding.db")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("not a database ", 512)), 0o600))
	s := NewService(path)
	s.Start(ctx)
	require.Error(t, s.Err())
	require.Error(t, s.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	require.NoError(t, s.DeleteAll(ctx))
	require.NoError(t, s.Err())
	require.NoError(t, s.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	require.NoError(t, s.Close())
}

// A file of the first schema keeps its rows, and its ids do not come back either.
func TestOpen_AFileOfTheFirstSchema(t *testing.T) {
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "coding.db")
	first, err := fs.ReadFile(codingschema.Migrations, "0001_init.sql")
	require.NoError(t, err)
	file, err := sqlite.OpenFile(ctx, path, sqlite.Component{
		Name: SchemaComponent, Migrations: fstest.MapFS{"0001_init.sql": {Data: first}},
		Prepare: func(context.Context, *sql.DB) (io.Closer, error) { return io.NopCloser(nil), nil },
	})
	require.NoError(t, err)
	require.NoError(t, file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE settings SET hide_text = 1")
		return err
	}))
	require.NoError(t, file.Close())
	db, err := Open(ctx, path)
	require.NoError(t, err)
	settings, err := db.Settings(ctx)
	require.NoError(t, err)
	assert.True(t, settings.HideText)
	store(t, db, mainFile("one"), batchOf(1, turn{"t1", 1}))
	require.NoError(t, db.DeleteSession(ctx, "one"))
	var last int64
	require.NoError(t, db.file.ReadDB().QueryRow("SELECT last_source FROM settings").Scan(&last))
	assert.Greater(t, last, time.Now().Add(-time.Minute).Unix())
	require.NoError(t, db.Close())
}
