package answers

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/internal/coding"
)

// For a hook with one message for many programs, the message is the reason and no list of programs.
func TestRefused_ManyPrograms(t *testing.T) {
	c := &Claim{}
	c.refused(&coding.Habit{ByHook: true, HookSays: "no device files here", Last: "cat /dev/disk1", Sessions: 4, Programs: []string{"cat", "cp", "dd", "grep", "ls", "sed"}})
	assert.Equal(t, "A hook blocked commands in 4 sessions with the same message. They ran 6 different programs. The last one was `cat /dev/disk1`. The hook said `no device files here`.", c.Says)
	assert.Contains(t, c.Change, "what the hook asks for, in your own words")
	assert.NotContains(t, c.Change, "`")
}
