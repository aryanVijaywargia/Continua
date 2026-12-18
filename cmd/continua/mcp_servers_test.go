package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// add, list and remove keep the MCP servers of the HTTP front in a file of the home that only
// its owner reads, and list never shows a value of a header or the path of a URL (#585).
func TestMCPServers(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("PORT", "8123")
	const address = "https://mcp.example.com/mcp?key=k-123"

	out, err := runCommand(t, strings.NewReader(""), "mcp", "list")
	require.NoError(t, err)
	assert.Contains(t, out, "No MCP servers")

	out, err = runCommand(t, strings.NewReader(""), "mcp", "add", "docs", "--url", address,
		"--header", "Authorization: Bearer ${DOCS_TOKEN}", "--header", "X-Tenant: t-456")
	require.NoError(t, err)
	assert.Contains(t, out, "http://localhost:8123/mcp/docs")
	file := filepath.Join(home, "mcp-servers.json")
	info, err := os.Stat(file)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Contains(t, string(data), "${DOCS_TOKEN}", "the file keeps the name of the variable")

	_, err = runCommand(t, strings.NewReader(""), "mcp", "add", "docs", "--url", address)
	require.ErrorContains(t, err, "exists")
	_, err = runCommand(t, strings.NewReader(""), "mcp", "add", "bad", "--url", address, "--header", "no colon")
	require.ErrorContains(t, err, "has the form 'NAME: VALUE'")
	_, err = runCommand(t, strings.NewReader(""), "mcp", "add", "a/b", "--url", address)
	require.ErrorContains(t, err, "the name of an MCP server")

	for _, args := range [][]string{{"mcp", "list"}, {"mcp", "list", "--json"}} {
		out, err = runCommand(t, strings.NewReader(""), args...)
		require.NoError(t, err)
		assert.Contains(t, out, "https://mcp.example.com/...")
		assert.Contains(t, out, "Authorization")
		assert.Contains(t, out, "X-Tenant")
		for _, secret := range []string{"k-123", "t-456", "DOCS_TOKEN", "Bearer"} {
			assert.NotContains(t, out, secret)
		}
	}
	var listed struct {
		Servers []struct {
			Name    string   `json:"name"`
			Headers []string `json:"headers"`
		} `json:"servers"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &listed))
	require.Len(t, listed.Servers, 1)
	assert.Equal(t, []string{"Authorization", "X-Tenant"}, listed.Servers[0].Headers)

	out, err = runCommand(t, strings.NewReader(""), "mcp", "remove", "docs")
	require.NoError(t, err)
	assert.Contains(t, out, "Removed docs")
	_, err = runCommand(t, strings.NewReader(""), "mcp", "remove", "docs")
	require.ErrorContains(t, err, "no MCP server has this name")

	t.Setenv("DATABASE_URL", "postgres://continua@127.0.0.1:1/continua")
	_, err = runCommand(t, strings.NewReader(""), "mcp", "list")
	require.ErrorContains(t, err, "DATABASE_URL is set")
}
