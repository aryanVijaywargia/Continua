package coding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

// historyFile writes lines as the session "a" of a history folder.
func historyFile(t *testing.T, folder string, lines ...string) string {
	t.Helper()
	path := filepath.Join(folder, "-home-dev-shop", "a.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600))
	return path
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString(text)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func promptLine(id string, minute int) string {
	return fmt.Sprintf(`{"type":"user","uuid":%q,"timestamp":%q,"cwd":"/home/dev/shop","version":"2.1.0","message":{"role":"user","content":"do %s"}}`,
		id, start.Add(time.Duration(minute)*time.Minute).Format(time.RFC3339), id)
}

func countRequests(t *testing.T, db *DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.file.ReadDB().QueryRow("SELECT count(*) FROM requests").Scan(&n))
	return n
}

// The service reads only after the consent, follows what the agent adds, and stops with the
// file.
func TestService_FollowsTheHistory(t *testing.T) {
	t.Parallel()
	ctx, folder := context.Background(), t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), "")
	s := NewService(filepath.Join(t.TempDir(), "coding.db"), claudecode.NewHistory(folder))
	s.round = 10 * time.Millisecond
	s.Start(ctx)
	_, reads := s.Progress()
	assert.False(t, reads, "nothing is read without the consent")
	require.ErrorIs(t, s.View(func(*DB) error { return nil }), ErrNoConsent)

	require.NoError(t, s.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	finished := func() bool {
		progress, _ := s.Progress()
		return !progress.FinishedAt.IsZero()
	}
	require.Eventually(t, finished, 10*time.Second, time.Millisecond)
	assert.Equal(t, 1, countRequests(t, s.db))
	appendTo(t, path, promptLine("p2", 1)+"\n")
	require.Eventually(t, func() bool { return countRequests(t, s.db) == 2 }, 10*time.Second, time.Millisecond)
	// A new session shows in the same way.
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(path), "b.jsonl"), []byte(promptLine("p3", 2)+"\n"), 0o600))
	require.Eventually(t, func() bool { return countRequests(t, s.db) == 3 }, 10*time.Second, time.Millisecond)

	// The importer goes on after a change of the settings, and after a restart.
	require.NoError(t, s.ChangeSettings(ctx, SettingsChange{HideText: ptr(true)}))
	require.NoError(t, s.Close())
	s.Start(ctx)
	appendTo(t, path, promptLine("p4", 3)+"\n")
	require.Eventually(t, func() bool { return countRequests(t, s.db) == 4 }, 10*time.Second, time.Millisecond)
	require.NoError(t, s.DeleteAll(ctx))
	_, reads = s.Progress()
	assert.False(t, reads)
	assert.NoFileExists(t, s.path)
}

// A file that is gone keeps its session, and one that cannot be read does not stop the rest.
func TestImporter_FilesThatAreGoneOrBroken(t *testing.T) {
	t.Parallel()
	ctx, folder := context.Background(), t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), "")
	broken := filepath.Join(filepath.Dir(path), "b.jsonl")
	require.NoError(t, os.WriteFile(broken, []byte(promptLine("p2", 0)+"\n"), 0o600))
	db := openTestDB(t)
	history := &brokenHistory{claudecode.NewHistory(folder), broken}
	im := newImporter(db, []agentlog.History{history})
	once := func() {
		t.Helper()
		more, err := im.once(ctx, true, time.Now().Add(time.Hour))
		require.NoError(t, err)
		require.False(t, more)
	}
	missing := func() (n int) {
		require.NoError(t, db.file.ReadDB().QueryRow("SELECT sum(missing) FROM sources").Scan(&n))
		return n
	}
	once()
	assert.Equal(t, 1, countRequests(t, db))
	assert.Equal(t, 1, im.state().FilesFailed)

	history.broken = ""
	once()
	assert.Equal(t, 2, countRequests(t, db))
	assert.Zero(t, im.state().FilesFailed)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	once()
	assert.Equal(t, 1, missing())
	assert.Equal(t, 2, countRequests(t, db))
	require.NoError(t, os.WriteFile(path, data, 0o600))
	once()
	assert.Zero(t, missing())
}

// The agent can say what a subagent is after the first look at the subagent's file.
func TestImporter_AboutASubagentLater(t *testing.T) {
	t.Parallel()
	ctx, folder := context.Background(), t.TempDir()
	dir := filepath.Join(strings.TrimSuffix(historyFile(t, folder, promptLine("p1", 0), ""), ".jsonl"), "subagents", "workflow")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "agent-x1.jsonl"), []byte(promptLine("p2", 1)+"\n"), 0o600))
	db := openTestDB(t)
	im := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
	about := func(full bool) string {
		t.Helper()
		_, err := im.once(ctx, full, time.Now().Add(time.Hour))
		require.NoError(t, err)
		var about string
		require.NoError(t, db.file.ReadDB().QueryRow(`SELECT f.subagent_id || ',' || coalesce(f.subagent_name || ',' || f.started_by || ',' || t.text, '')
			FROM sources f LEFT JOIN texts t ON t.source = f.id AND t.role = 'task' WHERE f.subagent_id <> ''`).Scan(&about))
		return about
	}
	assert.Equal(t, "x1,", about(false))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "agent-x1.meta.json"),
		[]byte(`{"agentType":"Explore","description":"look","toolUseId":"t1"}`), 0o600))
	assert.Equal(t, "x1,Explore,t1,look", about(false))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "agent-x1.meta.json"),
		[]byte(`{"agentType":"Explore","description":"look at the prices","toolUseId":"t1"}`), 0o600))
	assert.Equal(t, "x1,Explore,t1,look at the prices", about(true))

	// While the server was off.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "agent-x1.meta.json"),
		[]byte(`{"agentType":"Explore","description":"look at the ships","toolUseId":"t1"}`), 0o600))
	im = newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
	assert.Equal(t, "x1,Explore,t1,look at the ships", about(false))
	assert.Equal(t, 2, countRequests(t, db))
}

// brokenHistory has another path for one file.
type brokenHistory struct {
	agentlog.History
	broken string
}

func (h *brokenHistory) Files(all bool) ([]agentlog.File, error) {
	files, err := h.History.Files(all)
	for i := range files {
		if files[i].Path == h.broken {
			files[i].Path += ".gone"
		}
	}
	return files, err
}

// The importer stops at its deadline, and the next round goes on. A long file has its first
// rows before it is read to the end.
func TestImporter_LargeHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	want, err := samplekit.WriteLarge(dir, samplekit.LargeSizes{SessionBytes: 3 * batchBytes, RequestSteps: 300, FolderFiles: 40})
	require.NoError(t, err)
	db := openTestDB(t)
	im := newImporter(db, []agentlog.History{claudecode.NewHistory(filepath.Join(dir, "claude", "projects"))})
	rounds := 0
	for more := true; more; rounds++ {
		more, err = im.once(context.Background(), rounds == 0, time.Now().Add(20*time.Millisecond))
		require.NoError(t, err)
	}
	assert.Greater(t, rounds, 1)
	assert.Equal(t, want.Sessions, im.state().FilesDone)
	for id, steps := range map[string]int{want.BigSession: want.BigSessionSteps, want.LongRequest: want.LongRequestSteps} {
		var got int
		require.NoError(t, db.file.ReadDB().QueryRow("SELECT step_count FROM sessions WHERE public_id = ?", id).Scan(&got))
		assert.Equal(t, steps, got)
	}
}

// hookedHistory calls hook before each batch of a reader, and can fail to list some files.
type hookedHistory struct {
	agentlog.History
	hook    func() error
	listErr error
}

type hookedReader struct {
	agentlog.Reader
	hook func() error
}

func (h *hookedHistory) Files(all bool) ([]agentlog.File, error) {
	files, err := h.History.Files(all)
	return files, errors.Join(err, h.listErr)
}

func (h *hookedHistory) NewReader(source *agentlog.Source, state string, stored agentlog.Stored) (agentlog.Reader, error) {
	reader, err := h.History.NewReader(source, state, stored)
	return &hookedReader{reader, func() error { return h.hook() }}, err
}

func (r *hookedReader) Batch() (*agentlog.Batch, string, error) {
	if err := r.hook(); err != nil {
		return nil, "", err
	}
	return r.Reader.Batch()
}

// longPrompt is so long that two of them do not fit into one batch.
func longPrompt(id string, minute int) string {
	return strings.Replace(promptLine(id, minute), "do ", "do "+strings.Repeat("more ", batchBytes/8), 1)
}

func importOnce(t *testing.T, im *importer) {
	t.Helper()
	more, err := im.once(context.Background(), true, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.False(t, more)
}

// A stop between two parts of a file, and a start of the server, lose nothing.
func TestImporter_GoesOnInAFile(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	historyFile(t, folder, longPrompt("p1", 0), longPrompt("p2", 1), longPrompt("p3", 2), "")
	db := openTestDB(t)
	batches := 0
	ctx, stop := context.WithCancel(context.Background())
	history := &hookedHistory{History: claudecode.NewHistory(folder), hook: func() error {
		if batches++; batches == 2 {
			stop()
			return ctx.Err()
		}
		return nil
	}}
	_, err := newImporter(db, []agentlog.History{history}).once(ctx, true, time.Now().Add(time.Hour))
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, countRequests(t, db), 3)
	importOnce(t, newImporter(db, []agentlog.History{history}))
	assert.Equal(t, 3, countRequests(t, db))
}

// A file that the agent writes again while it is read ends as a new import has it.
func TestImporter_AFileWrittenAgainMeanwhile(t *testing.T) {
	t.Parallel()
	before := []string{longPrompt("p1", 0), longPrompt("p2", 1), longPrompt("p3", 2), longPrompt("p4", 3), ""}
	tests := map[string]func(lines []string){
		"an old line": func(lines []string) { lines[0] = longPrompt("q1", 0) },
		"the middle": func(lines []string) {
			lines[0] = strings.Replace(lines[0], "more more", "less less", 1)
			lines[1] = longPrompt("q2", 1)
		},
		"a new line": func(lines []string) { lines[2] = longPrompt("q3", 2) },
		"shorter":    func(lines []string) { lines[1], lines[2], lines[3] = "", "", "" },
	}
	for name, change := range tests {
		for at := 1; at <= 3; at++ {
			t.Run(fmt.Sprintf("%s, batch %d", name, at), func(t *testing.T) {
				t.Parallel()
				folder := t.TempDir()
				path := historyFile(t, folder, before...)
				after := slices.Clone(before)
				change(after)
				batches := 0
				history := &hookedHistory{History: claudecode.NewHistory(folder), hook: func() error {
					if batches++; batches == at {
						return os.WriteFile(path, []byte(strings.Join(after, "\n")), 0o600)
					}
					return nil
				}}
				db := openTestDB(t)
				im := newImporter(db, []agentlog.History{history})
				for range 3 {
					importOnce(t, im)
					assert.Zero(t, im.state().FilesFailed)
				}
				fresh := openTestDB(t)
				importOnce(t, newImporter(fresh, []agentlog.History{claudecode.NewHistory(folder)}))
				assert.Equal(t, dump(t, fresh), dump(t, db))
			})
		}
	}
}

func bashCall(command string) string {
	return fmt.Sprintf(`{"type":"assistant","uuid":"c1","timestamp":%q,"version":"2.1.0","message":{"id":"m1","model":"model","usage":{},"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":%q}}]}}`,
		start.Add(time.Minute).Format(time.RFC3339), command)
}

func bashResult(output string, minute int) string {
	return fmt.Sprintf(`{"type":"user","uuid":"r1","timestamp":%q,"version":"2.1.0","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":%q}]}}`,
		start.Add(time.Duration(minute)*time.Minute).Format(time.RFC3339), output)
}

// The check of a command does not depend on what is stored of its text, when the result comes
// in a later round.
func TestImporter_ChecksACommandWithHiddenText(t *testing.T) {
	t.Parallel()
	for name, command := range map[string]string{
		"short": "go test ./...",
		"long":  "echo " + strings.Repeat("x ", 20_000) + "\ngo test ./... # " + strings.Repeat("y ", 20_000),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			folder := t.TempDir()
			path := historyFile(t, folder, promptLine("p1", 0), bashCall(command), "")
			db := openTestDB(t)
			require.NoError(t, db.setConsents(context.Background(), nil, SettingsChange{HideText: ptr(true)}, 1))
			im := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
			importOnce(t, im)
			appendTo(t, path, bashResult("--- FAIL: TestPrices (0.00s)\nFAIL\tshop\t0.1s\nFAIL", 2)+"\n")
			importOnce(t, im)
			var tool, verdict string
			var text *string
			require.NoError(t, db.file.ReadDB().QueryRow("SELECT coalesce(check_tool, ''), coalesce(check_verdict, ''), command FROM commands").Scan(&tool, &verdict, &text))
			assert.Equal(t, "go test failed", tool+" "+verdict)
			assert.Nil(t, text)
			assert.Empty(t, im.running)
		})
	}
}

// After a new start of the server nothing has the hidden text of a command that runs. The file
// still has it.
func TestImporter_ChecksAHiddenCommandAfterARestart(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), bashCall("go test ./... | tail"), "")
	db := openTestDB(t)
	require.NoError(t, db.setConsents(context.Background(), nil, SettingsChange{HideText: ptr(true)}, 1))
	importOnce(t, newImporter(db, []agentlog.History{claudecode.NewHistory(folder)}))
	appendTo(t, path, bashResult("FAIL\tshop\t0.1s\nFAIL", 2)+"\n")
	im := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
	importOnce(t, im)
	assert.Zero(t, im.state().FilesFailed)
	var verdict string
	require.NoError(t, db.file.ReadDB().QueryRow("SELECT coalesce(check_verdict, '') FROM commands").Scan(&verdict))
	assert.Equal(t, "failed", verdict)
	assert.Equal(t, 1, countRequests(t, db))
}

// A file that makes the reader panic is a file that cannot be read, and no more.
func TestImporter_AReaderThatPanics(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), "")
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(path), "b.jsonl"), []byte(promptLine("p2", 0)+"\n"), 0o600))
	db := openTestDB(t)
	panics := 1
	history := &hookedHistory{History: claudecode.NewHistory(folder), hook: func() error {
		if panics--; panics == 0 {
			panic("the text of a prompt")
		}
		return nil
	}}
	im := newImporter(db, []agentlog.History{history})
	importOnce(t, im)
	assert.Equal(t, 1, countRequests(t, db))
	assert.Equal(t, 1, im.state().FilesFailed)
	importOnce(t, im)
	assert.Equal(t, 2, countRequests(t, db))
	assert.Zero(t, im.state().FilesFailed)

	panics = 1
	files, err := history.Files(true)
	require.NoError(t, err)
	appendTo(t, files[0].Path, promptLine("p3", 1)+"\n")
	err = im.importSafely(context.Background(), history, &files[0])
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "prompt")
}

// A change of the settings while a command runs does not lose its check.
func TestService_ChecksACommandAfterAChange(t *testing.T) {
	t.Parallel()
	ctx, folder := context.Background(), t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), bashCall("go test ./..."), "")
	s := NewService(filepath.Join(t.TempDir(), "coding.db"), claudecode.NewHistory(folder))
	s.round = 10 * time.Millisecond
	require.NoError(t, s.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	count := func(where string) (n int) {
		require.NoError(t, s.db.file.ReadDB().QueryRow("SELECT count(*) FROM commands WHERE "+where).Scan(&n))
		return n
	}
	require.Eventually(t, func() bool { return count("1") == 1 }, 10*time.Second, time.Millisecond)
	require.NoError(t, s.ChangeSettings(ctx, SettingsChange{HideText: ptr(true)}))
	require.Equal(t, 1, count("command IS NULL"))
	appendTo(t, path, bashResult("FAIL\tshop\t0.1s\nFAIL", 2)+"\n")
	require.Eventually(t, func() bool { return count("check_verdict = 'failed'") == 1 }, 10*time.Second, time.Millisecond)
	require.NoError(t, s.Close())
}

// A session at work rests after an import, because each one counts all of it again. Another session
// and a new file do not wait for it, and in the end nothing is missing.
func TestImporter_ASessionRests(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), "")
	db := openTestDB(t)
	im := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
	im.rests = map[string]time.Time{}
	once := func() {
		t.Helper()
		_, err := im.once(context.Background(), true, time.Now().Add(time.Hour))
		require.NoError(t, err)
	}
	once()
	require.Len(t, im.rests, 1)
	for key := range im.rests {
		im.rests[key] = time.Now().Add(time.Hour)
	}
	appendTo(t, path, promptLine("p2", 1)+"\n")
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(path), "b.jsonl"), []byte(promptLine("p3", 2)+"\n"), 0o600))
	once()
	assert.Equal(t, 2, countRequests(t, db), "the other session")
	for key := range im.rests {
		im.rests[key] = time.Now()
	}
	once()
	assert.Equal(t, 3, countRequests(t, db))
}

// The main file of a session at work is always the first one. A file of a subagent that a round had no
// time for comes in the next round all the same.
func TestImporter_NoFileWaitsForever(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), "")
	subagent := filepath.Join(filepath.Dir(path), "a", "subagents", "agent-1.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(subagent), 0o700))
	require.NoError(t, os.WriteFile(subagent, []byte(promptLine("s1", 0)+"\n"), 0o600))
	db := openTestDB(t)
	im := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
	importOnce(t, im)
	read := func() (n int) {
		require.NoError(t, db.file.ReadDB().QueryRow("SELECT max(read_offset) FROM sources WHERE subagent_id <> ''").Scan(&n))
		return n
	}
	before := read()
	appendTo(t, path, promptLine("p2", 1)+"\n")
	appendTo(t, subagent, promptLine("s2", 1)+"\n")
	im.rests = map[string]time.Time{}
	more, err := im.once(context.Background(), true, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.True(t, more)
	require.Equal(t, before, read(), "the round had no time for it")
	for key := range im.rests {
		im.rests[key] = time.Now().Add(time.Hour)
	}
	appendTo(t, path, promptLine("p3", 2)+"\n")
	more, err = im.once(context.Background(), true, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.False(t, more)
	assert.Greater(t, read(), before)
}

func TestImporter_HowLongASessionRests(t *testing.T) {
	t.Parallel()
	im := newImporter(nil, nil)
	main := &agentlog.File{Source: agentlog.Source{Key: "a", MainKey: "a"}}
	im.restAfter(main, time.Second)
	assert.Empty(t, im.rests, "a look that nobody repeats needs no rest")

	im.rests = map[string]time.Time{}
	rest := func() time.Duration { return time.Until(im.rests["a"]).Round(time.Second) }
	im.restAfter(main, 100*time.Millisecond)
	assert.Equal(t, 5*time.Second, rest())
	im.restAfter(&agentlog.File{Source: agentlog.Source{Key: "a/1", MainKey: "a"}}, 200*time.Millisecond)
	assert.Equal(t, 15*time.Second, rest(), "the files of one session add up")
	im.restAfter(main, time.Hour)
	assert.Equal(t, longestRest, rest())
}

// The texts of a command wait for its result only while the file can still get one. The first import
// reads the files of years, and all these texts together would take much memory.
func TestImporter_KeepsNoTextsOfOldFiles(t *testing.T) {
	t.Parallel()
	for age, want := range map[time.Duration]int{time.Hour: 1, 48 * time.Hour: 0} {
		folder := t.TempDir()
		path := historyFile(t, folder, promptLine("p1", 0), bashCall("go test ./..."), "")
		require.NoError(t, os.Chtimes(path, time.Now(), time.Now().Add(-age)))
		im := newImporter(openTestDB(t), []agentlog.History{claudecode.NewHistory(folder)})
		_, err := im.once(context.Background(), true, time.Now().Add(time.Hour))
		require.NoError(t, err)
		assert.Len(t, im.running, want, age)
	}
}

// A look that takes longer than its round still reads a file. A title without a time gets
// that of its file.
func TestImporter_SlowLook(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	historyFile(t, folder, `{"type":"custom-title","customTitle":"mine"}`, "")
	db := openTestDB(t)
	more, err := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)}).once(context.Background(), true, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.False(t, more)
	var same bool
	require.NoError(t, db.file.ReadDB().QueryRow("SELECT t.at = s.modified_at FROM texts t JOIN sources s ON s.id = t.source WHERE t.text = 'mine'").Scan(&same))
	assert.True(t, same)
}

// A request lasts until the result of its last step, also when the next one started before.
func TestImporter_AResultAfterTheNextPrompt(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), bashCall("make"), promptLine("p2", 2), "")
	db := openTestDB(t)
	im := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
	importOnce(t, im)
	appendTo(t, path, bashResult("ok", 5)+"\n")
	importOnce(t, im)
	fresh := openTestDB(t)
	importOnce(t, newImporter(fresh, []agentlog.History{claudecode.NewHistory(folder)}))
	for _, db := range []*DB{db, fresh} {
		var end int64
		require.NoError(t, db.file.ReadDB().QueryRow("SELECT ended_at FROM requests WHERE number = 1").Scan(&end))
		assert.Equal(t, start.Add(5*time.Minute).UnixMicro(), end)
	}
}

// What cannot be listed does not stop the rest, and says nothing about files that are gone.
func TestImporter_APartOfTheHistoryCannotBeListed(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), "")
	history := &hookedHistory{History: claudecode.NewHistory(folder), hook: func() error { return nil }}
	db := openTestDB(t)
	im := newImporter(db, []agentlog.History{history})
	importOnce(t, im)
	history.listErr = errors.New("no")
	require.NoError(t, os.Rename(path, filepath.Join(filepath.Dir(path), "b.jsonl")))
	_, err := im.once(context.Background(), true, time.Now().Add(time.Hour))
	require.ErrorIs(t, err, history.listErr)
	assert.Equal(t, 2, countRequests(t, db))
	var missing int
	require.NoError(t, db.file.ReadDB().QueryRow("SELECT sum(missing) FROM sources").Scan(&missing))
	assert.Zero(t, missing)
}

// The user reads this count as "files that need a look": one that is gone needs none.
func TestImporter_ForgetsAFailedFileThatIsGone(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), "")
	im := newImporter(openTestDB(t), []agentlog.History{&brokenHistory{claudecode.NewHistory(folder), path}})
	importOnce(t, im)
	require.Equal(t, 1, im.state().FilesFailed)
	require.NoError(t, os.Remove(path))
	importOnce(t, im)
	assert.Zero(t, im.state().FilesFailed)
}

// A deleted session stays deleted while its file is there and grows, and its subagents too.
func TestService_ADeletedSessionStaysDeleted(t *testing.T) {
	t.Parallel()
	ctx, folder := context.Background(), t.TempDir()
	path := historyFile(t, folder, promptLine("p1", 0), "")
	other := filepath.Join(filepath.Dir(path), "b.jsonl")
	require.NoError(t, os.WriteFile(other, []byte(promptLine("p2", 0)+"\n"), 0o600))
	s := NewService(filepath.Join(t.TempDir(), "coding.db"), claudecode.NewHistory(folder))
	s.round = 10 * time.Millisecond
	t.Cleanup(func() { assert.NoError(t, s.Close()) })
	require.NoError(t, s.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	require.Eventually(t, func() bool { return countRequests(t, s.db) == 2 }, 10*time.Second, time.Millisecond)

	require.NoError(t, s.DeleteSession(ctx, "a"))
	require.ErrorIs(t, s.DeleteSession(ctx, "a"), ErrNotFound)
	subagent := filepath.Join(filepath.Dir(path), "a", "subagents", "agent-x.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(subagent), 0o700))
	require.NoError(t, os.WriteFile(subagent, []byte(promptLine("p3", 1)+"\n"), 0o600))
	appendTo(t, path, promptLine("p4", 1)+"\n")
	appendTo(t, other, promptLine("p5", 1)+"\n")
	require.Eventually(t, func() bool { return countRequests(t, s.db) == 2 }, 10*time.Second, time.Millisecond)
	page, err := s.db.Sessions(ctx, &SessionQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, page.Sessions, 1)
	assert.Equal(t, "b", page.Sessions[0].ID)
	progress, _ := s.Progress()
	assert.Equal(t, 1, progress.FilesTotal)
}

// The importer removes the text that got too old since it was read.
func TestImporter_RemovesOldText(t *testing.T) {
	t.Parallel()
	db, folder := openTestDB(t), t.TempDir()
	historyFile(t, folder, promptLine("p1", 0), "")
	im := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
	texts := func() (n int) {
		_, err := im.once(context.Background(), true, time.Now().Add(time.Hour))
		require.NoError(t, err)
		require.NoError(t, db.file.ReadDB().QueryRow("SELECT count(*) FROM texts WHERE state = 'stored'").Scan(&n))
		return n
	}
	require.NotZero(t, texts())
	require.NoError(t, db.file.WithSQLTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE texts SET at = 0")
		return err
	}))
	assert.NotZero(t, texts(), "it looks once a day")
	im.expiredAt = time.Now().Add(-expireEvery)
	assert.Zero(t, texts())
}

// The text of a skill names only its folder, also when the skill is of a plugin. Where the
// import stops in the file changes nothing.
func TestImporter_ASkillOfAPlugin(t *testing.T) {
	t.Parallel()
	at := func(minute int) string { return start.Add(time.Duration(minute) * time.Minute).Format(time.RFC3339) }
	content := func(id, text string, minute int, more string) string {
		return fmt.Sprintf(`{"type":"user","uuid":%q,"timestamp":%q,%s"cwd":"/home/dev/shop","version":"2.1.0","message":{"role":"user","content":%q}}`, id, at(minute), more, text)
	}
	inUse := func(skills string) string {
		return fmt.Sprintf(`{"type":"attachment","uuid":"u","timestamp":%q,"attachment":{"type":"invoked_skills","skills":[%s]}}`, at(4), skills)
	}
	for name, test := range map[string]struct {
		typed, inUse string
		want         []string
	}{
		"of a plugin":     {"shop:tidy", `{"name":"shop:tidy"}`, []string{"shop:tidy"}},
		"both are in use": {"tidy", `{"name":"shop:tidy"},{"name":"tidy"}`, []string{"shop:tidy", "tidy"}},
		"no plugin":       {"tidy", `{"name":"tidy"}`, []string{"tidy"}},
	} {
		lines := []string{
			content("p1", "<command-message>"+test.typed+"</command-message>\n<command-name>/"+test.typed+"</command-name>", 0, ""),
			content("p2", "Base directory for this skill: /home/dev/plugins/shop/skills/tidy\n\nTidy up.", 1, `"isMeta":true,`),
			fmt.Sprintf(`{"type":"assistant","uuid":"a1","timestamp":%q,"message":{"id":"m1","role":"assistant","model":"m","content":[{"type":"text","text":"Done."}],"usage":{"output_tokens":1}}}`, at(2)),
			inUse(test.inUse), "",
		}
		for stop := 1; stop < len(lines); stop++ {
			folder := t.TempDir()
			path := historyFile(t, folder, append(slices.Clone(lines[:stop]), "")...)
			db := openTestDB(t)
			im := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
			importOnce(t, im)
			appendTo(t, path, strings.Join(lines[stop:], "\n"))
			importOnce(t, im)
			extensions, _, err := db.Extensions(context.Background(), &Filter{})
			require.NoError(t, err)
			used := make([]string, 0, len(extensions))
			for i := range extensions {
				require.EqualValues(t, 1, extensions[i].Uses, "%s, stop after %d", name, stop)
				used = append(used, extensions[i].Name)
			}
			slices.Sort(used)
			assert.Equal(t, test.want, used, "%s, stop after %d", name, stop)
		}
	}
}

// The count is the same when the file is there at once and when it grows line by line.
func TestImporter_SkillsLineByLine(t *testing.T) {
	t.Parallel()
	at := func(n int) string { return start.Add(time.Duration(n) * time.Minute).Format(time.RFC3339) }
	says := func(n int, content string) string {
		return fmt.Sprintf(`{"type":"assistant","uuid":"a%d","timestamp":%q,"message":{"id":"m%d","role":"assistant","model":"m","content":[%s],"usage":{"output_tokens":1}}}`, n, at(n), n, content)
	}
	calls := func(n int, tool, input string) string {
		return says(n, fmt.Sprintf(`{"type":"tool_use","id":"t%d","name":%q,"input":%s}`, n, tool, input))
	}
	user := func(n int, text, more string) string {
		return fmt.Sprintf(`{"type":"user","uuid":"u%d","timestamp":%q,%s"cwd":"/home/dev/shop","version":"2.1.0","message":{"role":"user","content":%q}}`, n, at(n), more, text)
	}
	result := func(n int) string {
		return fmt.Sprintf(`{"type":"user","uuid":"r%d","timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t%d","content":"Text."}]}}`, n, at(n), n)
	}
	text := func(n int, folder string) string {
		return user(n, "Base directory for this skill: "+folder+"\n\nText.", `"isMeta":true,`)
	}
	listing := fmt.Sprintf(`{"type":"attachment","uuid":"l","timestamp":%q,"attachment":{"type":"skill_listing","content":"- shop:tidy: Tidy up\n- notes: Notes\n- forms: Fill in"}}`, at(0))
	const plugin = `{"file_path":"/home/dev/.claude/plugins/cache/m/shop/1.0/skills/tidy/SKILL.md"}`
	const own = `{"file_path":"/home/dev/shop/.claude/skills/notes/SKILL.md"}`
	for name, test := range map[string]struct {
		lines []string
		want  map[string]int64
	}{
		"two typed": {
			[]string{listing, user(1, "<command-name>/notes</command-name>", ""), text(2, "/home/dev/.claude/skills/notes"), user(3, "<command-name>/forms</command-name>", ""), text(4, "/home/dev/.claude/skills/forms"), says(5, `{"type":"text","text":"Done."}`)},
			map[string]int64{"notes": 1, "forms": 1},
		},
		"read":        {[]string{listing, user(1, "x", ""), calls(2, "Read", plugin), result(2), calls(3, "Read", plugin), result(3), calls(4, "Bash", `{"command":"cat .claude/skills/notes/SKILL.md"}`), result(4)}, map[string]int64{"shop:tidy": 1, "notes": 1}},
		"changed":     {[]string{listing, user(1, "x", ""), calls(2, "Read", own), result(2), calls(3, "Edit", own), result(3), calls(4, "Read", own), result(4)}, map[string]int64{}},
		"listed late": {[]string{user(1, "x", ""), calls(2, "Read", plugin), result(2), listing, calls(3, "Skill", `{"skill":"notes"}`)}, map[string]int64{"tidy": 1, "notes": 1}},
		"an own one": {
			[]string{listing, user(1, "<command-name>/tidy</command-name>", ""), text(2, "/home/dev/.claude/skills/tidy"), says(3, `{"type":"text","text":"Done."}`)},
			map[string]int64{"tidy": 1},
		},
	} {
		for _, byLine := range []bool{false, true} {
			folder := t.TempDir()
			first := test.lines
			if byLine {
				first = first[:1]
			}
			path := historyFile(t, folder, append(slices.Clone(first), "")...)
			db := openTestDB(t)
			im := newImporter(db, []agentlog.History{claudecode.NewHistory(folder)})
			importOnce(t, im)
			for _, line := range test.lines[len(first):] {
				appendTo(t, path, line+"\n")
				importOnce(t, im)
			}
			extensions, _, err := db.Extensions(context.Background(), &Filter{})
			require.NoError(t, err)
			used := map[string]int64{}
			for i := range extensions {
				if extensions[i].Uses > 0 {
					used[extensions[i].Name] = extensions[i].Uses
				}
			}
			assert.Equal(t, test.want, used, "%s, line by line: %t", name, byLine)
		}
	}
}

func sessionIn(t *testing.T, history, name, folder string) {
	t.Helper()
	path := filepath.Join(history, strings.ReplaceAll(folder, "/", "-"), name+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	line := strings.ReplaceAll(promptLine("p-"+name, 0), "/home/dev/shop", folder)
	require.NoError(t, os.WriteFile(path, []byte(`{"type":"summary","summary":"x"}`+"\n"+line+"\n"), 0o600))
}

// With a yes for one project, the sessions of all others stay unread, also after a restart and in
// another process. A yes for the whole agent goes further, and takes the other one back.
func TestService_AllowProject(t *testing.T) {
	ctx, root, history := context.Background(), realTempDir(t), t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	writeTree(t, root, map[string]string{
		"home/": "", "shop/.git/worktrees/fix/commondir": "../..", "shop/.git/worktrees/fix/gitdir": "../../../../shop-fix/.git", "shop/web/": "", "shop-fix/.git": "gitdir: ../shop/.git/worktrees/fix", "shop-other/.git/": "",
	})
	for name, folder := range map[string]string{"a": "/shop", "b": "/shop/web", "c": "/shop-fix", "d": "/shop-other", "e": "/home"} {
		sessionIn(t, history, name, root+folder)
	}
	path := filepath.Join(t.TempDir(), "coding.db")
	server := NewService(path, claudecode.NewHistory(history)) // It runs before the yes.
	server.round = 10 * time.Millisecond
	server.Start(ctx)
	defer func() { require.NoError(t, server.Close()) }()
	require.ErrorIs(t, server.View(func(*DB) error { return nil }), ErrNoConsent)

	agent := NewService(path, claudecode.NewHistory(history))
	require.ErrorIs(t, agent.AllowProject(ctx, ProjectFolder(root+"/home")), ErrNoProject)
	require.NoError(t, agent.AllowProject(ctx, ProjectFolder(root+"/shop/web")))
	stored := func(s *Service) (ids []string) {
		require.NoError(t, s.View(func(db *DB) error {
			all, err := db.allSessions(ctx)
			for i := range all {
				ids = append(ids, all[i].ID)
			}
			return err
		}))
		slices.Sort(ids)
		return ids
	}
	finished := func(s *Service) {
		require.Eventually(t, func() bool {
			progress, reads := s.Progress()
			return reads && !progress.FinishedAt.IsZero()
		}, 10*time.Second, time.Millisecond)
	}
	finished(agent)
	progress, _ := agent.Progress()
	assert.Equal(t, 3, progress.FilesTotal)
	assert.Equal(t, []string{"a", "b", "c"}, stored(agent))
	require.NoError(t, agent.Close())
	assert.Equal(t, []string{"a", "b", "c"}, stored(server), "the server finds the new file")
	finished(server)

	sessionIn(t, history, "f", root+"/shop")
	sessionIn(t, history, "g", root+"/shop-other")
	require.Eventually(t, func() bool { return len(stored(server)) == 4 }, 10*time.Second, time.Millisecond)
	db, err := OpenReadOnly(ctx, path)
	require.NoError(t, err)
	for folder, may := range map[string]bool{"/shop": true, "/shop-fix": true, "/shop-other": false} {
		allowed, err := db.MayRead(ctx, ProjectFolder(root+folder))
		require.NoError(t, err)
		assert.Equal(t, may, allowed, folder)
	}
	require.NoError(t, db.Close())
	assert.Equal(t, []string{"a", "b", "c", "f"}, stored(server))

	require.NoError(t, server.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	require.Eventually(t, func() bool { return len(stored(server)) == 7 }, 10*time.Second, time.Millisecond)
	permission, err := server.db.Permission(ctx)
	require.NoError(t, err)
	assert.Empty(t, permission.Projects)
}

// A fork belongs to where its own agent works, also when it had only the copy at first.
func TestImporter_ForkInAnotherFolder(t *testing.T) {
	ctx := context.Background()
	db, folder := openTestDB(t), t.TempDir()
	own := promptLine("p2", 1)
	copied := strings.Replace(strings.ReplaceAll(promptLine("p1", 0), "/home/dev/shop", "/home/dev/other"),
		"{", `{"forkedFrom":{"sessionId":"o","messageUuid":"p0"},`, 1)
	for _, tc := range []struct{ lines, project string }{{copied, "other"}, {copied + "\n" + own, "shop"}} {
		historyFile(t, folder, tc.lines, "")
		_, err := db.ReadOnce(ctx, claudecode.NewHistory(folder))
		require.NoError(t, err)
		page, err := db.Sessions(ctx, &SessionQuery{Limit: 1})
		require.NoError(t, err)
		assert.Equal(t, tc.project, page.Sessions[0].Repository.Name)
	}
}
