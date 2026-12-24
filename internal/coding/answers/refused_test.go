package answers

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
)

// For a hook with one message for many programs, the message is the reason and no list of programs.
func TestRefused_ManyPrograms(t *testing.T) {
	c := &Claim{}
	c.refused(&coding.Habit{ByHook: true, HookSays: "no device files here", Last: "cat /dev/disk1", Sessions: 4, Programs: []string{"cat", "cp", "dd", "grep", "ls", "sed"}})
	assert.Equal(t, "A hook blocked commands in 4 sessions with the same message. They ran 6 different programs. The last one was `cat /dev/disk1`. The hook said `no device files here`.", c.Says)
	assert.Contains(t, c.Change, "Write one line into AGENTS.md that says what the hook asks for, so")
	assert.NotContains(t, c.Change, "`")
	assert.Empty(t, c.Where, "it asks for a line, and is none")
}

func TestRefused_BrokenHook(t *testing.T) {
	for says, isBroken := range map[string]bool{
		"python3: can't open file '/work/.claude/hooks/guard.py': [Errno 2] No such file or directory": true,
		"/bin/sh: guard.sh: command not found":                                                         true,
		".claude/hooks/guard.sh: line 4: jq: command not found":                                        true,
		"bash: ./guard.sh: Permission denied":                                                          true,
		"Traceback (most recent call last): File \"guard.py\", line 3, in <module>":                    true,
		"node:internal/modules/cjs/loader:1143 throw err; Error: Cannot find module '/work/guard'":     true,
		"Refused: /work/data has files that Git does not have":                                         false,
		"force push is off, set SKIP_GUARD=1 to do it":                                                 false,
		"Say why you need sh: it is not found in the list of allowed programs":                         false,
		"": false,
	} {
		c := &Claim{}
		c.refused(&coding.Habit{ByHook: true, Name: "git push", HookSays: says, Agent: agentlog.ClaudeCode})
		assert.Equal(t, isBroken, strings.HasPrefix(c.Change, "Repair the hook"), says)
		assert.Equal(t, isBroken, strings.Contains(c.Says, "an error of the hook itself"), says)
	}
}
