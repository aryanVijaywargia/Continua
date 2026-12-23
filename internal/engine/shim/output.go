package shim

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

// maxUnread is how many bytes can wait for the agent before the messages of the upstream do.
const maxUnread = 16 << 20

// agentOutput writes messages to the standard output of the shim in the background, in
// their order. The results of the calls go to continua also when the agent does not read.
type agentOutput struct {
	w io.WriteCloser
	// gone is called when the agent has closed its end.
	gone func()

	mu sync.Mutex
	// changed is signalled at each change of the fields below.
	changed *sync.Cond
	lines   []outputLine
	// unread counts the bytes of lines and of the line that is on its way.
	unread int
	// closed is true when no line goes to the agent any more.
	closed bool
}

// outputLine is a message for the agent. end is called once the line is written or lost, or is nil.
type outputLine struct {
	text []byte
	end  func(lost bool)
}

func newAgentOutput(w io.WriteCloser, gone func()) *agentOutput {
	o := &agentOutput{w: w, gone: gone}
	o.changed = sync.NewCond(&o.mu)
	return o
}

// run writes the lines until close. The lines that are left then are lost.
func (o *agentOutput) run() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for {
		for len(o.lines) == 0 && !o.closed {
			o.changed.Wait()
		}
		if o.closed {
			break
		}
		line := o.lines[0]
		o.lines = o.lines[1:]
		o.mu.Unlock()
		_, err := o.w.Write(line.text)
		if line.end != nil {
			line.end(err != nil)
		}
		o.mu.Lock()
		o.unread -= len(line.text)
		if err != nil {
			o.closed = true
			o.gone()
		}
		o.changed.Broadcast()
	}
	left := o.lines
	o.lines = nil
	o.mu.Unlock()
	defer o.mu.Lock()
	for _, line := range left {
		if line.end != nil {
			line.end(true)
		}
	}
}

// write sends one line. It drops the line when the agent has closed its end.
func (o *agentOutput) write(line []byte) { o.add(outputLine{text: line}) }

// add reports whether the line goes to the agent.
func (o *agentOutput) add(line outputLine) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return false
	}
	o.lines = append(o.lines, line)
	o.unread += len(line.text)
	o.changed.Broadcast()
	return true
}

// answer writes the answer to a call. A line that the shim wrote counts as read: MCP does not
// say what the agent read.
func (o *agentOutput) answer(line []byte, end func(lost bool)) {
	if !o.add(outputLine{line, end}) {
		end(true)
	}
}

// relay writes a message of the upstream. A stdio agent gets each one in the same way.
func (o *agentOutput) relay(line []byte, _ string) {
	o.write(line)
}

func (o *agentOutput) waitForRoom() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for o.unread > maxUnread && !o.closed {
		o.changed.Wait()
	}
}

// close returns when the agent has read every line, or ctx ends, and then closes the
// output.
func (o *agentOutput) close(ctx context.Context) {
	end := func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.closed = true
		o.changed.Broadcast()
	}
	defer func() { _ = o.w.Close() }()
	defer end()
	defer context.AfterFunc(ctx, end)()
	o.mu.Lock()
	defer o.mu.Unlock()
	for o.unread > 0 && !o.closed {
		o.changed.Wait()
	}
}

// logger writes lines to the standard error of the shim. An agent that does not read it
// must not stop the calls, so a line that finds the queue full is dropped.
type logger struct {
	// prefix starts each line.
	prefix string
	lines  chan string
	stop   chan struct{}
	done   chan struct{}
}

func newLogger(w io.Writer, prefix string) *logger {
	l := &logger{prefix: prefix, lines: make(chan string, 64), stop: make(chan struct{}), done: make(chan struct{})}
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
	case l.lines <- l.prefix + fmt.Sprintf(format, args...) + "\n":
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
