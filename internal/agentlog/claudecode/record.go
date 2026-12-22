package claudecode

import (
	"bytes"
	"encoding/json"
	"strings"
)

// record has the fields that the reader uses. A line has many more.
type record struct {
	Type        string `json:"type"`
	Subtype     string `json:"subtype"`
	UUID        string `json:"uuid"`
	Timestamp   string `json:"timestamp"`
	Cwd         string `json:"cwd"`
	Version     string `json:"version"`
	GitBranch   string `json:"gitBranch"`
	IsSidechain bool   `json:"isSidechain"`

	// What tells a prompt from the other user records.
	PromptID                  string  `json:"promptId"`
	IsMeta                    bool    `json:"isMeta"`
	IsCompactSummary          bool    `json:"isCompactSummary"`
	IsVisibleInTranscriptOnly bool    `json:"isVisibleInTranscriptOnly"`
	SourceToolUseID           string  `json:"sourceToolUseID"`
	Origin                    *origin `json:"origin"`
	TurnOrigin                string  `json:"turnOrigin"`
	PromptSource              string  `json:"promptSource"`
	Entrypoint                string  `json:"entrypoint"`

	Message *message `json:"message"`
	// ForkedFrom is on each record that a fork copied. The copy can have an id of its own.
	ForkedFrom *struct {
		MessageUUID string `json:"messageUuid"`
	} `json:"forkedFrom"`

	// ToolUseResult is an object with details, a text, or a list.
	ToolUseResult  json.RawMessage `json:"toolUseResult"`
	ToolDenialKind string          `json:"toolDenialKind"`

	Attachment *attachment `json:"attachment"`
	// HookInfos has the hooks that ran at the end of a turn.
	HookInfos []struct {
		Command string `json:"command"`
	} `json:"hookInfos"`
	CompactMetadata struct {
		Trigger string `json:"trigger"`
	} `json:"compactMetadata"`
	AITitle     string `json:"aiTitle"`
	CustomTitle string `json:"customTitle"`
}

type origin struct {
	Kind string `json:"kind"`
}

type message struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	// Content is a text or a list of blocks.
	Content json.RawMessage `json:"content"`
	Usage   *usage          `json:"usage"`
}

type usage struct {
	Input      int64 `json:"input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	Output     int64 `json:"output_tokens"`
	// CacheCreation says for how long the cache keeps what was written.
	CacheCreation struct {
		Long int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	// Speed is "fast" in the fast mode, which costs more.
	Speed string `json:"speed"`
}

type block struct {
	Type string `json:"type"`
	Text string `json:"text"`
	// Of a tool call.
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
	// Of its result.
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

type attachment struct {
	Type string `json:"type"`
	// Of a hook.
	HookEvent string `json:"hookEvent"`
	ToolUseID string `json:"toolUseID"`
	Command   string `json:"command"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	// Of a list of skills, and of a list of tools.
	Content    json.RawMessage `json:"content"`
	AddedNames []string        `json:"addedNames"`
	// Skills has the skills in use.
	Skills []struct {
		Name string `json:"name"`
	} `json:"skills"`
}

// toolInput has the arguments that say best what a call did.
type toolInput struct {
	Command      string `json:"command"`
	FilePath     string `json:"file_path"`
	NotebookPath string `json:"notebook_path"`
	Pattern      string `json:"pattern"`
	Query        string `json:"query"`
	URL          string `json:"url"`
	Skill        string `json:"skill"`
	Description  string `json:"description"`
	Path         string `json:"path"`
}

func (in *toolInput) title() string {
	for _, s := range []string{
		in.Command, in.FilePath, in.NotebookPath, in.Pattern, in.Query, in.URL, in.Skill, in.Description, in.Path,
	} {
		if s != "" {
			return s
		}
	}
	return ""
}

type toolDetails struct {
	Interrupted bool   `json:"interrupted"`
	AgentID     string `json:"agentId"`
}

// blocks returns the parts of a content. A text is one part.
func blocks(content json.RawMessage) []block {
	content = bytes.TrimSpace(content)
	if len(content) == 0 {
		return nil
	}
	if content[0] == '"' {
		return []block{{Type: "text", Text: textOf(content)}}
	}
	var list []block
	_ = json.Unmarshal(content, &list) // A field of another type stays empty.
	return list
}

func textOf(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// plainText joins the texts of a content. Without one, it says what else is there, such as
// "[image]"; the data of an image is never kept.
func plainText(parts []block) string {
	texts := make([]string, 0, len(parts))
	other := ""
	for i := range parts {
		switch part := &parts[i]; part.Type {
		case "text":
			texts = append(texts, part.Text)
		case "image", "document":
			other = "[" + part.Type + "]"
		}
	}
	if len(texts) == 0 {
		return other
	}
	return strings.Join(texts, "\n")
}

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
		"user", "assistant", "system", "attachment", "summary", "progress",
		"ai-title", "custom-title", "agent-name", "agent-color", "agent-setting", "tag", "last-prompt", "mode", "permission-mode",
		"queue-operation", "file-history-snapshot", "file-history-delta", "content-replacement",
		"api-request", "api-request-blob", "api-request-route", "api-request-shape",
		"call-started", "tools-used", "cost-state", "denial-counts", "data-flow-records", "data-flow-incomplete",
		"atis-latch", "bridge-session", "frame-link", "pr-link", "worktree-state", "relocated", "session-owner",
		"artifact-autoreact-ledger", "artifact-comment-monitor",
		"started", "launched", "result", "failed", "continued-in", "derived-from", "fork-context-ref", "history-suppression",
	)
	systemSubtypes = setOf(
		"compact_boundary", "microcompact_boundary", "stop_hook_summary", "turn_duration", "away_summary", "api_error",
		"local_command", "scheduled_task_fire", "informational", "model_refusal_fallback", "bridge_status", "memory_saved",
	)
	attachmentTypes = setOf(
		"hook_success", "hook_additional_context", "hook_blocking_error", "hook_non_blocking_error", "hook_cancelled",
		"skill_listing", "invoked_skills", "dynamic_skill", "command_permissions",
		"deferred_tools_delta", "deferred_tools_record", "agent_listing_delta", "mcp_instructions_delta",
		"total_tokens_reminder", "silent_turn_reminder", "task_reminder", "todo_reminder", "critical_system_reminder",
		"prompt_snapshot", "environment", "date", "date_change", "model", "session_context", "remote_session_change",
		"instructions", "nested_memory", "file", "directory", "already_read_file", "compact_file_reference", "edited_text_file",
		"read_truncation_notice", "queued_command", "task_status", "structured_output", "credential_org", "thinking_drop",
		"auto_mode", "auto_mode_rules", "auto_mode_exit", "plan_mode", "plan_mode_exit", "agent_ask_notice",
		"workflow_size_guideline_change",
	)
	blockTypes = setOf(
		"text", "thinking", "redacted_thinking", "tool_use", "tool_result", "image", "document", "tool_reference",
		"server_tool_use", "web_search_tool_result", "web_fetch_tool_result", "search_result",
	)
)
