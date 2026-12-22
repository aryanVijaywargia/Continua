package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// claudeClient asks Claude Code, `claude -p`, with `continua mcp serve` on the demo
// project as its only tools. Claude Code signs in as it always does; aieval passes it no
// key.
type claudeClient struct {
	demo *demo
	// dir is the working directory of each run, with the MCP configuration and no
	// CLAUDE.md, and model the --model of AI_EVAL_CLAUDE_MODEL, or empty.
	dir, config, model string
}

func newClaudeClient(c *continua, d *demo, dir string) (*claudeClient, error) {
	config, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"continua": map[string]any{
		"type": "stdio", "command": c.bin, "args": []string{"mcp", "serve", "--project", "demo"},
		"env": map[string]string{"CONTINUA_HOME": c.home, "CONTINUA_AI_PREVIEW": "1", "DATABASE_URL": ""},
	}}})
	if err != nil {
		return nil, err
	}
	cl := &claudeClient{demo: d, dir: dir, config: filepath.Join(dir, "mcp.json"), model: os.Getenv("AI_EVAL_CLAUDE_MODEL")}
	return cl, os.WriteFile(cl.config, config, 0o600)
}

func (cl *claudeClient) info() map[string]any {
	return map[string]any{"provider": "claude-code", "model": cl.model, "tools": "continua mcp serve --project demo"}
}

// prompt tells Claude Code the scope of the question and the form of a citation, as the
// system prompt of the in-app agent does.
func (cl *claudeClient) prompt(q *question) (string, error) {
	kind, id, err := cl.demo.scopeOf(q.Scope)
	if err != nil {
		return "", err
	}
	scope, question := "The question is about all the traces of the project.", withProjectScope(q.Question, time.Now())
	if kind != "project" {
		scope, question = fmt.Sprintf("The question is about the %s with the id %s.", kind, id), q.Question
	}
	return "Answer the question from the recorded agent runs that the continua tools return. " + scope +
		" Cite each trace, span or session that supports the answer as [[trace:<trace id>]], " +
		"[[span:<trace id>/<span_id>]] or [[session:<session id>]], with ids from the tool results only." +
		"\n\nQuestion: " + question, nil
}

// streamLine holds the fields of a line of --output-format stream-json that the eval reads.
type streamLine struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
	Message struct {
		Content []struct {
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
			IsError bool            `json:"is_error"`
		} `json:"content"`
	} `json:"message"`
	Usage struct {
		InputTokens         int64 `json:"input_tokens"`
		CacheReadTokens     int64 `json:"cache_read_input_tokens"`
		CacheCreationTokens int64 `json:"cache_creation_input_tokens"`
		OutputTokens        int64 `json:"output_tokens"`
	} `json:"usage"`
}

func (cl *claudeClient) ask(ctx context.Context, q *question) (answer, error) {
	prompt, err := cl.prompt(q)
	if err != nil {
		return answer{}, err
	}
	args := []string{
		"-p", prompt, "--mcp-config", cl.config, "--strict-mcp-config", "--tools", "",
		"--allowedTools", "mcp__continua", "--output-format", "stream-json", "--verbose", "--no-session-persistence",
		// No settings files of the user, the project or the folder: no hooks, plugins or
		// permissions of the owner's setup take part in the eval.
		"--setting-sources", "",
	}
	if cl.model != "" {
		args = append(args, "--model", cl.model)
	}
	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Dir = cl.dir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return answer{}, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return answer{}, fmt.Errorf("start claude: %w", err)
	}

	a, err := cl.demo.readStream(stdout)
	if err = errors.Join(err, cmd.Wait()); err != nil {
		// Claude Code writes the reason, such as a failed sign-in, as its result.
		return answer{}, fmt.Errorf("claude: %w: %s %s", err, a.Text, stderr.String())
	}
	return a, nil
}

// readStream reads the output of claude -p --output-format stream-json: the answer, its
// usage, and the records that the tool results hold.
func (d *demo) readStream(stream io.Reader) (answer, error) {
	a := answer{Status: "failed"}
	var results strings.Builder
	lines := bufio.NewScanner(stream)
	lines.Buffer(nil, 1<<24)
	for lines.Scan() {
		var line streamLine
		if json.Unmarshal(lines.Bytes(), &line) != nil {
			continue
		}
		for _, part := range line.Message.Content {
			switch part.Type {
			case "tool_use":
				a.ToolCalls++
			case "tool_result":
				results.Write(part.Content)
				if part.IsError {
					a.ToolErrors++
				}
			}
		}
		if line.Type == "result" {
			a.Text = line.Result
			a.InputTokens = line.Usage.InputTokens + line.Usage.CacheReadTokens + line.Usage.CacheCreationTokens
			a.OutputTokens = line.Usage.OutputTokens
			if line.Subtype == "success" && !line.IsError {
				a.Status = "done"
			} else {
				a.Error = line.Subtype
			}
		}
	}
	a.read = d.readIn(results.String())
	return a, lines.Err()
}

// readIn returns the citation keys of the demo records whose ids are in the tool
// results. The results are JSON in JSON, so a span counts when its trace's id and its
// span_id, quoted once or twice, are both there.
func (d *demo) readIn(results string) map[string]bool {
	read := map[string]bool{}
	for trace, spans := range d.spans {
		if !strings.Contains(results, trace) {
			continue
		}
		read["trace:"+trace] = true
		for _, span := range spans {
			if strings.Contains(results, `"`+span+`"`) || strings.Contains(results, `\"`+span+`\"`) {
				read["span:"+trace+"/"+span] = true
			}
		}
	}
	for _, session := range d.sessions {
		if strings.Contains(results, session) {
			read["session:"+session] = true
		}
	}
	return read
}
