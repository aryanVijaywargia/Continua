package answers

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/internal/coding"
)

func TestServerOrigins(t *testing.T) {
	s := newMadeUpSetup(t)
	s.write(t, ".claude.json", `{"mcpServers": {"my notes": {"command": "npx"}, "computer-use": {"command": "npx"}, "both": {"command": "npx"}},
		"projects": {"/gone/shop": {"mcpServers": {"old-shop": {"command": "npx"}, "my__db": {"command": "npx"}}}}}`)
	s.write(t, ".codex/config.toml", "[mcp_servers.tide-table]\ncommand = \"npx\"\n[mcp_servers.screen]\ncommand = \"/Applications/ChatGPT.app/Contents/screen\"\n"+
		"[mcp_servers.mouse]\ncommand = \"/me/Codex Computer Use.app/Contents/mouse\"\n[mcp_servers.camera]\ncommand = \"/Applications/ChatGPT.app/camera\"\n"+
		"[mcp_servers.other]\ncommand = \"/Applications/Claude Usage.app/other\"\n")
	s.write(t, "desktop.json", `{"mcpServers": {"my-wiki": {"command": "npx", "env": {"KEY": "secret"}}, "odd": 7}}`)
	s.places.ClaudeDesktop = filepath.Join(filepath.Dir(s.places.ClaudeState), "desktop.json")
	s.write(t, "harbor/.mcp.json", `{"mcpServers": {"harbor-db": {"command": "npx"}, "camera": {"command": "npx"}, "both": {"command": "npx"}}}`)
	originOf := ServerOrigins(&SetupScope{
		Places:   &s.places,
		Projects: []coding.Repository{{ID: "1", Path: s.project}},
	})
	for name, want := range map[string]Origin{
		"my_notes": FromUser, "computer-use": FromUser, "both": FromUser, "tide_table": FromUser,
		"harbor-db": FromProject, "old-shop": FromProject, "my": FromProject, "codex_apps": FromProvider, "plugin_design_figma": FromPlugin,
		"claude_ai_Gmail": FromProvider, "codex_apps__github": FromProvider, "ide": FromProvider,
		"12345678-1234-1234-1234-123456789abc": FromProvider, "gone": "",
		"screen": FromProvider, "camera": FromProject, "mouse": FromProvider, "other": FromUser, "my-wiki": FromUser, "odd": FromUser,
		"ccd_directory": FromProvider, "codex_tui": FromProvider, "t3-code": FromOtherApp, "t3_code_direct": FromOtherApp, "t3_codes": "",
	} {
		assert.Equal(t, want, originOf(name), name)
	}
}
