package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/store/sqlite"
	"github.com/continua-ai/continua/internal/testutil"
	"github.com/continua-ai/continua/internal/tools"
)

// mcpClient is a client of a `continua mcp serve` process. The client reads the standard
// output of the process as JSON-RPC messages and fails on any other line.
type mcpClient struct {
	*mcp.ClientSession
	stderr *bytes.Buffer
}

// startMCP starts continua mcp serve with args and the environment of the test.
func startMCP(t *testing.T, args ...string) *mcpClient {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	client := &mcpClient{stderr: &bytes.Buffer{}}
	cmd := exec.Command(self, append([]string{"mcp", "serve"}, args...)...)
	cmd.Env = append(os.Environ(), testProgramEnv+"=continua")
	cmd.Stderr = client.stderr
	client.ClientSession, err = mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).
		Connect(context.Background(), &mcp.CommandTransport{Command: cmd}, nil)
	require.NoError(t, err)
	return client
}

// stop ends the process as a client does, and checks that it logged nothing.
func (c *mcpClient) stop(t *testing.T) {
	t.Helper()
	require.NoError(t, c.Close(), "the process must exit with status 0 when its input ends")
	assert.Empty(t, c.stderr.String())
}

// result calls a tool, decodes its result into out and returns the text of the result.
func (c *mcpClient) result(t *testing.T, tool string, args map[string]any, out any) string {
	t.Helper()
	result, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	require.NoError(t, err)
	text := result.Content[0].(*mcp.TextContent).Text
	require.False(t, result.IsError, "%s: %s", tool, text)
	require.NoError(t, json.Unmarshal([]byte(text), out))
	return text
}

// setMCPTestEnv loads the sample traces into a new home with the AI preview on, and
// returns the home.
func setMCPTestEnv(t *testing.T) string {
	t.Helper()
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("CONTINUA_AI_PREVIEW", "1")
	t.Setenv("CONTINUA_AI_DISABLED", "")
	runDemoCommand(t)
	return home
}

// demoToolArgs returns the values of testutil.ToolArgs for the failed sample trace, with
// candidateID as the trace to compare it with.
func demoToolArgs(t *testing.T, c *mcpClient, candidateID string) map[string]any {
	t.Helper()
	var traces struct {
		Traces []struct {
			ID        string
			SessionID string `json:"session_id"`
		}
	}
	c.result(t, "list_traces", map[string]any{"status": "failed"}, &traces)
	require.Len(t, traces.Traces, 1)
	trace := traces.Traces[0]
	var spans struct{ Spans []struct{ ID string } }
	c.result(t, "list_spans", map[string]any{"id": trace.ID}, &spans)
	require.NotEmpty(t, spans.Spans)
	return map[string]any{
		"/api/traces/": trace.ID, "/api/sessions/": trace.SessionID, "span_uuid": spans.Spans[0].ID,
		"baseline_trace_id": trace.ID, "candidate_trace_id": candidateID,
		"pattern": "stalled",
		"query":   "stalled",                              // search_spans (#614)
		"entity":  "spans", "measures": []string{"count"}, // aggregate (#616)
		"start_time_from": "2026-01-01T00:00:00Z", "start_time_to": "2100-01-01T00:00:00Z",
	}
}

// A coding agent that starts continua mcp serve gets every tool of the registry on the
// sample traces, with no server and with one that runs.
func TestMCPServeRunsEveryTool(t *testing.T) {
	setMCPTestEnv(t)
	// A sample session holds one trace, and compare_sessions needs two.
	handler, stop := startServer(t, serveOptions{out: &bytes.Buffer{}})
	demo := "project_id=" + demoProjectID(t, handler)
	rec := serveLoopback(handler, http.MethodPost, "/v1/ingest?"+demo,
		`{"batch_key":"second","traces":[{"trace_id":"second","name":"second run","session_id":"demo-incident","status":"completed"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var added api.TraceList
	getJSON(t, handler, "/api/traces?q=second+run&"+demo, &added)
	require.Len(t, added.Traces, 1)
	rec = serveLoopback(handler, http.MethodPost, "/v1/runs?"+demo, `{"origin":"sdk","name":"release"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var run api.Run
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &run))
	stop()

	const alert = "Agent workflow stalled: no step completed in 10 minutes"
	for _, withServer := range []bool{false, true} {
		if withServer {
			startServerProcess(t)
		}
		client := startMCP(t, "--project", "demo")
		list, err := client.ListTools(context.Background(), nil)
		require.NoError(t, err)
		require.Len(t, list.Tools, len(tools.Registry))

		values := demoToolArgs(t, client, added.Traces[0].Id.String())
		values["/v1/runs/"] = run.Id
		for i := range tools.Registry {
			tool := &tools.Registry[i]
			args := testutil.ToolArgs(t, tool.InputSchema, tool.Path, values)
			var result map[string]any
			text := client.result(t, tool.Name, args, &result)
			assert.Equal(t, "untrusted_trace_data", result["content_trust"], tool.Name)
			assert.NotContains(t, text, alert, tool.Name)
			assert.LessOrEqual(t, len(text), tool.MaxResultBytes, tool.Name)

			if len(tool.Untrusted) > 0 {
				args["include_payload"] = true
				text = client.result(t, tool.Name, args, &result)
				assert.LessOrEqual(t, len(text), tool.MaxResultBytes, tool.Name)
			}
		}

		var trace struct {
			URL   string
			Input struct{ Text string }
		}
		client.result(t, "get_trace", map[string]any{"id": values["/api/traces/"], "include_payload": true}, &trace)
		assert.Equal(t, `{"alert":"`+alert+`"}`, trace.Input.Text)
		assert.True(t, strings.HasPrefix(trace.URL, "http://127.0.0.1:"), trace.URL)
		client.stop(t)
	}
}

// --no-payloads removes include_payload from every tool, and --console-url starts every
// link.
func TestMCPServeFlags(t *testing.T) {
	setMCPTestEnv(t)
	client := startMCP(t, "--project", "demo", "--no-payloads", "--console-url", "https://traces.example.com/")
	list, err := client.ListTools(context.Background(), nil)
	require.NoError(t, err)
	for _, tool := range list.Tools {
		assert.NotContains(t, tool.InputSchema.(map[string]any)["properties"], "include_payload", tool.Name)
	}
	result, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_traces", Arguments: map[string]any{"include_payload": true}})
	require.NoError(t, err)
	assert.True(t, result.IsError)
	var traces struct{ Traces []struct{ URL string } }
	client.result(t, "list_traces", nil, &traces)
	require.Len(t, traces.Traces, 3)
	assert.True(t, strings.HasPrefix(traces.Traces[0].URL, "https://traces.example.com/traces/"), traces.Traces[0].URL)
	client.stop(t)
}

// With --no-payloads, find_in_trace and get_span give no sign of whether payload text
// matches a guess. QA read an API key from a span's input, one guess at a time, when they
// did (#697). find_in_trace still searches the span names.
func TestMCPServeWithoutPayloadsAnswersNoGuess(t *testing.T) {
	setMCPTestEnv(t)
	// The sample span plan_first_check has this in its input, and this key in its output.
	const right, wrong = "Plan the first dependency", "Plan the last dependency"
	const rightKey, wrongKey = "output.first_check", "output.last_check"

	ask := func(c *mcpClient, tool string, args map[string]any) (text string, isError bool) {
		t.Helper()
		result, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
		require.NoError(t, err)
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
	type guess struct {
		tool        string
		right, miss map[string]any
	}
	guesses := func(c *mcpClient) []guess {
		values := demoToolArgs(t, c, "")
		id, span := values["/api/traces/"], values["span_uuid"]
		find := func(pattern string, fields ...any) map[string]any {
			args := map[string]any{"id": id, "pattern": pattern}
			if len(fields) > 0 {
				args["fields"] = fields[0]
			}
			return args
		}
		read := func(name string, value any) map[string]any {
			return map[string]any{"id": id, "span_uuid": span, name: value}
		}
		return []guess{
			{"find_in_trace", find(right), find(wrong)},
			{"get_span", read("grep", right), read("grep", wrong)},
			{"get_span", read("json_path", rightKey), read("json_path", wrongKey)},
			{"get_span", read("max_chars", 10), read("max_chars", 10000)},
			{"get_span", read("offset", 10), read("offset", 10000)},
			{"find_in_trace", find(right, nil), find(wrong, nil)},
			{"find_in_trace", find(right, []string{}), find(wrong, []string{})},
			{"find_in_trace", find(right, "input"), find(wrong, "input")},
			{"find_in_trace", find(right, []string{"input"}), find(wrong, []string{"input"})},
			{"find_in_trace", find(right, []string{"name", "input"}), find(wrong, []string{"name", "input"})},
			{"find_in_trace", find(right, []any{nil}), find(wrong, []any{nil})},
			{"find_in_trace", find(right, "name,input"), find(wrong, "name,input")},
		}
	}

	open := startMCP(t, "--project", "demo")
	for _, g := range guesses(open)[:5] {
		right, _ := ask(open, g.tool, g.right)
		miss, _ := ask(open, g.tool, g.miss)
		assert.NotEqual(t, miss, right, "%s %v must tell a right guess without --no-payloads, or this test checks nothing", g.tool, g.right)
	}
	open.stop(t)

	closed := startMCP(t, "--project", "demo", "--no-payloads")
	for _, g := range guesses(closed) {
		right, rightIsError := ask(closed, g.tool, g.right)
		miss, missIsError := ask(closed, g.tool, g.miss)
		assert.Equal(t, missIsError, rightIsError, "%s %v", g.tool, g.right)
		assert.Equal(t, miss, right, "%s %v", g.tool, g.right)
		if g.tool == "get_span" {
			assert.True(t, rightIsError, "%v", g.right)
		}
	}
	for _, fields := range []any{nil, []string{"name"}, []string{"name", "status_message"}} {
		var found struct{ Matches []struct{ Field string } }
		closed.result(t, "find_in_trace", map[string]any{
			"id": demoToolArgs(t, closed, "")["/api/traces/"], "pattern": "plan_first", "fields": fields,
		}, &found)
		require.Len(t, found.Matches, 1, "%v", fields)
		assert.Equal(t, "name", found.Matches[0].Field)
	}
	closed.stop(t)
}

// The process redacts with the project's setting, which it reads at each call. An idle
// process does not hold the database: continua reset deletes it, and the next call says
// that it is gone.
func TestMCPServeOpensTheDatabaseForEachCall(t *testing.T) {
	home := setMCPTestEnv(t)
	handler, stop := startServer(t, serveOptions{out: &bytes.Buffer{}})
	rec := serveLoopback(handler, http.MethodPost, "/v1/ingest", `{"batch_key":"pii","traces":[{"trace_id":"pii","name":"mail ann@example.com"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stop()

	client := startMCP(t)
	var traces struct{ Traces []struct{ Name string } }
	client.result(t, "list_traces", nil, &traces)
	require.Len(t, traces.Traces, 1, "the default project")
	assert.Equal(t, "mail [EMAIL_1]", traces.Traces[0].Name)

	ctx := context.Background()
	path := filepath.Join(home, "continua.db")
	s, err := sqlite.Open(ctx, path)
	require.NoError(t, err)
	project, err := s.GetProjectByName(ctx, "default")
	require.NoError(t, err)
	require.NoError(t, s.PutAISettings(ctx, map[string]string{"redact/" + project.ID.String(): "off"}))
	require.NoError(t, s.Close())
	client.result(t, "list_traces", nil, &traces)
	assert.Equal(t, "mail ann@example.com", traces.Traces[0].Name)

	_, err = runCommand(t, strings.NewReader(""), "reset", "--yes")
	require.NoError(t, err)
	result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "list_traces"})
	require.NoError(t, err)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content[0].(*mcp.TextContent).Text, path)
	assert.NoFileExists(t, path, "a call must not create the database")
	client.stop(t)
}

// continua mcp serve fails at the start, with nothing on standard output, when it cannot
// serve.
func TestMCPServeRefusals(t *testing.T) {
	home := setMCPTestEnv(t)
	path := filepath.Join(home, "continua.db")
	refuses := func(want string, args ...string) {
		t.Helper()
		out, err := runCommand(t, strings.NewReader(""), append([]string{"mcp", "serve"}, args...)...)
		require.ErrorContains(t, err, want)
		assert.Empty(t, out)
	}

	refuses(`no project is named "absent"`, "--project", "absent")
	for _, consoleURL := range []string{"localhost:8080", "http://localhost:8080/?a=b", "http://localhost:8080#traces", "http://localhost:8080?"} {
		refuses(`--console-url "`+consoleURL+`" must be`, "--project", "demo", "--console-url", consoleURL)
	}
	for _, flags := range [][2]string{{"", ""}, {"1", "1"}} {
		t.Setenv("CONTINUA_AI_PREVIEW", flags[0])
		t.Setenv("CONTINUA_AI_DISABLED", flags[1])
		refuses("set CONTINUA_AI_PREVIEW=1", "--project", "demo")
	}
	t.Setenv("CONTINUA_AI_PREVIEW", "1")
	t.Setenv("CONTINUA_AI_DISABLED", "")

	for _, tc := range []struct {
		shift int
		want  error
	}{{1, sqlite.ErrSchemaTooNew}, {-2, sqlite.ErrSchemaTooOld}} {
		db, err := sql.Open("sqlite", path)
		require.NoError(t, err)
		_, err = db.Exec("UPDATE schema_versions SET version = version + ? WHERE component = 'platform'", tc.shift)
		require.NoError(t, err)
		require.NoError(t, db.Close())
		refuses(tc.want.Error(), "--project", "demo")
	}

	empty := t.TempDir()
	t.Setenv("CONTINUA_HOME", empty)
	refuses(filepath.Join(empty, "continua.db") + " does not exist: start continua once to create it, or set CONTINUA_HOME to the directory that has it")
	assert.Empty(t, testutil.DirNames(t, empty))
}

// Help does not list continua mcp serve until the release gate (#625).
func TestMCPServeIsHiddenFromHelp(t *testing.T) {
	out, err := runCommand(t, strings.NewReader(""), "mcp", "--help")
	require.NoError(t, err)
	assert.Contains(t, out, "help for mcp")
	assert.NotRegexp(t, `(?m)^ +serve\b`, out)
}
