package answers

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/internal/coding"
)

func TestServerOrigins(t *testing.T) {
	s := newMadeUpSetup(t)
	s.write(t, ".claude.json", `{"mcpServers": {"my notes": {"command": "npx"}, "computer-use": {"command": "npx"}, "both": {"command": "npx"}},
		"projects": {"/gone/shop": {"mcpServers": {"old-shop": {"command": "npx"}, "my__db": {"command": "npx"}}}}}`)
	s.write(t, ".codex/config.toml", "[mcp_servers.tide-table]\ncommand = \"npx\"\n")
	s.write(t, "harbor/.mcp.json", `{"mcpServers": {"harbor-db": {"command": "npx"}, "both": {"command": "npx"}}}`)
	originOf := ServerOrigins(&SetupScope{
		Places:   &s.places,
		Projects: []coding.Repository{{ID: "1", Path: s.project}},
	})
	for name, want := range map[string]Origin{
		"my_notes": FromUser, "computer-use": FromUser, "both": FromUser, "tide_table": FromUser,
		"harbor-db": FromProject, "old-shop": FromProject, "my": FromProject, "codex_apps": FromProvider, "plugin_design_figma": FromPlugin,
		"claude_ai_Gmail": FromProvider, "codex_apps__github": FromProvider, "ide": FromProvider,
		"12345678-1234-1234-1234-123456789abc": FromProvider, "gone": "",
	} {
		assert.Equal(t, want, originOf(name), name)
	}
}
