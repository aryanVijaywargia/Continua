package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const (
	// maxJSONBody bounds how much of an answer getJSON reads.
	maxJSONBody = 4 << 20
	// minWindow and maxWindow bound a context window that can be true.
	minWindow = 1 << 10
	maxWindow = 1 << 24
)

// LoadedWindow returns the context window, in tokens, with which a local server runs the
// model, or 0 when the server does not say. Call it after a turn, which loads the model.
func (p *openAIProvider) LoadedWindow(ctx context.Context) (int, error) {
	window, err := p.loadedWindow(ctx)
	if err != nil || window < minWindow || window > maxWindow {
		return 0, err
	}
	return window, nil
}

// loadedWindow returns what the server says. The Chat Completions API has no field for the
// window, so each server has its own path.
func (p *openAIProvider) loadedWindow(ctx context.Context) (int, error) {
	switch p.cfg.Provider {
	case "ollama":
		var loaded struct {
			Models []struct {
				Name          string `json:"name"`
				ContextLength int    `json:"context_length"`
			} `json:"models"`
		}
		if err := p.getJSON(ctx, "/api/ps", &loaded); err != nil {
			return 0, err
		}
		for _, model := range loaded.Models {
			// Ollama adds the tag when the name has none.
			if model.Name == p.cfg.Model || model.Name == p.cfg.Model+":latest" {
				return model.ContextLength, nil
			}
		}
	case "lmstudio":
		var known struct {
			Models []struct {
				Key       string `json:"key"`
				Instances []struct {
					ID     string `json:"id"`
					Config struct {
						ContextLength int `json:"context_length"`
					} `json:"config"`
				} `json:"loaded_instances"`
			} `json:"models"`
		}
		if err := p.getJSON(ctx, "/api/v1/models", &known); err != nil {
			return 0, err
		}
		var windows []int
		for _, model := range known.Models {
			for _, instance := range model.Instances {
				if instance.ID == p.cfg.Model {
					return instance.Config.ContextLength, nil
				}
				if model.Key == p.cfg.Model {
					windows = append(windows, instance.Config.ContextLength)
				}
			}
		}
		if len(windows) > 0 {
			return slices.Min(windows), nil
		}
	case "llamacpp":
		var props struct {
			Settings struct {
				ContextLength int `json:"n_ctx"`
			} `json:"default_generation_settings"`
		}
		// A server with several models needs the name, and one with one model ignores it.
		err := p.getJSON(ctx, "/props?"+url.Values{"model": {p.cfg.Model}}.Encode(), &props)
		return props.Settings.ContextLength, err
	}
	return 0, nil
}

// getJSON reads path of the server, which is beside the /v1 of the base URL.
func (p *openAIProvider) getJSON(ctx context.Context, path string, into any) error {
	return getJSON(ctx, strings.TrimSuffix(p.cfg.BaseURL, "/v1")+path, p.cfg.APIKey, into)
}

// getJSON reads the JSON at address, with key as a bearer token unless it is "".
func getJSON(ctx context.Context, address, key string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return fmt.Errorf("build the request: %w", err)
	}
	req.Header = keyHeader("", key)
	resp, err := httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return apiErrorFrom(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBody)).Decode(into); err != nil {
		return fmt.Errorf("read the answer of %s: %w", req.URL.Path, err)
	}
	return nil
}
