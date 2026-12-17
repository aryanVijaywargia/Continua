package ai

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// TestMain swaps the OS keychain for go-keyring's in-memory mock: no test reads or
// writes the real keychain.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

// clearKeyEnv unsets the variables that would win over a stored key.
func clearKeyEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"CONTINUA_AI_API_KEY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY"} {
		t.Setenv(name, "")
	}
}

// The file comes before the keychain: it holds a key only when the keychain refused
// the last set, so an older key may still sit in the keychain.
func TestKeysLookInTheEnvironmentThenTheFileThenTheKeychain(t *testing.T) {
	keyring.MockInit()
	clearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"anthropic":"sk-ant-file"}`), 0o600))
	require.NoError(t, keyring.Set("continua", "anthropic", "sk-ant-keychain-old"))
	require.NoError(t, keyring.Set("continua", "openai", "sk-keychain"))
	keys := &keyStore{file: file}

	get := func(provider string) (string, KeySource) {
		t.Helper()
		key, source, err := keys.get(provider, true)
		require.NoError(t, err)
		return key, source
	}

	key, source := get("openai")
	assert.Equal(t, "sk-keychain", key)
	assert.Equal(t, KeyFromKeychain, source)

	key, source = get("anthropic")
	assert.Equal(t, "sk-ant-file", key)
	assert.Equal(t, KeyFromFile, source)

	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-env")
	key, source = get("anthropic")
	assert.Equal(t, "sk-ant-env", key)
	assert.Equal(t, KeyFromEnv, source)

	t.Setenv("CONTINUA_AI_API_KEY", "sk-continua-env")
	key, source = get("anthropic")
	assert.Equal(t, "sk-continua-env", key)
	assert.Equal(t, KeyFromEnv, source)

	key, source = get("openrouter")
	assert.Equal(t, "sk-continua-env", key, "CONTINUA_AI_API_KEY serves every provider")
	assert.Equal(t, KeyFromEnv, source)
}

func TestKeysStoreInTheKeychain(t *testing.T) {
	keyring.MockInit()
	clearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"anthropic":"sk-ant-old"}`), 0o600))
	keys := &keyStore{file: file}

	source, err := keys.set("anthropic", "sk-ant-new")
	require.NoError(t, err)
	assert.Equal(t, KeyFromKeychain, source)
	stored, err := keyring.Get("continua", "anthropic")
	require.NoError(t, err)
	assert.Equal(t, "sk-ant-new", stored)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(data), "the old key leaves the file")

	require.NoError(t, keys.delete("anthropic"))
	_, err = keyring.Get("continua", "anthropic")
	require.ErrorIs(t, err, keyring.ErrNotFound)
	key, source, err := keys.get("anthropic", true)
	require.NoError(t, err)
	assert.Empty(t, key)
	assert.Empty(t, source)
}

// Where no keychain exists, the key goes to the file with mode 0600, in a directory
// with mode 0700.
func TestKeysFallBackToTheFileWithoutAKeychain(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	t.Cleanup(keyring.MockInit)
	clearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "home", ".continua", "credentials.json")
	keys := &keyStore{file: file}

	source, err := keys.set("openrouter", "sk-or-v1-abc")
	require.NoError(t, err)
	assert.Equal(t, KeyFromFile, source)
	source, err = keys.set("openai", "sk-proj-abc")
	require.NoError(t, err)
	assert.Equal(t, KeyFromFile, source)

	info, err := os.Stat(file)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	dirInfo, err := os.Stat(filepath.Dir(file))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())

	key, source, err := keys.get("openrouter", true)
	require.NoError(t, err)
	assert.Equal(t, "sk-or-v1-abc", key)
	assert.Equal(t, KeyFromFile, source)

	require.NoError(t, keys.delete("openrouter"))
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.JSONEq(t, `{"openai":"sk-proj-abc"}`, string(data))
}

// An old key that stays in the file would win over a new one in the keychain, so a set that
// cannot remove it puts the keychain back.
func TestKeysSetChangesNothingWhenTheFileStays(t *testing.T) {
	for name, old := range map[string]string{"no key in the keychain": "", "a key in the keychain": "sk-ant-keychain"} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			clearKeyEnv(t)
			if old != "" {
				require.NoError(t, keyring.Set("continua", "anthropic", old))
			}
			file := filepath.Join(t.TempDir(), "credentials.json")
			require.NoError(t, os.WriteFile(file, []byte("not JSON"), 0o600))

			_, err := (&keyStore{file: file}).set("anthropic", "sk-ant-new")
			require.ErrorContains(t, err, "credentials file")
			stored, err := keyring.Get("continua", "anthropic")
			if old == "" {
				require.ErrorIs(t, err, keyring.ErrNotFound)
			}
			assert.Equal(t, old, stored)
		})
	}
}

// A locked keychain can still hold the key.
func TestKeysDeleteReportsAKeychainThatFails(t *testing.T) {
	locked := errors.New("the keychain is locked")
	keyring.MockInitWithError(locked)
	t.Cleanup(keyring.MockInit)
	clearKeyEnv(t)
	require.ErrorIs(t, (&keyStore{file: filepath.Join(t.TempDir(), "credentials.json")}).delete("anthropic"), locked)
}
