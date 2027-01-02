// Package ai holds the model settings of Continua's AI features: the provider and
// models, the API keys, the capabilities a connection test measured, the consent to
// send data to a remote host, and the redaction flag of each project.
//
// Nothing here runs at server start: internal/api builds the Service on the first
// /api/ai request.
package ai

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/signin"
	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// The keys of the ai_settings table.
const (
	settingProvider = "provider"
	settingBaseURL  = "base_url"
	// settingBaseURLProvider holds the provider that the stored base URL is for. Settings
	// from before it have none: their base URL is for the stored provider.
	settingBaseURLProvider = "base_url_provider"
	settingModel           = "model"
	settingFastModel       = "fast_model"
	settingCapabilities    = "capabilities"
	// settingFastCapabilities holds what Test measured for a fast model of its own.
	settingFastCapabilities = "fast_capabilities"
	settingDailyCap         = "daily_token_cap"
	// settingTraceRuns holds "on" when the AI runs leave traces.
	settingTraceRuns = "trace_runs"
	// settingAPIKey names the API key in Settings.FromEnv. The key is never stored in
	// ai_settings.
	settingAPIKey = "api_key"
	// consentPrefix + host holds the time the user agreed to send data to host.
	consentPrefix = "consent/"
	// redactPrefix + project ID holds "off" for a project that turned redaction off.
	redactPrefix = "redact/"
)

// DefaultDailyTokenCap is the daily token cap until the user sets one: the input of five
// Pro runs that use their whole budget (internal/ai/agent).
const DefaultDailyTokenCap = 2_000_000

var (
	// ErrInvalidSetting is the error of an Update with a value that cannot be used.
	ErrInvalidSetting = errors.New("invalid AI setting")
	// ErrSetByEnv is the error of an Update that changes a setting the environment sets.
	ErrSetByEnv = errors.New("the environment sets this AI setting")
	// ErrNotConfigured is the error of a call that needs a model when the settings name
	// no provider, no model or no API key.
	ErrNotConfigured = errors.New("no model is configured")
	// ErrProvider wraps the error of a request that the model provider failed.
	ErrProvider = errors.New("the model provider failed")
)

// ConsentError is the error of Model and Test while the user has not agreed to send
// data to the provider's remote host.
type ConsentError struct {
	Host string
}

func (e *ConsentError) Error() string {
	return fmt.Sprintf("the user has not agreed to send data to %s", e.Host)
}

// Settings are the effective AI settings of a project: each value the environment sets
// wins over the stored one.
type Settings struct {
	Provider string
	// BaseURL is the provider's endpoint: the stored one, or the provider's default. It is
	// empty for a provider without a default until the user sets one.
	BaseURL   string
	Model     string
	FastModel string
	// FromEnv names the settings that the environment sets and Update cannot change:
	// provider, base_url, model, fast_model and api_key.
	FromEnv []string
	// KeySource is where the provider's API key comes from; empty means no key.
	KeySource KeySource
	// KeyLast4 is the end of the API key, for the user to recognize it. It is empty for
	// a key too short to show any of.
	KeyLast4 string
	// Redact reports that the project redacts secrets and personal data before they go
	// to a model. It is on unless the project turned it off.
	Redact bool
	// RemoteHost is the host of the provider when it is not this machine.
	RemoteHost string
	// ConsentRequired reports that the user has not agreed yet to send data to
	// RemoteHost.
	ConsentRequired bool
	// Capabilities are what the model can do; nil without a provider.
	Capabilities *Capabilities
	// FastCapabilities are what the fast model can do; nil unless it is another model.
	FastCapabilities *Capabilities
	// DailyTokenCap is the most input and output tokens that the runs of all projects may
	// use in one UTC day. 0 means no cap.
	DailyTokenCap int64
	// TraceRuns reports that the runs of every project leave traces (agent.TraceProject).
	TraceRuns bool
}

// Capabilities are what a model can do: the provider's defaults until Test measures
// the model at the configured provider and base URL.
type Capabilities struct {
	llm.Caps
	// TestedAt is when Test measured the model; zero means never.
	TestedAt time.Time
}

// Update changes the settings. A nil field stays as it is, and an empty string clears
// the setting.
type Update struct {
	Provider  *string
	BaseURL   *string
	Model     *string
	FastModel *string
	// APIKey stores the API key of the provider; an empty key deletes the stored one.
	APIKey *string
	// Redact turns redaction on or off for the project.
	Redact *bool
	// ConsentHost records the user's agreement to send data to this host, which must be
	// the provider's remote host.
	ConsentHost *string
	// DailyTokenCap sets the daily token cap; 0 removes it.
	DailyTokenCap *int64
	TraceRuns     *bool
}

// Service reads and changes the AI settings, and builds the configured model.
type Service struct {
	store store.Store
	env   config.AIConfig
	keys  *keyStore
	// signIns has the providers that the user signs in to.
	signIns *signIns
}

// NewService returns the service over the settings in s and the environment's env.
func NewService(s store.Store, env *config.AIConfig) *Service {
	return NewServiceWith(s, env, defaultSignInServers())
}

// NewServiceWith is NewService with other sign-in servers, for tests.
func NewServiceWith(s store.Store, env *config.AIConfig, servers SignInServers) *Service {
	keys := newKeyStore(env.CredentialsFile)
	return &Service{store: s, env: *env, keys: keys, signIns: newSignIns(env, servers, keys)}
}

// modelConfig is the effective model setup.
type modelConfig struct {
	provider, baseURL, model, fastModel string
	fromEnv                             []string
	stored                              map[string]string
}

func (s *Service) load(ctx context.Context) (modelConfig, error) {
	stored, err := s.store.AISettings(ctx)
	if err != nil {
		return modelConfig{}, fmt.Errorf("read the AI settings: %w", err)
	}
	return s.effective(stored), nil
}

func (s *Service) effective(stored map[string]string) modelConfig {
	cfg := modelConfig{stored: stored}
	pick := func(name, env string) string {
		if env != "" {
			cfg.fromEnv = append(cfg.fromEnv, name)
			return env
		}
		return stored[name]
	}
	cfg.provider = pick(settingProvider, s.env.Provider)
	if usesPlan(cfg.provider) {
		// The tokens of a sign-in must not go to a server that a setting or a variable names.
		cfg.baseURL = s.planURL(cfg.provider)
	} else {
		cfg.baseURL = pick(settingBaseURL, s.env.BaseURL)
		// The key of a provider must not go to the server of another one. The two differ when
		// the environment sets a provider beside the stored settings of another.
		if s.env.BaseURL == "" && cmp.Or(stored[settingBaseURLProvider], stored[settingProvider]) != cfg.provider {
			cfg.baseURL = ""
		}
	}
	cfg.model = pick(settingModel, s.env.Model)
	cfg.fastModel = pick(settingFastModel, s.env.FastModel)
	if spec, err := llm.LookupSpec(cfg.provider); err == nil && cfg.baseURL == "" {
		cfg.baseURL = spec.BaseURL
	}
	return cfg
}

// ownFastModel reports that the fast model is another one than the model.
func (c *modelConfig) ownFastModel() bool {
	return c.fastModel != "" && c.fastModel != c.model
}

func dailyTokenCap(stored map[string]string) (int64, error) {
	value := stored[settingDailyCap]
	if value == "" {
		return DefaultDailyTokenCap, nil
	}
	tokens, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("the stored %s: %w", settingDailyCap, err)
	}
	return tokens, nil
}

// Redacts reports whether the project redacts secrets and personal data (see
// Settings.Redact). Unlike Settings, it reads no API key, so it never opens the keychain.
func (s *Service) Redacts(ctx context.Context, projectID uuid.UUID) (bool, error) {
	stored, err := s.store.AISettings(ctx)
	if err != nil {
		return false, fmt.Errorf("read the AI settings: %w", err)
	}
	return redacts(stored, projectID), nil
}

func redacts(stored map[string]string, projectID uuid.UUID) bool {
	return stored[redactPrefix+projectID.String()] != "off"
}

func tracesRuns(stored map[string]string) bool {
	return stored[settingTraceRuns] == "on"
}

// Settings returns the effective settings of the project.
func (s *Service) Settings(ctx context.Context, projectID uuid.UUID) (Settings, error) {
	cfg, err := s.load(ctx)
	if err != nil {
		return Settings{}, err
	}
	dailyCap, err := dailyTokenCap(cfg.stored)
	if err != nil {
		return Settings{}, err
	}
	settings := Settings{
		Provider:      cfg.provider,
		BaseURL:       cfg.baseURL,
		Model:         cfg.model,
		FastModel:     cfg.fastModel,
		FromEnv:       cfg.fromEnv,
		Redact:        redacts(cfg.stored, projectID),
		DailyTokenCap: dailyCap,
		TraceRuns:     tracesRuns(cfg.stored),
	}
	if cfg.provider == "" {
		return settings, nil
	}

	if usesPlan(cfg.provider) {
		account, err := s.signIns.plan.Account()
		if err != nil {
			return Settings{}, err
		}
		if account.State == signin.SignedIn || account.State == signin.NoPlan {
			settings.KeySource = KeyFromSignIn
		}
	} else {
		key, source, err := s.keys.get(cfg.provider, cfg.baseURL, true)
		if err != nil && !errors.Is(err, ErrKeychain) {
			return Settings{}, err
		}
		settings.KeySource = source
		settings.KeyLast4 = last4(key)
		if source == KeyFromEnv {
			settings.FromEnv = append(settings.FromEnv, settingAPIKey)
		}
	}
	settings.RemoteHost = remoteHost(cfg.baseURL)
	settings.ConsentRequired = settings.RemoteHost != "" && cfg.stored[consentPrefix+settings.RemoteHost] == ""
	caps := capabilities(&cfg, cfg.model)
	settings.Capabilities = &caps
	if cfg.ownFastModel() {
		fast := capabilities(&cfg, cfg.fastModel)
		settings.FastCapabilities = &fast
	}
	return settings, nil
}

// Update applies u, with the project's redaction flag for projectID. It checks every
// field before it changes any, and it writes the key before the other settings, so a
// key that the keychain and the file both refuse changes nothing.
func (s *Service) Update(ctx context.Context, projectID uuid.UUID, u Update) error {
	cfg, err := s.load(ctx)
	if err != nil {
		return err
	}
	oldProvider := cfg.stored[settingProvider]
	values := map[string]string{}
	fields := []struct {
		name, env string
		value     *string
		check     func(string) error
	}{
		{settingProvider, s.env.Provider, u.Provider, func(v string) error { _, err := llm.LookupSpec(v); return err }},
		{settingBaseURL, s.env.BaseURL, u.BaseURL, func(v string) error { _, err := llm.ParseBaseURL(v); return err }},
		{settingModel, s.env.Model, u.Model, nil},
		{settingFastModel, s.env.FastModel, u.FastModel, nil},
	}
	for _, field := range fields {
		if field.value == nil {
			continue
		}
		value := strings.TrimSpace(*field.value)
		if field.env != "" {
			if value != field.env {
				return fmt.Errorf("%w: %s", ErrSetByEnv, field.name)
			}
			continue
		}
		if value != "" && field.check != nil {
			if err := field.check(value); err != nil {
				return fmt.Errorf("%w: %s: %w", ErrInvalidSetting, field.name, err)
			}
		}
		values[field.name] = value
		cfg.stored[field.name] = value
	}
	// A base URL belongs to its provider, so a new provider starts at its own default.
	if provider, ok := values[settingProvider]; ok && provider != oldProvider {
		if _, ok := values[settingBaseURL]; !ok {
			values[settingBaseURL] = ""
			cfg.stored[settingBaseURL] = ""
		}
	}
	if _, ok := values[settingBaseURL]; ok {
		provider := cmp.Or(s.env.Provider, cfg.stored[settingProvider])
		values[settingBaseURLProvider] = provider
		cfg.stored[settingBaseURLProvider] = provider
	}
	cfg = s.effective(cfg.stored)
	if usesPlan(cfg.provider) && values[settingBaseURL] != "" {
		return fmt.Errorf("%w: base_url: %s has one endpoint", ErrInvalidSetting, cfg.provider)
	}

	if u.ConsentHost != nil {
		if err := consentTo(*u.ConsentHost, cfg.baseURL, values); err != nil {
			return err
		}
	}
	if u.Redact != nil {
		values[redactPrefix+projectID.String()] = ""
		if !*u.Redact {
			values[redactPrefix+projectID.String()] = "off"
		}
	}
	if u.DailyTokenCap != nil {
		if *u.DailyTokenCap < 0 {
			return fmt.Errorf("%w: %s: want 0 or more", ErrInvalidSetting, settingDailyCap)
		}
		values[settingDailyCap] = strconv.FormatInt(*u.DailyTokenCap, 10)
	}
	if u.TraceRuns != nil {
		values[settingTraceRuns] = ""
		if *u.TraceRuns {
			values[settingTraceRuns] = "on"
		}
	}
	if u.APIKey != nil {
		if err := s.putKey(ctx, cfg.provider, cfg.baseURL, strings.TrimSpace(*u.APIKey), true); err != nil {
			return err
		}
	}
	if err := s.store.PutAISettings(ctx, values); err != nil {
		return fmt.Errorf("store the AI settings: %w", err)
	}
	return nil
}

// consentTo adds the user's agreement to send data to host to values. host must be the
// remote host of baseURL.
func consentTo(host, baseURL string, values map[string]string) error {
	host = strings.ToLower(strings.TrimSpace(host))
	if remote := remoteHost(baseURL); host == "" || host != remote {
		return fmt.Errorf("%w: consent_host %q is not the provider's remote host %q", ErrInvalidSetting, host, remote)
	}
	values[consentPrefix+host] = time.Now().UTC().Format(time.RFC3339)
	return nil
}

// putKey stores key as the key of provider at baseURL, or deletes the stored key when key
// is "". shared is as in envKey.
func (s *Service) putKey(ctx context.Context, provider, baseURL, key string, shared bool) error {
	if provider == "" || baseURL == "" {
		return fmt.Errorf("%w: api_key needs a provider and a base URL", ErrInvalidSetting)
	}
	if usesPlan(provider) {
		return fmt.Errorf("%w: %s takes a sign-in and no API key", ErrInvalidSetting, provider)
	}
	if inEnv, variable := envKey(provider, shared); inEnv != "" {
		return fmt.Errorf("%w: %s, with %s", ErrSetByEnv, settingAPIKey, variable)
	}
	if strings.ContainsFunc(key, unicode.IsControl) {
		return fmt.Errorf("%w: api_key has a line break or another control character", ErrInvalidSetting)
	}
	if key == "" {
		return s.keys.delete(ctx, keyEntry(provider, baseURL))
	}
	_, err := s.keys.set(ctx, keyEntry(provider, baseURL), key)
	return err
}

// Model is the configured model, with the settings that a run on it follows.
type Model struct {
	llm.Provider
	// ProviderName and Name are the provider and the model, such as "anthropic".
	ProviderName string
	Name         string
	// RemoteHost is the host of the provider when it is not this machine.
	RemoteHost string
	// Redact, DailyTokenCap and TraceRuns are as in Settings.
	Redact        bool
	DailyTokenCap int64
	TraceRuns     bool
	// Semantic reports that the semantic search is on.
	Semantic bool
}

// Model returns the configured model for a run in the project, or the fast model when
// fast is set and one is configured. It fails with a *ConsentError until the user agrees
// to send data to the provider's remote host.
func (s *Service) Model(ctx context.Context, projectID uuid.UUID, fast bool) (Model, error) {
	cfg, err := s.load(ctx)
	if err != nil {
		return Model{}, err
	}
	name := cfg.model
	if fast && cfg.fastModel != "" {
		name = cfg.fastModel
	}
	provider, err := s.provider(&cfg, name)
	if err != nil {
		return Model{}, err
	}
	dailyCap, err := dailyTokenCap(cfg.stored)
	if err != nil {
		return Model{}, err
	}
	return Model{
		Provider:      provider,
		ProviderName:  cfg.provider,
		Name:          name,
		RemoteHost:    remoteHost(cfg.baseURL),
		Redact:        redacts(cfg.stored, projectID),
		DailyTokenCap: dailyCap,
		TraceRuns:     tracesRuns(cfg.stored),
		Semantic:      semanticOn(cfg.stored),
	}, nil
}

// Recheck reads the settings that can stop a run on m again: it sets DailyTokenCap, and
// it fails with a *ConsentError when the user no longer agrees to send data to
// RemoteHost. It also fails when redaction is on now for the project, but off in m.
func (s *Service) Recheck(ctx context.Context, projectID uuid.UUID, m *Model) error {
	cfg, err := s.load(ctx)
	if err != nil {
		return err
	}
	if m.RemoteHost != "" && cfg.stored[consentPrefix+m.RemoteHost] == "" {
		return &ConsentError{Host: m.RemoteHost}
	}
	if !m.Redact && redacts(cfg.stored, projectID) {
		return errors.New("redaction is on now, and this run sends its data unredacted: ask again")
	}
	m.DailyTokenCap, err = dailyTokenCap(cfg.stored)
	return err
}

// newProvider builds a model. Only the aifake build tag replaces it (fake_model.go).
var newProvider = llm.New

// provider builds the model of cfg. It fails with a *ConsentError while the user has not
// agreed to send data, and the key, to the remote host of cfg.
func (s *Service) provider(cfg *modelConfig, name string) (llm.Provider, error) {
	if cfg.provider == "" || name == "" {
		return nil, ErrNotConfigured
	}
	if cfg.baseURL == "" {
		return nil, fmt.Errorf("%w: %s needs a base URL", ErrNotConfigured, cfg.provider)
	}
	spec, err := llm.LookupSpec(cfg.provider)
	if err != nil {
		return nil, err
	}
	model := llm.Config{Provider: cfg.provider, BaseURL: cfg.baseURL, Model: name, Caps: capabilities(cfg, name).Caps}
	plan := spec.SignIn == llm.SignInPlan
	if plan {
		account, err := s.signIns.plan.Account()
		if err != nil {
			return nil, err
		}
		if account.State == signin.SignedOut || account.State == signin.Expired {
			return nil, fmt.Errorf("%w: %w", ErrNotConfigured, signin.ErrNoSession)
		}
	} else {
		if model.APIKey, _, err = s.keys.get(cfg.provider, cfg.baseURL, true); err != nil {
			return nil, err
		}
		if model.APIKey == "" && spec.KeyEnv != "" {
			return nil, fmt.Errorf("%w: %s needs an API key", ErrNotConfigured, cfg.provider)
		}
	}
	if host := remoteHost(cfg.baseURL); host != "" && cfg.stored[consentPrefix+host] == "" {
		return nil, &ConsentError{Host: host}
	}
	if plan {
		return &planProvider{cfg: model, session: s.signIns.plan}, nil
	}
	return newProvider(&model)
}

// testTimeout leaves room for a local model that has to load before it answers, which
// can take a minute on a laptop.
const testTimeout = 2 * time.Minute

// windowTimeout bounds the question for the context window, which a server answers from
// its memory.
const windowTimeout = 5 * time.Second

// MaxTestTime is the longest time that Test takes: two models, each with its window.
const MaxTestTime = 2 * (testTimeout + windowTimeout)

// testRequest asks for two calls of the ping tool in one turn: one call shows that the
// model uses tools, two that it calls them in parallel.
var testRequest = llm.Request{
	System: "You are checking a connection. Answer only with tool calls.",
	Messages: []llm.Message{{Role: llm.RoleUser, Parts: []llm.Part{llm.Text{
		Text: "Call the ping tool twice in this reply, once with n=1 and once with n=2.",
	}}}},
	Tools: []llm.Tool{{
		Name:        "ping",
		Description: "Answers pong.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`),
	}},
	MaxTokens: 4096,
}

// Test sends one small request to the configured model, and one to the fast model when it
// is another one, and stores what it measured for each: whether the model calls tools, and
// in parallel, and the context window of a local model. fast is nil without a fast model
// of its own. The requests hold no user data, but they carry the API key, so a remote host
// needs consent as for Model.
func (s *Service) Test(ctx context.Context) (main Capabilities, fast *Capabilities, err error) {
	cfg, err := s.load(ctx)
	if err != nil {
		return Capabilities{}, nil, err
	}
	main, err = s.measure(ctx, &cfg, cfg.model, settingCapabilities)
	if err != nil || !cfg.ownFastModel() {
		return main, nil, err
	}
	caps, err := s.measure(ctx, &cfg, cfg.fastModel, settingFastCapabilities)
	if err != nil {
		return Capabilities{}, nil, fmt.Errorf("the fast model %s: %w", cfg.fastModel, err)
	}
	return main, &caps, nil
}

// measure tests one model of cfg and stores the result as setting.
func (s *Service) measure(ctx context.Context, cfg *modelConfig, model, setting string) (Capabilities, error) {
	provider, err := s.provider(cfg, model)
	if err != nil {
		return Capabilities{}, err
	}
	calls, err := pings(ctx, provider)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %w", ErrProvider, err)
	}

	tested := measured{
		Provider:      cfg.provider,
		BaseURL:       cfg.baseURL,
		Model:         model,
		Tools:         calls > 0,
		ParallelTools: calls > 1,
		TestedAt:      time.Now().UTC(),
	}
	if server, ok := provider.(interface {
		LoadedWindow(ctx context.Context) (int, error)
	}); ok {
		// An older server lacks the path. The default window stays then.
		windowCtx, cancel := context.WithTimeout(ctx, windowTimeout)
		defer cancel()
		if tested.ContextWindow, err = server.LoadedWindow(windowCtx); err != nil {
			slog.WarnContext(ctx, "read the context window of the model", "provider", cfg.provider, "model", model, "err", err)
		}
	}
	data, err := json.Marshal(tested)
	if err != nil {
		return Capabilities{}, err
	}
	if err := s.store.PutAISettings(ctx, map[string]string{setting: string(data)}); err != nil {
		return Capabilities{}, fmt.Errorf("store the measured capabilities: %w", err)
	}
	cfg.stored[setting] = string(data)
	return capabilities(cfg, model), nil
}

// pings sends the test request to the model and returns its calls of the ping tool.
func pings(ctx context.Context, provider llm.Provider) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	stream, err := provider.Stream(ctx, &testRequest)
	if err != nil {
		return 0, err
	}
	defer stream.Close()
	calls := 0
	for stream.Next() {
		if event := stream.Event(); event.Type == llm.EventToolCall && event.ToolCall.Name == "ping" {
			calls++
		}
	}
	return calls, stream.Err()
}

// measured is what Test stored, for the provider, base URL and model it tested.
type measured struct {
	Provider      string `json:"provider"`
	BaseURL       string `json:"base_url"`
	Model         string `json:"model"`
	Tools         bool   `json:"tools"`
	ParallelTools bool   `json:"parallel_tools"`
	// ContextWindow is 0 when the server does not report one.
	ContextWindow int       `json:"context_window,omitempty"`
	TestedAt      time.Time `json:"tested_at"`
}

// capabilities returns the provider's defaults, with what Test measured when it tested
// model with this provider and base URL, as the main or as the fast model.
func capabilities(cfg *modelConfig, model string) Capabilities {
	spec, err := llm.LookupSpec(cfg.provider)
	if err != nil {
		return Capabilities{}
	}
	caps := Capabilities{Caps: spec.Caps}
	for _, setting := range []string{settingCapabilities, settingFastCapabilities} {
		var tested measured
		if json.Unmarshal([]byte(cfg.stored[setting]), &tested) != nil ||
			tested.Provider != cfg.provider || tested.BaseURL != cfg.baseURL || tested.Model != model || tested.TestedAt.Before(caps.TestedAt) {
			continue
		}
		caps.Tools = tested.Tools
		caps.ParallelTools = tested.ParallelTools
		caps.ContextWindow = cmp.Or(tested.ContextWindow, spec.Caps.ContextWindow)
		caps.TestedAt = tested.TestedAt
	}
	return caps
}

// remoteHost returns the host of baseURL, or "" when it is this machine.
func remoteHost(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" || config.IsLoopbackHost(u.Hostname()) {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
