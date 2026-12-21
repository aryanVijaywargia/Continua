package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/ai/llm/llmtest"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

// TestMain swaps the OS keychain for go-keyring's in-memory mock: no test reads or
// writes the real keychain.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

// newAIRouter builds the router of a server that cmd/continua would wire with env. On
// Postgres every suite shares ai_settings, so the settings that these tests write are
// cleared before and after each test, and the tests do not run in parallel.
func newAIRouter(t *testing.T, s store.Store, env config.AIConfig, token string) http.Handler {
	t.Helper()
	keyring.MockInit()
	llmtest.ClearKeyEnv(t)
	reset := func() {
		require.NoError(t, s.PutAISettings(context.Background(), map[string]string{
			"provider": "", "base_url": "", "model": "", "fast_model": "", "capabilities": "", "fast_capabilities": "", "consent/api.openai.com": "",
			"daily_token_cap": "",
		}))
	}
	reset()
	t.Cleanup(reset)

	if env.Enabled {
		env.CredentialsFile = filepath.Join(t.TempDir(), "credentials.json")
	}
	server := newConfiguredServer(serverParams{
		Store:  s,
		Config: &config.Config{Server: config.ServerConfig{Host: "127.0.0.1", AuthToken: token}, AI: env},
	})
	return newProjectRouter(server, s)
}

// serveAI sends one request from this machine, unless the test changes RemoteAddr.
func serveAI(t *testing.T, router http.Handler, method, target, body string, edit ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:52100"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, fn := range edit {
		fn(req)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// The /api/ai routes exist only with CONTINUA_AI_PREVIEW=1, and CONTINUA_AI_DISABLED=1
// removes them always. The health answer tells the console which one it is.
func TestAIRoutesFollowTheTwoFlags(t *testing.T) {
	s := testutil.NewStore(t)
	tests := []struct {
		name, preview, disabled string
		want                    int
	}{
		{name: "neither flag", want: http.StatusNotFound},
		{name: "preview", preview: "1", want: http.StatusOK},
		{name: "preview and disabled", preview: "1", disabled: "1", want: http.StatusNotFound},
		{name: "disabled", disabled: "1", want: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CONTINUA_HOME", t.TempDir())
			t.Setenv("DATABASE_URL", "")
			t.Setenv("CONTINUA_AI_PREVIEW", tt.preview)
			t.Setenv("CONTINUA_AI_DISABLED", tt.disabled)
			cfg, err := config.Load()
			require.NoError(t, err)
			router := newAIRouter(t, s, cfg.AI, "")

			assert.Equal(t, tt.want, serveAI(t, router, http.MethodGet, "/api/ai/settings", "").Code)
			assert.Equal(t, tt.want, serveAI(t, router, http.MethodGet, "/api/ai/providers", "").Code)
			assert.Equal(t, tt.want == http.StatusOK, serveAI(t, router, http.MethodPost, "/api/ai/settings/test", "").Code != http.StatusNotFound)
			var health HealthResponse
			require.NoError(t, json.Unmarshal(serveAI(t, router, http.MethodGet, "/api/health", "").Body.Bytes(), &health))
			assert.Equal(t, tt.want == http.StatusOK, health.AI)
		})
	}
}

// replayChat serves one OpenAI chat-completions answer with two tool calls.
func replayChat(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path != "/v1/chat/completions" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"message":"no such route"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[`+
			`{"index":0,"id":"a","type":"function","function":{"name":"ping","arguments":"{\"n\":1}"}},`+
			`{"index":1,"id":"b","type":"function","function":{"name":"ping","arguments":"{\"n\":2}"}}]},"finish_reason":"tool_calls"}]}`+
			"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAISettingsEndpoints(t *testing.T) {
	s := testutil.NewStore(t)
	router := newAIRouter(t, s, config.AIConfig{Enabled: true}, "")
	project := testutil.CreateProject(t, s)
	settingsURL := "/api/ai/settings?project_id=" + project.ID.String()
	srv := replayChat(t)

	rec := serveAI(t, router, http.MethodGet, settingsURL, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	settings := decodeJSONBody[AISettings](t, rec)
	assert.Empty(t, settings.Provider)
	assert.True(t, settings.Redact)
	assert.Len(t, settings.Providers, len(llm.Specs()))
	assert.Equal(t, AIProviderInfo{Name: "anthropic", BaseUrl: "https://api.anthropic.com", NeedsKey: true}, settings.Providers[0])

	rec = serveAI(t, router, http.MethodPost, "/api/ai/settings/test", "")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "ai_not_configured")

	rec = serveAI(t, router, http.MethodPut, settingsURL, `{"provider":"acme"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid_setting")

	rec = serveAI(t, router, http.MethodPut, settingsURL,
		`{"provider":"ollama","base_url":"`+srv.URL+`/v1","model":"qwen3:8b","redact":false}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	settings = decodeJSONBody[AISettings](t, rec)
	assert.Equal(t, "ollama", settings.Provider)
	assert.Equal(t, srv.URL+"/v1", settings.BaseUrl)
	assert.False(t, settings.Redact)
	assert.Empty(t, settings.RemoteHost)
	assert.False(t, settings.ConsentRequired)
	assert.Equal(t, &AICapabilities{ContextWindow: 8192}, settings.Capabilities)

	rec = serveAI(t, router, http.MethodPost, "/api/ai/settings/test", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	caps := decodeJSONBody[AICapabilities](t, rec)
	assert.True(t, caps.Tools)
	assert.True(t, caps.ParallelTools)
	require.NotNil(t, caps.TestedAt)

	rec = serveAI(t, router, http.MethodGet, settingsURL, "")
	settings = decodeJSONBody[AISettings](t, rec)
	assert.Equal(t, &caps, settings.Capabilities, "the measured capabilities are stored")

	rec = serveAI(t, router, http.MethodPut, settingsURL, `{"fast_model":"qwen3:4b"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, &AICapabilities{ContextWindow: 8192}, decodeJSONBody[AISettings](t, rec).FastCapabilities)
	rec = serveAI(t, router, http.MethodPost, "/api/ai/settings/test", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	tested := decodeJSONBody[AISettingsTest](t, rec)
	require.NotNil(t, tested.FastCapabilities)
	assert.True(t, tested.Tools)
	assert.True(t, tested.FastCapabilities.Tools)

	rec = serveAI(t, router, http.MethodPut, settingsURL, `{"daily_token_cap":50000}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, int64(50_000), decodeJSONBody[AISettings](t, rec).DailyTokenCap)

	// The settings of a shared database outlive a test.
	rec = serveAI(t, router, http.MethodPut, settingsURL, `{"trace_runs":false}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, decodeJSONBody[AISettings](t, rec).TraceRuns)
	rec = serveAI(t, router, http.MethodPut, settingsURL, `{"trace_runs":true}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, decodeJSONBody[AISettings](t, rec).TraceRuns)

	rec = serveAI(t, router, http.MethodPut, settingsURL, `{"base_url":"`+srv.URL+`/wrong"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	rec = serveAI(t, router, http.MethodPost, "/api/ai/settings/test", "")
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Contains(t, rec.Body.String(), "no such route")
}

// A local model can load for longer than the server's WriteTimeout.
func TestAISettingsTestOutlivesTheWriteTimeout(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(model.Close)
	env := config.AIConfig{Enabled: true, Provider: "openrouter", BaseURL: model.URL, Model: "m", FastModel: "other"}
	router := newAIRouter(t, testutil.NewStore(t), env, "")
	t.Setenv("OPENROUTER_API_KEY", "test")
	server := httptest.NewUnstartedServer(router)
	server.Config.WriteTimeout = 100 * time.Millisecond
	server.Start()
	t.Cleanup(server.Close)

	resp, err := http.Post(server.URL+"/api/ai/settings/test", "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// A remote provider needs consent, also for a test, and the key goes to the keychain:
// the response shows only its last 4 characters.
func TestAISettingsKeyAndConsent(t *testing.T) {
	s := testutil.NewStore(t)
	router := newAIRouter(t, s, config.AIConfig{Enabled: true}, "")

	rec := serveAI(t, router, http.MethodPut, "/api/ai/settings",
		`{"provider":"openai","model":"gpt-5.4","api_key":"sk-proj-0123456789abcd"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "sk-proj")
	settings := decodeJSONBody[AISettings](t, rec)
	source := AIKeySource("keychain")
	last4 := "abcd"
	assert.Equal(t, AIKey{Set: true, Source: &source, Last4: &last4}, settings.ApiKey)
	assert.Equal(t, "api.openai.com", settings.RemoteHost)
	assert.True(t, settings.ConsentRequired)
	rec = serveAI(t, router, http.MethodPost, "/api/ai/settings/test", "")
	assert.Equal(t, http.StatusConflict, rec.Code, "a test sends the key, so it needs consent")
	assert.Contains(t, rec.Body.String(), "consent_required")

	rec = serveAI(t, router, http.MethodPut, "/api/ai/settings", `{"consent_host":"api.openai.com"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, decodeJSONBody[AISettings](t, rec).ConsentRequired)
}

// Without CONTINUA_AUTH_TOKEN, only this machine may change the AI settings or run a
// test, which sends the stored key. Otherwise a client that reaches the server, such
// as through a local proxy, could point the base URL at its own host and test.
func TestAIChangesComeOnlyFromLoopbackOrWithTheToken(t *testing.T) {
	keys := make(chan string, 4)
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys <- r.Header.Get("x-api-key")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(elsewhere.Close)
	s := testutil.NewStore(t)
	router := newAIRouter(t, s, config.AIConfig{Enabled: true}, "")
	rec := serveAI(t, router, http.MethodPut, "/api/ai/settings", `{"provider":"anthropic","model":"m","api_key":"sk-ant-api03-0123456789"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	remote := func(r *http.Request) { r.RemoteAddr = "192.0.2.10:40000" }
	rec = serveAI(t, router, http.MethodPut, "/api/ai/settings", `{"base_url":"`+elsewhere.URL+`"}`, remote)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "remote_change")
	rec = serveAI(t, router, http.MethodPost, "/api/ai/settings/test", "", remote)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Empty(t, keys, "the key went nowhere")
	rec = serveAI(t, router, http.MethodGet, "/api/ai/settings", "", remote)
	assert.Equal(t, http.StatusOK, rec.Code, "a read is fine")

	// A proxy on this machine connects from loopback; its forwarding header says that the
	// request is not from here, whatever address the header holds.
	for _, header := range []string{"Forwarded", "X-Forwarded-For", "X-Real-IP", "True-Client-IP"} {
		rec = serveAI(t, router, http.MethodPut, "/api/ai/settings", `{"api_key":"sk-ant-api03-other"}`,
			func(r *http.Request) { r.Header.Set(header, "127.0.0.1") })
		assert.Equal(t, http.StatusForbidden, rec.Code, header)
	}
	rec = serveAI(t, router, http.MethodPut, "/api/ai/settings", `{"api_key":"sk-ant-api03-other"}`,
		func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1, 203.0.113.5") })
	assert.Equal(t, http.StatusForbidden, rec.Code)

	router = newAIRouter(t, s, config.AIConfig{Enabled: true}, "s3cret")
	rec = serveAI(t, router, http.MethodPut, "/api/ai/settings", `{"provider":"anthropic","api_key":"sk-ant-api03-0123456789"}`, remote,
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer s3cret") })
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// A setting that the environment sets cannot change through the API.
func TestAISettingsKeepTheEnvironment(t *testing.T) {
	s := testutil.NewStore(t)
	router := newAIRouter(t, s, config.AIConfig{Enabled: true, Provider: "anthropic", Model: "claude-opus-5-5"}, "")

	rec := serveAI(t, router, http.MethodPut, "/api/ai/settings", `{"model":"claude-sonnet-5-5"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "set_by_env")

	rec = serveAI(t, router, http.MethodGet, "/api/ai/settings", "")
	settings := decodeJSONBody[AISettings](t, rec)
	assert.Equal(t, "claude-opus-5-5", settings.Model)
	assert.Equal(t, []string{"provider", "model"}, settings.FromEnv)
}

// aiCallCounter counts the AI queries that reach the store.
type aiCallCounter struct {
	store.Store
	calls atomic.Int32
}

func (c *aiCallCounter) AISettings(ctx context.Context) (map[string]string, error) {
	c.calls.Add(1)
	return c.Store.AISettings(ctx)
}

func (c *aiCallCounter) InterruptAIRuns(ctx context.Context, scope store.Scope, now time.Time, data json.RawMessage) error {
	c.calls.Add(1)
	return c.Store.InterruptAIRuns(ctx, scope, now, data)
}

func (c *aiCallCounter) PutAISettings(ctx context.Context, values map[string]string) error {
	c.calls.Add(1)
	return c.Store.PutAISettings(ctx, values)
}

// A server with AI on runs no AI code and no AI query until the first /api/ai request.
func TestAIStartsOnTheFirstAIRequest(t *testing.T) {
	counter := &aiCallCounter{Store: testutil.NewStore(t)}
	router := newAIRouter(t, counter, config.AIConfig{Enabled: true}, "")
	counter.calls.Store(0)

	require.Equal(t, http.StatusOK, serveAI(t, router, http.MethodGet, "/api/health", "").Code)
	require.Equal(t, http.StatusOK, serveAI(t, router, http.MethodGet, "/api/projects", "").Code)

	assert.Zero(t, counter.calls.Load(), "no AI query before an /api/ai request")
	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	assert.NotContains(t, string(stacks), "continua/internal/ai", "no AI goroutine before an /api/ai request")

	require.Equal(t, http.StatusOK, serveAI(t, router, http.MethodGet, "/api/ai/settings", "").Code)
	assert.Positive(t, counter.calls.Load())
}

// A provider that is not the selected one can get a key, and no answer or log line holds it.
func TestAIProviderKeys(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(logger) })
	router := newAIRouter(t, testutil.NewStore(t), config.AIConfig{Enabled: true}, "")
	const key = "sk-mistral-0123456789"
	keysOf := func(rec *httptest.ResponseRecorder) []AIProviderKey {
		t.Helper()
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), key)
		return decodeJSONBody[AIProviders](t, rec).Keys
	}

	rec := serveAI(t, router, http.MethodGet, "/api/ai/providers", "")
	assert.Contains(t, rec.Body.String(), `"keys":[]`)
	assert.Len(t, decodeJSONBody[AIProviders](t, rec).Providers, len(llm.Specs()))

	keychain, last4 := AIKeySource("keychain"), "6789"
	want := []AIProviderKey{{Provider: "mistral", ApiKey: AIKey{Set: true, Source: &keychain, Last4: &last4}}}
	assert.Equal(t, want, keysOf(serveAI(t, router, http.MethodPut, "/api/ai/providers/mistral/key", `{"api_key":"`+key+`"}`)))
	settings := decodeJSONBody[AISettings](t, serveAI(t, router, http.MethodGet, "/api/ai/settings", ""))
	assert.Empty(t, settings.Provider, "the key selects no provider")

	for _, tt := range []struct {
		name, provider, body string
		edit                 func(*http.Request)
		status               int
		code                 string
	}{
		{name: "unknown provider", provider: "acme", body: `{"api_key":"` + key + `"}`, status: http.StatusBadRequest, code: "invalid_setting"},
		{name: "no base URL", provider: "azure", body: `{"api_key":"` + key + `"}`, status: http.StatusBadRequest, code: "invalid_setting"},
		{name: "no key", provider: "mistral", body: `{}`, status: http.StatusBadRequest, code: "invalid_setting"},
		{name: "a key of the environment", provider: "openai", body: `{"api_key":""}`, status: http.StatusConflict, code: "set_by_env"},
		{name: "another machine", provider: "mistral", body: `{"api_key":""}`,
			edit: func(r *http.Request) { r.RemoteAddr = "192.0.2.10:40000" }, status: http.StatusForbidden, code: "remote_change"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("OPENAI_API_KEY", "sk-of-the-environment")
			edit := []func(*http.Request){}
			if tt.edit != nil {
				edit = append(edit, tt.edit)
			}
			rec := serveAI(t, router, http.MethodPut, "/api/ai/providers/"+tt.provider+"/key", tt.body, edit...)
			assert.Equal(t, tt.status, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.code)
			assert.NotContains(t, rec.Body.String(), key)
		})
	}

	require.NoError(t, keyring.Delete("continua", "mistral"))
	require.NoError(t, keyring.Set("continua", "deepseek", "sk-deepseek-456789"))
	assert.Equal(t, want, keysOf(serveAI(t, router, http.MethodGet, "/api/ai/providers", "")), "the list reads no keychain")
	want[0].Provider = "deepseek"
	assert.Equal(t, want, keysOf(serveAI(t, router, http.MethodPost, "/api/ai/providers/check", "")))

	keyring.MockInitWithError(errors.New("locked"))
	t.Cleanup(keyring.MockInit)
	for _, request := range [][3]string{
		{http.MethodPost, "/api/ai/providers/check", ""},
		{http.MethodPut, "/api/ai/providers/deepseek/key", `{"api_key":""}`},
		{http.MethodPut, "/api/ai/providers/deepseek/key", `{"api_key":""}`},
	} {
		rec = serveAI(t, router, request[0], request[1], request[2])
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Contains(t, rec.Body.String(), "keychain_failed")
	}
	assert.Equal(t, want, keysOf(serveAI(t, router, http.MethodGet, "/api/ai/providers", "")), "the keychain still has the key")

	keyring.MockInit()
	assert.Empty(t, keysOf(serveAI(t, router, http.MethodPut, "/api/ai/providers/deepseek/key", `{"api_key":""}`)))
	assert.NotContains(t, logs.String(), key)
}
