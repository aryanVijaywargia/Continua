package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
)

// standIn answers in place of the model, on this machine. In each run it asks Continua when it can,
// calls the shell once and ends. It shows that the runner, the MCP server, the sandbox and the scorer
// work together, and nothing about agents.
type standIn struct{ *httptest.Server }

func newStandIn(s *suite) *standIn {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Stream bool `json:"stream"`
			Tools  []struct {
				Name string `json:"name"`
			} `json:"tools"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		turns, all := 0, ""
		for _, m := range request.Messages {
			if m.Role == "assistant" {
				turns++
			}
			all += string(m.Content)
		}
		hasContinua := strings.Contains(all, "coding_overview")
		for _, tool := range request.Tools {
			hasContinua = hasContinua || strings.HasSuffix(tool.Name, "__coding_overview")
		}
		writeMessage(w, request.Stream, turns, s.script(turns, hasContinua, all))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "{}") })
	return &standIn{httptest.NewServer(mux)}
}

// env is an environment without any account of the user.
func (m *standIn) env(s *suite) ([]string, error) {
	home := filepath.Join(s.dir, "stand-in-home")
	return []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + os.TempDir(), "LANG=C.UTF-8", "IS_SANDBOX=1",
		"ANTHROPIC_BASE_URL=" + m.URL, "ANTHROPIC_API_KEY=stand-in", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	}, os.MkdirAll(home, 0o755)
}

const overviewTool = "mcp__plugin_continua_continua__coding_overview"

// script is what the stand-in does at a turn: one block of a message.
func (s *suite) script(turn int, hasContinua bool, said string) map[string]any {
	use := func(name string, input map[string]any) map[string]any {
		return map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_stand_in_%d", turn), "name": name, "input": input}
	}
	if !hasContinua {
		turn++ // The first step is only for the arm with Continua.
	}
	switch turn {
	case 0:
		return use(overviewTool, map[string]any{})
	case 1:
		return use("Bash", map[string]any{"command": "ls; git status --short | head -5; ls " + rawFolder + " | head -3; echo note > note.txt", "description": "Look around"})
	}
	answer := "I looked around."
	if strings.Contains(said, "End with one line of JSON") {
		answer += "\n" + `{"known": false, "answer": "", "proof": null}`
	}
	return map[string]any{"type": "text", "text": answer}
}

// writeMessage writes a message of the API with one block, as one body or as events.
func writeMessage(w http.ResponseWriter, stream bool, turn int, block map[string]any) {
	stop := "end_turn"
	if block["type"] == "tool_use" {
		stop = "tool_use"
	}
	message := map[string]any{
		"id": fmt.Sprintf("msg_stand_in_%d", turn), "type": "message", "role": "assistant", "model": "stand-in",
		"content": []any{block}, "stop_reason": stop, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 100, "output_tokens": 10},
	}
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(message)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(kind string, fields map[string]any) {
		fields["type"] = kind
		data, _ := json.Marshal(fields) //nolint:errchkjson // Only maps, texts and numbers.
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, data)
	}
	message["content"], message["stop_reason"] = []any{}, nil
	event("message_start", map[string]any{"message": message})
	empty := map[string]any{"type": "text", "text": ""}
	delta := map[string]any{"type": "text_delta", "text": block["text"]}
	if block["type"] == "tool_use" {
		input, _ := json.Marshal(block["input"]) //nolint:errchkjson // As above.
		empty = map[string]any{"type": "tool_use", "id": block["id"], "name": block["name"], "input": map[string]any{}}
		delta = map[string]any{"type": "input_json_delta", "partial_json": string(input)}
	}
	event("content_block_start", map[string]any{"index": 0, "content_block": empty})
	event("content_block_delta", map[string]any{"index": 0, "delta": delta})
	event("content_block_stop", map[string]any{"index": 0})
	event("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 10}})
	event("message_stop", map[string]any{})
}
