package mcpserver

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/tools"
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
