package agentsetup

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	}
}

func placesIn(root string) *Places {
	return &Places{
		ClaudeFolder: filepath.Join(root, ".claude"), ClaudeState: filepath.Join(root, ".claude.json"),
		CodexFolder: filepath.Join(root, ".codex"), SharedSkills: filepath.Join(root, ".agents", "skills"),
	}
}

func skill(name, about string) string {
	return "---\nname: " + name + "\ndescription: " + about + "\n---\nDo it.\n"
}

// Each agent changes the name of a server in another way for the names of its tools.
func TestItem_Is(t *testing.T) {
	for _, agent := range []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex} {
		server := Item{Agent: agent, Kind: agentlog.MCPServer, Name: "my-tracker.2"}
		assert.True(t, server.Is(agent, agentlog.MCPServer, "my-tracker_2"))
		assert.Equal(t, agent == agentlog.Codex, server.Is(agent, agentlog.MCPServer, "my_tracker_2"))
		lint := Item{Agent: agent, Kind: agentlog.Skill, Name: "my-lint"}
		assert.False(t, lint.Is(agent, agentlog.Skill, "my_lint"))
	}
}

func TestRead_Items(t *testing.T) {
	root := t.TempDir()
	shop := filepath.Join(root, "shop")
	writeTree(t, root, map[string]string{
		".claude/settings.json":             `{"skillOverrides": {"hidden": "user-invocable-only", "both": "off"}, "deniedMcpServers": [{"serverName": "denied"}]}`,
		".claude/skills/pdf/SKILL.md":       skill("pdf", "Reads forms"),
		".claude/skills/hidden/SKILL.md":    "no front matter",
		".claude/skills/folder/SKILL.md":    skill("another", "x"),
		".claude/skills/README.md":          "x",
		".claude.json":                      fmt.Sprintf(`{"mcpServers": {"tracker": {"command": "npx", "args": ["tracker"]}, "track 2": {"command": "npx", "args": ["tracker"]}, "denied": {"url": "https://a"}, "db": {"command": "/gone/db"}, "shared": {"command": "x"}}, "projects": {%q: {"mcpServers": {"local": {"command": "y"}}, "disabledMcpServers": ["web"]}}}`, shop),
		".codex/config.toml":                "[mcp_servers.tracker]\ncommand = \"npx\"\n[mcp_servers.old]\nurl = \"https://x\"\nenabled = false\n[[skills.config]]\nname = \"lint\"\nenabled = false\n",
		".codex/skills/.system/a/SKILL.md":  skill("a", "x"),
		".agents/skills/lint/SKILL.md":      skill("lint", "x"),
		"shop/.agents/skills/ship/SKILL.md": skill("ship", "x"),
		"shop/.codex/config.toml":           "[mcp_servers.here]\ncommand = \"z\"\n",
		"shop/.mcp.json":                    `{"mcpServers": {"web": {"command": "w"}, "shared": {"command": "x"}, "off": {"command": "o"}}}`,
		"shop/.claude/settings.json":        `{"disabledMcpjsonServers": ["off"], "skillOverrides": {"both": "on"}}`,
		"shop/.claude/skills/both/SKILL.md": skill("both", "x"),
	})
	setup := Read(placesIn(root), []string{shop})
	got := make([]string, 0, len(setup.Items))
	for i := range setup.Items {
		item := &setup.Items[i]
		how := string(item.ByHand)
		if item.Off != nil {
			how = string(item.Off.Form)
			if err := item.Off.Try(); !item.IsOff || err != nil && !errors.Is(err, ErrAlready) {
				require.NoError(t, err, item.Name)
			}
		}
		project := ""
		if item.Project != "" {
			project = " in " + filepath.Base(item.Project)
		}
		got = append(got, fmt.Sprintf("%s %s %s%s off=%t %s%s", item.Agent, item.Kind, item.Name, project, item.IsOff, how, item.Missing))
	}
	assert.Equal(t, []string{
		"claude_code mcp_server db off=false add_element/gone/db",
		"claude_code mcp_server denied off=true add_element",
		"claude_code mcp_server shared off=false mcp_menu",
		"claude_code mcp_server track 2 off=false add_element",
		"claude_code mcp_server tracker off=false add_element",
		"claude_code skill another off=false skills_menu",
		"claude_code skill hidden off=true set_member",
		"claude_code skill pdf off=false set_member",
		"claude_code mcp_server local in shop off=false mcp_menu",
		"claude_code mcp_server off in shop off=true add_element",
		"claude_code mcp_server shared in shop off=false add_element",
		"claude_code mcp_server web in shop off=true add_element",
		"claude_code skill both in shop off=false set_member",
		"codex mcp_server old off=true stop_server",
		"codex mcp_server tracker off=false stop_server",
		"codex skill lint off=true drop_skill",
		"codex mcp_server here in shop off=false file",
		"codex skill ship in shop off=false drop_skill",
	}, got)
	doubles := setup.Doubles()
	require.Len(t, doubles, 1)
	assert.Equal(t, []string{"track 2", "tracker"}, []string{doubles[0].Kept.Name, doubles[0].Second.Name})
	assert.True(t, doubles[0].Kept.Is(agentlog.ClaudeCode, agentlog.MCPServer, "track_2"), "as in the name of a tool")
	assert.Equal(t, len("pdfReads forms"), setup.Items[7].Bytes)

	// Each switch shows in the next look.
	for i := range setup.Items {
		if item := &setup.Items[i]; item.Off != nil && !item.IsOff {
			require.NoError(t, item.Off.Apply(), item.Name)
		}
	}
	after := Read(placesIn(root), []string{shop})
	for i := range after.Items {
		assert.Equal(t, after.Items[i].Off != nil || after.Items[i].IsOff, after.Items[i].IsOff, after.Items[i].Name)
	}
	none := Read(placesIn(t.TempDir()), []string{t.TempDir()})
	assert.Empty(t, none.Items)
	assert.Empty(t, none.Rules)
}

func TestRead_Rules(t *testing.T) {
	root := t.TempDir()
	shop := filepath.Join(root, "shop")
	writeTree(t, shop, map[string]string{
		"AGENTS.md": "# Rules\n\n- Always run the unit tests before you commit something.\n- Short one.\n- Short one.\n" +
			"- “Look” at `docs/plan.md` first.\n- Look at `docs/never.md` first.\n- We deleted `docs/plan.md`.\n",
		"CLAUDE.md": "@AGENTS.md\n\n- Always run the *unit tests* before you commit something!\n" +
			"- Start it with `make serve`, and check with `make lint`.\n- Build with `pnpm run build`\n  and look at the result.\n- Try `pnpm run test`.\n- Use `cd web && npm run gone`.\n" +
			"```\n- Always run the unit tests before you commit something.\n```\n<!-- TOOL:START -->\n- Run `make gone`.\n<!-- TOOL:END -->\n- Run `make also-gone PORT=1`.\n",
		"Makefile":     "PORT := 1\nlint test:\n\techo\n",
		"package.json": `{"scripts": {"test": "x"}}`,
		"docs/plan.md": "x",
	})
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", shop, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "a")
	require.NoError(t, os.RemoveAll(filepath.Join(shop, "docs")))
	setup := Read(placesIn(root), []string{shop})
	got := make([]string, 0, len(setup.Rules))
	for _, rule := range setup.Rules {
		require.NotNil(t, rule.Off, rule.Text)
		same := ""
		if rule.SameAs != "" {
			same = fmt.Sprintf(" same as %s:%d", filepath.Base(rule.SameAs), rule.SameAsLine)
		}
		got = append(got, fmt.Sprintf("%s %s:%d %s%s", rule.Agent, filepath.Base(rule.File), rule.Line, rule.Gone, same))
	}
	assert.Equal(t, []string{
		"codex AGENTS.md:6 docs/plan.md",
		"claude_code CLAUDE.md:3  same as AGENTS.md:3",
		"claude_code CLAUDE.md:4 make serve",
		"claude_code CLAUDE.md:5 pnpm run build",
		"claude_code CLAUDE.md:15 make also-gone",
	}, got)
	before := textOf(t, filepath.Join(shop, "CLAUDE.md"))
	for i := range setup.Rules {
		require.NoError(t, setup.Rules[i].Off.Try())
	}
	last := setup.Rules[3].Off
	require.NoError(t, last.Apply())
	assert.NotContains(t, textOf(t, last.File), "look at the result")
	require.NoError(t, last.Undo())
	assert.Equal(t, before, textOf(t, last.File))
}

// A file that Claude Code does not read beside the other one makes no double.
func TestRead_RulesOfTwoAgents(t *testing.T) {
	const rule = "- Always run the unit tests before you commit something.\n"
	for name, tt := range map[string]struct {
		files map[string]string
		want  int
	}{
		"for two agents": {map[string]string{"AGENTS.md": rule, "CLAUDE.md": rule}, 0},
		"imported":       {map[string]string{"AGENTS.md": rule, ".claude/CLAUDE.md": "See @../AGENTS.md\n" + rule}, 1},
		"two of one":     {map[string]string{"CLAUDE.md": rule, "CLAUDE.local.md": rule}, 1},
		"two times":      {map[string]string{"CLAUDE.md": rule + "\n## Later\n\n" + rule}, 1},
	} {
		root := t.TempDir()
		writeTree(t, root, tt.files)
		assert.Len(t, Read(placesIn(filepath.Join(root, "home")), []string{root}).Rules, tt.want, name)
	}
	root := t.TempDir()
	writeTree(t, root, map[string]string{"AGENTS.md": rule})
	require.NoError(t, os.Symlink("AGENTS.md", filepath.Join(root, "CLAUDE.md")))
	assert.Empty(t, Read(placesIn(root), []string{root}).Rules, "one file with two names")
}

// Each of these has two rules with the same words, or with words that only look the same.
func TestRead_Doubles(t *testing.T) {
	const rule = "- Run all tests and the linter before each commit.\n"
	for name, tt := range map[string]struct {
		text string
		// left is the file without the double, or "" when there is none.
		left string
	}{
		"text below, after an empty line":   {"- Ask me before you change the public API.\n\n  Only for the server.\n\n- Tabs.\n- Ask me before you change the public API.\n\n  Only for the web.\n", ""},
		"the same text below":               {"- Ask me before you change the public API.\n\n  Only for the server.\n\n- Tabs.\n- Ask me before you change the public API.\n\n  Only for the server.\n\nThe end.\n", "- Ask me before you change the public API.\n\n  Only for the server.\n\n- Tabs.\n\nThe end.\n"},
		"a line that goes on":               {"- After a change of the API always\nupdate the docs.\n- After a change of the API always\nrun make generate.\n", ""},
		"code below":                        {rule + "\n      make lint\n\n" + rule + "\n      make lint-web\n", ""},
		"under other headings":              {"## Server\n\n" + rule + "\n## Web\n\n" + rule, ""},
		"under other lines":                 {"In the server:\n\n" + rule + "\n**In the web app**\n\n" + rule, ""},
		"under other underlined headings":   {"Server\n------\n\n" + rule + "\nWeb\n---\n\n" + rule, ""},
		"below other points":                {"- In the server:\n  " + rule + "- In the web app:\n  " + rule, ""},
		"under text of two lines":           {"When you work on the web app, do\nall of these:\n\n" + rule + "\nWhen you work on the server, do\nall of these:\n\n" + rule, ""},
		"under text in one rule":            {"- Before a pull request\n\n  In the web app:\n\n  " + rule + "\n  In the server:\n\n  " + rule, ""},
		"under quotes":                      {"> In the web app\n\n" + rule + "\n> In the server\n\n" + rule, ""},
		"under labels":                      {"- **Web**\n" + rule + "- **Server**\n" + rule, ""},
		"about the table below it":          {rule + "\n| a |\n|---|\n\n" + rule + "\n| b |\n|---|\n", ""},
		"parts of two rules":                {"- Before a push do this\n  " + rule + "- Tabs.\n- Before a push do this\n  " + rule + "  - Lint.\n", ""},
		"two times in one rule":             {"- Before a push do this\n  " + rule + "  " + rule + "- Tabs.\n", "- Before a push do this\n  " + rule + "- Tabs.\n"},
		"first for all, then for one thing": {rule + "\n## Web\n\n" + rule, rule + "\n## Web\n\n"},
		"under one heading":                 {"## Web\n\n" + rule + "- Tabs.\n" + rule, "## Web\n\n" + rule + "- Tabs.\n"},
		"names that differ in one letter":   {"- Always start the server with `run_dev` and look at it.\n- Always start the server with `rundev` and look at it.\n", ""},
		"under other titles":                {"# Python\n\n" + rule + "\n# Go\n\n" + rule, ""},
		"a step of a procedure":             {"1. Run `make test` and check that all tests pass.\n2. Bump the version.\n3. Run `make test` and check that all tests pass.\n", ""},
		"about the code below it":           {"- Run the checks of this project like this:\n```\nnpm test\n```\n- Run the checks of this project like this:\n```\ncargo test\n```\n", ""},
		"under other text":                  {"When you work in web, do this\n\n" + rule + "\nWhen you work in api, do this\n\n" + rule, ""},
		"names that differ in a dot":        {"- Never read the file `.env` in this repository.\n- Never read the file `env` in this repository.\n", ""},
		"in a comment":                      {"<!-- The old rules:\n" + rule + "-->\n" + rule, ""},
		"code in a longer block":            {"````\n```\n" + rule + "```\n" + rule + "````\n" + rule, ""},
		"indented code":                     {"Such as\n\n    " + rule + "\nText\n\n" + rule, ""},
		"in a block of code":                {rule + "```\n" + rule + "```\n", ""},
		"no UTF-8":                          {rule + "- caf\xe9\n" + rule, ""},
		"with Windows lines":                {"- Ask me before you change the public API.\r\n- Tabs.\r\n- Ask me before you change the public API.\r\n", "- Ask me before you change the public API.\r\n- Tabs.\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, map[string]string{"CLAUDE.md": tt.text})
			rules := Read(placesIn(filepath.Join(root, "home")), []string{root}).Rules
			if tt.left == "" {
				assert.Empty(t, rules)
				return
			}
			require.Len(t, rules, 1)
			require.NoError(t, rules[0].Off.Apply())
			assert.Equal(t, tt.left, textOf(t, filepath.Join(root, "CLAUDE.md")))
			require.NoError(t, rules[0].Off.Undo())
			assert.Equal(t, tt.text, textOf(t, filepath.Join(root, "CLAUDE.md")))
		})
	}
}

// A rule whose place is not clear has no switch, and does not stop the others.
func TestRead_UnclearPlace(t *testing.T) {
	root := t.TempDir()
	const rule = "\n- Run all tests and the linter before each commit.\n\n"
	writeTree(t, root, map[string]string{"CLAUDE.md": rule + "Text\n" + rule + "Text\n" + rule + "Text\n"})
	rules := Read(placesIn(filepath.Join(root, "home")), []string{root}).Rules
	require.Len(t, rules, 2)
	assert.Nil(t, rules[0].Off)
	assert.Nil(t, rules[1].Off)
}

// The folder .claude can be a project of its own, when an agent worked in it.
func TestRead_ProjectInAProject(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"shop/.claude/CLAUDE.md": "- Run the tests before each commit, always.\n- Write short names.\n- Run the tests before each commit, always.\n",
	})
	shop := filepath.Join(root, "shop")
	assert.Len(t, Read(placesIn(root), []string{shop}).Rules, 1)
	assert.Len(t, Read(placesIn(root), []string{shop, filepath.Join(shop, ".claude")}).Rules, 1)
}

func TestRead_NotGone(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"CLAUDE.md": "- Start it with `npm run dev` in the folder `web`.\n- In `api`, `make migrate` brings the database up to date.\n- `bun run index.ts`\n- `yarn run jest`\n- `npm run env`\n" +
			"- Start `make DEBUG=1 test` or `make bin/app`.\n- Look at `src/index.ts`.\n- `make dist`\n- Commands:\n  - `npm run vanished`\n  - `npm run dev`\n\n## Deprecated\n\n- `npm run lost`\n",
		"package.json": `{"scripts": {"test": "x"}}`, "web/package.json": `{"scripts": {"dev": "x"}}`, "web/src/index.ts": "x",
		"Makefile": "test bin/app:\n\techo\n", "api/Makefile": "migrate:\n\techo\n", "dist/a": "x",
	})
	assert.Empty(t, Read(placesIn(root), []string{root}).Rules, "without Git nothing is known")
	out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput()
	require.NoError(t, err, string(out))
	rules := Read(placesIn(root), []string{root}).Rules
	require.Len(t, rules, 1)
	assert.Equal(t, "npm run vanished", rules[0].Gone)
	assert.Equal(t, 10, rules[0].Line)
	writeTree(t, root, map[string]string{".gitmodules": "x"})
	assert.Empty(t, Read(placesIn(root), []string{root}).Rules, "another repository can have it")
}

// With another account, another variable or in a project that has only one of them, it is no double.
func TestRead_ServersThatDiffer(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		".claude.json": `{"mcpServers": {
			"home": {"command": "npx", "args": ["git"], "env": {"TOKEN": "a"}}, "work": {"command": "npx", "args": ["git"], "env": {"TOKEN": "b"}},
			"one": {"type": "http", "url": "https://x", "headers": {"Authorization": "a"}}, "two": {"type": "http", "url": "https://x", "headers": {"Authorization": "b"}},
			"notes": {"command": "notes"}, "notes-2": {"type": "stdio", "command": "notes"},
			"odd": 3, "odd-2": {"command": 3}, "map": {"command": "map"}, "map-2": {"command": "map"}},
			"projects": {"/x": {"disabledMcpServers": ["map"]}}}`,
		".codex/config.toml": "[mcp_servers.dev]\ncommand = \"db\"\n[mcp_servers.dev.env]\nURL = \"dev\"\n[mcp_servers.prod]\ncommand = \"db\"\n[mcp_servers.prod.env]\nURL = \"prod\"\n",
	})
	doubles := Read(placesIn(root), nil).Doubles()
	require.Len(t, doubles, 1)
	assert.Equal(t, []string{"notes", "notes-2"}, []string{doubles[0].Kept.Name, doubles[0].Second.Name})
}

// A server of a project starts only when the user allowed it and no setting stops it.
func TestRead_DoublesInProject(t *testing.T) {
	const two = `{"mcpServers": {"a": {"command": "x"}, "b": {"command": "x"}}}`
	for name, tt := range map[string]struct {
		settings, user string
		want           int
	}{
		"both allowed":            {`{"enabledMcpjsonServers": ["a", "b"]}`, `{}`, 1},
		"all allowed":             {`{"enableAllProjectMcpServers": true}`, `{}`, 1},
		"one allowed":             {`{"enabledMcpjsonServers": ["b"]}`, `{}`, 0},
		"not allowed":             {`{}`, `{}`, 0},
		"one denied":              {`{"enableAllProjectMcpServers": true, "deniedMcpServers": [{"serverName": "a"}]}`, `{}`, 0},
		"another one of the user": {`{"enableAllProjectMcpServers": true}`, `{"mcpServers": {"a": {"command": "y"}, "c": {"command": "z"}, "d": {"command": "z"}}}`, 1},
		"one of the user":         {`{"enabledMcpjsonServers": ["b"], "deniedMcpServers": [{"serverName": "mine"}]}`, `{"mcpServers": {"mine": {"command": "x"}}}`, 0},
	} {
		root := t.TempDir()
		writeTree(t, root, map[string]string{".claude.json": tt.user, "shop/.mcp.json": two, "shop/.claude/settings.json": tt.settings})
		assert.Len(t, Read(placesIn(root), []string{filepath.Join(root, "shop")}).Doubles(), tt.want, name)
	}
}

// A build makes an ignored file again, also when Git had it once.
func TestRead_IgnoredFile(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"CLAUDE.md": "- Open `dist/index.html` after the build.\n- Read `docs/plan.md` first.\n", "dist/index.html": "x", "docs/plan.md": "x"})
	git := func(args ...string) {
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "a")
	require.NoError(t, os.RemoveAll(filepath.Join(root, "dist")))
	require.NoError(t, os.RemoveAll(filepath.Join(root, "docs")))
	writeTree(t, root, map[string]string{".gitignore": "dist/\n"})
	rules := Read(placesIn(root), []string{root}).Rules
	require.Len(t, rules, 1)
	assert.Equal(t, "docs/plan.md", rules[0].Gone)
}

// Git can know files that are not on the disk, and a folder can have a repository of its own.
func TestRead_PartOfARepository(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"CLAUDE.md":      "- Start `make serve`.\n- Look at `server/main.go`.\n- `make build`, `make lint`\n- `make api`\n",
		"web/a.txt":      "x",
		"server/main.go": "x", "server/Makefile": "serve:\n\techo\n", "Makefile": "build \\\nlint: x\n\techo\n",
		".gitignore": "api/\n", "api/Makefile": "api:\n\techo\n",
	})
	git := func(args ...string) {
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "a")
	assert.Empty(t, Read(placesIn(root), []string{root}).Rules)
	git("sparse-checkout", "set", "web")
	require.NoFileExists(t, filepath.Join(root, "server", "main.go"))
	assert.Empty(t, Read(placesIn(root), []string{root}).Rules)
}

func TestRead_Plugins(t *testing.T) {
	root := t.TempDir()
	at := func(name string) string { return filepath.Join(root, "cache", name) }
	writeTree(t, root, map[string]string{
		".claude/settings.json": `{"enabledPlugins": {"kit@shop": true, "off@shop": false, "pinned@shop": ["1.0"]}}`,
		".claude/plugins/installed_plugins.json": fmt.Sprintf(`{"plugins": {"kit@shop": [{"installPath": %q}], "off@shop": {"installPath": %q}, "pinned@shop": [{"installPath": %q}],
			"hooked@shop": [{"installPath": %q}], "offered@shop": [{"installPath": %q}], "missing@shop": [{"installPath": %q}], "empty@shop": []}}`,
			at("kit"), at("off"), at("pinned"), at("hooked"), at("offered"), at("missing")),
		".claude/plugins/marketplaces/shop/.claude-plugin/marketplace.json": `{"plugins": [{"name": "kit", "hooks": {}}, {"name": "off"}, {"name": "pinned"}, {"name": "offered", "lspServers": {"go": {}}}]}`,
		"cache/kit/.claude-plugin/plugin.json":                              `{"name": "draw-kit"}`,
		"cache/kit/skills/icons/SKILL.md":                                   skill("icons", "x"),
		"cache/kit/commands/poster.md":                                      "x",
		"cache/kit/commands/old/sign.md":                                    "x",
		"cache/off/.claude-plugin/plugin.json":                              `{"name": "off"}`,
		"cache/pinned/.claude-plugin/plugin.json":                           `{"name": "pinned", "author": {"name": "x"}}`,
		"cache/offered/README.md":                                           "x",
		"cache/hooked/.claude-plugin/plugin.json":                           `{"name": "hooked", "hooks": "./my-hooks.json"}`,
	})
	setup := Read(placesIn(root), nil)
	got := map[string]string{}
	for i := range setup.Plugins {
		p := &setup.Plugins[i]
		got[p.Key] = fmt.Sprintf("%s off=%t change=%t unseen=%t", p.Name, p.IsOff, p.Off != nil, p.WorksUnseen)
	}
	assert.Equal(t, map[string]string{
		"kit@shop":     "draw-kit off=false change=true unseen=false",
		"off@shop":     "off off=true change=false unseen=false",
		"pinned@shop":  "pinned off=false change=false unseen=false",
		"hooked@shop":  "hooked off=false change=false unseen=true",
		"offered@shop": "offered off=false change=false unseen=true",
		"missing@shop": "missing off=false change=false unseen=true",
		"empty@shop":   "empty off=false change=false unseen=true",
	}, got)
	kit := setup.PluginOf(agentlog.Skill, "draw-kit:icons")
	require.NotNil(t, kit)
	assert.Same(t, kit, setup.PluginOf(agentlog.MCPServer, "plugin_draw-kit_board"))
	for name, want := range map[string]bool{"draw-kit:icons": true, "icons": true, "poster": true, "old:sign": true, "draw-kit:other": true, "other": false, "kit:icons": false} {
		assert.Equal(t, want, kit.Has(agentlog.Skill, name), name)
	}
	assert.Nil(t, setup.PluginOf(agentlog.Skill, "app-skills:pdf"))
	assert.Nil(t, setup.PluginOf(agentlog.Skill, "icons"))
}

// Which plugins do something that no history shows, or are on in a project.
func TestRead_PluginsThatStay(t *testing.T) {
	const (
		manifest  = "cache/a/.claude-plugin/plugin.json"
		needsIt   = "cache/b/.claude-plugin/plugin.json"
		markets   = ".claude/plugins/known_marketplaces.json"
		market    = ".claude/plugins/marketplaces/shop/.claude-plugin/marketplace.json"
		inProject = "shop/.claude/settings.json"
		userFile  = ".claude/settings.json"
	)
	for name, tt := range map[string]struct {
		files              map[string]string
		unseen, off, isOff bool
	}{
		"nothing else":             {nil, false, true, false},
		"a program":                {map[string]string{"cache/a/bin/tool": "x"}, true, true, false},
		"a theme":                  {map[string]string{"cache/a/themes/dark.json": "{}"}, true, true, false},
		"a monitor":                {map[string]string{manifest: `{"name": "a", "experimental": {"monitors": "./m.json"}}`}, true, true, false},
		"something new":            {map[string]string{manifest: `{"name": "a", "other": "x"}`}, true, true, false},
		"another one needs it":     {map[string]string{needsIt: `{"name": "b", "dependencies": ["a"]}`}, true, true, false},
		"needed, in the long form": {map[string]string{needsIt: `{"name": "b", "dependencies": [{"name": "a", "marketplace": "shop"}]}`}, true, true, false},
		"needed by one that is off": {map[string]string{
			needsIt: `{"name": "b", "dependencies": ["a@shop"]}`, userFile: `{"enabledPlugins": {"a@shop": true, "b@shop": false}}`,
		}, true, true, false},
		"an agent":                 {map[string]string{"cache/a/agents/painter.md": "x"}, true, true, false},
		"nothing says what it has": {map[string]string{market: ""}, true, true, false},
		"a marketplace of claude.ai": {map[string]string{
			market: "", ".claude/plugins/known_marketplaces_claudeai.json": `{"shop": {"installLocation": "ROOT/market"}}`,
			"market/.claude-plugin/marketplace.json": `{"plugins": [{"name": "a"}]}`,
		}, false, true, false},
		"changed in the folder of the user": {map[string]string{
			markets:                                  `{"shop": {"installLocation": "ROOT/market"}}`,
			"market/.claude-plugin/marketplace.json": `{"metadata": {"pluginRoot": "./all"}, "plugins": [{"name": "a", "source": "a"}]}`,
			"market/all/a/hooks/hooks.json":          "{}",
		}, true, true, false},
		"the same in the folder of the user": {map[string]string{
			markets:                                  `{"shop": {"installLocation": "ROOT/market"}}`,
			"market/.claude-plugin/marketplace.json": `{"plugins": [{"name": "a", "source": "./all/a"}]}`,
			"market/all/a/skills/x/SKILL.md":         skill("x", "x"),
		}, false, true, false},
		"gone from the folder of the user": {map[string]string{
			market: `{"plugins": [{"name": "a", "source": "./gone"}]}`,
		}, true, true, false},
		"the organization has it on": {map[string]string{"managed.json": `{"enabledPlugins": {"a@shop": true}}`}, false, false, false},
		"a marketplace in a folder": {map[string]string{
			markets:                                  `{"shop": {"installLocation": "ROOT/market"}}`,
			"market/.claude-plugin/marketplace.json": `{"plugins": [{"name": "a", "hooks": {"Stop": []}}]}`,
		}, true, true, false},
		"a marketplace in a file": {map[string]string{
			markets: `{"shop": {"installLocation": "ROOT/market.json"}}`, "market.json": `{"plugins": [{"name": "a", "hooks": {"Stop": []}}]}`,
		}, true, true, false},
		"a project switches it on": {map[string]string{inProject: `{"enabledPlugins": {"a@shop": true}}`}, false, false, false},
		"only a project has it on": {map[string]string{
			inProject: `{"enabledPlugins": {"a@shop": true}}`, userFile: `{"enabledPlugins": {"a@shop": false}}`,
		}, false, false, false},
		"it is off": {map[string]string{userFile: `{"enabledPlugins": {"a@shop": false}}`}, false, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{
				userFile: `{"enabledPlugins": {"a@shop": true, "b@shop": true}}`,
				manifest: `{"name": "a"}`, needsIt: `{"name": "b"}`, market: `{"plugins": [{"name": "a"}, {"name": "b"}]}`,
				".claude/plugins/installed_plugins.json": `{"plugins": {"a@shop": [{"installPath": "ROOT/cache/a"}], "b@shop": [{"installPath": "ROOT/cache/b"}]}}`,
			}
			maps.Copy(files, tt.files)
			for file, text := range files {
				files[file] = strings.ReplaceAll(text, "ROOT", root)
			}
			writeTree(t, root, files)
			places := placesIn(root)
			places.ClaudeManaged = filepath.Join(root, "managed.json")
			p := Read(places, []string{filepath.Join(root, "shop")}).PluginOf(agentlog.Skill, "a:x")
			require.NotNil(t, p)
			assert.Equal(t, []bool{tt.unseen, tt.off, tt.isOff}, []bool{p.WorksUnseen, p.Off != nil, p.IsOff})
		})
	}
}
