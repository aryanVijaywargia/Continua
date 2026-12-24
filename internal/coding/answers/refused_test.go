package answers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/shell"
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
		"guard.sh: 12: Syntax error: \"(\" unexpected":                                                 true,
		"guard.sh: 2: BRANCH: parameter not set":                                                       true,
		"usage: guard.py [-h] file guard.py: error: no file":                                           true,
		"panic: runtime error: index out of range":                                                     true,
		"src/a.ts(1,2): error TS2307: Cannot find module './b' or its types":                           false,
		"Tests must pass before a commit. Traceback (most recent call last): File \"a.py\"":            false,
		"app.py: line 12: unexpected indent (lint)":                                                    false,
		"Refused: /work/data has files that Git does not have":                                         false,
		"force push is off, set SKIP_GUARD=1 to do it":                                                 false,
		"Say why you need sh: it is not found in the list of allowed programs":                         false,
		"": false,
	} {
		c := &Claim{}
		c.refused(&coding.Habit{ByHook: true, Name: "git push", HookSays: says, Agent: agentlog.ClaudeCode})
		assert.Equal(t, isBroken, strings.HasPrefix(c.Change, "Repair the hook"), says)
		assert.Equal(t, isBroken, strings.Contains(c.Says, "looks like an error of the hook itself"), says)
	}
}

// A hook that somebody changed since can let the commands through now, so nobody has to do something yet.
func TestRefused_ChangedHook(t *testing.T) {
	project := t.TempDir()
	hook := filepath.Join(project, ".claude", "hooks", "guard.py")
	require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o750))
	require.NoError(t, os.WriteFile(hook, []byte("x"), 0o600))
	shell := filepath.Join(project, "bin", "bash") // An update of the computer brings a new one.
	require.NoError(t, os.MkdirAll(filepath.Dir(shell), 0o750))
	require.NoError(t, os.WriteFile(shell, []byte("x"), 0o600))
	changed := time.Now()
	for command, isKnown := range map[string]bool{
		"python3 " + hook: true,
		`"$CLAUDE_PROJECT_DIR"/.claude/hooks/guard.py`:                    true,
		`python3 "${CLAUDE_PROJECT_DIR}/.claude/hooks/guard.py" --strict`: true,
		".claude/hooks/guard.py":                                          true,
		shell + " -c 'echo no'":                                           false,
		"python3 ${CLAUDE_PLUGIN_ROOT}/hooks/guard.py":                    false,
		"python3 .claude/hooks":                                           false,
		"":                                                                false,
	} {
		for _, last := range []time.Time{changed.Add(-time.Hour), changed.Add(time.Hour)} {
			claim := ofHabit(&coding.Habit{
				Kind: coding.HabitRefused, Name: "git push", ByHook: true, HookSays: "Open a pull request.", HookCommand: command, LastSeen: last,
				Agent: agentlog.ClaudeCode, Repository: coding.Repository{ID: "p", Path: project},
			})
			isOver := isKnown && last.Before(changed)
			assert.Equal(t, isOver, strings.HasSuffix(claim.Says, "The hook was changed after that, so this may be over."), command)
			assert.Equal(t, !isOver, claim.Change != "", command)
			assert.Equal(t, !isOver, claim.needsLine(), command)
			assert.NotEmpty(t, claim.Next)
		}
	}
}

func TestNeedsLine(t *testing.T) {
	for name, tt := range map[string]struct {
		habit coding.Habit
		want  bool
	}{
		"a hook":            {coding.Habit{Kind: coding.HabitRefused, Name: "git push", ByHook: true, HookSays: "Open a pull request."}, true},
		"a broken hook":     {coding.Habit{Kind: coding.HabitRefused, Name: "git push", ByHook: true, HookSays: "sh: guard: not found"}, false},
		"the user":          {coding.Habit{Kind: coding.HabitRefused, Name: "git push"}, false},
		"a wrong command":   {coding.Habit{Kind: coding.HabitFailing, Name: "make lnt", Class: shell.NotFound}, true},
		"a wrong option":    {coding.Habit{Kind: coding.HabitFailing, Name: "go test", Class: shell.UnknownFlag}, true},
		"a refused way":     {coding.Habit{Kind: coding.HabitFailing, Name: "make lnt", Class: shell.NotFound, Refused: true}, false},
		"a missing file":    {coding.Habit{Kind: coding.HabitFailing, Name: "cat", Class: shell.NoSuchFile}, false},
		"it takes too long": {coding.Habit{Kind: coding.HabitFailing, Name: "make", Class: shell.Timeout}, false},
	} {
		tt.habit.Agent, tt.habit.Repository = agentlog.ClaudeCode, coding.Repository{ID: "p", Path: "/work/p"}
		claim := ofHabit(&tt.habit)
		assert.Equal(t, tt.want, claim.needsLine(), name)
		if tt.habit.Kind == coding.HabitFailing {
			assert.Equal(t, tt.want, claim.Change != "", name)
		}
	}
}

func TestLess(t *testing.T) {
	for name, want := range map[string]bool{
		"cat docs/plan.md": true, "docker compose logs": true, "python3 tools/report.py": true, "Read docs/plan.md": true, "git diff": true,
		"echo === $i": false, "cat $f": false, "python -": false, "python3 -": false, "/usr/bin/python3 -c <text>": false, "node -e <text>": false, "bash -c <text>": false,
		"Read /Users/ann/.claude/plugins/cache/x/1.2.0/a.md": false, "cat .claude/skills/ship/SKILL.md": false,
	} {
		assert.Equal(t, want, less(&coding.Habit{Name: name}) != "", name)
	}
	for name, want := range map[string]bool{
		"mcp__codex_apps__search_service.web_run": true, "mcp__codex_apps__search_service_web_run": true, "mcp__codex_apps__web_run": true,
		"mcp__codex_apps__other": false, "mcp__docs__web_run": false,
	} {
		assert.Equal(t, want, strings.Contains(less(&coding.Habit{Name: name}), "`response_length` to `short`"), name)
	}
}

// One line for several calls names the same ways as a line of one, and never a way without a name.
func TestLargeResults_Names(t *testing.T) {
	const search = "mcp__codex_apps__search_service.web_run"
	shop := coding.Repository{ID: "shop", Path: "/work/shop"}
	for _, arguments := range [][]string{nil, {""}, {"q"}, {"response_length", "n_tokens"}, {"limit"}, {"code"}} {
		claims := make([]Claim, 0, 4)
		for _, name := range []string{search, "mcp__docs__get", "mcp__docs__list", "cat a.json"} {
			claims = append(claims, ofHabit(&coding.Habit{ID: name, Kind: coding.HabitLargeOutput, Agent: agentlog.Codex, Repository: shop, Name: name, Arguments: arguments}))
		}
		for _, c := range append(Grouped(claims), claims...) {
			assert.NotRegexp(t, "(^|[^`])``([^`]|$)", c.Change, arguments)
		}
		assert.Contains(t, Grouped(claims)[0].Change, "the tool `search_service.web_run` of the MCP server `codex_apps` (set `response_length` to `short`), ")
	}
}
