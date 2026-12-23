package coding

import "slices"

// The tools of all agents by what they do. No two agents use one name for tools that differ in this.
var (
	// changeNothing are the tools that change no file of a project. Any other tool can.
	changeNothing = slices.Concat(startAgents, []string{
		// Claude Code.
		"Read", "Grep", "Glob", "LS", "NotebookRead", "WebFetch", "WebSearch", "TodoRead", "TodoWrite", "ToolSearch", "Skill",
		"TaskCreate", "TaskGet", "TaskList", "TaskOutput", "TaskUpdate", "BashOutput",
		"AskUserQuestion", "EnterPlanMode", "ExitPlanMode",
		// Codex.
		"tool_search", "update_plan", "view_image", "web_search",
		// OpenCode and Pi.
		"read", "grep", "glob", "list", "ls", "find", "webfetch", "websearch", "todoread", "todowrite", "skill", "question",
		// Antigravity.
		"view_file", "read_file", "list_dir", "find_by_name", "grep_search", "read_url_content", "search_web", "ask_question",
		"ask_permission", "list_permissions",
		// Grok.
		"search_tool", "todo_write", "get_command_or_subagent_output", "enter_plan_mode", "exit_plan_mode", "ask_user_question",
		"scheduler_list",
		// Cursor.
		"SemanticSearch", "ReadLints", "AwaitShell", "AskQuestion", "SwitchMode",
	})
	// editors are the tools that only change files. The queries in changes.sql have those with a path.
	editors = []string{
		"Edit", "MultiEdit", "NotebookEdit", "Write", "apply_patch",
		"edit", "write", "multiedit",
		"write_to_file", "replace_file_content", "multi_replace_file_content",
		"search_replace",
		"StrReplace", "ApplyPatch", "EditNotebook",
	}
	// startAgents are those that start a subagent.
	startAgents = []string{"Task", "Agent", "spawn_agent", "task", "subagent", "spawn_subagent"}

	// showOutput are those of changeNothing that can show how a command went: a skill can work in a
	// history that nobody has, and a page can show how the tests ran. The others have the output of a
	// command that ran beside the agent.
	showOutput = []string{
		"Skill", "WebFetch", "BashOutput", "TaskOutput", "skill", "webfetch", "read_url_content", "get_command_or_subagent_output", "AwaitShell",
	}
	// runNoTest are the tools that run no test and show no result of one.
	runNoTest = slices.Concat(editors, slices.DeleteFunc(slices.Clone(changeNothing), func(tool string) bool {
		return slices.Contains(startAgents, tool) || slices.Contains(showOutput, tool)
	}))
)
