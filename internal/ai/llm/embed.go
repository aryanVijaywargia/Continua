package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Embedder turns texts into vectors: texts of a like meaning get vectors of a like
// direction. OpenAI's /embeddings and Ollama's /api/embed implement it.
type Embedder interface {
	// Embed returns a vector for each text, all of one dimension. query tells a search
	// query from a document, which some models embed in different ways. An error that the
	// server answers is an *APIError.
	Embed(ctx context.Context, texts []string, query bool) (Embedding, error)
}

// Embedding is the answer to one Embed call.
type Embedding struct {
	Vectors [][]float32
	// Tokens is the number of input tokens; an estimate when the server reports none.
	Tokens int
}

const (
	// shortDimensions is the dimension that the text-embedding-3 models are asked for:
	// two such vectors fit in one page of the database, where one of the default 1,536
	// numbers takes two pages. OpenAI made these models to be shortened this way.
	shortDimensions = 500
	// embedBytesPerToken estimates the tokens of a text.
	embedBytesPerToken = 4
)

// EmbedTokens estimates the tokens of textBytes bytes of text.
func EmbedTokens(textBytes int64) int64 {
	return (textBytes + embedBytesPerToken - 1) / embedBytesPerToken
}

// NewEmbedder returns the embedder of the provider and the model that cfg selects.
func NewEmbedder(cfg *Config) (Embedder, error) {
	spec, err := LookupSpec(cfg.Provider)
	if err != nil {
		return nil, err
	}
	if !spec.Embeds() {
		return nil, fmt.Errorf("%s has no embedding models", spec.Name)
	}
	if cfg.Model == "" {
		return nil, errors.New("no embedding model is set")
	}
	if _, err := ParseBaseURL(cfg.BaseURL); err != nil {
		return nil, err
	}
	c := *cfg
	c.BaseURL = strings.TrimSuffix(c.BaseURL, "/")
	if spec.Name == "ollama" {
		return &ollamaEmbedder{cfg: c}, nil
	}
	return &openAIEmbedder{cfg: c}, nil
}

// openAIEmbedder calls POST /embeddings of the OpenAI API, which OpenRouter, LM Studio and
// llama.cpp server have too.
type openAIEmbedder struct{ cfg Config }

func (e *openAIEmbedder) Embed(ctx context.Context, texts []string, query bool) (Embedding, error) {
	body := map[string]any{"model": e.cfg.Model, "input": withTaskPrefix(e.cfg.Model, texts, query)}
	if strings.Contains(e.cfg.Model, "text-embedding-3-") {
		body["dimensions"] = shortDimensions
	}
	var answer struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := postEmbed(ctx, e.cfg.BaseURL+"/embeddings", e.cfg.APIKey, body, &answer); err != nil {
		return Embedding{}, err
	}
	vectors := make([][]float32, len(texts))
	for _, item := range answer.Data {
		if item.Index >= 0 && item.Index < len(vectors) {
			vectors[item.Index] = item.Embedding
		}
	}
	return checkedEmbedding(vectors, texts, answer.Usage.PromptTokens)
}

// ollamaEmbedder calls POST /api/embed. Unlike Ollama's /v1/embeddings, it cuts a text that
// is longer than the context of the model.
type ollamaEmbedder struct{ cfg Config }

func (e *ollamaEmbedder) Embed(ctx context.Context, texts []string, query bool) (Embedding, error) {
	var answer struct {
		Embeddings      [][]float32 `json:"embeddings"`
		PromptEvalCount int         `json:"prompt_eval_count"`
	}
	url := strings.TrimSuffix(e.cfg.BaseURL, "/v1") + "/api/embed"
	body := map[string]any{"model": e.cfg.Model, "input": withTaskPrefix(e.cfg.Model, texts, query), "truncate": true}
	if err := postEmbed(ctx, url, e.cfg.APIKey, body, &answer); err != nil {
		return Embedding{}, err
	}
	return checkedEmbedding(answer.Embeddings, texts, answer.PromptEvalCount)
}

// withTaskPrefix adds the prefix that the nomic-embed-text models were trained with.
func withTaskPrefix(model string, texts []string, query bool) []string {
	if !strings.Contains(model, "nomic-embed-text") {
		return texts
	}
	prefix := "search_document: "
	if query {
		prefix = "search_query: "
	}
	prefixed := make([]string, len(texts))
	for i, text := range texts {
		prefixed[i] = prefix + text
	}
	return prefixed
}

// checkedEmbedding returns the vectors of texts. It fails when a text has none, or when
// they differ in dimension.
func checkedEmbedding(vectors [][]float32, texts []string, tokens int) (Embedding, error) {
	if len(vectors) != len(texts) {
		return Embedding{}, fmt.Errorf("the server answered %d vectors for %d texts", len(vectors), len(texts))
	}
	size := 0
	for i := range vectors {
		if len(vectors[i]) == 0 || len(vectors[i]) != len(vectors[0]) {
			return Embedding{}, errors.New("the server answered an empty vector or vectors of different sizes")
		}
		size += len(texts[i])
	}
	if tokens == 0 {
		tokens = int(EmbedTokens(int64(size)))
	}
	return Embedding{Vectors: vectors, Tokens: tokens}, nil
}

// postEmbed sends body as JSON and decodes the JSON answer.
func postEmbed(ctx context.Context, url, apiKey string, body, answer any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode the request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return apiErrorFrom(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(answer); err != nil {
		return fmt.Errorf("read the vectors, check the base URL: %w", err)
	}
	return nil
}
