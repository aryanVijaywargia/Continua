package ai

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/aryanvijaywargia/continua/internal/ai/llm/llmtest"
	"github.com/aryanvijaywargia/continua/internal/filelock"
)

// TestMain swaps the OS keychain for go-keyring's in-memory mock: no test reads or
// writes the real keychain.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

// The file comes before the keychain: it holds a key only when the keychain refused
// the last set, so an older key may still sit in the keychain.
func TestKeysLookInTheEnvironmentThenTheFileThenTheKeychain(t *testing.T) {
	keyring.MockInit()
	llmtest.ClearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"anthropic":"sk-ant-file"}`), 0o600))
	require.NoError(t, keyring.Set("continua", "anthropic", "sk-ant-keychain-old"))
	require.NoError(t, keyring.Set("continua", "openai", "sk-keychain"))
	keys := newKeyStore(file)

	get := func(provider string) (string, KeySource) {
		t.Helper()
		key, source, err := keys.get(provider, "", true)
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
	llmtest.ClearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"anthropic":"sk-ant-old"}`), 0o600))
	keys := newKeyStore(file)

	source, err := keys.set(t.Context(), "anthropic", "sk-ant-new")
	require.NoError(t, err)
	assert.Equal(t, KeyFromKeychain, source)
	stored, err := keyring.Get("continua", "anthropic")
	require.NoError(t, err)
	assert.Equal(t, "sk-ant-new", stored)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.JSONEq(t, `{"anthropic":""}`, string(data), "a note takes the place of the old key")

	require.NoError(t, keys.delete(t.Context(), "anthropic"))
	_, err = keyring.Get("continua", "anthropic")
	require.ErrorIs(t, err, keyring.ErrNotFound)
	key, source, err := keys.get("anthropic", "", true)
	require.NoError(t, err)
	assert.Empty(t, key)
	assert.Empty(t, source)
}

// Where no keychain exists, the key goes to the file with mode 0600, in a directory
// with mode 0700.
func TestKeysFallBackToTheFileWithoutAKeychain(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	t.Cleanup(keyring.MockInit)
	llmtest.ClearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "home", ".continua", "credentials.json")
	keys := newKeyStore(file)

	source, err := keys.set(t.Context(), "openrouter", "sk-or-v1-abc")
	require.NoError(t, err)
	assert.Equal(t, KeyFromFile, source)
	source, err = keys.set(t.Context(), "openai", "sk-proj-abc")
	require.NoError(t, err)
	assert.Equal(t, KeyFromFile, source)

	info, err := os.Stat(file)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	dirInfo, err := os.Stat(filepath.Dir(file))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())

	key, source, err := keys.get("openrouter", "", true)
	require.NoError(t, err)
	assert.Equal(t, "sk-or-v1-abc", key)
	assert.Equal(t, KeyFromFile, source)

	require.NoError(t, keys.delete(t.Context(), "openrouter"))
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
			llmtest.ClearKeyEnv(t)
			if old != "" {
				require.NoError(t, keyring.Set("continua", "anthropic", old))
			}
			// The directory takes no new file, so the old key stays.
			dir := t.TempDir()
			file := filepath.Join(dir, "credentials.json")
			require.NoError(t, os.WriteFile(file, []byte(`{"anthropic":"sk-ant-file"}`), 0o600))
			require.NoError(t, os.WriteFile(file+".lock", nil, 0o600))
			require.NoError(t, os.Chmod(dir, 0o500))
			t.Cleanup(func() { require.NoError(t, os.Chmod(dir, 0o700)) })

			_, err := newKeyStore(file).set(t.Context(), "anthropic", "sk-ant-new")
			require.ErrorContains(t, err, "credentials file")
			stored, err := keyring.Get("continua", "anthropic")
			if old == "" {
				require.ErrorIs(t, err, keyring.ErrNotFound)
			}
			assert.Equal(t, old, stored)
		})
	}
}

// Without a keychain, delete works also when no key is stored anywhere.
func TestKeysDeleteNothingWithoutAKeychain(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	t.Cleanup(keyring.MockInit)
	llmtest.ClearKeyEnv(t)
	require.NoError(t, newKeyStore(filepath.Join(t.TempDir(), "credentials.json")).delete(t.Context(), "anthropic"))
}

// The keychain changes without Continua, so each read of a key corrects the list.
func TestKeysListFollowsTheKeychain(t *testing.T) {
	keyring.MockInit()
	llmtest.ClearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "credentials.json")
	keys := newKeyStore(file)
	list := func(k *keyStore) []savedKey {
		t.Helper()
		saved, err := k.list()
		require.NoError(t, err)
		return saved
	}
	require.NoError(t, keyring.Set("continua", "openai", "sk-saved-before-the-list"))
	assert.Empty(t, list(keys))

	_, _, err := keys.get("openai", "", false)
	require.NoError(t, err)
	assert.Equal(t, []savedKey{{"openai", KeyFromKeychain, "list"}}, list(keys))
	assert.Equal(t, []savedKey{{"openai", KeyFromKeychain, ""}}, list(newKeyStore(file)), "another process has not seen the key")

	require.NoError(t, keyring.Delete("continua", "openai"))
	assert.Len(t, list(keys), 1, "the list reads no keychain")
	_, _, err = keys.get("openai", "", false)
	require.NoError(t, err)
	assert.Empty(t, list(keys))
}

func TestKeysCheckCorrectsTheList(t *testing.T) {
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	file := filepath.Join(t.TempDir(), "credentials.json")
	// The notes of anthropic and of the custom server are of another machine.
	require.NoError(t, os.WriteFile(file,
		[]byte(`{"anthropic":"","custom-openai https://models.example.com":"","mistral":"mistral-key-in-the-file"}`), 0o600))
	require.NoError(t, keyring.Set("continua", "openai", "sk-saved-before-the-list"))
	require.NoError(t, keyring.Set("continua", "mistral", "older-than-the-file"))
	keys := newKeyStore(file)

	require.NoError(t, keys.check(t.Context(), []string{"anthropic", "mistral", "openai"}))
	saved, err := keys.list()
	require.NoError(t, err)
	assert.Equal(t, []savedKey{{"mistral", KeyFromFile, "file"}, {"openai", KeyFromKeychain, "list"}}, saved)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.JSONEq(t, `{"mistral":"mistral-key-in-the-file","openai":""}`, string(data))

	// A locked keychain proves nothing.
	keyring.MockInitWithError(errors.New("locked"))
	require.ErrorIs(t, keys.check(t.Context(), []string{"openai"}), ErrKeychain)
	saved, err = keys.list()
	require.NoError(t, err)
	assert.Len(t, saved, 2)
}

// A locked keychain keeps the key, so the list keeps it too, and each delete fails until the
// user unlocks the keychain.
func TestKeysOfALockedKeychain(t *testing.T) {
	keyring.MockInitWithError(errors.New("locked"))
	t.Cleanup(keyring.MockInit)
	llmtest.ClearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"openai":""}`), 0o600))
	keys := newKeyStore(file)
	for range 2 {
		require.ErrorIs(t, keys.delete(t.Context(), "openai"), ErrKeychain)
		saved, err := keys.list()
		require.NoError(t, err)
		assert.Equal(t, []savedKey{{"openai", KeyFromKeychain, ""}}, saved)
	}
	_, source, err := keys.get("openai", "", false)
	require.ErrorIs(t, err, ErrKeychain)
	assert.Equal(t, KeyFromKeychain, source)

	keyring.MockInit()
	require.NoError(t, keyring.Set("continua", "openai", "sk-keychain"))
	require.NoError(t, keys.delete(t.Context(), "openai"))
	_, err = keyring.Get("continua", "openai")
	require.ErrorIs(t, err, keyring.ErrNotFound)
	saved, err := keys.list()
	require.NoError(t, err)
	assert.Empty(t, saved)
}

// Two servers on one CONTINUA_HOME have a keyStore each.
func TestKeysOfTwoServersKeepEachOther(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	t.Cleanup(keyring.MockInit)
	file := filepath.Join(t.TempDir(), "credentials.json")
	const each = 25
	var wg sync.WaitGroup
	for server := range 2 {
		keys := newKeyStore(file)
		wg.Go(func() {
			for i := range each {
				_, err := keys.set(t.Context(), fmt.Sprintf("custom-openai https://%d-%d.example.com", server, i), "key")
				assert.NoError(t, err)
			}
		})
	}
	wg.Wait()
	saved, err := newKeyStore(file).list()
	require.NoError(t, err)
	assert.Len(t, saved, 2*each)
}

// A read does not wait for a process that changes the keys, such as one whose keychain asks
// the user for a password.
func TestKeysReadWhileAnotherProcessChangesThem(t *testing.T) {
	keyring.MockInit()
	llmtest.ClearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, keyring.Set("continua", "openai", "sk-keychain"))
	unlock, err := filelock.TryLock(file + ".lock")
	require.NoError(t, err)
	keys := newKeyStore(file)
	key, _, err := keys.get("openai", "", false)
	require.NoError(t, err)
	assert.Equal(t, "sk-keychain", key)
	assert.NoFileExists(t, file)

	unlock()
	_, _, err = keys.get("openai", "", false)
	require.NoError(t, err)
	assert.FileExists(t, file)
}

func TestKeysReadAFileThatHoldsNull(t *testing.T) {
	keyring.MockInit()
	llmtest.ClearKeyEnv(t)
	file := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(file, []byte("null"), 0o600))
	require.NoError(t, keyring.Set("continua", "openai", "sk-keychain"))
	key, _, err := newKeyStore(file).get("openai", "", false)
	require.NoError(t, err)
	assert.Equal(t, "sk-keychain", key)
}
