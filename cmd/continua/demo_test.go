package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/aryanvijaywargia/continua/internal/api"
)

// continua demo sends the sample traces to the server, which stores them in project demo,
// where the console's trace and session lists show them. A second run adds no rows.
func TestDemoLoadsTheSampleTracesOnce(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")

	started := time.Now()
	out := runDemoCommand(t)

	db, err := sql.Open("sqlite", filepath.Join(home, "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	var projectID string
	require.NoError(t, db.QueryRow("SELECT id FROM projects WHERE name = 'demo'").Scan(&projectID))
	assert.Contains(t, out, `Loaded 3 sample traces into project "demo".`)
	assert.Contains(t, out, "/traces?project_id="+projectID)

	var handler http.Handler
	app := newServerApp(serveOptions{out: io.Discard}, fx.Populate(&handler))
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(context.Background()))
	defer func() { require.NoError(t, app.Stop(context.Background())) }()

	var traces api.TraceList
	getJSON(t, handler, "/api/traces?project_id="+projectID, &traces)
	statuses := make(map[string]api.TraceStatus, len(traces.Traces))
	for _, trace := range traces.Traces {
		statuses[trace.Name] = trace.Status
		assert.WithinRange(t, trace.StartedAt, started.Add(-2*time.Minute), time.Now(),
			"the sample traces must look like recent runs")
	}
	assert.Equal(t, map[string]api.TraceStatus{
		"research_agent":        api.TraceStatusCOMPLETED,
		"code_review_agent":     api.TraceStatusCOMPLETED,
		"incident_triage_agent": api.TraceStatusFAILED,
	}, statuses)

	var sessions api.SessionList
	getJSON(t, handler, "/api/sessions?project_id="+projectID, &sessions)
	traceCounts := make(map[string]int, len(sessions.Sessions))
	for _, session := range sessions.Sessions {
		require.NotNil(t, session.TraceCount)
		traceCounts[session.ExternalId] = *session.TraceCount
	}
	assert.Equal(t, map[string]int{"demo-research": 1, "demo-code-review": 1, "demo-incident": 1}, traceCounts)

	before := countDemoRows(t, db)
	out = runDemoCommand(t)
	assert.Contains(t, out, `The sample traces are already in project "demo".`)
	assert.Equal(t, before, countDemoRows(t, db), "a second continua demo must add no rows")
}

// Without a server, continua demo says how to start one, and creates no data file.
func TestDemoWithoutAServer(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("CONTINUA_ENDPOINT", "http://127.0.0.1:1")
	_, err := runCommand(t, nil, "demo")
	require.ErrorContains(t, err, "no answer from Continua at http://127.0.0.1:1. Start it with `continua serve`")
	assert.NoDirExists(t, home)
}

// Without the token of the server, continua demo says which variable has it.
func TestDemoWithoutTheToken(t *testing.T) {
	setSQLiteServeTestEnv(t)
	t.Setenv("CONTINUA_AUTH_TOKEN", "secret")
	var serverOut bytes.Buffer
	_, stop := startServer(t, serveOptions{out: &serverOut})
	defer stop()
	url, _ := requireRunningAt(t, serverOut.String())
	t.Setenv("CONTINUA_ENDPOINT", url)
	t.Setenv("CONTINUA_AUTH_TOKEN", "")
	_, err := runCommand(t, nil, "demo")
	require.ErrorContains(t, err, "Set CONTINUA_AUTH_TOKEN to the token of the server")
}

// captureDefaultLog sends the default logger's output, which slog's default
// handler writes to, into the returned buffer until the test ends.
func captureDefaultLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

// runDemoCommand starts a server with the environment of the test, runs continua demo
// against it, stops the server, and returns what demo printed.
func runDemoCommand(t *testing.T) string {
	t.Helper()
	var serverOut bytes.Buffer
	_, stop := startServer(t, serveOptions{out: &serverOut})
	defer stop()
	url, _ := requireRunningAt(t, serverOut.String())
	t.Setenv("CONTINUA_ENDPOINT", url)
	out, err := runCommand(t, nil, "demo")
	require.NoError(t, err)
	return out
}

func getJSON(t *testing.T, handler http.Handler, target string, into any) {
	t.Helper()
	rec := serveLoopbackRequest(handler, target, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), into))
}

// countDemoRows counts the rows of every table that continua demo writes.
func countDemoRows(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	counts := make(map[string]int)
	for _, table := range []string{"projects", "ingest_batches", "sessions", "traces", "spans", "span_events"} {
		var n int
		require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM "+table).Scan(&n))
		counts[table] = n
	}
	return counts
}
