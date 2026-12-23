package coding

import (
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

// builtInSkills came with the agent, so the user added none of them. The histories do not say
// where a skill comes from. These are the names of 2026-12-22: those in the documentation of Claude
// Code and its command list, and the system skills in the repository of Codex. Those of OpenCode are what version 2.6.7 lists.
var builtInSkills = map[agentlog.Agent][]string{
	agentlog.ClaudeCode: {
		"artifact-capabilities", "artifact-design", "artifact-diagramming", "batch", "checkup", "claude-api", "claude-approvals", "claude-in-chrome",
		"code-review", "dataviz", "debug", "design", "design-sync", "doctor", "eval-builder", "fewer-permission-prompts", "init",
		"keybindings-help", "loop", "motion", "plugin-authoring", "proactive", "review", "run", "run-skill-generator", "schedule",
		"security-review", "session-start-hook", "simplify", "slides", "statusline", "statusline-setup", "update-config", "verify",
		"whiteboard", "workflow-authoring",
	},
	agentlog.Codex:    {"imagegen", "openai-docs", "plugin-creator", "skill-creator", "skill-installer"},
	agentlog.OpenCode: {"opencode", "report"},
}

// ofTheApp starts the names of the skills that the Claude app gives to Claude Code. They come from the app or from the
// account of the user, and have no file that Continua could read or change.
var ofTheApp = []string{"anthropic-skills:", "visualize:"}

func (e *extensionOf) isBuiltIn() bool {
	return e.kind == agentlog.Skill && (slices.Contains(builtInSkills[e.agent], e.name) ||
		e.agent == agentlog.ClaudeCode && slices.ContainsFunc(ofTheApp, func(start string) bool { return strings.HasPrefix(e.name, start) }))
}
