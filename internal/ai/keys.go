package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"

	"github.com/continua-ai/continua/internal/ai/llm"
)

// keyringService is the OS keychain service that holds the API keys: one entry for
// each provider, under its keyEntry.
const keyringService = "continua"

// KeySource tells where an API key came from.
type KeySource string

const (
	KeyFromEnv      KeySource = "env"
	KeyFromKeychain KeySource = "keychain"
	KeyFromFile     KeySource = "file"
)

// keyStore finds and stores the API key of each provider: in the environment, in the OS
// keychain, or in a credentials file with mode 0600 where the keychain fails. A key
// never goes to the database, because people copy and share continua.db.
type keyStore struct {
	// file is the credentials file: a JSON object from keyEntry to key.
	file string
	mu   sync.Mutex
}

// keyEntry names the stored key of provider at baseURL. A provider without a default
// endpoint has a server of its own for each base URL, so it has a key for each scheme and
// host: the key of one server never goes to another, nor over http when it was for https.
func keyEntry(provider, baseURL string) string {
	spec, err := llm.LookupSpec(provider)
	if err != nil || spec.BaseURL != "" {
		return provider
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return provider
	}
	return provider + " " + u.Scheme + "://" + strings.ToLower(u.Host)
}

// get returns the key of provider at baseURL and its source: CONTINUA_AI_API_KEY, then the
// provider's own variable (such as ANTHROPIC_API_KEY), then the file, then the
// keychain. The file comes first because it holds a key only when the keychain refused
// the last set, so a key there is newer than one in the keychain. With no key, the
// source is empty.
//
// CONTINUA_AI_API_KEY names no provider: it is the key of the chat model. shared tells that
// the key is for the server of that model, so that no other server gets it.
func (k *keyStore) get(provider, baseURL string, shared bool) (string, KeySource, error) {
	if key := strings.TrimSpace(os.Getenv("CONTINUA_AI_API_KEY")); shared && key != "" {
		return key, KeyFromEnv, nil
	}
	if spec, err := llm.LookupSpec(provider); err == nil && spec.KeyEnv != "" {
		if key := strings.TrimSpace(os.Getenv(spec.KeyEnv)); key != "" {
			return key, KeyFromEnv, nil
		}
	}

	entry := keyEntry(provider, baseURL)
	k.mu.Lock()
	defer k.mu.Unlock()
	keys, err := k.readFile()
	if err != nil {
		return "", "", err
	}
	if key := keys[entry]; key != "" {
		return key, KeyFromFile, nil
	}
	// An error other than ErrNotFound means that the machine has no keychain to read.
	if key, err := keyring.Get(keyringService, entry); err == nil {
		return key, KeyFromKeychain, nil
	}
	return "", "", nil
}

// set stores the key of entry in the keychain or, where the keychain fails, in the
// file, and returns where it went. When it fails, both are as before: get would take an old
// key that stays in the file over the new one in the keychain.
func (k *keyStore) set(entry, key string) (KeySource, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	old, oldErr := keyring.Get(keyringService, entry)
	if err := keyring.Set(keyringService, entry, key); err != nil {
		return KeyFromFile, k.writeFile(entry, key)
	}
	// A key that an earlier set left in the file must not stay on disk.
	fileErr := k.writeFile(entry, "")
	if fileErr == nil {
		return KeyFromKeychain, nil
	}
	var restoreErr error
	switch {
	case oldErr == nil:
		restoreErr = keyring.Set(keyringService, entry, old)
	case errors.Is(oldErr, keyring.ErrNotFound):
		restoreErr = keyring.Delete(keyringService, entry)
	default:
		restoreErr = fmt.Errorf("read the old key: %w", oldErr)
	}
	if restoreErr != nil {
		return "", errors.Join(fileErr, fmt.Errorf("restore the %s key in the OS keychain: %w", entry, restoreErr))
	}
	return "", fileErr
}

// delete removes the stored key of entry from the keychain and the file. A key in
// the environment stays. delete fails when the keychain holds a key that it cannot delete.
// A keychain that cannot be read at all, as on a server without one, or a locked one, keeps
// what it holds, and get does not read it either.
func (k *keyStore) delete(entry string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, getErr := keyring.Get(keyringService, entry)
	if err := keyring.Delete(keyringService, entry); err != nil && getErr == nil {
		return fmt.Errorf("delete the %s key from the OS keychain: %w", entry, err)
	}
	return k.writeFile(entry, "")
}

func (k *keyStore) readFile() (map[string]string, error) {
	data, err := os.ReadFile(k.file)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the credentials file: %w", err)
	}
	keys := map[string]string{}
	if err := json.Unmarshal(data, &keys); err != nil {
		return nil, fmt.Errorf("read the credentials file %s: %w", k.file, err)
	}
	return keys, nil
}

// writeFile stores key for entry in the file, or removes the entry when key is empty. It
// writes a new file and renames it over the old one, so the file is never half written and
// is never readable by other users.
func (k *keyStore) writeFile(entry, key string) error {
	keys, err := k.readFile()
	if err != nil {
		return err
	}
	if keys[entry] == key {
		return nil
	}
	if key == "" {
		delete(keys, entry)
	} else {
		keys[entry] = key
	}
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Dir(k.file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create the credentials directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".credentials-*.json")
	if err != nil {
		return fmt.Errorf("write the credentials file: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write the credentials file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write the credentials file: %w", err)
	}
	if err := os.Rename(tmp.Name(), k.file); err != nil {
		return fmt.Errorf("write the credentials file: %w", err)
	}
	return nil
}
