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
	// Program is what starts it, or "" for one with an address.
	Program string
	// InProject is true when it is there for one project only.
	InProject bool
}

// named is a server with nothing but its program. The variables of a server can be keys.
type named struct{ program string }

// UnmarshalJSON takes any form, because one odd server must not hide the others.
func (n *named) UnmarshalJSON(data []byte) error {
	var server struct{ Command string }
	_ = json.Unmarshal(data, &server)
	n.program = server.Command
	return nil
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

// ReadServers finds only the names and the programs of servers, and reads no more than two files for each
// project. The user's own file has also those of folders that are gone, or that are a part of a project.
func ReadServers(places *Places, projects []string) (servers []Server) {
	add := func(inProject bool, all map[string]named) {
		for _, name := range sortedKeys(all) {
			servers = append(servers, Server{Agent: agentlog.ClaudeCode, Name: name, Program: all[name].program, InProject: inProject})
		}
	}
	addCodex := func(inProject bool, folder string) {
		all := codexConfigAt(filepath.Join(folder, "config.toml")).McpServers
		for _, name := range sortedKeys(all) {
			servers = append(servers, Server{Agent: agentlog.Codex, Name: name, Program: all[name].command(), InProject: inProject})
		}
	}
	type withServers struct{ McpServers map[string]named }
	// Sessions of Claude Code in the Claude app have the servers of the app too.
	var desktop withServers
	_ = json.Unmarshal(textAt(places.ClaudeDesktop), &desktop) // Without a file there is no server.
	add(false, desktop.McpServers)
	if places.ClaudeFolder != "" {
		var state struct {
			withServers
			Projects map[string]withServers
		}
		_ = json.Unmarshal(textAt(places.ClaudeState), &state)
		add(false, state.McpServers)
		for _, folder := range sortedKeys(state.Projects) {
			add(true, state.Projects[folder].McpServers)
		}
		for _, project := range projects {
			var file withServers
			_ = json.Unmarshal(textAt(filepath.Join(project, ".mcp.json")), &file)
			add(true, file.McpServers)
		}
	}
	if places.CodexFolder != "" {
		addCodex(false, places.CodexFolder)
		for _, project := range projects {
			addCodex(true, filepath.Join(project, ".codex"))
		}
	}
	return servers
}
