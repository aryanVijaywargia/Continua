package ai

import (
	"context"
	"errors"
	"log/slog"
	"strings"
)

// StoredKey is an API key that the user gave to Continua for one other purpose than its models, such as for their
// coding agent. It is where the keys of the models are, under a name of its own, so neither is used for the other.
type StoredKey struct {
	keys  *keyStore
	entry string
}

// NewStoredKey returns the key with this name. file is the credentials file, as in config.AIConfig.
func NewStoredKey(file, name string) *StoredKey {
	return &StoredKey{keys: newKeyStore(file), entry: name}
}

// Get returns the key, or "" without one. A key in a keychain that refuses access counts as none, so that the user
// can go on without it.
func (k *StoredKey) Get(context.Context) (string, error) {
	key, _, err := k.keys.get(k.entry, "", false)
	if errors.Is(err, ErrKeychain) {
		slog.Warn("the keychain refused a key", "name", k.entry, "err", err)
		return "", nil
	}
	return key, err
}

// Last4 returns the end of the key for the user to recognize it, or "".
func (k *StoredKey) Last4(ctx context.Context) (string, error) {
	key, err := k.Get(ctx)
	return last4(key), err
}

// Set stores the key, or deletes it when it is "".
func (k *StoredKey) Set(ctx context.Context, key string) error {
	if key = strings.TrimSpace(key); key == "" {
		return k.keys.delete(ctx, k.entry)
	}
	_, err := k.keys.set(ctx, k.entry, key)
	return err
}
