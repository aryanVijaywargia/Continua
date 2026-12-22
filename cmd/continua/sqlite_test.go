package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/config"
)

// TestMain points CONTINUA_HOME at a temp dir, so that no test writes to the real
// ~/.continua. The SQLite tests set their own home. In a process that startProcess
// started, it runs that program in place of the tests.
func TestMain(m *testing.M) {
	if program, ok := testPrograms[os.Getenv(testProgramEnv)]; ok {
		program()
		return
	}
	home, err := os.MkdirTemp("", "continua-cmd-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.Setenv("CONTINUA_HOME", home); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

// setSQLiteServeTestEnv points serve at a free loopback port with no DATABASE_URL,
// and returns the CONTINUA_HOME it sets, which does not exist yet.
func setSQLiteServeTestEnv(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	for _, variable := range sqliteServeEnv(home) {
		name, value, _ := strings.Cut(variable, "=")
		t.Setenv(name, value)
	}
	return home
}

// sqliteServeEnv is the environment of setSQLiteServeTestEnv, for a server process of a
// test that runs beside others.
func sqliteServeEnv(home string) []string {
	return []string{"DATABASE_URL=", "CONTINUA_HOME=" + home, "HOST=127.0.0.1", "PORT=0", "CONTINUA_AUTH_TOKEN="}
}

// Without DATABASE_URL, serve creates CONTINUA_HOME and the SQLite file in it, and
// stores what it ingests there. It runs no engine work: every /v1/engine request answers
// 501 engine_unavailable. Stop closes the store, which removes the WAL file (#453).
func TestServeOnSQLiteStoresTracesInContinuaHome(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	ctx := context.Background()

	var handler http.Handler
	app := newServerApp(serveOptions{out: io.Discard}, fx.Populate(&handler))
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(ctx))
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			require.NoError(t, app.Stop(context.Background()))
		}
	})

	path := filepath.Join(home, "continua.db")
	require.FileExists(t, path)

	batch := `{"batch_key":"sqlite-serve","traces":[{"trace_id":"sqlite-serve","name":"stored on sqlite"}],
		"spans":[{"trace_id":"sqlite-serve","span_id":"s1","name":"step","start_time":"2026-12-12T10:00:00Z"}]}`
	rec := serveLoopback(handler, http.MethodPost, "/v1/ingest", batch)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var traces api.TraceList
	getJSON(t, handler, "/api/traces", &traces)
	require.Len(t, traces.Traces, 1)
	assert.Equal(t, "stored on sqlite", traces.Traces[0].Name)

	for _, req := range [][2]string{
		{http.MethodGet, "/v1/engine/health"},
		{http.MethodGet, "/v1/engine/definitions"},
		{http.MethodPost, "/v1/engine/runs"},
	} {
		rec := serveLoopback(handler, req[0], req[1], `{}`)
		require.Equal(t, http.StatusNotImplemented, rec.Code, req[1])
		var body api.Error
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "engine_unavailable", body.Code, req[1])
	}
	assert.Empty(t, engineGoroutines(), "serve on SQLite must start no engine goroutine")

	require.NoError(t, app.Stop(ctx))
	stopped = true
	assert.NoFileExists(t, path+"-wal", "stop must close the store, which checkpoints and removes the WAL")

	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	var stored int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM traces WHERE trace_id = 'sqlite-serve'").Scan(&stored))
	assert.Equal(t, 1, stored)
}

// GET /api/health reports the version that the release build sets with
// -X main.version, which `continua version` prints too (#575).
func TestHealthReportsBuildVersion(t *testing.T) {
	setSQLiteServeTestEnv(t)
	built := version
	version = "1.2.3-test"
	t.Cleanup(func() { version = built })

	var handler http.Handler
	app := newServerApp(serveOptions{out: io.Discard}, fx.Populate(&handler))
	require.NoError(t, app.Err())

	var health api.HealthResponse
	getJSON(t, handler, "/api/health", &health)
	assert.Equal(t, api.HealthResponse{Status: "ok", Version: "1.2.3-test", AI: true}, health)
}

// continua demo writes the sample traces to the SQLite file in CONTINUA_HOME, where
// the server reads them, and a second run adds nothing.
func TestDemoOnSQLite(t *testing.T) {
	setSQLiteServeTestEnv(t)
	t.Setenv("PORT", "8080")
	t.Setenv("LOG_LEVEL", "")

	out := runDemoCommand(t)
	assert.Contains(t, out, `Loaded 3 sample traces into project "demo".`)
	assert.Contains(t, runDemoCommand(t), `The sample traces are already in project "demo".`)

	var handler http.Handler
	app := newServerApp(serveOptions{out: io.Discard}, fx.Populate(&handler))
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(context.Background()))
	t.Cleanup(func() { require.NoError(t, app.Stop(context.Background())) })
	var projects api.ProjectList
	getJSON(t, handler, "/api/projects", &projects)
	var demoID string
	for _, project := range projects.Projects {
		if project.Name == demoProjectName {
			demoID = project.Id.String()
		}
	}
	require.NotEmpty(t, demoID)
	assert.Contains(t, out, "http://127.0.0.1:8080/traces?project_id="+demoID)
	var traces api.TraceList
	getJSON(t, handler, "/api/traces?project_id="+demoID, &traces)
	assert.Len(t, traces.Traces, 3)
}

// migrate up on SQLite applies the migrations that every start applies; down and force
// need Postgres.
func TestMigrateOnSQLite(t *testing.T) {
	home := setSQLiteServeTestEnv(t)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"migrate", "up"})
	require.NoError(t, cmd.Execute())
	require.FileExists(t, filepath.Join(home, "continua.db"))

	for _, args := range [][]string{{"migrate", "down"}, {"migrate", "force", "1"}} {
		cmd := newRootCmd()
		cmd.SetArgs(args)
		err := cmd.Execute()
		require.Error(t, err, strings.Join(args, " "))
		assert.Contains(t, err.Error(), "need DATABASE_URL")
	}
}

// repair-totals recomputes the totals of every trace in the SQLite file from its spans
// (#522). With DATABASE_URL it refuses: Postgres has nothing to repair.
func TestRepairTotals(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("LOG_LEVEL", "")
	runDemoCommand(t)

	db, err := sql.Open("sqlite", filepath.Join(home, "continua.db")+"?_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	readTotals := func() string {
		var totals string
		require.NoError(t, db.QueryRow(`SELECT group_concat(trace_id || ':' || total_spans || ':' || total_tokens_in
			|| ':' || total_cost || ':' || error_count, ' ') FROM (SELECT * FROM traces ORDER BY trace_id)`).Scan(&totals))
		return totals
	}
	want := readTotals()
	_, err = db.Exec("UPDATE traces SET total_spans = 0, total_tokens_in = 0, span_cost_sum = 0, failed_spans = 0")
	require.NoError(t, err)
	require.NotEqual(t, want, readTotals())

	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetArgs([]string{"repair-totals"})
	cmd.SetOut(&out)
	require.NoError(t, cmd.Execute())
	assert.Equal(t, fmt.Sprintf("Repaired the totals of 3 traces in %s.\n", filepath.Join(home, "continua.db")), out.String())
	assert.Equal(t, want, readTotals())

	t.Setenv("DATABASE_URL", "postgres://example")
	cmd = newRootCmd()
	cmd.SetArgs([]string{"repair-totals"})
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "DATABASE_URL is set")
}

// The start names the store, so a user who forgot DATABASE_URL sees that the server runs
// on SQLite. The Postgres line never shows the password.
func TestDataLocationNamesTheStore(t *testing.T) {
	assert.Equal(t, "/home/me/.continua/continua.db",
		dataLocation(config.DatabaseConfig{Path: "/home/me/.continua/continua.db"}))
	line := dataLocation(config.DatabaseConfig{URL: "postgres://continua:secret@db.example:5433/traces?sslmode=disable"})
	assert.Equal(t, "Postgres database traces on db.example:5433 (DATABASE_URL)", line)
	assert.NotContains(t, line, "secret")
}

// serve --help, and continua --help, say where the data goes.
func TestServeHelpNamesTheStorageVariables(t *testing.T) {
	for _, args := range [][]string{{"serve", "--help"}, {"--help"}} {
		var out bytes.Buffer
		cmd := newRootCmd()
		cmd.SetArgs(args)
		cmd.SetOut(&out)
		require.NoError(t, cmd.Execute())
		for _, want := range []string{"DATABASE_URL", "CONTINUA_HOME", "$CONTINUA_HOME/continua.db"} {
			assert.Contains(t, out.String(), want, strings.Join(args, " "))
		}
	}
}

// serveLoopback sends a request with Host 127.0.0.1 and a JSON body.
func serveLoopback(handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = "127.0.0.1"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
