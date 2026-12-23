package agentsetup

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

func hookOf(entry string) string {
	return fmt.Sprintf(`{"hooks": {"UserPromptSubmit": [{"hooks": [%s]}]}}`, entry)
}

// What loads a skill or a server without a use that a history shows. In each case the project shop has the
// skills boats, maps and tide-tables, and the user the skill boats and the server notes.
func TestSetup_LoadsUnseen(t *testing.T) {
	const settings = "shop/.claude/settings.json"
	script := hookOf(`{"type": "command", "command": "\"$CLAUDE_PROJECT_DIR\"/.claude/hooks/prompt.sh"}`)
	for name, tt := range map[string]struct {
		files map[string]string
		want  string
	}{
		"nothing":         {map[string]string{"shop/.claude/hooks/prompt.sh": "cat .claude/skills/boats/SKILL.md"}, ""},
		"a broken file":   {map[string]string{settings: `{"hooks": ["boats", {"x": 1}]}`}, ""},
		"another project": {map[string]string{"quay/.claude/settings.json": hookOf(`{"command": "cat .claude/skills/boats/SKILL.md"}`)}, "user:boats"},
		"the command":     {map[string]string{settings: hookOf(`{"command": "cat .claude/skills/boats/SKILL.md"}`)}, "shop:boats user:boats"},
		"local settings":  {map[string]string{"shop/.claude/settings.local.json": hookOf(`{"command": "cat", "args": [".claude/skills/maps/SKILL.md"]}`)}, "shop:maps"},
		"of the user":     {map[string]string{".claude/settings.json": hookOf(`{"command": "cat ~/.claude/skills/boats/SKILL.md"}`)}, "shop:boats user:boats"},
		"a prompt":        {map[string]string{settings: hookOf(`{"type": "prompt", "prompt": "Say if the skill tide-tables fits."}`)}, "shop:tide-tables"},
		"a longer name":   {map[string]string{settings: hookOf(`{"command": "echo tide-tables-2 my-maps boatsman maps_2"}`)}, ""},
		// The usual form: a script, its program, and a list with the words of each skill.
		"a list of rules": {map[string]string{
			settings: script, "shop/.claude/hooks/prompt.sh": "cd \"$CLAUDE_PROJECT_DIR/.claude/hooks\"\nnpx tsx prompt.ts\n",
			"shop/.claude/hooks/prompt.ts":         "const rules = JSON.parse(readFileSync(join(projectDir, '.claude', 'skills', 'skill-rules.json')));",
			"shop/.claude/skills/skill-rules.json": `{"skills": {"tide-tables": {"keywords": ["tide"]}}}`,
		}, "shop:tide-tables"},
		"an import": {map[string]string{
			settings: script, "shop/.claude/hooks/prompt.sh": "python3 .claude/hooks/prompt.py", "shop/.claude/hooks/prompt.py": "import words", "shop/.claude/hooks/words.py": `ALL = {"map": "maps"}`,
		}, "shop:maps"},
		"each skill": {map[string]string{
			settings: script, "shop/.claude/hooks/prompt.sh": `for f in .claude/skills/*/SKILL.md; do cat "$f"; done`,
		}, "shop:boats shop:maps shop:tide-tables user:boats"},
		"a script elsewhere": {map[string]string{
			settings: hookOf(`{"command": "node scripts/prompt.js"}`), "shop/scripts/prompt.js": "require('./lib/pick.js')", "shop/scripts/lib/pick.js": "return 'maps'",
		}, "shop:maps"},
		"a variable": {map[string]string{
			settings: hookOf(`{"command": "node $CLAUDE_PROJECT_DIR/tools/prompt.js"}`), "shop/tools/prompt.js": "return `maps`",
		}, "shop:maps"},
		"a part with another kind of import": {map[string]string{
			settings: hookOf(`{"command": "ruby tools/prompt.rb"}`), "shop/tools/prompt.rb": "require_relative 'words'", "shop/tools/words.rb": "PICK = 'maps'",
		}, "shop:maps"},
		"a hook of the user in the project": {map[string]string{
			".claude/settings.json": hookOf(`{"command": "sh tools/prompt.sh"}`), "shop/tools/prompt.sh": "echo maps",
		}, "shop:maps"},
		"a loop over the folder": {map[string]string{
			settings: script, "shop/.claude/hooks/prompt.sh": "S=\"$CLAUDE_PROJECT_DIR/.claude/skills\"\nfor f in \"$S\"/*/*.md; do cat \"$f\"; done",
		}, "shop:boats shop:maps shop:tide-tables user:boats"},
		"PowerShell": {map[string]string{settings: hookOf(`{"command": "Get-ChildItem .claude/skills -Recurse -Filter *.md | Get-Content"}`)}, "shop:boats shop:maps shop:tide-tables user:boats"},
		"a script of a package": {map[string]string{
			settings: hookOf(`{"command": "npm run --silent hint"}`), "shop/package.json": `{"scripts": {"hint": "node tools/hint.js", "other": "echo boats"}}`, "shop/tools/hint.js": "say('maps')",
		}, "shop:maps"},
		"a target of make": {map[string]string{
			settings: hookOf(`{"command": "make -s hint"}`), "shop/Makefile": "all: hint\n\techo boats\nhint: all\n\t@echo Use\n\t@echo maps\nboats:\n\techo boats\n",
		}, "shop:maps"},
		"a module": {map[string]string{settings: hookOf(`{"command": "python3 -m tools.hint"}`), "shop/tools/hint.py": "print('maps')"}, "shop:maps"},
		"a list in a folder beside it": {map[string]string{
			settings: hookOf(`{"command": "python3 tools/hint.py"}`), "shop/tools/hint.py": "Path(__file__).parent / 'data' / 'rules.json'", "shop/tools/data/rules.json": `["maps"]`,
		}, "shop:maps"},
		"the index of a folder": {map[string]string{
			settings: hookOf(`{"command": "node tools/hint.js"}`), "shop/tools/hint.js": "require('./pick')", "shop/tools/pick/index.js": "return 'maps'",
		}, "shop:maps"},
		"a log": {map[string]string{
			".claude/settings.json": hookOf(`{"command": "jq -r .tool_input.command >> ~/.claude/commands.txt"}`), ".claude/commands.txt": "cat boats maps",
			settings: script, "shop/.claude/hooks/prompt.sh": "date >> .claude/hooks.txt", "shop/.claude/hooks.txt": "maps",
		}, ""},
		"other work with skills": {map[string]string{
			settings: script, "shop/.claude/hooks/prompt.sh": "# no walk of the tree here; see the skills for more\necho done", "shop/.claude/skills/INDEX.md": "maps, boats",
			"shop/.claude/scripts/new-skill.sh": "cat > .claude/skills/$1/SKILL.md",
		}, ""},
		"a formatter": {map[string]string{
			settings: hookOf(`{"command": "if [ -f pnpm-lock.yaml ]; then pnpm prettier --write .; fi"}`), "shop/pnpm-lock.yaml": strings.Repeat("maps: 1\n", 200_000), "shop/package.json": `{"scripts": {"maps": "x"}}`,
			"shop/.claude/hooks/.venv/a.py": "maps",
		}, ""},
		"into a folder first": {map[string]string{
			settings: hookOf(`{"command": "cd \"$CLAUDE_PROJECT_DIR/tools/hooks\" && ./prompt.sh"}`), "shop/tools/hooks/prompt.sh": "echo maps",
		}, "shop:maps"},
		"a built program": {map[string]string{
			settings: hookOf(`{"command": "node tools/dist/prompt.js"}`), "shop/tools/dist/prompt.js": "import {pick} from '../src/pick.js'", "shop/tools/src/pick.ts": "import x from './deep/words'",
			"shop/tools/src/deep/words.ts": "x = 'maps'",
		}, "shop:maps"},
		"python in a folder": {map[string]string{
			settings: hookOf(`{"command": "tools/prompt.sh"}`), "shop/tools/prompt.sh": "python3 tools/prompt.py", "shop/tools/prompt.py": "from sea.words import pick", "shop/tools/sea/words.py": "pick = 'maps'",
		}, "shop:maps"},
		"each file":   {map[string]string{settings: hookOf(`{"command": "cat .claude/skills/*/*.md"}`)}, "shop:boats shop:maps shop:tide-tables user:boats"},
		"found files": {map[string]string{settings: hookOf(`{"command": "find .claude/skills -name '*.md' -exec cat {} +"}`)}, "shop:boats shop:maps shop:tide-tables user:boats"},
		"a hook of the user with the list of a project": {map[string]string{
			".claude/settings.json": hookOf(`{"command": "~/.claude/hooks/prompt.js"}`), ".claude/hooks/prompt.js": "read(join(process.cwd(), '.claude', 'skills', 'skill-rules.json'))",
			"shop/.claude/skills/skill-rules.json": `{"maps": {}}`,
		}, "shop:maps"},
		"a hook that only says done": {map[string]string{
			".claude/settings.json": hookOf(`{"command": "bash ~/.claude/notify.sh"}`), ".claude/notify.sh": "say done # see README.md and CLAUDE.md",
			".claude/history.jsonl": "read each SKILL.md, also of maps", ".claude/notes.md": "maps", "README.md": "maps", "shop/README.md": "maps", "shop/CLAUDE.md": "New skills go in .claude/skills/<name>/SKILL.md, not as maps",
		}, ""},
		"a file outside":                    {map[string]string{settings: hookOf(`{"command": "sh ../../outside.sh"}`), "../outside.sh": "echo maps"}, ""},
		"a sound":                           {map[string]string{settings: hookOf(`{"command": "play .claude/hooks/done"}`), "shop/.claude/hooks/done": "\x00\x01 maps"}, ""},
		"more settings of the organization": {map[string]string{"managed/managed-settings.d/a.json": hookOf(`{"command": "echo maps"}`)}, "shop:maps"},
		"a rule file":                       {map[string]string{"shop/.claude/rules/sea/maps.md": "@../../skills/maps/SKILL.md"}, "shop:maps"},
		"an import of an import": {map[string]string{
			"shop/CLAUDE.md": "See @docs/agents.md.", "shop/docs/agents.md": "- @../.claude/skills/maps/reference.md",
		}, "shop:maps"},
		"an import from home":       {map[string]string{"shop/CLAUDE.md": "@~/notes/sea.md", "notes/sea.md": "@~/.claude/skills/boats/SKILL.md"}, "shop:boats user:boats"},
		"a subagent with odd lines": {map[string]string{"shop/.claude/agents/pilot.md": "---\nname: pilot\ndescription: Example: <example>user: go\nskills:\n  - maps\n  - \"tide-tables\"\nmodel: x\n---\n"}, "shop:maps shop:tide-tables"},
		"two files that name each other": {map[string]string{
			settings: hookOf(`{"command": "sh a.sh"}`), "shop/a.sh": "sh b.sh", "shop/b.sh": "sh a.sh # maps",
		}, "shop:maps"},
		"a subagent":          {map[string]string{"shop/.claude/agents/sea/pilot.md": "---\nname: pilot\nskills:\n  - maps\n---\nboats\n"}, "shop:maps"},
		"a subagent in words": {map[string]string{".claude/agents/pilot.md": "---\nname: pilot\nskills: maps, boats\n---\n"}, "shop:boats shop:maps user:boats"},
		"hook of a subagent":  {map[string]string{"shop/.claude/agents/pilot.md": "---\nname: pilot\nhooks:\n  Stop:\n    - hooks:\n        - type: command\n          command: echo maps\n---\n"}, "shop:maps"},
		"an import of a file": {map[string]string{"shop/CLAUDE.md": "Use maps.\n@.claude/skills/boats/SKILL.md\n"}, "shop:boats user:boats"},
		"a server":            {map[string]string{settings: hookOf(`{"type": "mcp_tool", "server": "notes", "tool": "add"}`)}, "user:notes"},
		"a guard":             {map[string]string{settings: `{"hooks": {"PreToolUse": [{"matcher": "mcp__notes__.*|maps", "hooks": [{"command": "exit 2"}]}]}}`}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "my home")
			files := map[string]string{
				".claude/skills/boats/SKILL.md": skill("boats", "maps"), ".claude.json": `{"mcpServers": {"notes": {"command": "npx"}}}`,
				".agents/skills/maps/SKILL.md": skill("maps", "of Codex"), "quay/README.md": "x",
			}
			for _, name := range []string{"boats", "maps", "tide-tables"} {
				files["shop/.claude/skills/"+name+"/SKILL.md"] = skill(name, "x")
			}
			maps.Copy(files, tt.files)
			writeTree(t, root, files)
			places := placesIn(root)
			places.ClaudeManaged = filepath.Join(root, "managed", "managed-settings.json")
			setup := Read(places, []string{filepath.Join(root, "shop")}, filepath.Join(root, "quay"), filepath.Join(root, "shop"))
			require.Len(t, setup.Items, 6)
			var got []string
			for i := range setup.Items {
				if item := &setup.Items[i]; setup.LoadsUnseen(item) {
					assert.Equal(t, agentlog.ClaudeCode, item.Agent)
					where := "user"
					if item.Project != "" {
						where = filepath.Base(item.Project)
					}
					got = append(got, where+":"+item.Name)
				}
			}
			slices.Sort(got)
			assert.Equal(t, tt.want, strings.Join(got, " "))
		})
	}
}

func TestSetup_LoadsPlugin(t *testing.T) {
	for command, want := range map[string]bool{"echo Use draw-kit:icons": true, "echo Use draw-kit:other": false, "echo icons": false,
		"cat ~/.claude/plugins/cache/shop/draw-kit/1.0/skills/icons/SKILL.md": true, "cat ~/.claude/skills/icons/SKILL.md": false} {
		root := t.TempDir()
		writeTree(t, root, map[string]string{
			".claude/settings.json":                                             `{"enabledPlugins": {"draw-kit@shop": true}}`,
			".claude/plugins/installed_plugins.json":                            fmt.Sprintf(`{"plugins": {"draw-kit@shop": [{"installPath": %q}]}}`, filepath.Join(root, "kit")),
			".claude/plugins/marketplaces/shop/.claude-plugin/marketplace.json": `{"plugins": [{"name": "draw-kit"}]}`,
			"kit/.claude-plugin/plugin.json":                                    `{"name": "draw-kit"}`,
			"kit/skills/icons/SKILL.md":                                         skill("icons", "x"),
			"shop/.claude/settings.json":                                        hookOf(fmt.Sprintf(`{"command": %q}`, command)),
		})
		setup := Read(placesIn(root), []string{filepath.Join(root, "shop")})
		require.Len(t, setup.Plugins, 1)
		assert.Equal(t, want, setup.Plugins[0].WorksUnseen, command)
	}
}

// A linked folder, a name of the folder that the skill does not have, a path with a space, and another home.
func TestSetup_LoadsUnseenElsewhere(t *testing.T) {
	root := t.TempDir()
	config, shop := filepath.Join(root, "config", "claude"), filepath.Join(root, "my shop")
	writeTree(t, root, map[string]string{
		"config/claude/skills/boats/SKILL.md": skill("boats", "x"), "config/claude/skills/maps/SKILL.md": skill("maps", "x"),
		"config/claude/skills/sea/SKILL.md": skill("tide-tables", "x"), "config/claude/skills/pots/SKILL.md": skill("pots", "x"),
		"config/claude/settings.json":   hookOf(`{"command": "sh $HOME/tools/prompt.sh"}`),
		"tools/prompt.sh":               "cat skills/sea/SKILL.md",
		"dotfiles/agents/pilot.md":      "---\nskills: [boats]\n---\n",
		"my shop/.claude/settings.json": hookOf(fmt.Sprintf(`{"command": %q}`, shop+"/tools/x.sh")),
		"my shop/tools/x.sh":            "echo maps",
	})
	require.NoError(t, os.Symlink(filepath.Join(root, "dotfiles", "agents"), filepath.Join(config, "agents")))
	setup := Read(&Places{Home: root, ClaudeFolder: config + "/"}, nil, shop)
	var got []string
	for i := range setup.Items {
		if setup.LoadsUnseen(&setup.Items[i]) {
			got = append(got, setup.Items[i].Name)
		}
	}
	assert.ElementsMatch(t, []string{"boats", "maps", "tide-tables"}, got)
}

// Too much to read ends soon, and then each skill can be in use.
func TestSetup_LoadsTooMuch(t *testing.T) {
	var names strings.Builder
	for i := range 40_000 {
		fmt.Fprintf(&names, "a%d.b c%d.js;", i, i)
	}
	hundreds := map[string]string{"p.js": "say('done')"}
	for i := range 500 {
		hundreds[fmt.Sprintf("%d.js", i)] = "x()"
	}
	for name, tt := range map[string]struct {
		files map[string]string
		want  bool
	}{
		"hundreds of files":  {hundreds, true},
		"a small one":        {map[string]string{"p.js": "say('done')"}, false},
		"one huge file":      {map[string]string{"p.js": strings.Repeat("x();\n", 300_000)}, true},
		"thousands of names": {map[string]string{"p.js": names.String()}, true},
	} {
		t.Run(name, func(t *testing.T) {
			root, files := t.TempDir(), map[string]string{
				".claude/skills/boats/SKILL.md": skill("boats", "x"), ".claude/settings.json": hookOf(`{"command": "node ~/.claude/hooks/p.js"}`),
			}
			for file, text := range tt.files {
				files[".claude/hooks/"+file] = text
			}
			projects := make([]string, 0, 30)
			for i := range 30 {
				files[fmt.Sprintf("p%d/CLAUDE.md", i)] = strings.Repeat("Look at .claude/skills/maps/SKILL.md first.\n", 400)
				projects = append(projects, filepath.Join(root, fmt.Sprintf("p%d", i)))
			}
			for i := range 300 { // Logs beside a hook are no programs.
				files[fmt.Sprintf(".claude/hooks/%d.log", i)] = "boats"
			}
			writeTree(t, root, files)
			start := time.Now()
			setup := Read(placesIn(root), projects)
			read := time.Since(start)
			require.Len(t, setup.Items, 1)
			for range 100 {
				assert.Equal(t, tt.want, setup.LoadsUnseen(&setup.Items[0]))
			}
			// Not a number of seconds: the race detector makes all of this much slower.
			assert.Less(t, time.Since(start)-read, read, "a look must not search all texts again")
		})
	}
}
