package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

const mcpToken = "mcp-token"

// newMCPServer starts a server that cmd/continua would wire with the AI features on or off
// and mcpToken set, and returns its URL.
func newMCPServer(t *testing.T, s store.Store, preview bool) string {
	t.Helper()
	server := newConfiguredServer(serverParams{Store: s, Version: "1.2.3", Config: &config.Config{
		Server: config.ServerConfig{Host: "127.0.0.1", AllowedHosts: []string{"continua.example.com"}, AuthToken: mcpToken},
		AI:     config.AIConfig{Enabled: preview},
	}})
	srv := httptest.NewServer(NewRouter(server, middleware.NewLocalProjectResolver(s)))
	t.Cleanup(srv.Close)
	return srv.URL
}

// withHeaders adds headers to each request of an HTTP client.
type withHeaders map[string]string

func (h withHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for name, value := range h {
		r.Header.Set(name, value)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func connectMCP(t *testing.T, endpoint string, headers withHeaders) *mcp.ClientSession {
	t.Helper()
	headers["Authorization"] = "Bearer " + mcpToken
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: headers}}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	return client
}

// listedTraces calls list_traces and returns the traces.
func listedTraces(t *testing.T, client *mcp.ClientSession) []map[string]any {
	t.Helper()
	result, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_traces"})
	require.NoError(t, err)
	text := result.Content[0].(*mcp.TextContent).Text
	require.False(t, result.IsError, text)
	var answer struct{ Traces []map[string]any }
	require.NoError(t, json.Unmarshal([]byte(text), &answer))
	return answer.Traces
}

// /v1/mcp reads the project that the request names, as the API does, redacts with that
// project's setting, and links to the address that the client used.
func TestMCPReadsTheProjectOfTheRequest(t *testing.T) {
	s := testutil.NewStore(t)
	url := newMCPServer(t, s, true)
	project, other := testutil.CreateProject(t, s), testutil.CreateProject(t, s)
	for _, p := range []store.Project{project, other} {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: p.ID, TraceID: "trace-of-" + p.Name, Name: testutil.StrPtr("mail ann@example.com"),
		})
	}

	for name, client := range map[string]*mcp.ClientSession{
		"project_id": connectMCP(t, url+"/v1/mcp?project_id="+project.ID.String(), withHeaders{}),
		"the header": connectMCP(t, url+"/v1/mcp", withHeaders{middleware.ProjectHeader: project.Name}),
	} {
		traces := listedTraces(t, client)
		require.Len(t, traces, 1, name)
		id := testutil.TraceByExternalID(t, s, project.ID, "trace-of-"+project.Name).ID.String()
		assert.Equal(t, id, traces[0]["id"], name)
		assert.Equal(t, url+"/traces/"+id+"?project_id="+project.ID.String(), traces[0]["url"], name)
		assert.Equal(t, "mail [EMAIL_1]", traces[0]["name"], name)
		assert.Equal(t, "1.2.3", client.InitializeResult().ServerInfo.Version, name)
		assert.Contains(t, client.InitializeResult().Instructions, "The numbers start again in each result", name)
	}

	proxied := connectMCP(t, url+"/v1/mcp?project_id="+other.ID.String(), withHeaders{"X-Forwarded-Proto": "https"})
	require.NoError(t, s.PutAISettings(context.Background(), map[string]string{"redact/" + other.ID.String(): "off"}))
	traces := listedTraces(t, proxied)
	require.Len(t, traces, 1)
	assert.Equal(t, "mail ann@example.com", traces[0]["name"], "the setting applies to the next call")
	assert.True(t, strings.HasPrefix(traces[0]["url"].(string), strings.Replace(url, "http://", "https://", 1)+"/traces/"))
}

// /v1/mcp sits behind the guard, the token and the preview flag, as the rest of the API,
// and speaks to clients of older protocol versions.
func TestMCPRequestChecks(t *testing.T) {
	s := testutil.NewStore(t)
	on, off := newMCPServer(t, s, true), newMCPServer(t, s, false)
	for _, tc := range []struct {
		name         string
		url          string
		method       string
		host, origin string
		noToken      bool
		want         int
		wantBody     string
	}{
		{name: "a client", url: on + "/v1/mcp", want: http.StatusOK, wantBody: `"list_traces"`},
		{name: "a client of an allowed host", url: on + "/v1/mcp", host: "continua.example.com", origin: "https://continua.example.com", want: http.StatusOK, wantBody: `"list_traces"`},
		{name: "no token", url: on + "/v1/mcp", noToken: true, want: http.StatusUnauthorized},
		{name: "no token on a read", url: on + "/v1/mcp", method: http.MethodGet, noToken: true, want: http.StatusUnauthorized},
		{name: "a rebinding page", url: on + "/v1/mcp", host: "evil.example", want: http.StatusForbidden, wantBody: "host_not_allowed"},
		{name: "a page of another site", url: on + "/v1/mcp", origin: "http://evil.example", want: http.StatusForbidden, wantBody: "origin_not_allowed"},
		{name: "an unknown project", url: on + "/v1/mcp?project_id=01a276ed-7dbb-730d-8b9c-91fa106b5c06", want: http.StatusNotFound, wantBody: "project_not_found"},
		{name: "a stream", url: on + "/v1/mcp", method: http.MethodGet, want: http.StatusMethodNotAllowed},
		{name: "the preview is off", url: off + "/v1/mcp", want: http.StatusNotFound, wantBody: "no API route answers"},
		{name: "the path of the engine", url: on + "/mcp/files", want: http.StatusNotImplemented, wantBody: "engine_unavailable"},
		{name: "a stream of the engine without a token", url: on + "/mcp/files", method: http.MethodGet, noToken: true,
			want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			method := tc.method
			if method == "" {
				method = http.MethodPost
			}
			req := httptest.NewRequest(method, tc.url, strings.NewReader(`{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}`))
			req.RequestURI = ""
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("MCP-Protocol-Version", "2025-06-18")
			if !tc.noToken {
				req.Header.Set("Authorization", "Bearer "+mcpToken)
			}
			if tc.host != "" {
				req.Host = tc.host
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer func() { require.NoError(t, resp.Body.Close()) }()
			var body strings.Builder
			require.NoError(t, resp.Write(&body))
			assert.Equal(t, tc.want, resp.StatusCode, body.String())
			assert.Contains(t, body.String(), tc.wantBody)
		})
	}
}
