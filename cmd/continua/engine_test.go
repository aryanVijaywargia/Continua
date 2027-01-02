package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sqlitedriver "modernc.org/sqlite"

	"github.com/aryanvijaywargia/continua/internal/api"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// testProgramEnv names the program of testPrograms that the test binary runs.
const testProgramEnv = "CONTINUA_TEST_PROGRAM"

// testPrograms are the programs that the engine tests run as processes of their own, to
// kill them. Each ends when its standard input closes, so none outlives the tests.
var testPrograms = map[string]func(){
	// The real server.
	"server": func() {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(1)
		}()
		os.Args = []string{"continua", "serve"}
		main()
	},
	// continua with the arguments of the process.
	"continua": main,
	// The part of a shim that matters to the supervisor: for each attach URL on its
	// standard input, it holds the attachment until the server ends it.
	"shim": func() {
		for urls := bufio.NewScanner(os.Stdin); urls.Scan(); {
			resp, err := http.Get(urls.Text())
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				continue
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	},
	// The real `continua mcp wrap` with the arguments of the process. The MCP server that it
	// starts is this program again, as the toy.
	"wrap": func() {
		if err := os.Setenv(testProgramEnv, "toy"); err != nil {
			panic(err)
		}
		os.Args = append([]string{"continua", "mcp", "wrap"}, os.Args[1:]...)
		main()
	},
	// The real `continua engine undo` with the arguments of the process. The MCP server that it
	// starts is the toy.
	"undo": func() {
		if err := os.Setenv(testProgramEnv, "toy"); err != nil {
			panic(err)
		}
		os.Args = append([]string{"continua", "engine", "undo"}, os.Args[1:]...)
		main()
	},
	"toy": toyMCPServer,
	// The real `continua run`. The first argument of the process is the program that its
	// command runs, when the command is this program again.
	"run": func() {
		if err := os.Setenv(testProgramEnv, os.Args[1]); err != nil {
			panic(err)
		}
		os.Args = append([]string{"continua", "run"}, os.Args[2:]...)
		main()
	},
	// An agent whose shim has the pipes of the test, which are the files 3 and 4.
	"next agent": func() {
		self, err := os.Executable()
		if err != nil {
			panic(err)
		}
		cmd := exec.Command(self, os.Args[1:]...)
		cmd.Env = append(os.Environ(), testProgramEnv+"=wrap")
		in, out := os.NewFile(3, "in"), os.NewFile(4, "out")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, os.Stderr
		if err := cmd.Start(); err != nil {
			panic(err)
		}
		_, _ = in.Close(), out.Close() // or the test does not see that the shim closes them
		_ = cmd.Wait()
		os.Exit(cmd.ProcessState.ExitCode())
	},
	"agent":           toyAgent,
	"sessions":        sessionsAgent,
	"traced sessions": tracedSessionsAgent,
	"command":         toyCommand,
}

// testProcess is a running program of testPrograms.
type testProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	// stderr is what the program wrote to its standard error. Read it after kill.
	stderr bytes.Buffer
}

// startProcess runs a program of testPrograms with the environment of the test and the
// variables of env: a test that runs beside others cannot set them for itself. The process
// is killed when the test ends.
func startProcess(t *testing.T, env []string, program string, args ...string) *testProcess {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(self, args...)
	// Without the option in GORACE, each process with the race detector sleeps for a second
	// when it ends.
	cmd.Env = append(append(os.Environ(), testProgramEnv+"="+program, "GORACE=atexit_sleep_ms=0 "+os.Getenv("GORACE")), env...)
	return startCommand(t, cmd)
}

// startCommand starts cmd. It is killed when the test ends.
func startCommand(t *testing.T, cmd *exec.Cmd) *testProcess {
	t.Helper()
	// A process that this one started can live longer, with the same standard error.
	cmd.WaitDelay = time.Second
	p := &testProcess{cmd: cmd}
	cmd.Stderr = io.MultiWriter(t.Output(), &p.stderr)
	var err error
	p.stdin, err = cmd.StdinPipe()
	require.NoError(t, err)
	p.stdout, err = cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(p.kill)
	return p
}

// kill ends the process as kill -9 does, and waits until it is gone.
func (p *testProcess) kill() {
	_ = p.cmd.Process.Kill()
	_ = p.cmd.Wait()
}

// startServerProcess starts a server on the home of the test, or on that of env, and returns
// its URL.
func startServerProcess(t *testing.T, env ...string) (server *testProcess, url string) {
	t.Helper()
	server = startProcess(t, env, "server")
	var out strings.Builder
	lines := bufio.NewReader(server.stdout)
	for !runningAt.MatchString(out.String()) {
		line, err := lines.ReadString('\n')
		require.NoError(t, err, out.String())
		out.WriteString(line)
	}
	// The server logs each request there, and stops when the pipe is full.
	go func() { _, _ = io.Copy(io.Discard, lines) }()
	url, _ = requireRunningAt(t, out.String())
	return server, url
}

// attach makes the shim hold the attachment of executorID on the server at url, and
// returns once the server has it.
func (p *testProcess) attach(t *testing.T, url, executorID string) {
	t.Helper()
	_, err := fmt.Fprintf(p.stdin, "%s/v1/executors/%s/attach\n", url, executorID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		var executor api.Executor
		status := engineRequest(t, http.MethodGet, url+"/v1/executors/"+executorID, "", &executor)
		return status == http.StatusOK && executor.Attached
	}, 30*time.Second, 5*time.Millisecond, "%s must attach", executorID)
}

// engineRequest sends a request, decodes its answer into out and returns its status.
func engineRequest(t *testing.T, method, url, body string, out any) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
	return resp.StatusCode
}

func registerBody(executorID string) string {
	return `{"executor_id":"` + executorID + `","kind":"shim","cwd":"/work","pid_chain":[]}`
}

func requireRegistered(t *testing.T, url, executorID string) {
	t.Helper()
	var executor api.Executor
	require.Equal(t, http.StatusOK,
		engineRequest(t, http.MethodPost, url+"/v1/executors", registerBody(executorID), &executor))
}

// seedRunningSteps stores a run with one running write step for each executor in the file
// at path, as a call that the executor runs, and returns a function that reads the status
// of an executor's step.
func seedRunningSteps(t *testing.T, path string, executorIDs ...string) (stepStatus func(executorID string) journal.StepStatus) {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	project, err := db.GetOrCreateProjectByName(ctx, "engine")
	require.NoError(t, err)
	steps := journal.New(db)
	var runID uuid.UUID
	require.NoError(t, steps.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		run, _, err := tx.CreateRun(ctx, &journal.Run{
			ProjectID: project.ID, Origin: journal.RunOriginGateway, Name: "agent",
			Status: journal.RunStatusOpen, Mode: journal.RunModeLive,
		}, func() (uuid.UUID, error) {
			trace, err := tx.Platform.UpsertTrace(ctx, &store.UpsertTraceParams{
				ProjectID: project.ID, TraceID: "engine", Status: "running",
			})
			return trace.ID, err
		})
		if err != nil {
			return err
		}
		runID = run.ID
		for _, id := range executorIDs {
			if _, err := tx.InsertStep(ctx, &journal.Step{
				RunID: runID, StepKey: id, Kind: journal.StepKindMCP, Effect: journal.StepEffectWrite,
				Status: journal.StepStatusRunning, ExecutorID: &id, UndoState: journal.UndoStateNone, SpanID: id,
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	return func(executorID string) journal.StepStatus {
		run, err := steps.GetRun(ctx, project.ID, runID)
		require.NoError(t, err)
		return run.Steps[slices.Index(executorIDs, executorID)].Status
	}
}

// Of two servers on one home, the one that the first engine write reaches owns the engine.
// The other one answers its engine writes with 409 engine_owned_elsewhere and still
// reads. It takes the engine over as soon as the owner dies (#460).
func TestTwoServersOneEngineOwner(t *testing.T) {
	setSQLiteServeTestEnv(t)
	owner, ownerURL := startServerProcess(t)
	_, otherURL := startServerProcess(t)
	requireRegistered(t, ownerURL, "shim-1")

	for _, request := range [][2]string{
		{http.MethodPost, otherURL + "/v1/executors"},
		{http.MethodGet, otherURL + "/v1/executors/shim-1/attach"},
	} {
		var refused api.Error
		status := engineRequest(t, request[0], request[1], registerBody("shim-1"), &refused)
		assert.Equal(t, http.StatusConflict, status, request)
		assert.Equal(t, "engine_owned_elsewhere", refused.Code, request)
	}
	var executor api.Executor
	assert.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, otherURL+"/v1/executors/shim-1", "", &executor))
	assert.Equal(t, "shim-1", executor.ExecutorId)

	owner.kill()
	requireRegistered(t, otherURL, "shim-1")
}

// After kill -9 of the server, the running step of a shim that attaches to the next server
// stays running. The step of a shim that died too is in_doubt, but only when the start
// grace is over. After the grace, kill -9 of a shim makes its step in_doubt (#460).
func TestKilledServerKeepsTheStepsOfLiveShims(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	const grace = time.Second
	t.Setenv("ENGINE_START_GRACE", grace.String())
	server, url := startServerProcess(t)
	shims := map[string]*testProcess{}
	for _, id := range []string{"live", "dead"} {
		requireRegistered(t, url, id)
		shims[id] = startProcess(t, nil, "shim")
		shims[id].attach(t, url, id)
	}
	stepStatus := seedRunningSteps(t, filepath.Join(home, "continua.db"), "live", "dead")

	server.kill()
	shims["dead"].kill()
	_, url = startServerProcess(t)
	assert.Equal(t, journal.StepStatusRunning, stepStatus("dead"), "a server start marks nothing")

	started := time.Now()
	shims["live"].attach(t, url, "live")
	requireInDoubt := func(id string) {
		t.Helper()
		require.Eventually(t, func() bool { return stepStatus(id) == journal.StepStatusInDoubt },
			30*time.Second, 5*time.Millisecond, "the step of %s must become in_doubt", id)
	}
	requireInDoubt("dead")
	assert.GreaterOrEqual(t, time.Since(started), grace, "no step may become in_doubt during the start grace")
	assert.Equal(t, journal.StepStatusRunning, stepStatus("live"))

	shims["live"].kill()
	requireInDoubt("live")
}

// A server stops at once while a shim holds its attachment open, and leaves the shim's
// step running for the next server.
func TestStopEndsTheAttachments(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("ENGINE_START_GRACE", "0")
	var out bytes.Buffer
	app := newServerApp(serveOptions{out: &out})
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(context.Background()))
	url, _ := requireRunningAt(t, out.String())
	requireRegistered(t, url, "shim-1")
	startProcess(t, nil, "shim").attach(t, url, "shim-1")
	stepStatus := seedRunningSteps(t, filepath.Join(home, "continua.db"), "shim-1")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, app.Stop(ctx), "an open attachment must not hold up the stop")
	assert.Equal(t, journal.StepStatusRunning, stepStatus("shim-1"))
}

// A server whose engine start waits for another process stops within its stop timeout and
// without an error, so continua exits with status 0. The request that waited answers 503
// server_stopping (#688).
func TestStopEndsAnEngineStartThatWaits(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	var out bytes.Buffer
	app := newServerApp(serveOptions{out: &out})
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(context.Background()))
	url, _ := requireRunningAt(t, out.String())
	path := filepath.Join(home, "continua.db")
	other, err := sqlite.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, other.Close()) })

	type answer struct {
		status int
		body   api.Error
		err    error
	}
	answered := make(chan answer, 1)
	stopped := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), app.StopTimeout())
	defer cancel()
	// The other process writes, so the start of the engine waits for the write gate.
	require.NoError(t, other.WithEngineTx(context.Background(), func(*sql.Tx, store.Tx) error {
		go func() {
			var a answer
			resp, err := http.Post(url+"/v1/executors", "application/json", strings.NewReader(registerBody("shim-1")))
			if a.err = err; err == nil {
				a.status = resp.StatusCode
				a.err = errors.Join(json.NewDecoder(resp.Body).Decode(&a.body), resp.Body.Close())
			}
			answered <- a
		}()
		require.Eventually(t, func() bool {
			_, err := os.Stat(path + ".lock-62026121601")
			return err == nil
		}, 10*time.Second, time.Millisecond, "the engine start must take the owner lock")
		go func() { stopped <- app.Stop(ctx) }()
		select {
		case a := <-answered:
			require.NoError(t, a.err)
			assert.Equal(t, http.StatusServiceUnavailable, a.status)
			assert.Equal(t, "server_stopping", a.body.Code)
		case err := <-stopped:
			t.Fatalf("the stop ended before the waiting request: %v", err)
		}
		return nil
	}))
	// The store writes when it closes, after the other process.
	require.NoError(t, <-stopped, "a waiting engine start must not hold up the stop")
}

// engineQueries counts the queries on the engine tables of a file that went through
// countEngineQueries.
var engineQueries atomic.Int64

func init() {
	sqlitedriver.MustRegisterScalarFunction("count_engine_query", 0,
		func(*sqlitedriver.FunctionContext, []driver.Value) (driver.Value, error) {
			engineQueries.Add(1)
			return int64(1), nil
		})
}

// countEngineQueries puts a view in place of each engine table of the file at path, which
// counts each query on it in engineQueries.
func countEngineQueries(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	var tables string
	require.NoError(t, db.QueryRow(`SELECT group_concat(name) FROM sqlite_schema
		WHERE type = 'table' AND name LIKE 'engine\_%' ESCAPE '\'`).Scan(&tables))
	require.Contains(t, tables, "engine_steps")
	for _, table := range strings.Split(tables, ",") {
		// The LIMIT keeps the subquery apart, so the function runs for an empty table too.
		_, err := db.Exec(fmt.Sprintf(`ALTER TABLE %[1]s RENAME TO counted_%[1]s;
			CREATE VIEW %[1]s AS SELECT counted_%[1]s.* FROM (SELECT count_engine_query() AS counted LIMIT 1)
			CROSS JOIN counted_%[1]s WHERE counted`, table))
		require.NoError(t, err)
	}
}

// A server on a file with an open engine run sends no engine query, starts no engine
// goroutine and takes no engine lock until an engine request comes (#460). A read is one
// query, and starts nothing either.
func TestServeOnSQLiteRunsNoEngineWorkBeforeTheFirstEngineRequest(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	t.Setenv("ENGINE_START_GRACE", "0")
	path := filepath.Join(home, "continua.db")
	_, stop := startServer(t, serveOptions{out: io.Discard})
	stop()
	seedRunningSteps(t, path, "shim-1")
	countEngineQueries(t, path)
	engineQueries.Store(0)

	handler, _ := startServer(t, serveOptions{out: io.Discard})
	rec := serveLoopback(handler, http.MethodPost, "/v1/ingest",
		`{"batch_key":"lazy","traces":[{"trace_id":"lazy","name":"platform"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var traces api.TraceList
	getJSON(t, handler, "/api/traces", &traces)
	require.NotEmpty(t, traces.Traces)
	requireNotStarted := func() {
		t.Helper()
		assert.Empty(t, engineGoroutines(), "the engine must not run")
		locks, err := filepath.Glob(path + ".lock-*")
		require.NoError(t, err)
		assert.Empty(t, locks, "the server must not own the engine")
	}
	requireNotStarted()
	assert.Zero(t, engineQueries.Load())

	rec = serveLoopback(handler, http.MethodGet, "/v1/executors/shim-1", "")
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.Equal(t, int64(1), engineQueries.Load(), "the views must count the engine queries")
	requireNotStarted()
}
