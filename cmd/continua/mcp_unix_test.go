//go:build !windows

package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Agents do not wait for a call in flight: they send signals, and in the end SIGKILL. The
// MCP server must be gone before that, also one that outlives its input, and one that a
// launcher started (#150).
func TestWrapLeavesNoServerBehind(t *testing.T) {
	signal := func(t *testing.T, a *testAgent, s syscall.Signal) {
		t.Helper()
		require.NoError(t, a.cmd.Process.Signal(s))
	}
	tests := []struct {
		name string
		end  func(t *testing.T, a *testAgent)
	}{
		{"SIGINT, SIGTERM", func(t *testing.T, a *testAgent) {
			signal(t, a, syscall.SIGINT)
			time.Sleep(100 * time.Millisecond)
			signal(t, a, syscall.SIGTERM)
		}},
		{"end of input, SIGTERM", func(t *testing.T, a *testAgent) {
			require.NoError(t, a.stdin.Close())
			time.Sleep(2 * time.Second)
			signal(t, a, syscall.SIGTERM)
		}},
		{"SIGHUP", func(t *testing.T, a *testAgent) { signal(t, a, syscall.SIGHUP) }},
	}
	launchers := map[string][]string{
		"direct":     nil,
		"a launcher": {"sh", "-c", `"$0" "$@"; exit $?`},
	}
	// Nothing runs beside these cases: the shim has 2 seconds.
	_, server := startServerProcess(t, serverEnv(t, noStartGrace)...)
	for _, tt := range tests {
		for name, launcher := range launchers {
			t.Run(tt.name+", "+name, func(t *testing.T) {
				run := createRun(t, server)
				a, pid := startStaying(t, server, run.Id.String(), launcher)
				tt.end(t, a)
				signalled := time.Now()
				for range a.lines { // until the shim closes its output
				}
				_ = a.cmd.Wait()
				assert.Less(t, time.Since(signalled), 2*time.Second, "then the agent sends SIGKILL")
				assert.Eventually(t, func() bool { return !lives(pid) }, time.Second, time.Millisecond, "the MCP server is left")
				requireSteps(t, server, run.Id, "in_doubt")
			})
		}
	}
}

// When the shim itself is killed, Linux ends the MCP server. On another system only its
// input closes.
func TestWrapKilledLeavesNoServerBehind(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux ends a child with its parent")
	}
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t)...)
	a, pid := startStaying(t, server, "", nil)
	require.NoError(t, a.cmd.Process.Kill())
	assert.Eventually(t, func() bool { return !lives(pid) }, 10*time.Second, 5*time.Millisecond)
}

// When the shim is killed, the agent sees the end of its output and of its standard error at once,
// also while the MCP server goes on (#750). An agent that waits for both hangs else. On Linux the
// server of this test ignores the signal that it gets then, as one on another system gets none.
func TestWrapKilledClosesItsPipes(t *testing.T) {
	t.Parallel()
	_, server := startServerProcess(t, serverEnv(t)...)
	self, err := os.Executable()
	require.NoError(t, err)
	stdout, outWrite, err := os.Pipe()
	require.NoError(t, err)
	stderr, errWrite, err := os.Pipe()
	require.NoError(t, err)
	cmd := exec.Command(self, "--name", "toy", "--", "sh", "-c", `trap "" TERM; echo "server $$" >&2; exec sleep 60`)
	cmd.Env = append(append(os.Environ(), testProgramEnv+"=wrap"), wrapEnv(server, "")...)
	cmd.Stdout, cmd.Stderr = outWrite, errWrite
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	defer func() { _ = stdin.Close() }()
	require.NoError(t, cmd.Start())
	_, _ = outWrite.Close(), errWrite.Close()

	log := bufio.NewReader(stderr)
	line, err := log.ReadString('\n')
	require.NoError(t, err)
	var pid int
	_, err = fmt.Sscanf(line, "server %d", &pid)
	require.NoError(t, err, "the standard error of the server goes to the agent")
	defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()

	killed := time.Now()
	require.NoError(t, cmd.Process.Kill())
	for _, pipe := range []struct {
		io.Reader
		file *os.File
	}{{stdout, stdout}, {log, stderr}} {
		require.NoError(t, pipe.file.SetReadDeadline(killed.Add(time.Second)))
		_, err := io.Copy(io.Discard, pipe)
		require.NoError(t, err)
	}
	assert.True(t, lives(pid), "the server goes on")
	_ = cmd.Wait()
}

// startStaying starts a toy that outlives its input behind the shim, with a write in
// flight, and returns its process id.
func startStaying(t *testing.T, server, run string, launcher []string) (a *testAgent, pid int) {
	t.Helper()
	files := t.TempDir()
	pidFile, path := filepath.Join(files, "pid"), filepath.Join(files, "counter")
	args := wrapArgs(t, "--stay", pidFile)
	args = append(append(args[:3:3], launcher...), args[3:]...)
	a = startWrapped(t, server, run, args...)
	a.call(1, "append_line", fmt.Sprintf(`{"path":%q,"line":"one","sleep_ms":60000}`, path))
	require.Eventually(t, func() bool { return len(linesOf(path)) == 1 }, 30*time.Second, time.Millisecond)
	pid, err := strconv.Atoi(linesOf(pidFile)[0])
	require.NoError(t, err)
	t.Cleanup(func() {
		if t.Failed() && lives(pid) {
			if toy, err := os.FindProcess(pid); err == nil {
				_ = toy.Kill()
			}
		}
	})
	return a, pid
}

func lives(pid int) bool { return syscall.Kill(pid, 0) == nil }
