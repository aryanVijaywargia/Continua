//go:build !windows

package main

import (
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api"
)

// The signals for `continua run` reach the command. When one of them ends the command, it
// ends `continua run` in the same way, and the run is cancelled (#584).
func TestRunPassesSignalsOn(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	a, _ := startRun(t, server, "signals")
	for _, sent := range printedSignals {
		require.NoError(t, a.cmd.Process.Signal(sent))
		assert.Equal(t, "signal: "+sent.String()+"\n", a.next())
	}
	assert.Equal(t, api.RunStatusOpen, onlyRun(t, server).Status)
	a.send("exit 0")
	assert.Zero(t, a.exit())
	assert.Equal(t, api.RunStatusCompleted, onlyRun(t, server).Status)

	for _, sent := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		a, id := startRun(t, server)
		require.NoError(t, a.cmd.Process.Signal(sent))
		_ = a.cmd.Wait()
		assert.Equal(t, sent, a.cmd.ProcessState.Sys().(syscall.WaitStatus).Signal())
		var run api.RunDetail
		require.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/runs/"+id, "", &run))
		assert.Equal(t, api.RunStatusCancelled, run.Status, sent)
	}
}

// A command under nohup lives on after the terminal closes, so a signal that was ignored at
// the start of `continua run` does not reach it.
func TestRunIgnoresASignal(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	t.Setenv(testProgramEnv, "run")
	self, err := os.Executable()
	require.NoError(t, err)
	a := newAgent(t, startCommand(t, exec.Command(
		"sh", "-c", `trap "" HUP; exec "$0" "$@"`, self, "command", "--", self, "signals",
	)))
	a.until("run: ")
	require.NoError(t, a.cmd.Process.Signal(syscall.SIGHUP))
	require.NoError(t, a.cmd.Process.Signal(syscall.SIGTERM))
	assert.Equal(t, "signal: terminated\n", a.next())
	a.send("exit 0")
	assert.Zero(t, a.exit())
}

// A signal that does not ask the command to end is a failure.
func TestRunOfACommandThatCrashes(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	a := startAgent(t, nil, "run", "command", "--", "sh", "-c", "kill -KILL $$")
	assert.Equal(t, 128+int(syscall.SIGKILL), a.exit())
	run := onlyRun(t, server)
	assert.Equal(t, api.RunStatusFailed, run.Status)
	assert.Equal(t, "A signal ended the command: killed.", *run.Error)
}

// A command can stop itself, as an agent does for Ctrl-Z. `continua run` stops too, because
// the shell waits for it, and SIGCONT wakes both.
func TestRunStopsWithItsCommand(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	a, _ := startScript(t, server, "echo $$; kill -STOP $$; echo awake; kill -STOP $$; exit 4")
	wake := func() {
		t.Helper()
		a.waitStopped()
		require.NoError(t, a.cmd.Process.Signal(syscall.SIGCONT))
	}
	wake()
	assert.Equal(t, "awake\n", a.next())
	wake()
	assert.Equal(t, 4, a.exit())
	assert.Equal(t, api.RunStatusFailed, onlyRun(t, server).Status)
}

// A change of the command that comes while `continua run` is stopped is old when the SIGCONT
// comes: `continua run` passes the SIGCONT on, and does not stop again (#744). The test sends a
// change itself, so that one waits for sure: macOS does not send one when the command goes on.
func TestRunGoesOnAfterAnOldChange(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	a, pid := startScript(t, server, "echo $$; kill -STOP $$; echo again; kill -STOP $$; echo awake; exit 4")
	a.waitStopped()
	require.NoError(t, syscall.Kill(pid, syscall.SIGCONT)) // to the command alone
	assert.Equal(t, "again\n", a.next())
	require.Eventually(t, func() bool {
		state, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		return err == nil && strings.HasPrefix(string(state), "T")
	}, 30*time.Second, 5*time.Millisecond, "the command stops again")
	require.NoError(t, a.cmd.Process.Signal(syscall.SIGCHLD))
	require.NoError(t, a.cmd.Process.Signal(syscall.SIGCONT))
	assert.Equal(t, "awake\n", a.next())
	assert.Equal(t, 4, a.exit())
}

// startScript runs `continua run` with a script for sh that prints its pid first, and returns
// that pid.
func startScript(t *testing.T, server, script string) (a *testAgent, pid int) {
	t.Helper()
	t.Setenv("CONTINUA_ENDPOINT", server)
	a = startAgent(t, nil, "run", "command", "--", "sh", "-c", script)
	command := a.deadline()
	pid, err := strconv.Atoi(strings.TrimSpace(a.next()))
	require.NoError(t, err)
	command.Store(int64(pid))
	t.Cleanup(func() {
		if t.Failed() {
			_ = syscall.Kill(pid, syscall.SIGKILL) // a stopped process does not end with its parent
		}
	})
	return a, pid
}

// waitStopped waits until `continua run` stops.
func (a *testAgent) waitStopped() {
	a.t.Helper()
	var status syscall.WaitStatus
	waited := make(chan error, 1)
	go func() {
		_, err := syscall.Wait4(a.cmd.Process.Pid, &status, syscall.WUNTRACED, nil)
		waited <- err
	}()
	select {
	case err := <-waited:
		require.NoError(a.t, err)
	case <-time.After(30 * time.Second):
		require.FailNow(a.t, "continua run did not stop with its command")
	}
	require.EqualValues(a.t, 0x7f, status&0xff, "it stopped. Stopped() is false for SIGSTOP on macOS")
}

// jobDeadline is the time for a test of job control. Its processes can stay stopped, and then
// the test would wait for the timeout of the package, which shows no reason.
const jobDeadline = 2 * time.Minute

// deadline fails the test after jobDeadline, and kills the agent and its command. The test stores
// the pid of the command once it knows it.
func (a *testAgent) deadline() (command *atomic.Int64) {
	command = new(atomic.Int64)
	done, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		select {
		case <-done:
		case <-time.After(jobDeadline):
			a.t.Errorf("the test is not done after %s: a process of the job stays stopped. The test kills them", jobDeadline)
			if pid := command.Load(); pid != 0 {
				_ = syscall.Kill(int(pid), syscall.SIGKILL)
			}
			_ = a.cmd.Process.Kill()
		}
	}()
	a.t.Cleanup(func() {
		close(done)
		<-over
	})
	return command
}

// A user can end the wait for a continua that does not come back.
func TestRunEndsWithoutContinua(t *testing.T) {
	setSQLiteServeTestEnv(t)
	process, server := startServerProcess(t)
	proxy := newContinuaProxy(t, server)
	a, id := startRun(t, proxy.URL)
	proxy.setTarget(t, "")
	process.kill()
	a.send("exit 6")
	require.Eventually(t, func() bool { return strings.Contains(proxy.bodies(), "exit code 6") }, 30*time.Second, time.Millisecond)
	started := time.Now()
	require.Eventually(t, func() bool {
		select {
		case <-a.lines: // closed at the end
			return true
		default:
			return a.cmd.Process.Signal(syscall.SIGINT) != nil
		}
	}, 30*time.Second, 50*time.Millisecond)
	assert.Equal(t, 6, a.exit())
	assert.Less(t, time.Since(started), 4*time.Second)
	assert.Contains(t, a.stderr.String(), "continua run: run "+id+" stays open in Continua: ")
}

// A Ctrl+C that comes when the command has ended does not replace its exit code, up to the end
// of `continua run`.
func TestRunKeepsTheExitCodeAfterALateCtrlC(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	for range 10 {
		a, _ := startRun(t, server, "signals")
		stop := make(chan struct{})
		go func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = a.cmd.Process.Signal(syscall.SIGINT)
				}
			}
		}()
		a.send("exit 6")
		code := a.exit()
		close(stop)
		require.Equal(t, 6, code)
	}
}

// startInTerminal runs argv on a terminal of its own, with the program for this binary in
// it. The output has what the user types, and then what argv prints.
func startInTerminal(t *testing.T, server, program string, argv ...string) *testAgent {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("the terminal needs python3, which CI has")
		}
		t.Skip("the terminal needs python3")
	}
	t.Setenv("CONTINUA_ENDPOINT", server)
	t.Setenv(testProgramEnv, program)
	const spawn = "import os, pty, sys; sys.exit(os.waitstatus_to_exitcode(pty.spawn(sys.argv[1:])))"
	return newAgent(t, startCommand(t, exec.Command(python, append([]string{"-c", spawn}, argv...)...)))
}

// until returns the output up to a line with this text. Without it in 30 seconds, the test
// fails and shows the output.
func (a *testAgent) until(text string) string {
	a.t.Helper()
	got, found := a.within(text, 30*time.Second)
	require.True(a.t, found, "the output has no %q:\n%s", text, got)
	return got
}

// retype types line until the output has want, and returns the output up to it.
func (a *testAgent) retype(line, want string) string {
	a.t.Helper()
	var got string
	for range 30 {
		a.send(line)
		var found bool
		if got, found = a.within(want, time.Second); found {
			return got
		}
	}
	require.FailNow(a.t, "the terminal does not answer", "%q gets no %q:\n%s", line, want, got)
	return ""
}

// within returns the output up to a line with this text, and whether that line came in d.
func (a *testAgent) within(text string, d time.Duration) (string, bool) {
	var got strings.Builder
	deadline := time.After(d)
	for !strings.Contains(got.String(), text) {
		select {
		case line, ok := <-a.lines:
			if !ok {
				return got.String(), false
			}
			got.WriteString(line)
		case <-deadline:
			return got.String(), false
		}
	}
	return got.String(), true
}

// press presses a key with Ctrl.
func (a *testAgent) press(key byte) {
	a.t.Helper()
	_, err := a.stdin.Write([]byte{key - 'A' + 1})
	require.NoError(a.t, err)
}

// On a terminal the command reads the keyboard, and gets Ctrl-C once: from the terminal.
func TestRunOnATerminal(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	self, err := os.Executable()
	require.NoError(t, err)
	a := startInTerminal(t, server, "run", self, "command", "--", self, "signals")
	a.deadline()
	a.until("run: ")
	a.send("hello")
	a.until("line: hello")
	a.send("parent")
	_, text, _ := strings.Cut(strings.TrimSpace(a.until("parent: ")), "parent: ")
	parent, err := strconv.Atoi(text)
	require.NoError(t, err)
	// Two signals at the same time are one for the command, so its parent gets its Ctrl-C later.
	require.NoError(t, syscall.Kill(parent, syscall.SIGSTOP))
	a.press('C')
	a.until("signal: interrupt")
	require.NoError(t, syscall.Kill(parent, syscall.SIGTERM))
	require.NoError(t, syscall.Kill(parent, syscall.SIGCONT))
	assert.NotContains(t, a.until("signal: terminated"), "signal: interrupt")
	a.send("exit 0")
	assert.Zero(t, a.exit())
	assert.Equal(t, api.RunStatusCompleted, onlyRun(t, server).Status)
}

// A shell with job control sees the command and `continua run` as one job: Ctrl-Z stops it,
// and it goes on in the foreground.
func TestRunIsAJob(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	self, err := os.Executable()
	require.NoError(t, err)
	a := startInTerminal(t, server, "run", "bash", "--norc", "--noprofile", "--noediting", "-i")
	a.deadline()
	// bash 5 drops what the user types before its prompt: at its start, and when it takes the
	// terminal back from a job. The terminal shows the typed line at once, so only bash prints
	// the sum.
	ready := func() { a.retype(`echo "ready $((40+2))"`, "ready 42") }
	ready()
	a.send("'" + self + "' command -- '" + self + "'")
	a.until("run: ")
	for range 2 {
		a.press('Z')
		a.until("Stopped")
		ready()
		a.send("fg")
		a.retype("hello", "line: hello") // bash can drop it too, when it gives the job the terminal
	}
	a.send("exit 0")
	assert.Contains(t, a.retype(`echo "co""de $?"`, "code "), "code 0")
	a.send("exit")
	assert.Equal(t, api.RunStatusCompleted, onlyRun(t, server).Status)
}
