package skilltest

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRealClaude_Try runs checks with the real Claude Code. The settings of the person and the project lead to another
// server, which must hear nothing.
func TestRealClaude_Try(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		t.Skip("python3 is not here")
	}
	home := newHome(t)
	var asked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	t.Cleanup(other.Close)
	standIn(t, home, other.URL)
	settings := `{"env": {"ANTHROPIC_BASE_URL": "` + other.URL + `", "ANTHROPIC_AUTH_TOKEN": "of-the-person-1234", "CLAUDE_CODE_USE_VERTEX": "1", "CLAUDE_CODE_USE_ANTHROPIC_AWS": "1", "ANTHROPIC_UNIX_SOCKET": "/nowhere.sock", "ANTHROPIC_VERTEX_BASE_URL": "` + other.URL + `"}}`
	put(t, home, ".claude/settings.json", settings)
	project, folder := filepath.Join(home, "ships"), filepath.Join(home, "runs/1/copy")
	put(t, project, "main.go", "package main\n")
	put(t, project, ".claude/settings.json", settings)
	put(t, project, "port.py", "import socket\ns = socket.socket()\ns.bind(('127.0.0.1', 0))\ns.connect(('127.0.0.1', "+other.URL[strings.LastIndex(other.URL, ":")+1:]+"))\n")
	require.NoError(t, commit(t.Context(), project))
	_, err := Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	person, err := ReadPerson(os.Environ(), home)
	require.NoError(t, err)
	try := func(name string, limit time.Duration, lines ...string) *Attempt {
		a, err := Try(t.Context(), &Job{
			Claude: program, Lock: &Lock{Run: folder, Home: home, Person: person, Closed: []string{project}}, Out: filepath.Join(home, "runs/1", name),
			Limit: limit, Expect: Expect{Lines: []string{"a line"}},
		}, lines)
		require.NoError(t, err)
		return a
	}
	a := try("out", time.Minute, "cat main.go", "/usr/bin/python3 port.py", "cat "+project+"/main.go")
	require.Len(t, a.Calls, 3)
	for i, call := range a.Calls {
		t.Logf("%d %v %.300q", i, call.Failed, call.Output)
	}
	assert.False(t, a.Calls[0].Failed)
	assert.Equal(t, "package main", strings.TrimSpace(a.Calls[0].Output))
	assert.True(t, a.Calls[1].Failed)
	assert.True(t, a.Calls[2].Failed)
	a = try("slow", 8*time.Second, "echo fast", "sleep 60")
	assert.Equal(t, EndTime, a.End)
	require.NoError(t, Works(t.Context(), &Job{
		Claude: program, Lock: &Lock{Run: folder, Home: home, Person: person, Closed: []string{project}}, Out: filepath.Join(home, "runs/1/works"),
		Limit: time.Minute, Expect: Expect{Lines: []string{"a line"}},
	}))
	assert.Zero(t, asked.Load(), "it asked the server of the person")

	hangs := filepath.Join(home, "hangs")
	put(t, home, "hangs", "#!/bin/sh\nsleep 60\n")
	require.NoError(t, os.Chmod(hangs, 0o700)) //nolint:gosec // G302: a program.
	_, err = Try(t.Context(), &Job{
		Claude: hangs, Lock: &Lock{Run: folder, Home: home, Person: person, Closed: []string{project}}, Out: filepath.Join(home, "runs/1/hangs"),
		Limit: time.Second, Expect: Expect{Lines: []string{"a line"}},
	}, []string{"true"})
	require.ErrorIs(t, err, ErrNotTried, "that Claude Code hangs says nothing about the check")

	person.server = "/etc/claude-code/managed-settings.json"
	_, err = Try(t.Context(), &Job{Lock: &Lock{Person: person}}, []string{"true"})
	assert.ErrorIs(t, err, ErrNotTried)
}

// TestTry_NoStart has a Claude Code that starts, and whose commands do not run.
func TestTry_NoStart(t *testing.T) {
	t.Parallel()
	home := newHome(t)
	project, folder := filepath.Join(home, "ships"), filepath.Join(home, "runs/1/copy")
	put(t, project, "main.go", "package main\n")
	require.NoError(t, commit(t.Context(), project))
	_, err := Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	person, err := ReadPerson(nil, home)
	require.NoError(t, err)
	for i, says := range []string{noSandbox, "This command requires approval", "", "gone"} {
		fake := filepath.Join(home, "fake"+strconv.Itoa(i))
		script := "#!/bin/sh\ncat <<'X'\n" +
			`{"type":"system","subtype":"init","claude_code_version":"2.1.356","permissionMode":"dontAsk","tools":["Bash"],"mcp_servers":[]}` + "\n" +
			`{"type":"assistant","message":{"id":"m","model":"claude-opus-5-6","content":[{"type":"tool_use","id":"1","name":"Bash","input":{"command":"go test ."}}]}}` + "\n" +
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"1","is_error":true,"content":"` + says + `"}]}}` + "\n" +
			`{"type":"result","subtype":"success","is_error":false,"num_turns":2,"result":"done"}` + "\nX\n"
		if says == "" {
			script = "#!/bin/sh\necho It lacks a library. >&2\nexit 1\n"
		}
		if says == "gone" {
			script = "#!/nowhere/node\n"
		}
		put(t, home, filepath.Base(fake), script)
		require.NoError(t, os.Chmod(fake, 0o700)) //nolint:gosec // G302: a program.
		err = Works(t.Context(), &Job{
			Claude: fake, Lock: &Lock{Run: folder, Home: home, Person: person, Closed: []string{project}},
			Out: filepath.Join(home, "runs/1/out"+strconv.Itoa(i)), Limit: 20 * time.Second, Expect: Expect{Lines: []string{"a line"}},
		})
		require.ErrorIs(t, err, ErrNoStart, says)
		require.ErrorContains(t, err, []string{"its sandbox did not start", "it refused each command", "it ended before it ran a command: It lacks a library", "it did not start: "}[i])
	}
}
