package codex

import (
	"bytes"
	"encoding/json"
	"strings"
)

// record is one line of a file.
type record struct {
	Timestamp string `json:"timestamp"`
	// Ordinal is nil in the files of older versions.
	Ordinal *int64          `json:"ordinal"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// payload has the fields that the reader uses of all types of records. A record has many more.
type payload struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	TurnID string `json:"turn_id"`
	// Metadata has the TurnID of a response_item, in newer versions.
	Metadata struct {
		TurnID string `json:"turn_id"`
	} `json:"internal_chat_message_metadata_passthrough"`

	// Cwd is that of a session_meta and a turn_context, and the others are of a session_meta.
	Cwd        string `json:"cwd"`
	CLIVersion string `json:"cli_version"`
	Originator string `json:"originator"`
	Timestamp  string `json:"timestamp"`
	Git        struct {
		Branch string `json:"branch"`
		Remote string `json:"repository_url"`
	} `json:"git"`
	OwnStart *int64 `json:"subagent_history_start_ordinal"`

	// Of a turn_context and a token_usage_record.
	Model      string      `json:"model"`
	ResponseID string      `json:"response_id"`
	Usage      *tokenUsage `json:"usage"`

	// Of a token_count.
	Info *struct {
		Total *tokenUsage `json:"total_token_usage"`
		Last  *tokenUsage `json:"last_token_usage"`
	} `json:"info"`

	// Of a message, and of a message between two agents. Content is a list of parts.
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	Recipient string          `json:"recipient"`
	// Message is the text of a user_message.
	Message string `json:"message"`

	// Of a tool call and its result.
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Namespace string          `json:"namespace"`
	Arguments json.RawMessage `json:"arguments"`
	Input     json.RawMessage `json:"input"`
	Output    json.RawMessage `json:"output"`
	Action    json.RawMessage `json:"action"`

	// Of an item_completed.
	Item        *item `json:"item"`
	StartedMS   int64 `json:"started_at_ms"`
	CompletedMS int64 `json:"completed_at_ms"`

	// StartedAt is that of a task_started, in seconds.
	StartedAt int64 `json:"started_at"`
	// WindowID is that of a compacted.
	WindowID json.RawMessage `json:"window_id"`
	// State is that of a world_state.
	State struct {
		Tools map[string]json.RawMessage `json:"tools"`
	} `json:"state"`
}

// tokenUsage counts what was read from the cache, and what was written to it, as input too,
// and the tokens of the reasoning as output.
type tokenUsage struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Total      int64 `json:"total_tokens"`
}

// item is something that Codex did or showed. It has the result of a tool call, which the
// output that the model got does not always have.
type item struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Status  string          `json:"status"`
	Content json.RawMessage `json:"content"`

	// Of a CommandExecution. Source says who ran it.
	Source   string    `json:"source"`
	Command  []string  `json:"command"`
	Cwd      string    `json:"cwd"`
	ExitCode *int      `json:"exit_code"`
	Output   string    `json:"aggregated_output"`
	Duration *duration `json:"duration"`

	// Of a McpToolCall, a DynamicToolCall and a CollabAgentToolCall.
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error"`
	ReceiverIDs []string `json:"receiver_thread_ids"`

	// Of a FileChange.
	Changes json.RawMessage `json:"changes"`
	Stdout  string          `json:"stdout"`
	Stderr  string          `json:"stderr"`

	// Of a SubAgentActivity.
	Kind          string `json:"kind"`
	AgentThreadID string `json:"agent_thread_id"`
}

type duration struct {
	Secs  int64 `json:"secs"`
	Nanos int64 `json:"nanos"`
}

type contentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// textOf returns the text of a value that is a text, or a list of parts. Without a text it says
// what else is there, such as "[image]"; the data of an image is never kept.
func textOf(raw json.RawMessage) string { return strings.Join(textsOf(raw), "\n") }

func textsOf(raw json.RawMessage) []string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	if raw[0] == '"' {
		var text string
		_ = json.Unmarshal(raw, &text)
		return []string{text}
	}
	var parts []contentPart
	if raw[0] != '[' || json.Unmarshal(raw, &parts) != nil {
		return nil
	}
	var texts []string
	other := ""
	for _, part := range parts {
		switch {
		case part.Text != "":
			texts = append(texts, part.Text)
		case strings.Contains(part.Type, "image"):
			other = "[image]"
		case strings.Contains(part.Type, "audio"):
			other = "[audio]"
		}
	}
	if len(texts) == 0 && other != "" {
		return []string{other}
	}
	return texts
}

// arguments has the arguments that say best what a call did.
type arguments struct {
	// Cmd is that of exec_command, and Command a text or a list in the other shells.
	Cmd       string          `json:"cmd"`
	Command   json.RawMessage `json:"command"`
	Workdir   string          `json:"workdir"`
	SessionID json.RawMessage `json:"session_id"`
	CellID    json.RawMessage `json:"cell_id"`
	Chars     string          `json:"chars"`
	Path      string          `json:"path"`
	Query     string          `json:"query"`
	Pattern   string          `json:"pattern"`
	URL       string          `json:"url"`
	TaskName  string          `json:"task_name"`
	Title     string          `json:"title"`
	Text      string          `json:"text"`
}

// line returns the shell command.
func (a *arguments) line() string {
	if a.Cmd != "" {
		return a.Cmd
	}
	var list []string
	if json.Unmarshal(a.Command, &list) == nil {
		return shellLine(list)
	}
	var text string
	_ = json.Unmarshal(a.Command, &text)
	return text
}

func (a *arguments) title() string {
	for _, s := range []string{a.Path, a.Query, a.Pattern, a.URL, a.TaskName, a.Title, a.Text} {
		if s != "" {
			return s
		}
	}
	return ""
}

// shellLine returns what the shell runs. Codex starts a shell for each command.
func shellLine(command []string) string {
	if len(command) == 3 && (command[1] == "-lc" || command[1] == "-c") {
		return command[2]
	}
	if len(command) > 2 && strings.EqualFold(command[len(command)-2], "-command") {
		return command[len(command)-1]
	}
	quoted := make([]string, len(command))
	for i, word := range command {
		if word == "" || strings.ContainsAny(word, " \t\n\"'`$&|;<>()*?[]{}~#\\") {
			word = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
		}
		quoted[i] = word
	}
	return strings.Join(quoted, " ")
}

// numberOf returns an id that is a number or a text.
func numberOf(raw json.RawMessage) string { return strings.Trim(string(raw), `" `) }

func setOf(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// What the reader knows. It counts everything else, so the health page shows when a new
// version of the agent writes something that needs a look.
var (
	recordTypes = setOf(
		"session_meta", "turn_context", "response_item", "event_msg", "token_usage_record", "world_state", "compacted",
		"inter_agent_communication", "inter_agent_communication_metadata",
	)
	eventTypes = setOf(
		"item_completed", "token_count", "task_started", "task_complete", "turn_aborted", "thread_settings_applied",
		"agent_message", "user_message", "agent_reasoning", "agent_reasoning_raw_content", "patch_apply_end",
		"exec_command_end", "mcp_tool_call_end", "web_search_end", "view_image_tool_call", "context_compacted",
		"thread_goal_updated", "raw_response_completed", "error", "warning", "entered_review_mode", "exited_review_mode",
		"thread_rolled_back", "thread_name_updated",
	)
	responseTypes = setOf(
		"message", "reasoning", "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output",
		"local_shell_call", "web_search_call", "tool_search_call", "tool_search_output", "image_generation_call",
		"additional_tools", "agent_message", "compaction", "compaction_summary", "context_compaction", "ghost_snapshot",
	)
	itemTypes = setOf(
		"UserMessage", "AgentMessage", "Reasoning", "Plan", "ContextCompaction", "ImageView", "FileChange", "McpToolCall",
		"CommandExecution", "WebSearch", "Extension", "DynamicToolCall", "SubAgentActivity", "CollabAgentToolCall",
		"ImageGeneration", "EnteredReviewMode", "ExitedReviewMode", "HookPrompt",
	)
)
