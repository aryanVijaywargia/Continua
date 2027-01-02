package mcpserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/tools"
)

// include_payload never reaches the tool. With it, a tool that reads payload text in
// windows gets its default window, unless the client set one.
func TestTakeIncludePayload(t *testing.T) {
	t.Parallel()
	plain := &tools.Tool{InputSchema: json.RawMessage(`{"properties": {"id": {"type": "string"}}}`)}
	windowed := &tools.Tool{InputSchema: json.RawMessage(`{"properties": {"max_chars": {"type": "integer", "default": 4000}}}`)}
	for _, tc := range []struct {
		name        string
		tool        *tools.Tool
		args        string
		wantInclude bool
		wantArgs    string
	}{
		{"not set", windowed, `{"id": "a"}`, false, `{"id": "a"}`},
		{"false", windowed, `{"id": "a", "include_payload": false}`, false, `{"id": "a"}`},
		{"a tool without windows", plain, `{"id": "a", "include_payload": true}`, true, `{"id": "a"}`},
		{"the default window", windowed, `{"id": "a", "include_payload": true}`, true, `{"id": "a", "max_chars": 4000}`},
		{"a window of the client", windowed, `{"max_chars": 9, "include_payload": true}`, true, `{"max_chars": 9}`},
	} {
		include, args, err := takeIncludePayload(tc.tool, json.RawMessage(tc.args))
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.wantInclude, include, tc.name)
		assert.JSONEq(t, tc.wantArgs, string(args), tc.name)
	}
}

// A panic in a request that is not a tool call, such as prompts/get, becomes a JSON-RPC
// error.
func TestRecoverPanicsInAPrompt(t *testing.T) {
	handler := recoverPanics(func(context.Context, string, mcp.Request) (mcp.Result, error) { panic("boom") })
	result, err := handler(context.Background(), "prompts/get", nil)
	assert.Nil(t, result)
	var rpcErr *jsonrpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.EqualValues(t, jsonrpc.CodeInternalError, rpcErr.Code)
}
