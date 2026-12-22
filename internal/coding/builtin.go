package coding

import (
	"slices"

	"github.com/continua-ai/continua/internal/agentlog"
)

// builtInSkills came with the agent, so the user added none of them. The histories do not say
// where a skill comes from. These are the names of 2026-12-22: those in the documentation of Claude
// Code and its command list, and the system skills in the repository of Codex.
var builtInSkills = map[agentlog.Agent][]string{
	agentlog.ClaudeCode: {
		"artifact-capabilities", "artifact-diagramming", "batch", "checkup", "claude-api", "claude-approvals", "claude-in-chrome",
		"code-review", "dataviz", "debug", "design", "design-sync", "doctor", "eval-builder", "fewer-permission-prompts", "init",
		"keybindings-help", "loop", "motion", "plugin-authoring", "proactive", "review", "run", "run-skill-generator", "schedule",
		"security-review", "session-start-hook", "simplify", "slides", "statusline", "statusline-setup", "update-config", "verify",
		"whiteboard", "workflow-authoring",
	},
	agentlog.Codex: {"imagegen", "openai-docs", "plugin-creator", "skill-creator", "skill-installer"},
}

func (e *extensionOf) isBuiltIn() bool {
	return e.kind == agentlog.Skill && slices.Contains(builtInSkills[e.agent], e.name)
}
