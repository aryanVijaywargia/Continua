package coding

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
