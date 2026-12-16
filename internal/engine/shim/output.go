package shim

import (
	"fmt"
	"io"
	"sync"
	"time"
)

// agentOutput writes messages to the agent, one at a time.
type agentOutput struct {
	mu sync.Mutex
	w  io.Writer
	// closed is closed when the agent no longer reads.
	closed chan struct{}
	failed bool
}

func newAgentOutput(w io.Writer) *agentOutput {
	return &agentOutput{w: w, closed: make(chan struct{})}
}

// write sends one line. After the agent has closed its end, it drops the line: the results
// of the calls in flight still go to continua.
func (o *agentOutput) write(line []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.failed {
		return
	}
	if _, err := o.w.Write(line); err != nil {
		o.failed = true
		close(o.closed)
	}
}

// logger writes lines to the standard error of the shim. An agent that does not read it
// must not stop the calls, so a line that finds the queue full is dropped.
type logger struct {
	lines chan string
	stop  chan struct{}
	done  chan struct{}
}

func newLogger(w io.Writer) *logger {
	l := &logger{lines: make(chan string, 64), stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(l.done)
		for {
			select {
			case line := <-l.lines:
				_, _ = io.WriteString(w, line)
				continue
			default:
			}
			select {
			case line := <-l.lines:
				_, _ = io.WriteString(w, line)
			case <-l.stop:
				return
			}
		}
	}()
	return l
}

func (l *logger) printf(format string, args ...any) {
	select {
	case l.lines <- "continua mcp wrap: " + fmt.Sprintf(format, args...) + "\n":
	default:
	}
}

// close writes what is in the queue, unless nobody reads it.
func (l *logger) close() {
	close(l.stop)
	select {
	case <-l.done:
	case <-time.After(time.Second):
	}
}

// tracker counts work that has to end before the shim does.
type tracker struct {
	mu   sync.Mutex
	open int
	// idle is closed while open is 0.
	idle chan struct{}
}

func newTracker() *tracker {
	t := &tracker{idle: make(chan struct{})}
	close(t.idle)
	return t
}

func (t *tracker) add() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open == 0 {
		t.idle = make(chan struct{})
	}
	t.open++
}

func (t *tracker) done() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.open--
	if t.open == 0 {
		close(t.idle)
	}
}

// wait returns when no work is open, or stop is closed.
func (t *tracker) wait(stop <-chan struct{}) {
	t.mu.Lock()
	idle := t.idle
	t.mu.Unlock()
	select {
	case <-idle:
	case <-stop:
	}
}
