package answers

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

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
	FromOtherApp Origin = "other_app"
)

var (
	// appServers are the servers that the Claude apps, Claude Code and Codex bring themselves.
	appServers = []string{
		"Claude_Browser", "Claude_Code_iOS_Simulator", "Claude_Preview", "Claude_in_Chrome", "claude-artifacts", "claude-code-remote", "claude-in-chrome",
		"codex_app", "codex_tui", "computer-use", "cua_repl", "hearthbot", "ide", "mcp-registry", "scheduled-tasks", "terminal", "visualize",
	}
	// inProviderApp is a program in an app of a provider. The app writes such a server into the setup itself.
	inProviderApp = regexp.MustCompile(`/(ChatGPT|Claude|Codex|Codex Computer Use)\.app/`)
	// ofOtherApp are the names of the servers of T3 Code, which hands them to the agents that it starts.
	ofOtherApp = regexp.MustCompile(`^t3[-_]code([-_]|$)`)
)

// ServerOrigins reads the servers in the setup of the user and of these projects one time, and returns what
// says who added a server of a history.
func ServerOrigins(scope *SetupScope) func(name string) Origin {
	folders := make([]string, 0, len(scope.Projects))
	for i := range scope.Projects {
		folders = append(folders, scope.Projects[i].Path)
	}
	servers := agentsetup.ReadServers(scope.Places, folders)
	return func(name string) Origin {
		switch {
		case connector.MatchString(name), strings.HasPrefix(name, "claude_ai_"), name == "codex_apps", strings.HasPrefix(name, "codex_apps__"):
			return FromProvider
		case strings.HasPrefix(name, "plugin_"):
			return FromPlugin
		}
		origin := Origin("")
		for i := range servers {
			switch server := &servers[i]; {
			case !server.IsNamed(name):
			case inProviderApp.MatchString(server.Program):
				origin = cmp.Or(origin, FromProvider) // Another entry with the name says more.
			case server.InProject:
				origin = FromProject
			default:
				return FromUser
			}
		}
		switch {
		case origin != "":
			return origin
		case slices.Contains(appServers, name), strings.HasPrefix(name, "ccd_"):
			return FromProvider
		case ofOtherApp.MatchString(name):
			return FromOtherApp
		}
		return ""
	}
}
