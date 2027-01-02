package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/signin/signintest"
	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// newSignInRouter is newAIRouter with a fake for the sign-in servers. router keeps each answer
// for the test to look for a secret in.
func newSignInRouter(t *testing.T, token string) (router http.Handler, provider *signintest.Server, answers *strings.Builder) {
	t.Helper()
	keyring.MockInit()
	provider = signintest.New()
	t.Cleanup(provider.Close)
	s := testutil.NewStore(t)
	server := newConfiguredServer(serverParams{Store: s, Config: &config.Config{
		Server: config.ServerConfig{Host: "127.0.0.1", AuthToken: token}, AI: config.AIConfig{Enabled: true},
	}})
	service := ai.NewServiceWith(s, &config.AIConfig{Enabled: true, CredentialsFile: filepath.Join(t.TempDir(), "credentials.json")},
		ai.SignInServers{Hosts: provider.Hosts(), PlanURL: provider.API()})
	server.aiService = func() *ai.Service { return service }
	inner := newProjectRouter(server, s)
	answers = &strings.Builder{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		inner.ServeHTTP(rec, r)
		answers.WriteString(rec.Body.String())
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}), provider, answers
}

func signInsOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]AISignIn {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	states := map[string]AISignIn{}
	for _, state := range decodeJSONBody[AIProviders](t, rec).SignIns {
		states[state.Provider] = state
	}
	return states
}

// The whole sign-in as the console drives it. No answer holds a code, a token or a key.
func TestAISignInRoutes(t *testing.T) {
	const base = "/api/ai/providers"
	router, provider, answers := newSignInRouter(t, "")
	signedOut, signedIn, email := SignedOut, SignedIn, provider.Email
	registered, notRegistered := true, false
	assert.Equal(t, AISignIn{Provider: "chatgpt", State: &signedOut, Registered: &notRegistered}, signInsOf(t, serveAI(t, router, http.MethodGet, base, ""))["chatgpt"])
	rec := serveAI(t, router, http.MethodPost, base+"/chatgpt/models", "")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "ai_not_configured")
	assert.Equal(t, http.StatusBadRequest, serveAI(t, router, http.MethodPost, base+"/openai/sign-in", "").Code)

	start := func(name string) string {
		rec := serveAI(t, router, http.MethodPost, base+"/"+name+"/sign-in", "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeJSONBody[AISignInStart](t, rec).AuthorizeUrl
	}
	start("chatgpt")
	assert.True(t, signInsOf(t, serveAI(t, router, http.MethodGet, base, ""))["chatgpt"].Pending)
	assert.False(t, signInsOf(t, serveAI(t, router, http.MethodDelete, base+"/chatgpt/sign-in", ""))["chatgpt"].Pending)

	for _, name := range []string{"chatgpt", "openrouter"} {
		resp, err := http.Get(provider.Answer(start(name), signintest.Allow))
		require.NoError(t, err)
		page, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		answers.Write(page)
		require.Eventually(t, func() bool {
			return !signInsOf(t, serveAI(t, router, http.MethodGet, base, ""))[name].Pending
		}, 10*time.Second, 10*time.Millisecond)
	}
	assert.Equal(t, AISignIn{Provider: "chatgpt", State: &signedIn, Email: &email, Registered: &registered},
		signInsOf(t, serveAI(t, router, http.MethodGet, base, ""))["chatgpt"])
	assert.Len(t, decodeJSONBody[AIProviders](t, serveAI(t, router, http.MethodGet, base, "")).Keys, 1)
	rec = serveAI(t, router, http.MethodPost, base+"/chatgpt/models", "")
	assert.JSONEq(t, `{"models":[{"id":"plan-model-large","name":"Plan Model Large"},{"id":"plan-model-small","name":"Plan Model Small"}]}`, rec.Body.String())
	const another = "/chatgpt/sign-in?new_account=true"
	rec = serveAI(t, router, http.MethodPost, base+another, "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "sign out before")
	rec = serveAI(t, router, http.MethodPost, base+"/chatgpt/sign-out", "")
	assert.JSONEq(t, `{"revoked":true}`, rec.Body.String())
	assert.Equal(t, AISignIn{Provider: "chatgpt", State: &signedOut, Registered: &registered},
		signInsOf(t, serveAI(t, router, http.MethodGet, base, ""))["chatgpt"])
	assert.Contains(t, start("chatgpt"), "client_id=oaiapp_")
	rec = serveAI(t, router, http.MethodPost, base+another, "")
	assert.Contains(t, decodeJSONBody[AISignInStart](t, rec).AuthorizeUrl, "client_id=dynamic_agent_client")

	require.NotEmpty(t, provider.Secrets())
	for _, secret := range provider.Secrets() {
		assert.NotContains(t, answers.String(), secret)
	}
}

// The provider sends the browser back to the loopback address, so a browser on another machine
// cannot sign in, also when it may change the settings.
func TestAISignInNeedsABrowserHere(t *testing.T) {
	const token = "an-auth-token-of-32-characters!!"
	router, provider, _ := newSignInRouter(t, token)
	away := func(r *http.Request) {
		r.RemoteAddr = "192.0.2.7:52100"
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := serveAI(t, router, http.MethodPost, "/api/ai/providers/chatgpt/sign-in", "", away)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "sign_in_not_local")
	rec = serveAI(t, router, http.MethodGet, "/api/ai/providers", "", away)
	assert.Contains(t, rec.Body.String(), `"sign_in_here":false`)
	assert.Zero(t, provider.Requests("GET /api/accounts/authorize"))
}
