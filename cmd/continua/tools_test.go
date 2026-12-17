package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
	"github.com/continua-ai/continua/internal/tools"
)

// runTools runs continua tools with args and returns what it printed. The log level
// that the command sets returns to info when the test ends.
func runTools(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Cleanup(func() { slog.SetLogLoggerLevel(slog.LevelInfo) })
	return runCommand(t, strings.NewReader(""), append([]string{"tools"}, args...)...)
}

// tracesOf calls list_traces in project and returns the traces it printed.
func tracesOf(t *testing.T, project, args string) []map[string]any {
	t.Helper()
	out, err := runTools(t, "call", "list_traces", "--project", project, "--args", args)
	require.NoError(t, err)
	var result struct{ Traces []map[string]any }
	require.NoError(t, json.Unmarshal([]byte(out), &result), out)
	return result.Traces
}

func TestToolsList(t *testing.T) {
	out, err := runTools(t, "list")
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, len(tools.Registry)+1)
	assert.Regexp(t, `^NAME +READ-ONLY +DESCRIPTION$`, lines[0])
	for i, tool := range tools.Registry {
		assert.Regexp(t, `^`+tool.Name+` +true +\S`, lines[i+1])
	}
}

// continua tools call reads the SQLite file that continua demo wrote, with no server.
// It opens the file read-only: a project that does not exist stays absent.
func TestToolsCallOnSQLite(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	runDemoCommand(t)

	failed := tracesOf(t, demoProjectName, `{"status": "failed"}`)
	require.Len(t, failed, 1)
	assert.Equal(t, "incident_triage_agent", failed[0]["name"])
	id := failed[0]["id"].(string)
	assert.True(t, strings.HasPrefix(failed[0]["url"].(string), "/traces/"+id+"?project_id="))

	out, err := runTools(t, "call", "get_trace", "--project", "demo", "--args", `{"id": "`+id+`"}`)
	require.NoError(t, err)
	var trace map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &trace))
	assert.Equal(t, map[string]any{
		"untrusted": true, "source": "trace.input",
		"text": `{"alert":"Agent workflow stalled: no step completed in 10 minutes"}`,
	}, trace["input"])

	// No engine ran yet, so there are no runs, and no tables for them after the read.
	out, err = runTools(t, "call", "list_runs", "--project", "demo")
	require.NoError(t, err)
	assert.JSONEq(t, `{"content_trust": "untrusted_trace_data", "runs": [], "total": 0}`, out)
	versions, err := sqlite.SchemaVersions(context.Background(), filepath.Join(home, "continua.db"))
	require.NoError(t, err)
	assert.NotContains(t, versions, "engine")

	_, err = runTools(t, "call", "list_traces", "--project", "absent")
	require.EqualError(t, err, `no project is named "absent"`)
	_, err = runTools(t, "call", "list_traces", "--project", "demo", "--args", `{"project_id": "`+id+`"}`)
	require.ErrorIs(t, err, tools.ErrInvalidArguments)
	_, err = runTools(t, "call", "get_trace", "--project", "demo", "--args", `{"id": "01a276ed-7dbb-730d-8b9c-91fa106b5c06"}`)
	var respErr *tools.ResponseError
	require.ErrorAs(t, err, &respErr)
	assert.Equal(t, 404, respErr.Status)

	s, err := sqlite.OpenReadOnly(context.Background(), filepath.Join(home, "continua.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, s.Close()) }()
	_, err = s.GetProjectByName(context.Background(), "absent")
	require.ErrorIs(t, err, store.ErrNotFound)
}

// With DATABASE_URL, continua tools call reads Postgres.
func TestToolsCallOnPostgres(t *testing.T) {
	setServeTestEnv(t, newEmptyTestDatabase(t))
	t.Setenv("LOG_LEVEL", "")
	runDemoCommand(t)

	assert.Len(t, tracesOf(t, demoProjectName, `{}`), 3)
}
