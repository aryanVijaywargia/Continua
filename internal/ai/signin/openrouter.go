package signin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// StartOpenRouter starts an attempt that gets an API key from OpenRouter, and gives the key to
// store.
func StartOpenRouter(hosts Hosts, store func(ctx context.Context, key string) error) (*Attempt, error) {
	state, verifier := randomText(), randomText()
	return startAttempt(&flow{
		// OpenRouter takes localhost, and not 127.0.0.1.
		host: "localhost", path: "/callback", state: state,
		authorizeURL: func(redirect string) string {
			return hosts.OpenRouter + "/auth?" + url.Values{
				"callback_url": {redirect}, "code_challenge": {challenge(verifier)}, "code_challenge_method": {"S256"},
				"key_label": {appName}, "state": {state},
			}.Encode()
		},
		finish: func(ctx context.Context, _ string, answer url.Values) error {
			code, err := codeOf(answer)
			if err != nil {
				return err
			}
			body, err := json.Marshal(map[string]string{"code": code, "code_verifier": verifier, "code_challenge_method": "S256"})
			if err != nil {
				return err
			}
			var created struct {
				Key string `json:"key"`
			}
			if err := send(ctx, http.MethodPost, hosts.OpenRouter+"/api/v1/auth/keys", "application/json", string(body), &created); err != nil {
				return fmt.Errorf("get the key from OpenRouter: %w", err)
			}
			if created.Key == "" {
				return errors.New("OpenRouter sent no key")
			}
			return store(ctx, created.Key)
		},
	})
}

// codeOf returns the code in the answer of a provider.
func codeOf(answer url.Values) (string, error) {
	switch code := answer.Get("error"); {
	case code == "access_denied":
		return "", ErrDenied
	case answer.Has("error"):
		return "", fmt.Errorf("the provider ended the sign-in: %q", cleanCode(code))
	case answer.Get("code") == "":
		return "", errors.New("the provider sent no code")
	}
	return answer.Get("code"), nil
}
