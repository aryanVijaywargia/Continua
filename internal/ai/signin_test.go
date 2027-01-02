package ai_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/signin"
	"github.com/aryanvijaywargia/continua/internal/ai/signin/signintest"
	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// newPlanService is newService with the sign-in servers and the plan's models of a fake.
func newPlanService(t *testing.T, cfg config.AIConfig) (*ai.Service, store.Store, *signintest.Server) {
	t.Helper()
	server := signintest.New()
	t.Cleanup(server.Close)
	server.Responses = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","delta":"Yes."}`+"\n\n"+`data: {"type":"response.completed","response":{}}`+"\n\n")
	}
	if cfg.CredentialsFile == "" {
		cfg.CredentialsFile = filepath.Join(t.TempDir(), "credentials.json")
	}
	_, s := newService(t, cfg)
	cfg.Enabled = true
	return planService(s, cfg, server), s, server
}

func planService(s store.Store, cfg config.AIConfig, server *signintest.Server) *ai.Service {
	return ai.NewServiceWith(s, &cfg, ai.SignInServers{Hosts: server.Hosts(), PlanURL: server.API()})
}

// signIn signs in with provider the way a browser on this machine does.
func signIn(t *testing.T, svc *ai.Service, server *signintest.Server, provider string) {
	t.Helper()
	address, err := svc.StartSignIn(t.Context(), provider, false)
	require.NoError(t, err)
	assert.True(t, signInOf(t, svc, provider).Pending)
	resp, err := http.Get(server.Answer(address, signintest.Allow))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Eventually(t, func() bool { return !signInOf(t, svc, provider).Pending }, 10*time.Second, 5*time.Millisecond)
	require.NoError(t, signInOf(t, svc, provider).Err)
}

func signInOf(t *testing.T, svc *ai.Service, provider string) ai.SignIn {
	t.Helper()
	states, err := svc.SignIns()
	require.NoError(t, err)
	for _, state := range states {
		if state.Provider == provider {
			return state
		}
	}
	require.FailNow(t, "no sign-in", provider)
	return ai.SignIn{}
}

// askPlan sends one request to the model of the settings.
func askPlan(t *testing.T, svc *ai.Service) (string, error) {
	t.Helper()
	model, err := svc.Model(t.Context(), uuid.New(), false)
	require.NoError(t, err)
	stream, err := model.Stream(t.Context(), &llm.Request{Messages: testMessages})
	if err != nil {
		return "", err
	}
	defer func() { assert.NoError(t, stream.Close()) }()
	text := ""
	for stream.Next() {
		text += stream.Event().Text
	}
	return text, stream.Err()
}

var testMessages = []llm.Message{{Role: llm.RoleUser, Parts: []llm.Part{llm.Text{Text: "Ready?"}}}}

func usePlan(t *testing.T, svc *ai.Service, server *signintest.Server) {
	t.Helper()
	signIn(t, svc, server, "chatgpt")
	require.NoError(t, svc.Update(t.Context(), uuid.New(), ai.Update{Provider: ptr("chatgpt"), Model: ptr("plan-model-large")}))
}

// A ChatGPT plan and an OpenAI key exist side by side: the provider tells which one pays. No
// token is in the database or in a log.
func TestPlanBesideAnAPIKey(t *testing.T) {
	var logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(before) })

	svc, s, server := newPlanService(t, config.AIConfig{})
	ctx := t.Context()
	require.NoError(t, svc.SetProviderKey(ctx, "openai", "", "sk-0123456789"))
	require.NoError(t, svc.Update(ctx, uuid.New(), ai.Update{Provider: ptr("chatgpt"), Model: ptr("plan-model-large")}))
	_, err := svc.Model(ctx, uuid.New(), false)
	require.ErrorIs(t, err, ai.ErrNotConfigured)
	usePlan(t, svc, server)

	settings, err := svc.Settings(ctx, uuid.New())
	require.NoError(t, err)
	assert.Equal(t, ai.KeyFromSignIn, settings.KeySource)
	assert.Equal(t, server.API(), settings.BaseURL)
	assert.Equal(t, []ai.ProviderKey{{Provider: "openai", Source: ai.KeyFromKeychain, Last4: "6789"}}, providerKeys(t, svc))
	require.NoError(t, svc.CheckProviderKeys(ctx))
	assert.Len(t, providerKeys(t, svc), 1)
	text, err := askPlan(t, svc)
	require.NoError(t, err)
	assert.Equal(t, "Yes.", text)

	stored, err := s.AISettings(ctx)
	require.NoError(t, err)
	state := fmt.Sprint(stored, logs.String(), signInOf(t, svc, "chatgpt"))
	for _, secret := range server.Secrets() {
		assert.NotContains(t, state, secret)
	}

	require.NoError(t, svc.Update(ctx, uuid.New(), ai.Update{Provider: ptr("openai")}))
	settings, err = svc.Settings(ctx, uuid.New())
	require.NoError(t, err)
	assert.Equal(t, ai.KeyFromKeychain, settings.KeySource)
	assert.Equal(t, "https://api.openai.com/v1", settings.BaseURL)
}

// Neither a setting nor the environment can send a token to another server, or replace it.
func TestPlanTokenGoesOnlyToOpenAI(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("another server got %s", r.URL.Path)
	}))
	t.Cleanup(other.Close)
	svc, s, server := newPlanService(t, config.AIConfig{BaseURL: other.URL + "/v1"})
	t.Setenv("CONTINUA_AI_API_KEY", "sk-of-another-provider")
	ctx := t.Context()
	usePlan(t, svc, server)
	require.NoError(t, s.PutAISettings(ctx, map[string]string{"base_url": other.URL, "base_url_provider": "chatgpt"}))
	settings, err := svc.Settings(ctx, uuid.New())
	require.NoError(t, err)
	assert.Equal(t, server.API(), settings.BaseURL)
	assert.NotContains(t, settings.FromEnv, "base_url")
	assert.NotContains(t, settings.FromEnv, "api_key")
	_, err = askPlan(t, svc)
	require.NoError(t, err)

	require.ErrorIs(t, svc.Update(ctx, uuid.New(), ai.Update{APIKey: ptr("sk-0123456789")}), ai.ErrInvalidSetting)
	require.ErrorIs(t, svc.SetProviderKey(ctx, "chatgpt", "", "sk-0123456789"), ai.ErrInvalidSetting)
	free, _, _ := newPlanService(t, config.AIConfig{})
	require.ErrorIs(t, free.Update(ctx, uuid.New(), ai.Update{Provider: ptr("chatgpt"), BaseURL: ptr(other.URL)}), ai.ErrInvalidSetting)
	require.ErrorIs(t, free.UpdateEmbedding(ctx, ai.EmbeddingUpdate{Provider: ptr("chatgpt")}), ai.ErrInvalidSetting)
}

// A server with another CONTINUA_HOME, such as the one of `make ai-gate`, shares the sign-in of
// the owner and its renewals.
func TestPlanOfAnotherHome(t *testing.T) {
	home := t.TempDir()
	owner, s, server := newPlanService(t, config.AIConfig{CredentialsFile: filepath.Join(home, "credentials.json")})
	server.ExpiresIn = time.Second
	usePlan(t, owner, server)
	gate := planService(s, config.AIConfig{CredentialsFile: filepath.Join(t.TempDir(), "credentials.json"), ChatGPTHome: home}, server)
	for range 2 {
		_, err := askPlan(t, gate)
		require.NoError(t, err)
		_, err = askPlan(t, owner)
		require.NoError(t, err)
	}
	assert.Equal(t, signin.SignedIn, signInOf(t, owner, "chatgpt").Account.State)
}

// The key that seals the tokens is in the credentials file where there is no OS keychain.
func TestPlanWithoutAKeychain(t *testing.T) {
	home := t.TempDir()
	svc, _, server := newPlanService(t, config.AIConfig{CredentialsFile: filepath.Join(home, "credentials.json")})
	keyring.MockInitWithError(keyring.ErrUnsupportedPlatform)
	t.Cleanup(keyring.MockInit)
	usePlan(t, svc, server)
	_, err := askPlan(t, svc)
	require.NoError(t, err)
	assert.Empty(t, providerKeys(t, svc), "the seal key is no API key")
	_, err = svc.SignOut(t.Context(), "chatgpt")
	require.NoError(t, err)
	file, err := os.ReadFile(filepath.Join(home, "credentials.json"))
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(file))
}

func TestPlanErrors(t *testing.T) {
	const code = `{"error":{"message":"No.","code":%q}}`
	for name, tt := range map[string]struct {
		status int
		body   string
		want   string
		limit  bool
		state  signin.State
	}{
		"usage limit":  {429, fmt.Sprintf(code, "subscription_sharing_usage_limit_exceeded"), "usage limit", true, signin.SignedIn},
		"no code":      {429, `{"detail":"Too many"}`, "Too many", false, signin.SignedIn},
		"rate limit":   {429, fmt.Sprintf(code, "rate_limit_exceeded"), "No.", false, signin.SignedIn},
		"in a stream":  {200, `data: {"type":"response.failed","response":{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"No."}}}` + "\n\n", "usage limit", true, signin.SignedIn},
		"not eligible": {403, fmt.Sprintf(code, "subscription_sharing_user_not_eligible"), "cannot use its plan", false, signin.NoPlan},
		"no scope":     {403, fmt.Sprintf(code, "chatpass_v2_scope_not_authorized"), "does not allow", false, signin.NoPlan},
		"unavailable":  {503, fmt.Sprintf(code, "subscription_sharing_usage_unavailable"), "try again later", false, signin.SignedIn},
		"unsupported":  {400, fmt.Sprintf(code, "subscription_sharing_unsupported_capability"), "No.", false, signin.SignedIn},
		"refused once": {401, fmt.Sprintf(code, "subscription_sharing_invalid_user"), "ask again", false, signin.SignedIn},
	} {
		t.Run(name, func(t *testing.T) {
			svc, _, server := newPlanService(t, config.AIConfig{})
			usePlan(t, svc, server)
			works := server.Responses
			server.Responses = func(w http.ResponseWriter, _ *http.Request) {
				if tt.status == http.StatusOK {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}
			_, err := askPlan(t, svc)
			require.ErrorContains(t, err, tt.want)
			assert.Equal(t, tt.limit, errors.Is(err, ai.ErrPlanLimit))
			assert.Equal(t, 1, server.Requests("POST /v1/responses"), "a refused request does not go again")
			assert.Equal(t, tt.state, signInOf(t, svc, "chatgpt").Account.State)

			server.Responses = works
			_, err = askPlan(t, svc)
			require.NoError(t, err)
			assert.Equal(t, signin.SignedIn, signInOf(t, svc, "chatgpt").Account.State)
		})
	}
}

// OpenAI refuses the tokens of a user who ended the sign-in in ChatGPT.
func TestPlanAfterTheUserEndedIt(t *testing.T) {
	svc, _, server := newPlanService(t, config.AIConfig{})
	usePlan(t, svc, server)
	server.Revoke()
	_, err := askPlan(t, svc)
	require.ErrorContains(t, err, "Sign in again")
	assert.Equal(t, signin.Expired, signInOf(t, svc, "chatgpt").Account.State)
	_, err = svc.Model(t.Context(), uuid.New(), false)
	require.ErrorIs(t, err, ai.ErrNotConfigured)
}

func TestPlanModelsOfTheAccount(t *testing.T) {
	svc, _, server := newPlanService(t, config.AIConfig{})
	_, err := svc.PlanModels(t.Context(), "chatgpt")
	require.ErrorIs(t, err, ai.ErrNotConfigured)
	assert.Zero(t, server.Requests("GET /v1/models"))
	signIn(t, svc, server, "chatgpt")
	models, err := svc.PlanModels(t.Context(), "chatgpt")
	require.NoError(t, err)
	assert.Equal(t, []llm.PlanModel{{ID: "plan-model-large", Name: "Plan Model Large"}, {ID: "plan-model-small", Name: "Plan Model Small"}}, models)
	_, err = svc.PlanModels(t.Context(), "openai")
	require.ErrorIs(t, err, ai.ErrInvalidSetting)
}

// The user must see why a renewal failed: it can ask for something, such as room on the disk.
func TestPlanModelsAfterAFailedRenewal(t *testing.T) {
	svc, _, server := newPlanService(t, config.AIConfig{})
	server.ExpiresIn = time.Second
	signIn(t, svc, server, "chatgpt")
	server.Intercept = func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	_, err := svc.PlanModels(t.Context(), "chatgpt")
	require.ErrorIs(t, err, ai.ErrProvider)
	assert.ErrorContains(t, err, "renew the ChatGPT sign-in")
}

func TestSignInWithOpenRouter(t *testing.T) {
	svc, _, server := newPlanService(t, config.AIConfig{})
	signIn(t, svc, server, "openrouter")
	keys := providerKeys(t, svc)
	require.Len(t, keys, 1)
	assert.Equal(t, "openrouter", keys[0].Provider)
	assert.Equal(t, ai.KeyFromKeychain, keys[0].Source)
	stored, err := keyring.Get("continua", "openrouter")
	require.NoError(t, err)
	assert.Contains(t, server.Secrets(), stored)
	_, err = svc.SignOut(t.Context(), "openrouter")
	require.ErrorIs(t, err, ai.ErrInvalidSetting)

	t.Setenv("OPENROUTER_API_KEY", "sk-or-of-the-environment")
	_, err = svc.StartSignIn(t.Context(), "openrouter", false)
	require.ErrorIs(t, err, ai.ErrSetByEnv)
}

// A new attempt, of any provider, and a cancel close the listener of the one before.
func TestOneSignInAtATime(t *testing.T) {
	svc, _, server := newPlanService(t, config.AIConfig{})
	first, err := svc.StartSignIn(t.Context(), "chatgpt", false)
	require.NoError(t, err)
	second, err := svc.StartSignIn(t.Context(), "openrouter", false)
	require.NoError(t, err)
	assert.False(t, signInOf(t, svc, "chatgpt").Pending)
	require.NoError(t, svc.CancelSignIn("chatgpt"))
	assert.True(t, signInOf(t, svc, "openrouter").Pending)
	require.NoError(t, svc.CancelSignIn("openrouter"))
	assert.Equal(t, ai.SignIn{Provider: "openrouter"}, signInOf(t, svc, "openrouter"))
	for _, address := range []string{first, second} {
		callback, err := url.Parse(server.Answer(address, signintest.Allow))
		require.NoError(t, err)
		_, err = http.Get(callback.String())
		require.Error(t, err)
	}
	_, err = svc.StartSignIn(t.Context(), "openai", false)
	require.ErrorIs(t, err, ai.ErrInvalidSetting)
}
