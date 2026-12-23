package shim

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// heldWriter waits with each write until the test gives its error.
type heldWriter struct {
	wrote  chan string
	result chan error
}

func (w *heldWriter) Write(line []byte) (int, error) {
	w.wrote <- string(line)
	return len(line), <-w.result
}

func (*heldWriter) Close() error { return nil }

// An answer ends when the agent's end of the pipe has the line, or when it is sure that the line does
// not get there.
func TestAnAnswerEndsOnceItIsWritten(t *testing.T) {
	t.Parallel()
	w := &heldWriter{wrote: make(chan string), result: make(chan error)}
	o := newAgentOutput(w, func() {})
	done := make(chan struct{})
	go func() {
		defer close(done)
		o.run()
	}()
	ends := make(chan string, 4)
	answer := func(name string) {
		o.answer([]byte(name), func(lost bool) {
			if lost {
				name += " lost"
			}
			ends <- name
		})
	}

	answer("one")
	require.Equal(t, "one", <-w.wrote)
	assert.Empty(t, ends, "the line is on its way")
	w.result <- nil
	assert.Equal(t, "one", <-ends)

	answer("two")
	answer("three")
	require.Equal(t, "two", <-w.wrote)
	w.result <- errors.New("the agent closed its end")
	assert.Equal(t, "two lost", <-ends)
	assert.Equal(t, "three lost", <-ends)
	<-done
	answer("four")
	assert.Equal(t, "four lost", <-ends)
	o.close(context.Background())
}
