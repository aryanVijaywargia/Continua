package answers

import (
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
)

// Origin says who added an MCP server, as in the contract. It is "" when nobody knows.
type Origin string

// The origins.
const (
	FromUser     Origin = "user"
	FromProject  Origin = "project"
	FromPlugin   Origin = "plugin"
	FromProvider Origin = "provider"
)

// appServers are the servers that the Claude apps and Claude Code bring themselves.
var appServers = []string{
	"Claude_Browser", "Claude_Preview", "Claude_in_Chrome", "ccd_session", "claude-code-remote", "claude-in-chrome", "computer-use", "ide", "mcp-registry",
	"scheduled-tasks",
}

// ServerOrigins reads the setup of the user and of these projects one time, and returns what says who
// added a server of a history.
func ServerOrigins(scope *SetupScope) func(name string) Origin {
	folders := make([]string, 0, len(scope.Projects))
	for i := range scope.Projects {
		folders = append(folders, scope.Projects[i].Path)
	}
	items := agentsetup.ReadItems(scope.Places, folders).Items
	return func(name string) Origin {
		switch {
		case connector.MatchString(name), strings.HasPrefix(name, "claude_ai_"), strings.HasPrefix(name, "codex_apps__"):
			return FromProvider
		case strings.HasPrefix(name, "plugin_"):
			return FromPlugin
		}
		origin := Origin("")
		for i := range items {
			item := &items[i]
			if !item.Is(agentlog.ClaudeCode, agentlog.MCPServer, name) && !item.Is(agentlog.Codex, agentlog.MCPServer, name) {
				continue
			}
			if item.Project == "" {
				return FromUser
			}
			origin = FromProject
		}
		if origin == "" && slices.Contains(appServers, name) {
			return FromProvider
		}
		return origin
	}
}
