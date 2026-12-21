package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/filelock"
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

// sharedKeyEnv holds the key of the chat model, for any provider.
const sharedKeyEnv = "CONTINUA_AI_API_KEY"

// ErrKeychain is the error of a call that needs a key in an OS keychain that is locked or
// refuses access.
var ErrKeychain = errors.New("the OS keychain refused access")

// lockTimeout bounds the wait for another process that changes the keys. That process can
// itself wait for the user to unlock the keychain.
const lockTimeout = 10 * time.Second

// keyStore finds and stores the API key of each provider: in the environment, in the OS
// keychain, or in a credentials file with mode 0600 where the keychain fails. A key
// never goes to the database, because people copy and share continua.db.
type keyStore struct {
	// file is the credentials file: a JSON object from keyEntry to key. An empty key is a
	// note that the keychain holds the key of the entry, so that list reads no keychain.
	// The keychain also changes without Continua, so each read of a key there corrects its
	// note. The notes are not in the database, which people move to machines with other
	// keychains.
	file string
	mu   sync.Mutex
	// ends holds the last 4 characters of the keychain keys that this process has read or
	// stored. They are never on disk.
	ends map[string]string
}

func newKeyStore(file string) *keyStore {
	return &keyStore{file: file, ends: map[string]string{}}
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

// envKey returns the key of provider in the environment and the variable that holds it, or
// "" for both: CONTINUA_AI_API_KEY, then the provider's own variable, such as
// ANTHROPIC_API_KEY.
//
// CONTINUA_AI_API_KEY names no provider: it is the key of the chat model. shared tells that
// the key is for the server of that model, so that no other server gets it.
func envKey(provider string, shared bool) (key, variable string) {
	if key := strings.TrimSpace(os.Getenv(sharedKeyEnv)); shared && key != "" {
		return key, sharedKeyEnv
	}
	if spec, err := llm.LookupSpec(provider); err == nil && spec.KeyEnv != "" {
		if key := strings.TrimSpace(os.Getenv(spec.KeyEnv)); key != "" {
			return key, spec.KeyEnv
		}
	}
	return "", ""
}

// ChatKeyInEnv reports that the environment has the key of the chat model, for any provider.
func ChatKeyInEnv() bool {
	key, _ := envKey("", true)
	return key != ""
}

// get returns the key of provider at baseURL and its source: the environment, then the
// file, then the keychain. The file comes first because it holds a key only when the
// keychain refused the last set, so a key there is newer than one in the keychain. With no
// key, the source is empty. shared is as in envKey.
//
// A keychain that cannot be read counts as one without a key, unless the file has a note of a
// key there: get then fails with ErrKeychain, and the source is KeyFromKeychain.
func (k *keyStore) get(provider, baseURL string, shared bool) (string, KeySource, error) {
	if key, _ := envKey(provider, shared); key != "" {
		return key, KeyFromEnv, nil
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
	_, noted := keys[entry]
	key, err := k.readKeychain(entry)
	if err != nil {
		if noted {
			return "", KeyFromKeychain, fmt.Errorf("%w to the %s key: %w", ErrKeychain, entry, err)
		}
		return "", "", nil
	}
	if noted != (key != "") {
		if err := k.tryNote(entry, key != ""); err != nil {
			slog.Warn("note which keys the OS keychain holds", "err", err)
		}
	}
	if key == "" {
		return "", "", nil
	}
	return key, KeyFromKeychain, nil
}

// readKeychain returns the key of entry in the keychain, or "" when it holds none.
func (k *keyStore) readKeychain(entry string) (string, error) {
	key, err := keyring.Get(keyringService, entry)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return "", err
	}
	k.ends[entry] = last4(key)
	return key, nil
}

// lock keeps the other calls and the other processes on this file from changing a key until
// unlock. A caller that reads a key, changes it and stores it holds the lock for all three.
func (k *keyStore) lock(ctx context.Context) (unlock func(), err error) {
	path, err := k.lockPath()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, lockTimeout)
	defer cancel()
	k.mu.Lock()
	unlockFile, err := filelock.Lock(ctx, path)
	if err != nil {
		k.mu.Unlock()
		return nil, fmt.Errorf("lock the credentials file: %w", err)
	}
	return func() {
		unlockFile()
		k.mu.Unlock()
	}, nil
}

// lockPath returns the path of the lock file, whose directory it creates. It is not the
// credentials file, which edit replaces.
func (k *keyStore) lockPath() (string, error) {
	if err := os.MkdirAll(filepath.Dir(k.file), 0o700); err != nil {
		return "", fmt.Errorf("create the credentials directory: %w", err)
	}
	return k.file + ".lock", nil
}

// tryNote is note for one entry and a caller that holds only k.mu. It leaves the note as it is
// while another process changes the keys, because the next read of the key corrects it.
func (k *keyStore) tryNote(entry string, inKeychain bool) error {
	path, err := k.lockPath()
	if err != nil {
		return err
	}
	unlock, err := filelock.TryLock(path)
	if errors.Is(err, filelock.ErrLocked) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	return k.note(map[string]bool{entry: inKeychain})
}

// note corrects the notes in the file: inKeychain tells for each entry whether the keychain
// holds its key. The caller holds the lock.
func (k *keyStore) note(inKeychain map[string]bool) error {
	return k.edit(func(keys map[string]string) {
		for entry, found := range inKeychain {
			if keys[entry] != "" {
				continue
			}
			delete(keys, entry)
			if found {
				keys[entry] = ""
			}
		}
	})
}

// savedKey is a stored key, without the key.
type savedKey struct {
	entry  string
	source KeySource
	last4  string
}

// list returns the stored keys in the order of their entries. It reads no keychain: a key
// there is in the list when the file has its note.
func (k *keyStore) list() ([]savedKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	keys, err := k.readFile()
	if err != nil {
		return nil, err
	}
	saved := make([]savedKey, 0, len(keys))
	for _, entry := range slices.Sorted(maps.Keys(keys)) {
		if key := keys[entry]; key != "" {
			saved = append(saved, savedKey{entry, KeyFromFile, last4(key)})
		} else {
			saved = append(saved, savedKey{entry, KeyFromKeychain, k.ends[entry]})
		}
	}
	return saved, nil
}

// check reads the keychain for each of entries and for each one in the file, and corrects
// the notes. It stops with ErrKeychain at the first entry that the keychain refuses, so that
// a user who refuses a prompt gets no other.
func (k *keyStore) check(ctx context.Context, entries []string) error {
	unlock, err := k.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	keys, err := k.readFile()
	if err != nil {
		return err
	}
	entries = slices.AppendSeq(slices.Clone(entries), maps.Keys(keys))
	slices.Sort(entries)
	inKeychain := map[string]bool{}
	for _, entry := range slices.Compact(entries) {
		if keys[entry] != "" {
			continue
		}
		key, readErr := k.readKeychain(entry)
		if readErr != nil {
			err = fmt.Errorf("%w: %w", ErrKeychain, readErr)
			break
		}
		inKeychain[entry] = key != ""
	}
	return errors.Join(err, k.note(inKeychain))
}

// set stores the key of entry in the keychain or, where the keychain fails, in the
// file, and returns where it went. When it fails, both are as before: get would take an old
// key that stays in the file over the new one in the keychain.
func (k *keyStore) set(ctx context.Context, entry, key string) (KeySource, error) {
	unlock, err := k.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	old, oldErr := keyring.Get(keyringService, entry)
	if err := keyring.Set(keyringService, entry, key); err != nil {
		return KeyFromFile, k.edit(func(keys map[string]string) { keys[entry] = key })
	}
	// The note takes the place of a key that an earlier set left in the file, which must not
	// stay on disk.
	fileErr := k.edit(func(keys map[string]string) { keys[entry] = "" })
	if fileErr == nil {
		k.ends[entry] = last4(key)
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

// delete removes the stored key of entry from the keychain and the file. A key in the
// environment stays. delete changes nothing and fails with ErrKeychain when the file has a note
// of a key in a keychain that cannot be read, or when the keychain does not delete its key.
//
// Without a note, delete ignores a keychain that cannot be read, as on a server without one.
func (k *keyStore) delete(ctx context.Context, entry string) error {
	unlock, err := k.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	keys, err := k.readFile()
	if err != nil {
		return err
	}
	key, inFile := keys[entry]
	_, err = keyring.Get(keyringService, entry)
	switch {
	case err == nil:
		err = keyring.Delete(keyringService, entry)
	case errors.Is(err, keyring.ErrNotFound) || !inFile || key != "":
		err = nil
	}
	if err != nil {
		return fmt.Errorf("%w, so the %s key stays there: %w", ErrKeychain, entry, err)
	}
	return k.edit(func(keys map[string]string) { delete(keys, entry) })
}

// last4 returns the end of key, for the user to recognize it, or "" for a key too short to
// show any of.
func last4(key string) string {
	if len(key) <= 8 {
		return ""
	}
	return key[len(key)-4:]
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
	if keys == nil { // The file holds null.
		keys = map[string]string{}
	}
	return keys, nil
}

// edit applies change to the keys and notes in the file, for a caller that holds the lock. It
// writes a new file and renames it over the old one, so the file is never half written and is
// never readable by other users.
func (k *keyStore) edit(change func(keys map[string]string)) error {
	keys, err := k.readFile()
	if err != nil {
		return err
	}
	old := maps.Clone(keys)
	change(keys)
	if maps.Equal(keys, old) {
		return nil
	}
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(k.file), ".credentials-*.json")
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
