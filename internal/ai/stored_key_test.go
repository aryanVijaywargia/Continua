package ai

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestStoredKey(t *testing.T) {
	keyring.MockInit()
	t.Setenv("ANTHROPIC_API_KEY", "sk-of-the-environment")
	ctx, file := t.Context(), filepath.Join(t.TempDir(), "credentials.json")
	key := NewStoredKey(file, "claude_code")
	get := func() string {
		got, err := NewStoredKey(file, "claude_code").Get(ctx)
		require.NoError(t, err)
		return got
	}
	assert.Empty(t, get(), "a key in the environment is not one that the user gave to Continua")
	require.NoError(t, key.Set(ctx, " sk-ant-12345678 "))
	assert.Equal(t, "sk-ant-12345678", get())
	last, err := key.Last4(ctx)
	require.NoError(t, err)
	assert.Equal(t, "5678", last)
	other, err := NewStoredKey(file, "codex").Get(ctx)
	require.NoError(t, err)
	assert.Empty(t, other)
	require.NoError(t, key.Set(ctx, ""))
	assert.Empty(t, get())
	require.NoError(t, key.Set(ctx, ""), "there is nothing to delete")

	// Without a keychain the key goes to the file.
	keyring.MockInitWithError(keyring.ErrUnsupportedPlatform)
	t.Cleanup(keyring.MockInit)
	require.NoError(t, key.Set(ctx, "sk-ant-abcdefgh"))
	assert.Equal(t, "sk-ant-abcdefgh", get())
}
