package llm_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

func TestEmbed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, provider, path, model, answer string
		query                               bool
		wantBody                            string
		want                                llm.Embedding
		wantErr                             string
	}{
		{
			name: "OpenAI answers out of order", provider: "openai", path: "/v1", model: "text-embedding-3-small",
			answer:   `{"data":[{"index":1,"embedding":[0,1]},{"index":0,"embedding":[1,0]}],"usage":{"prompt_tokens":7}}`,
			wantBody: `POST /v1/embeddings Bearer key {"dimensions":500,"input":["a","bcdefg"],"model":"text-embedding-3-small"}`,
			want:     llm.Embedding{Vectors: [][]float32{{1, 0}, {0, 1}}, Tokens: 7},
		},
		{
			name: "a local server without usage", provider: "llamacpp", path: "/v1/", model: "bge-m3",
			answer:   `{"data":[{"index":0,"embedding":[1]},{"index":1,"embedding":[2]}]}`,
			wantBody: `POST /v1/embeddings Bearer key {"input":["a","bcdefg"],"model":"bge-m3"}`,
			want:     llm.Embedding{Vectors: [][]float32{{1}, {2}}, Tokens: 2},
		},
		{
			name: "Ollama", provider: "ollama", path: "/v1", model: "nomic-embed-text", query: true,
			answer:   `{"embeddings":[[1,0],[0,1]],"prompt_eval_count":9}`,
			wantBody: `POST /api/embed Bearer key {"input":["search_query: a","search_query: bcdefg"],"model":"nomic-embed-text","truncate":true}`,
			want:     llm.Embedding{Vectors: [][]float32{{1, 0}, {0, 1}}, Tokens: 9},
		},
		{
			name: "Azure takes the key in a header of its own", provider: "azure", path: "/openai/v1", model: "my-embeddings",
			answer:   `{"data":[{"index":0,"embedding":[1]},{"index":1,"embedding":[2]}],"usage":{"prompt_tokens":7}}`,
			wantBody: `POST /openai/v1/embeddings key {"input":["a","bcdefg"],"model":"my-embeddings"}`,
			want:     llm.Embedding{Vectors: [][]float32{{1}, {2}}, Tokens: 7},
		},
		{
			name: "a vector is missing", provider: "openai", path: "/v1", model: "m",
			answer: `{"data":[{"index":0,"embedding":[1]}],"usage":{"prompt_tokens":7}}`, wantErr: "empty vector",
			want: llm.Embedding{Tokens: 7},
		},
		{
			name: "the vectors differ in size", provider: "ollama", path: "", model: "m",
			answer: `{"embeddings":[[1],[1,2]]}`, wantErr: "different sizes", want: llm.Embedding{Tokens: 2},
		},
		{
			name: "vectors without a direction", provider: "ollama", path: "", model: "m",
			answer:   `{"embeddings":[[0,0],[1,null]],"prompt_eval_count":3}`,
			wantBody: `POST /api/embed Bearer key {"input":["a","bcdefg"],"model":"m","truncate":true}`,
			want:     llm.Embedding{Vectors: [][]float32{nil, nil}, Tokens: 3},
		},
		{
			name: "a number over the range", provider: "ollama", path: "", model: "m",
			answer: `{"embeddings":[[1e39],[1]],"prompt_eval_count":3}`, wantErr: "read the vectors", want: llm.Embedding{Tokens: 2},
		},
		{
			name: "an answer without an end", provider: "ollama", path: "", model: "m",
			answer: `{"embeddings":[[` + strings.Repeat("1,", 20<<20), wantErr: "read the vectors", want: llm.Embedding{Tokens: 2},
		},
		{
			name: "a page in place of an API", provider: "openai", path: "", model: "m", answer: `<html>`, wantErr: "check the base URL",
			want: llm.Embedding{Tokens: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				sorted, err := json.Marshal(body)
				assert.NoError(t, err)
				got = r.Method + " " + r.URL.Path + " " + r.Header.Get("Authorization") + r.Header.Get("api-key") + " " + string(sorted)
				_, _ = w.Write([]byte(tt.answer))
			}))
			defer server.Close()
			embedder, err := llm.NewEmbedder(&llm.Config{Provider: tt.provider, BaseURL: server.URL + tt.path, APIKey: "key", Model: tt.model})
			require.NoError(t, err)

			embedding, err := embedder.Embed(context.Background(), []string{"a", "bcdefg"}, tt.query)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Equal(t, tt.want, embedding, "the provider counted the tokens of the refused answer")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, embedding)
			assert.Equal(t, tt.wantBody, got)
		})
	}
}

func TestEmbedReturnsTheServersError(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"slow down"}`))
	}))
	defer server.Close()
	embedder, err := llm.NewEmbedder(&llm.Config{Provider: "ollama", BaseURL: server.URL, Model: "x"})
	require.NoError(t, err)
	embedding, err := embedder.Embed(context.Background(), []string{"a"}, false)
	assert.Zero(t, embedding)
	var apiErr *llm.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, llm.APIError{StatusCode: 429, Message: "slow down", RetryAfter: 30 * time.Second}, *apiErr)
}

func TestNewEmbedderRefusesAProviderWithoutEmbeddings(t *testing.T) {
	t.Parallel()
	_, err := llm.NewEmbedder(&llm.Config{Provider: "anthropic", BaseURL: "https://api.anthropic.com", Model: "m"})
	require.ErrorContains(t, err, "no embedding models")
}
