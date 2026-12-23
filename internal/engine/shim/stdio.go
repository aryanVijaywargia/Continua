package shim

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// closeStep is how long a stdio upstream has to end after the shim closed its input, and
// again after the shim asked it to terminate. The MCP specification has these two steps.
const closeStep = 5 * time.Second

// child is a stdio upstream.
type child struct {
	cmd   *exec.Cmd
	stdin *os.File
	// writing holds one message at a time.
	writing sync.Mutex
	// exited is closed when the process is gone, and outputEnded when its output is. A
	// launcher can exit while the server that it started goes on with its output.
	exited, outputEnded chan struct{}
	// logEnded is closed when the shim has passed on the standard error of the process, and
	// logging is true while a part of it waits for the agent.
	logEnded chan struct{}
	logging  atomic.Bool
	// terminated is true when the shim ended the process.
	terminated bool
}

// groupPoll is the time between two looks at whether the processes of the child are gone.
const groupPoll = 10 * time.Millisecond

// startChild starts the upstream with the environment of the shim, in the directory dir, or in the
// one of the shim for "". It calls handle for
// each line of the output, and end after the last one.
//
// The standard error of the upstream goes to stderr through a pipe of the shim. With stderr itself,
// an upstream that outlives a killed shim would keep the pipe of the agent open: Claude Code waits
// for its end before it sees that the connection is gone (#750). A process that the upstream leaves
// behind has no standard error after the end of the shim.
func startChild(argv []string, dir string, stderr *os.File, handle func([]byte), end func()) (*child, error) {
	// Not exec's own pipes: cmd.Wait would close the output before it was read to the end.
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		_, _ = inRead.Close(), inWrite.Close()
		return nil, err
	}
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		_, _, _, _ = inRead.Close(), inWrite.Close(), outRead.Close(), outWrite.Close()
		return nil, err
	}
	c := &child{
		cmd: exec.Command(argv[0], argv[1:]...), stdin: inWrite,
		exited: make(chan struct{}), outputEnded: make(chan struct{}), logEnded: make(chan struct{}),
	}
	c.cmd.Dir = dir
	c.cmd.Stdin, c.cmd.Stdout, c.cmd.Stderr = inRead, outWrite, errWrite
	prepareProcess(c.cmd)
	started := make(chan error)
	go func() {
		// Linux ends the child when the thread that started it ends, so this one stays.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := c.cmd.Start()
		started <- err
		if err == nil {
			defer close(c.exited)
			_ = c.cmd.Wait() // the exit code is in ProcessState
		}
	}()
	err = <-started
	_, _, _ = inRead.Close(), outWrite.Close(), errWrite.Close()
	if err != nil {
		_, _, _ = inWrite.Close(), outRead.Close(), errRead.Close()
		return nil, err
	}
	go c.passLog(errRead, stderr)
	go func() {
		readLines(outRead, handle)
		_ = outRead.Close()
		close(c.outputEnded)
		end()
	}()
	return c, nil
}

// passLog copies the standard error of the process to the one of the shim. When the agent has closed
// its end, the process gets the error of that itself. After any other error, such as a full disk,
// only a part of the log is lost.
func (c *child) passLog(from, to *os.File) {
	defer close(c.logEnded)
	defer func() { _ = from.Close() }()
	part := make([]byte, 32<<10)
	for {
		n, err := from.Read(part)
		if n > 0 {
			c.logging.Store(true)
			_, failed := to.Write(part[:n])
			c.logging.Store(false)
			if errors.Is(failed, syscall.EPIPE) || errors.Is(failed, syscall.ECONNRESET) {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// awaitLog waits until the agent has the log of the process that ended, until ctx ends. Another
// process can hold the log open: then the wait ends when nothing comes.
func (c *child) awaitLog(ctx context.Context) {
	const silence, last = 200 * time.Millisecond, 50 * time.Millisecond
	for quiet := time.Now(); time.Since(quiet) < silence; {
		select {
		case <-c.logEnded:
			return
		case <-ctx.Done():
			select {
			case <-c.logEnded:
			case <-time.After(last):
			}
			return
		case <-time.After(groupPoll):
		}
		if c.logging.Load() {
			quiet = time.Now()
		}
	}
}

func (c *child) ended() <-chan struct{} {
	return c.outputEnded
}

func (c *child) send(m *message) (sent bool, err error) {
	c.writing.Lock()
	defer c.writing.Unlock()
	select {
	case <-c.outputEnded:
		return false, errUpstreamEnded
	default:
	}
	// A server cannot run a part of a message, but it can run one without its newline.
	n, err := c.stdin.Write(m.line)
	if err != nil {
		return n >= len(m.line)-1, errUpstreamEnded
	}
	return true, nil
}

// close closes the input of the process and waits for its end. When the process does not
// end, it terminates it and the processes that it started, and kills those that do not end
// then. A process that ends in time can leave others behind: that is its own choice.
func (c *child) close(e *ending) int {
	_ = c.stdin.Close()
	byItself, cancel := e.within(closeStep, 0)
	defer cancel()
	select {
	case <-c.exited:
	case <-byItself.Done():
		c.terminated = true
		terminateGroup(c.cmd.Process)
		terminated, cancel := e.within(closeStep, 500*time.Millisecond)
		defer cancel()
		for groupLives(c.cmd.Process) && sleep(terminated, groupPoll) {
		}
		killGroup(c.cmd.Process)
		select {
		case <-c.exited:
		case <-time.After(time.Second):
			return 0 // it changed its user, and the system did not let the shim end it
		}
	}
	// What the process wrote before its end. Another process can hold the output open.
	read, cancel := e.within(closeStep, 100*time.Millisecond)
	defer cancel()
	select {
	case <-c.outputEnded:
	case <-read.Done():
	}
	c.awaitLog(read)
	code := c.cmd.ProcessState.ExitCode()
	switch {
	case code >= 0:
		return code
	case c.terminated:
		return 0
	default:
		return 1 // a signal killed it
	}
}
