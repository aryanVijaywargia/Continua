// Package signin signs the user in to a model provider with the account they have there, in
// place of an API key that they type. ChatGPT gives tokens that Session keeps and renews, and
// requests then use the plan of the account. OpenRouter gives an ordinary API key.
//
// OpenAI describes its protocol at
// https://developers.openai.com/siwc/token-sharing-open-source, and OpenRouter at
// https://openrouter.ai/docs/guides/overview/auth/oauth. Continua is a public client: it has no
// secret, and OpenAI registers it at the first sign-in of a user.
//
// No error and no log line of this package holds a token, a code or a key.
package signin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Hosts are the sign-in servers. Only they get a code or a refresh token. No setting and no
// variable of the environment changes them: only tests do.
type Hosts struct {
	OpenAI     string
	OpenRouter string
}

// DefaultHosts are the servers of the providers.
var DefaultHosts = Hosts{OpenAI: "https://auth.openai.com", OpenRouter: "https://openrouter.ai"}

const (
	// requestTimeout bounds one request to a sign-in server.
	requestTimeout = 20 * time.Second
	// maxBody bounds the answer to one.
	maxBody = 1 << 20
)

// httpClient follows no redirect, so that no other server gets a token.
var httpClient = &http.Client{
	Timeout:       requestTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// serverError is the refusal of a sign-in server. It has only the code of the server's error,
// because the rest of the answer could repeat what the request held.
type serverError struct {
	status int
	code   string
}

func (e *serverError) Error() string {
	if e.code == "" {
		return fmt.Sprintf("the sign-in server answered with HTTP status %d", e.status)
	}
	return fmt.Sprintf("the sign-in server answered with HTTP status %d (%s)", e.status, e.code)
}

func postForm(ctx context.Context, address string, form url.Values, into any) error {
	return send(ctx, http.MethodPost, address, "application/x-www-form-urlencoded", form.Encode(), into)
}

// send sends body and decodes the JSON of the answer into into, unless that is nil.
func send(ctx context.Context, method, address, contentType, body string, into any) error {
	req, err := http.NewRequestWithContext(ctx, method, address, strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("build the request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("ask the sign-in server: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("read the answer of the sign-in server: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return &serverError{status: resp.StatusCode, code: errorCode(data)}
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("the sign-in server sent no valid answer: %w", err)
	}
	return nil
}

// errorCode returns the code in {"error": "code"} or {"error": {"code": "code"}}, or "" for
// text that is no code.
func errorCode(body []byte) string {
	var plain struct {
		Error string `json:"error"`
	}
	var nested struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	code := ""
	switch {
	case json.Unmarshal(body, &plain) == nil:
		code = plain.Error
	case json.Unmarshal(body, &nested) == nil:
		code = nested.Error.Code
	}
	return cleanCode(code)
}

// cleanCode returns code when it is a word of an OAuth error, and else "".
func cleanCode(code string) string {
	const maxCode = 64
	isWord := func(r rune) bool { return r == '_' || 'a' <= r && r <= 'z' || '0' <= r && r <= '9' }
	if len(code) > maxCode || strings.ContainsFunc(code, func(r rune) bool { return !isWord(r) }) {
		return ""
	}
	return code
}

// randomText returns 43 characters that nobody can guess: a state, a nonce or a PKCE verifier.
func randomText() string {
	var secret [32]byte
	_, _ = rand.Read(secret[:]) // It never fails.
	return base64.RawURLEncoding.EncodeToString(secret[:])
}

// challenge returns the S256 PKCE challenge of verifier.
func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
