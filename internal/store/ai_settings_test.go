package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/testutil"
)

// PutAISettings writes, overwrites and deletes keys together, and AISettings reads them
// back. The keys are unique: on Postgres every suite shares the table.
func TestStores_AISettingsRoundTrip(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	provider, model, baseURL := testutil.UniqueID("provider"), testutil.UniqueID("model"), testutil.UniqueID("base_url")
	t.Cleanup(func() { assert.NoError(t, s.PutAISettings(ctx, map[string]string{provider: "", model: ""})) })

	require.NoError(t, s.PutAISettings(ctx, map[string]string{provider: "anthropic", model: "claude-opus-5-5"}))
	require.NoError(t, s.PutAISettings(ctx, map[string]string{model: "claude-sonnet-5-5", provider: "", baseURL: ""}))

	settings, err := s.AISettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-5", settings[model])
	assert.NotContains(t, settings, provider)
	assert.NotContains(t, settings, baseURL)
}
