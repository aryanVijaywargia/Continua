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
	w := newWorld(t, 3, nil)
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
	test.Claude, test.Runs = program, skillsuite.RunsIn(w.Home, test.Folder)
	test.Say = func(line string) { t.Log(line) }
	r := play(t, test)
	t.Log(r.Text())
	assert.Equal(t, &verdict.ChangeVerdict{Problem: verdict.Gone, Seen: 3, Without: 3, Kept: 3, Worse: []int{}}, r.Verdict)
	assert.Equal(t, 6, r.Runs)
	text, err := os.ReadFile(filepath.Join(w.Project, "cart.go"))
	require.NoError(t, err)
	assert.Equal(t, "package cart // new\n", string(text), "the runs work in copies")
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
