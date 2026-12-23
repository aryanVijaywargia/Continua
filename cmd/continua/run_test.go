package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api"
)

// toyAgent is an agent: it starts an MCP server behind a shim for each name in its second
// argument, calls append_line twice in each of them, and prints the results. The first
// argument is the environment of the servers: "all" for that of the agent, or "few" for the
// variables that the Python SDK gives, without CONTINUA_RUN_ID.
func toyAgent() {
	for _, name := range strings.Split(os.Args[2], ",") {
		session := openSession(name, os.Args[1] == "few", nil)
		defer func() { _ = session.Close() }()
		for range 2 {
			printAppended(session, nil, os.Args[3], name)
		}
	}
}

// sessionsAgent is an agent that opens an MCP session for each of its 4 equal calls. The first
// argument is the file, and the rest the program that starts the shim.
func sessionsAgent() {
	for range 4 {
		session := openSession("toy", true, os.Args[2:])
		printAppended(session, nil, os.Args[1], "one")
		_ = session.Close()
	}
}

// tracedSessionsAgent is an agent that opens an MCP session for each of its 4 calls, and sends
// a trace on the first and the third only. The first argument is the file, and the second the
// traceparent.
func tracedSessionsAgent() {
	for i, line := range []string{"a", "b", "c", "d"} {
		session := openSession("toy", false, nil)
		var meta mcp.Meta
		if i%2 == 0 {
			meta = mcp.Meta{"traceparent": os.Args[2]}
		}
		printAppended(session, meta, os.Args[1], line)
		_ = session.Close()
	}
}

// openSession starts the toy with this name behind a shim, which launcher starts. few is for
// the environment of the Python SDK.
func openSession(name string, few bool, launcher []string) *mcp.ClientSession {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	argv := append(slices.Clone(launcher), self, "--name", name, "--", self)
	cmd := exec.Command(argv[0], argv[1:]...)
	if few {
		for _, variable := range []string{"HOME", "LOGNAME", "PATH", "SHELL", "TERM", "USER", "CONTINUA_ENDPOINT"} {
			cmd.Env = append(cmd.Env, variable+"="+os.Getenv(variable))
		}
	} else {
		cmd.Env = os.Environ()
	}
	// The test program, and where a test binary with coverage writes it.
	cmd.Env = append(cmd.Env, testProgramEnv+"=wrap", "GOCOVERDIR="+os.Getenv("GOCOVERDIR"))
	cmd.Stderr = os.Stderr
	session, err := mcp.NewClient(&mcp.Implementation{Name: "toy-agent"}, nil).
		Connect(context.Background(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		panic(err)
	}
	return session
}

// printAppended calls append_line with the meta and prints the texts of its result in one line.
func printAppended(session *mcp.ClientSession, meta mcp.Meta, path, line string) {
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Meta: meta, Name: "append_line", Arguments: map[string]any{"path": path, "line": line},
	})
	if err != nil {
		panic(err)
	}
	texts := make([]string, 0, len(result.Content))
	for _, content := range result.Content {
		texts = append(texts, content.(*mcp.TextContent).Text)
	}
	fmt.Println(strings.Join(texts, " | "))
}

// printedSignals are the signals that the toy command prints.
var printedSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGHUP}

// toyCommand prints its run and each line of its input, and with an argument "signals" also
// each signal. It answers a line "parent" with the process that started it, and ends with the
// code of a line "exit N".
func toyCommand() {
	if len(os.Args) > 1 && os.Args[1] == "signals" {
		signals := make(chan os.Signal, 10)
		signal.Notify(signals, printedSignals...)
		go func() {
			for got := range signals {
				fmt.Println("signal:", got)
			}
		}()
	}
	fmt.Println("run:", os.Getenv("CONTINUA_RUN_ID"))
	for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
		if code, found := strings.CutPrefix(lines.Text(), "exit "); found {
			n, err := strconv.Atoi(code)
			if err != nil {
				panic(err)
			}
			os.Exit(n)
		}
		if lines.Text() == "parent" {
			fmt.Println("parent:", os.Getppid())
			continue
		}
		fmt.Println("line:", lines.Text())
	}
}

// startRun starts the toy command with `continua run`, and returns it with its run.
func startRun(t *testing.T, endpoint string, args ...string) (a *testAgent, run string) {
	t.Helper()
	t.Setenv("CONTINUA_ENDPOINT", endpoint)
	self, err := os.Executable()
	require.NoError(t, err)
	a = startAgent(t, nil, "run", append([]string{"command", "--name", "toy", "--", self}, args...)...)
	run, found := strings.CutPrefix(strings.TrimSpace(a.next()), "run:")
	require.True(t, found)
	return a, strings.TrimSpace(run)
}

// Three shims that one `continua run` starts write one run (#584), also when the agent gives
// them no CONTINUA_RUN_ID: then the server finds the run by the processes that started them.
func TestRunHasTheCallsOfEachShim(t *testing.T) {
	for _, environment := range []string{"all", "few"} {
		t.Run(environment, func(t *testing.T) {
			setSQLiteServeTestEnv(t)
			_, server := startServerProcess(t)
			t.Setenv("CONTINUA_ENDPOINT", server)
			self, err := os.Executable()
			require.NoError(t, err)
			path := filepath.Join(t.TempDir(), "counter")
			a := startAgent(t, nil, "run", "agent", "--name", "three servers", "--", self, environment, "one,two,three", path)
			var got []string
			for line := range a.lines {
				got = append(got, strings.TrimSpace(line))
			}
			assert.Equal(t, []string{
				"appended one", "appended one", "appended two", "appended two", "appended three", "appended three",
			}, got)
			assert.Zero(t, a.exit())
			assert.Equal(t, strings.Repeat("toy: started\n", 3), a.stderr.String())

			run := onlyRun(t, server)
			assert.Equal(t, "three servers", run.Name)
			assert.Equal(t, api.RunStatusCompleted, run.Status)
			steps := requireSteps(t, server, run.Id, "completed", "completed", "completed", "completed", "completed", "completed")
			executors := map[string]bool{}
			groups := map[string]bool{}
			for i := range steps {
				assert.Equal(t, int32(i%2+1), *steps[i].Occurrence) //nolint:gosec // six steps
				var executor api.Executor
				require.Equal(t, http.StatusOK,
					engineRequest(t, http.MethodGet, server+"/v1/executors/"+*steps[i].ExecutorId, "", &executor))
				assert.Equal(t, &run.Id, executor.RunId)
				assert.Equal(t, environment == "all", len(executor.PidChain) == 0)
				executors[executor.ExecutorId] = true
				groups[*executor.CaptureGroup] = true
			}
			assert.Len(t, executors, 3)
			assert.Len(t, groups, 1)
		})
	}
}

// An agent that opens a session for each call makes each of its calls. A script that starts
// the agent again gets their results, and no call runs twice (#584). It is the same when a
// program starts the shim.
func TestRunOfAnAgentWithASessionForEachCall(t *testing.T) {
	for name, launcher := range map[string][]string{
		"the agent starts the shim": nil,
		"env starts the shim":       {"env"},
		"a shell starts the shim":   {"sh", "-c", `"$0" "$@"; exit $?`},
	} {
		t.Run(name, func(t *testing.T) {
			lines, written := runSessions(t, launcher)
			assert.Equal(t, slices.Repeat([]string{"appended one"}, 8), lines)
			assert.Equal(t, 4, written)
		})
	}
	// Each session has a program of its own between the agent and the shim. It looks like an
	// agent that the agent starts again, so nothing tells a new call from a repeated one. The
	// agent hears it. The first call of the second agent is a repeated one for sure.
	t.Run("a proxy starts the shim", func(t *testing.T) {
		lines, written := runSessions(t, []string{"sh", "-c", `cat | "$0" "$@" | cat`})
		require.Len(t, lines, 8)
		for i, line := range lines {
			if i%4 == 0 {
				assert.Equal(t, "appended one", line)
			} else {
				assert.Contains(t, line, "Continua cannot tell whether this agent made it. This call did not run.")
			}
		}
		assert.Equal(t, 1, written)
	})
}

// An agent that opens a session for each call, and sends a trace on some calls only, writes one
// run. A script starts it twice, without `continua run`. The agent that starts again with the
// same trace gets the results, and no call runs twice (#735).
func TestAnAgentWithATraceOnSomeCalls(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	self, err := os.Executable()
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "counter")
	traceparent := "00-" + strings.Repeat("ab", 16) + "-" + strings.Repeat("cd", 8) + "-01"
	cmd := exec.Command("sh", "-c", `"$0" "$@"; "$0" "$@"`, self, path, traceparent)
	cmd.Env = append(os.Environ(), testProgramEnv+"=traced sessions", "GORACE=atexit_sleep_ms=0 "+os.Getenv("GORACE"))
	a := newAgent(t, startCommand(t, cmd))
	var got []string
	for line := range a.lines {
		got = append(got, strings.TrimSpace(line))
	}
	assert.Equal(t, slices.Repeat([]string{"appended a", "appended b", "appended c", "appended d"}, 2), got)
	assert.Zero(t, a.exit())
	assert.Equal(t, []string{"a", "b", "c", "d"}, linesOf(path))
	run := onlyRun(t, server)
	requireSteps(t, server, run.Id, "completed", "completed", "completed", "completed")
}

// runSessions runs the sessions agent twice in one `continua run`. It returns what the agents
// print, and how many lines they wrote.
func runSessions(t *testing.T, launcher []string) (printed []string, written int) {
	t.Helper()
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	self, err := os.Executable()
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "counter")
	a := startAgent(t, nil, "run", append([]string{"sessions", "--", "sh", "-c", `"$0" "$@"; "$0" "$@"`, self, path}, launcher...)...)
	for line := range a.lines {
		printed = append(printed, strings.TrimSpace(line))
	}
	assert.Zero(t, a.exit())
	return printed, len(linesOf(path))
}

// A shim that the agent gives no CONTINUA_PROJECT takes the project of the run that it finds by
// its processes (#584).
func TestRunGivesItsProjectToTheShims(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	t.Setenv("CONTINUA_PROJECT", "team")
	self, err := os.Executable()
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "counter")
	a := startAgent(t, nil, "run", "agent", "--", self, "few", "one", path)
	assert.Equal(t, "appended one\n", a.next())
	assert.Equal(t, "appended one\n", a.next())
	assert.Zero(t, a.exit())

	var runs api.RunList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs", "", &runs))
	assert.Zero(t, runs.Total, "the default project has no run")
	var projects api.ProjectList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/api/projects", "", &projects))
	team := slices.IndexFunc(projects.Projects, func(p api.Project) bool { return p.Name == "team" })
	require.GreaterOrEqual(t, team, 0)
	query := "?project_id=" + projects.Projects[team].Id.String()
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs"+query, "", &runs))
	require.Len(t, runs.Runs, 1)
	var run api.RunDetail
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs/"+runs.Runs[0].Id.String()+query, "", &run))
	assert.Len(t, run.Steps, 2)
}

// The command gets the input, and its output and exit code are those of `continua run`. The
// run ends as the command does.
func TestRunEndsWithItsCommand(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	for _, tt := range []struct {
		code   int
		status api.RunStatus
		reason string
	}{
		{code: 0, status: api.RunStatusCompleted},
		{code: 3, status: api.RunStatusFailed, reason: "The command ended with exit code 3."},
		{code: 130, status: api.RunStatusCancelled},
	} {
		a, id := startRun(t, server)
		var run api.RunDetail
		require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs/"+id, "", &run))
		assert.Equal(t, api.RunStatusOpen, run.Status)
		a.send("hello")
		assert.Equal(t, "line: hello\n", a.next())
		a.send(fmt.Sprintf("exit %d", tt.code))
		assert.Equal(t, tt.code, a.exit())
		assert.Empty(t, a.stderr.String())
		run = runDetail(t, server, run.Id)
		assert.Equal(t, tt.status, run.Status)
		if tt.reason == "" {
			assert.Nil(t, run.Error)
		} else {
			assert.Equal(t, &tt.reason, run.Error)
		}
	}
}

// Without continua the command runs too, and the standard error says that nothing is
// recorded.
func TestRunWithoutContinua(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	refuses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = w.Write([]byte(`{"code":"engine_unavailable","message":"The test has no engine."}`))
	}))
	defer refuses.Close()
	for endpoint, reason := range map[string]string{
		down.URL: "this run is not recorded. Continua is not reachable at " + down.URL,
		// For example a server on Postgres.
		refuses.URL: "this run is not recorded. Continua did not record it: The test has no engine.\n",
	} {
		a, run := startRun(t, endpoint)
		assert.Empty(t, run)
		a.send("exit 5")
		assert.Equal(t, 5, a.exit())
		assert.True(t, strings.HasPrefix(a.stderr.String(), "continua run: "+reason), a.stderr.String())
		assert.Equal(t, 1, strings.Count(a.stderr.String(), "\n"))
	}
}

// The run ends also when the server restarts while the command ends (#584).
func TestRunEndsAfterARestart(t *testing.T) {
	setSQLiteServeTestEnv(t)
	process, server := startServerProcess(t)
	proxy := newContinuaProxy(t, server)
	a, _ := startRun(t, proxy.URL)
	run := onlyRun(t, server)
	process.kill()
	proxy.setTarget(t, "")
	_, server = startServerProcess(t)
	a.send("exit 0")
	require.Eventually(t, func() bool {
		return strings.Contains(proxy.bodies(), `"status":"completed"`)
	}, 30*time.Second, time.Millisecond)
	proxy.setTarget(t, server)
	assert.Zero(t, a.exit())
	assert.Empty(t, a.stderr.String())
	assert.Equal(t, api.RunStatusCompleted, runDetail(t, server, run.Id).Status)
}

// A run that a user ended first, for example in the console, is no error.
func TestRunThatEndedFirst(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	a, id := startRun(t, server)
	var run api.Run
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, server+"/v1/runs/"+id+"/cancel", "", &run))
	a.send("exit 0")
	assert.Zero(t, a.exit())
	assert.Empty(t, a.stderr.String())
}

// `continua run` in the command of another one has a run of its own. A run id that a user
// set is refused: the command would not be in that run.
func TestRunInARun(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	self, err := os.Executable()
	require.NoError(t, err)
	a := startAgent(t, nil, "run", "run", "--name", "outer", "--", self, "command", "--name", "inner", "--", self)
	inner, _ := strings.CutPrefix(strings.TrimSpace(a.next()), "run: ")
	a.send("exit 0")
	assert.Zero(t, a.exit())
	var runs api.RunList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs", "", &runs))
	require.Len(t, runs.Runs, 2)
	assert.Equal(t, inner, runs.Runs[0].Id.String())
	for i, name := range []string{"inner", "outer"} {
		assert.Equal(t, name, runs.Runs[i].Name)
		assert.Equal(t, api.RunStatusCompleted, runs.Runs[i].Status)
	}

	t.Setenv("CONTINUA_RUN_ID", inner)
	a = startAgent(t, nil, "run", "command", "--", self)
	for line := range a.lines {
		assert.Fail(t, "the command started", line)
	}
	assert.Equal(t, 1, a.exit())
	assert.Contains(t, a.stderr.String(), "CONTINUA_RUN_ID is set.")
}

func TestRunOfACommandThatDoesNotStart(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	files := t.TempDir()
	text, broken := filepath.Join(files, "text"), filepath.Join(files, "broken")
	require.NoError(t, os.WriteFile(text, nil, 0o600))
	require.NoError(t, os.WriteFile(broken, []byte("#!/no/such/shell\n"), 0o700)) //nolint:gosec // it has to be executable
	for program, code := range map[string]int{"no-such-program": 127, text: 126, broken: 127} {
		a := startAgent(t, nil, "run", "command", "--", program, "--name", "x")
		assert.Equal(t, code, a.exit(), program)
		assert.Contains(t, a.stderr.String(), "continua run: ")
		assert.Contains(t, a.stderr.String(), program)
	}
	run := onlyRun(t, server)
	assert.Equal(t, "broken", run.Name, "a program that is not there gets no run")
	assert.Equal(t, api.RunStatusFailed, run.Status)
	assert.Contains(t, *run.Error, "The command did not start: ")
}

// The record of a run has no secret of its command or of its environment.
func TestRunSendsNoSecrets(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	proxy := newContinuaProxy(t, server)
	t.Setenv("AGENT_KEY", "environment-secret")
	a, id := startRun(t, proxy.URL, "--api-key", "argument-secret")
	a.send("exit 0")
	assert.Zero(t, a.exit())
	assert.NotContains(t, proxy.bodies(), "secret")
	var run api.RunDetail
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs/"+id, "", &run))
	self, err := os.Executable()
	require.NoError(t, err)
	cwd, err := os.Getwd()
	require.NoError(t, err)
	assert.Equal(t, &api.RunLaunch{Argv: []string{self, "--api-key", "[HIDDEN]"}, Cwd: cwd}, run.Launch)
	raw, err := json.Marshal(run)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "secret")
}

// The run list filters the runs of `continua run` as other runs: by their end and by their
// start, and without their launch when the client asks for metadata only (#617).
func TestTheRunListHasTheRunsOfContinuaRun(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	ended, endedID := startRun(t, server)
	ended.send("exit 0")
	assert.Zero(t, ended.exit())
	between := time.Now().UTC().Format(time.RFC3339Nano)
	_, openID := startRun(t, server)
	list := func(query string) []api.Run {
		t.Helper()
		var runs api.RunList
		require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs?"+query, "", &runs))
		return runs.Runs
	}
	ids := func(runs []api.Run) []string {
		out := make([]string, 0, len(runs))
		for i := range runs {
			out = append(out, runs[i].Id.String())
		}
		return out
	}
	assert.Equal(t, []string{endedID}, ids(list("ended=true")))
	assert.Equal(t, []string{openID}, ids(list("ended=false")))
	assert.Equal(t, []string{openID}, ids(list("created_from="+between)))
	all := list("")
	assert.Equal(t, []string{openID, endedID}, ids(all))
	for i := range all {
		assert.NotNil(t, all[i].Launch)
	}
	metadata := list("metadata_only=true")
	assert.Equal(t, ids(all), ids(metadata))
	for i := range metadata {
		assert.Nil(t, metadata[i].Launch)
	}
}

// runAgent runs the toy agent with `continua run` and these flags, on the servers one and two,
// and returns what it printed.
func runAgent(t *testing.T, path, environment string, flags ...string) []string {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	args := append(append([]string{"agent"}, flags...), "--", self, environment, "one,two", path)
	a := startAgent(t, nil, "run", args...)
	var got []string
	for line := range a.lines {
		got = append(got, strings.TrimSpace(line))
	}
	require.Zero(t, a.exit(), a.stderr.String())
	return got
}

// `continua run --fork R --through 3` replays the first 3 calls of R and runs the rest live:
// the toy upstream appends only the line of the 4th call (#592). The same holds for a fork that
// the console armed, which `continua run --fork` binds. The shims find the fork by
// CONTINUA_RUN_ID, or by their processes when the agent does not pass it on.
func TestRunAFork(t *testing.T) {
	for _, tt := range []struct{ name, environment string }{
		{name: "a fork of the run", environment: "few"},
		{name: "an armed fork", environment: "all"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setSQLiteServeTestEnv(t)
			_, server := startServerProcess(t)
			t.Setenv("CONTINUA_ENDPOINT", server)
			path := filepath.Join(t.TempDir(), "counter")
			printed := []string{"appended one", "appended one", "appended two", "appended two"}
			require.Equal(t, printed, runAgent(t, path, tt.environment, "--name", "toys"))
			source := onlyRun(t, server)

			flags := []string{"--fork", source.Id.String(), "--through", "3"}
			var armed api.ForkRunResponse
			if tt.name == "an armed fork" {
				require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost,
					server+"/v1/runs/"+source.Id.String()+"/fork", `{"through_seq":3}`, &armed))
				// The launch did not record the temporary path of the counter, which looks like a
				// secret: a command with [HIDDEN] in it would not run.
				assert.Nil(t, armed.LaunchCommand)
				flags = []string{"--fork", armed.Run.Id.String()}
				// An armed run has its replay set: --through cannot change it, and the command
				// does not start.
				self, err := os.Executable()
				require.NoError(t, err)
				a := startAgent(t, nil, "run", "agent", flags[0], flags[1], "--through", "2", "--", self, tt.environment, "one,two", path)
				for line := range a.lines {
					assert.Fail(t, "the command started", line)
				}
				assert.NotZero(t, a.exit())
				assert.Contains(t, a.stderr.String(), "without --through")
			}
			assert.Equal(t, printed, runAgent(t, path, tt.environment, flags...))
			assert.Equal(t, []string{"one", "one", "two", "two", "two"}, linesOf(path))

			var runs api.RunList
			require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs", "", &runs))
			require.Len(t, runs.Runs, 2)
			fork := runDetail(t, server, runs.Runs[0].Id)
			if tt.name == "an armed fork" {
				assert.Equal(t, armed.Run.Id, fork.Id)
			}
			assert.Equal(t, api.RunStatusCompleted, fork.Status)
			assert.Equal(t, api.RunModeReplay, fork.Mode)
			assert.Equal(t, source.Id, *fork.SourceRunId)
			requireSteps(t, server, fork.Id, "replayed", "replayed", "replayed", "completed")
		})
	}
}

// Without the run to fork, `continua run --fork` does not start the command: it would run live
// what the fork must replay.
func TestRunAForkOfNoRun(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	self, err := os.Executable()
	require.NoError(t, err)
	a := startAgent(t, nil, "run", "command", "--fork", uuid.NewString(), "--", self)
	for line := range a.lines {
		assert.Fail(t, "the command started", line)
	}
	assert.NotZero(t, a.exit())
	assert.Contains(t, a.stderr.String(), "fork run")
}

// While a fork is armed and no shim is bound to it, a write of a shim that nothing binds to a
// run waits on a gate, and the toy upstream appends nothing. Cancelling the fork ends the arm
// (#592).
func TestAnArmedForkHoldsAnUnboundShim(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t)...)
	holdFor(t, server, "1s")
	run := createRun(t, server)
	path := filepath.Join(t.TempDir(), "counter")
	recorder := startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
	recorder.call(1, "append_line", appendArgs(path, "one"))
	assert.Equal(t, "appended one", recorder.nextResult(1, false))
	assert.Zero(t, recorder.exit())
	var armed api.ForkRunResponse
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, server+"/v1/runs/"+run.Id.String()+"/fork", `{}`, &armed))

	unbound := startWrapped(t, server, "", wrapArgs(t)...)
	unbound.call(1, "append_line", appendArgs(path, "two"))
	held := unbound.nextResult(1, true)
	assert.Contains(t, held, "Paused for human approval in Continua. Nothing ran.")
	assert.Contains(t, held, armed.Run.Id.String(), "the text names the run to release")
	assert.Equal(t, []string{"one"}, linesOf(path), "the call did not go upstream")
	var pending api.GateList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/gates?status=pending", "", &pending))
	require.Len(t, pending.Gates, 1)
	assert.Equal(t, api.GateKindApproval, pending.Gates[0].Kind)
	assert.Equal(t, armed.Run.Id, pending.Gates[0].OriginRunId, "the gate names the armed run")

	var cancelled api.Run
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, server+"/v1/runs/"+armed.Run.Id.String()+"/cancel", "", &cancelled))
	unbound.call(2, "append_line", appendArgs(path, "three"))
	assert.Equal(t, "appended three", unbound.nextResult(2, false))
	unbound.call(3, "append_line", appendArgs(path, "two"))
	assert.Equal(t, "appended two", unbound.nextResult(3, false), "the gate that nobody decided does not hold the call again")
	assert.Equal(t, []string{"one", "three", "two"}, linesOf(path))
	assert.Zero(t, unbound.exit())
}

// A policy decides before a call goes to the MCP server. The toy upstream appends no line for a
// call that is denied, or that needs an approval (#595).
func TestThePolicyDecidesBeforeTheCall(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t)...)
	var stored api.Policy
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, server+"/v1/policy", `{"base_version":0,"doc":{"servers":{"toy":{"tools":[
		{"match":"append_line","verdict":"deny","when":{"path":"$.line","op":"==","value":"denied"}},
		{"match":"append_line","verdict":"require_approval","hold_for":"1s","when":{"path":"$.line","op":"==","value":"held"}}]}}}}`, &stored))
	run := createRun(t, server)
	path := filepath.Join(t.TempDir(), "counter")
	agent := startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
	agent.call(1, "append_line", appendArgs(path, "denied"))
	assert.Contains(t, agent.nextResult(1, true), "the policy in Continua denies it (servers.toy.tools[0], version 1)")
	agent.call(2, "append_line", appendArgs(path, "held"))
	assert.Contains(t, agent.nextResult(2, true), "Paused for human approval in Continua. Nothing ran.")
	agent.call(3, "append_line", appendArgs(path, "allowed"))
	assert.Equal(t, "appended allowed", agent.nextResult(3, false))
	assert.Equal(t, []string{"allowed"}, linesOf(path))
	requireSteps(t, server, run.Id, "failed", "abandoned", "completed")
	assert.Zero(t, agent.exit())
}
