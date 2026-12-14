package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"log/slog"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/api"
)

// continua demo migrates an empty database and loads the sample traces into
// project demo, where the console's trace and session lists show them. A
// second run adds no rows. demo logs no INFO line unless LOG_LEVEL asks for it.
func TestDemoLoadsTheSampleTracesOnce(t *testing.T) {
	databaseURL := newEmptyTestDatabase(t)
	setServeTestEnv(t, databaseURL)
	t.Setenv("PORT", "8080")
	t.Setenv("LOG_LEVEL", "")
	logs := captureDefaultLog(t)
	ctx := context.Background()

	started := time.Now()
	out := runDemoCommand(t)
	assert.NotContains(t, logs.String(), "batch_processing_completed", "demo logs only warnings by default")

	pool, err := pgxpool.New(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	var projectID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, "SELECT id FROM projects WHERE name = 'demo'").Scan(&projectID))
	assert.Contains(t, out, `Loaded 3 sample traces into project "demo".`)
	assert.Contains(t, out, "http://127.0.0.1:8080/traces?project_id="+projectID.String())

	var handler http.Handler
	app := newServerApp(fx.Populate(&handler))
	require.NoError(t, app.Err())

	var traces api.TraceList
	getJSON(t, handler, "/api/traces?project_id="+projectID.String(), &traces)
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
	getJSON(t, handler, "/api/sessions?project_id="+projectID.String(), &sessions)
	traceCounts := make(map[string]int, len(sessions.Sessions))
	for _, session := range sessions.Sessions {
		require.NotNil(t, session.TraceCount)
		traceCounts[session.ExternalId] = *session.TraceCount
	}
	assert.Equal(t, map[string]int{"demo-research": 1, "demo-code-review": 1, "demo-incident": 1}, traceCounts)

	before := countDemoRows(t, pool)
	t.Setenv("LOG_LEVEL", "info")
	out = runDemoCommand(t)
	assert.Contains(t, out, `The sample traces are already in project "demo".`)
	assert.Equal(t, before, countDemoRows(t, pool), "a second continua demo must add no rows")
	assert.Contains(t, logs.String(), "demo_batch_already_loaded", "LOG_LEVEL=info shows the info lines")
}

// demo serves no requests: it needs no token for a non-loopback HOST, and it
// builds the console link from HOST and PORT with no DNS lookup.
func TestDemoRunsWithAnyHost(t *testing.T) {
	databaseURL := newEmptyTestDatabase(t)
	setServeTestEnv(t, databaseURL)
	t.Setenv("PORT", "8080")

	testCases := []struct {
		host string
		link string
	}{
		{host: "0.0.0.0", link: "http://localhost:8080/traces?project_id="},
		{host: "::", link: "http://localhost:8080/traces?project_id="},
		{host: "nonexistent.invalid", link: "http://nonexistent.invalid:8080/traces?project_id="},
	}
	for _, tc := range testCases {
		t.Run(tc.host, func(t *testing.T) {
			t.Setenv("HOST", tc.host)
			assert.Contains(t, runDemoCommand(t), tc.link)
		})
	}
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

// runDemoCommand runs continua demo and returns what it printed. The default
// log level that demo sets returns to info when the test ends.
func runDemoCommand(t *testing.T) string {
	t.Helper()
	t.Cleanup(func() { slog.SetLogLoggerLevel(slog.LevelInfo) })
	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetArgs([]string{"demo"})
	cmd.SetOut(&out)
	require.NoError(t, cmd.Execute())
	return out.String()
}

func getJSON(t *testing.T, handler http.Handler, target string, into any) {
	t.Helper()
	rec := serveLoopbackRequest(handler, target, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), into))
}

// countDemoRows counts the rows of every table that continua demo writes.
func countDemoRows(t *testing.T, pool *pgxpool.Pool) map[string]int {
	t.Helper()
	counts := make(map[string]int)
	for _, table := range []string{"projects", "ingest_batches", "sessions", "traces", "spans", "span_events"} {
		var n int
		require.NoError(t, pool.QueryRow(context.Background(), "SELECT COUNT(*) FROM "+table).Scan(&n))
		counts[table] = n
	}
	return counts
}
