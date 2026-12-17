package shim

import (
	"os"
	"os/exec"
	"runtime"
	"sync"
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
	// terminated is true when the shim ended the process.
	terminated bool
}

// groupPoll is the time between two looks at whether the processes of the child are gone.
const groupPoll = 10 * time.Millisecond

// startChild starts the upstream with the environment of the shim. It calls handle for
// each line of the output, and end after the last one.
func startChild(argv []string, stderr *os.File, handle func([]byte), end func()) (*child, error) {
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
	c := &child{
		cmd: exec.Command(argv[0], argv[1:]...), stdin: inWrite,
		exited: make(chan struct{}), outputEnded: make(chan struct{}),
	}
	c.cmd.Stdin, c.cmd.Stdout, c.cmd.Stderr = inRead, outWrite, stderr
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
	_, _ = inRead.Close(), outWrite.Close()
	if err != nil {
		_, _ = inWrite.Close(), outRead.Close()
		return nil, err
	}
	go func() {
		readLines(outRead, handle)
		_ = outRead.Close()
		close(c.outputEnded)
		end()
	}()
	return c, nil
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
