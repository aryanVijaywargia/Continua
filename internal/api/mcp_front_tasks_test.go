package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// taskRequest sends a request of MCP 2026-07-28 of the client with this name, which takes tasks when
// the capabilities say so. named is the Mcp-Name header.
func (f *frontFixture) taskRequest(t *testing.T, client, capabilities, method, named, params string) (status int, answer string) {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":{%s"_meta":{"io.modelcontextprotocol/protocolVersion":%q,`+
		`"io.modelcontextprotocol/clientInfo":{"name":%q,"version":"1"},"io.modelcontextprotocol/clientCapabilities":%s}}}`,
		method, params, sessionlessVersion, client, capabilities)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.url+"/mcp/toy", strings.NewReader(body))
	require.NoError(t, err)
	for name, value := range map[string]string{
		"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
		"MCP-Protocol-Version": sessionlessVersion, "Mcp-Method": method, "Mcp-Name": named,
	} {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp.StatusCode, (&rawClient{t: t}).answer(resp)
}

// A client of the front gets a task for a write that waits, and another session polls it to the
// result (#598). The write runs once.
func TestMCPFrontTask(t *testing.T) {
	const takesTasks = `{"extensions":{"io.modelcontextprotocol/tasks":{}}}`
	f := newFrontFixture(t)
	require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy",
		`{"base_version":0,"doc":{"servers":{"toy":{"tools":[{"match":"append","verdict":"require_approval"}]}}}}`).Code)
	_, discovered := f.taskRequest(t, "one", takesTasks, "server/discover", "", "")
	assert.Contains(t, discovered, `"io.modelcontextprotocol/tasks":{}`)

	_, created := f.taskRequest(t, "one", takesTasks, "tools/call", "append", `"name":"append","arguments":{"line":"x"},`)
	var answer struct {
		Result struct {
			ResultType string `json:"resultType"`
			TaskID     string `json:"taskId"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(created), &answer), created)
	require.Equal(t, "task", answer.Result.ResultType)
	task := answer.Result.TaskID
	ask := func(client, capabilities, named string) (int, string) {
		return f.taskRequest(t, client, capabilities, "tasks/get", named, fmt.Sprintf(`"taskId":%q,`, task))
	}

	status, polled := ask("one", takesTasks, task)
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, polled, `"status":"working"`)
	status, polled = ask("one", `{}`, task)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Contains(t, polled, `"code":-32021`)
	status, polled = ask("one", takesTasks, "another task")
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Contains(t, polled, `"code":-32020`)

	gates := decodeOK[GateList](t, call(f.router, http.MethodGet, "/v1/gates?status=pending", "")).Gates
	require.Len(t, gates, 1)
	decodeOK[Gate](t, call(f.router, http.MethodPost, "/v1/gates/"+gates[0].Id+"/decision", `{"decision_id":"1","verdict":"approve"}`))
	assert.Zero(t, f.writes.Load(), "an approval runs nothing by itself")
	for _, client := range []string{"two", "one"} {
		require.Eventually(t, func() bool {
			_, polled = ask(client, takesTasks, task)
			return strings.Contains(polled, `"status":"completed"`)
		}, frontTimeout, 10*time.Millisecond)
		assert.Contains(t, polled, "appended x")
	}
	assert.EqualValues(t, 1, f.writes.Load(), "the write runs once")
}
