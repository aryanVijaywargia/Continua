package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api"
	"github.com/aryanvijaywargia/continua/internal/engine/upstreams"
)

// undoScene is a server whose policy undoes append_line with undo_line, and a run that wrote the
// lines one, two and three to the file path.
type undoScene struct {
	server, path string
	run          uuid.UUID
	// release ends the wait of each undo_line after it wrote its line.
	release func()
	toyArgs []string
}

// newUndoScene writes the lines with an agent that ended. rule is the undo of append_line in the
// policy, or "" for one that can run again.
func newUndoScene(t *testing.T, rule string, toyArgs ...string) *undoScene {
	t.Helper()
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	until := filepath.Join(t.TempDir(), "until")
	s := &undoScene{
		server: server, path: filepath.Join(t.TempDir(), "file"), toyArgs: toyArgs,
		release: func() { appendText(until, "") },
	}
	if rule == "" {
		rule = fmt.Sprintf(`{"tool":"undo_line","args":{"path":"{{args.path}}","line":"undo {{args.line}}","until":%q},"idempotent":true}`, until)
	}
	s.policy(t, rule)
	s.run = createRun(t, server).Id // it keeps the policy that is active now
	a := startWrapped(t, server, s.run.String(), wrapArgs(t, toyArgs...)...)
	for i, line := range []string{"one", "two", "three"} {
		a.call(i, "append_line", appendArgs(s.path, line))
		a.nextResult(i, false)
	}
	a.exit()
	return s
}

func (s *undoScene) policy(t *testing.T, rule string) {
	t.Helper()
	var stored json.RawMessage
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, s.server+"/v1/policy",
		`{"base_version":0,"doc":{"servers":{"toy":{"tools":[{"match":"append_line","undo":`+rule+`}]}}}}`, &stored), string(stored))
}

func (s *undoScene) undo(t *testing.T, body string) {
	t.Helper()
	var plan api.UndoPlan
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, s.server+"/v1/runs/"+s.run.String()+"/undo", body, &plan))
}

func (s *undoScene) states(t *testing.T) (states []string) {
	t.Helper()
	var plan api.UndoPlan
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, s.server+"/v1/runs/"+s.run.String()+"/undo", "", &plan))
	for i := range plan.Items {
		states = append(states, fmt.Sprintf("%d:%s", plan.Items[i].Seq, plan.Items[i].State))
	}
	return states
}

func (s *undoScene) requireStates(t *testing.T, want ...string) {
	t.Helper()
	require.Eventually(t, func() bool { return assert.ObjectsAreEqual(want, s.states(t)) }, 30*time.Second, 5*time.Millisecond,
		"want %v, got %v", want, s.states(t))
}

func (s *undoScene) requireLines(t *testing.T, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return len(linesOf(s.path)) >= n }, 30*time.Second, 5*time.Millisecond)
}

// shim starts an agent with the MCP server of the run, which makes no call.
func (s *undoScene) shim(t *testing.T) *testAgent {
	t.Helper()
	a := startWrapped(t, s.server, "", wrapArgs(t, s.toyArgs...)...)
	a.send(sessions["2025-11-25"][0].line)
	a.next()
	a.send(sessions["2025-11-25"][1].line)
	return a
}

// command starts `continua engine undo` for the run.
func (s *undoScene) command(t *testing.T, args ...string) *testProcess {
	t.Helper()
	p := startProcess(t, []string{"CONTINUA_ENDPOINT=" + s.server}, "undo", append([]string{"--run", s.run.String()}, args...)...)
	return p
}

// ended waits for the end of a command, and returns what it printed and its exit code.
func ended(t *testing.T, p *testProcess) (out string, code int) {
	t.Helper()
	printed, err := io.ReadAll(p.stdout)
	require.NoError(t, err)
	_ = p.cmd.Wait()
	return string(printed) + p.stderr.String(), p.cmd.ProcessState.ExitCode()
}

// P6 of the design: undo from step 1, with a crash after the first compensation. The rest runs in
// the reverse order, the same key keeps the retry from a second effect, and a second click does
// nothing (#603).
func TestUndoFromAStep(t *testing.T) {
	t.Parallel()
	executors := map[string]func(t *testing.T, s *undoScene) *testProcess{
		"in a shim":      func(t *testing.T, s *undoScene) *testProcess { return s.shim(t).testProcess },
		"with a command": func(t *testing.T, s *undoScene) *testProcess { return s.command(t, "--yes") },
	}
	for name, start := range executors {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newUndoScene(t, "")
			var first *testProcess
			if name == "in a shim" {
				first = start(t, s) // it waits for the click
			}
			s.undo(t, `{"from_seq":1}`)
			if first == nil {
				first = start(t, s)
			}
			s.requireLines(t, 4)
			first.kill()
			s.requireStates(t, "3:queued", "2:queued", "1:queued")

			s.release()
			start(t, s)
			s.requireStates(t, "3:done", "2:done", "1:done")
			want := []string{"one", "two", "three", "undo three", "undo two", "undo one"}
			assert.Equal(t, want, linesOf(s.path))
			keys := []string{"undo:" + s.run.String() + ":3", "undo:" + s.run.String() + ":2", "undo:" + s.run.String() + ":1"}
			assert.Equal(t, keys, linesOf(s.path+".keys"))
			steps := runDetail(t, s.server, s.run).Steps
			require.Len(t, steps, 6)
			assert.Contains(t, fmt.Sprint(steps[3].Output.Value), "done before", "the second attempt had no effect")

			before := s.states(t)
			s.undo(t, `{"from_seq":1}`)
			time.Sleep(300 * time.Millisecond)
			assert.Equal(t, before, s.states(t))
			assert.Equal(t, want, linesOf(s.path))
		})
	}
}

// A compensation that is not safe to repeat does not run again after a crash: a gate asks.
func TestAnUndoThatMayHaveRunWaits(t *testing.T) {
	t.Parallel()
	hold := filepath.Join(t.TempDir(), "hold")
	s := newUndoScene(t, fmt.Sprintf(`{"tool":"append_line","args":{"path":"{{args.path}}","line":"undo {{args.line}}","until":%q}}`, hold))
	first := s.shim(t)
	s.undo(t, `{"seqs":[3]}`)
	s.requireLines(t, 4)
	first.kill()
	s.requireStates(t, "3:in_doubt")
	second := s.shim(t)
	out, code := ended(t, s.command(t, "--yes"))
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "nobody knows whether the call ran")
	assert.Contains(t, out, "/engine/runs?project_id=")
	assert.Len(t, linesOf(s.path), 4)

	var gates api.GateList
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, s.server+"/v1/gates?status=pending", "", &gates))
	require.Len(t, gates.Gates, 1)
	var gate api.Gate
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPost, s.server+"/v1/gates/"+gates.Gates[0].Id+"/decision",
		`{"decision_id":"d1","verdict":"approve"}`, &gate))
	appendText(hold, "")
	s.requireStates(t, "3:done")
	assert.Equal(t, []string{"one", "two", "three", "undo three", "undo three"}, linesOf(s.path), "the user said so")
	assert.Zero(t, second.exit())
}

// The command asks before it starts a recorded command, and takes no other MCP server.
func TestTheCommandOfAnUndo(t *testing.T) {
	t.Parallel()
	s := newUndoScene(t, "", "--api-key", "argument-secret")
	s.release()
	out, code := ended(t, s.command(t))
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "nobody asked to undo a step of this run")
	s.undo(t, `{"seqs":[3]}`)

	out, code = ended(t, s.command(t, "--project", "default", "--yes"))
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "continua engine undo --run "+s.run.String()+" --project default --name toy -- ")
	assert.Contains(t, out, "--api-key '[HIDDEN]'")
	self, err := os.Executable()
	require.NoError(t, err)
	out, code = ended(t, s.command(t, "--name", "toy", "--", self, "--api-key", "wrong"))
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "its command, URL or directory differs")
	assert.Equal(t, []string{"3:queued"}, s.states(t))
	out, code = ended(t, s.command(t, "--name", "other", "--", self))
	assert.Equal(t, 1, code)
	assert.Contains(t, out, `no step of this undo needs the MCP server "other"`)

	out, code = ended(t, s.command(t, "--name", "toy", "--", self, "--api-key", "argument-secret"))
	assert.Zero(t, code, out)
	assert.Contains(t, out, "step 3 toy/append_line: queued\n")
	assert.Contains(t, out, "step 3 toy/append_line: done\nThe undo has ended.\n")
	assert.Equal(t, []string{"3:done"}, s.states(t))
	assert.Contains(t, linesOf(s.path), "undo three")
	out, code = ended(t, s.command(t))
	assert.Zero(t, code)
	assert.Contains(t, out, "The undo has ended.")
}

// When the MCP server of the command dies in a call that is safe to repeat, the command ends. The
// next one goes on.
func TestTheCommandOfAnUndoWithoutItsServer(t *testing.T) {
	t.Parallel()
	s := newUndoScene(t, `{"tool":"undo_line","args":{"path":"{{args.path}}","line":"undo {{args.line}}","die":true},"idempotent":true}`)
	s.undo(t, `{"seqs":[3]}`)
	out, code := ended(t, s.command(t, "--yes"))
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "the MCP server toy ended. Run the same command again to go on")
	assert.Equal(t, []string{"3:queued"}, s.states(t))
	out, code = ended(t, s.command(t, "--yes"))
	assert.Zero(t, code, out)
	assert.Equal(t, []string{"one", "two", "three", "undo three"}, linesOf(s.path))
}

func TestTheCommandOfAnUndoAsks(t *testing.T) {
	t.Parallel()
	s := newUndoScene(t, "")
	s.release()
	s.undo(t, `{"from_seq":1}`)
	for answer, want := range map[string]string{"n\n": "2:queued", "": "2:queued"} {
		p := s.command(t)
		_, err := io.WriteString(p.stdin, answer)
		require.NoError(t, err)
		require.NoError(t, p.stdin.Close())
		out, code := ended(t, p)
		assert.Equal(t, 1, code)
		assert.Contains(t, out, "The run used this MCP server toy, in ")
		assert.Contains(t, out, "the MCP server was not started")
		assert.Contains(t, s.states(t), want)
	}
	p := s.command(t)
	printed := bufio.NewReader(p.stdout)
	_, err := printed.ReadString('?')
	require.NoError(t, err)
	require.NoError(t, p.cmd.Process.Signal(os.Interrupt))
	out, code := ended(t, p)
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "interrupted. Run the same command again to go on")

	p = s.command(t)
	_, err = io.WriteString(p.stdin, "y\n")
	require.NoError(t, err)
	out, code = ended(t, p)
	assert.Zero(t, code, out)
	assert.Equal(t, []string{"3:done", "2:done", "1:done"}, s.states(t))
}

// An MCP server at a URL comes from the servers of `continua mcp add`, or from the user. This one
// knows only the version of MCP without sessions.
func TestTheCommandOfAnUndoWithARemoteServer(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "home")
	_, server := startServerProcess(t, sqliteServeEnv(home)...)
	var undone []string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		w.Header().Set("Content-Type", "application/json")
		result := `{"resultType":"complete","content":[]}`
		switch {
		case r.Header.Get("Authorization") != "Bearer header-secret":
			w.WriteHeader(http.StatusUnauthorized)
			return
		case m.Method == "tools/list":
			result = `{"tools":[{"name":"remove","inputSchema":{"type":"object","properties":{"id":{"type":"string","x-mcp-header":"Id"}}}}]}`
		case m.Method != "tools/call":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32022,"message":"Unsupported protocol version"}}`, m.ID)
			return
		case m.Params.Name == "remove":
			undone = append(undone, r.Header.Get("Mcp-Param-Id")+" "+r.Header.Get("MCP-Protocol-Version"))
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, m.ID, result)
	}))
	t.Cleanup(remote.Close)
	var stored json.RawMessage
	require.Equal(t, http.StatusOK, engineRequest(t, http.MethodPut, server+"/v1/policy",
		`{"base_version":0,"doc":{"servers":{"remote":{"tools":[{"match":"add","undo":{"tool":"remove","args":{"id":"{{args.id}}"}}}]}}}}`, &stored))
	s := &undoScene{server: server, run: createRun(t, server).Id}
	a := startWrappedWith(t, append(wrapEnv(server, s.run.String()), "TOY_TOKEN=header-secret"),
		"--name", "remote", "--url", remote.URL+"/path", "--header", "Authorization: Bearer ${TOY_TOKEN}")
	a.call(1, "add", `{"id":"x1"}`)
	a.next()
	assert.Zero(t, a.exit())
	s.undo(t, `{"from_seq":1}`)

	command := func(args ...string) (string, int) {
		return ended(t, startProcess(t, append(sqliteServeEnv(home), "CONTINUA_ENDPOINT="+server, "TOY_TOKEN=header-secret"),
			"undo", append([]string{"--run", s.run.String()}, args...)...))
	}
	out, code := command()
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "--name remote --url URL")
	require.NoError(t, upstreams.New(filepath.Join(home, "mcp-servers.json")).Add(&upstreams.Server{
		Name: "remote", URL: remote.URL + "/path", Headers: []string{"Authorization: Bearer ${TOY_TOKEN}"},
	}))
	out, code = command()
	assert.Zero(t, code, out)
	assert.Equal(t, []string{"1:done"}, s.states(t))
	assert.Equal(t, []string{"x1 2026-07-28"}, undone)
	assert.NotContains(t, strings.ToLower(out), "secret")
}

// The command stops at an item that the user has to do, and goes on after it.
func TestTheCommandOfAnUndoStopsForTheUser(t *testing.T) {
	t.Parallel()
	s := newUndoScene(t, `{"manual":"Take the line out."}`)
	s.undo(t, `{"seqs":[1]}`)
	out, code := ended(t, s.command(t))
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "the undo stopped at step 1, toy/append_line: you have to undo it yourself, and say so: Take the line out.\nGo on in the console: "+s.server)
	out, code = ended(t, startProcess(t, []string{"CONTINUA_ENDPOINT=" + s.server}, "undo", "--run", uuid.NewString()))
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "give --project")
}
