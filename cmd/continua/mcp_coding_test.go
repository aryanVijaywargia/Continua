package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/coding"
)

// codingHome has a coding.db with the made-up sessions of WriteFacts in CONTINUA_HOME.
func codingHome(t *testing.T) (string, *samplekit.Facts) {
	t.Helper()
	ctx, home, histories := context.Background(), setSQLiteServeTestEnv(t), t.TempDir()
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("CONTINUA_AI_PREVIEW", "")
	t.Setenv("CONTINUA_AI_DISABLED", "")
	facts, err := samplekit.WriteFacts(histories, samplekit.Options{End: time.Now()})
	require.NoError(t, err)
	path := filepath.Join(home, "coding.db")
	service := coding.NewService(path)
	require.NoError(t, service.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	require.NoError(t, service.Close())
	db, err := coding.Open(ctx, path)
	require.NoError(t, err)
	_, err = db.ReadOnce(ctx, claudecode.NewHistory(filepath.Join(histories, "claude", "projects")))
	require.NoError(t, err)
	require.NoError(t, db.Close())
	return home, facts
}

// A coding agent asks about the project of the folder that it works in, without the preview of the
// AI features and without a running server.
func TestMCPServeCoding(t *testing.T) {
	home, facts := codingHome(t)
	before, err := os.ReadFile(filepath.Join(home, "coding.db"))
	require.NoError(t, err)
	t.Setenv("CLAUDE_PROJECT_DIR", facts.Folder)
	client := startMCP(t, "--tools", "coding", "--console-url", "http://localhost:9000/")
	listed, err := client.ListTools(context.Background(), nil)
	require.NoError(t, err)
	assert.Len(t, listed.Tools, 10)
	var answer struct {
		Project string
		URL     string
	}
	client.result(t, "coding_overview", map[string]any{"days": 90}, &answer)
	assert.Equal(t, facts.Name, answer.Project)
	assert.Equal(t, "http://localhost:9000/agents", answer.URL)
	result, err := client.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "coding_check_command", Arguments: map[string]any{"command": "npm run check:ports"},
	})
	require.NoError(t, err)
	assert.Contains(t, result.Content[0].(*mcp.TextContent).Text, "pnpm --filter ports verify")
	client.stop(t)
	after, err := os.ReadFile(filepath.Join(home, "coding.db"))
	require.NoError(t, err)
	assert.Equal(t, before, after, "it only reads")

	// Without the variable of Claude Code, the folder of the process counts.
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	client = startMCP(t, "--tools", "coding")
	client.result(t, "coding_overview", nil, &answer)
	client.stop(t)
}

func TestMCPServeCoding_WithoutAFile(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("CONTINUA_AI_PREVIEW", "")
	t.Setenv("CONTINUA_AI_DISABLED", "")
	client := startMCP(t, "--tools", "coding")
	var answer struct {
		FirstUse bool `json:"first_use"`
	}
	client.result(t, "coding_overview", nil, &answer)
	assert.True(t, answer.FirstUse)
	client.stop(t)
	assert.NoFileExists(t, filepath.Join(home, "coding.db"), "nothing is written before the user allows it")

	refuses := func(want string, args ...string) {
		t.Helper()
		out, err := runCommand(t, strings.NewReader(""), append([]string{"mcp", "serve"}, args...)...)
		require.ErrorContains(t, err, want)
		assert.Empty(t, out)
	}
	refuses(`--tools "skills" must be traces, coding or all`, "--tools", "skills")
	refuses("set CONTINUA_AI_PREVIEW=1", "--tools", "all")
	refuses("--no-payloads is only for --tools traces", "--tools", "all", "--no-payloads")
	t.Setenv("CONTINUA_AI_DISABLED", "1")
	refuses("CONTINUA_AI_DISABLED is set", "--tools", "coding")
	t.Setenv("CONTINUA_AI_DISABLED", "")
	t.Setenv("DATABASE_URL", "postgres://nobody@localhost/none")
	refuses("unset DATABASE_URL", "--tools", "coding")
}

// Both kinds of tools in one server.
func TestMCPServeAll(t *testing.T) {
	setMCPTestEnv(t)
	client := startMCP(t, "--project", "demo", "--tools", "all")
	listed, err := client.ListTools(context.Background(), nil)
	require.NoError(t, err)
	names := map[string]bool{}
	for _, tool := range listed.Tools {
		names[tool.Name] = true
	}
	assert.True(t, names["coding_open"] && names["list_traces"])
	assert.Contains(t, client.InitializeResult().Instructions, "coding_check_command")
	assert.Contains(t, client.InitializeResult().Instructions, "Continua records the runs")
	client.stop(t)
}
