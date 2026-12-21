package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/continua-ai/continua/internal/ai/llm/llmtest"
	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
	"github.com/continua-ai/continua/internal/testutil"
	"github.com/continua-ai/continua/internal/tools"
)

// semanticWorld is a server on a new SQLite file, with a fake embedding model.
type semanticWorld struct {
	store   store.Store
	url     string
	model   *llmtest.EmbedServer
	project uuid.UUID
}

// meaning is the vector of a text: one dimension for money, one for speed and one for the
// rest.
func meaning(text string) []float32 {
	vector := []float32{0, 0, 0.1}
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return r < 'a' || r > 'z' }) {
		switch word {
		case "refund", "money", "payment", "card":
			vector[0]++
		case "slow", "timeout", "latency":
			vector[1]++
		}
	}
	return vector
}

func newSemanticWorld(t *testing.T) *semanticWorld {
	t.Helper()
	s, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	w := &semanticWorld{store: s, model: llmtest.NewEmbedServer(t, meaning), project: testutil.CreateProject(t, s).ID}
	w.url = startAIServer(t, s)
	return w
}

// startAIServer starts a server without a bearer token and returns its URL.
func startAIServer(t *testing.T, s store.Store) string {
	t.Helper()
	keyring.MockInit()
	server := newConfiguredServer(serverParams{Store: s, Config: &config.Config{
		Server: config.ServerConfig{Host: "127.0.0.1"},
		AI:     config.AIConfig{Enabled: true, CredentialsFile: filepath.Join(t.TempDir(), "credentials.json")},
	}})
	srv := httptest.NewServer(NewRouter(server, middleware.NewLocalProjectResolver(s)))
	t.Cleanup(srv.Close)
	t.Cleanup(server.StopAI)
	return srv.URL
}

func (w *semanticWorld) call(t *testing.T, method, path, body string, headers withHeaders) (status int, answer string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, w.url+path+"?project_id="+w.project.String(), strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: headers}).Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(data)
}

func (w *semanticWorld) turnOn(t *testing.T) {
	t.Helper()
	status, answer := w.call(t, http.MethodPut, "/api/ai/semantic",
		`{"enabled":true,"provider":"ollama","model":"fake","base_url":"`+w.model.URL+`"}`, nil)
	require.Equal(t, http.StatusOK, status, answer)
}

// seed adds a trace with one failed tool span of the same name.
func (w *semanticWorld) seed(t *testing.T, name, message string) {
	t.Helper()
	trace := testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: w.project, TraceID: "t-" + name, Name: &name})
	testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
		ProjectID: w.project, TraceID: trace.ID, SpanID: "s-" + name, Name: name, Type: "tool", Status: "failed",
		StatusMessage: &message, Level: "default", StartTime: trace.ServerReceivedAt,
	})
}

func searched[T any](t *testing.T, w *semanticWorld, path, body string) T {
	t.Helper()
	status, answer := w.call(t, http.MethodPost, path, body, nil)
	require.Equal(t, http.StatusOK, status, answer)
	var parsed T
	require.NoError(t, json.Unmarshal([]byte(answer), &parsed))
	return parsed
}

// spanNames returns the names of the hits of a span search.
func (w *semanticWorld) spanNames(t *testing.T, body string) (names []string, resp SpanSearchResponse) {
	t.Helper()
	resp = searched[SpanSearchResponse](t, w, "/api/spans/search", body)
	for i := range resp.Spans {
		names = append(names, resp.Spans[i].Name)
	}
	return names, resp
}

func (w *semanticWorld) traceNames(t *testing.T, body string) (names []string, resp TraceSearchResponse) {
	t.Helper()
	resp = searched[TraceSearchResponse](t, w, "/api/traces/search", body)
	for i := range resp.Traces {
		names = append(names, resp.Traces[i].Name)
	}
	return names, resp
}

func TestSearchModes(t *testing.T) {
	w := newSemanticWorld(t)
	w.turnOn(t)
	w.seed(t, "charge", "payment card declined, then a slow answer")
	w.seed(t, "payout", "money went to another card")
	w.seed(t, "fetch", "latency")
	w.seed(t, "refund-policy", "timeout of the document")

	names, resp := w.spanNames(t, `{"query":"refund"}`)
	assert.Equal(t, []string{"refund-policy"}, names)
	assert.Nil(t, resp.IndexCoverage)
	require.Empty(t, w.model.Requests(), "keyword is the default, and needs no model")

	names, resp = w.spanNames(t, `{"query":"refund","mode":"semantic"}`)
	assert.Equal(t, []string{"payout", "charge", "refund-policy", "fetch"}, names)
	assert.InDelta(t, 1, *resp.IndexCoverage, 0)
	// refund-policy is the only one by keyword and third by meaning.
	names, resp = w.spanNames(t, `{"query":"refund","mode":"hybrid"}`)
	assert.Equal(t, []string{"refund-policy", "payout", "charge", "fetch"}, names)
	assert.Equal(t, "«refund»-policy", *resp.Spans[0].Snippet)
	names, _ = w.traceNames(t, `{"query":"refund","mode":"hybrid"}`)
	assert.Equal(t, []string{"refund-policy", "payout", "charge", "fetch"}, names)

	// A filter that only the last one passes finds it.
	names, _ = w.traceNames(t, `{"query":"refund","mode":"semantic","filters":[{"field":"name","op":"eq","value":"fetch"}]}`)
	assert.Equal(t, []string{"fetch"}, names)

	// The pages hold each trace once, and the last one has no cursor.
	var paged []string
	body := `{"query":"refund","mode":"hybrid","limit":3}`
	for {
		names, page := w.traceNames(t, body)
		assert.Equal(t, 4, page.Total)
		paged = append(paged, names...)
		if page.NextCursor == nil {
			break
		}
		body = `{"query":"refund","mode":"hybrid","limit":3,"cursor":"` + *page.NextCursor + `"}`
	}
	assert.Equal(t, []string{"refund-policy", "payout", "charge", "fetch"}, paged)
	assert.Len(t, w.model.Requests(), 2, "one for the query and one for the documents")
}

// A row in two lists is over one that is first in a single list, and equal scores keep the
// order of the lists.
func TestFuse(t *testing.T) {
	t.Parallel()
	ids := make([]uuid.UUID, 5)
	for i := range ids {
		ids[i] = uuid.New()
	}
	a, b, c, d, e := ids[0], ids[1], ids[2], ids[3], ids[4]
	fused := fuse([][]uuid.UUID{{a, b, c}, {d, c, e}}, func(id *uuid.UUID) uuid.UUID { return *id })
	assert.Equal(t, []uuid.UUID{c, a, d, b, e}, fused)
	assert.Empty(t, fuse([][]uuid.UUID{nil, nil}, func(id *uuid.UUID) uuid.UUID { return *id }))
}

func TestSearchModeErrors(t *testing.T) {
	w := newSemanticWorld(t)
	w.seed(t, "charge", "declined")
	expect := func(status int, code, path, body string, headers withHeaders) {
		t.Helper()
		got, answer := w.call(t, http.MethodPost, path, body, headers)
		assert.Equal(t, status, got, answer)
		assert.Contains(t, answer, `"`+code+`"`)
	}
	const spans, traces, query = "/api/spans/search", "/api/traces/search", `{"query":"refund","mode":"semantic"}`
	expect(http.StatusConflict, "semantic_off", spans, query, nil)
	w.turnOn(t)
	expect(http.StatusBadRequest, "invalid_request", traces, `{"mode":"hybrid"}`, nil)
	expect(http.StatusBadRequest, "invalid_request", traces, `{"query":"a","mode":"fuzzy"}`, nil)
	expect(http.StatusBadRequest, "invalid_cursor", spans, `{"query":"a","mode":"semantic","cursor":"!"}`, nil)
	expect(http.StatusBadRequest, "invalid_filter", spans, `{"query":"a","mode":"semantic","filters":[{"field":"x","op":"eq","value":"1"}]}`, nil)
	expect(http.StatusForbidden, "remote_client", spans, query, withHeaders{"X-Forwarded-For": "203.0.113.5"})
	require.Empty(t, w.model.Requests())

	w.model.Answer(func(*llmtest.EmbedRequest) int { return http.StatusNotFound })
	expect(http.StatusBadGateway, "provider_error", spans, query, nil)
	w.model.Answer(nil)
	require.NoError(t, w.store.PutAISettings(context.Background(), map[string]string{"daily_token_cap": "1"}))
	expect(http.StatusTooManyRequests, "daily_token_cap", spans, query, nil)

	// A store without vectors, as the Postgres store is.
	w.url = startAIServer(t, struct{ store.Store }{w.store})
	expect(http.StatusNotImplemented, "semantic_unsupported", traces, query, nil)
	expect(http.StatusOK, "traces", traces, `{"query":"charge","mode":"keyword"}`, nil)
	status, answer := w.call(t, http.MethodGet, "/api/ai/semantic", "", nil)
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, answer, `"supported":false`)
	status, _ = w.call(t, http.MethodPut, "/api/ai/semantic", `{"enabled":false}`, nil)
	assert.Equal(t, http.StatusNotImplemented, status)
}

// An MCP client gets redacted hits, cannot search for a secret, and needs this machine as
// the API does.
func TestSemanticSearchOverMCP(t *testing.T) {
	w := newSemanticWorld(t)
	w.turnOn(t)
	w.seed(t, "charge", "payment of ann@example.com declined")
	call := func(client *mcp.ClientSession, query string) (string, bool) {
		result, err := client.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "search_spans", Arguments: map[string]any{"query": query, "mode": "semantic"},
		})
		require.NoError(t, err)
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
	endpoint := w.url + "/v1/mcp?project_id=" + w.project.String()
	client := connectMCP(t, endpoint, withHeaders{})
	text, failed := call(client, "refund for ann@example.com")
	assert.True(t, failed)
	assert.Contains(t, text, "secret or personal data")
	text, failed = call(connectMCP(t, endpoint, withHeaders{"X-Forwarded-For": "203.0.113.5"}), "refund")
	assert.True(t, failed)
	assert.Contains(t, text, "only for clients on this machine")
	require.Empty(t, w.model.Requests())

	text, failed = call(client, "refund")
	require.False(t, failed, text)
	assert.Contains(t, text, "payment of [EMAIL_1] declined")
	assert.Contains(t, text, `"index_coverage":1`)
	for _, document := range w.model.Texts() {
		assert.NotContains(t, document, "ann@")
	}
}

// The limits of an AI run hold for a search by meaning: they cut the candidates, not the
// answer.
func TestSemanticSearchInALimitedRun(t *testing.T) {
	w := newSemanticWorld(t)
	w.turnOn(t)
	w.seed(t, "charge", "payment card declined")
	name, message := "fetch", "latency"
	trace := testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: w.project, TraceID: "t-fetch", Name: &name, Status: "failed"})
	testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
		ProjectID: w.project, TraceID: trace.ID, SpanID: "s-fetch", Name: name, Type: "tool", Status: "failed",
		StatusMessage: &message, Level: "default", StartTime: trace.ServerReceivedAt,
	})
	router := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		status, answer := w.call(t, r.Method, r.URL.Path, string(body), nil)
		rw.WriteHeader(status)
		_, _ = io.WriteString(rw, answer)
	})
	dispatcher := tools.NewDispatcher(router, tools.OnlyTraces(tools.TraceFilter{Status: "failed"}))
	for _, tool := range []string{"search_spans", "search_traces"} {
		for _, mode := range []string{"semantic", "hybrid"} {
			result, err := dispatcher.Call(context.Background(), w.project, tool, json.RawMessage(`{"query":"refund","mode":"`+mode+`"}`))
			require.NoError(t, err)
			assert.Contains(t, string(result), `"name":"fetch"`, "%s %s", tool, mode)
			assert.NotContains(t, string(result), "charge", "%s %s", tool, mode)
		}
	}
}

func TestSemanticSettings(t *testing.T) {
	w := newSemanticWorld(t)
	w.seed(t, "charge", "declined")
	read := func() AISemanticSettings {
		t.Helper()
		status, answer := w.call(t, http.MethodGet, "/api/ai/semantic", "", nil)
		require.Equal(t, http.StatusOK, status, answer)
		var settings AISemanticSettings
		require.NoError(t, json.Unmarshal([]byte(answer), &settings))
		return settings
	}
	settings := read()
	assert.True(t, settings.Supported)
	assert.False(t, settings.Enabled)
	assert.Equal(t, AISemanticIndex{RemainingDocuments: 2, RemainingTokens: 7}, settings.Index, "the estimate needs no index")
	providers := make([]string, len(settings.Providers))
	for i, provider := range settings.Providers {
		providers[i] = provider.Name
	}
	assert.Equal(t, []string{
		"openai", "gemini", "mistral", "fireworks", "openrouter", "vercel", "huggingface", "azure", "ollama", "lmstudio", "llamacpp", "custom-openai",
	}, providers)

	status, answer := w.call(t, http.MethodPut, "/api/ai/semantic", `{"enabled":true}`, withHeaders{"X-Forwarded-For": "203.0.113.5"})
	assert.Equal(t, http.StatusForbidden, status, answer)
	status, answer = w.call(t, http.MethodPut, "/api/ai/semantic", `{"enabled":true,"provider":"anthropic"}`, nil)
	assert.Equal(t, http.StatusBadRequest, status, answer)

	w.turnOn(t)
	w.spanNames(t, `{"query":"refund","mode":"semantic"}`)
	settings = read()
	assert.Equal(t, AISemanticIndex{Stored: true, Documents: 2, Coverage: 1}, settings.Index)
	assert.Equal(t, int64(3), settings.TokensToday)

	status, answer = w.call(t, http.MethodPut, "/api/ai/semantic", `{"model":"fake-2"}`, nil)
	require.Equal(t, http.StatusOK, status, answer)
	settings = read()
	assert.True(t, settings.Index.Stored, "the vectors of the earlier model are still in the file")
	assert.Zero(t, settings.Index.Documents)
	status, answer = w.call(t, http.MethodDelete, "/api/ai/semantic/index", "", nil)
	require.Equal(t, http.StatusOK, status, answer)
	assert.False(t, read().Index.Stored)

	// Redaction deletes the vectors of the texts with their secrets, and only those.
	for _, step := range []struct {
		redact string
		stored bool
	}{{"false", true}, {"true", false}, {"true", true}} {
		if step.stored {
			w.spanNames(t, `{"query":"refund","mode":"semantic"}`)
		}
		status, answer = w.call(t, http.MethodPut, "/api/ai/settings", `{"redact":`+step.redact+`}`, nil)
		require.Equal(t, http.StatusOK, status, answer)
		assert.Equal(t, step.stored, read().Index.Stored, step)
	}
}
