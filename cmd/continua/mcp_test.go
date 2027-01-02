package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api"
)

// testAgent is an agent that uses the MCP server of a process of its own: the toy, or the
// shim in front of it.
type testAgent struct {
	*testProcess
	t     *testing.T
	lines chan string
}

func startAgent(t *testing.T, env []string, program string, args ...string) *testAgent {
	t.Helper()
	return newAgent(t, startProcess(t, env, program, args...))
}

func newAgent(t *testing.T, p *testProcess) *testAgent {
	t.Helper()
	a := &testAgent{testProcess: p, t: t, lines: make(chan string, 100)}
	go func() {
		defer close(a.lines)
		lines := bufio.NewReader(a.stdout)
		for {
			line, err := lines.ReadString('\n')
			if err != nil {
				return
			}
			a.lines <- line
		}
	}()
	return a
}

func (a *testAgent) send(line string) {
	a.t.Helper()
	_, err := io.WriteString(a.stdin, line+"\n")
	require.NoError(a.t, err)
}

// next returns the next line that the agent gets, with its newline.
func (a *testAgent) next() string {
	a.t.Helper()
	select {
	case line, ok := <-a.lines:
		require.True(a.t, ok, "the MCP server closed its output")
		return line
	case <-time.After(30 * time.Second):
		require.FailNow(a.t, "the agent gets no message")
		return ""
	}
}

// call sends a tools/call of the toy with these JSON arguments.
func (a *testAgent) call(id int, tool, args string) {
	a.t.Helper()
	a.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, tool, args))
}

// nextResult returns the text of the next line, which is the result of the call with this
// id.
func (a *testAgent) nextResult(id int, isError bool) string {
	a.t.Helper()
	texts := a.nextTexts(id, isError)
	require.Len(a.t, texts, 1)
	return texts[0]
}

// nextRecorded returns the text of the next line, which is a recorded result that the agent
// can have seen before, so that it has to hear that the call did not run.
func (a *testAgent) nextRecorded(id int) string {
	a.t.Helper()
	texts := a.nextTexts(id, false)
	require.Len(a.t, texts, 2)
	assert.Equal(a.t, recordedNote, texts[1])
	return texts[0]
}

const recordedNote = "Continua: This call did not run. This is the recorded result of an earlier equal call."

func (a *testAgent) nextTexts(id int, isError bool) (texts []string) {
	a.t.Helper()
	line := a.next()
	var answer struct {
		ID     int `json:"id"`
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	require.NoError(a.t, json.Unmarshal([]byte(line), &answer), line)
	require.Equal(a.t, id, answer.ID, line)
	require.Equal(a.t, isError, answer.Result.IsError, line)
	for _, content := range answer.Result.Content {
		texts = append(texts, content.Text)
	}
	return texts
}

// exit closes the input of the MCP server and returns its exit code.
func (a *testAgent) exit() int {
	a.t.Helper()
	_ = a.stdin.Close()
	for range a.lines { // an answer that the test did not read
	}
	_ = a.cmd.Wait()
	return a.cmd.ProcessState.ExitCode()
}

// holdFor stores a policy that ends the hold of a call without a decision after that time. A run
// takes the policy that is active when it is made.
func holdFor(t *testing.T, server, hold string) {
	t.Helper()
	var stored api.Policy
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, server+"/v1/policy",
		fmt.Sprintf(`{"base_version":0,"doc":{"version":1,"defaults":{"hold_for":%q}}}`, hold), &stored))
}

// assertInDoubt checks what the shim tells the agent of a call that waited on the in_doubt gate
// of an equal write until the end of the hold (#591, #589): that write may have run, so the agent
// must not make it another way.
func assertInDoubt(t *testing.T, text string) {
	t.Helper()
	for _, want := range []string{"may have run", "do not do it another way", "waits for a decision", "After the decision, repeat this exact call"} {
		assert.Contains(t, text, want)
	}
}

// wrapArgs are the arguments of `continua mcp wrap` for the toy.
func wrapArgs(t *testing.T, toyArgs ...string) []string {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	return append([]string{"--name", "toy", "--", self}, toyArgs...)
}

// startWrapped starts the toy behind the shim, with the run of the calls or "". The test is the
// agent: each call starts another session of it.
func startWrapped(t *testing.T, endpoint, run string, args ...string) *testAgent {
	t.Helper()
	return startWrappedWith(t, wrapEnv(endpoint, run), args...)
}

// startWrappedWith is startWrapped with any environment. A call waits long for continua, as
// the tests run beside each other, also on a slow machine. A test of a continua that is away
// gives a shorter --begin-wait.
func startWrappedWith(t *testing.T, env []string, args ...string) *testAgent {
	t.Helper()
	return startAgent(t, env, "wrap", append([]string{"--begin-wait", "30s"}, args...)...)
}

func wrapEnv(endpoint, run string) []string {
	return []string{"CONTINUA_ENDPOINT=" + endpoint, "CONTINUA_RUN_ID=" + run}
}

// serverEnv is the environment of a server with a home of its own. The tests of the shim
// mostly wait for processes, so they run beside each other.
func serverEnv(t *testing.T, more ...string) []string {
	t.Helper()
	return append(sqliteServeEnv(filepath.Join(t.TempDir(), "home")), more...)
}

// noStartGrace lets a server mark the write of an executor that is gone at once: the grace
// is for executors that come back.
const noStartGrace = "ENGINE_START_GRACE=0"

// heldArgs are the arguments of a call that ends when the test calls release.
func heldArgs(t *testing.T, path string) (args string, release func()) {
	t.Helper()
	until := filepath.Join(t.TempDir(), "until")
	return fmt.Sprintf(`{"path":%q,"line":"one","until":%q}`, path, until), func() { appendText(until, "") }
}

// startNextAgent is startWrapped for another agent process.
func startNextAgent(t *testing.T, endpoint, run string, args ...string) *testAgent {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	inRead, inWrite, err := os.Pipe()
	require.NoError(t, err)
	outRead, outWrite, err := os.Pipe()
	require.NoError(t, err)
	cmd := exec.Command(self, append([]string{"--begin-wait", "30s"}, args...)...)
	cmd.Env = append(append(os.Environ(), testProgramEnv+"=next agent"), wrapEnv(endpoint, run)...)
	cmd.ExtraFiles = []*os.File{inRead, outWrite}
	cmd.WaitDelay = time.Second
	p := &testProcess{cmd: cmd, stdin: inWrite, stdout: outRead}
	cmd.Stderr = io.MultiWriter(t.Output(), &p.stderr)
	require.NoError(t, cmd.Start())
	_, _ = inRead.Close(), outWrite.Close()
	t.Cleanup(func() {
		_ = inWrite.Close()
		p.kill()
		_ = outRead.Close()
	})
	return newAgent(t, p)
}

func appendArgs(path, line string) string {
	return fmt.Sprintf(`{"path":%q,"line":%q}`, path, line)
}

func createRun(t *testing.T, server string) api.Run {
	t.Helper()
	var run api.Run
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, server+"/v1/runs", `{"origin":"gateway","name":"agent"}`, &run))
	return run
}

func runDetail(t *testing.T, server string, id uuid.UUID) api.RunDetail {
	t.Helper()
	var detail api.RunDetail
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs/"+id.String(), "", &detail))
	return detail
}

// onlyRun returns the one run of the server.
func onlyRun(t *testing.T, server string) api.RunDetail {
	t.Helper()
	var runs api.RunList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs", "", &runs))
	require.Len(t, runs.Runs, 1)
	return runDetail(t, server, runs.Runs[0].Id)
}

// requireSteps waits until the run has steps with these statuses, and returns them.
func requireSteps(t *testing.T, server string, run uuid.UUID, want ...api.StepStatus) []api.RunStep {
	t.Helper()
	var steps []api.RunStep
	var got []api.StepStatus
	if !assert.Eventually(t, func() bool {
		steps, got = runDetail(t, server, run).Steps, got[:0]
		for i := range steps {
			got = append(got, steps[i].Status)
		}
		return slices.Equal(got, want)
	}, 30*time.Second, 5*time.Millisecond) {
		require.FailNow(t, "wrong steps", "want %v, got %v", want, got)
	}
	return steps
}

// sessionLine is a line of an MCP client and the number of lines that the toy sends next.
type sessionLine struct {
	line    string
	answers int
}

const meta2026 = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"toy-agent","version":"9"},` +
	`"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}`

// sessions are whole MCP sessions, with spaces, escapes, numbers and key orders that a
// decoder and an encoder would change.
var sessions = map[string][]sessionLine{
	"2025-11-25": {
		{`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"roots":{}},"clientInfo":{"name":"toy-agent","version":"9"}}}`, 1},
		{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, 0},
		{`{"method":"tools/list","id":"list é","jsonrpc":"2.0"}`, 1},
		{`  {"jsonrpc" : "2.0", "id" : 1.0, "method" : "ping"}  ` + "\r", 1},
		{`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"toy:\/\/big","pad":"` + strings.Repeat("x", 1<<20) + `"}}`, 1},
		{`{"jsonrpc":"2.0","id":3,"method":"no/such","params":{"n":1e400,"n":2}}`, 1},
		{`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ask","_meta":{"progressToken":"p"}}}`, 2},
		{`{"jsonrpc":"2.0","id":"q-4","result":{"roots":[ ]}}`, 1},
		{`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"/no/such"}}}`, 1},
		{`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"none"}}`, 1},
		{`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":77}}`, 0},
		{`[{"jsonrpc":"2.0","method":"notifications/x"}, {"jsonrpc":"2.0","id":7,"method":"ping"}]`, 1},
	},
	"2026-07-28": {
		{`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + meta2026 + `}}`, 1},
		{`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{` + meta2026 + `,"name":"ask"}}`, 2},
		{`{"jsonrpc":"2.0","id":"q-2","result":{}}`, 1},
		{`{"jsonrpc":"2.0","id":3,"method":"server/discover","params":{` + meta2026 + `}}`, 1},
	},
}

// A recorded MCP session passes through byte for byte, in both directions, with the exit
// code and the standard error of the server (#150). The recording is the same session
// without the shim.
func TestWrapPassesASessionThrough(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t)...)
	for version, session := range sessions {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			files := t.TempDir()
			play := func(a *testAgent) (output string) {
				var got strings.Builder
				for _, l := range session {
					a.send(l.line)
					for range l.answers {
						got.WriteString(a.next())
					}
				}
				assert.Equal(t, 3, a.exit(), "the exit code of the server")
				return got.String()
			}
			direct, wrapped := filepath.Join(files, "direct"), filepath.Join(files, "wrapped")
			want := play(startAgent(t, nil, "toy", "--exit", "3", "--record", direct))
			shim := startWrapped(t, server, "", wrapArgs(t, "--exit", "3", "--record", wrapped)...)
			got := play(shim)
			requireSameText(t, want, got, "what the agent got")
			assert.Equal(t, "toy: started\n", shim.stderr.String())
			sent, err := os.ReadFile(direct)
			require.NoError(t, err)
			passed, err := os.ReadFile(wrapped)
			require.NoError(t, err)
			requireSameText(t, string(sent), string(passed), "what the server got")
			assert.Equal(t, len(session), strings.Count(string(sent), "\n"))
		})
	}
}

// requireSameText compares texts of megabytes without a difference of megabytes.
func requireSameText(t *testing.T, want, got, what string) {
	t.Helper()
	wants, gots := strings.SplitAfter(want, "\n"), strings.SplitAfter(got, "\n")
	for i := range min(len(wants), len(gots)) {
		if wants[i] != gots[i] {
			require.Failf(t, what, "line %d differs:\nwithout the shim: %.300s\nwith the shim:    %.300s", i+1, wants[i], gots[i])
		}
	}
	require.Len(t, gots, len(wants), what)
}

// A line that is not JSON does not reach the server, which may read more than JSON. The
// session goes on after it.
func TestWrapPassesOnlyJSON(t *testing.T) {
	t.Parallel()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	files := t.TempDir()
	record, path := filepath.Join(files, "record"), filepath.Join(files, "counter")
	a := startWrapped(t, down.URL, "", wrapArgs(t, "--record", record)...)
	a.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"append_line","arguments":{"x":NaN,` + appendArgs(path, "one")[1:] + `}}`)
	assert.Contains(t, a.next(), `"id":null,"error":{"code":-32700,`)
	a.send("")
	assert.Contains(t, a.next(), "Parse error", "an empty line is for the server to judge")
	a.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	assert.Contains(t, a.next(), `"id":2`)
	assert.Zero(t, a.exit())
	assert.Equal(t, []string{"", `{"jsonrpc":"2.0","id":2,"method":"ping"}`}, linesOf(record))
}

// Every tools/call becomes a step and a span of one run, and the shim tells continua what
// its upstream is, without its secrets (#150).
func TestWrapRecordsEachCall(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t)...)
	path := filepath.Join(t.TempDir(), "counter")
	args := wrapArgs(t, "--api-key", "argument-secret")
	a := startWrapped(t, server, "", args...)
	for _, l := range sessions["2025-11-25"][:3] {
		a.send(l.line)
		if l.answers > 0 {
			a.next()
		}
	}
	a.call(1, "append_line", appendArgs(path, "one"))
	assert.Equal(t, "appended one", a.nextResult(1, false))
	a.call(2, "append_line", appendArgs(path, "one"))
	a.nextResult(2, false)
	a.call(3, "read_file", `{"path":"/no/such"}`)
	a.nextResult(3, true)
	a.call(4, "none", `{}`)
	assert.Contains(t, a.next(), "Unknown tool: none")
	assert.Equal(t, []string{"one", "one"}, linesOf(path))

	run := onlyRun(t, server)
	assert.Equal(t, api.RunStatusOpen, run.Status)
	assert.Equal(t, "toy-agent", run.Name)
	steps := requireSteps(t, server, run.Id, "completed", "completed", "completed", "failed")
	assert.Equal(t, []int32{1, 2}, []int32{*steps[0].Occurrence, *steps[1].Occurrence})
	assert.True(t, steps[2].IsError)
	assert.Equal(t, "Unknown tool: none (JSON-RPC error -32602)", *steps[3].Error)
	var spans api.SpanList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/api/traces/"+run.TraceId.String()+"/spans", "", &spans))
	require.Len(t, spans.Spans, 4)
	for i, span := range spans.Spans {
		assert.Equal(t, steps[i].SpanId, span.SpanId)
		assert.Equal(t, "toy/"+*steps[i].Tool, span.Name)
		assert.NotNil(t, span.EndedAt)
	}

	var catalog struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	require.Equal(t, http.StatusOK,
		engineRequest(t, http.MethodGet, server+"/v1/runs/"+run.Id.String()+"/tool-catalogs/toy", "", &catalog))
	assert.Len(t, catalog.Tools, 4)

	var executor api.Executor
	requireExecutor := func() {
		t.Helper()
		require.Equal(t, http.StatusOK,
			engineRequest(t, http.MethodGet, server+"/v1/executors/"+*steps[0].ExecutorId, "", &executor))
	}
	requireExecutor()
	assert.True(t, executor.Attached)
	assert.Equal(t, api.ExecutorKindShim, executor.Kind)
	assert.Equal(t, []string{args[3], "--api-key", "[HIDDEN]"}, *executor.UpstreamArgv)
	assert.Regexp(t, "^hmac:[0-9a-f]{64}$", *executor.UpstreamSha256, "the arguments can hold a secret")
	cwd, err := os.Getwd()
	require.NoError(t, err)
	assert.Equal(t, cwd, executor.Cwd)
	assert.Equal(t, "toy-agent", executor.ClientInfo.Name)

	assert.Zero(t, a.exit())
	assert.Eventually(t, func() bool {
		requireExecutor()
		return !executor.Attached
	}, 30*time.Second, 5*time.Millisecond, "the end of the shim ends its attachment")
}

// With --url the MCP server is remote, and gets the headers of the command line. Continua
// gets neither them nor the path of the URL.
func TestWrapARemoteServer(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t)...)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer header-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"remote"}]}}`)
	}))
	t.Cleanup(remote.Close)
	proxy := newContinuaProxy(t, server)
	a := startWrappedWith(t, append(wrapEnv(proxy.URL, ""), "TOY_TOKEN=header-secret"), "--name", "remote", "--url", remote.URL+"/path-secret", "--header", "Authorization: Bearer ${TOY_TOKEN}")
	a.call(1, "any", `{}`)
	assert.Equal(t, "remote", a.nextResult(1, false))
	steps := requireSteps(t, server, onlyRun(t, server).Id, "completed")
	var executor api.Executor
	require.Equal(t, http.StatusOK,
		engineRequest(t, http.MethodGet, server+"/v1/executors/"+*steps[0].ExecutorId, "", &executor))
	assert.Equal(t, remote.URL, *executor.UpstreamUrl)
	assert.Zero(t, a.exit())
	assert.NotContains(t, proxy.bodies(), "-secret")
}

// Nothing of the agent's environment reaches continua, and no secret argument.
func TestWrapSendsNoSecrets(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t)...)
	proxy := newContinuaProxy(t, server)
	env := append(wrapEnv(proxy.URL, ""), "A_SECRET=environment-secret")
	a := startWrappedWith(t, env, wrapArgs(t, "--api-key", "argument-secret")...)
	a.call(1, "read_file", `{"path":"/no/such"}`)
	a.nextResult(1, true)
	assert.Zero(t, a.exit())
	sent := proxy.bodies()
	assert.Contains(t, sent, "upstream_argv")
	assert.Contains(t, sent, "/no/such")
	for _, secret := range []string{"environment-secret", "A_SECRET", "argument-secret"} {
		assert.NotContains(t, sent, secret)
	}
}

// Without continua a tools/call fails with an error that says what to do, and does not
// run. Everything else passes (#150).
func TestWrapFailsClosed(t *testing.T) {
	t.Parallel()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	path := filepath.Join(t.TempDir(), "counter")
	a := startWrapped(t, down.URL, "", append([]string{"--begin-wait", "2s"}, wrapArgs(t)...)...)
	a.call(1, "append_line", appendArgs(path, "lost"))
	a.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	assert.Equal(t, `{"jsonrpc":"2.0","id":2,"result":{}}`+"\n", a.next(), "a ping does not wait for the call")
	text := a.nextResult(1, true)
	assert.Contains(t, text, "This call did not run, because Continua is not reachable at "+down.URL+" to record it (dial tcp")
	assert.Contains(t, text, "Start Continua with `continua serve` and call the tool again.")
	assert.Contains(t, text, "add --fail-open to `continua mcp wrap`")
	assert.Empty(t, linesOf(path))
	assert.Zero(t, a.exit())
	assert.Contains(t, a.stderr.String(), "each tool call fails until it is back")
}

// The shim that failed a call records the next one when continua is there.
func TestWrapConnectsToAContinuaThatStartsLater(t *testing.T) {
	t.Parallel()
	proxy := newContinuaProxy(t, "")
	path := filepath.Join(t.TempDir(), "counter")
	a := startWrapped(t, proxy.URL, "", append([]string{"--begin-wait", "5s"}, wrapArgs(t)...)...)
	a.call(1, "append_line", appendArgs(path, "lost"))
	a.nextResult(1, true)
	_, server := startServerProcess(t, serverEnv(t)...)
	requireRegistered(t, server, "starts-the-engine") // so that the call does not wait for it
	proxy.setTarget(t, server)
	a.call(2, "append_line", appendArgs(path, "kept"))
	assert.Equal(t, "appended kept", a.nextResult(2, false))
	assert.Equal(t, []string{"kept"}, linesOf(path))
	requireSteps(t, server, onlyRun(t, server).Id, "completed")
}

// With --fail-open a call runs without continua, and the shim says so.
func TestWrapFailOpen(t *testing.T) {
	t.Parallel()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	path := filepath.Join(t.TempDir(), "counter")
	const wait = 5 * time.Second
	a := startWrapped(t, down.URL, "", append([]string{"--fail-open", "--begin-wait", wait.String()}, wrapArgs(t)...)...)
	a.call(1, "append_line", appendArgs(path, "one"))
	assert.Equal(t, "appended one", a.nextResult(1, false))
	started := time.Now()
	a.call(2, "append_line", appendArgs(path, "two"))
	a.nextResult(2, false)
	assert.Less(t, time.Since(started), wait, "only the first call waits for a restart")
	assert.Zero(t, a.exit())
	assert.Equal(t, []string{"one", "two"}, linesOf(path))
	assert.Equal(t, 2, strings.Count(a.stderr.String(),
		"sent a call of toy/append_line unrecorded, because Continua is not reachable"), a.stderr.String())
}

// When the agent ends, the shim detaches at once, so its running write is in doubt. It then
// records the results of the calls that are upstream, which settles them (#150).
func TestWrapRecordsAfterTheAgentEnded(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	run := createRun(t, server)
	path := filepath.Join(t.TempDir(), "counter")
	write, release := heldArgs(t, path)
	a := startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
	a.call(1, "append_line", write)
	require.Eventually(t, func() bool { return len(linesOf(path)) == 1 }, 30*time.Second, time.Millisecond)
	assert.Equal(t, api.StepStatusRunning, runDetail(t, server, run.Id).Steps[0].Status)
	require.NoError(t, a.stdin.Close())
	requireSteps(t, server, run.Id, "in_doubt")
	release()
	assert.Equal(t, "appended one", a.nextResult(1, false), "somebody can still read the answer")
	assert.Zero(t, a.exit())
	steps := runDetail(t, server, run.Id).Steps
	require.Len(t, steps, 1)
	assert.Equal(t, api.StepStatusCompleted, steps[0].Status, "the shim ends after it recorded the result")
	assert.NotNil(t, steps[0].Output)
}

// An agent dies during a write, and the next one makes the same write on the same run. While
// the write is in doubt, the second agent learns to ask the user. The first shim still
// records the late result, and the second agent gets it when it makes the write again. Each
// further write that it wants runs (#150).
func TestWrapTheNextAgentDoesNotRepeatAWrite(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	holdFor(t, server, "1s")
	run := createRun(t, server)
	path := filepath.Join(t.TempDir(), "counter")
	write, release := heldArgs(t, path)
	first := startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
	first.call(1, "append_line", write)
	require.Eventually(t, func() bool { return len(linesOf(path)) == 1 }, 30*time.Second, time.Millisecond)
	// The death of the agent closes both ends that it had.
	require.NoError(t, first.stdin.Close())
	require.NoError(t, first.stdout.Close())
	requireSteps(t, server, run.Id, "in_doubt")

	second := startNextAgent(t, server, run.Id.String(), wrapArgs(t)...)
	second.call(1, "append_line", write)
	assertInDoubt(t, second.nextResult(1, true))
	release()
	requireSteps(t, server, run.Id, "completed")
	require.NoError(t, first.cmd.Wait(), "the shim of the dead agent ends by itself")
	second.call(2, "append_line", write)
	assert.Equal(t, "appended one", second.nextRecorded(2))
	assert.Equal(t, []string{"one"}, linesOf(path), "the second agent gets the result of the first one")
	for id := 3; id <= 4; id++ {
		second.call(id, "append_line", write)
		assert.Equal(t, "appended one", second.nextResult(id, false))
	}
	assert.Equal(t, []string{"one", "one", "one"}, linesOf(path))
	requireSteps(t, server, run.Id, "completed", "completed", "completed")
	assert.Zero(t, second.exit())
}

// The second pass of a run gets the recorded result of the first one, also when the answer of
// continua to its begin is lost. The write does not run again (#150).
func TestWrapTakesOverALostBegin(t *testing.T) {
	t.Parallel()
	noAnswer := func(t *testing.T, a *testAgent, _ *continuaProxy, _ *testProcess, server string, _ []string) string {
		assert.Contains(t, a.nextResult(1, true), "This call was not sent to the MCP server")
		return server
	}
	tests := []struct {
		name string
		// lose loses the answer that the proxy holds, and returns the server that runs next.
		// env is that of the server.
		lose func(t *testing.T, a *testAgent, proxy *continuaProxy, process *testProcess, server string, env []string) string
		// pause is the time until the agent makes the call again.
		pause time.Duration
	}{
		{name: "the answer does not come", lose: noAnswer},
		{name: "the answer does not come, and the agent waits", lose: noAnswer, pause: time.Second},
		{name: "the server dies", lose: func(t *testing.T, a *testAgent, proxy *continuaProxy, process *testProcess, _ string, env []string) string {
			process.kill()
			proxy.setTarget(t, "")
			proxy.CloseClientConnections()
			assert.Contains(t, a.nextResult(1, true), "This call was not sent to the MCP server")
			_, server := startServerProcess(t, env...)
			requireRegistered(t, server, "starts-the-engine") // so that the call does not wait for it
			proxy.setTarget(t, server)
			return server
		}},
		{name: "the agent cancels the call", lose: func(_ *testing.T, a *testAgent, _ *continuaProxy, _ *testProcess, server string, _ []string) string {
			a.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
			return server
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := serverEnv(t, noStartGrace)
			process, server := startServerProcess(t, env...)
			run := createRun(t, server)
			proxy := newContinuaProxy(t, server)
			path := filepath.Join(t.TempDir(), "counter")
			args := append([]string{"--begin-wait", "5s"}, wrapArgs(t)...)
			a := startWrapped(t, proxy.URL, run.Id.String(), args...)
			a.call(1, "append_line", appendArgs(path, "one"))
			assert.Equal(t, "appended one", a.nextResult(1, false))
			assert.Zero(t, a.exit())

			proxy.stop, proxy.after = ":resolve", true
			a = startNextAgent(t, proxy.URL, run.Id.String(), args...)
			a.call(1, "append_line", appendArgs(path, "one"))
			<-proxy.held
			server = tt.lose(t, a, proxy, process, server, env)
			time.Sleep(tt.pause)
			a.call(2, "append_line", appendArgs(path, "one"))
			// The call takes the begin over, or the shim gave its result back before: then the agent
			// also hears that the result is a recorded one (#807).
			texts := a.nextTexts(2, false)
			assert.Equal(t, "appended one", texts[0])
			if len(texts) > 1 || tt.pause > 0 {
				assert.Equal(t, []string{recordedNote}, texts[1:])
			}
			assert.Equal(t, []string{"one"}, linesOf(path))
			a.call(3, "append_line", appendArgs(path, "one"))
			assert.Equal(t, "appended one", a.nextResult(3, false))
			assert.Equal(t, []string{"one", "one"}, linesOf(path), "the first pass made one call")
			assert.Zero(t, a.exit())
			for _, step := range runDetail(t, server, run.Id).Steps {
				assert.Contains(t, []api.StepStatus{api.StepStatusCompleted, api.StepStatusReplayed}, step.Status)
			}
		})
	}
}

// The death of the shim marks its running write in_doubt at once (#150).
func TestWrapDropsItsAttachment(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	run := createRun(t, server)
	write, release := heldArgs(t, filepath.Join(t.TempDir(), "counter"))
	defer release() // the toy ends then
	a := startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
	a.call(1, "append_line", write)
	requireSteps(t, server, run.Id, "running")
	require.NoError(t, a.cmd.Process.Kill())
	killed := time.Now()
	requireSteps(t, server, run.Id, "in_doubt")
	assert.Less(t, time.Since(killed), 5*time.Second, "the server does not wait for a heartbeat")
}

// When the MCP server dies during a write, the agent learns that the call may have run,
// and the step is in_doubt. Another session of the agent does not run it again.
func TestWrapWhenTheServerDies(t *testing.T) {
	t.Parallel()
	for name, how := range map[string]string{"before its answer": `"die":true`, "in its answer": `"die":true,"cut":true`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
			holdFor(t, server, "1s")
			run := createRun(t, server)
			path := filepath.Join(t.TempDir(), "counter")
			die := fmt.Sprintf(`{"path":%q,"line":"one",%s}`, path, how)
			a := startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
			a.call(1, "append_line", die)
			const lost = "The answer of the MCP server toy is lost: the MCP server ended. The call may have run."
			assert.Equal(t, lost+" Do not call the tool again. Ask the user to check whether the call took effect.", a.nextResult(1, true))
			assert.Equal(t, 7, a.exit(), "the exit code of the MCP server")
			steps := requireSteps(t, server, run.Id, "in_doubt")
			assert.Equal(t, lost, *steps[0].Error)

			a = startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
			a.call(1, "append_line", die)
			assertInDoubt(t, a.nextResult(1, true))
			assert.Equal(t, []string{"one"}, linesOf(path))
		})
	}
}

// The agent gets an answer that is not valid JSON, and the step is in doubt at once: the
// shim does not wait for another answer when the agent ends.
func TestWrapAnAnswerThatIsNotJSON(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	holdFor(t, server, "1s")
	run := createRun(t, server)
	path := filepath.Join(t.TempDir(), "counter")
	write := fmt.Sprintf(`{"path":%q,"line":"one","nan":true}`, path)
	a := startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
	a.call(1, "append_line", write)
	assert.Equal(t, `{"jsonrpc":"2.0","id":1,"result":{"content":[],"structuredContent":{"mean":NaN}}}`+"\n", a.next())
	steps := requireSteps(t, server, run.Id, "in_doubt")
	assert.Contains(t, *steps[0].Error, "it is not a valid JSON-RPC response")
	ended := time.Now()
	assert.Zero(t, a.exit())
	assert.Less(t, time.Since(ended), 10*time.Second)

	a = startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
	a.call(1, "append_line", write)
	assertInDoubt(t, a.nextResult(1, true))
	assert.Equal(t, []string{"one"}, linesOf(path))
}

// Some MCP servers write their log to the standard output. A line of it can have the id of a
// call, and is no answer to it: Continua gets the real answer.
func TestWrapALogLineIsNoAnswer(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t)...)
	run := createRun(t, server)
	path := filepath.Join(t.TempDir(), "counter")
	a := startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
	logs := []string{
		`INFO loaded user {"id": ID, "name": "ann"}`,
		`DEBUG sending {"jsonrpc":"2.0","id":ID,"result":{"content":[]}}`,
		`{"level":"info","id":ID}`,
		`{"level":"error","id":ID,"error":"no such user","mean":NaN}`,
		// An answer with a raw line break in it: only the second line has the id.
		`{"result":{"content":[{"type":"text","text":"a` + "\n" + `b"}]},"jsonrpc":"2.0","id":ID}`,
	}
	want := make([]api.StepStatus, len(logs))
	for i, log := range logs {
		want[i] = "completed"
		log = strings.ReplaceAll(log, "ID", strconv.Itoa(i+1))
		args, err := json.Marshal(map[string]string{"path": path, "line": strconv.Itoa(i), "say": log})
		require.NoError(t, err)
		a.call(i+1, "append_line", string(args))
		for line := range strings.SplitSeq(log, "\n") {
			assert.Equal(t, line+"\n", a.next(), "the agent gets the line as it is")
		}
		assert.Equal(t, fmt.Sprintf("appended %d", i), a.nextResult(i+1, false))
	}
	requireSteps(t, server, run.Id, want...)
	assert.Zero(t, a.exit())
}

// A call that runs for longer than a restart of continua and its start grace is not in
// doubt: the shim attaches to the next server in time (#150).
func TestWrapAttachesAgain(t *testing.T) {
	t.Parallel()
	env := serverEnv(t)
	process, server := startServerProcess(t, env...)
	run := createRun(t, server)
	proxy := newContinuaProxy(t, server)
	path := filepath.Join(t.TempDir(), "counter")
	a := startWrapped(t, proxy.URL, run.Id.String(), wrapArgs(t)...)
	a.call(1, "append_line", fmt.Sprintf(`{"path":%q,"line":"one","sleep_ms":5000}`, path))
	require.Eventually(t, func() bool { return len(linesOf(path)) == 1 }, 30*time.Second, time.Millisecond)

	process.kill()
	proxy.setTarget(t, "")
	next, server := startServerProcess(t, env...)
	proxy.setTarget(t, server)
	var executor api.Executor
	require.Eventually(t, func() bool {
		id := *runDetail(t, server, run.Id).Steps[0].ExecutorId
		return engineRequest(t, http.MethodGet, server+"/v1/executors/"+id, "", &executor) == http.StatusOK && executor.Attached
	}, 30*time.Second, 5*time.Millisecond)
	assert.Equal(t, "appended one", a.nextResult(1, false))
	requireSteps(t, server, run.Id, "completed")
	assert.Equal(t, []string{"one"}, linesOf(path))
	assert.Zero(t, a.exit())
	next.kill()
	assert.NotContains(t, next.stderr.String(), "engine_steps_in_doubt")
}

// The MCP client of the Python SDK works through the shim. It gives the shim no
// CONTINUA_RUN_ID, and the calls still join the run of `continua run` (#584). The test needs
// uv, and the network for the first run, so it runs only with CONTINUA_TEST_MCP_PYTHON=1.
func TestWrapWithThePythonClient(t *testing.T) {
	if os.Getenv("CONTINUA_TEST_MCP_PYTHON") == "" {
		t.Skip("set CONTINUA_TEST_MCP_PYTHON=1 to run it")
	}
	t.Parallel()
	self, err := os.Executable()
	require.NoError(t, err)
	for _, tt := range []struct {
		// name is also the name of the run.
		name string
		// launch starts the agent as the test program.
		launch  []string
		program string
		status  api.RunStatus
		// sessions is "each" for a session for each call.
		sessions string
	}{
		{name: "mcp", program: "wrap", status: api.RunStatusOpen, sessions: "one"},
		{
			name: "python agent", launch: []string{self, "wrap", "--name", "python agent", "--"}, program: "run",
			status: api.RunStatusCompleted, sessions: "one",
		},
		{
			name: "python agent with a session for each call", launch: []string{self, "wrap", "--name", "python agent with a session for each call", "--"},
			program: "run", status: api.RunStatusCompleted, sessions: "each",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, server := startServerProcess(t, serverEnv(t)...)
			path := filepath.Join(t.TempDir(), "counter")
			calls := fmt.Sprintf(`[["append_line",%[1]s],["append_line",%[1]s],["read_file",{"path":%[2]q}]]`, appendArgs(path, "one"), path)
			argv := slices.Concat(tt.launch, []string{"uv", "run", "--no-project", "--with", "mcp==1.26.0", "python",
				filepath.Join("testdata", "mcp_agent.py"), tt.sessions, calls, self}, wrapArgs(t))
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Env = append(os.Environ(), testProgramEnv+"="+tt.program, "CONTINUA_ENDPOINT="+server)
			cmd.Stderr = t.Output()
			out, err := cmd.Output()
			require.NoError(t, err)
			assert.JSONEq(t, `{"tools":["read_file","append_line","ask"],"results":[{"error":false,"text":"appended one"},
				{"error":false,"text":"appended one"},{"error":false,"text":"one\none\n"}]}`, string(out))
			run := onlyRun(t, server)
			assert.Equal(t, tt.name, run.Name)
			assert.Equal(t, tt.status, run.Status)
			requireSteps(t, server, run.Id, "completed", "completed", "completed")
		})
	}
}

// With 10 minutes between two calls, one connection starts a new run, in which the calls
// count from 1 again (#584).
func TestWrapStartsANewRunAfterAnIdleTime(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	path := filepath.Join(t.TempDir(), "counter")
	a := startWrapped(t, server, "", wrapArgs(t)...)
	for id := 1; id <= 2; id++ {
		a.call(id, "append_line", appendArgs(path, "one"))
		a.nextResult(id, false)
	}
	first := onlyRun(t, server)
	requireSteps(t, server, first.Id, "completed", "completed")

	// Now the calls were 10 minutes ago.
	db, err := sql.Open("sqlite", filepath.Join(home, "continua.db")+"?_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	for _, column := range [][2]string{
		{"engine_runs", "created_at"}, {"engine_runs", "last_call_at"}, {"engine_steps", "ended_at"},
	} {
		_, err := db.Exec(fmt.Sprintf("UPDATE %[1]s SET %[2]s = %[2]s - 600000000", column[0], column[1]))
		require.NoError(t, err)
	}

	for id := 3; id <= 4; id++ {
		a.call(id, "append_line", appendArgs(path, "one"))
		a.nextResult(id, false)
	}
	var runs api.RunList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs", "", &runs))
	require.Len(t, runs.Runs, 2)
	assert.NotNil(t, runs.Runs[0].CaptureGroup)
	assert.Equal(t, runs.Runs[1].CaptureGroup, runs.Runs[0].CaptureGroup)
	var executors [2]string
	for i := range runs.Runs {
		steps := requireSteps(t, server, runs.Runs[i].Id, "completed", "completed")
		assert.Equal(t, []int32{1, 2}, []int32{*steps[0].Occurrence, *steps[1].Occurrence})
		executors[i] = *steps[0].ExecutorId
	}
	assert.Equal(t, executors[0], executors[1], "the same connection")
	assert.Len(t, linesOf(path), 4)
	assert.Zero(t, a.exit())
}

// A shim can live longer than the `continua run` that started it. Then its calls do not run.
func TestWrapAfterTheEndOfItsRun(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	run := createRun(t, server)
	path := filepath.Join(t.TempDir(), "counter")
	a := startWrapped(t, server, run.Id.String(), wrapArgs(t)...)
	var ended api.Run
	require.Equal(t, http.StatusOK,
		engineRequest(t, http.MethodPost, server+"/v1/runs/"+run.Id.String()+"/finish", `{"status":"completed"}`, &ended))
	a.call(1, "append_line", appendArgs(path, "one"))
	text := a.nextResult(1, true)
	assert.Contains(t, text, "This call did not run, because Continua did not record it: ")
	assert.Contains(t, text, "Start the agent again for a new run, for example with `continua run`.")
	assert.Empty(t, linesOf(path))
}

// Calls run at the same time and end in any order. The cancellation of one reaches the
// server, and its late result is recorded.
func TestWrapConcurrentAndCancelledCalls(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	files := t.TempDir()
	path, record := filepath.Join(files, "counter"), filepath.Join(files, "record")
	a := startWrapped(t, server, "", wrapArgs(t, "--record", record)...)
	slow, release := heldArgs(t, path)
	a.call(1, "append_line", slow)
	a.call(2, "append_line", appendArgs(path, "fast"))
	a.nextResult(2, false)
	const cancelled = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1,"reason":"too slow"}}`
	a.send(cancelled)
	require.Eventually(t, func() bool { return slices.Contains(linesOf(record), cancelled) }, 30*time.Second, time.Millisecond)
	release()
	requireSteps(t, server, onlyRun(t, server).Id, "completed", "completed")
	assert.Equal(t, cancelled, linesOf(record)[2])

	// The agent did not wait for that result, so it gets it when it makes the call again.
	a.nextResult(1, false)
	a.call(3, "append_line", slow)
	assert.Equal(t, "appended one", a.nextRecorded(3))
	assert.Len(t, linesOf(path), 2)
	assert.Zero(t, a.exit())
}

// A client gives a write up without a notifications/cancelled, as Hermes does after its timeout,
// and the model makes the call again while the first one runs. The write runs once, and the agent
// gets its result (#780).
func TestWrapASilentTimeout(t *testing.T) {
	t.Parallel()
	const ping = `{"jsonrpc":"2.0","id":9,"method":"ping"}`
	written := func(t *testing.T, path string, n int) {
		t.Helper()
		require.Eventually(t, func() bool { return len(linesOf(path)) == n }, 30*time.Second, time.Millisecond)
	}

	t.Run("the write ends while the next call waits", func(t *testing.T) {
		t.Parallel()
		_, server := startServerProcess(t, serverEnv(t)...)
		path := filepath.Join(t.TempDir(), "counter")
		a := startWrapped(t, server, "", wrapArgs(t)...)
		slow, release := heldArgs(t, path)
		a.call(1, "append_line", slow)
		written(t, path, 1)
		a.call(2, "append_line", slow)
		a.send(ping)
		assert.Contains(t, a.next(), `"id":9`, "the shim has the call")
		release()
		assert.Equal(t, "appended one", a.nextResult(1, false))
		text := a.nextResult(2, true)
		assert.Contains(t, text, "This call did not run")
		assert.Contains(t, text, "appended one")
		assert.Len(t, linesOf(path), 1, "the write runs once")
		requireSteps(t, server, onlyRun(t, server).Id, "completed")

		a.call(3, "append_line", slow)
		assert.Equal(t, "appended one", a.nextResult(3, false))
		assert.Len(t, linesOf(path), 2, "a call after the answer runs")
		assert.Zero(t, a.exit())
	})
	t.Run("the write ends after the next call", func(t *testing.T) {
		t.Parallel()
		_, server := startServerProcess(t, serverEnv(t)...)
		path := filepath.Join(t.TempDir(), "counter")
		// The first call begins within this time also on a slow machine, and the second one waits
		// for all of it.
		a := startWrapped(t, server, "", append([]string{"--begin-wait", "10s"}, wrapArgs(t)...)...)
		slow, release := heldArgs(t, path)
		a.call(1, "append_line", slow)
		written(t, path, 1)
		a.call(2, "append_line", slow)
		assert.Contains(t, a.nextResult(2, true), "The first call has not ended")
		release()
		assert.Equal(t, "appended one", a.nextResult(1, false))
		// No equal call heard of this result, so the next one gets it.
		a.call(3, "append_line", slow)
		assert.Equal(t, "appended one", a.nextRecorded(3))
		assert.Len(t, linesOf(path), 1)
		a.call(4, "append_line", slow)
		assert.Equal(t, "appended one", a.nextResult(4, false))
		assert.Len(t, linesOf(path), 2)
		assert.Zero(t, a.exit())
	})
	t.Run("continua restarts while the next call waits", func(t *testing.T) {
		t.Parallel()
		env := serverEnv(t, noStartGrace)
		process, server := startServerProcess(t, env...)
		run := createRun(t, server).Id
		proxy := newContinuaProxy(t, server)
		path := filepath.Join(t.TempDir(), "counter")
		a := startWrapped(t, proxy.URL, run.String(), wrapArgs(t)...)
		slow, release := heldArgs(t, path)
		a.call(1, "append_line", slow)
		written(t, path, 1)
		a.call(2, "append_line", slow)
		a.send(ping)
		assert.Contains(t, a.next(), `"id":9`, "the shim has the call")
		process.kill()
		proxy.setTarget(t, "")
		_, server = startServerProcess(t, env...)
		proxy.setTarget(t, server)
		release()
		assert.Equal(t, "appended one", a.nextResult(1, false))
		assert.Contains(t, a.nextResult(2, true), "appended one")
		assert.Len(t, linesOf(path), 1, "the write runs once")
		requireSteps(t, server, run, "completed")
		assert.Zero(t, a.exit())
	})
}

// An agent can open an MCP session for each call, and more than one at a time. What one of
// its sessions got is used up for all of them, and what none of them got is not (#584).
func TestWrapTheSessionsOfAnAgent(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	// write makes the write in a session of its own.
	write := func(a *testAgent, args string) *testAgent {
		a.call(1, "append_line", args)
		return a
	}
	slow := func(path string) string { return fmt.Sprintf(`{"path":%q,"line":"one","sleep_ms":1500}`, path) }
	// end ends a session during its write.
	end := func(t *testing.T, a *testAgent, path string) {
		t.Helper()
		require.Eventually(t, func() bool { return len(linesOf(path)) == 1 }, 30*time.Second, time.Millisecond)
		require.NoError(t, a.stdin.Close())
		require.NoError(t, a.stdout.Close())
	}

	t.Run("the retry comes before the result", func(t *testing.T) {
		run, path := createRun(t, server).Id, filepath.Join(t.TempDir(), "counter")
		session := func() *testAgent { return startWrapped(t, server, run.String(), wrapArgs(t)...) }
		end(t, write(session(), slow(path)), path)
		requireSteps(t, server, run, "in_doubt")
		assert.Equal(t, "appended one", write(session(), slow(path)).nextRecorded(1), "the call waits for the result")
		assert.Len(t, linesOf(path), 1)
		assert.Equal(t, "appended one", write(session(), slow(path)).nextResult(1, false))
		assert.Len(t, linesOf(path), 2)
	})
	t.Run("the result comes before the retry", func(t *testing.T) {
		run, path := createRun(t, server).Id, filepath.Join(t.TempDir(), "counter")
		session := func() *testAgent { return startWrapped(t, server, run.String(), wrapArgs(t)...) }
		end(t, write(session(), slow(path)), path)
		requireSteps(t, server, run, "completed")
		assert.Equal(t, "appended one", write(session(), slow(path)).nextRecorded(1))
		assert.Len(t, linesOf(path), 1)
		assert.Equal(t, "appended one", write(session(), slow(path)).nextResult(1, false))
		assert.Len(t, linesOf(path), 2)
	})
	t.Run("a result of an earlier agent", func(t *testing.T) {
		run, path := createRun(t, server).Id, filepath.Join(t.TempDir(), "counter")
		earlier := write(startNextAgent(t, server, run.String(), wrapArgs(t)...), appendArgs(path, "one"))
		earlier.nextResult(1, false)
		assert.Zero(t, earlier.exit())
		for session := range 3 {
			a := write(startWrapped(t, server, run.String(), wrapArgs(t)...), appendArgs(path, "one"))
			assert.Equal(t, "appended one", a.nextResult(1, false))
			assert.Zero(t, a.exit())
			assert.Len(t, linesOf(path), session+1)
		}
	})
	t.Run("two sessions at the same time", func(t *testing.T) {
		run, path := createRun(t, server).Id, filepath.Join(t.TempDir(), "counter")
		one := write(startWrapped(t, server, run.String(), wrapArgs(t)...), slow(path))
		two := write(startWrapped(t, server, run.String(), wrapArgs(t)...), slow(path))
		one.nextResult(1, false)
		two.nextResult(1, false)
		assert.Len(t, linesOf(path), 2)
	})
}

// An agent without a fixed run and without a trace, as each agent on Windows, makes a write in a
// session that ends during it, and again in the next session. That call finds the run of the
// write by the write. The answers to its begin can be lost, and it still does not run in a new
// run (#584).
func TestWrapLosesAnswersInTheRunOfAWrite(t *testing.T) {
	t.Parallel()
	for _, lose := range [][]bool{{true}, {false, true}, {true, true}} {
		t.Run(fmt.Sprint(lose), func(t *testing.T) {
			t.Parallel()
			_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
			path := filepath.Join(t.TempDir(), "counter")
			write := fmt.Sprintf(`{"path":%q,"line":"one","sleep_ms":1500}`, path)
			one := startWrapped(t, server, "", wrapArgs(t)...)
			one.call(1, "append_line", write)
			require.Eventually(t, func() bool { return len(linesOf(path)) == 1 }, 30*time.Second, time.Millisecond)
			require.NoError(t, one.stdin.Close())
			require.NoError(t, one.stdout.Close())
			run := onlyRun(t, server).Id
			requireSteps(t, server, run, "completed")

			proxy := newContinuaProxy(t, server)
			proxy.lose = lose
			two := startWrapped(t, proxy.URL, "", wrapArgs(t)...)
			two.call(1, "append_line", write)
			assert.Equal(t, "appended one", two.nextRecorded(1))
			assert.Len(t, linesOf(path), 1)
			assert.Equal(t, run, onlyRun(t, server).Id)
		})
	}
}

// An agent cancels a write whose begin got the recorded result of an earlier agent, and its
// session ends before the shim has that answer: the answer is lost, comes late, or continua
// restarts. The same agent makes the write again in a new session. It gets the recorded
// result, and the write does not run again (#584). The shim does not wait for the answer.
func TestWrapWithdrawsACallWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	signal := func(t *testing.T, a *testAgent, _ *continuaProxy, _ *testProcess, server string, _ []string) string {
		require.NoError(t, a.cmd.Process.Signal(syscall.SIGTERM))
		return server
	}
	for _, tt := range []struct {
		name string
		// end ends the session of a, and loses the answer that the proxy holds. It returns the
		// server that runs next. env is that of the server.
		end func(t *testing.T, a *testAgent, proxy *continuaProxy, process *testProcess, server string, env []string) string
		// late is how much later continua sees the end of the attachment (#738).
		late time.Duration
	}{
		{"the answer is dropped", func(t *testing.T, a *testAgent, proxy *continuaProxy, _ *testProcess, server string, _ []string) string {
			require.NoError(t, a.stdin.Close())
			close(proxy.drop)
			return server
		}, 0},
		{"the answer comes late", func(t *testing.T, a *testAgent, _ *continuaProxy, _ *testProcess, server string, _ []string) string {
			require.NoError(t, a.stdin.Close())
			return server
		}, 0},
		{"continua restarts", func(t *testing.T, a *testAgent, proxy *continuaProxy, process *testProcess, _ string, env []string) string {
			process.kill()
			proxy.setTarget(t, "")
			close(proxy.drop)
			require.NoError(t, a.stdin.Close())
			_, server := startServerProcess(t, env...)
			proxy.setTarget(t, server)
			return server
		}, 0},
		{"a signal ends the session", signal, 0},
		{"a signal, and continua sees the end 1s late", signal, time.Second},
		{"a signal, and continua sees the end 2s late", signal, 2 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := serverEnv(t, noStartGrace)
			process, server := startServerProcess(t, env...)
			run := createRun(t, server).Id.String()
			path := filepath.Join(t.TempDir(), "counter")
			args := append([]string{"--begin-wait", "5s"}, wrapArgs(t)...)
			earlier := startNextAgent(t, server, run, args...)
			earlier.call(1, "append_line", appendArgs(path, "one"))
			assert.Equal(t, "appended one", earlier.nextResult(1, false))
			assert.Zero(t, earlier.exit())

			proxy := newContinuaProxy(t, server)
			proxy.stop, proxy.after, proxy.late = ":resolve", true, tt.late
			a := startWrapped(t, proxy.URL, run, args...)
			a.call(1, "append_line", appendArgs(path, "one"))
			<-proxy.held
			a.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
			ended := time.Now()
			server = tt.end(t, a, proxy, process, server, env)
			a.exit()
			if tt.name != "continua restarts" {
				assert.Less(t, time.Since(ended), 3*time.Second, "the shim does not wait for the begin")
			}

			again := startWrapped(t, server, run, args...)
			again.call(1, "append_line", appendArgs(path, "one"))
			answer := again.next()
			assert.Equal(t, []string{"one"}, linesOf(path), "the write runs once")
			assert.Contains(t, answer, "This call did not run. This is the recorded result of an earlier equal call.")
			assert.Zero(t, again.exit())
		})
	}
}

// An agent cancels a write whose begin got the recorded result of an earlier agent, and the
// answer comes after the cancel, while the session stays open. The shim gives the result back
// at once, so the next equal call of any session of the agent gets it, and the write does not
// run again (#742). The next call of the same session waits until continua has the result
// back, also when continua restarts first.
func TestWrapGivesBackACancelledReplayAtOnce(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		// same makes the next call in the session of the cancelled one, and restart restarts
		// continua before the result goes back.
		same, restart bool
	}{
		{"in another session", false, false},
		{"in the same session", true, false},
		{"in the same session, after a restart of continua", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := serverEnv(t, noStartGrace)
			process, server := startServerProcess(t, env...)
			runID := createRun(t, server).Id
			run, path := runID.String(), filepath.Join(t.TempDir(), "counter")
			earlier := startNextAgent(t, server, run, wrapArgs(t)...)
			earlier.call(1, "append_line", appendArgs(path, "one"))
			assert.Equal(t, "appended one", earlier.nextResult(1, false))
			assert.Zero(t, earlier.exit())

			proxy := newContinuaProxy(t, server)
			proxy.stop, proxy.after = ":resolve", true
			one := startWrapped(t, proxy.URL, run, wrapArgs(t)...)
			one.call(1, "append_line", appendArgs(path, "one"))
			<-proxy.held
			one.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
			one.send(`{"jsonrpc":"2.0","id":9,"method":"ping"}`)
			assert.Contains(t, one.next(), `"id":9`, "the shim has the cancel")
			if tt.restart {
				process.kill()
				proxy.setTarget(t, "")
			}
			close(proxy.release)
			again := one
			if tt.restart {
				// The result cannot go back yet, and the next call waits for it.
				require.Eventually(t, func() bool { return strings.Contains(proxy.bodies(), `"undelivered":true`) },
					30*time.Second, time.Millisecond)
			} else {
				require.Eventually(t, func() bool { return proxy.endsAnswered() == 1 }, 30*time.Second, time.Millisecond)
			}
			if !tt.same {
				again = startWrapped(t, server, run, wrapArgs(t)...)
			}
			again.call(2, "append_line", appendArgs(path, "one"))
			if tt.restart {
				_, server = startServerProcess(t, env...)
				proxy.setTarget(t, server)
			}
			assert.Equal(t, "appended one", again.nextRecorded(2))
			assert.Equal(t, []string{"one"}, linesOf(path), "the write runs once")
			assert.Zero(t, again.exit())
			if again != one {
				assert.Zero(t, one.exit())
			}
			steps := runDetail(t, server, runID).Steps
			require.Len(t, steps, 1, "the write has one step")
			assert.Contains(t, []api.StepStatus{api.StepStatusCompleted, api.StepStatusReplayed}, steps[0].Status)
		})
	}
}

// An agent has two sessions open. The first one gets the recorded result of an earlier agent for
// a write, and the agent cancels it there and makes it in the second one. That one cannot run the
// write while continua does not know whether the agent has the result (#745).
func TestWrapACancelledReplayAndAnotherOpenSession(t *testing.T) {
	t.Parallel()
	const cancelled = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`
	for _, tt := range []struct {
		name string
		// then makes the write in the session two, while the proxy of the session one holds the
		// answer to its begin.
		then func(t *testing.T, proxy *continuaProxy, one, two *testAgent, write func())
	}{
		{"the answer is held", func(_ *testing.T, proxy *continuaProxy, one, _ *testAgent, write func()) {
			write()
			time.Sleep(100 * time.Millisecond)
			one.send(cancelled)
			time.Sleep(100 * time.Millisecond)
			close(proxy.release)
		}},
		{"the give back is held", func(_ *testing.T, proxy *continuaProxy, one, _ *testAgent, write func()) {
			one.send(cancelled)
			one.send(`{"jsonrpc":"2.0","id":9,"method":"ping"}`)
			one.next()
			answer := proxy.release
			held, release := proxy.holdComplete()
			close(answer)
			<-held
			write()
			time.Sleep(200 * time.Millisecond)
			close(release)
		}},
		{"the first session ends", func(t *testing.T, _ *continuaProxy, one, _ *testAgent, write func()) {
			one.send(cancelled)
			require.NoError(t, one.stdin.Close())
			time.Sleep(10 * time.Millisecond)
			write()
		}},
		{"the first session is killed", func(t *testing.T, _ *continuaProxy, one, _ *testAgent, write func()) {
			one.send(cancelled)
			require.NoError(t, one.cmd.Process.Kill())
			write()
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
			run, path := createRun(t, server).Id.String(), filepath.Join(t.TempDir(), "counter")
			earlier := startNextAgent(t, server, run, wrapArgs(t)...)
			earlier.call(1, "append_line", appendArgs(path, "one"))
			assert.Equal(t, "appended one", earlier.nextResult(1, false))
			assert.Zero(t, earlier.exit())

			two := startWrapped(t, server, run, wrapArgs(t)...)
			two.call(1, "append_line", appendArgs(path, "two"))
			assert.Equal(t, "appended two", two.nextResult(1, false))
			proxy := newContinuaProxy(t, server)
			proxy.stop, proxy.after = ":resolve", true
			one := startWrapped(t, proxy.URL, run, wrapArgs(t)...)
			one.call(1, "append_line", appendArgs(path, "one"))
			<-proxy.held
			tt.then(t, proxy, one, two, func() { two.call(2, "append_line", appendArgs(path, "one")) })
			assert.Equal(t, "appended one", two.nextRecorded(2))
			assert.Equal(t, []string{"one", "two"}, linesOf(path), "the write runs once")
			two.call(3, "append_line", appendArgs(path, "one"))
			assert.Equal(t, "appended one", two.nextResult(3, false))
			assert.Equal(t, []string{"one", "two", "one"}, linesOf(path), "a new write runs")
			assert.Zero(t, two.exit())
		})
	}
}

// An agent cancels a write that runs, and makes it again in its other open session. The write
// runs once, and the agent gets its result, or hears that it may have run (#801).
func TestWrapACancelledWriteAndAnotherOpenSession(t *testing.T) {
	t.Parallel()
	const cancelled = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`
	const ping = `{"jsonrpc":"2.0","id":9,"method":"ping"}`
	// sessions starts two sessions of the agent. The first one is behind the proxy, and makes the
	// write, which ends with release.
	sessions := func(t *testing.T) (proxy *continuaProxy, one, two *testAgent, args, path string, release func()) {
		t.Helper()
		_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
		holdFor(t, server, "5s")
		run := createRun(t, server).Id.String()
		path = filepath.Join(t.TempDir(), "counter")
		two = startWrapped(t, server, run, wrapArgs(t)...)
		two.call(1, "append_line", appendArgs(path, "two"))
		assert.Equal(t, "appended two", two.nextResult(1, false))
		proxy = newContinuaProxy(t, server)
		one = startWrapped(t, proxy.URL, run, wrapArgs(t)...)
		args, release = heldArgs(t, path)
		one.call(1, "append_line", args)
		require.Eventually(t, func() bool { return len(linesOf(path)) == 2 }, 30*time.Second, time.Millisecond)
		return proxy, one, two, args, path, release
	}
	// newWrite checks that the write ran once so far, and that a call after its answer runs.
	newWrite := func(t *testing.T, two *testAgent, id int, args, path string) {
		t.Helper()
		assert.Equal(t, []string{"two", "one"}, linesOf(path), "the write runs once")
		two.call(id, "append_line", args)
		assert.Equal(t, "appended one", two.nextResult(id, false))
		assert.Equal(t, []string{"two", "one", "one"}, linesOf(path), "a new write runs")
		assert.Zero(t, two.exit())
	}

	t.Run("the write ends while the other session waits", func(t *testing.T) {
		t.Parallel()
		_, one, two, args, path, release := sessions(t)
		one.send(cancelled)
		two.call(2, "append_line", args)
		time.Sleep(600 * time.Millisecond)
		release()
		assert.Equal(t, "appended one", two.nextRecorded(2))
		newWrite(t, two, 3, args, path)
	})
	t.Run("the write does not end", func(t *testing.T) {
		t.Parallel()
		_, one, two, args, path, release := sessions(t)
		one.send(cancelled)
		two.call(2, "append_line", args)
		assertInDoubt(t, two.nextResult(2, true))
		release()
		one.nextResult(1, false)
		two.call(3, "append_line", args)
		assert.Equal(t, "appended one", two.nextRecorded(3))
		newWrite(t, two, 4, args, path)
	})
	t.Run("the first session is killed", func(t *testing.T) {
		t.Parallel()
		_, one, two, args, path, _ := sessions(t)
		one.send(cancelled)
		require.NoError(t, one.cmd.Process.Kill())
		two.call(2, "append_line", args)
		assertInDoubt(t, two.nextResult(2, true))
		assert.Equal(t, []string{"two", "one"}, linesOf(path), "the write runs once")
	})
	// Continua has the result, and the shim is killed before the agent has it (#903).
	t.Run("the first session is killed before it writes the answer", func(t *testing.T) {
		t.Parallel()
		proxy, one, two, args, path, release := sessions(t)
		held, _ := proxy.holdComplete()
		proxy.mu.Lock()
		proxy.after = true
		proxy.mu.Unlock()
		release()
		<-held
		require.NoError(t, one.cmd.Process.Kill())
		two.call(2, "append_line", args)
		assert.Equal(t, "appended one", two.nextRecorded(2))
		newWrite(t, two, 3, args, path)
	})
	t.Run("the first session is killed after it wrote the answer", func(t *testing.T) {
		t.Parallel()
		proxy, one, two, args, path, release := sessions(t)
		release()
		assert.Equal(t, "appended one", one.nextResult(1, false))
		require.Eventually(t, func() bool { return proxy.endsAnswered() == 2 }, 30*time.Second, time.Millisecond)
		require.NoError(t, one.cmd.Process.Kill())
		newWrite(t, two, 2, args, path)
	})
	// The result of the write is on its way to continua, or continua has it, when the agent
	// cancels the call.
	for _, recorded := range []bool{false, true} {
		t.Run(fmt.Sprintf("the result waits for continua, which has it %t", recorded), func(t *testing.T) {
			t.Parallel()
			proxy, one, two, args, path, release := sessions(t)
			held, goOn := proxy.holdComplete()
			proxy.mu.Lock()
			proxy.after = recorded
			proxy.mu.Unlock()
			release()
			<-held
			one.send(cancelled)
			one.send(ping)
			two.call(2, "append_line", args)
			assert.Contains(t, one.next(), `"id":9`)
			time.Sleep(600 * time.Millisecond)
			close(goOn)
			assert.Equal(t, "appended one", two.nextRecorded(2))
			newWrite(t, two, 3, args, path)
		})
	}
	// The same in one session.
	t.Run("the result waits for continua, one session", func(t *testing.T) {
		t.Parallel()
		proxy, one, _, args, path, release := sessions(t)
		held, goOn := proxy.holdComplete()
		release()
		<-held
		one.send(cancelled)
		one.call(2, "append_line", args)
		close(goOn)
		one.nextResult(1, false)
		assert.Equal(t, "appended one", one.nextRecorded(2))
		newWrite(t, one, 3, args, path)
	})
	// Continua has the result, and the shim wrote it for the agent, when the agent cancels the call:
	// the agent did not read the result yet, and takes no answer to that call any more.
	for _, same := range []bool{false, true} {
		t.Run(fmt.Sprintf("the cancel crosses the result, one session %t", same), func(t *testing.T) {
			t.Parallel()
			proxy, one, two, args, path, release := sessions(t)
			release()
			// The result, and that the shim wrote it.
			require.Eventually(t, func() bool { return proxy.endsAnswered() == 2 }, 30*time.Second, time.Millisecond)
			one.send(cancelled)
			next := two
			if same {
				next = one
			} else {
				// The two sessions are two processes: on a busy machine the call can overtake the cancel.
				require.Eventually(t, func() bool { return proxy.endsAnswered() == 3 }, 30*time.Second, time.Millisecond)
			}
			next.call(2, "append_line", args)
			if same {
				assert.Equal(t, "appended one", one.nextResult(1, false))
			}
			assert.Equal(t, "appended one", next.nextRecorded(2))
			newWrite(t, next, 3, args, path)
		})
	}
	// Continua does not get the result in time, so the agent gets it first, and cancels the call then.
	t.Run("the cancel comes before continua has the result, one session", func(t *testing.T) {
		t.Parallel()
		proxy, one, _, args, path, release := sessions(t)
		_, goOn := proxy.holdComplete()
		release()
		assert.Equal(t, "appended one", one.nextResult(1, false))
		one.send(cancelled)
		one.call(2, "append_line", args)
		time.Sleep(300 * time.Millisecond)
		close(goOn)
		assert.Equal(t, "appended one", one.nextRecorded(2))
		newWrite(t, one, 3, args, path)
	})
	t.Run("the agent wants two writes", func(t *testing.T) {
		t.Parallel()
		_, one, two, args, path, release := sessions(t)
		two.call(2, "append_line", args)
		require.Eventually(t, func() bool { return len(linesOf(path)) == 3 }, 30*time.Second, time.Millisecond)
		release()
		assert.Equal(t, "appended one", one.nextResult(1, false))
		assert.Equal(t, "appended one", two.nextResult(2, false))
		assert.Equal(t, []string{"two", "one", "one"}, linesOf(path), "both writes run")
	})
}

// The recorded outcome of a write can be an error. An agent that cancels the call that gets it,
// and makes the call again in its other open session, gets the error there, and the write does
// not run again (#802).
func TestWrapACancelledReplayOfAFailedWrite(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	run, record := createRun(t, server).Id.String(), filepath.Join(t.TempDir(), "record")
	const args = `{"n":1}`
	made := func() (n int) {
		for _, line := range linesOf(record) {
			if strings.Contains(line, `"tools/call"`) {
				n++
			}
		}
		return n
	}
	earlier := startNextAgent(t, server, run, wrapArgs(t, "--record", record)...)
	earlier.call(1, "none", args)
	assert.Contains(t, earlier.next(), "Unknown tool: none")
	assert.Zero(t, earlier.exit())
	require.Equal(t, 1, made())

	two := startWrapped(t, server, run, wrapArgs(t, "--record", record)...)
	two.call(1, "ask", `{}`) // the session has its run
	two.next()
	two.next()
	proxy := newContinuaProxy(t, server)
	proxy.stop, proxy.after = ":resolve", true
	one := startWrapped(t, proxy.URL, run, wrapArgs(t, "--record", record)...)
	one.call(1, "none", args)
	<-proxy.held
	one.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	one.send(`{"jsonrpc":"2.0","id":9,"method":"ping"}`)
	assert.Contains(t, one.next(), `"id":9`)
	before := made()
	two.call(2, "none", args)
	time.Sleep(400 * time.Millisecond)
	close(proxy.release)
	assert.Contains(t, two.nextResult(2, true), "Unknown tool: none")
	assert.Equal(t, before, made(), "the write does not run again")
	two.call(3, "none", args)
	assert.Contains(t, two.next(), `"error"`, "a new call runs")
	assert.Equal(t, before+1, made())
}

// continuaProxy stands between a shim and the server. A test can stop it at a request, to
// kill either of them at that point, and point it at the next server. Without a server it
// closes each connection.
type continuaProxy struct {
	*httptest.Server

	mu     sync.Mutex
	target *url.URL
	seen   strings.Builder
	// stop holds the next request whose path ends with it. The proxy has passed it to the
	// server before, when after is true. held is closed then. The proxy holds it until the
	// client gives up, or drops it when drop is closed. Closing release passes the answer of
	// the server on, and without after first the request.
	stop    string
	after   bool
	held    chan struct{}
	drop    chan struct{}
	release chan struct{}
	// late is how long an attachment stays open at the server after the client closed it.
	late time.Duration
	// lose has a value for each next begin: true loses its answer after the server got it.
	lose []bool
	// answered has the paths of the requests whose answer the proxy passed on.
	answered []string
}

func newContinuaProxy(t *testing.T, server string) *continuaProxy {
	t.Helper()
	p := &continuaProxy{held: make(chan struct{}), drop: make(chan struct{}), release: make(chan struct{})}
	p.setTarget(t, server)
	p.Server = httptest.NewServer(p)
	t.Cleanup(p.Close)
	t.Cleanup(p.CloseClientConnections)
	return p
}

// holdComplete holds the next record of the end of a call, before the server gets it.
func (p *continuaProxy) holdComplete() (held <-chan struct{}, release chan<- struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stop, p.after, p.held, p.release = ":complete", false, make(chan struct{}), make(chan struct{})
	return p.held, p.release
}

func (p *continuaProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	p.mu.Lock()
	p.seen.Write(body)
	target, after, held, release := p.target, p.after, p.held, p.release
	if p.late > 0 && strings.HasSuffix(r.URL.Path, "/attach") {
		ctx, end := context.WithCancel(context.WithoutCancel(r.Context()))
		defer end()
		late := p.late
		defer context.AfterFunc(r.Context(), func() { time.AfterFunc(late, end) })()
		r = r.WithContext(ctx)
	}
	stopped := p.stop != "" && strings.HasSuffix(r.URL.Path, p.stop)
	if stopped {
		p.stop = ""
	}
	lost := false
	if strings.HasSuffix(r.URL.Path, ":resolve") && len(p.lose) > 0 {
		lost, p.lose = p.lose[0], p.lose[1:]
	}
	p.mu.Unlock()
	if target == nil {
		panic(http.ErrAbortHandler)
	}
	forward := &httputil.ReverseProxy{
		Rewrite:       func(r *httputil.ProxyRequest) { r.SetURL(target) },
		FlushInterval: -1, // for the heartbeats
		ErrorHandler:  func(http.ResponseWriter, *http.Request, error) { panic(http.ErrAbortHandler) },
	}
	if lost {
		forward.ServeHTTP(httptest.NewRecorder(), r)
		panic(http.ErrAbortHandler)
	}
	if !stopped {
		forward.ServeHTTP(w, r)
		p.mu.Lock()
		p.answered = append(p.answered, r.URL.Path)
		p.mu.Unlock()
		return
	}
	answer := httptest.NewRecorder()
	if after {
		forward.ServeHTTP(answer, r)
	}
	close(held)
	select {
	case <-r.Context().Done():
	case <-p.drop:
		panic(http.ErrAbortHandler)
	case <-release:
		if !after {
			forward.ServeHTTP(w, r)
			return
		}
		maps.Copy(w.Header(), answer.Header())
		w.WriteHeader(answer.Code)
		_, _ = io.Copy(w, answer.Body)
	}
}

// endsAnswered returns the number of answers that the proxy passed on to records of the end of a
// call.
func (p *continuaProxy) endsAnswered() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, path := range p.answered {
		if strings.HasSuffix(path, ":complete") {
			n++
		}
	}
	return n
}

func (p *continuaProxy) setTarget(t *testing.T, server string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.target = nil
	if server != "" {
		target, err := url.Parse(server)
		require.NoError(t, err)
		p.target = target
	}
}

// bodies returns the bodies of all requests.
func (p *continuaProxy) bodies() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen.String()
}

// TestWrapCrashBoundaries kills the shim or the server with kill -9 at each point of a
// write, and makes the call again when the shim died. The upstream runs the write at most
// once (#150, #455).
func TestWrapCrashBoundaries(t *testing.T) {
	t.Parallel()
	const completed, inDoubt = api.StepStatusCompleted, api.StepStatusInDoubt
	tests := []struct {
		name string
		// The proxy holds the request whose path ends with stop, before or after the server
		// handled it.
		stop  string
		after bool
		// killServer kills the server there, and the next one takes its place. Otherwise the
		// test kills the shim, and the next agent makes the call again.
		killServer bool
		// wantCrashed are the steps after the death of the shim.
		wantCrashed []api.StepStatus
		wantStep    api.StepStatus
		wantLines   int
	}{
		{name: "the shim dies before begin", stop: ":resolve", wantStep: completed, wantLines: 1},
		{
			name: "the shim dies before the upstream call", stop: ":resolve", after: true,
			wantCrashed: []api.StepStatus{inDoubt}, wantStep: inDoubt, wantLines: 0,
		},
		{
			name: "the shim dies after the upstream call", stop: ":complete",
			wantCrashed: []api.StepStatus{inDoubt}, wantStep: inDoubt, wantLines: 1,
		},
		{
			name: "the shim dies after complete", stop: ":complete", after: true,
			wantCrashed: []api.StepStatus{completed}, wantStep: completed, wantLines: 1,
		},
		{name: "the server dies before begin", stop: ":resolve", killServer: true, wantStep: completed, wantLines: 1},
		{
			name: "the server dies before it answers the begin", stop: ":resolve", after: true, killServer: true,
			wantStep: completed, wantLines: 1,
		},
		{name: "the server dies before complete", stop: ":complete", killServer: true, wantStep: completed, wantLines: 1},
		{
			name: "the server dies before it answers the complete", stop: ":complete", after: true, killServer: true,
			wantStep: completed, wantLines: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := serverEnv(t)
			if !tt.killServer {
				env = append(env, noStartGrace)
			}
			process, server := startServerProcess(t, env...)
			holdFor(t, server, "1s")
			run := createRun(t, server)
			proxy := newContinuaProxy(t, server)
			proxy.stop, proxy.after = tt.stop, tt.after
			path := filepath.Join(t.TempDir(), "counter")
			// The start of the next server takes longer than the usual wait on a busy machine.
			args := append([]string{"--begin-wait", "1m"}, wrapArgs(t)...)
			a := startWrapped(t, proxy.URL, run.Id.String(), args...)
			a.call(1, "append_line", appendArgs(path, "one"))
			select {
			case <-proxy.held:
			case <-time.After(30 * time.Second):
				require.FailNow(t, "the shim does not send "+tt.stop)
			}

			if tt.killServer {
				process.kill()
				proxy.setTarget(t, "")
				proxy.CloseClientConnections()
				_, server = startServerProcess(t, env...)
				proxy.setTarget(t, server)
			} else {
				a.kill()
				requireSteps(t, server, run.Id, tt.wantCrashed...)
				a = startNextAgent(t, proxy.URL, run.Id.String(), args...)
				a.call(1, "append_line", appendArgs(path, "one"))
			}
			text := a.nextResult(1, tt.wantStep == inDoubt)
			if tt.wantStep == inDoubt {
				assertInDoubt(t, text)
			} else {
				assert.Equal(t, "appended one", text)
			}
			requireSteps(t, server, run.Id, tt.wantStep)
			assert.Len(t, linesOf(path), tt.wantLines)

			// The shim goes on with the server that runs now.
			a.call(2, "append_line", appendArgs(path, "two"))
			assert.Equal(t, "appended two", a.nextResult(2, false))
			requireSteps(t, server, run.Id, tt.wantStep, completed)
			assert.Zero(t, a.exit())
		})
	}
}

func TestWrapConfig(t *testing.T) {
	t.Setenv("CONTINUA_ENDPOINT", "")
	t.Setenv("CONTINUA_RUN_ID", "")
	t.Setenv("TOKEN", "t0p")
	t.Setenv("CONTINUA_PROJECT", "p")
	cfg, err := wrapConfig("docs", "https://mcp.example.com/mcp", []string{"Authorization: Bearer ${TOKEN}", "X-A:b:c"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "http://localhost:8080", cfg.Endpoint)
	assert.Equal(t, "p", cfg.Project)
	assert.Equal(t, http.Header{"Authorization": {"Bearer t0p"}, "X-A": {"b:c"}}, cfg.Header)
	assert.Nil(t, cfg.RunID)

	run := uuid.New()
	t.Setenv("CONTINUA_RUN_ID", run.String())
	cfg, err = wrapConfig("files", "", nil, []string{"npx", "server"})
	require.NoError(t, err)
	assert.Equal(t, run, *cfg.RunID)
	assert.Equal(t, []string{"npx", "server"}, cfg.Argv)

	argv := []string{"server"}
	tests := []struct {
		name      string
		server    string
		url       string
		headers   []string
		argv      []string
		setting   [2]string
		wantError string
	}{
		{name: "no name", argv: argv, wantError: "--name is required"},
		{name: "no upstream", server: "s", wantError: "give the command of the MCP server after --, or its --url"},
		{name: "two upstreams", server: "s", url: "http://x", argv: argv, wantError: "not both"},
		{name: "header without url", server: "s", argv: argv, headers: []string{"A: b"}, wantError: "--header goes with --url"},
		{name: "bad url", server: "s", url: "ftp://u:secret@x", wantError: "--url is not an http:// or https:// URL"},
		{name: "bad header", server: "s", url: "http://x", headers: []string{"secret"}, wantError: "--header has the form 'NAME: VALUE'"},
		{name: "bad header name", server: "s", url: "http://x", headers: []string{"X Key: secret"}, wantError: `--header "X Key": HTTP does not allow`},
		{name: "bad header value", server: "s", url: "http://x", headers: []string{"X-Key: a\nsecret"}, wantError: `--header "X-Key": HTTP does not allow`},
		{
			name: "bad token", server: "s", argv: argv, setting: [2]string{"CONTINUA_AUTH_TOKEN", "secret\n"},
			wantError: "CONTINUA_AUTH_TOKEN has a character that an HTTP header does not allow",
		},
		{
			name: "unset variable", server: "s", url: "http://x", headers: []string{"A: ${NO_SUCH_VAR}"},
			wantError: "the environment variable NO_SUCH_VAR is not set",
		},
		{
			name: "bad endpoint", server: "s", argv: argv, setting: [2]string{"CONTINUA_ENDPOINT", "localhost:8080"},
			wantError: "CONTINUA_ENDPOINT is not an http:// or https:// URL",
		},
		{
			name: "bad run", server: "s", argv: argv, setting: [2]string{"CONTINUA_RUN_ID", "r1"},
			wantError: "CONTINUA_RUN_ID is not the id of a run",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.setting[0] != "" {
				t.Setenv(tt.setting[0], tt.setting[1])
			}
			_, err := wrapConfig(tt.server, tt.url, tt.headers, tt.argv)
			require.ErrorContains(t, err, tt.wantError)
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

// The flags of the MCP server's command are not flags of wrap, also without a "--".
func TestWrapCommandLine(t *testing.T) {
	cmd := newRootCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"mcp", "wrap", "--name", "x", "/no/such/server", "-y", "--unknown"})
	err := cmd.ExecuteContext(t.Context())
	require.ErrorContains(t, err, "start the MCP server x: ")
	require.ErrorContains(t, err, "/no/such/server")
}
