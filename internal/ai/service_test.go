package ai_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/llm/llmtest"
	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// newService returns a service over a new SQLite store, a mock keychain and, unless env
// names one, a credentials file in a temp directory, with no key in the environment.
func newService(t *testing.T, env config.AIConfig) (*ai.Service, store.Store) {
	t.Helper()
	keyring.MockInit()
	llmtest.ClearKeyEnv(t)
	s, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	env.Enabled = true
	if env.CredentialsFile == "" {
		env.CredentialsFile = filepath.Join(t.TempDir(), "credentials.json")
	}
	return ai.NewService(s, &env), s
}

func ptr[T any](v T) *T { return &v }

// The environment wins over the stored settings, and Update cannot change what it sets.
func TestSettingsTakeTheEnvironmentFirst(t *testing.T) {
	svc, _ := newService(t, config.AIConfig{Provider: "anthropic", Model: "claude-opus-5-5"})
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api03-abcdefgh-wxyz")
	ctx := context.Background()
	project := uuid.New()

	require.NoError(t, svc.Update(ctx, project, ai.Update{Provider: ptr("anthropic"), FastModel: ptr("claude-haiku-5-5")}))
	require.ErrorIs(t, svc.Update(ctx, project, ai.Update{Provider: ptr("openai")}), ai.ErrSetByEnv)
	require.ErrorIs(t, svc.Update(ctx, project, ai.Update{APIKey: ptr("sk-ant-other")}), ai.ErrSetByEnv)

	settings, err := svc.Settings(ctx, project)
	require.NoError(t, err)
	assert.Equal(t, ai.Settings{
		Provider:         "anthropic",
		BaseURL:          "https://api.anthropic.com",
		Model:            "claude-opus-5-5",
		FastModel:        "claude-haiku-5-5",
		FromEnv:          []string{"provider", "model", "api_key"},
		KeySource:        ai.KeyFromEnv,
		KeyLast4:         "wxyz",
		Redact:           true,
		RemoteHost:       "api.anthropic.com",
		ConsentRequired:  true,
		Capabilities:     &ai.Capabilities{Caps: llm.Caps{Tools: true, ParallelTools: true, ContextWindow: 200_000, Cache: true}},
		FastCapabilities: &ai.Capabilities{Caps: llm.Caps{Tools: true, ParallelTools: true, ContextWindow: 200_000, Cache: true}},
		DailyTokenCap:    ai.DefaultDailyTokenCap,
	}, settings)
}

func TestUpdateStoresSettingsKeysConsentAndRedaction(t *testing.T) {
	svc, s := newService(t, config.AIConfig{})
	ctx := context.Background()
	project, other := uuid.New(), uuid.New()

	settings, err := svc.Settings(ctx, project)
	require.NoError(t, err)
	assert.Equal(t, ai.Settings{Redact: true, DailyTokenCap: ai.DefaultDailyTokenCap}, settings, "nothing is configured")

	require.ErrorIs(t, svc.Update(ctx, project, ai.Update{Provider: ptr("acme")}), ai.ErrInvalidSetting)
	require.ErrorIs(t, svc.Update(ctx, project, ai.Update{BaseURL: ptr("openrouter.ai")}), ai.ErrInvalidSetting)
	require.ErrorIs(t, svc.Update(ctx, project, ai.Update{APIKey: ptr("sk-or-v1-0123456789")}), ai.ErrInvalidSetting,
		"a key needs a provider")

	require.NoError(t, svc.Update(ctx, project, ai.Update{
		Provider: ptr("openrouter"), Model: ptr(" anthropic/claude-opus-5.5 "), APIKey: ptr("sk-or-v1-0123456789"), Redact: ptr(false),
	}))
	require.ErrorIs(t, svc.Update(ctx, project, ai.Update{ConsentHost: ptr("api.openai.com")}), ai.ErrInvalidSetting)
	require.NoError(t, svc.Update(ctx, project, ai.Update{ConsentHost: ptr("OpenRouter.ai"), TraceRuns: ptr(true)}))

	settings, err = svc.Settings(ctx, project)
	require.NoError(t, err)
	assert.Equal(t, ai.Settings{
		Provider:      "openrouter",
		BaseURL:       "https://openrouter.ai/api/v1",
		Model:         "anthropic/claude-opus-5.5",
		KeySource:     ai.KeyFromKeychain,
		KeyLast4:      "6789",
		RemoteHost:    "openrouter.ai",
		Capabilities:  &ai.Capabilities{Caps: llm.Caps{Tools: true, ParallelTools: true, ContextWindow: 128_000}},
		DailyTokenCap: ai.DefaultDailyTokenCap,
		TraceRuns:     true,
	}, settings)
	model, err := svc.Model(ctx, project, false)
	require.NoError(t, err)
	assert.True(t, model.TraceRuns)
	require.NoError(t, svc.Update(ctx, project, ai.Update{TraceRuns: ptr(false)}))
	otherSettings, err := svc.Settings(ctx, other)
	require.NoError(t, err)
	assert.False(t, otherSettings.TraceRuns)
	assert.True(t, otherSettings.Redact, "redaction is a per-project flag")
	for id, want := range map[uuid.UUID]bool{project: false, other: true} {
		redacts, err := svc.Redacts(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, want, redacts)
	}

	stored, err := s.AISettings(ctx)
	require.NoError(t, err)
	for _, value := range stored {
		assert.NotContains(t, value, "sk-or-v1", "the key never goes to the database")
	}

	require.NoError(t, svc.Update(ctx, project, ai.Update{APIKey: ptr(""), Model: ptr(""), Redact: ptr(true)}))
	settings, err = svc.Settings(ctx, project)
	require.NoError(t, err)
	assert.Empty(t, settings.KeySource)
	assert.Empty(t, settings.Model)
	assert.True(t, settings.Redact)
}

// A base URL belongs to its provider: a new provider starts at its own default unless
// the same update sets a base URL.
func TestUpdateResetsTheBaseURLOnAProviderChange(t *testing.T) {
	svc, _ := newService(t, config.AIConfig{})
	ctx := context.Background()
	project := uuid.New()
	baseURL := func() string {
		t.Helper()
		settings, err := svc.Settings(ctx, project)
		require.NoError(t, err)
		return settings.BaseURL
	}

	require.NoError(t, svc.Update(ctx, project, ai.Update{Provider: ptr("ollama"), BaseURL: ptr("http://localhost:11434/v1"), Model: ptr("qwen3:8b")}))
	require.NoError(t, svc.Update(ctx, project, ai.Update{Provider: ptr("ollama"), Model: ptr("llama3.2")}))
	assert.Equal(t, "http://localhost:11434/v1", baseURL(), "the same provider keeps its base URL")

	require.NoError(t, svc.Update(ctx, project, ai.Update{Provider: ptr("anthropic")}))
	assert.Equal(t, "https://api.anthropic.com", baseURL())

	require.NoError(t, svc.Update(ctx, project, ai.Update{Provider: ptr("lmstudio"), BaseURL: ptr("http://192.168.1.20:1234/v1")}))
	assert.Equal(t, "http://192.168.1.20:1234/v1", baseURL())
}

// The stored base URL is of the provider that it was saved for. Another provider from the
// environment does not use it, so its key goes to no server of the first one.
func TestAProviderFromTheEnvironmentHasItsOwnBaseURL(t *testing.T) {
	ctx := context.Background()
	project := uuid.New()
	one, two := "https://one.example.com/v1", "https://two.example.com/v1"
	svc, s := newService(t, config.AIConfig{})
	require.NoError(t, svc.Update(ctx, project, ai.Update{Provider: ptr("custom-openai"), BaseURL: &one, Model: ptr("m"), ConsentHost: ptr("one.example.com")}))
	baseURL := func(env config.AIConfig) string {
		t.Helper()
		settings, err := ai.NewService(s, &env).Settings(ctx, project)
		require.NoError(t, err)
		return settings.BaseURL
	}

	const gemini = "https://generativelanguage.googleapis.com/v1beta/openai"
	assert.Equal(t, gemini, baseURL(config.AIConfig{Provider: "gemini"}))
	_, err := ai.NewService(s, &config.AIConfig{Provider: "azure"}).Model(ctx, project, false)
	require.ErrorIs(t, err, ai.ErrNotConfigured)
	require.ErrorContains(t, err, "base URL")

	// Settings from before the record: the base URL is for the provider beside it.
	require.NoError(t, s.PutAISettings(ctx, map[string]string{"base_url_provider": ""}))
	assert.Equal(t, one, baseURL(config.AIConfig{}))
	assert.Equal(t, one, baseURL(config.AIConfig{Provider: "custom-openai"}))
	assert.Equal(t, gemini, baseURL(config.AIConfig{Provider: "gemini"}))

	// A base URL that the user sets for the provider of the environment is for that one.
	require.NoError(t, ai.NewService(s, &config.AIConfig{Provider: "azure"}).Update(ctx, project, ai.Update{BaseURL: &two}))
	assert.Equal(t, two, baseURL(config.AIConfig{Provider: "azure"}))
	assert.Empty(t, baseURL(config.AIConfig{}))

	// While the environment sets the base URL, a new provider still drops the stored one.
	require.NoError(t, svc.Update(ctx, project, ai.Update{BaseURL: &one}))
	require.NoError(t, ai.NewService(s, &config.AIConfig{BaseURL: two}).Update(ctx, project, ai.Update{Provider: ptr("gemini")}))
	assert.Equal(t, gemini, baseURL(config.AIConfig{}))
}

// The key goes first: when neither the keychain nor the file takes it, no other
// setting changes.
func TestUpdateChangesNothingWhenTheKeyFails(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	svc, _ := newService(t, config.AIConfig{CredentialsFile: filepath.Join(blocker, "credentials.json")})
	keyring.MockInitWithError(errors.New("no secret service"))
	t.Cleanup(keyring.MockInit)
	ctx := context.Background()
	project := uuid.New()

	err := svc.Update(ctx, project, ai.Update{Provider: ptr("openai"), Model: ptr("gpt-5.4"), APIKey: ptr("sk-proj-0123456789")})
	require.Error(t, err)

	settings, err := svc.Settings(ctx, project)
	require.NoError(t, err)
	assert.Equal(t, ai.Settings{Redact: true, DailyTokenCap: ai.DefaultDailyTokenCap}, settings)
}

// replay serves one OpenAI chat-completions answer and records the body of each request.
func replay(t *testing.T, status int, body string) (*httptest.Server, <-chan string) {
	t.Helper()
	requests := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		requests <- string(data)
		w.Header().Set("Content-Type", "text/event-stream")
		if status != http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, requests
}

const twoPings = `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ping","arguments":"{\"n\":1}"}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"ping","arguments":"{\"n\":2}"}}]}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`

const textOnly = `data: {"choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"stop"}]}

data: [DONE]

`

func TestTestMeasuresToolUse(t *testing.T) {
	ctx := context.Background()
	project := uuid.New()

	t.Run("two calls in one turn", func(t *testing.T) {
		srv, requests := replay(t, http.StatusOK, twoPings)
		svc, _ := newService(t, config.AIConfig{})
		require.NoError(t, svc.Update(ctx, project, ai.Update{Provider: ptr("ollama"), BaseURL: ptr(srv.URL + "/v1"), Model: ptr("qwen3:8b")}))

		caps, _, err := svc.Test(ctx)
		require.NoError(t, err)
		assert.Contains(t, <-requests, `"name":"ping"`)
		assert.True(t, caps.Tools)
		assert.True(t, caps.ParallelTools)
		assert.WithinDuration(t, time.Now(), caps.TestedAt, time.Minute)

		settings, err := svc.Settings(ctx, project)
		require.NoError(t, err)
		assert.Equal(t, &caps, settings.Capabilities)
		assert.Empty(t, settings.RemoteHost, "a model on this machine needs no consent")

		require.NoError(t, svc.Update(ctx, project, ai.Update{Model: ptr("llama3.2")}))
		settings, err = svc.Settings(ctx, project)
		require.NoError(t, err)
		assert.Equal(t, &ai.Capabilities{Caps: llm.Caps{ContextWindow: 8192}}, settings.Capabilities,
			"a test of another model does not count")
	})

	t.Run("no tool call", func(t *testing.T) {
		srv, _ := replay(t, http.StatusOK, textOnly)
		svc, _ := newService(t, config.AIConfig{Provider: "lmstudio", BaseURL: srv.URL + "/v1", Model: "gemma-3"})

		caps, _, err := svc.Test(ctx)
		require.NoError(t, err)
		assert.False(t, caps.Tools)
		assert.False(t, caps.ParallelTools)
	})

	t.Run("a fast model of its own", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/ps" {
				_, _ = io.WriteString(w, `{"models":[{"name":"qwen3:32b","context_length":32768},{"name":"qwen3:4b","context_length":4096}]}`)
				return
			}
			data, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			if strings.Contains(string(data), "qwen3:4b") {
				_, _ = io.WriteString(w, textOnly)
				return
			}
			_, _ = io.WriteString(w, twoPings)
		}))
		t.Cleanup(srv.Close)
		svc, _ := newService(t, config.AIConfig{})
		require.NoError(t, svc.Update(ctx, project, ai.Update{
			Provider: ptr("ollama"), BaseURL: ptr(srv.URL + "/v1"), Model: ptr("qwen3:32b"), FastModel: ptr("qwen3:4b"),
		}))
		settings, err := svc.Settings(ctx, project)
		require.NoError(t, err)
		assert.Equal(t, &ai.Capabilities{Caps: llm.Caps{ContextWindow: 8192}}, settings.FastCapabilities)

		main, fast, err := svc.Test(ctx)
		require.NoError(t, err)
		require.NotNil(t, fast)
		assert.Equal(t, llm.Caps{Tools: true, ParallelTools: true, ContextWindow: 32768}, main.Caps)
		assert.Equal(t, llm.Caps{ContextWindow: 4096}, fast.Caps)
		settings, err = svc.Settings(ctx, project)
		require.NoError(t, err)
		assert.Equal(t, &main, settings.Capabilities)
		assert.Equal(t, fast, settings.FastCapabilities)

		for useFast, want := range map[bool]llm.Caps{false: main.Caps, true: fast.Caps} {
			model, err := svc.Model(ctx, project, useFast)
			require.NoError(t, err)
			assert.Equal(t, want, model.Capabilities())
		}

		require.NoError(t, svc.Update(ctx, project, ai.Update{Model: ptr("qwen3:4b"), FastModel: ptr("")}))
		settings, err = svc.Settings(ctx, project)
		require.NoError(t, err)
		assert.Equal(t, fast, settings.Capabilities, "the test of the fast model counts for the model too")
		assert.Nil(t, settings.FastCapabilities)
	})

	t.Run("a provider error", func(t *testing.T) {
		srv, _ := replay(t, http.StatusNotFound, `{"error":{"message":"model \"qwen3:32b\" not found"}}`)
		svc, _ := newService(t, config.AIConfig{Provider: "ollama", BaseURL: srv.URL + "/v1", Model: "qwen3:32b"})

		_, _, err := svc.Test(ctx)
		require.ErrorIs(t, err, ai.ErrProvider)
		var apiErr *llm.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusNotFound, apiErr.StatusCode)
	})

	t.Run("no model or no key", func(t *testing.T) {
		svc, _ := newService(t, config.AIConfig{Provider: "ollama"})
		_, _, err := svc.Test(ctx)
		require.ErrorIs(t, err, ai.ErrNotConfigured)

		svc, _ = newService(t, config.AIConfig{Provider: "anthropic", Model: "claude-opus-5-5"})
		_, _, err = svc.Test(ctx)
		require.ErrorIs(t, err, ai.ErrNotConfigured)
	})
}

// A remote host needs the user's consent before Model gives one out and before
// Test sends the key; the fast model serves when one is configured.
func TestModelNeedsConsentForARemoteHost(t *testing.T) {
	ctx := context.Background()
	project := uuid.New()
	svc, _ := newService(t, config.AIConfig{})
	require.NoError(t, svc.Update(ctx, project, ai.Update{Provider: ptr("openai"), Model: ptr("gpt-5.4"), APIKey: ptr("sk-proj-0123456789")}))

	_, err := svc.Model(ctx, project, false)
	var consentErr *ai.ConsentError
	require.ErrorAs(t, err, &consentErr)
	assert.Equal(t, "api.openai.com", consentErr.Host)
	_, _, err = svc.Test(ctx)
	require.ErrorAs(t, err, &consentErr, "a test sends the key, so it needs consent too")

	require.NoError(t, svc.Update(ctx, project, ai.Update{ConsentHost: ptr("api.openai.com")}))
	_, err = svc.Model(ctx, project, false)
	require.NoError(t, err)

	srv, requests := replay(t, http.StatusOK, textOnly)
	require.NoError(t, svc.Update(ctx, project, ai.Update{BaseURL: ptr(srv.URL), FastModel: ptr("gpt-5.4-mini")}))
	model, err := svc.Model(ctx, project, true)
	require.NoError(t, err)
	assert.Equal(t, "openai", model.ProviderName)
	assert.Equal(t, "gpt-5.4-mini", model.Name)
	assert.Empty(t, model.RemoteHost, "the replay server is on this machine")
	assert.True(t, model.Redact)
	assert.Equal(t, int64(ai.DefaultDailyTokenCap), model.DailyTokenCap)
	stream, err := model.Stream(ctx, &llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Parts: []llm.Part{llm.Text{Text: "hi"}}}}})
	require.NoError(t, err)
	for stream.Next() {
	}
	require.NoError(t, stream.Err())
	require.NoError(t, stream.Close())
	assert.Contains(t, <-requests, `"model":"gpt-5.4-mini"`)
}

// A provider without a default endpoint is not configured until the user sets a base URL,
// also with a key, and no request goes out.
func TestAProviderWithoutADefaultNeedsABaseURL(t *testing.T) {
	ctx := context.Background()
	project := uuid.New()
	for _, provider := range []string{"azure", "bedrock", "custom-openai", "custom-anthropic"} {
		t.Run(provider, func(t *testing.T) {
			svc, _ := newService(t, config.AIConfig{})
			t.Setenv("CONTINUA_AI_API_KEY", "test-key-0123456789")
			require.NoError(t, svc.Update(ctx, project, ai.Update{Provider: &provider, Model: ptr("m")}))
			_, err := svc.Model(ctx, project, false)
			require.ErrorIs(t, err, ai.ErrNotConfigured)
			require.ErrorContains(t, err, "base URL")
			_, _, err = svc.Test(ctx)
			require.ErrorIs(t, err, ai.ErrNotConfigured)

			require.NoError(t, svc.Update(ctx, project, ai.Update{BaseURL: ptr("https://models.example.com/v1")}))
			_, err = svc.Model(ctx, project, false)
			var consentErr *ai.ConsentError
			require.ErrorAs(t, err, &consentErr)
			assert.Equal(t, "models.example.com", consentErr.Host)
		})
	}
}

// Each base URL of a custom provider is another server, so the key of one never goes to
// another, not even to one that has the user's consent.
func TestTheKeyOfACustomServerStaysWithItsHost(t *testing.T) {
	ctx := context.Background()
	project := uuid.New()
	svc, _ := newService(t, config.AIConfig{})
	require.ErrorIs(t, svc.Update(ctx, project, ai.Update{Provider: ptr("custom-openai"), APIKey: ptr("key-of-one-0123")}), ai.ErrInvalidSetting,
		"a key needs a base URL")
	require.NoError(t, svc.Update(ctx, project, ai.Update{
		Provider: ptr("custom-openai"), BaseURL: ptr("https://one.example.com/v1"), Model: ptr("m"), APIKey: ptr("key-of-one-0123"),
	}))
	for _, step := range []struct{ baseURL, last4 string }{
		{"https://two.example.com/v1", ""},
		{"https://ONE.example.com/v2", "0123"},
		{"http://one.example.com/v1", ""},
	} {
		require.NoError(t, svc.Update(ctx, project, ai.Update{BaseURL: &step.baseURL}))
		settings, err := svc.Settings(ctx, project)
		require.NoError(t, err)
		assert.Equal(t, step.last4, settings.KeyLast4, step.baseURL)
	}

	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Provider: ptr("custom-openai"), BaseURL: ptr("https://two.example.com/v1")}))
	embedding, err := svc.EmbeddingSettings(ctx, project)
	require.NoError(t, err)
	assert.False(t, embedding.KeySet)
}

// Recheck follows the settings that can stop a run that works already.
func TestRecheckFollowsTheSettings(t *testing.T) {
	ctx := context.Background()
	project := uuid.New()
	svc, s := newService(t, config.AIConfig{Provider: "openai", Model: "m"})
	require.NoError(t, svc.Update(ctx, project, ai.Update{APIKey: ptr("sk-proj-0123456789"), ConsentHost: ptr("api.openai.com")}))
	model, err := svc.Model(ctx, project, false)
	require.NoError(t, err)

	require.NoError(t, svc.Update(ctx, project, ai.Update{DailyTokenCap: ptr(int64(50_000))}))
	require.NoError(t, svc.Recheck(ctx, project, &model))
	assert.Equal(t, int64(50_000), model.DailyTokenCap)

	require.NoError(t, svc.Update(ctx, project, ai.Update{Redact: ptr(false)}))
	require.NoError(t, svc.Recheck(ctx, project, &model))
	assert.False(t, model.Semantic)
	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Enabled: ptr(true), Provider: ptr("ollama")}))
	unredacted, err := svc.Model(ctx, project, false)
	require.NoError(t, err)
	assert.True(t, unredacted.Semantic)
	require.NoError(t, svc.Recheck(ctx, project, &unredacted))
	require.NoError(t, svc.Update(ctx, project, ai.Update{Redact: ptr(true)}))
	require.NoError(t, svc.Recheck(ctx, project, &model))
	require.ErrorContains(t, svc.Recheck(ctx, project, &unredacted), "redaction")

	require.NoError(t, s.PutAISettings(ctx, map[string]string{"consent/api.openai.com": ""}))
	var consentErr *ai.ConsentError
	require.ErrorAs(t, svc.Recheck(ctx, project, &model), &consentErr)
	assert.Equal(t, "api.openai.com", consentErr.Host)
}

// The daily token cap has a default, can be changed, and can be removed with 0.
func TestDailyTokenCap(t *testing.T) {
	ctx := context.Background()
	project := uuid.New()
	svc, _ := newService(t, config.AIConfig{})

	settings, err := svc.Settings(ctx, project)
	require.NoError(t, err)
	assert.Equal(t, int64(ai.DefaultDailyTokenCap), settings.DailyTokenCap)

	require.ErrorIs(t, svc.Update(ctx, project, ai.Update{DailyTokenCap: ptr(int64(-1))}), ai.ErrInvalidSetting)
	for _, dailyCap := range []int64{50_000, 0} {
		require.NoError(t, svc.Update(ctx, project, ai.Update{DailyTokenCap: &dailyCap}))
		settings, err = svc.Settings(ctx, project)
		require.NoError(t, err)
		assert.Equal(t, dailyCap, settings.DailyTokenCap)
	}
}
