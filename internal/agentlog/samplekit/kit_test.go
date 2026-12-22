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
	Type      string    `json:"type"`
	UUID      string    `json:"uuid"`
	Subtype   string    `json:"subtype"`
	Timestamp time.Time `json:"timestamp"`
	Message   struct {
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

// fileStep is what the lines of a history file say about one step.
type fileStep struct {
	Tokens Tokens
	At     time.Time
	Took   time.Duration
}

// stepsInFile counts the steps of one history file without the answer sheet.
func stepsInFile(t *testing.T, data string) (steps map[string]fileStep, badLines int) {
	t.Helper()
	steps = map[string]fileStep{}
	first := func(id string, at time.Time, tokens Tokens) {
		if _, known := steps[id]; !known {
			steps[id] = fileStep{Tokens: tokens, At: at}
		}
	}
	for raw := range strings.Lines(data) {
		var line historyLine
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			badLines++
			continue
		}
		if line.Subtype == "compact_boundary" {
			first(line.UUID, line.Timestamp, Tokens{})
		}
		if line.Type == "assistant" {
			usage := line.Message.Usage
			first(line.Message.ID, line.Timestamp, Tokens{usage.Input, usage.CacheWrite, usage.CacheRead, usage.Output})
		}
		var blocks []struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			ToolUseID string `json:"tool_use_id"`
		}
		if json.Unmarshal(line.Message.Content, &blocks) != nil {
			continue // the text of a prompt
		}
		for _, block := range blocks {
			switch block.Type {
			case "tool_use":
				first(block.ID, line.Timestamp, Tokens{})
			case "tool_result":
				step := steps[block.ToolUseID]
				step.Took = line.Timestamp.Sub(step.At)
				steps[block.ToolUseID] = step
			}
		}
	}
	return steps, badLines
}

func stepsOf(run *Run) map[string]fileStep {
	steps := map[string]fileStep{}
	for i := range run.Steps {
		step := &run.Steps[i]
		steps[step.SourceID] = fileStep{Tokens: step.Tokens, At: step.At, Took: step.Took}
	}
	return steps
}

// assertLengths checks that each request ends with its last step.
func assertLengths(t *testing.T, run *Run, file string) {
	t.Helper()
	for i := range run.Requests {
		request := &run.Requests[i]
		end := request.At
		for j := range run.Steps {
			step := &run.Steps[j]
			inRequest := !step.At.Before(request.At) &&
				(i+1 == len(run.Requests) || step.At.Before(run.Requests[i+1].At))
			if stepEnd := step.At.Add(step.Took); inRequest && stepEnd.After(end) {
				end = stepEnd
			}
		}
		assert.Equal(t, end.Sub(request.At), request.Length, "%s request %d", file, i)
	}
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
			steps, bad := stepsInFile(t, files[file])
			badLines += bad
			assert.Equal(t, stepsOf(run), steps, file)
			assertLengths(t, run, file)
			for id, step := range steps {
				everyMessage[id] = step.Tokens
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

func TestAdvance_ChangesThreeFiles(t *testing.T) {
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
		switch files[name] {
		case "a line that is half written":
			assert.True(t, strings.HasPrefix(data, before[name]), "the file only grows")
		case "a file that is written again and grows":
			assert.Greater(t, len(data), len(before[name]))
			assert.False(t, strings.HasPrefix(data, before[name]), "the old lines are gone")
		default:
			assert.Less(t, len(data), len(before[name]))
		}
	}
	assert.Equal(t, map[string]bool{
		"a line that is half written":              true,
		"a file that is written again and grows":   true,
		"a file that is written again and shrinks": true,
	}, changed)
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
		steps, bad := stepsInFile(t, data)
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
