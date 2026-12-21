package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

// Embedder turns texts into vectors: texts of a like meaning get vectors of a like
// direction. OpenAI's /embeddings and Ollama's /api/embed implement it.
type Embedder interface {
	// Embed returns a vector for each text, all of one dimension. query tells a search
	// query from a document, which some models embed in different ways. An error that the
	// server answers is an *APIError. With the error of an answer that Embed refuses, the
	// Embedding still has the Tokens, because the provider counted them.
	Embed(ctx context.Context, texts []string, query bool) (Embedding, error)
}

// Embedding is the answer to one Embed call.
type Embedding struct {
	// Vectors has nil for a text whose vector has no direction: it is all zeros, or a number
	// is missing.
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
	// maxEmbedAnswer bounds an answer: 64 vectors of 8,192 numbers have about 12 MB.
	maxEmbedAnswer = 32 << 20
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
	if !spec.Embeds {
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
	return &openAIEmbedder{cfg: c, keyHeader: spec.Chat.KeyHeader}, nil
}

// openAIEmbedder calls POST /embeddings of the OpenAI API, which every provider but Ollama
// serves.
type openAIEmbedder struct {
	cfg       Config
	keyHeader string // as in ChatSpec
}

func (e *openAIEmbedder) Embed(ctx context.Context, texts []string, query bool) (Embedding, error) {
	body := map[string]any{"model": e.cfg.Model, "input": withTaskPrefix(e.cfg.Model, texts, query)}
	if strings.Contains(e.cfg.Model, "text-embedding-3-") {
		body["dimensions"] = shortDimensions
	}
	var answer struct {
		Data []struct {
			Index     int    `json:"index"`
			Embedding vector `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	answered, err := postEmbed(ctx, e.cfg.BaseURL+"/embeddings", keyHeader(e.keyHeader, e.cfg.APIKey), body, &answer)
	if err != nil {
		return refusedEmbedding(answered, texts, answer.Usage.PromptTokens), err
	}
	vectors := make([]vector, len(texts))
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
		Embeddings      []vector `json:"embeddings"`
		PromptEvalCount int      `json:"prompt_eval_count"`
	}
	url := strings.TrimSuffix(e.cfg.BaseURL, "/v1") + "/api/embed"
	body := map[string]any{"model": e.cfg.Model, "input": withTaskPrefix(e.cfg.Model, texts, query), "truncate": true}
	answered, err := postEmbed(ctx, url, keyHeader("", e.cfg.APIKey), body, &answer)
	if err != nil {
		return refusedEmbedding(answered, texts, answer.PromptEvalCount), err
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

// vector is a vector in an answer. A null in it counts as 0, which makes it a vector of
// another direction, so a vector with one becomes zeros.
type vector []float32

func (v *vector) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, (*[]float32)(v)); err != nil {
		return err
	}
	if bytes.Contains(data, []byte("null")) {
		clear(*v)
	}
	return nil
}

// checkedEmbedding returns the vectors of texts. It fails when a text has none, or when
// they differ in dimension.
func checkedEmbedding(vectors []vector, texts []string, tokens int) (Embedding, error) {
	if len(vectors) != len(texts) {
		return refusedEmbedding(true, texts, tokens), fmt.Errorf("the server answered %d vectors for %d texts", len(vectors), len(texts))
	}
	checked := make([][]float32, len(vectors))
	for i, v := range vectors {
		if len(v) == 0 || len(v) != len(vectors[0]) {
			return refusedEmbedding(true, texts, tokens), errors.New("the server answered an empty vector or vectors of different sizes")
		}
		if slices.ContainsFunc(v, func(number float32) bool { return number != 0 }) {
			checked[i] = v
		}
	}
	return Embedding{Vectors: checked, Tokens: embedTokens(texts, tokens)}, nil
}

// refusedEmbedding returns what Embed returns with an error. answered reports that the
// server answered vectors, and so counted tokens.
func refusedEmbedding(answered bool, texts []string, tokens int) Embedding {
	if !answered {
		return Embedding{}
	}
	return Embedding{Tokens: embedTokens(texts, tokens)}
}

// embedTokens returns tokens, the count of the server, or an estimate when it is 0.
func embedTokens(texts []string, tokens int) int {
	if tokens > 0 {
		return tokens
	}
	size := 0
	for _, text := range texts {
		size += len(text)
	}
	return int(EmbedTokens(int64(size)))
}

// postEmbed sends body as JSON and decodes the JSON answer. answered reports an answer
// with a 2xx status, also when postEmbed cannot read it.
func postEmbed(ctx context.Context, url string, header http.Header, body, answer any) (answered bool, err error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return false, fmt.Errorf("encode the request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return false, fmt.Errorf("build the request: %w", err)
	}
	req.Header = header
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient().Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return false, apiErrorFrom(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxEmbedAnswer)).Decode(answer); err != nil {
		return true, fmt.Errorf("read the vectors, check the base URL: %w", err)
	}
	return true, nil
}
