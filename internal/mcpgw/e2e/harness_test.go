// Package e2e runs the engine v2 prototype gate (#579, P1-P8) with real processes and
// kill -9. Set CONTINUA_ENGINE_E2E=1 to run it; P8 also needs CONTINUA_E2E_P8=1, and the
// Claude Code runs CONTINUA_E2E_CLAUDE=1.
package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/continua-ai/continua/internal/journal"
)

var bin struct{ continua, toy, agentPy string }

func TestMain(m *testing.M) {
	if os.Getenv("CONTINUA_ENGINE_E2E") != "1" {
		fmt.Println("skipping the engine v2 prototype gate: set CONTINUA_ENGINE_E2E=1")
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "continua-e2e-bin-")
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	_, here, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(here), "..", "..", "..")
	bin.continua, bin.toy = filepath.Join(dir, "continua"), filepath.Join(dir, "toymcp")
	bin.agentPy = filepath.Join(filepath.Dir(here), "testdata", "agent.py")
	for out, pkg := range map[string]string{bin.continua: "./cmd/continua", bin.toy: "./internal/mcpgw/e2e/toymcp"} {
		build := exec.Command("go", "build", "-o", out, pkg)
		build.Dir = root
		if b, err := build.CombinedOutput(); err != nil {
			fmt.Printf("build %s: %v\n%s", pkg, err, b)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

// env is one continua server on its own SQLite file, and the toy server's files.
type env struct {
	t       *testing.T
	dir     string
	home    string
	port    string
	url     string
	srv     *exec.Cmd
	srvN    int
	client  *journal.Client
	counter string // the write tool's file: one line per upstream append
	calls   string // the toy server's log of every upstream tools/call
}

func newEnv(t *testing.T, serverEnv ...string) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{t: t, dir: dir, home: filepath.Join(dir, "home"), port: freePort(t),
		counter: filepath.Join(dir, "counter.txt"), calls: filepath.Join(dir, "calls.log")}
	e.url = "http://127.0.0.1:" + e.port
	e.client = &journal.Client{BaseURL: e.url, HTTP: &http.Client{Timeout: 70 * time.Second}}
	e.startServer(serverEnv...)
	t.Cleanup(func() {
		if t.Failed() {
			e.dump()
		}
	})
	t.Cleanup(func() {
		if e.srv != nil && e.srv.ProcessState == nil {
			_ = e.srv.Process.Signal(os.Interrupt)
			_ = e.srv.Wait()
		}
	})
	return e
}

func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

func (e *env) startServer(extra ...string) {
	e.t.Helper()
	e.srvN++
	logFile, err := os.Create(filepath.Join(e.dir, fmt.Sprintf("server-%d.log", e.srvN)))
	if err != nil {
		e.t.Fatal(err)
	}
	cmd := exec.Command(bin.continua, "serve")
	cmd.Env = append(os.Environ(), "CONTINUA_HOME="+e.home, "PORT="+e.port, "DATABASE_URL=", "HOST=127.0.0.1", "LOG_LEVEL=warn")
	cmd.Env = append(cmd.Env, extra...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	e.srv = cmd
	e.eventually(20*time.Second, "server healthy", func() bool {
		resp, err := http.Get(e.url + "/api/health")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
}

// killServer sends SIGKILL to the server and reaps it.
func (e *env) killServer() {
	e.t.Helper()
	_ = syscall.Kill(e.srv.Process.Pid, syscall.SIGKILL)
	_ = e.srv.Wait()
}

func (e *env) serverLogs() string {
	var b strings.Builder
	for i := 1; i <= e.srvN; i++ {
		data, _ := os.ReadFile(filepath.Join(e.dir, fmt.Sprintf("server-%d.log", i)))
		b.Write(data)
	}
	return b.String()
}

// dump logs the server logs and every probe file of a failed test.
func (e *env) dump() {
	e.t.Logf("server logs:\n%s", e.serverLogs())
	probes, _ := filepath.Glob(filepath.Join(e.dir, "*.jsonl"))
	for _, p := range probes {
		data, _ := os.ReadFile(p)
		e.t.Logf("%s:\n%s", filepath.Base(p), data)
	}
}

// killPID sends SIGKILL to one process.
func killPID(pid int) {
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func (e *env) eventually(timeout time.Duration, what string, ok func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for !ok() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (e *env) ctx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	e.t.Cleanup(cancel)
	return ctx
}

func (e *env) putPolicy(p journal.Policy) {
	e.t.Helper()
	if err := e.client.PutPolicy(e.ctx(), &p); err != nil {
		e.t.Fatal(err)
	}
}

// policy returns a policy for server toy: read_file reads, append_line with verdict
// and an undo of delete_line.
func policy(appendVerdict string) journal.Policy {
	return journal.Policy{Servers: map[string]journal.ServerPolicy{"toy": {Tools: map[string]journal.ToolRule{
		"read_file": {Effect: journal.EffectRead},
		"append_line": {Verdict: appendVerdict, Undo: &journal.UndoRule{
			Tool: "delete_line", Args: map[string]any{"path": "{{args.path}}", "line": "{{args.line}}"},
		}},
	}}}}
}

func (e *env) run(id string) *journal.Run {
	e.t.Helper()
	run, err := e.client.GetRun(e.ctx(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return run
}

func (e *env) createRun(req journal.CreateRunRequest) string {
	e.t.Helper()
	run, err := e.client.CreateRun(e.ctx(), req)
	if err != nil {
		e.t.Fatal(err)
	}
	return run.ID
}

// pendingGate waits for one pending gate and returns it.
func (e *env) pendingGate(kind string) journal.Gate {
	e.t.Helper()
	var gate journal.Gate
	e.eventually(30*time.Second, "a pending "+kind+" gate", func() bool {
		gates, err := e.client.ListGates(context.Background(), journal.GatePending)
		for _, g := range gates {
			if err == nil && g.Kind == kind {
				gate = g
				return true
			}
		}
		return false
	})
	return gate
}

func (e *env) decide(gateID, verdict string, result json.RawMessage) {
	e.t.Helper()
	_, err := e.client.Decide(e.ctx(), gateID, journal.DecisionRequest{
		DecisionID: "d-" + gateID + "-" + verdict, Verdict: verdict, Result: result,
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

// counterLines returns the lines of the external counter.
func (e *env) counterLines() []string {
	data, err := os.ReadFile(e.counter)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return strings.Fields(string(data))
}

// upstreamCalls counts the toy server's tools/call log by tool.
func (e *env) upstreamCalls() map[string]int {
	data, err := os.ReadFile(e.calls)
	counts := map[string]int{}
	if err != nil {
		return counts
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var rec struct {
			Tool string `json:"tool"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil {
			counts[rec.Tool]++
		}
	}
	return counts
}

// spans returns the names and statuses of a trace's spans, through the platform API.
func (e *env) spans(traceID string) []string {
	e.t.Helper()
	resp, err := http.Get(e.url + "/api/traces/" + traceID + "/spans")
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Spans []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"spans"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, s := range body.Spans {
		out = append(out, s.Name+":"+s.Status)
	}
	return out
}

func (e *env) shimArgs(extra ...string) []string {
	args := []string{"mcp", "wrap", "--name", "toy", "--server", e.url}
	args = append(args, extra...)
	return append(args, "--", bin.toy, "--log", e.calls)
}

// rawAgent drives a shim over raw JSON-RPC lines: a client that is byte-exact.
type rawAgent struct {
	t     *testing.T
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan []byte
	mu    sync.Mutex
	notes [][]byte          // notifications seen
	early map[string][]byte // responses that came before their turn
}

func startRaw(t *testing.T, name string, args []string, extraEnv ...string) *rawAgent {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), extraEnv...)
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	a := &rawAgent{t: t, cmd: cmd, in: in, lines: make(chan []byte, 1024), early: map[string][]byte{}}
	go func() {
		defer close(a.lines)
		br := bufio.NewReaderSize(out, 1<<20)
		for {
			line, err := br.ReadBytes('\n')
			if len(line) > 0 {
				a.lines <- line
			}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(a.kill)
	return a
}

func (a *rawAgent) send(line string) {
	a.t.Helper()
	if _, err := io.WriteString(a.in, line+"\n"); err != nil {
		a.t.Fatal(err)
	}
}

// response waits for the response with id; ok is false when the shim's stdout closed.
func (a *rawAgent) response(id string, timeout time.Duration) (line []byte, ok bool) {
	a.t.Helper()
	if line, ok := a.early[id]; ok {
		delete(a.early, id)
		return line, true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case line, open := <-a.lines:
			if !open {
				return nil, false
			}
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			_ = json.Unmarshal(line, &msg)
			got := strings.TrimSpace(string(msg.ID))
			switch {
			case msg.Method == "" && got == id:
				return line, true
			case msg.Method == "" && got != "":
				a.early[got] = line
			default:
				a.mu.Lock()
				a.notes = append(a.notes, line)
				a.mu.Unlock()
			}
		case <-timer.C:
			a.t.Fatalf("no response %s after %s", id, timeout)
		}
	}
}

func (a *rawAgent) initialize(version string) {
	a.t.Helper()
	a.send(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"` + version +
		`","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`)
	if _, ok := a.response("0", 20*time.Second); !ok {
		a.t.Fatal("shim closed before initialize answered")
	}
	a.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

func (a *rawAgent) call(id int, tool string, args map[string]any, meta map[string]any) {
	a.t.Helper()
	params := map[string]any{"name": tool, "arguments": args}
	if meta != nil {
		params["_meta"] = meta
	}
	line, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params})
	if err != nil {
		a.t.Fatal(err)
	}
	a.send(string(line))
}

// kill sends SIGKILL to the agent's process group: the shim and the toy server.
func (a *rawAgent) kill() {
	if a.cmd.ProcessState == nil {
		_ = syscall.Kill(-a.cmd.Process.Pid, syscall.SIGKILL)
		_ = a.cmd.Wait()
	}
}

// exited waits for the shim process to exit on its own and returns its wait status.
func (a *rawAgent) exited(timeout time.Duration) syscall.WaitStatus {
	a.t.Helper()
	done := make(chan struct{})
	go func() {
		_ = a.cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		a.t.Fatalf("shim did not exit after %s", timeout)
	}
	// The toy server, its child, gets EOF; reap the group.
	_ = syscall.Kill(-a.cmd.Process.Pid, syscall.SIGKILL)
	return a.cmd.ProcessState.Sys().(syscall.WaitStatus)
}

type toolResult struct {
	IsError           bool            `json:"isError"`
	StructuredContent map[string]any  `json:"structuredContent"`
	Content           json.RawMessage `json:"content"`
}

func parseResult(t *testing.T, line []byte) toolResult {
	t.Helper()
	var resp struct {
		Result toolResult `json:"result"`
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("parse %s: %v", line, err)
	}
	return resp.Result
}

// pyAgent runs agent.py with the Python MCP SDK through uv.
type pyAgent struct {
	t      *testing.T
	cmd    *exec.Cmd
	events chan map[string]any
}

func (e *env) startPy(calls []map[string]any, shimArgs []string, wrap []string, extraEnv ...string) *pyAgent {
	e.t.Helper()
	callsJSON, err := json.Marshal(calls)
	if err != nil {
		e.t.Fatal(err)
	}
	serverCmd, err := json.Marshal(append([]string{bin.continua}, shimArgs...))
	if err != nil {
		e.t.Fatal(err)
	}
	args := append(append([]string{}, wrap...), "uv", "run", "--no-project", "--with", "mcp==1.26.0", "python", bin.agentPy, string(callsJSON))
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "AGENT_SERVER_CMD="+string(serverCmd))
	cmd.Env = append(cmd.Env, extraEnv...)
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	a := &pyAgent{t: e.t, cmd: cmd, events: make(chan map[string]any, 64)}
	go func() {
		defer close(a.events)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			var ev map[string]any
			if json.Unmarshal(sc.Bytes(), &ev) == nil {
				a.events <- ev
			}
		}
	}()
	e.t.Cleanup(a.kill)
	return a
}

// next waits for the next event of a kind.
func (a *pyAgent) next(kind string, timeout time.Duration) map[string]any {
	a.t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-a.events:
			if !ok {
				a.t.Fatalf("python agent exited before a %q event", kind)
			}
			if ev["event"] == kind || (kind == "result" && ev["event"] == "exception") {
				return ev
			}
		case <-timer.C:
			a.t.Fatalf("no %q event after %s", kind, timeout)
		}
	}
}

func (a *pyAgent) kill() {
	if a.cmd.ProcessState == nil {
		_ = syscall.Kill(-a.cmd.Process.Pid, syscall.SIGKILL)
		_ = a.cmd.Wait()
	}
}

func (a *pyAgent) wait() {
	_ = a.cmd.Wait()
}

// result records one row of the results table; RESULTS.md is written from these lines.
func result(t *testing.T, format string, args ...any) {
	t.Helper()
	line := fmt.Sprintf("RESULT %s: %s", t.Name(), fmt.Sprintf(format, args...))
	t.Log(line)
	if path := os.Getenv("CONTINUA_E2E_RESULTS"); path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(line + "\n")
			_ = f.Close()
		}
	}
}
