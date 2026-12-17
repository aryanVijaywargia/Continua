//go:build darwin || linux

package shim

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAncestors(t *testing.T) {
	t.Parallel()
	chain := ancestors(os.Getpid())
	require.NotEmpty(t, chain)
	assert.EqualValues(t, os.Getppid(), chain[0].Pid)
	self, err := readProcess(os.Getpid())
	require.NoError(t, err)
	assert.Equal(t, os.Getppid(), self.parent)
	assert.False(t, self.stopped)
	started := self.start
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
			p, err := readProcess(cmd.Process.Pid)
			return err == nil && p.stopped == sent.stopped && p.parent == os.Getpid()
		}, testTimeout, time.Millisecond, "%v", sent.signal)
	}
}

// Continua gets only the pids and start times of the processes that started the shim.
func TestExecutorProcesses(t *testing.T) {
	t.Parallel()
	executor, err := newExecutor(&Config{Server: "toy", Argv: []string{"toy"}})
	require.NoError(t, err)
	assert.Equal(t, ancestors(os.Getpid()), executor.PidChain)
	parent := executor.PidChain[0]
	assert.Equal(t, fmt.Sprintf("%d-%d", os.Getppid(), parent.StartTime), *executor.CaptureGroup)
}
