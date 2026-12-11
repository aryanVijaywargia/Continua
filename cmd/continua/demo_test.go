package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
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
// second run adds no rows.
func TestDemoLoadsTheSampleTracesOnce(t *testing.T) {
	databaseURL := newEmptyTestDatabase(t)
	setServeTestEnv(t, databaseURL)
	t.Setenv("PORT", "8080")
	ctx := context.Background()

	started := time.Now()
	out := runDemoCommand(t)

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
	assert.Equal(t, map[string]int{"demo-research": 2, "demo-incident": 1}, traceCounts)

	before := countDemoRows(t, pool)
	out = runDemoCommand(t)
	assert.Contains(t, out, `The sample traces are already in project "demo".`)
	assert.Equal(t, before, countDemoRows(t, pool), "a second continua demo must add no rows")
}

// runDemoCommand runs continua demo and returns what it printed.
func runDemoCommand(t *testing.T) string {
	t.Helper()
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
