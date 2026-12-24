// Package standin is a model with a script, which runs on this machine: Claude Code asks it in place of a real one, and it
// needs no account. It is for the tests of Continua, and to try the check of a project behind the lock of a run.
package standin

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Model is the name of the model.
const Model = "claude-opus-5-6"

// Key is an API key that nobody has.
const Key = "stand-in-key-4711"

// Step is one call of a tool.
type Step struct {
	Tool  string
	Input map[string]any
	// Next makes the input from the answer to the step before, when it is set.
	Next func(before string) map[string]any
}

// Script answers in place of the model: it calls one tool after the other, and keeps what came back.
type Script struct {
	// URL is where it listens. Only programs on this machine can ask it.
	URL string

	server *http.Server
	steps  []Step

	mu      sync.Mutex
	Tools   []string
	Answers map[string]string
	// Said is all that the last request told the model.
	Said string
}

// Start starts a Script. Each request gets the next step.
func Start(steps ...Step) (*Script, error) {
	s := &Script{steps: steps, Answers: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/messages", s.answer)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "{}") })
	listener, err := net.Listen("tcp", "127.0.0.1:0") //nolint:noctx // It takes no time.
	if err != nil {
		return nil, fmt.Errorf("start the script: %w", err)
	}
	s.URL, s.server = "http://"+listener.Addr().String(), &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
	go func() { _ = s.server.Serve(listener) }() // It ends with Close.
	return s, nil
}

// Close stops it.
func (s *Script) Close() { _ = s.server.Close() }

// New is Start for a test.
func New(t interface {
	Helper()
	Fatal(args ...any)
	Cleanup(done func())
}, steps ...Step,
) *Script {
	t.Helper()
	s, err := Start(steps...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func (s *Script) answer(w http.ResponseWriter, r *http.Request) {
	var request struct {
		System json.RawMessage `json:"system"`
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
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := 0
	for _, m := range request.Messages {
		if m.Role == "assistant" {
			turn++
		}
	}
	if len(request.Tools) > 0 {
		s.Tools = nil
		for _, tool := range request.Tools {
			s.Tools = append(s.Tools, tool.Name)
		}
		s.Said = string(request.System)
		for _, m := range request.Messages {
			s.Said += string(m.Content)
		}
	}
	for _, m := range request.Messages {
		var blocks []struct {
			ID      string          `json:"tool_use_id"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(m.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			if number, isOurs := strings.CutPrefix(b.ID, "toolu_"); isOurs {
				s.Answers[number] = textOf(b.Content)
			}
		}
	}
	block, stop := map[string]any{"type": "text", "text": "Done."}, "end_turn"
	if turn < len(s.steps) && len(request.Tools) > 0 {
		is := &s.steps[turn]
		if is.Next != nil {
			is.Input = is.Next(s.Answers[fmt.Sprint(turn-1)])
		}
		block = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", turn), "name": is.Tool, "input": is.Input}
		stop = "tool_use"
	}
	WriteEvents(w, turn, stop, block)
}

// Around is what the model was told near a word.
func (s *Script) Around(word string) string {
	said := strings.ToLower(s.Said)
	i := strings.Index(said, word)
	if i < 0 {
		return ""
	}
	return said[max(0, i-300):min(len(said), i+300)]
}

// WriteEvents writes one message of the API with one block, as events.
func WriteEvents(w http.ResponseWriter, turn int, stop string, block map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(kind string, fields map[string]any) {
		fields["type"] = kind
		data, _ := json.Marshal(fields) //nolint:errchkjson // Only maps, texts and numbers.
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, data)
	}
	event("message_start", map[string]any{"message": map[string]any{
		"id": fmt.Sprintf("msg_%d", turn), "type": "message", "role": "assistant", "model": Model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 100, "output_tokens": 10},
	}})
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

// textOf is what a tool gave back: a text, or a list with texts in it.
func textOf(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return string(content)
	}
	var all strings.Builder
	for _, part := range parts {
		_, _ = all.WriteString(part.Text + "\n")
	}
	return all.String()
}
