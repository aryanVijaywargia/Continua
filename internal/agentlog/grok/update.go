package grok

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// line is a line of updates.jsonl.
type line struct {
	Params struct {
		Update update `json:"update"`
		Meta   struct {
			// At, Prompt, Stream and Turn stay the same in the copy that a fork has. Stream is when the
			// answer began to come, and tells it from the others.
			At     int64  `json:"agentTimestampMs"`
			Prompt string `json:"promptId"`
			Stream int64  `json:"streamStartMs"`
			Turn   int64  `json:"turnStartMs"`
		} `json:"_meta"`
	} `json:"params"`
}

// update has the fields of all updates that the reader uses. The thinking of the model is in the same
// field as its text, so that the type decides what is kept.
type update struct {
	Type string `json:"sessionUpdate"`
	Meta struct {
		ModelID   string `json:"modelId"`
		Prompt    *int   `json:"promptIndex"`
		Synthetic bool   `json:"syntheticPrompt"`
		Host      bool   `json:"hostTurn"`
		// Interjection is true for what the user typed while the agent worked.
		Interjection bool `json:"interjection"`
		Tool         struct {
			Name string `json:"name"`
		} `json:"x.ai/tool"`
	} `json:"_meta"`
	// Content is one block for a text, and a list for a tool.
	Content json.RawMessage `json:"content"`

	// Of a tool.
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  output          `json:"rawOutput"`

	// Of the end of a turn, and of a subagent.
	PromptID    string `json:"prompt_id"`
	StopReason  string `json:"stop_reason"`
	AgentResult string `json:"agent_result"`
	Usage       struct {
		tokens
		Turns  int64             `json:"numTurns"`
		Models map[string]tokens `json:"modelUsage"`
	} `json:"usage"`
	ChildSessionID string `json:"child_session_id"`

	// Of a command that goes on in the background.
	Task struct {
		ID        string `json:"task_id"`
		Output    string `json:"output"`
		ExitCode  *int   `json:"exit_code"`
		Truncated bool   `json:"truncated"`
	} `json:"task_snapshot"`

	NewModelID   string `json:"new_model_id"`
	TokensBefore int64  `json:"tokens_before"`
}

// output is what a tool gave back, in the form of its type.
type output struct {
	Type      string `json:"type"`
	ExitCode  *int   `json:"exit_code"`
	Truncated bool   `json:"truncated"`
	TaskID    string `json:"task_id"`
	// Of an MCP server.
	Server string `json:"server_name"`
	Tool   string `json:"tool_name"`
	// Output is an object for an MCP server.
	Output     json.RawMessage `json:"output"`
	SubagentID string          `json:"subagent_id"`
}

// tokens are those of a turn. The input has what came from the cache, and the output has the thinking.
type tokens struct {
	Input      int64 `json:"inputTokens"`
	Output     int64 `json:"outputTokens"`
	CacheRead  int64 `json:"cachedReadTokens"`
	CacheWrite int64 `json:"cacheCreationTokens"`
	Calls      int64 `json:"modelCalls"`
}

func (t tokens) counts() agentlog.Tokens {
	return agentlog.Tokens{Input: max(0, t.Input-t.CacheRead-t.CacheWrite), CacheWrite: t.CacheWrite, CacheRead: t.CacheRead, Output: t.Output}
}

func (t tokens) without(other tokens) tokens {
	return tokens{
		Input: max(0, t.Input-other.Input), Output: max(0, t.Output-other.Output), CacheRead: max(0, t.CacheRead-other.CacheRead),
		CacheWrite: max(0, t.CacheWrite-other.CacheWrite), Calls: max(0, t.Calls-other.Calls),
	}
}

// quiet are the updates that say nothing that a session here shows. The names are those that the program has.
var quiet = map[string]bool{}

func init() {
	for name := range strings.FieldsSeq(`
		agent_thought_chunk plan available_commands_update current_mode_update config_option_update session_info_update usage_update
		diff_review retry_state auto_compact_started auto_compact_failed auto_compact_cancelled auto_continue_completed memory_flush_started
		memory_flush_completed memory_dream_queued memory_dream_started memory_dream_completed memory_session_saved relay_sync_status
		auto_recovery_started auto_recovery_exhausted hook_annotation hook_execution hooks_changed plugins_changed plugin_updates_installed
		session_status session_summary_generated session_recap session_recap_unavailable session_ended last_turn_summary compaction_checkpoint
		subagent_progress task_backgrounded background_tasks scheduled_task_created scheduled_task_fired
		scheduled_task_deleted monitor_event tool_call_delta_chunk image_dropped side_question resume_notice memory_browse memory_files
		workflow_updated goal_updated pending_interaction interaction_resolved plan_kept plan_cleared plan_executing reasoning_completed
		response_completed image_compressed model_auto_switched feedback_request`) {
		quiet[name] = true
	}
}

// textOf returns the text of a content, which is a block or a list of them.
func textOf(content json.RawMessage) string {
	type block struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	var blocks []block
	if json.Unmarshal(content, &blocks) != nil {
		var one block
		_ = json.Unmarshal(content, &one) // Then there is no text.
		return one.Text
	}
	var texts []string
	for i := range blocks {
		if text := blocks[i].Text + blocks[i].Content.Text; text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, "\n")
}

// answerOf returns what an MCP server gave back: a text, or an object with its result or its error.
func answerOf(value json.RawMessage) string {
	if text := whole.TextOf(value); text != "" {
		return text
	}
	var either struct {
		Okay  json.RawMessage `json:"OkayOutput"`
		Error json.RawMessage `json:"Error"`
	}
	if json.Unmarshal(value, &either) != nil {
		return ""
	}
	for _, part := range []json.RawMessage{either.Okay, either.Error} {
		if text := whole.TextOf(part); text != "" {
			return text
		}
		if len(part) > 0 && string(part) != "null" {
			return string(part)
		}
	}
	return ""
}

func milli(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
