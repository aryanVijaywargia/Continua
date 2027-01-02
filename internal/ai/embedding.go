package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// The keys of the ai_settings table for the semantic search. They are apart from those of
// the chat model, because the two often differ: Anthropic has no embedding models.
const (
	settingEmbeddingEnabled  = "embedding_enabled"
	settingEmbeddingProvider = "embedding_provider"
	settingEmbeddingBaseURL  = "embedding_base_url"
	settingEmbeddingModel    = "embedding_model"
)

// ErrSemanticOff is the error of a semantic search before the user turns it on.
var ErrSemanticOff = errors.New("semantic search is off: turn it on in the AI settings")

// EmbeddingSettings are the effective settings of the semantic search, for every project.
type EmbeddingSettings struct {
	Enabled  bool
	Provider string
	// BaseURL and Model are the stored ones, or the provider's defaults, if it has them.
	BaseURL string
	Model   string
	// KeySet reports that the provider has an API key.
	KeySet bool
	// RemoteHost, ConsentRequired and DailyTokenCap are as in Settings. The consent to send
	// data to a host is one for both models.
	RemoteHost      string
	ConsentRequired bool
	DailyTokenCap   int64
	// Spec is the index that a search of the project uses.
	Spec store.VecSpec
}

// EmbeddingUpdate changes the settings of the semantic search. A nil field stays as it is,
// and an empty string sets the provider's default.
type EmbeddingUpdate struct {
	Enabled  *bool
	Provider *string
	BaseURL  *string
	Model    *string
	// APIKey and ConsentHost are as in Update.
	APIKey      *string
	ConsentHost *string
}

// embeddingConfig is the effective setup of the embedding model.
type embeddingConfig struct {
	enabled                  bool
	provider, baseURL, model string
	// sharedKey reports that the model has the server of the chat model, so that
	// CONTINUA_AI_API_KEY is for it too.
	sharedKey bool
	stored    map[string]string
}

func (s *Service) loadEmbedding(ctx context.Context) (embeddingConfig, error) {
	chat, err := s.load(ctx)
	if err != nil {
		return embeddingConfig{}, err
	}
	return effectiveEmbedding(&chat), nil
}

func effectiveEmbedding(chat *modelConfig) embeddingConfig {
	cfg := embeddingConfig{
		enabled:  semanticOn(chat.stored),
		provider: chat.stored[settingEmbeddingProvider],
		baseURL:  chat.stored[settingEmbeddingBaseURL],
		model:    chat.stored[settingEmbeddingModel],
		stored:   chat.stored,
	}
	if spec, err := llm.LookupSpec(cfg.provider); err == nil {
		if cfg.baseURL == "" {
			cfg.baseURL = spec.BaseURL
		}
		if cfg.model == "" {
			cfg.model = spec.EmbeddingModel
		}
	}
	cfg.sharedKey = cfg.provider == chat.provider && cfg.baseURL == chat.baseURL
	return cfg
}

// semanticOn reports that the user turned the semantic search on.
func semanticOn(stored map[string]string) bool { return stored[settingEmbeddingEnabled] == "on" }

func (c *embeddingConfig) consentRequired() bool {
	host := remoteHost(c.baseURL)
	return host != "" && c.stored[consentPrefix+host] == ""
}

func (c *embeddingConfig) spec(projectID uuid.UUID) store.VecSpec {
	return store.VecSpec{Model: c.provider + "/" + c.model, Redacted: redacts(c.stored, projectID)}
}

// EmbeddingSettings returns the effective settings of the semantic search for the project.
func (s *Service) EmbeddingSettings(ctx context.Context, projectID uuid.UUID) (EmbeddingSettings, error) {
	cfg, err := s.loadEmbedding(ctx)
	if err != nil {
		return EmbeddingSettings{}, err
	}
	settings := EmbeddingSettings{
		Enabled: cfg.enabled, Provider: cfg.provider, BaseURL: cfg.baseURL, Model: cfg.model,
		RemoteHost: remoteHost(cfg.baseURL), ConsentRequired: cfg.consentRequired(), Spec: cfg.spec(projectID),
	}
	if settings.DailyTokenCap, err = dailyTokenCap(cfg.stored); err != nil || cfg.provider == "" {
		return settings, err
	}
	_, source, err := s.keys.get(cfg.provider, cfg.baseURL, cfg.sharedKey)
	if err != nil && !errors.Is(err, ErrKeychain) {
		return EmbeddingSettings{}, err
	}
	settings.KeySet = source != ""
	return settings, nil
}

// UpdateEmbedding applies u. Like Update, it checks every field before it changes any.
func (s *Service) UpdateEmbedding(ctx context.Context, u EmbeddingUpdate) error {
	chat, err := s.load(ctx)
	if err != nil {
		return err
	}
	values := map[string]string{}
	set := func(name, value string) {
		values[name] = value
		chat.stored[name] = value
	}
	if u.Provider != nil {
		provider := strings.TrimSpace(*u.Provider)
		if provider != "" {
			spec, err := llm.LookupSpec(provider)
			if err != nil {
				return fmt.Errorf("%w: %w", ErrInvalidSetting, err)
			}
			if !spec.Embeds {
				return fmt.Errorf("%w: %s has no embedding models", ErrInvalidSetting, provider)
			}
		}
		// The base URL and the model belong to their provider.
		if provider != chat.stored[settingEmbeddingProvider] {
			set(settingEmbeddingBaseURL, "")
			set(settingEmbeddingModel, "")
		}
		set(settingEmbeddingProvider, provider)
	}
	if u.BaseURL != nil {
		baseURL := strings.TrimSpace(*u.BaseURL)
		if baseURL != "" {
			if _, err := llm.ParseBaseURL(baseURL); err != nil {
				return fmt.Errorf("%w: %w", ErrInvalidSetting, err)
			}
		}
		set(settingEmbeddingBaseURL, baseURL)
	}
	if u.Model != nil {
		set(settingEmbeddingModel, strings.TrimSpace(*u.Model))
	}
	if u.Enabled != nil {
		set(settingEmbeddingEnabled, "")
		if *u.Enabled {
			set(settingEmbeddingEnabled, "on")
		}
	}
	cfg := effectiveEmbedding(&chat)
	if cfg.enabled && (cfg.provider == "" || cfg.baseURL == "" || cfg.model == "") {
		return fmt.Errorf("%w: semantic search needs a provider, a base URL and a model", ErrInvalidSetting)
	}
	if u.ConsentHost != nil {
		if err := consentTo(*u.ConsentHost, cfg.baseURL, values); err != nil {
			return err
		}
	}
	if u.APIKey != nil {
		if err := s.putKey(ctx, cfg.provider, cfg.baseURL, strings.TrimSpace(*u.APIKey), cfg.sharedKey); err != nil {
			return err
		}
	}
	if err := s.store.PutAISettings(ctx, values); err != nil {
		return fmt.Errorf("store the settings of the semantic search: %w", err)
	}
	return nil
}

// Embedder is the configured embedding model, for the documents and the queries of one
// project.
type Embedder struct {
	llm.Embedder
	// ProviderName and Name are the provider and the model.
	ProviderName string
	Name         string
	// BaseURL is the server of the model.
	BaseURL string
	// Spec is the index that the vectors belong to.
	Spec store.VecSpec
}

// Embedder returns the configured embedding model. It fails with ErrSemanticOff until the
// user turns the semantic search on, and with a *ConsentError until the user agrees to send
// data to the provider's remote host.
func (s *Service) Embedder(ctx context.Context, projectID uuid.UUID) (Embedder, error) {
	cfg, err := s.loadEmbedding(ctx)
	if err != nil {
		return Embedder{}, err
	}
	if !cfg.enabled {
		return Embedder{}, ErrSemanticOff
	}
	if cfg.consentRequired() {
		return Embedder{}, &ConsentError{Host: remoteHost(cfg.baseURL)}
	}
	spec, err := llm.LookupSpec(cfg.provider)
	if err != nil {
		return Embedder{}, err
	}
	if cfg.baseURL == "" {
		return Embedder{}, fmt.Errorf("%w: %s needs a base URL", ErrNotConfigured, cfg.provider)
	}
	key, _, err := s.keys.get(cfg.provider, cfg.baseURL, cfg.sharedKey)
	if err != nil {
		return Embedder{}, err
	}
	if key == "" && spec.KeyEnv != "" {
		return Embedder{}, fmt.Errorf("%w: %s needs an API key", ErrNotConfigured, cfg.provider)
	}
	embedder, err := llm.NewEmbedder(&llm.Config{Provider: cfg.provider, BaseURL: cfg.baseURL, APIKey: key, Model: cfg.model})
	if err != nil {
		return Embedder{}, err
	}
	return Embedder{
		Embedder: embedder, ProviderName: cfg.provider, Name: cfg.model, BaseURL: cfg.baseURL, Spec: cfg.spec(projectID),
	}, nil
}

// CheckEmbed reads the settings again before a request of about tokens tokens to e. It fails
// when the user turned the search off, took the consent back or chose another setup, and
// with ErrDailyCap when the request does not fit in the daily token cap. Unlike Embedder, it
// reads no API key.
func (s *Service) CheckEmbed(ctx context.Context, projectID uuid.UUID, e *Embedder, tokens int64) error {
	cfg, err := s.loadEmbedding(ctx)
	if err != nil {
		return err
	}
	if !cfg.enabled {
		return ErrSemanticOff
	}
	if cfg.consentRequired() {
		return &ConsentError{Host: remoteHost(cfg.baseURL)}
	}
	if cfg.spec(projectID) != e.Spec || cfg.baseURL != e.BaseURL {
		return errors.New("the settings of the semantic search changed: search again")
	}
	limit, err := dailyTokenCap(cfg.stored)
	if err != nil {
		return err
	}
	over, err := OverDailyCap(ctx, s.store, limit, tokens)
	if over {
		return ErrDailyCap
	}
	return err
}

// ErrDailyCap reports that the daily token cap leaves no room for a request.
var ErrDailyCap = errors.New("the daily token cap is used up: raise it in the AI settings, or wait until 00:00 UTC")

// OverDailyCap reports that a request of about tokens tokens, at least one, does not fit in
// limit, the daily token cap of all projects. A limit of 0 means no cap.
func OverDailyCap(ctx context.Context, s store.Store, limit, tokens int64) (bool, error) {
	if limit == 0 {
		return false, nil
	}
	used, err := s.AITokensOn(ctx, Today())
	if err != nil {
		return false, fmt.Errorf("read today's token usage: %w", err)
	}
	return used+max(tokens, 1) > limit, nil
}

// Today returns the UTC day of store.AIUsage.
func Today() string {
	return time.Now().UTC().Format(time.DateOnly)
}
