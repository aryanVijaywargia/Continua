package coding

import (
	"context"
	"fmt"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
)

// ClaudeUses returns the names of all skills, commands and MCP servers that sessions of Claude Code used,
// by their kind. A name is in the form of the history. isKnown is false when the text
// of a prompt since that time is gone, in which the user can have typed a command.
func (db *DB) ClaudeUses(ctx context.Context, since time.Time) (used map[agentlog.ExtensionKind][]string, isKnown bool, err error) {
	sessions, err := db.allSessions(ctx)
	if err != nil {
		return nil, false, err
	}
	agents := make(map[int64]agentlog.Agent, len(sessions))
	for i := range sessions {
		agents[sessions[i].row.ID] = sessions[i].Agent
	}
	isHidden, err := db.q.HasHiddenPrompt(ctx, since.UnixMicro())
	if err != nil {
		return nil, false, fmt.Errorf("look for hidden prompts: %w", err)
	}
	extensions, err := db.q.ListUsedExtensions(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("read the names of used extensions: %w", err)
	}
	invoked, err := db.q.ListInvokedSkills(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("read the skills in use: %w", err)
	}
	commands, err := db.q.ListTypedCommands(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("read the typed commands: %w", err)
	}
	listed, err := db.q.ListListed(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("read the listed extensions: %w", err)
	}
	read, err := db.readServers(ctx, serversOf(sessions, listed))
	if err != nil {
		return nil, false, err
	}
	used = map[agentlog.ExtensionKind][]string{agentlog.Skill: commands, agentlog.MCPServer: read}
	for _, row := range extensions {
		if agents[row.Session] == agentlog.ClaudeCode {
			key, _ := listedServers{}.usedExtension(agentlog.ClaudeCode, row.Name, row.Skill)
			used[key.kind] = append(used[key.kind], key.name)
		}
	}
	for _, row := range invoked {
		if agents[row.Session] == agentlog.ClaudeCode {
			used[agentlog.Skill] = append(used[agentlog.Skill], row.Name)
		}
	}
	return used, isHidden == 0, nil
}

// readServers returns the servers of which a session of Claude Code read a resource. When the history
// does not say which one it was, it can have been any.
func (db *DB) readServers(ctx context.Context, servers listedServers) (names []string, err error) {
	rows, err := db.q.ListReadServers(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the servers with resources: %w", err)
	}
	for _, server := range rows {
		if server == "" {
			return servers[agentlog.ClaudeCode], nil
		}
		names = append(names, agentsetup.ToolName(server))
	}
	return names, nil
}
