package ai_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/config"
)

func providerKeys(t *testing.T, svc *ai.Service) []ai.ProviderKey {
	t.Helper()
	keys, err := svc.ProviderKeys(context.Background())
	require.NoError(t, err)
	return keys
}

// The keys of all providers are in one list, whichever provider is selected.
func TestProviderKeys(t *testing.T) {
	svc, s := newService(t, config.AIConfig{})
	ctx := context.Background()
	assert.Empty(t, providerKeys(t, svc))

	require.NoError(t, svc.SetProviderKey(ctx, "mistral", "", " mistral-0123456789 "))
	require.NoError(t, svc.SetProviderKey(ctx, "azure", "https://Two.openai.azure.com/openai/v1", "azure-key-of-two"))
	require.NoError(t, svc.SetProviderKey(ctx, "azure", "https://one.openai.azure.com/openai/v1", "azure-key-of-one"))
	t.Setenv("GROQ_API_KEY", "gsk-0123456789")
	keys := []ai.ProviderKey{
		{Provider: "mistral", Source: ai.KeyFromKeychain, Last4: "6789"},
		{Provider: "groq", Source: ai.KeyFromEnv, EnvVar: "GROQ_API_KEY", Last4: "6789"},
		{Provider: "azure", Server: "https://one.openai.azure.com", Source: ai.KeyFromKeychain, Last4: "-one"},
		{Provider: "azure", Server: "https://two.openai.azure.com", Source: ai.KeyFromKeychain, Last4: "-two"},
	}
	assert.Equal(t, keys, providerKeys(t, svc))

	// A provider in use has a row also without a key.
	require.NoError(t, svc.Update(ctx, uuid.New(), ai.Update{Provider: ptr("anthropic")}))
	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{
		Enabled: ptr(true), Provider: ptr("azure"), BaseURL: ptr("https://two.openai.azure.com/openai/v1"), Model: ptr("m"),
	}))
	keys[3].Semantic = true
	assert.Equal(t, append([]ai.ProviderKey{{Provider: "anthropic", Chat: true}}, keys...), providerKeys(t, svc))

	// A variable of the provider hides the stored keys, and serves each server.
	t.Setenv("AZURE_OPENAI_API_KEY", "azure-key-of-env")
	require.ErrorIs(t, svc.SetProviderKey(ctx, "azure", "https://one.openai.azure.com", "other"), ai.ErrSetByEnv)
	assert.Equal(t, ai.ProviderKey{
		Provider: "azure", Source: ai.KeyFromEnv, EnvVar: "AZURE_OPENAI_API_KEY", Last4: "-env", Semantic: true,
	}, providerKeys(t, svc)[3])

	stored, err := s.AISettings(ctx)
	require.NoError(t, err)
	for name, value := range stored {
		assert.NotContains(t, name+value, "one.openai.azure.com", "the list is not in the database")
	}

	require.NoError(t, svc.SetProviderKey(ctx, "mistral", "", ""))
	assert.Equal(t, "groq", providerKeys(t, svc)[1].Provider)
}

// CONTINUA_AI_API_KEY is a key of the chat model only: its provider can have another one.
func TestProviderKeysShowTheKeyOfTheChatModel(t *testing.T) {
	svc, _ := newService(t, config.AIConfig{Provider: "openai", BaseURL: "https://proxy.example.com/v1"})
	t.Setenv("CONTINUA_AI_API_KEY", "sk-of-the-chat-model")
	ctx := context.Background()
	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Enabled: ptr(true), Provider: ptr("openai")}))
	chat := ai.ProviderKey{Provider: "openai", Source: ai.KeyFromEnv, EnvVar: "CONTINUA_AI_API_KEY", Last4: "odel", Chat: true}
	assert.ElementsMatch(t, []ai.ProviderKey{chat, {Provider: "openai", Semantic: true}}, providerKeys(t, svc))

	require.NoError(t, svc.SetProviderKey(ctx, "openai", "", "sk-of-the-search"))
	assert.ElementsMatch(t, []ai.ProviderKey{
		chat, {Provider: "openai", Source: ai.KeyFromKeychain, Last4: "arch", Semantic: true},
	}, providerKeys(t, svc))

	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{BaseURL: ptr("https://proxy.example.com/v1")}))
	chat.Semantic = true
	assert.Contains(t, providerKeys(t, svc), chat, "the search has the server of the chat model")
}

func TestSetProviderKeyRefuses(t *testing.T) {
	svc, _ := newService(t, config.AIConfig{})
	for name, tt := range map[string]struct{ provider, baseURL, key string }{
		"unknown provider":                   {"acme", "", "sk-0123456789"},
		"a server is missing":                {"azure", "", "sk-0123456789"},
		"not a URL":                          {"custom-openai", "models.example.com", "sk-0123456789"},
		"a server of a provider without one": {"openai", "https://example.com/v1", "sk-0123456789"},
		"a line break in the key":            {"openai", "", "sk-01234\n56789"},
	} {
		t.Run(name, func(t *testing.T) {
			err := svc.SetProviderKey(t.Context(), tt.provider, tt.baseURL, tt.key)
			require.ErrorIs(t, err, ai.ErrInvalidSetting)
			assert.NotContains(t, err.Error(), "sk-01234")
			assert.Empty(t, providerKeys(t, svc))
		})
	}
}

// The list reads no keychain: a locked one changes nothing in it.
func TestProviderKeysReadNoKeychain(t *testing.T) {
	file := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"openai":"","unknown":""}`), 0o600))
	svc, _ := newService(t, config.AIConfig{CredentialsFile: file})
	keyring.MockInitWithError(errors.New("locked"))
	t.Cleanup(keyring.MockInit)
	assert.Equal(t, []ai.ProviderKey{{Provider: "openai", Source: ai.KeyFromKeychain}}, providerKeys(t, svc))
	require.ErrorIs(t, svc.CheckProviderKeys(context.Background()), ai.ErrKeychain)
}

// A key that is stored and not in the list, such as one from before the list, comes in with
// a check, also when it is for the server of the settings.
func TestCheckProviderKeysFindsKeys(t *testing.T) {
	svc, _ := newService(t, config.AIConfig{})
	ctx := context.Background()
	require.NoError(t, svc.Update(ctx, uuid.New(), ai.Update{Provider: ptr("custom-openai"), BaseURL: ptr("https://models.example.com/v1")}))
	require.NoError(t, keyring.Set("continua", "deepseek", "sk-deepseek-0123"))
	require.NoError(t, keyring.Set("continua", "custom-openai https://models.example.com", "key-of-the-server"))
	assert.Equal(t, []ai.ProviderKey{{Provider: "custom-openai", Server: "https://models.example.com", Chat: true}}, providerKeys(t, svc))

	require.NoError(t, svc.CheckProviderKeys(ctx))
	assert.Equal(t, []ai.ProviderKey{
		{Provider: "deepseek", Source: ai.KeyFromKeychain, Last4: "0123"},
		{Provider: "custom-openai", Server: "https://models.example.com", Source: ai.KeyFromKeychain, Last4: "rver", Chat: true},
	}, providerKeys(t, svc))
}

// A locked keychain is not a missing key: the settings still name the key, and a call that
// needs it tells why it fails.
func TestModelsTellThatTheKeychainIsLocked(t *testing.T) {
	svc, _ := newService(t, config.AIConfig{Provider: "openai", Model: "m"})
	ctx := t.Context()
	require.NoError(t, svc.SetProviderKey(ctx, "openai", "", "sk-0123456789"))
	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{
		Enabled: ptr(true), Provider: ptr("openai"), ConsentHost: ptr("api.openai.com"),
	}))
	keyring.MockInitWithError(errors.New("locked"))
	t.Cleanup(keyring.MockInit)

	settings, err := svc.Settings(ctx, uuid.New())
	require.NoError(t, err)
	assert.Equal(t, ai.KeyFromKeychain, settings.KeySource)
	embedding, err := svc.EmbeddingSettings(ctx, uuid.New())
	require.NoError(t, err)
	assert.True(t, embedding.KeySet)

	_, err = svc.Model(ctx, uuid.New(), false)
	require.ErrorIs(t, err, ai.ErrKeychain)
	_, err = svc.Embedder(ctx, uuid.New())
	require.ErrorIs(t, err, ai.ErrKeychain)
}
