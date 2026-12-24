package answers

import (
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// For a hook with one message for many programs, the message is the reason and no list of programs.
func TestRefused_ManyPrograms(t *testing.T) {
	c := &Claim{}
	c.refused(&coding.Habit{ByHook: true, HookSays: "no device files here", Last: "cat /dev/disk1", Sessions: 4, Programs: []string{"cat", "cp", "dd", "grep", "ls", "sed"}}, nil)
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
		c.refused(&coding.Habit{ByHook: true, Name: "git push", HookSays: says, Agent: agentlog.ClaudeCode}, nil)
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
			}, nil)
			isOver := isKnown && last.Before(changed)
			assert.Equal(t, isOver, strings.HasSuffix(claim.Says, "The hook was changed after that, so this may be over."), command)
			assert.Equal(t, !isOver, claim.Change != "", command)
			assert.Equal(t, !isOver, claim.needsLine(), command)
			assert.NotEmpty(t, claim.Next)
		}
	}
}

// The messages of Claude Code do not name the hook, so its words must tell which one it was.
func TestRefused_ChangedHookWithoutCommand(t *testing.T) {
	const says = "SAFETY GUARD: `git push --force origin main` is not allowed on a shared branch. Read /work/ships/docs/git.md, then ask the user before you rewrite its history."
	const guard = "import sys\nprint(f\"SAFETY GUARD: `{command}` is not allowed on a shared branch.\\n\"\n    f\"Read {root}/docs/git.md, then ask the user \"\n    \"before you rewrite its history.\", file=sys.stderr)\nsys.exit(2)\n"
	const other = "print('SAFETY GUARD: keep the harbor closed')\n"
	const run = `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "f=\"$CLAUDE_PROJECT_DIR/.claude/hooks/guard.py\"; [ -f \"$f\" ] && python3 \"$f\""}]}]}}`
	const later = `{"hooks": {"PostToolUse": [{"hooks": [{"command": ".claude/hooks/guard.py"}]}], "PreToolUse": [{"matcher": "Edit|Write", "hooks": [{"command": ".claude/hooks/guard.py"}]}]}}`
	const list, markets = ".claude/plugins/installed_plugins.json", ".claude/plugins/known_marketplaces.json"
	one := func(command string) string {
		return `{"hooks": {"PreToolUse": [{"matcher": "*", "hooks": [{"command": "` + command + `"}]}]}}`
	}
	plugin := func(files map[string]string) map[string]string {
		all := map[string]string{".claude/settings.json": `{"enabledPlugins": {"p@m": true, "off@m": false}}`, ".claude/plugins/installed_plugins.json": `{"plugins": {"p@m": [{"installPath": "HOME/plugins/p"}]}}`, "plugins/p/README.md": "It is one."}
		maps.Copy(all, files)
		return all
	}
	// declared switches on a plugin whose marketplace is only in the settings of the user.
	declared := func(source string) map[string]string {
		return map[string]string{list: `{"plugins": {}}`, markets: `{"other": {"installLocation": "HOME/other"}}`, ".claude/settings.json": `{"enabledPlugins": {"p@m": true}, "extraKnownMarketplaces": {"m": {"source": ` + source + `}}}`,
			"m/.claude-plugin/marketplace.json": `{"plugins": [{"name": "p", "source": "./p"}]}`, "m/p/hooks/hooks.json": one("${CLAUDE_PLUGIN_ROOT}/guard.py"), "m/p/guard.py": guard}
	}
	// offered switches on a plugin that is not installed, of a marketplace with this list.
	offered := func(market string) map[string]string {
		files := map[string]string{list: `{"plugins": {}}`, markets: `{}`, ".claude/settings.json": `{"enabledPlugins": {"frontend-design@m": true}, "extraKnownMarketplaces": {"m": {"source": {"source": "directory", "path": "~/m"}}}}`,
			"m/frontend-design/hooks/hooks.json": one("${CLAUDE_PLUGIN_ROOT}/guard.py"), "m/frontend-design/guard.py": guard}
		if market != "" {
			files["m/.claude-plugin/marketplace.json"] = market
		}
		return files
	}
	hook, shared := ".claude/hooks/guard.py", ".claude/settings.json"
	for name, tt := range map[string]struct {
		project, home map[string]string
		says          string
		isUnchanged   bool
		isBroken      bool
		want          bool
	}{
		"another rule now":                        {project: map[string]string{shared: run, hook: other}, want: true},
		"the hook of the user":                    {home: map[string]string{shared: `{"hooks": {"PreToolUse": [{"hooks": [{"command": "~/bin/guard"}]}]}}`, "bin/guard": other}, want: true},
		"the same rule":                           {project: map[string]string{shared: run, hook: guard + other}},
		"the rule is in a part":                   {project: map[string]string{shared: run, hook: "from lib.rules import check\n" + other, ".claude/hooks/lib/rules.py": guard}},
		"the rule in the command":                 {project: map[string]string{shared: strings.Replace(run, "f=", "echo 'It is not allowed on a shared branch. Then ask the user before you rewrite its history.'; f=", 1), hook: other}},
		"another hook has it":                     {project: map[string]string{shared: run, hook: other}, home: map[string]string{shared: `{"hooks": {"PreToolUse": [{"matcher": "*", "hooks": [{"command": "~/bin/guard"}]}]}}`, "bin/guard": guard}},
		"not changed":                             {project: map[string]string{shared: run, hook: other}, isUnchanged: true},
		"no file":                                 {project: map[string]string{shared: run}},
		"not for commands":                        {project: map[string]string{shared: later, hook: other}},
		"no hooks":                                {project: map[string]string{hook: other}},
		"an old copy beside it":                   {project: map[string]string{shared: run, hook: other, ".claude/hooks/old/guard.py": guard}, want: true},
		"the folder of Git":                       {project: map[string]string{shared: one(`\"$(git rev-parse --show-toplevel)/tools/guard.sh\"`), "tools/guard.sh": other}, want: true},
		"another way to the root":                 {project: map[string]string{shared: one(`${CLAUDE_PROJECT_DIR:-.}/tools/guard.sh`), "tools/guard.sh": other}, want: true},
		"arguments":                               {project: map[string]string{shared: `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "python3", "args": ["tools/guard.py"]}]}]}}`, "tools/guard.py": other}, want: true},
		"one that is not found":                   {project: map[string]string{shared: run, hook: other}, home: map[string]string{shared: one("guard")}},
		"one that asks a model":                   {project: map[string]string{shared: run, hook: other}, home: map[string]string{shared: `{"hooks": {"PreToolUse": [{"hooks": [{"type": "prompt", "prompt": "Is it safe?"}]}]}}`}},
		"a plugin without hooks":                  {project: map[string]string{shared: run, hook: other}, home: plugin(nil), want: true},
		"a plugin that has it":                    {project: map[string]string{shared: run, hook: other}, home: plugin(map[string]string{"plugins/p/hooks/hooks.json": one("${CLAUDE_PLUGIN_ROOT}/guard.py"), "plugins/p/guard.py": guard})},
		"a plugin with a list that can't be read": {project: map[string]string{shared: run, hook: other}, home: plugin(map[string]string{list: "{"})},
		"a plugin without its folder":             {project: map[string]string{shared: run, hook: other}, home: plugin(map[string]string{list: `{"plugins": {"p@m": [{"installPath": "HOME/gone"}]}}`})},
		"a plugin that is only switched on":       {project: map[string]string{shared: run, hook: other}, home: plugin(map[string]string{list: `{"plugins": {}}`}), want: true},
		"a plugin of a known marketplace":         {project: map[string]string{shared: run, hook: other}, home: plugin(map[string]string{list: `{"plugins": {}}`, markets: `{"m": {"installLocation": "HOME/gone"}}`})},
		"a plugin that is still to install":       {project: map[string]string{shared: run, hook: other}, home: plugin(map[string]string{list: `{"plugins": {}}`, markets: `{"m": {"installLocation": "HOME/m"}}`, "m/.claude-plugin/marketplace.json": `{"plugins": [{"name": "p", "source": "./p"}]}`, "m/p/README.md": "It is one."}), want: true},
		"a hook of one that is still to install":  {project: map[string]string{shared: run, hook: other}, home: plugin(map[string]string{list: `{"plugins": {}}`, markets: `{"m": {"installLocation": "HOME/m"}}`, "m/.claude-plugin/marketplace.json": `{"plugins": [{"name": "p", "source": "./p"}]}`, "m/p/hooks/hooks.json": one("${CLAUDE_PLUGIN_ROOT}/guard.py"), "m/p/guard.py": guard})},
		"a marketplace in a folder that is gone":  {project: map[string]string{shared: run, hook: other}, home: declared(`{"source": "directory", "path": "HOME/gone"}`), want: true},
		"a marketplace in a file that is gone":    {project: map[string]string{shared: run, hook: other}, home: declared(`{"source": "file", "path": "~/gone/marketplace.json"}`), want: true},
		"a marketplace in a folder":               {project: map[string]string{shared: run, hook: other}, home: declared(`{"source": "directory", "path": "HOME/m"}`)},
		"a marketplace without the plugin":        {project: map[string]string{shared: run, hook: other}, home: offered(`{"name": "m", "plugins": [{"name": "Frontend Design", "path": "./frontend-design"}]}`), want: true},
		"a marketplace with the plugin":           {project: map[string]string{shared: run, hook: other}, home: offered(`{"name": "m", "plugins": [{"name": "frontend-design", "source": "./frontend-design"}]}`)},
		"a marketplace that can't be read":        {project: map[string]string{shared: run, hook: other}, home: offered(`{"name": "m", "plugins": [`)},
		"a marketplace without a list":            {project: map[string]string{shared: run, hook: other}, home: offered("")},
		"a marketplace in no certain folder":      {project: map[string]string{shared: run, hook: other}, home: declared(`{"source": "directory", "path": "./gone"}`)},
		"a marketplace that can't be looked at":   {project: map[string]string{shared: run, hook: other}, home: declared(`{"source": "directory", "path": "HOME/m/p/guard.py/gone"}`)},
		"a marketplace on GitHub":                 {project: map[string]string{shared: run, hook: other}, home: declared(`{"source": "github", "repo": "p/m"}`)},
		"a broken hook":                           {project: map[string]string{shared: run, hook: other}, says: "Traceback (most recent call last): File guard.py, line 3, in main raise KeyError tool_input", isBroken: true},
		"a program":                               {project: map[string]string{shared: run, hook: "\x00" + other}},
		"a short message":                         {project: map[string]string{shared: run, hook: other}, says: "Not allowed: `git push --force origin main`"},
	} {
		t.Run(name, func(t *testing.T) {
			project, home := t.TempDir(), t.TempDir()
			for folder, files := range map[string]map[string]string{project: tt.project, home: tt.home} {
				for file, text := range files {
					path := filepath.Join(folder, file)
					require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
					require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(text, "HOME/", home+"/")), 0o600))
				}
			}
			last := time.Now().Add(-time.Hour)
			if tt.isUnchanged {
				last = time.Now().Add(time.Hour)
			}
			claim := ofHabit(&coding.Habit{
				Kind: coding.HabitRefused, Name: "git push", ByHook: true, HookSays: cmp.Or(tt.says, says), Last: "git push --force origin main", LastSeen: last,
				Agent: agentlog.ClaudeCode, Repository: coding.Repository{ID: "p", Path: project},
			}, &agentsetup.Places{Home: home, ClaudeFolder: filepath.Join(home, ".claude")})
			assert.Equal(t, tt.want, strings.Contains(claim.Says, "it may be over"), claim.Says)
			assert.Equal(t, !tt.want && !tt.isBroken, claim.needsLine())
		})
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
		claim := ofHabit(&tt.habit, nil)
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
			claims = append(claims, ofHabit(&coding.Habit{ID: name, Kind: coding.HabitLargeOutput, Agent: agentlog.Codex, Repository: shop, Name: name, Arguments: arguments}, nil))
		}
		for _, c := range append(Grouped(claims), claims...) {
			assert.NotRegexp(t, "(^|[^`])``([^`]|$)", c.Change, arguments)
		}
		assert.Contains(t, Grouped(claims)[0].Change, "the tool `search_service.web_run` of the MCP server `codex_apps` (set `response_length` to `short`), ")
	}
}
