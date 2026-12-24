package agentsetup

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReadBeside(t *testing.T) {
	const hooks = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"a"},{"type":"command","command":"b"}]}]}}`
	project := skillsProject(t, map[string]string{
		".claude/settings.json": hooks,
		".mcp.json":             `{"mcpServers":{"docs":{"command":"docs","env":{"KEY":"ghp_abcdefghijklmnopqrstuvwxyz0123456789"}},"my-db":{"command":"db"},"same":{"command":"one","args":["x"]}}}`,
		".codex/config.toml":    "[mcp_servers.my_db]\ncommand = \"db2\"\n[mcp_servers.logs]\ncommand = \"logs\"\n[mcp_servers.other_name]\ncommand = \"one\"\nargs = [\"x\"]\n",
	})
	home := t.TempDir()
	places := &Places{Home: home, ClaudeFolder: filepath.Join(home, ".claude"), CodexFolder: filepath.Join(home, ".codex")}
	assert.Equal(t, &Beside{
		Hooks: 2, HookFiles: []string{".claude/settings.json"}, ClaudeServers: []string{"docs"}, CodexServers: []string{"logs"},
	}, ReadBeside(places, project))

	for name, text := range map[string]string{
		".codex/hooks.json":  hooks,
		".codex/config.toml": "[[hooks.PreToolUse]]\nmatcher = \"Bash\"\n[[hooks.PreToolUse.hooks]]\ntype = \"command\"\ncommand = \"a\"\n",
	} {
		other := skillsProject(t, map[string]string{".claude/settings.json": hooks, name: text})
		assert.Zero(t, ReadBeside(places, other).Hooks, name)
	}
}
