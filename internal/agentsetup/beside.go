package agentsetup

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Beside is what else only one agent of a project has. Continua does not copy it, and it never says more than names:
// the settings can have keys in them.
type Beside struct {
	// Hooks is how many hooks Claude Code has in the project, and HookFiles are the settings with them, from the
	// project. Both are empty when Codex has hooks there too.
	Hooks     int
	HookFiles []string
	// ClaudeServers and CodexServers are the MCP servers of the project that the other agent does not have.
	ClaudeServers, CodexServers []string
}

// ReadBeside compares what Claude Code and Codex have in a project.
func ReadBeside(places *Places, project string) *Beside {
	beside := &Beside{}
	if !hasCodexHooks(places, project) {
		for _, name := range []string{"settings.json", "settings.local.json"} {
			var settings struct{ Hooks any }
			if json.Unmarshal(textAt(filepath.Join(project, ".claude", name)), &settings) != nil {
				continue
			}
			if hooks := countHooks(settings.Hooks); hooks > 0 {
				beside.Hooks += hooks
				beside.HookFiles = append(beside.HookFiles, ".claude/"+name)
			}
		}
	}
	setup := ReadItems(places, []string{project})
	for i := range setup.Items {
		item := &setup.Items[i]
		if item.Kind != agentlog.MCPServer || item.Project != project || item.IsOff || hasOther(setup, item) {
			continue
		}
		names := &beside.ClaudeServers
		if item.Agent == agentlog.Codex {
			names = &beside.CodexServers
		}
		if !slices.Contains(*names, item.Name) {
			*names = append(*names, item.Name)
		}
	}
	return beside
}

// hasOther reports whether the other agent has the server too, by its name or by what it starts.
func hasOther(setup *Setup, server *Item) bool {
	return slices.ContainsFunc(setup.Items, func(other Item) bool { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
		return other.Kind == agentlog.MCPServer && other.Agent != server.Agent &&
			(plainName(other.Name) == plainName(server.Name) || server.starts != "" && other.starts == server.starts)
	})
}

// plainName is a name without what people write in another way for each agent.
func plainName(server string) string {
	return strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "").Replace(server))
}

// hasCodexHooks looks at the places where Codex reads hooks: a file of their own, and its settings.
func hasCodexHooks(places *Places, project string) bool {
	for _, folder := range []string{filepath.Join(project, ".codex"), places.CodexFolder} {
		var file, config struct {
			Hooks any `json:"hooks" toml:"hooks"`
		}
		if json.Unmarshal(textAt(filepath.Join(folder, "hooks.json")), &file) == nil && countHooks(file.Hooks) > 0 {
			return true
		}
		if toml.Unmarshal(textAt(filepath.Join(folder, "config.toml")), &config) == nil && countHooks(config.Hooks) > 0 {
			return true
		}
	}
	return false
}

func countHooks(hooks any) (count int) {
	events, _ := hooks.(map[string]any)
	for _, groups := range events {
		groups, _ := groups.([]any)
		for _, group := range groups {
			group, _ := group.(map[string]any)
			entries, _ := group["hooks"].([]any)
			count += len(entries)
		}
	}
	return count
}
