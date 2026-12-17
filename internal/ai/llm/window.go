package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

// maxWindowBody bounds how much of the answer LoadedWindow reads.
const maxWindowBody = 4 << 20

// LoadedWindow returns the context window, in tokens, with which a local server runs the
// model, or 0 when the server does not say. Call it after a turn, which loads the model.
// The Chat Completions API has no field for the window, so each server has its own path.
func (p *openAIProvider) LoadedWindow(ctx context.Context) (int, error) {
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
		err := p.getJSON(ctx, "/props", &props)
		return props.Settings.ContextLength, err
	}
	return 0, nil
}

// getJSON reads path of the server, which is beside the /v1 of the base URL.
func (p *openAIProvider) getJSON(ctx context.Context, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(p.cfg.BaseURL, "/v1")+path, http.NoBody)
	if err != nil {
		return fmt.Errorf("build the request: %w", err)
	}
	if p.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	}
	resp, err := httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return apiErrorFrom(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxWindowBody)).Decode(into); err != nil {
		return fmt.Errorf("read the answer of %s: %w", path, err)
	}
	return nil
}
