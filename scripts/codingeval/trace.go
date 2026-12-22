package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/price"
)

// trace is what a run did, from the output of Claude Code.
type trace struct {
	answer string
	// tokens are all that the models read and wrote, and fresh those without what came from the cache.
	tokens, fresh int64
	// answers has the model and the tokens of each message, for a run without a price.
	answers map[string]agentlog.Step
	calls   []toolCall
	// hasServer is true when Continua's MCP server was there.
	hasServer bool
	// ended is false when the output stops in the middle, as after a time limit.
	ended bool
	// outside says why the run stopped when that says nothing about the agent, such as a usage limit.
	outside string
}

// noSandbox is what a shell command gives when the runner can't confine it.
const noSandbox = "Sandbox is required but failed to initialize"

type toolCall struct {
	Name  string
	Input string
}

// count is how many calls went to tools with this in their name.
func (t *trace) count(name string) (n int) {
	for i := range t.calls {
		if strings.Contains(t.calls[i].Name, name) {
			n++
		}
	}
	return n
}

// price is what the messages cost by the list. It is a little too low, because a message says what
// the model wrote before it is at its end.
func (t *trace) price() (dollars float64) {
	for id := range t.answers {
		answer := t.answers[id]
		if billionths := price.Of(&answer); billionths != nil {
			dollars += float64(*billionths) / 1e9
		}
	}
	return dollars
}

type tokenCounts struct {
	Input      int64 `json:"input_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
	Output     int64 `json:"output_tokens"`
}

func (u tokenCounts) sum() int64 { return u.Input + u.CacheRead + u.CacheWrite + u.Output }

type traceLine struct {
	Type       string `json:"type"`
	Subtype    string `json:"subtype"`
	IsError    bool   `json:"is_error"`
	Result     string `json:"result"`
	APIError   any    `json:"api_error_status"`
	MCPServers []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"mcp_servers"`
	Message struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Usage   tokenCounts     `json:"usage"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	ModelUsage map[string]struct {
		Input      int64 `json:"inputTokens"`
		CacheRead  int64 `json:"cacheReadInputTokens"`
		CacheWrite int64 `json:"cacheCreationInputTokens"`
		Output     int64 `json:"outputTokens"`
	} `json:"modelUsage"`
}

// readTrace reads the output of a run.
func readTrace(from io.Reader) (*trace, error) {
	t := &trace{answers: map[string]agentlog.Step{}}
	usage := map[string]tokenCounts{} // By message, because each block of one has a line.
	lines := bufio.NewScanner(from)
	lines.Buffer(nil, 64<<20)
	for lines.Scan() {
		var line traceLine
		if json.Unmarshal(lines.Bytes(), &line) != nil {
			continue
		}
		switch line.Type {
		case "system":
			for _, server := range line.MCPServers {
				t.hasServer = t.hasServer || strings.Contains(server.Name, "continua") && server.Status != "failed"
			}
		case "user":
			if bytes.Contains(line.Message.Content, []byte(noSandbox)) {
				t.outside = "the shell of the agent has no sandbox"
			}
		case "assistant":
			u := line.Message.Usage
			usage[line.Message.ID] = u
			t.answers[line.Message.ID] = agentlog.Step{Name: line.Message.Model, Tokens: agentlog.Tokens{
				Input: u.Input, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Output: u.Output,
			}}
			t.addBlocks(line.Message.Content)
		case "result":
			t.ended = true
			if len(line.ModelUsage) > 0 {
				t.tokens, t.fresh = 0, 0 // A later result has the sums of the whole session.
			}
			for _, u := range line.ModelUsage {
				t.tokens += u.Input + u.CacheRead + u.CacheWrite + u.Output
				t.fresh += u.Input + u.CacheWrite + u.Output
			}
			switch {
			case t.outside != "": // The reason is known.
			case line.APIError != nil:
				t.outside = fmt.Sprintf("the API answered %v: %s", line.APIError, line.Result)
			case line.Subtype == "success" && line.IsError:
				t.outside = line.Result
			case line.Subtype == "success":
				// After its answer an agent can wake up again and add a word, such as "That was all."
				if t.answer == "" || readReply(line.Result) != nil || readReply(t.answer) == nil {
					t.answer = line.Result
				}
			case line.Subtype != "error_max_turns":
				t.outside = "Claude Code ended with " + line.Subtype
			}
		}
	}
	if t.tokens == 0 {
		for _, u := range usage {
			t.tokens += u.sum()
			t.fresh += u.sum() - u.CacheRead
		}
	}
	if !t.ended && len(usage) == 0 {
		t.outside = "it has no answer of the model"
	}
	return t, lines.Err()
}

func (t *trace) addBlocks(content json.RawMessage) {
	var blocks []struct {
		Type  string          `json:"type"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return // A plain text.
	}
	for _, block := range blocks {
		if block.Type == "tool_use" {
			t.calls = append(t.calls, toolCall{Name: block.Name, Input: string(block.Input)})
		}
	}
}
