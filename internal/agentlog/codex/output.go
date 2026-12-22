package codex

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

// result is what the output of a call says about a shell command.
type result struct {
	// code is nil when the output does not have it.
	code *int
	// session names the command while it runs, for later calls that wait for it.
	session string
	// output is what the command printed.
	output string
	// known is true when the output has the form of a result.
	known bool
}

var (
	exitLine = regexp.MustCompile(`^(?:Process exited with code|Exit code:) (-?\d+)$`)
	// sessionName is a name that Codex gives to a running command.
	sessionName = regexp.MustCompile(`^\d{1,20}$`)
	sessionLine = regexp.MustCompile(`^Process running with session ID (\d+)$`)
	// commandEnd is where the lines after "Command:" start. The command can have several lines.
	commandEnd = regexp.MustCompile(`\n(?:Chunk ID|Wall time): `)
	// wallTime is before the result of an MCP tool, and before the words for a stopped call.
	wallTime = regexp.MustCompile(`^Wall time:? [\d.]+ seconds\n(?:Output:\n?)?`)
	// rejected is in the error of a command that a rule or a person refused.
	rejected = regexp.MustCompile(`\bRejected\(\\?"`)
	// errorWord is at the start of a text that may tell of an error.
	errorWord = regexp.MustCompile(`^[Ee]rror: `)
	// cut is where Codex left out a part of an output.
	cut = regexp.MustCompile(`…\d+ (?:tokens|chars) truncated…|(?m:^\.\.\. command output truncated for persistence \.\.\.$|^Warning: truncated output )|^Total output lines: \d+\n`)
)

// imageData is the content of an image in a text. It is not kept.
var imageData = regexp.MustCompile(`(data:[\w/+.-]{1,40};base64,|"data"\s*:\s*")[A-Za-z0-9+/=]{100,}`)

// parseResult reads the output of a direct call of a shell tool. The lines above "Output:" are
// from Codex, and all after it is from the command.
func parseResult(text string) result {
	if strings.HasPrefix(text, "{") {
		return parseOldResult(text)
	}
	rest := text
	if strings.HasPrefix(rest, "Command: ") {
		end := commandEnd.FindStringIndex(rest)
		if end == nil {
			return result{output: text}
		}
		rest = rest[end[0]+1:]
	}
	var r result
	for rest != "" {
		line, after, _ := strings.Cut(rest, "\n")
		rest = after
		if line == "Output:" {
			r.output, r.known = rest, r.code != nil || r.session != ""
			return r
		}
		if code := exitLine.FindStringSubmatch(line); code != nil {
			if n, err := strconv.Atoi(code[1]); err == nil {
				r.code = &n
			}
			continue
		}
		if id := sessionLine.FindStringSubmatch(line); id != nil {
			r.session = id[1]
			continue
		}
		if !isResultLine(line) {
			break
		}
	}
	return result{output: text}
}

func isResultLine(line string) bool {
	for _, start := range []string{"Chunk ID: ", "Wall time: ", "Original token count: ", "Total output lines: "} {
		if strings.HasPrefix(line, start) {
			return true
		}
	}
	return false
}

func parseOldResult(text string) result {
	var old struct {
		Output   string `json:"output"`
		Metadata *struct {
			ExitCode *int `json:"exit_code"`
		} `json:"metadata"`
	}
	if json.Unmarshal([]byte(text), &old) != nil || old.Metadata == nil || old.Metadata.ExitCode == nil {
		return result{output: text}
	}
	return result{code: old.Metadata.ExitCode, output: old.Output, known: true}
}

// parsePrinted finds the result of a command that a program printed whole.
func parsePrinted(texts []string) result {
	found := result{}
	for _, text := range texts {
		var printed struct {
			WallTime *float64        `json:"wall_time_seconds"`
			ExitCode *int            `json:"exit_code"`
			Session  json.RawMessage `json:"session_id"`
			Output   *string         `json:"output"`
		}
		if json.Unmarshal([]byte(text), &printed) != nil || printed.WallTime == nil || printed.Output == nil {
			continue
		}
		if found.known {
			return result{} // Two results: nothing says which one is that of the command.
		}
		found = result{code: printed.ExitCode, output: *printed.Output, known: true}
		if session := numberOf(printed.Session); sessionName.MatchString(session) {
			found.session = session
		}
	}
	return found
}

// script is the output of a program. Its first part is about the program, never about the
// commands that it ran.
type script struct {
	status string
	// cell names the program while it runs, for later calls that wait for it.
	cell string
	// texts is what the program printed, and at the end its error.
	texts []string
}

var scriptStart = regexp.MustCompile(`^Script (completed|failed|terminated|running with cell ID ([\w-]{1,64}))\nWall time [\d.]+ seconds\nOutput:\n?`)

func parseScript(texts []string) (script, bool) {
	if len(texts) == 0 {
		return script{}, false
	}
	start := scriptStart.FindStringSubmatch(texts[0])
	if start == nil {
		return script{}, false
	}
	s := script{status: start[1], cell: start[2]}
	if rest := texts[0][len(start[0]):]; rest != "" {
		s.texts = append(s.texts, rest)
	}
	s.texts = append(s.texts, texts[1:]...)
	if len(s.texts) == 0 {
		s.texts = []string{""}
	}
	if s.status == "failed" {
		s.texts[len(s.texts)-1] = strings.TrimPrefix(s.texts[len(s.texts)-1], "Script error:\n")
	}
	return s, true
}

// refusal says whether a call did not run, or did not end, because somebody stopped it. No
// field says so: the words come in the place of a result. Behind a line such as "Output:" are
// the words of a command or a tool, and there only those for a stopped MCP call count.
func refusal(text string) (agentlog.Mark, bool) {
	result := wallTime.FindString(text)
	text = text[len(result):]
	for _, start := range []string{"user rejected MCP tool call", "MCP tool call cancelled"} {
		if strings.HasPrefix(text, start) {
			return agentlog.Denied, true
		}
	}
	if strings.Contains(result, "\nOutput:") {
		return "", false // The rest is from the tool.
	}
	switch {
	case strings.HasPrefix(text, "Command blocked by PreToolUse hook"), strings.HasPrefix(text, "Tool call blocked by PreToolUse hook"):
		return agentlog.HookBlocked, true
	case strings.HasPrefix(text, "aborted by user"):
		return agentlog.Interrupted, true
	}
	for _, start := range []string{
		"exec command rejected by user", "patch rejected", "rejected by user", "This action was rejected", "The user rejected",
	} {
		if strings.HasPrefix(text, start) {
			return agentlog.Denied, true
		}
	}
	line, _, _ := strings.Cut(text, "\n")
	if strings.Contains(line, " failed") && rejected.MatchString(line) {
		return agentlog.Denied, true
	}
	return "", false
}

// failed reports whether the text is Codex's own error about a call.
func failed(text string) bool {
	for _, start := range []string{
		"unsupported call", "unsupported custom tool call", "failed to parse function arguments", "apply_patch verification failed",
		"exec_command failed", "write_stdin failed", "tool call error", "tool call failed",
	} {
		if strings.HasPrefix(text, start) {
			return true
		}
	}
	return false
}

// toolResult is the result of an MCP tool, as an item has it and as a program can print it.
type toolResult struct {
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"isError"`
	Error   bool            `json:"is_error"`
}

func (r *toolResult) failed() bool { return r.IsError || r.Error }
