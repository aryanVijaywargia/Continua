package llm

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each local server says on its own path which context window the model runs with.
func TestLoadedWindow(t *testing.T) {
	t.Parallel()
	const lmStudio = `{"models":[
		{"key":"other","loaded_instances":[{"id":"other","config":{"context_length":2048}}]},
		{"key":"qwen","loaded_instances":[{"id":"qwen","config":{"context_length":32768}},{"id":"qwen:2","config":{"context_length":4096}}]},
		{"key":"gemma","max_context_length":131072,"loaded_instances":[{"id":"g1","config":{"context_length":9000}},{"id":"g2","config":{"context_length":8000}}]},
		{"key":"cold","max_context_length":131072,"loaded_instances":[]}]}`
	for _, tc := range []struct {
		name, provider, model, path, body string
		want                              int
	}{
		{"ollama", "ollama", "qwen3:8b", "/api/ps", `{"models":[{"name":"other:8b","context_length":2048},{"name":"qwen3:8b","context_length":4096}]}`, 4096},
		{"ollama without a tag", "ollama", "qwen3", "/api/ps", `{"models":[{"name":"qwen3:latest","context_length":32768}]}`, 32768},
		{"ollama does not have it loaded", "ollama", "qwen3", "/api/ps", `{"models":[]}`, 0},
		{"lmstudio", "lmstudio", "qwen", "/api/v1/models", lmStudio, 32768},
		{"lmstudio, a second instance", "lmstudio", "qwen:2", "/api/v1/models", lmStudio, 4096},
		{"lmstudio, the smallest instance", "lmstudio", "gemma", "/api/v1/models", lmStudio, 8000},
		{"lmstudio does not have it loaded", "lmstudio", "cold", "/api/v1/models", lmStudio, 0},
		{"llamacpp", "llamacpp", "any", "/props", `{"default_generation_settings":{"n_ctx":16384}}`, 16384},
		{"llamacpp without a window", "llamacpp", "any", "/props", `{"default_generation_settings":{"n_ctx":0}}`, 0},
		{"a window too small to be true", "ollama", "m", "/api/ps", `{"models":[{"name":"m:latest","context_length":1}]}`, 0},
		{"a window too large to be true", "ollama", "m", "/api/ps", `{"models":[{"name":"m:latest","context_length":1000000000000}]}`, 0},
		{"openrouter is not asked", "openrouter", "any", "none", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.path, r.URL.Path)
				if tc.provider == "llamacpp" {
					assert.Equal(t, tc.model, r.URL.Query().Get("model"))
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(server.Close)
			provider, err := New(&Config{Provider: tc.provider, BaseURL: server.URL + "/v1", Model: tc.model})
			require.NoError(t, err)
			window, err := provider.(*openAIProvider).LoadedWindow(t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, window)
		})
	}
}

func TestLoadedWindowOfAServerWithoutThePath(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	provider, err := New(&Config{Provider: "llamacpp", BaseURL: server.URL + "/v1", Model: "m"})
	require.NoError(t, err)
	_, err = provider.(*openAIProvider).LoadedWindow(t.Context())
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.StatusCode)
}
