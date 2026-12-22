package coding

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/codex"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

// codexHistory writes the made-up sessions of Codex and returns their folder.
func codexHistory(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	_, err := samplekit.WriteCodex(dir, samplekit.Options{})
	require.NoError(t, err)
	return filepath.Join(dir, "codex")
}

// eachFile calls do for each file of a folder.
func eachFile(t *testing.T, folder string, do func(path string)) {
	t.Helper()
	var paths []string
	require.NoError(t, filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			paths = append(paths, path)
		}
		return err
	}))
	require.NotEmpty(t, paths)
	for _, path := range paths {
		do(path)
	}
}

// replaceFile writes the content of a file to another path, and removes the first one.
func replaceFile(t *testing.T, from, to string, content []byte) {
	t.Helper()
	info, err := os.Stat(from)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(to, content, 0o600))
	require.NoError(t, os.Chtimes(to, info.ModTime(), info.ModTime()))
	require.NoError(t, os.Remove(from))
}

// Codex compresses the file of an old thread, and unpacks it when the user goes on with it. The
// rows are those of the file as it is.
func TestImporter_CodexCompressesItsFiles(t *testing.T) {
	t.Parallel()
	folder := codexHistory(t)
	plain := openTestDB(t)
	keepText(t, plain)
	importOnce(t, newImporter(plain, []agentlog.History{codex.NewHistory(folder)}))
	before := dump(t, plain)
	im := newImporter(plain, []agentlog.History{codex.NewHistory(folder)})

	encoder, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	contents := map[string][]byte{}
	eachFile(t, folder, func(path string) {
		if filepath.Ext(path) == ".jsonl" {
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			contents[path] = content
			replaceFile(t, path, path+".zst", encoder.EncodeAll(content, nil))
		}
	})
	require.NotEmpty(t, contents)
	importOnce(t, im)
	require.Zero(t, im.state().FilesFailed)
	fresh := openTestDB(t)
	keepText(t, fresh)
	importOnce(t, newImporter(fresh, []agentlog.History{codex.NewHistory(folder)}))
	assert.Equal(t, dump(t, fresh), dump(t, plain), "compressed")

	for path, content := range contents {
		replaceFile(t, path+".zst", path, content)
	}
	importOnce(t, im)
	assert.Equal(t, before, dump(t, plain), "unpacked again")
}

// A session that names the one before it goes on from it, whichever was read first, and also
// when nothing of the earlier one is copied. After the deletion of that one it names nothing.
func TestImporter_AThreadNamesTheOneBeforeIt(t *testing.T) {
	t.Parallel()
	thread := func(id, about string, minute int) string {
		at := start.Add(time.Duration(minute) * time.Minute).Format(time.RFC3339)
		return fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":%q,"cwd":"/home/dev/shop","cli_version":"0.179.0"%s}}
{"timestamp":%q,"type":"event_msg","payload":{"type":"user_message","message":"do %s"}}
`, at, id, about, at, id)
	}
	write := func(folder, id, text string) {
		path := filepath.Join(folder, "sessions", "2026", "03", "14", "rollout-2026-03-14T09-00-00-"+id+".jsonl")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	}
	earlier := thread("a", "", 0)
	later := thread("b", `,"forked_from_id":"a","history_base":{"thread_id":"a"}`, 5)
	for name, order := range map[string][]string{"in order": {"a", "b"}, "the later one first": {"b", "a"}, "at once": {"a b"}} {
		folder := t.TempDir()
		db := openTestDB(t)
		im := newImporter(db, []agentlog.History{codex.NewHistory(folder)})
		for _, ids := range order {
			if ids != "b" {
				write(folder, "a", earlier)
			}
			if ids != "a" {
				write(folder, "b", later)
			}
			importOnce(t, im)
		}
		link := func() *Link {
			detail, err := db.Session(context.Background(), "b")
			require.NoError(t, err)
			return detail.Session.ContinuedFrom
		}
		from := link()
		require.NotNil(t, from, name)
		assert.Equal(t, []any{"a", int64(0)}, []any{from.SessionID, from.InheritedSteps}, name)
		require.NoError(t, db.DeleteSession(context.Background(), "a"))
		assert.Nil(t, link(), name)
	}
}

// stepFacts returns what is stored of each step besides its texts.
func stepFacts(t *testing.T, db *DB) (lines []string) {
	t.Helper()
	query(t, db, func(scan func(...any) error) error {
		var line string
		err := scan(&line)
		lines = append(lines, line)
		return err
	}, `SELECT concat_ws(' ', f.file_key, p.seq, p.request, p.kind, p.name, p.mark, p.ended_at, p.output_tokens, p.skill,
			k.check_tool, k.check_verdict, k.feeds_pipe, k.error_class, k.exit_code)
		FROM steps p JOIN sources f ON f.id = p.source LEFT JOIN commands k ON k.source = p.source AND k.seq = p.seq
		ORDER BY f.file_key, p.seq`)
	return lines
}

// Without the text the numbers, the marks and the results of the checks are the same, also when
// Continua reads each file in parts.
func TestImporter_CodexWithHiddenText(t *testing.T) {
	t.Parallel()
	folder := codexHistory(t)
	db := openTestDB(t)
	keepText(t, db)
	importOnce(t, newImporter(db, []agentlog.History{codex.NewHistory(folder)}))

	path, parts := filepath.Join(t.TempDir(), "coding.db"), t.TempDir()
	hidden, err := Open(context.Background(), path)
	require.NoError(t, err)
	require.NoError(t, hidden.setConsents(context.Background(), nil, SettingsChange{HideText: ptr(true)}, 1))
	const rounds = 5
	for i := 1; i <= rounds; i++ {
		eachFile(t, folder, func(from string) {
			name, err := filepath.Rel(folder, from)
			require.NoError(t, err)
			content, err := os.ReadFile(from)
			require.NoError(t, err)
			if filepath.Ext(from) != ".zst" {
				content = content[:len(content)*i/rounds]
			}
			to := filepath.Join(parts, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(to), 0o700))
			require.NoError(t, os.WriteFile(to, content, 0o600))
		})
		importOnce(t, newImporter(hidden, []agentlog.History{codex.NewHistory(parts)}))
	}
	want := stepFacts(t, db)
	require.NotEmpty(t, want)
	assert.Equal(t, want, stepFacts(t, hidden))
	require.NoError(t, hidden.Close())
	for _, text := range []string{"Make the parser faster", "TestNestedTable", "rm -rf build"} {
		assert.Empty(t, filesWith(t, path, text), text)
	}
}

// codexLines makes the records of a thread, a minute apart.
func codexLines(payloads ...string) []string {
	lines := make([]string, 0, len(payloads))
	for i, payload := range payloads {
		kind := "response_item"
		if strings.Contains(payload, `"type":"user_message"`) || strings.Contains(payload, `"type":"item_completed"`) {
			kind = "event_msg"
		}
		if i == 0 {
			kind = "session_meta"
		}
		lines = append(lines, fmt.Sprintf(`{"timestamp":%q,"type":%q,"payload":%s}`+"\n", start.Add(time.Duration(i)*time.Minute).Format(time.RFC3339), kind, payload))
	}
	return lines
}

// Continua looks every two seconds, so it reads the output of a long command in parts, and it
// can start again between them. The rows are those of one read, also without the text.
func TestImporter_PartsOfARunningCommand(t *testing.T) {
	t.Parallel()
	call := func(id, tool, args string) string {
		return fmt.Sprintf(`{"type":"function_call","call_id":%q,"name":%q,"arguments":%q}`, id, tool, args)
	}
	program := func(id, source string) string {
		return fmt.Sprintf(`{"type":"custom_tool_call","call_id":%q,"name":"exec","input":%q}`, id, source)
	}
	output := func(id, text string) string {
		return fmt.Sprintf(`{"type":"function_call_output","call_id":%q,"output":%q}`, id, text)
	}
	const (
		meta  = `{"id":"a","cwd":"/home/dev/shop","cli_version":"0.146.0"}`
		event = `{"type":"user_message","message":"go"}`
		item  = `{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"go"}]}}`
		runs  = "Process running with session ID 4\nOutput:\n"
		wait  = `{"session_id":4,"chars":""}`
		done  = "Script completed\nWall time 0.1 seconds\nOutput:\n"
	)
	result := func(fields string) string { return done + `{"wall_time_seconds":1,` + fields + `}` }
	const prints, printsOutput = `text(await tools.exec_command({cmd:"go test ./..."}))`, `text((await tools.write_stdin({session_id:4})).output)`
	tests := map[string][]string{
		"one prompt in two forms": {meta, event, item, call("c1", "exec_command", `{"cmd":"ls"}`), output("c1", "Process exited with code 0\nOutput:\na")},
		"a long first part": {
			meta, event, call("c1", "exec_command", `{"cmd":"go test ./..."}`), output("c1", runs+strings.Repeat("=== RUN   TestCart\n", 2000)),
			call("c2", "write_stdin", wait), output("c2", runs+strings.Repeat("é", 5000)), call("c3", "write_stdin", wait),
			output("c3", "Process exited with code 0\nOutput:\nPASS\nok  \tshop\t0.1s\n"),
		},
		"a failure in the first part": {
			meta, event, call("c1", "exec_command", `{"cmd":"pytest | tee log"}`), output("c1", runs+"=== 1 failed, 2 passed in 0.1s ===\n"),
			call("c2", "write_stdin", wait), output("c2", "Process exited with code 0\nOutput:\n"),
		},
		"a secret in the first part": {
			meta, event, call("c1", "exec_command", `{"cmd":"go test ./..."}`),
			output("c1", runs+"key sk-ant-api03-"+strings.Repeat("abcdefghij", 9)+"abc-AA\nok  \tshop/a\t0.1s\n"),
			call("c2", "write_stdin", wait), output("c2", "Process exited with code 0\nOutput:\nok  \tshop\t0.1s\n"),
		},
		"programs that wait": {
			meta, event, program("c1", prints), output("c1", result(`"session_id":4,"output":"--- FAIL: TestCart (0.00s)\n"`)),
			program("c2", printsOutput), output("c2", done+"more"),
			call("c3", "write_stdin", wait), output("c3", "Process exited with code 1\nOutput:\nFAIL\n"),
		},
		"a program that ends before its command": {
			meta, event, program("c1", `text((await tools.exec_command({cmd:"go test ./..."})).output)`), output("c1", done+"--- FAIL: TestCart (0.00s)\n"),
			call("c2", "write_stdin", wait), output("c2", "x"),
			`{"type":"item_completed","started_at_ms":` + fmt.Sprint(start.Add(150*time.Second).UnixMilli()) + `,"item":{"type":"CommandExecution","id":"e1","command":["bash","-lc","go test ./..."],"exit_code":1,"aggregated_output":"--- FAIL: TestCart (0.00s)\nFAIL\n"}}`,
		},
	}
	for name, payloads := range tests {
		for _, hide := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, hidden %t", name, hide), func(t *testing.T) {
				t.Parallel()
				lines := codexLines(payloads...)
				path := filepath.Join("sessions", "2026", "03", "14", "rollout-a.jsonl")
				read := func(restart bool, stops ...int) *DB {
					folder, db := t.TempDir(), openTestDB(t)
					require.NoError(t, db.setConsents(context.Background(), nil, SettingsChange{HideText: ptr(hide), KeepTextDays: ptr(0)}, 1))
					im := newImporter(db, []agentlog.History{codex.NewHistory(folder)})
					require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(folder, path)), 0o700))
					for _, stop := range stops {
						require.NoError(t, os.WriteFile(filepath.Join(folder, path), []byte(strings.Join(lines[:stop], "")), 0o600))
						require.NoError(t, os.Chtimes(filepath.Join(folder, path), start, start.Add(time.Duration(stop)*time.Hour)))
						importOnce(t, im)
						require.Zero(t, im.state().FilesFailed)
						if restart {
							im = newImporter(db, []agentlog.History{codex.NewHistory(folder)})
						}
					}
					return db
				}
				whole := read(false, len(lines))
				all := make([]int, len(lines))
				for i := range all {
					all[i] = i + 1
				}
				for _, restart := range []bool{false, true} {
					assert.Equal(t, dump(t, whole), dump(t, read(restart, all...)), "each line, restart %t", restart)
				}
			})
		}
	}
}

// A file that cannot be read is a failed file, and does not hide that another one is gone.
func TestImporter_ADamagedFileOfCodex(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	path := func(name string) string { return filepath.Join(folder, "sessions", "2026", "03", "14", name) }
	require.NoError(t, os.MkdirAll(filepath.Dir(path("x")), 0o700))
	for _, id := range []string{"a", "b"} {
		lines := codexLines(`{"id":"`+id+`","cwd":"/home/dev/shop","cli_version":"0.179.0"}`, `{"type":"user_message","message":"go"}`)
		require.NoError(t, os.WriteFile(path("rollout-"+id+".jsonl"), []byte(strings.Join(lines, "")), 0o600))
	}
	damaged := path("rollout-2026-03-14T09-00-00-019a0000-0000-7000-8000-000000000000.jsonl.zst")
	require.NoError(t, os.WriteFile(damaged, []byte("no archive"), 0o600))
	db := openTestDB(t)
	im := newImporter(db, []agentlog.History{codex.NewHistory(folder)})
	importOnce(t, im)
	state := im.state()
	assert.Equal(t, []int{3, 1}, []int{state.FilesTotal, state.FilesFailed})
	assert.Equal(t, 2, countRequests(t, db))
	require.NoError(t, os.Remove(path("rollout-b.jsonl")))
	importOnce(t, im)
	var missing int
	require.NoError(t, db.file.ReadDB().QueryRow("SELECT count(*) FROM sources WHERE missing = 1").Scan(&missing))
	assert.Equal(t, 1, missing)
}

// writeThread writes the file of a thread, with the time of now.
func writeThread(t *testing.T, folder, id string, lines ...string) {
	t.Helper()
	path := filepath.Join(folder, "sessions", "2026", "03", "14", "rollout-"+id+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600))
}

// The file of a subagent names only the thread that started it, and that one can be a subagent
// too. It goes to the right session as soon as the other files are there, and it stays there
// when they are gone.
func TestImporter_ASubagentBeforeTheOthers(t *testing.T) {
	t.Parallel()
	thread := func(id, parent string) func(string) {
		about := ""
		if parent != "" {
			about = fmt.Sprintf(`,"parent_thread_id":%q`, parent)
		}
		return func(folder string) {
			writeThread(t, folder, id, codexLines(`{"id":"`+id+`","cwd":"/home/dev/shop"`+about+`}`, `{"type":"user_message","message":"do `+id+`"}`,
				`{"type":"function_call","call_id":"c1","name":"exec_command","arguments":"{\"cmd\":\"ls\"}"}`)...)
		}
	}
	threads := map[string]func(string){"a": thread("a", ""), "b": thread("b", "a"), "c": thread("c", "b"), "d": thread("d", "c")}
	sessions := func(db *DB) (got []string) {
		query(t, db, func(scan func(...any) error) error {
			var session string
			err := scan(&session)
			got = append(got, session)
			return err
		}, `SELECT s.public_id || ' ' || group_concat(f.subagent_id, ',') || ' ' || s.step_count FROM sessions s
			JOIN (SELECT * FROM sources ORDER BY subagent_id) f ON f.session = s.id GROUP BY s.id ORDER BY 1`)
		return got
	}
	for _, restart := range []bool{false, true} {
		folder, db := t.TempDir(), openTestDB(t)
		im := newImporter(db, []agentlog.History{codex.NewHistory(folder)})
		look := func() []string {
			importOnce(t, im)
			if restart {
				im = newImporter(db, []agentlog.History{codex.NewHistory(folder)})
			}
			importOnce(t, im)
			require.Zero(t, im.state().FilesFailed)
			return sessions(db)
		}
		threads["d"](folder)
		require.Equal(t, []string{"c d 2"}, look(), "all that the file says")
		threads["c"](folder)
		look()
		threads["b"](folder)
		look()
		threads["a"](folder)
		require.Equal(t, []string{"a ,b,c,d 8"}, look(), "restart %t", restart)

		fresh := openTestDB(t)
		importOnce(t, newImporter(fresh, []agentlog.History{codex.NewHistory(folder)}))
		assert.Equal(t, stepFacts(t, fresh), stepFacts(t, db))
		require.NoError(t, os.Remove(filepath.Join(folder, "sessions", "2026", "03", "14", "rollout-b.jsonl")))
		threads["c"](folder) // With another time.
		assert.Equal(t, []string{"a ,b,c,d 8"}, look(), "restart %t", restart)
	}
}

// A subagent that the user deleted stays deleted, also when the history says only later which
// session it belongs to.
func TestImporter_ADeletedSubagentStaysDeleted(t *testing.T) {
	t.Parallel()
	folder, db, ctx := t.TempDir(), openTestDB(t), context.Background()
	im := newImporter(db, []agentlog.History{codex.NewHistory(folder)})
	write := func(id, about string) {
		writeThread(t, folder, id, codexLines(`{"id":"`+id+`","cwd":"/home/dev/shop"`+about+`}`, `{"type":"user_message","message":"do `+id+`"}`)...)
	}
	write("c", `,"parent_thread_id":"b"`)
	importOnce(t, im)
	page, err := db.Sessions(ctx, &SessionQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, page.Sessions, 1)
	require.NoError(t, db.DeleteSession(ctx, page.Sessions[0].ID))

	write("d", `,"parent_thread_id":"c"`)
	importOnce(t, newImporter(db, []agentlog.History{codex.NewHistory(folder)}))
	write("b", `,"parent_thread_id":"a"`)
	write("a", "")
	importOnce(t, newImporter(db, []agentlog.History{codex.NewHistory(folder)}))
	detail, err := db.Session(ctx, "a")
	require.NoError(t, err)
	require.Len(t, detail.Subagents, 1)
	assert.Equal(t, "b", detail.Subagents[0].ID, "c was deleted, and d is its subagent, but b was not there")
	write("e", `,"parent_thread_id":"c"`)
	importOnce(t, newImporter(db, []agentlog.History{codex.NewHistory(folder)}))
	detail, err = db.Session(ctx, "a")
	require.NoError(t, err)
	assert.Len(t, detail.Subagents, 1, "c can start more subagents after its deletion")
	require.NoError(t, db.DeleteSession(ctx, "a"), "with the file that is in the list already")
}

// The file of a subagent can come before that of its parent, which the user deleted or which a
// deleted one started. Then what is stored of it goes too, also from the free pages.
func TestImporter_AStoredChildOfADeletedSubagent(t *testing.T) {
	t.Parallel()
	folder, path, ctx := t.TempDir(), filepath.Join(t.TempDir(), "coding.db"), context.Background()
	db, err := Open(ctx, path)
	require.NoError(t, err)
	write := func(id, about string) {
		writeThread(t, folder, id, codexLines(`{"id":"`+id+`","cwd":"/home/dev/shop"`+about+`}`, `{"type":"user_message","message":"canary-`+id+`"}`,
			`{"type":"function_call","call_id":"call-`+id+`","name":"look","arguments":"{}"}`)...)
	}
	look := func() []Session {
		importOnce(t, newImporter(db, []agentlog.History{codex.NewHistory(folder)}))
		page, err := db.Sessions(ctx, &SessionQuery{Limit: 10})
		require.NoError(t, err)
		return page.Sessions
	}
	write("a", "")
	write("c", `,"parent_thread_id":"b"`)
	sessions := look()
	require.Len(t, sessions, 2)
	i := slices.IndexFunc(sessions, func(s Session) bool { return s.ID != "a" })
	require.NoError(t, db.DeleteSession(ctx, sessions[i].ID))
	write("e", `,"parent_thread_id":"d"`)
	write("f", `,"parent_thread_id":"d"`)
	require.Len(t, look(), 2, "nothing says yet that e and f are below c")
	require.NotEmpty(t, filesWith(t, path, "canary-e"))
	write("d", `,"parent_thread_id":"c"`)
	write("b", `,"parent_thread_id":"a"`)

	sessions = look()
	require.Len(t, sessions, 1)
	assert.Equal(t, int64(1), sessions[0].Subagents, "only b")
	assert.Equal(t, int64(4), sessions[0].Steps, "of a and b")
	for _, id := range []string{"c", "d", "e", "f"} {
		assert.Empty(t, filesWith(t, path, "canary-"+id), id)
	}
	assert.NotEmpty(t, filesWith(t, path, "canary-b"))
	require.NoError(t, db.Close())
}

// The user deletes a subagent whose parent is not there. The parent, which they did not delete,
// comes with another subagent, goes and comes back. That other one stays.
func TestImporter_AParentThatGoesAgain(t *testing.T) {
	t.Parallel()
	folder, db, ctx := t.TempDir(), openTestDB(t), context.Background()
	write := func(id, about string) {
		writeThread(t, folder, id, codexLines(`{"id":"`+id+`","cwd":"/home/dev/shop"`+about+`}`, `{"type":"user_message","message":"`+id+`"}`,
			`{"type":"function_call","call_id":"call-`+id+`","name":"look","arguments":"{}"}`)...)
	}
	look := func() []Session {
		importOnce(t, newImporter(db, []agentlog.History{codex.NewHistory(folder)}))
		page, err := db.Sessions(ctx, &SessionQuery{Limit: 10})
		require.NoError(t, err)
		return page.Sessions
	}
	write("a", "")
	write("c", `,"parent_thread_id":"b"`)
	sessions := look()
	require.Len(t, sessions, 2)
	i := slices.IndexFunc(sessions, func(s Session) bool { return s.ID != "a" })
	require.NoError(t, db.DeleteSession(ctx, sessions[i].ID))
	write("x", `,"parent_thread_id":"b"`)
	parent := func() { write("b", `,"parent_thread_id":"a"`) }
	parent()
	sessions = look()
	require.Len(t, sessions, 1)
	require.Equal(t, int64(2), sessions[0].Subagents, "b and x")

	files, err := filepath.Glob(filepath.Join(folder, "*", "*", "*", "*", "*-b.jsonl"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.NoError(t, os.Remove(files[0]))
	assert.Equal(t, int64(2), look()[0].Subagents, "nobody deleted x")
	parent()
	write("y", `,"parent_thread_id":"x"`)
	assert.Equal(t, int64(3), look()[0].Subagents, "x is no deleted parent")
}

// The first look can find a file with only its first line, and it also removes old text. The
// line of an old file is old too.
func TestImporter_TheRepositoryOfANewFile(t *testing.T) {
	t.Parallel()
	lines := codexLines(`{"id":"a","cwd":"/home/dev/shop","cli_version":"0.179.0"}`)
	for name, tt := range map[string]struct {
		age  time.Duration
		want []string
	}{"new": {0, []string{"/home/dev/shop"}}, "old": {1000 * 24 * time.Hour, nil}} {
		folder, db := t.TempDir(), openTestDB(t)
		writeThread(t, folder, "a", lines...)
		im := newImporter(db, []agentlog.History{codex.NewHistory(folder)})
		importOnce(t, im)
		if tt.age > 0 {
			require.NoError(t, db.file.WithSQLTx(context.Background(), func(tx *sql.Tx) error {
				_, err := tx.Exec("UPDATE sources SET modified_at = ?", time.Now().Add(-tt.age).UnixMicro())
				return err
			}))
			require.NoError(t, db.ExpireText(context.Background()))
		}
		var paths []string
		query(t, db, func(scan func(...any) error) error {
			var path string
			err := scan(&path)
			paths = append(paths, path)
			return err
		}, "SELECT path FROM repositories WHERE path IS NOT NULL")
		assert.Equal(t, tt.want, paths, name)
	}
}

// A first line that is damaged can be repaired later, without a new start of the server.
func TestImporter_ARepairedFirstLine(t *testing.T) {
	t.Parallel()
	folder, db := t.TempDir(), openTestDB(t)
	lines := codexLines(`{"id":"a","cwd":"/home/dev/shop"}`, `{"type":"user_message","message":"go"}`)
	writeThread(t, folder, "a", "{damaged\n", lines[1])
	im := newImporter(db, []agentlog.History{codex.NewHistory(folder)})
	importOnce(t, im)
	require.Zero(t, countRequests(t, db))
	writeThread(t, folder, "a", lines...)
	importOnce(t, im)
	assert.Equal(t, 1, countRequests(t, db))
}

// The health page shows the names of what the reader does not know, and a new version can put
// any text there. The name of a skill can be a secret.
func TestImporter_NamesArePlain(t *testing.T) {
	t.Parallel()
	folder, db := t.TempDir(), openTestDB(t)
	keepText(t, db)
	key := "sk-ant-api03-" + strings.Repeat("abcdefghij", 9) + "abc-AA"
	unknown := func(kind string) string { return fmt.Sprintf(`{"type":%q}`, kind) }
	writeThread(t, folder, "a", codexLines(`{"id":"a","cwd":"/home/dev/shop"}`, `{"type":"user_message","message":"go"}`,
		unknown("new_part/v2"), unknown("Jane Roe said"), unknown(strings.Repeat("x", 65)), unknown(key),
		fmt.Sprintf(`{"type":"function_call","call_id":"c1","name":"exec_command","arguments":%q}`, `{"cmd":"cat /s/skills/`+key+`/SKILL.md /s/skills/pdf/SKILL.md"}`))...)
	importOnce(t, newImporter(db, []agentlog.History{codex.NewHistory(folder)}))
	names := map[string]int{}
	query(t, db, func(scan func(...any) error) error {
		var name string
		var count int
		err := scan(&name, &count)
		names[name] = count
		return err
	}, "SELECT name, count FROM unknowns")
	assert.Equal(t, map[string]int{"new_part/v2": 1, "(not a name)": 3}, names)
	rows := strings.Join(dump(t, db), "\n")
	assert.NotContains(t, rows, key)
	assert.Contains(t, rows, "pdf")
}
