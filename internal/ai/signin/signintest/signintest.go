// Package signintest has a loopback server that plays the sign-in servers of OpenAI and
// OpenRouter, for tests and for the aifake build. It keeps the rules that matter to a client: a
// code and a refresh token work once, and the second use of a refresh token ends the sign-in.
package signintest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aryanvijaywargia/continua/internal/ai/signin"
)

// The scopes of a sign-in with and without the permission to use the plan.
const (
	scopeWithoutPlan = "openid profile email offline_access resource.invoke"
	scopeWithPlan    = scopeWithoutPlan + " chatgpt.tokens.use.direct"
)

// Decision is what the user does on the provider's page.
type Decision string

const (
	Allow            Decision = "allow"
	AllowWithoutPlan Decision = "allow_without_plan"
	Deny             Decision = "deny"
)

// Server is the fake. Its fields are for the test to set before the requests that they are for.
type Server struct {
	*httptest.Server

	// Subject and Email are of the user who signs in.
	Subject, Email string
	// ExpiresIn is the life of an access token.
	ExpiresIn time.Duration
	// Claims changes the claims of the ID tokens.
	Claims func(claims map[string]any)
	// Intercept answers a request in place of the server when it returns true.
	Intercept func(w http.ResponseWriter, r *http.Request) bool
	// Responses answers POST /v1/responses with a valid access token.
	Responses http.HandlerFunc

	key *rsa.PrivateKey

	mu       sync.Mutex
	count    int
	codes    map[string]grant
	refresh  map[string]grant // by refresh token; used ones stay, with used set
	access   map[string]string
	revoked  map[string]bool // by client ID
	requests []string
	secrets  []string
}

type grant struct {
	clientID, challenge, redirect, nonce, scope string
	used                                        bool
}

// New starts a server. The caller closes it.
func New() *Server {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	s := &Server{
		Subject: "user-1", Email: "dev@example.com", ExpiresIn: time.Hour, key: key,
		codes: map[string]grant{}, refresh: map[string]grant{}, access: map[string]string{}, revoked: map[string]bool{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/accounts/authorize", s.authorize)
	mux.HandleFunc("GET /auth", s.authorize)
	mux.HandleFunc("POST /api/accounts/oauth/token", s.token)
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"issuer": s.URL, "revocation_endpoint": s.URL + "/oauth/revoke"})
	})
	mux.HandleFunc("GET /.well-known/jwks.json", s.jwks)
	mux.HandleFunc("POST /oauth/revoke", s.revoke)
	mux.HandleFunc("POST /api/v1/auth/keys", s.openRouterKey)
	mux.HandleFunc("GET /v1/models", s.models)
	mux.HandleFunc("POST /v1/responses", func(w http.ResponseWriter, r *http.Request) {
		if s.authorized(w, r) {
			s.Responses(w, r)
		}
	})
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.Method+" "+r.URL.Path)
		s.mu.Unlock()
		if s.Intercept == nil || !s.Intercept(w, r) {
			mux.ServeHTTP(w, r)
		}
	}))
	return s
}

// Hosts returns the hosts that send every sign-in to this server.
func (s *Server) Hosts() signin.Hosts { return signin.Hosts{OpenAI: s.URL, OpenRouter: s.URL} }

// API returns the base URL of the models.
func (s *Server) API() string { return s.URL + "/v1" }

// Requests returns how often the server got method and path, such as "POST /oauth/revoke".
func (s *Server) Requests(methodAndPath string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, request := range s.requests {
		if request == methodAndPath {
			n++
		}
	}
	return n
}

// Secrets returns each token, code and key that the server gave out.
func (s *Server) Secrets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.secrets...)
}

// Revoke ends the sign-in of every client, as a user does in the settings of ChatGPT.
func (s *Server) Revoke() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, held := range s.refresh {
		s.revoked[held.clientID] = true
	}
}

// secret returns a new secret of the kind. An access token is as long as a real one can be.
func (s *Server) secret(kind string) string {
	s.count++
	text := fmt.Sprintf("%s-%d-%s", kind, s.count, rand.Text())
	if kind == "access" {
		text += strings.Repeat("x", 4<<10)
	}
	s.secrets = append(s.secrets, text)
	return text
}

// Answer returns the address that the provider sends the browser to when the user makes
// decision on the page at authorizeURL.
func (s *Server) Answer(authorizeURL string, decision Decision) string {
	page, err := url.Parse(authorizeURL)
	if err != nil {
		panic(err)
	}
	query := page.Query()
	redirect := query.Get("redirect_uri")
	if redirect == "" {
		redirect = query.Get("callback_url")
	}
	answer := url.Values{"state": {query.Get("state")}}
	if decision == Deny {
		answer.Set("error", "access_denied")
		return redirect + "?" + answer.Encode()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	given := grant{
		clientID: query.Get("client_id"), challenge: query.Get("code_challenge"), redirect: redirect,
		nonce: query.Get("nonce"), scope: scopeWithPlan,
	}
	if decision == AllowWithoutPlan {
		given.scope = scopeWithoutPlan
	}
	if given.clientID == "dynamic_agent_client" {
		s.count++
		given.clientID = fmt.Sprintf("oaiapp_%d", s.count)
		answer.Set("client_id", given.clientID)
	}
	code := s.secret("code")
	s.codes[code] = given
	answer.Set("code", code)
	return redirect + "?" + answer.Encode()
}

// authorize is the page of the provider, with a link for each decision.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<!doctype html><title>Fake sign-in</title><h1>Fake sign-in server</h1>`)
	for _, decision := range []Decision{Allow, AllowWithoutPlan, Deny} {
		fmt.Fprintf(w, `<p><a href="%s">%s</a></p>`, html.EscapeString(s.Answer(r.URL.String(), decision)), decision)
	}
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	form := formOf(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if form.Get("resource") != "https://api.openai.com/v1" || form.Has("client_secret") {
		refuse(w, "invalid_request")
		return
	}
	var held grant
	switch form.Get("grant_type") {
	case "authorization_code":
		code := form.Get("code")
		held = s.codes[code]
		delete(s.codes, code)
		if held.clientID == "" || held.clientID != form.Get("client_id") || held.redirect != form.Get("redirect_uri") ||
			held.challenge != challengeOf(form.Get("code_verifier")) {
			refuse(w, "invalid_grant")
			return
		}
		delete(s.revoked, held.clientID)
	case "refresh_token":
		old := form.Get("refresh_token")
		held = s.refresh[old]
		if held.used {
			s.revoked[held.clientID] = true
			refuse(w, "refresh_token_reused")
			return
		}
		if held.clientID == "" || held.clientID != form.Get("client_id") || s.revoked[held.clientID] {
			refuse(w, "refresh_token_invalidated")
			return
		}
		used := held
		used.used = true
		s.refresh[old] = used
	default:
		refuse(w, "unsupported_grant_type")
		return
	}
	access, refresh := s.secret("access"), s.secret("refresh")
	s.access[access] = held.clientID
	s.refresh[refresh] = held
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": access, "refresh_token": refresh, "id_token": s.idToken(&held), "token_type": "Bearer",
		"expires_in": int(s.ExpiresIn.Seconds()), "scope": held.scope,
	})
}

func (s *Server) idToken(held *grant) string {
	claims := map[string]any{
		"iss": s.URL, "aud": held.clientID, "sub": s.Subject, "email": s.Email, "nonce": held.nonce,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	}
	if s.Claims != nil {
		s.Claims(claims)
	}
	signed := encodePart(map[string]string{"alg": "RS256", "kid": "key-1"}) + "." + encodePart(claims)
	sum := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	token := signed + "." + base64.RawURLEncoding.EncodeToString(signature)
	s.secrets = append(s.secrets, token)
	return token
}

func (s *Server) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"keys": []any{map[string]string{
		"kty": "RSA", "kid": "key-1", "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(s.key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(s.key.E)).Bytes()),
	}}})
}

func (s *Server) revoke(_ http.ResponseWriter, r *http.Request) {
	form := formOf(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if held := s.refresh[form.Get("token")]; held.clientID == form.Get("client_id") {
		s.revoked[held.clientID] = true
	}
}

func (s *Server) openRouterKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code     string `json:"code"`
		Verifier string `json:"code_verifier"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	held, ok := s.codes[body.Code]
	delete(s.codes, body.Code)
	if !ok || held.challenge != challengeOf(body.Verifier) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Invalid code or code_verifier"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"key": s.secret("sk-or-v1")})
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	if s.authorized(w, r) {
		writeJSON(w, http.StatusOK, map[string]any{"models": []any{
			map[string]string{"slug": "plan-model-large", "display_name": "Plan Model Large", "visibility": "list"},
			map[string]string{"slug": "plan-model-hidden", "display_name": "Hidden", "visibility": "hide"},
			map[string]string{"slug": "plan-model-small", "display_name": "Plan Model Small", "visibility": "list"},
		}})
	}
}

func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	clientID, ok := s.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if ok && !s.revoked[clientID] {
		return true
	}
	writeJSON(w, http.StatusUnauthorized, map[string]string{"detail": "Unauthorized"})
	return false
}

func formOf(r *http.Request) url.Values {
	if err := r.ParseForm(); err != nil {
		panic(err)
	}
	return r.PostForm
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func encodePart(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(data)
}

func refuse(w http.ResponseWriter, code string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": code, "error_description": "The fake refuses this."})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
