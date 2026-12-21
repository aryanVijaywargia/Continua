package ai_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
)

func TestUpdateEmbedding(t *testing.T) {
	svc, _ := newService(t, config.AIConfig{})
	ctx := context.Background()
	project := uuid.New()
	_, err := svc.Embedder(ctx, project)
	require.ErrorIs(t, err, ai.ErrSemanticOff)

	for _, invalid := range []ai.EmbeddingUpdate{
		{Enabled: ptr(true)},
		{Provider: ptr("acme")},
		{Provider: ptr("anthropic")},
		{Provider: ptr("lmstudio"), Enabled: ptr(true)},
		{Provider: ptr("azure"), Model: ptr("my-embeddings"), Enabled: ptr(true)},
		{Provider: ptr("openai"), BaseURL: ptr("api.openai.com")},
		{Provider: ptr("openai"), ConsentHost: ptr("example.com")},
		{APIKey: ptr("sk-proj-0123456789")},
	} {
		require.ErrorIs(t, svc.UpdateEmbedding(ctx, invalid), ai.ErrInvalidSetting)
	}
	settings, err := svc.EmbeddingSettings(ctx, project)
	require.NoError(t, err)
	assert.Equal(t, ai.EmbeddingSettings{
		DailyTokenCap: ai.DefaultDailyTokenCap, Spec: store.VecSpec{Model: "/", Redacted: true},
	}, settings, "a refused update changes nothing")

	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Enabled: ptr(true), Provider: ptr("openai")}))
	_, err = svc.Embedder(ctx, project)
	require.ErrorAs(t, err, new(*ai.ConsentError))
	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{ConsentHost: ptr("api.openai.com")}))
	_, err = svc.Embedder(ctx, project)
	require.ErrorIs(t, err, ai.ErrNotConfigured, "the key is missing")
	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{APIKey: ptr("sk-proj-0123456789")}))
	settings, err = svc.EmbeddingSettings(ctx, project)
	require.NoError(t, err)
	assert.Equal(t, ai.EmbeddingSettings{
		Enabled: true, Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "text-embedding-3-small",
		KeySet: true, RemoteHost: "api.openai.com", DailyTokenCap: ai.DefaultDailyTokenCap,
		Spec: store.VecSpec{Model: "openai/text-embedding-3-small", Redacted: true},
	}, settings)
	embedder, err := svc.Embedder(ctx, project)
	require.NoError(t, err)
	require.NoError(t, svc.CheckEmbed(ctx, project, &embedder, 100))

	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Model: ptr("other"), BaseURL: ptr("http://localhost:1/v1")}))
	require.ErrorContains(t, svc.CheckEmbed(ctx, project, &embedder, 100), "changed")
	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Provider: ptr("ollama")}))
	settings, err = svc.EmbeddingSettings(ctx, project)
	require.NoError(t, err)
	assert.Equal(t, "nomic-embed-text", settings.Model, "the model and the base URL belong to the provider")
	assert.Equal(t, "http://localhost:11434/v1", settings.BaseURL)
}

// A base URL that goes away after the search was turned on stops it.
func TestEmbedderNeedsABaseURL(t *testing.T) {
	svc, s := newService(t, config.AIConfig{})
	ctx := context.Background()
	require.NoError(t, s.PutAISettings(ctx, map[string]string{
		"embedding_enabled": "on", "embedding_provider": "custom-openai", "embedding_model": "m",
	}))
	_, err := svc.Embedder(ctx, uuid.New())
	require.ErrorIs(t, err, ai.ErrNotConfigured)
	require.ErrorContains(t, err, "base URL")
}

// CONTINUA_AI_API_KEY is the key of the chat model, so only its server gets it.
func TestTheSharedKeyStaysWithTheServerOfTheChatModel(t *testing.T) {
	svc, _ := newService(t, config.AIConfig{Provider: "openrouter", Model: "m"})
	t.Setenv("CONTINUA_AI_API_KEY", "sk-or-v1-0123456789")
	ctx := context.Background()
	for provider, want := range map[string]bool{"openrouter": true, "openai": false} {
		require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Provider: ptr(provider)}))
		settings, err := svc.EmbeddingSettings(ctx, uuid.New())
		require.NoError(t, err)
		assert.Equal(t, want, settings.KeySet, provider)
	}
	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Provider: ptr("openrouter"), BaseURL: ptr("https://example.com/v1")}))
	settings, err := svc.EmbeddingSettings(ctx, uuid.New())
	require.NoError(t, err)
	assert.False(t, settings.KeySet, "another server of the same provider")
}

// The daily cap counts the tokens of both models.
func TestCheckEmbedHoldsTheDailyCap(t *testing.T) {
	svc, s := newService(t, config.AIConfig{})
	ctx := context.Background()
	project := uuid.New()
	require.NoError(t, svc.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Enabled: ptr(true), Provider: ptr("ollama")}))
	require.NoError(t, svc.Update(ctx, project, ai.Update{DailyTokenCap: ptr(int64(100))}))
	embedder, err := svc.Embedder(ctx, project)
	require.NoError(t, err)
	require.NoError(t, s.(store.VecStore).AddAIUsage(ctx, &store.AIUsage{Day: ai.Today(), Provider: "anthropic", Model: "m", InputTokens: 60, OutputTokens: 10}))
	require.NoError(t, svc.CheckEmbed(ctx, project, &embedder, 30))
	require.ErrorIs(t, svc.CheckEmbed(ctx, project, &embedder, 31), ai.ErrDailyCap)
	require.NoError(t, svc.Update(ctx, project, ai.Update{DailyTokenCap: ptr(int64(0))}))
	require.NoError(t, svc.CheckEmbed(ctx, project, &embedder, 1<<40))
}
