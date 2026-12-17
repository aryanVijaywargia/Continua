package llmtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// EmbedServer is a fake server of embedding models. It answers Ollama's /api/embed and
// OpenAI's /v1/embeddings with the vectors of a function, and counts one token for each
// text.
type EmbedServer struct {
	*httptest.Server
	vector func(text string) []float32

	mu       sync.Mutex
	requests []EmbedRequest
	answer   func(*EmbedRequest) int
}

// EmbedRequest is one request that an EmbedServer got.
type EmbedRequest struct {
	Path          string
	Authorization string
	Model         string   `json:"model"`
	Input         []string `json:"input"`
}

// NewEmbedServer starts a server that gives a text the vector vector(text). It stops at the
// end of the test.
func NewEmbedServer(t testing.TB, vector func(text string) []float32) *EmbedServer {
	t.Helper()
	s := &EmbedServer{vector: vector}
	s.Server = httptest.NewServer(http.HandlerFunc(s.embed))
	t.Cleanup(s.Close)
	return s
}

// Requests returns the requests so far.
func (s *EmbedServer) Requests() []EmbedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]EmbedRequest(nil), s.requests...)
}

// Texts returns the texts of every request so far.
func (s *EmbedServer) Texts() []string {
	var texts []string
	for _, request := range s.Requests() {
		texts = append(texts, request.Input...)
	}
	return texts
}

// Answer makes answer choose the HTTP status of the next answers. It can also block.
func (s *EmbedServer) Answer(answer func(*EmbedRequest) int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = answer
}

func (s *EmbedServer) embed(w http.ResponseWriter, r *http.Request) {
	request := EmbedRequest{Path: r.URL.Path, Authorization: r.Header.Get("Authorization")}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, request)
	answer := s.answer
	s.mu.Unlock()
	if answer != nil {
		if status := answer(&request); status != http.StatusOK {
			http.Error(w, "the fake server answers this status", status)
			return
		}
	}

	vectors := make([][]float32, len(request.Input))
	data := make([]map[string]any, len(request.Input))
	for i, text := range request.Input {
		vectors[i] = s.vector(text)
		data[i] = map[string]any{"index": i, "embedding": vectors[i]}
	}
	// Each API reads its own fields.
	_ = json.NewEncoder(w).Encode(map[string]any{
		"embeddings": vectors, "prompt_eval_count": len(request.Input),
		"data": data, "usage": map[string]int{"prompt_tokens": len(request.Input)},
	})
}
