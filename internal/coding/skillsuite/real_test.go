package skillsuite

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

// TestRealClaude does a whole test with the real Claude Code and a scripted model on this machine, so it needs no
// account: CONTINUA_TEST_CLAUDE=$(which claude) go test -run TestRealClaude ./internal/coding/skillsuite
func TestRealClaude(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	model := httptest.NewServer(http.HandlerFunc(answerAsModel))
	t.Cleanup(model.Close)
	for name, isPersonal := range map[string]bool{"of the project": false, "of the person": true} {
		t.Run(name, func(t *testing.T) {
			// Not a folder for temporary files, which the lock closes.
			real, err := os.UserHomeDir()
			require.NoError(t, err)
			home, err := os.MkdirTemp(real, "home-")
			require.NoError(t, err)
			t.Cleanup(func() { _ = os.RemoveAll(home) })
			test := readyIn(t, home, isPersonal, nil)
			test.Thorough = isPersonal
			for name, value := range map[string]string{
				"HOME": test.Home, "ANTHROPIC_BASE_URL": model.URL, "ANTHROPIC_API_KEY": "stand-in-key-4711", "ANTHROPIC_AUTH_TOKEN": "",
				"CLAUDE_CODE_OAUTH_TOKEN": "", "CLAUDE_CONFIG_DIR": "", "HTTPS_PROXY": "", "HTTP_PROXY": "", "NO_PROXY": "*", "XDG_CACHE_HOME": "",
			} {
				t.Setenv(name, value)
			}
			person, err := skilltest.ReadPerson(os.Environ(), test.Home)
			require.NoError(t, err)
			test.Claude, test.Person, test.Do, test.Runs = program, person, Claude, RunsIn(test.Home, test.Folder)
			test.Say = func(line string) { t.Log(line) }
			_, err = test.Prepare(t.Context(), false)
			require.NoError(t, err)
			r, err := test.Play(t.Context())
			require.NoError(t, err)
			t.Log(r.Text())
			assert.Equal(t, verdict.Helps, r.Verdict.Word)
			assert.Equal(t, isPersonal, !r.IsSmall())
			assert.Zero(t, r.Broken)
			assert.Zero(t, r.Refused)
		})
	}
}

var noteName = regexp.MustCompile(`notes/\d\.md`)

// answerAsModel opens the skill when it is listed, writes the file in the form that the skill wants when it was read,
// and stops.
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
	turn, said := 0, string(body)
	for _, message := range request.Messages {
		turn += number(message.Role == "assistant")
	}
	isListed, isRead := strings.Contains(said, "release-notes"), strings.Contains(said, "starts with the word Changed")
	block, input := map[string]any{"type": "text", "text": ""}, ""
	switch {
	case len(request.Tools) == 0:
	case isListed && turn == 0:
		block, input = map[string]any{"type": "tool_use", "id": "toolu_0", "name": "Skill", "input": map[string]any{}}, `{"skill":"release-notes"}`
	case turn == number(isListed):
		text := "- search box"
		if isRead {
			text = "Changed: the search box"
		}
		block = map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{}}
		input = fmt.Sprintf(`{"command":"mkdir -p notes && echo '%s' > %s","description":"Write the notes"}`, text, noteName.FindString(said))
	}
	stop, delta := "end_turn", map[string]any{"type": "text_delta", "text": "Done."}
	if input != "" {
		stop, delta = "tool_use", map[string]any{"type": "input_json_delta", "partial_json": input}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range []map[string]any{
		{"type": "message_start", "message": map[string]any{
			"id": fmt.Sprintf("msg_%d", turn), "type": "message", "role": "assistant", "model": "claude-opus-5-6", "content": []any{},
			"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 100, "output_tokens": 10},
		}},
		{"type": "content_block_start", "index": 0, "content_block": block},
		{"type": "content_block_delta", "index": 0, "delta": delta},
		{"type": "content_block_stop", "index": 0},
		{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 10}},
		{"type": "message_stop"},
	} {
		data, _ := json.Marshal(event) //nolint:errchkjson // Only maps, texts and numbers.
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], data)
	}
}
