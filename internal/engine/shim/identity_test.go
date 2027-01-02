//go:build darwin || linux

package shim

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/proc"
)

func TestAncestors(t *testing.T) {
	t.Parallel()
	chain := ancestors(os.Getpid())
	require.NotEmpty(t, chain)
	assert.EqualValues(t, os.Getppid(), chain[0].Pid)
	self, err := proc.Read(os.Getpid())
	require.NoError(t, err)
	assert.Equal(t, os.Getppid(), self.Parent)
	assert.False(t, self.Stopped)
	started := self.Start
	for _, p := range chain {
		assert.LessOrEqual(t, p.StartTime, started)
		started = p.StartTime
	}
	assert.Equal(t, chain, ancestors(os.Getpid()), "the start of a process does not change")
	assert.Empty(t, ancestors(1<<30), "no such process")
	assert.Empty(t, ancestors(1), "the first process has no parent")
}

func TestReadAStoppedProcess(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), "cat")
	_, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	for _, sent := range []struct {
		signal  syscall.Signal
		stopped bool
	}{{syscall.SIGSTOP, true}, {syscall.SIGCONT, false}} {
		require.NoError(t, cmd.Process.Signal(sent.signal))
		require.Eventually(t, func() bool {
			p, err := proc.Read(cmd.Process.Pid)
			return err == nil && p.Stopped == sent.stopped && p.Parent == os.Getpid()
		}, testTimeout, time.Millisecond, "%v", sent.signal)
	}
}

// Continua gets only the pids and start times of the processes that started the shim.
func TestExecutorProcesses(t *testing.T) {
	t.Parallel()
	executor, passID, err := newExecutor(&Config{Server: "toy", Argv: []string{"toy"}})
	require.NoError(t, err)
	assert.Equal(t, ancestors(os.Getpid()), executor.PidChain)
	wantPass, wantGroup := findAgent(os.Getpid(), executor.PidChain, executor.ExecutorId)
	assert.Equal(t, wantPass, passID)
	assert.Equal(t, wantGroup, *executor.CaptureGroup)
}

// startTree runs a shell script whose standard input is not a pipe, and returns the n pids
// that its programs print to the standard error.
func startTree(t *testing.T, n int, script string) (pids []int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", "-c", script+"; exit")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	printed, err := cmd.StderrPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	lines := bufio.NewReader(printed)
	for range n {
		var pid int
		_, err := fmt.Fscanln(lines, &pid)
		require.NoError(t, err)
		pids = append(pids, pid)
	}
	return pids
}

// A shim finds the process that uses it, also behind a program that only starts it (#584).
func TestFindAgent(t *testing.T) {
	t.Parallel()
	// The agent is the shell of the script. It prints its pid, and its shim does.
	const (
		agent = "echo $$ >&2; "
		shim  = `sh -c 'echo $$ >&2; exec sleep 60'`
		input = "sleep 60 | "
	)
	starter := func(script string) string { return `sh -c "` + strings.ReplaceAll(script, "$", `\$`) + `; exit"` }
	for _, tt := range []struct {
		name, script string
		// client is true when the pass is the life of the agent, group when the agent is the
		// capture group, and unknown when the shim finds no agent.
		client, group, unknown bool
	}{
		{name: "the agent starts it", script: input + shim, client: true, group: true},
		{name: "a shell starts it", script: input + starter(shim), client: true, group: true},
		{name: "env in a shell starts it", script: input + starter("env A=1 "+shim), client: true, group: true},
		{name: "a program is between them", script: input + starter("cat | "+shim+" | cat") + " | cat", group: true},
		{name: "a script of the agent is the agent", script: input + starter("cat | "+shim)},
		{name: "no pipe", script: shim, unknown: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pids := startTree(t, 2, agent+tt.script)
			chain := ancestors(pids[1])
			at := slices.IndexFunc(chain, func(p contract.ProcessIdentity) bool { return p.Pid == int64(pids[0]) })
			require.GreaterOrEqual(t, at, 0, "%v in %v", pids, chain)
			passID, group := findAgent(pids[1], chain, "this session")
			want, err := life(chain[at])
			require.NoError(t, err)
			assert.Equal(t, tt.client, passID == want)
			assert.Equal(t, tt.group, group == processName(chain[at]), "the group is %s", group)
			assert.Equal(t, tt.unknown, passID == "this session")
			assert.Equal(t, tt.unknown, group == calls.UnknownAgent)
		})
	}
}

// Each session of an agent has its pass, and the next agent has another one.
func TestTheSessionsOfAnAgentAreOnePass(t *testing.T) {
	t.Parallel()
	const session = `sleep 60 | sh -c 'echo $$ >&2; exec sleep 60' & `
	passes := map[string]bool{}
	for range 2 {
		pids := startTree(t, 3, session+session+`sleep 60 | sh -c "sh -c 'echo \$\$ >&2; exec sleep 60'; exit" & wait`)
		first, group := findAgent(pids[0], ancestors(pids[0]), "session 1")
		for _, pid := range pids[1:] {
			passID, other := findAgent(pid, ancestors(pid), "session 2")
			assert.Equal(t, first, passID)
			assert.Equal(t, group, other)
		}
		passes[first] = true
	}
	assert.Len(t, passes, 2)
}

func TestFindNoAgent(t *testing.T) {
	t.Parallel()
	pids := startTree(t, 1, `sleep 60 | sh -c 'echo $$ >&2; exec sleep 60'`)
	for name, chain := range map[string][]contract.ProcessIdentity{
		"no process chain":                   nil,
		"a process of another user, or none": {{Pid: 1 << 30}},
	} {
		passID, group := findAgent(pids[0], chain, "this session")
		assert.Equal(t, "this session", passID, name)
		assert.Equal(t, calls.UnknownAgent, group, name)
	}
}
