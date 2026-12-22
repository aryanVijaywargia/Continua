package samplekit

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readAll(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		name, relErr := filepath.Rel(dir, path)
		require.NoError(t, relErr)
		files[filepath.ToSlash(name)] = string(data)
		return err
	}))
	return files
}

func TestWrite_SameOptionsGiveTheSameKit(t *testing.T) {
	one, two := t.TempDir(), t.TempDir()
	first, err := Write(one, Options{})
	require.NoError(t, err)
	second, err := Write(two, Options{})
	require.NoError(t, err)

	assert.Equal(t, first, second)
	assert.Equal(t, readAll(t, one), readAll(t, two))
}

func TestWrite_EndMovesTheTimesOnly(t *testing.T) {
	early, err := Write(t.TempDir(), Options{})
	require.NoError(t, err)
	late, err := Write(t.TempDir(), Options{End: DefaultEnd.Add(24 * time.Hour)})
	require.NoError(t, err)

	require.Len(t, late.Sessions, len(early.Sessions))
	for i, session := range late.Sessions {
		assert.Equal(t, early.Sessions[i].ID, session.ID)
		assert.Equal(t, early.Sessions[i].Tokens(), session.Tokens())
		for j := range session.Main.Requests {
			assert.Equal(t, 24*time.Hour, session.Main.Requests[j].At.Sub(early.Sessions[i].Main.Requests[j].At))
		}
	}
}

// historyLine has the fields that a count of the files needs.
type historyLine struct {
	Type    string `json:"type"`
	UUID    string `json:"uuid"`
	Subtype string `json:"subtype"`
	Message struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
		Usage   struct {
			Input      int64 `json:"input_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
			Output     int64 `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// sheetFromFiles counts the steps of one history file without the answer sheet.
func sheetFromFiles(t *testing.T, data string) (steps map[string]Tokens, badLines int) {
	t.Helper()
	steps = map[string]Tokens{}
	for raw := range strings.Lines(data) {
		var line historyLine
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			badLines++
			continue
		}
		if line.Subtype == "compact_boundary" {
			steps[line.UUID] = Tokens{}
		}
		if line.Type != "assistant" {
			continue
		}
		usage := line.Message.Usage
		steps[line.Message.ID] = Tokens{usage.Input, usage.CacheWrite, usage.CacheRead, usage.Output}
		var blocks []struct{ Type, ID string }
		require.NoError(t, json.Unmarshal(line.Message.Content, &blocks))
		for _, block := range blocks {
			if block.Type == "tool_use" {
				steps[block.ID] = Tokens{}
			}
		}
	}
	return steps, badLines
}

func stepsOf(run *Run) map[string]Tokens {
	steps := map[string]Tokens{}
	for i := range run.Steps {
		steps[run.Steps[i].SourceID] = run.Steps[i].Tokens
	}
	return steps
}

// The answer sheet agrees with a count of the files, before and after the kit changes.
func TestAnswers_MatchTheFiles(t *testing.T) {
	dir := t.TempDir()
	written, err := Write(dir, Options{})
	require.NoError(t, err)
	check := func(answers *Answers, halfLines int) {
		files := readAll(t, dir)
		everyMessage, sum, badLines := map[string]Tokens{}, Tokens{}, 0
		count := func(file string, run *Run) {
			steps, bad := sheetFromFiles(t, files[file])
			badLines += bad
			assert.Equal(t, stepsOf(run), steps, file)
			for id, tokens := range steps {
				everyMessage[id] = tokens
			}
		}
		for _, session := range answers.Sessions {
			_, exists := files[session.File]
			assert.Equal(t, !session.ParentFileMissing, exists, session.Scenario)
			if exists {
				count(session.File, &session.Main)
			}
			for _, subagent := range session.Subagents {
				count(subagent.File, &subagent.Run)
			}
			sum = sum.Add(session.Tokens())
		}
		var everyToken Tokens
		for _, tokens := range everyMessage {
			everyToken = everyToken.Add(tokens)
		}
		assert.Equal(t, everyToken, sum, "each message counts in one session")
		assert.Equal(t, answers.Skipped+halfLines, badLines)
	}

	check(written, 1)
	advanced, err := Advance(dir, Options{})
	require.NoError(t, err)
	check(advanced, 0)
}

func TestAdvance_ChangesTwoFiles(t *testing.T) {
	dir := t.TempDir()
	answers, err := Write(dir, Options{})
	require.NoError(t, err)
	before := readAll(t, dir)
	_, err = Advance(dir, Options{})
	require.NoError(t, err)

	files := map[string]string{}
	for _, session := range answers.Sessions {
		files[session.File] = session.Scenario
	}
	changed := map[string]bool{}
	for name, data := range readAll(t, dir) {
		if before[name] == data {
			continue
		}
		changed[files[name]] = true
		if files[name] == "a line that is half written" {
			assert.True(t, strings.HasPrefix(data, before[name]), "the file only grows")
		} else {
			assert.Less(t, len(data), len(before[name]), "the file gets shorter")
		}
	}
	assert.Equal(t, map[string]bool{"a line that is half written": true, "a file that is written again": true}, changed)
}

// A test that looks for a text that must not be stored proves something only when the
// text is in the histories.
func TestAnswers_TheTextsToFindAreInTheFiles(t *testing.T) {
	dir := t.TempDir()
	answers, err := Write(dir, Options{})
	require.NoError(t, err)
	var all bytes.Buffer
	for _, data := range readAll(t, dir) {
		all.WriteString(data)
	}

	require.NotEmpty(t, answers.MustNotStore)
	require.NotEmpty(t, answers.MustNotReport)
	for _, text := range append(answers.MustNotStore, answers.MustNotReport...) {
		assert.Contains(t, all.String(), text)
	}
	assert.Contains(t, all.String(), `\u0000`)
	assert.Contains(t, all.String(), `\ud83d`)
}

func TestWriteLarge(t *testing.T) {
	dir := t.TempDir()
	sizes := LargeSizes{SessionBytes: 1 << 20, RequestSteps: 50, FolderFiles: 20}
	answers, err := WriteLarge(dir, sizes)
	require.NoError(t, err)

	files := readAll(t, dir)
	assert.Len(t, files, 22)
	assert.Equal(t, 22, answers.Sessions)
	for name, data := range files {
		steps, bad := sheetFromFiles(t, data)
		assert.Zero(t, bad, name)
		switch {
		case strings.Contains(name, answers.BigSession):
			assert.GreaterOrEqual(t, len(data), sizes.SessionBytes)
			assert.Len(t, steps, answers.BigSessionSteps)
		case strings.Contains(name, answers.LongRequest):
			assert.Len(t, steps, 100)
			assert.Equal(t, 100, answers.LongRequestSteps)
		}
	}
}
