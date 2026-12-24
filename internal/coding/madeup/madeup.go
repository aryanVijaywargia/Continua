// Package madeup makes a project with sessions for tests: a Git repository, histories of Claude Code about work in it, and
// a line that Continua added to its CLAUDE.md.
package madeup

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/skilltest"
)

// What the made-up sessions are about.
const (
	// Line is the one that Continua added.
	Line = "For tests, builds and lint: start the command with `set -o pipefail`."
	// Piped is a check that hides its error, and Passed and Failed are what checks print.
	Piped  = "go test ./... | tail -5"
	Passed = "ok  \tshop/cart\t0.1s"
	Failed = "--- FAIL: TestCart (0.00s)\nFAIL\tshop/cart\t0.1s\nFAIL"
)

// World is a home folder with a project, its sessions and a line that Continua added.
type World struct {
	// Data is the folder of Continua.
	Home, Project, Data string
	// DB is open until the end of the test, or until Close.
	DB     *coding.DB
	Change *coding.SetupChange
}

type call struct {
	tool, line, output string
	isError            bool
}

var edit = call{tool: "Edit", output: "The file was changed."}

func bash(line, output string) call { return call{tool: "Bash", line: line, output: output} }

// New makes a project with these many sessions, one a day. In each one a check hid its error, and the work came to a good
// end. The code of the project is another one since then. change can make the change of Continua another one. For a test
// that starts runs, home must be outside of the folder for temporary files, see Home.
func New(t testing.TB, home string, sessions int, change func(*coding.SetupChange)) *World {
	t.Helper()
	w := &World{Home: home, Project: filepath.Join(home, "shop"), Data: filepath.Join(home, ".continua")}
	require.NoError(t, os.MkdirAll(w.Data, 0o700))
	w.git(t, 40, "init", "-q")
	w.Write(t, "go.mod", "module shop\n\ngo 1.21\n")
	w.Write(t, "cart_test.go", "package cart\n\nimport \"testing\"\n\nfunc TestCart(t *testing.T) {}\n")
	w.Write(t, "cart.go", "package cart // old\n")
	w.Write(t, "CLAUDE.md", "Rules of last month.\n")
	w.Commit(t, 30, "Work")
	w.Write(t, "cart.go", "package cart // new\n")
	w.Write(t, "answer.go", "package cart\n")
	w.Write(t, "CLAUDE.md", "Rules of today.\n")
	w.Commit(t, 1, "Work")

	for i := range sessions {
		w.session(t, i, 20-i, fmt.Sprintf("Add part %d to the cart", i+1),
			edit, bash(Piped, Failed), bash(Piped, Failed), edit, bash("go test ./...", Passed))
	}
	file := filepath.Join(w.Data, "coding.db")
	service := coding.NewService(file)
	require.NoError(t, service.Consent(t.Context(), []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	require.NoError(t, service.Close())
	var err error
	w.DB, err = coding.Open(t.Context(), file)
	require.NoError(t, err)
	t.Cleanup(func() { w.Close(t) })
	progress, err := w.DB.ReadOnce(t.Context(), claudecode.NewHistory(filepath.Join(home, "history")))
	require.NoError(t, err)
	require.Zero(t, progress.FilesFailed)

	findings, err := w.DB.Findings(t.Context())
	require.NoError(t, err)
	subject := ""
	for i := range findings {
		if findings[i].Kind == coding.FindingUnmarked {
			subject = findings[i].ID
		}
	}
	add := &coding.SetupChange{
		Item: "a", Agent: agentlog.ClaudeCode, Kind: coding.KindAdvice, Name: Line, Project: w.Project, Subject: subject,
		Edit: agentsetup.Advice(w.Project, filepath.Join(w.Project, "CLAUDE.md"), Line),
	}
	if change != nil {
		change(add)
	}
	id, err := w.DB.SwitchOff(t.Context(), add)
	require.NoError(t, err)
	w.Change, err = w.DB.SetupChange(t.Context(), id)
	require.NoError(t, err)
	return w
}

// MoveData puts the folder of Continua somewhere into the project, and opens it there.
func (w *World) MoveData(t testing.TB, name string) {
	t.Helper()
	w.Close(t)
	data := filepath.Join(w.Project, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(data), 0o700))
	require.NoError(t, os.Rename(w.Data, data))
	w.Data = data
	var err error
	w.DB, err = coding.Open(t.Context(), filepath.Join(data, "coding.db"))
	require.NoError(t, err)
}

// Close closes the file of the sessions, so that something else can open it.
func (w *World) Close(t testing.TB) {
	t.Helper()
	if w.DB != nil {
		assert.NoError(t, w.DB.Close())
	}
	w.DB = nil
}

// Home is a folder for New in one of the package of the test, because the lock of the runs closes the one for temporary files.
func Home(t testing.TB, in string) string {
	t.Helper()
	in, err := filepath.Abs(in)
	require.NoError(t, err)
	home, err := os.MkdirTemp(in, "home")
	require.NoError(t, err)
	t.Cleanup(func() { _ = skilltest.TakeAway(home) })
	return home
}

// Write writes a file of the project.
func (w *World) Write(t testing.TB, name, text string) {
	t.Helper()
	name = filepath.Join(w.Project, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
	require.NoError(t, os.WriteFile(name, []byte(text), 0o600))
}

func (w *World) git(t testing.TB, daysAgo int, args ...string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(w.Project, 0o700))
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", w.Project, "-c", "user.name=dev", "-c", "user.email=dev@example.com"}, args...)...)
	at := time.Now().AddDate(0, 0, -daysAgo).Format(time.RFC3339)
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+at, "GIT_AUTHOR_DATE="+at)
	said, err := cmd.CombinedOutput()
	require.NoError(t, err, string(said))
}

// Commit makes a commit of all that is in the project.
func (w *World) Commit(t testing.TB, daysAgo int, message string) {
	t.Helper()
	w.git(t, daysAgo, "add", ".")
	w.git(t, daysAgo, "commit", "-q", "-m", message)
}

// Forget takes the last commits out of the project.
func (w *World) Forget(t testing.TB, commits int) {
	t.Helper()
	w.git(t, 0, "reset", "-q", fmt.Sprintf("HEAD~%d", commits))
}

// session writes a history file of Claude Code with one request.
func (w *World) session(t testing.TB, number, daysAgo int, prompt string, calls ...call) {
	t.Helper()
	var text strings.Builder
	at, ids, parent := time.Now().AddDate(0, 0, -daysAgo), 0, ""
	add := func(kind string, message map[string]any) {
		ids++
		at = at.Add(time.Second)
		id := fmt.Sprintf("%08d-0000-4000-8000-%012d", number, ids)
		record := map[string]any{
			"type": kind, "uuid": id, "parentUuid": nil, "sessionId": fmt.Sprintf("s%d", number), "timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"),
			"cwd": w.Project, "version": "2.1.190", "gitBranch": "gone", "isSidechain": false, "userType": "external", "message": message,
		}
		if parent != "" {
			record["parentUuid"] = parent
		} else {
			record["origin"], record["promptId"] = map[string]any{"kind": "human"}, "p"
		}
		parent = id
		data, err := json.Marshal(record)
		require.NoError(t, err)
		text.Write(append(data, '\n'))
	}
	add("user", map[string]any{"role": "user", "content": prompt})
	for i, c := range calls {
		id, input := fmt.Sprintf("toolu_%d_%d", number, i), map[string]any{"file_path": filepath.Join(w.Project, "cart.go")}
		if c.line != "" {
			input = map[string]any{"command": c.line}
		}
		add("assistant", map[string]any{
			"role": "assistant", "id": fmt.Sprintf("msg_%d_%d", number, i), "model": "claude-opus-5-6", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
			"content": []any{map[string]any{"type": "tool_use", "id": id, "name": c.tool, "input": input}},
		})
		add("user", map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": c.output, "is_error": c.isError}}})
	}
	folder := filepath.Join(w.Home, "history", "shop")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, fmt.Sprintf("s%d.jsonl", number)), []byte(text.String()), 0o600))
}
