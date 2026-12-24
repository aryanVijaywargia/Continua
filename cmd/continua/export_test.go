package main

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/store/sqlite"
	"github.com/continua-ai/continua/internal/testutil"
)

// An exported trace, put in a new CONTINUA_HOME as continua.db, reads back through the
// API as it does in the store it came from: the trace, its spans, their payloads and
// events, and its session. The file holds no other trace. export runs while the server
// that writes the store runs (#467).
func TestExportOpensInANewHome(t *testing.T) {
	setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	runDemoCommand(t)
	source, _ := startServer(t, serveOptions{out: &bytes.Buffer{}})
	projectID := demoProjectID(t, source)
	var traces api.TraceList
	getJSON(t, source, "/api/traces?project_id="+projectID, &traces)
	var trace api.Trace
	for _, candidate := range traces.Traces {
		if candidate.Name == "incident_triage_agent" {
			trace = candidate
		}
	}
	require.NotNil(t, trace.SessionId, "the sample trace has a session")

	dest := filepath.Join(t.TempDir(), "incident.continua.db")
	out, err := runCommand(t, nil, "export", trace.Id.String(), "-o", dest)
	require.NoError(t, err)
	assert.Regexp(t, `^Wrote trace demo-incident-triage-agent, with \d+ spans and \d+ events, to `+
		regexp.QuoteMeta(dest)+`\.\n`, out)

	home := filepath.Join(t.TempDir(), "shared")
	require.NoError(t, os.Mkdir(home, 0o700))
	require.NoError(t, os.Rename(dest, filepath.Join(home, "continua.db")))
	t.Setenv("CONTINUA_HOME", home)
	exported, _ := startServer(t, serveOptions{out: &bytes.Buffer{}})

	scope := "?project_id=" + projectID
	tracePath := "/api/traces/" + trace.Id.String()
	var spans api.SpanList
	getJSON(t, source, tracePath+"/spans"+scope, &spans)
	require.NotEmpty(t, spans.Spans)
	paths := make([]string, 0, 4+len(spans.Spans))
	paths = append(paths, tracePath+scope, tracePath+"/spans"+scope, tracePath+"/events"+scope,
		"/api/sessions/"+trace.SessionId.String()+scope)
	for _, span := range spans.Spans {
		paths = append(paths, tracePath+"/spans/"+span.Id.String()+"/payload"+scope)
	}
	for _, path := range paths {
		want := serveLoopbackRequest(source, path, "")
		require.Equal(t, http.StatusOK, want.Code, path)
		got := serveLoopbackRequest(exported, path, "")
		require.Equal(t, http.StatusOK, got.Code, path)
		assert.JSONEq(t, want.Body.String(), got.Body.String(), path)
	}

	var exportedTraces api.TraceList
	getJSON(t, exported, "/api/traces"+scope, &exportedTraces)
	require.Len(t, exportedTraces.Traces, 1, "the file holds the exported trace only")
	var sessions api.SessionList
	getJSON(t, exported, "/api/sessions"+scope, &sessions)
	assert.Len(t, sessions.Sessions, 1)
}

// export finds a trace by its trace_id too, and names the file after it by default. It
// writes no file for a trace it cannot find, overwrites no file, and refuses a trace_id
// that two projects share.
func TestExportRefusals(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	dir := t.TempDir()
	t.Chdir(dir)
	_, err := runCommand(t, nil, "export", "demo-code-review-agent")
	require.ErrorContains(t, err, "continua.db does not exist: there is no trace to export")

	runDemoCommand(t)
	before, err := os.ReadFile(filepath.Join(home, "continua.db"))
	require.NoError(t, err)
	remain := testutil.DirNames(t, home)
	out, err := runCommand(t, nil, "export", "demo-code-review-agent")
	require.NoError(t, err)
	// export attaches the data file to a connection that writes, so check the bytes.
	after, err := os.ReadFile(filepath.Join(home, "continua.db"))
	require.NoError(t, err)
	assert.True(t, bytes.Equal(before, after), "export must not change the data file")
	assert.Equal(t, remain, testutil.DirNames(t, home), "export leaves no file beside it")
	assert.Contains(t, out, " to demo-code-review-agent.continua.db.\n")
	assert.FileExists(t, filepath.Join(dir, "demo-code-review-agent.continua.db"))

	_, err = runCommand(t, nil, "export", "demo-code-review-agent")
	require.ErrorContains(t, err, "create demo-code-review-agent.continua.db: open demo-code-review-agent.continua.db: file exists")

	_, err = runCommand(t, nil, "export", "no-such-trace", "-o", "missing.db")
	require.ErrorContains(t, err, `no trace has id or trace_id "no-such-trace"`)
	assert.NoFileExists(t, filepath.Join(dir, "missing.db"))

	// Ctrl-C cancels the context, and export deletes the file that it began.
	s, err := sqlite.Open(context.Background(), filepath.Join(home, "continua.db"))
	require.NoError(t, err)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.ExportTrace(cancelled, "demo-code-review-agent", "cancelled.db")
	require.ErrorIs(t, err, context.Canceled)
	assert.NoFileExists(t, filepath.Join(dir, "cancelled.db"))
	require.NoError(t, s.Close())

	source, stop := startServer(t, serveOptions{out: &bytes.Buffer{}})
	batch := `{"batch_key":"second-project","traces":[{"trace_id":"demo-code-review-agent","name":"copy"}]}`
	req := serveLoopback(source, http.MethodPost, "/v1/ingest", batch)
	require.Equal(t, http.StatusOK, req.Code, req.Body.String())
	stop()
	_, err = runCommand(t, nil, "export", "demo-code-review-agent", "-o", "ambiguous.db")
	require.ErrorContains(t, err, `2 traces have trace_id "demo-code-review-agent", one in each of their projects: export one by its id`)
	assert.NoFileExists(t, filepath.Join(dir, "ambiguous.db"))

	t.Setenv("DATABASE_URL", "postgres://continua@127.0.0.1:1/continua")
	_, err = runCommand(t, nil, "export", "demo-code-review-agent", "-o", "postgres.db")
	require.ErrorContains(t, err, "export reads the SQLite store, and DATABASE_URL is set")
}

func TestExportFileName(t *testing.T) {
	t.Parallel()
	for ref, want := range map[string]string{
		"5b8efff798038103d269b633813fc60c": "5b8efff798038103d269b633813fc60c.continua.db",
		"run/42:step 1":                    "run_42_step_1.continua.db",
		"../etc":                           ".._etc.continua.db",
	} {
		assert.Equal(t, want, exportFileName(ref), ref)
	}
}

// demoProjectID returns the id of the project that continua demo writes to.
func demoProjectID(t *testing.T, handler http.Handler) string {
	t.Helper()
	var projects api.ProjectList
	getJSON(t, handler, "/api/projects", &projects)
	for _, project := range projects.Projects {
		if project.Name == demoProjectName {
			return project.Id.String()
		}
	}
	require.FailNow(t, "no demo project")
	return ""
}
