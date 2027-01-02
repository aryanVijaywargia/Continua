package ai

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

// ProviderKey is the state of one API key of a provider, without the key.
type ProviderKey struct {
	Provider string
	// Server is the scheme and host that the key is for, when the provider has a key for each
	// server (see keyEntry); else empty.
	Server string
	// Source is where the key comes from. It is empty for a provider that is in use and has
	// no key.
	Source KeySource
	// EnvVar is the variable that holds a key of the environment.
	EnvVar string
	// Last4 is as in Settings.KeyLast4. It is also empty for a key in the keychain that this
	// process has not read.
	Last4 string
	// Chat and Semantic report that the chat model, or the semantic search while it is on, uses
	// this key, or needs one here.
	Chat     bool
	Semantic bool
}

// ProviderKeys returns the API keys of all providers, in the order of llm.Specs, and a row
// without a key for a provider that is in use and has none. A key that a variable of its
// provider hides is not in the list. It reads no keychain: a key there is in the list when
// the credentials file has a note of it, which Settings, EmbeddingSettings and
// CheckProviderKeys correct.
func (s *Service) ProviderKeys(ctx context.Context) ([]ProviderKey, error) {
	chat, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	saved, err := s.keys.list()
	if err != nil {
		return nil, err
	}

	var keys []ProviderKey
	order := map[string]int{}
	specs := llm.Specs()
	for i := range specs {
		if specs[i].SignIn == llm.SignInPlan {
			continue // It has no API key: see SignIns.
		}
		provider := specs[i].Name
		order[provider] = i
		if key, variable := envKey(provider, false); key != "" {
			keys = append(keys, ProviderKey{Provider: provider, Source: KeyFromEnv, EnvVar: variable, Last4: last4(key)})
		}
	}
	for _, key := range saved {
		provider, server, _ := strings.Cut(key.entry, " ")
		_, known := order[provider]
		if inEnv, _ := envKey(provider, false); known && inEnv == "" {
			keys = append(keys, ProviderKey{Provider: provider, Server: server, Source: key.source, Last4: key.last4})
		}
	}

	// used returns the row of the key for provider at baseURL, which it adds when it is missing.
	used := func(provider, baseURL string, shared bool) *ProviderKey {
		_, server, _ := strings.Cut(keyEntry(provider, baseURL), " ")
		row := ProviderKey{Provider: provider, Server: server}
		if key, variable := envKey(provider, shared); key != "" {
			row.Source, row.EnvVar, row.Last4 = KeyFromEnv, variable, last4(key)
			if variable != sharedKeyEnv {
				row.Server = ""
			}
		}
		i := slices.IndexFunc(keys, func(k ProviderKey) bool {
			return k.Provider == row.Provider && k.Server == row.Server && k.EnvVar == row.EnvVar
		})
		if i < 0 {
			i = len(keys)
			keys = append(keys, row)
		}
		return &keys[i]
	}
	if chat.provider != "" && chat.baseURL != "" && !usesPlan(chat.provider) {
		used(chat.provider, chat.baseURL, true).Chat = true
	}
	if e := effectiveEmbedding(&chat); e.enabled && e.baseURL != "" {
		used(e.provider, e.baseURL, e.sharedKey).Semantic = true
	}
	slices.SortStableFunc(keys, func(a, b ProviderKey) int {
		return cmp.Or(cmp.Compare(order[a.Provider], order[b.Provider]), strings.Compare(a.Server, b.Server))
	})
	return keys, nil
}

// SetProviderKey stores key as the key of provider, or deletes the stored one when key is "".
// The provider does not have to be the selected one. baseURL names the server of the key; only
// a provider without a default endpoint takes it.
func (s *Service) SetProviderKey(ctx context.Context, provider, baseURL, key string) error {
	spec, err := llm.LookupSpec(provider)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSetting, err)
	}
	baseURL = strings.TrimSpace(baseURL)
	if spec.BaseURL != "" {
		if baseURL != "" {
			return fmt.Errorf("%w: base_url: %s has one key for all endpoints", ErrInvalidSetting, provider)
		}
		baseURL = spec.BaseURL
	}
	if _, err := llm.ParseBaseURL(baseURL); err != nil {
		return fmt.Errorf("%w: base_url: %w", ErrInvalidSetting, err)
	}
	return s.putKey(ctx, provider, baseURL, strings.TrimSpace(key), false)
}

// CheckProviderKeys corrects the list of ProviderKeys: it reads the keychain once for each
// provider, and once for each server that the list or the settings name. It fails with
// ErrKeychain when the keychain cannot be read.
func (s *Service) CheckProviderKeys(ctx context.Context) error {
	chat, err := s.load(ctx)
	if err != nil {
		return err
	}
	var entries []string
	specs := llm.Specs()
	for i := range specs {
		if specs[i].BaseURL != "" && specs[i].SignIn != llm.SignInPlan {
			entries = append(entries, specs[i].Name)
		}
	}
	embedding := effectiveEmbedding(&chat)
	for _, server := range [][2]string{{chat.provider, chat.baseURL}, {embedding.provider, embedding.baseURL}} {
		if server[1] != "" && !usesPlan(server[0]) {
			entries = append(entries, keyEntry(server[0], server[1]))
		}
	}
	return s.keys.check(ctx, entries)
}
