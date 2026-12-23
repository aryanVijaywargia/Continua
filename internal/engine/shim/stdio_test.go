//go:build !windows

package shim

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startScript starts a stdio upstream that is a shell script, with the standard error log.
func startScript(t *testing.T, script string, log *os.File) (c *child, output *bytes.Buffer) {
	t.Helper()
	output = &bytes.Buffer{}
	c, err := startChild([]string{"sh", "-c", script}, "", log, func(line []byte) { output.Write(line) }, func() {})
	require.NoError(t, err)
	t.Cleanup(func() { killGroup(c.cmd.Process) })
	return c, output
}

func never() *ending { return &ending{context.Background(), context.Background()} }

// The standard error of the shim can be a file on a full disk. The MCP server goes on without it.
func TestAnUpstreamGoesOnWithoutItsLog(t *testing.T) {
	t.Parallel()
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skip("the system has no /dev/full")
	}
	defer func() { _ = full.Close() }()
	c, output := startScript(t, `echo one >&2; sleep 0.2; echo two >&2; sleep 0.1; echo answer; cat >/dev/null`, full)
	time.Sleep(500 * time.Millisecond)
	assert.Zero(t, c.close(never()))
	assert.Equal(t, "answer\n", output.String())
}

// The agent gets the whole log, also when it reads slowly. The log of a process that the MCP server
// leaves behind does not hold up the end of the shim.
func TestTheEndOfTheLog(t *testing.T) {
	t.Parallel()
	t.Run("a slow agent", func(t *testing.T) {
		t.Parallel()
		read, write, err := os.Pipe()
		require.NoError(t, err)
		log := make(chan string)
		go func() {
			time.Sleep(time.Second)
			all, _ := io.ReadAll(read)
			log <- string(all)
		}()
		c, _ := startScript(t, `cat >/dev/null; head -c 200000 /dev/zero | tr '\0' x >&2; echo last >&2`, write)
		assert.Zero(t, c.close(never()))
		require.NoError(t, write.Close())
		assert.Equal(t, strings.Repeat("x", 200000)+"last\n", <-log)
	})
	t.Run("a process left behind", func(t *testing.T) {
		t.Parallel()
		log, err := os.CreateTemp(t.TempDir(), "log")
		require.NoError(t, err)
		defer func() { _ = log.Close() }()
		c, _ := startScript(t, `sleep 20 </dev/null >/dev/null & cat >/dev/null; echo last >&2`, log)
		start := time.Now()
		assert.Zero(t, c.close(never()))
		assert.Less(t, time.Since(start), time.Second)
		got, err := os.ReadFile(log.Name())
		require.NoError(t, err)
		assert.Equal(t, "last\n", string(got))
	})
	t.Run("a second signal", func(t *testing.T) {
		t.Parallel()
		now, cancel := context.WithCancel(context.Background())
		cancel()
		read, write, err := os.Pipe()
		require.NoError(t, err)
		c, _ := startScript(t, `trap "" TERM; exec sleep 20`, write)
		start := time.Now()
		c.close(&ending{now, now})
		assert.Less(t, time.Since(start), time.Second)
		require.NoError(t, write.Close())
		_, _ = io.Copy(io.Discard, read)
	})
}
