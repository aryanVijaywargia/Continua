package agentsetup

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Server is an MCP server that a setup file names, on or off.
type Server struct {
	Agent agentlog.Agent
	Name  string
	// InProject is true when it is there for one project only.
	InProject bool
}

// IsNamed is true for the name that a history has for the server. The reader of Claude Code takes the
// names of servers from those of tools, and cuts them at the first two underscores.
func (s *Server) IsNamed(name string) bool {
	item := Item{Agent: s.Agent, Kind: agentlog.MCPServer, Name: s.Name}
	if item.Is(s.Agent, agentlog.MCPServer, name) {
		return true
	}
	first, _, isCut := strings.Cut(ToolName(s.Name), "__")
	return isCut && s.Agent == agentlog.ClaudeCode && first == name
}

// ReadServers finds only the servers, and reads no more than two files for each project. The user's own file
// has also those of folders that are gone, or that are a part of a project.
func ReadServers(places *Places, projects []string) (servers []Server) {
	add := func(agent agentlog.Agent, inProject bool, names []string) {
		for _, name := range names {
			servers = append(servers, Server{Agent: agent, Name: name, InProject: inProject})
		}
	}
	if places.ClaudeFolder != "" {
		type withServers struct{ McpServers map[string]claudeServer }
		var state struct {
			withServers
			Projects map[string]withServers
		}
		_ = json.Unmarshal(textAt(places.ClaudeState), &state) // Without a file there is no server.
		add(agentlog.ClaudeCode, false, sortedKeys(state.McpServers))
		for _, folder := range sortedKeys(state.Projects) {
			add(agentlog.ClaudeCode, true, sortedKeys(state.Projects[folder].McpServers))
		}
		for _, project := range projects {
			var file withServers
			_ = json.Unmarshal(textAt(filepath.Join(project, ".mcp.json")), &file)
			add(agentlog.ClaudeCode, true, sortedKeys(file.McpServers))
		}
	}
	if places.CodexFolder != "" {
		add(agentlog.Codex, false, sortedKeys(codexConfigAt(filepath.Join(places.CodexFolder, "config.toml")).McpServers))
		for _, project := range projects {
			add(agentlog.Codex, true, sortedKeys(codexConfigAt(filepath.Join(project, ".codex", "config.toml")).McpServers))
		}
	}
	return servers
}
