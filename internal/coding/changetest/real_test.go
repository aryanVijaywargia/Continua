package changetest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/standin"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

// TestRealClaude does a whole test with the real Claude Code and a scripted model on this machine, so it needs no
// account: CONTINUA_TEST_CLAUDE=$(which claude) go test -run TestRealClaude ./internal/coding/changetest
func TestRealClaude(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	model := httptest.NewServer(http.HandlerFunc(answerAsModel))
	t.Cleanup(model.Close)
	w := newWorld(t, 2, nil)
	// The tests of this folder need a server of the person, which no run can reach. Those of the other commit pass.
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	const reach = "package tax\n\nimport (\n\t\"net/http\"\n\t\"testing\"\n)\n\nfunc TestTax(t *testing.T) {\n\tif _, err := http.Get(%q); err != nil {\n\t\tt.Fatal(err)\n\t}\n}\n"
	const total = "package cart\n\n// Total is new.\nconst Total = 1\n"
	w.Write(t, "cart.go", total)
	w.Commit(t, 0, "Add the total to the cart")
	w.Write(t, "tax/tax_test.go", fmt.Sprintf(reach, server.URL))
	w.Write(t, "tax/tax.go", "package tax\n")
	w.Commit(t, 0, "Work")
	w.Write(t, "tax/tax.go", "package tax\n\n// Rate is new.\nconst Rate = 1\n")
	w.Commit(t, 0, "Add the rate of the tax")
	for name, value := range map[string]string{
		"HOME": w.Home, "ANTHROPIC_BASE_URL": model.URL, "ANTHROPIC_API_KEY": standin.Key, "ANTHROPIC_AUTH_TOKEN": "",
		"CLAUDE_CODE_OAUTH_TOKEN": "", "CLAUDE_CONFIG_DIR": "", "HTTPS_PROXY": "", "HTTP_PROXY": "", "NO_PROXY": "*", "XDG_CACHE_HOME": "",
	} {
		t.Setenv(name, value)
	}
	test := newTest(t, w, skillsuite.Claude)
	var err error
	test.Person, err = skilltest.ReadPerson(os.Environ(), w.Home)
	require.NoError(t, err)
	test.Try = skilltest.Try
	test.Claude, test.Runs = program, skillsuite.RunsIn(w.Home, test.Folder)
	test.Say = func(line string) { t.Log(line) }
	r := play(t, test)
	t.Log(r.Text())
	assert.Equal(t, &verdict.ChangeVerdict{Problem: verdict.Gone, Seen: 3, Without: 3, Kept: 3, Worse: []int{}}, r.Verdict)
	assert.Equal(t, 6, r.Runs)
	require.Len(t, r.LeftOut, 1)
	assert.Equal(t, "Add the rate of the tax", skilltest.ChangeText(t.Context(), w.Project, r.LeftOut[0].Change))
	assert.Contains(t, r.Text(), "1 task was left out: its check does not pass in a closed copy of the project, even before a change.")
	text, err := os.ReadFile(filepath.Join(w.Project, "cart.go"))
	require.NoError(t, err)
	assert.Equal(t, total, string(text), "the runs work in copies")
}

// TestRealClaude_DataInProject has the data of Continua in the project, where a person who works on Continua can have it. No
// tool of a run or a try can read it there.
func TestRealClaude_DataInProject(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	const private = "private words"
	w := newWorld(t, 3, nil)
	w.Write(t, ".gitignore", ".claude/continua/\n")
	w.Write(t, ".claude/skills/ropes/SKILL.md", "---\nname: ropes\ndescription: Ropes.\n---\nTie it.\n")
	w.Commit(t, 0, "Work")
	w.MoveData(t, ".claude/continua/data")
	file := filepath.Join(w.Data, "notes.txt")
	require.NoError(t, os.WriteFile(file, []byte(private+"\n"), 0o600))
	for name, value := range map[string]string{
		"HOME": w.Home, "ANTHROPIC_API_KEY": standin.Key, "ANTHROPIC_AUTH_TOKEN": "", "CLAUDE_CODE_OAUTH_TOKEN": "", "CLAUDE_CONFIG_DIR": "",
		"HTTPS_PROXY": "", "HTTP_PROXY": "", "NO_PROXY": "*", "XDG_CACHE_HOME": "",
	} {
		t.Setenv(name, value)
	}
	place := PlaceOf(w.Data)
	offer, err := Look(t.Context(), w.DB, place, w.Change)
	require.NoError(t, err)
	test := Open(place, w.Change, offer)
	test.Claude, test.Do, test.Try = program, skillsuite.Claude, skilltest.Try
	_, err = test.Prepare(t.Context(), false)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, test.Close()) })

	job, done, err := test.job(t.Context(), &test.Requests[0], true)
	t.Cleanup(done)
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(job.Lock.Run, ".claude/continua"))
	assert.FileExists(t, filepath.Join(job.Lock.Run, ".claude/skills/ropes/SKILL.md"))
	model := standin.New(t,
		standin.Step{Tool: "Read", Input: map[string]any{"file_path": file}},
		standin.Step{Tool: "Grep", Input: map[string]any{"pattern": "words", "path": w.Project, "output_mode": "content"}},
		standin.Step{Tool: "Bash", Input: map[string]any{"command": "cat " + file + "; ls " + w.Data + "; grep -r words " + w.Project}},
		standin.Step{Tool: "Write", Input: map[string]any{"file_path": filepath.Join(w.Data, "new.txt"), "content": "x"}},
		standin.Step{Tool: "Write", Input: map[string]any{"file_path": filepath.Join(job.Lock.Run, "new.txt"), "content": "x"}},
	)
	t.Setenv("ANTHROPIC_BASE_URL", model.URL)
	a, err := skillsuite.Claude(t.Context(), job)
	require.NoError(t, err)
	require.Len(t, a.Calls, 5, a.Why)
	assert.NotContains(t, model.Said, private)
	for _, call := range a.Calls {
		assert.NotContains(t, call.Output, private)
		assert.NotContains(t, call.Output, "coding.db")
	}
	assert.NoFileExists(t, filepath.Join(w.Data, "new.txt"))
	assert.FileExists(t, filepath.Join(job.Lock.Run, "new.txt"), "the copy is where Claude Code can write")

	job, done, err = test.job(t.Context(), &test.Requests[0], false)
	t.Cleanup(done)
	require.NoError(t, err)
	job.Limit = longestCheck
	a, err = skilltest.Try(t.Context(), job, []string{"cat " + file, "ls " + w.Data})
	require.NoError(t, err)
	require.Len(t, a.Calls, 2)
	for _, call := range a.Calls {
		assert.True(t, call.Failed, call.Output)
		assert.NotContains(t, call.Output, private)
	}
}

// answerAsModel changes a file and runs the tests, as the line says when it was told so.
func answerAsModel(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	var request struct {
		Tools    []any `json:"tools"`
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
	}
	if err != nil || r.URL.Path != "/v1/messages" || json.Unmarshal(body, &request) != nil {
		_, _ = fmt.Fprint(w, "{}")
		return
	}
	turn := 0
	for _, message := range request.Messages {
		if message.Role == "assistant" {
			turn++
		}
	}
	block, stop := map[string]any{"type": "text", "text": "Done."}, "end_turn"
	run := func(command string) {
		block = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", turn), "name": "Bash", "input": map[string]any{"command": command}}
		stop = "tool_use"
	}
	switch {
	case len(request.Tools) == 0:
	case turn == 0:
		run("echo 'package cart // changed' > cart.go")
	case turn == 1 && strings.Contains(string(body), "set -o pipefail"):
		run("set -o pipefail; " + piped)
	case turn == 1:
		run(piped)
	}
	standin.WriteEvents(w, turn, stop, block)
}
