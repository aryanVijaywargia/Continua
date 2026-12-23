package pi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// entry is a line of a session. The thinking of the model is in no field, so it is never kept.
type entry struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	// Cwd is in the first line.
	Cwd string `json:"cwd"`
	// Name is the title that the user or an extension gave.
	Name    string  `json:"name"`
	Message message `json:"message"`
	// Usage and Model are those of an answer that is not in the chat, such as a summary.
	Usage usage  `json:"usage"`
	Model string `json:"model"`
}

type message struct {
	Role string `json:"role"`
	// Timestamp is the start of an answer, and the end of a call.
	Timestamp  int64           `json:"timestamp"`
	DurationMs float64         `json:"durationMs"`
	Content    json.RawMessage `json:"content"`
	// Of the system prompt.
	Sections struct {
		Skills   string `json:"skills"`
		Codemode string `json:"codemode"`
	} `json:"sections"`
	// Of an answer.
	Model        string `json:"model"`
	Usage        usage  `json:"usage"`
	StopReason   string `json:"stopReason"`
	ErrorMessage string `json:"errorMessage"`
	// Of the result of a call.
	ToolCallID string `json:"toolCallId"`
	IsError    bool   `json:"isError"`
	Details    struct {
		Truncation struct {
			Truncated bool `json:"truncated"`
		} `json:"truncation"`
	} `json:"details"`
	Nested struct {
		Calls []nested `json:"calls"`
	} `json:"nestedCalls"`
}

// nested is a call that a program of the model made.
type nested struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Status     string          `json:"status"`
	Arguments  json.RawMessage `json:"arguments"`
	DurationMs float64         `json:"durationMs"`
	Error      string          `json:"error"`
}

// usage are the tokens of an answer: the input is without what came from the cache, and the output has
// the thinking.
type usage struct {
	Input        int64 `json:"input"`
	Output       int64 `json:"output"`
	CacheRead    int64 `json:"cacheRead"`
	CacheWrite   int64 `json:"cacheWrite"`
	CacheWrite1h int64 `json:"cacheWrite1h"`
}

func (u *usage) counts() agentlog.Tokens {
	return agentlog.Tokens{Input: u.Input, CacheWrite: u.CacheWrite, CacheRead: u.CacheRead, Output: u.Output}
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// converter turns the lines of a session into the shape of all agents.
type converter struct {
	out   *whole.Session
	calls map[string]*whole.Call
	// inside has the calls that programs made, by the ID of the call that ran the program.
	inside map[string][]whole.Event
	// skill is the one that the user started with the last prompt, until the model answers.
	skill string
}

func read(path string) (*whole.Session, error) {
	c := converter{out: &whole.Session{}, calls: map[string]*whole.Call{}, inside: map[string][]whole.Event{}}
	if err := whole.ReadLines(c.out, path, c.entry); err != nil {
		return nil, err
	}
	c.sort()
	return c.out, nil
}

// sort puts the calls of a program after the call that ran it.
func (c *converter) sort() {
	if len(c.inside) == 0 {
		return
	}
	events := make([]whole.Event, 0, len(c.out.Events)+len(c.inside))
	for _, event := range c.out.Events {
		events = append(events, event)
		if event.Call != nil {
			events = append(events, c.inside[event.Call.ID]...)
		}
	}
	c.out.Events = events
}

// entry takes a line and returns its type when it is not a known one.
func (c *converter) entry(e *entry) (unknown string) {
	at := timeOf(e.Timestamp)
	switch e.Type {
	case "session":
		c.out.Folder = e.Cwd
	case "session_info":
		c.out.Title = strings.TrimSpace(e.Name)
	case "message":
		return c.message(e, at)
	case "compaction":
		c.beside(e, at)
		c.out.Add(whole.Event{Compaction: &whole.Compaction{ID: e.ID + " compaction", Copy: e.copyKey(), At: at}})
	case "usage", "branch_summary":
		c.beside(e, at)
	case "model_change", "thinking_level_change", "context_edit", "custom", "custom_message", "label":
	default:
		return e.Type
	}
	return ""
}

// copyKey is the same for an entry in a session and in its forks: Pi copies the lines as they are.
func (e *entry) copyKey() string {
	if e.ID == "" { // Pi gives an old session its ids when somebody opens it.
		return ""
	}
	return e.ID + " " + e.Timestamp
}

// beside adds an answer that the model gave to Pi and not to the user, for its tokens.
func (c *converter) beside(e *entry, at time.Time) {
	if used := e.Usage.counts(); used != (agentlog.Tokens{}) {
		c.out.Add(whole.Event{Answer: &whole.Answer{
			ID: e.ID, Copy: e.copyKey(), Model: cmp.Or(e.Model, c.model()), Start: at, Tokens: used, CacheWriteLong: e.Usage.CacheWrite1h,
		}})
	}
}

// model returns the one of the last answer.
func (c *converter) model() string {
	for i := len(c.out.Events) - 1; i >= 0; i-- {
		if answer := c.out.Events[i].Answer; answer != nil {
			return answer.Model
		}
	}
	return agentlog.UnknownModel
}

func (c *converter) message(e *entry, at time.Time) (unknown string) {
	m := &e.Message
	switch m.Role {
	case "system":
		c.system(m)
	case "user":
		c.prompt(e, at)
	case "assistant":
		c.answer(e, at)
	case "toolResult":
		c.result(m, at)
	case "bashExecution": // The user ran a command.
		c.out.Add(whole.Event{Elsewhere: &at})
	case "custom", "branchSummary", "compactionSummary":
	default:
		return "message/" + m.Role
	}
	return ""
}

var (
	listedSkill = regexp.MustCompile(`(?s)<skill>\s*<name>([^<]+)</name>(.*?)</skill>`)
	description = regexp.MustCompile(`(?s)<description>\s*[^<\s]`)
	server      = regexp.MustCompile(`(?m)^- mcp__([\w.-]+)`)
	// typedSkill is what Pi makes of "/skill:<name> <request>".
	typedSkill = regexp.MustCompile(`(?s)^<skill name="([^"]+)" location="[^"]*">\n.*?\n</skill>(?:\n\n(.+))?$`)
)

// system takes the skills and the MCP servers from the system prompt.
func (c *converter) system(m *message) {
	for _, skill := range listedSkill.FindAllStringSubmatch(m.Sections.Skills, -1) {
		c.out.ShowSkill(strings.TrimSpace(skill[1]), description.MatchString(skill[2]))
	}
	for _, name := range server.FindAllStringSubmatch(m.Sections.Codemode, -1) {
		c.out.Listing(agentlog.MCPServer, name[1])
	}
}

// blocks returns the parts of a message, whose content can also be a text.
func (c *converter) blocks(m *message) (blocks []block) {
	if text := whole.TextOf(m.Content); text != "" {
		return []block{{Type: "text", Text: text}}
	}
	_ = json.Unmarshal(m.Content, &blocks) // A field of another type stays empty.
	for i := range blocks {
		switch blocks[i].Type {
		case "text", "thinking", "image", "toolCall":
		default:
			c.out.Unknown(agentlog.BlockType, blocks[i].Type)
		}
	}
	return blocks
}

func textIn(blocks []block, separator string) string {
	var texts []string
	for i := range blocks {
		if blocks[i].Type == "text" && blocks[i].Text != "" {
			texts = append(texts, blocks[i].Text)
		}
	}
	return strings.Join(texts, separator)
}

func (c *converter) prompt(e *entry, at time.Time) {
	c.skill = ""
	blocks := c.blocks(&e.Message)
	text := textIn(blocks, "\n\n")
	if skill := typedSkill.FindStringSubmatch(text); skill != nil {
		c.skill = skill[1]
		text = "/skill:" + skill[1] + " " + skill[2]
	}
	if text = strings.TrimSpace(text); text == "" && len(blocks) > 0 {
		text = "[" + blocks[0].Type + "]"
	}
	c.out.Add(whole.Event{Prompt: &whole.Prompt{ID: e.ID, Copy: e.copyKey(), At: cmp.Or(milli(e.Message.Timestamp), at), Typed: true, Text: text}})
}

func (c *converter) answer(e *entry, at time.Time) {
	m := &e.Message
	blocks := c.blocks(m)
	text := textIn(blocks, "\n\n")
	if m.StopReason == "error" {
		// The next lines can be the answer of the server.
		message, _, _ := strings.Cut(strings.TrimSpace(m.ErrorMessage), "\n")
		text = strings.TrimSpace(text + "\n\n" + message)
	}
	start, end := milli(m.Timestamp), at
	if !start.IsZero() && m.DurationMs > 0 {
		end = start.Add(took(m.DurationMs))
	}
	c.out.Add(whole.Event{Answer: &whole.Answer{
		ID: e.ID, Copy: e.copyKey(), Model: cmp.Or(m.Model, agentlog.UnknownModel), Start: cmp.Or(start, at), End: end,
		Tokens: m.Usage.counts(), CacheWriteLong: m.Usage.CacheWrite1h, Text: text, Skill: c.skill,
	}})
	c.skill = ""
	for i := range blocks {
		if blocks[i].Type == "toolCall" {
			c.call(e, i, &blocks[i], end)
		}
	}
}

func (c *converter) call(e *entry, n int, b *block, at time.Time) {
	call := &whole.Call{
		ID: cmp.Or(b.ID, e.ID+"/"+strconv.Itoa(n)), Answer: e.ID, Name: b.Name, Input: string(b.Arguments), Title: whole.TitleOf(b.Arguments), Start: at,
	}
	c.calls[call.ID] = call
	c.out.Add(whole.Event{Call: call})
	var in struct {
		Command string `json:"command"`
		Path    string `json:"path"`
	}
	_ = json.Unmarshal(b.Arguments, &in) // The same.
	switch b.Name {
	case "bash", "powershell":
		call.Command(in.Command, c.out.Folder)
	case "read":
		call.Reads = []string{in.Path}
	case "edit", "write":
		call.Changes = []string{in.Path}
	}
}

// status is what Pi adds at the end of the output of a command that failed.
var status = regexp.MustCompile(`(?:^|\n\n)Command (?:exited with code (-?\d+)|(aborted)|timed out after [^\n]*)$`)

// Pi asks nobody before it runs a command. An extension can, and it chooses the words: these are the ones
// of the examples that come with Pi.
var (
	byUser  = regexp.MustCompile(`(?i)^(?:blocked|denied|rejected) by (?:the )?user\b`)
	blocked = regexp.MustCompile(`(?i)\bblocked\b`)
)

const noOutput = "(no output)"

func (c *converter) result(m *message, at time.Time) {
	call := c.calls[m.ToolCallID]
	if call == nil {
		return
	}
	call.End = cmp.Or(milli(m.Timestamp), at)
	if m.DurationMs > 0 {
		call.Start = call.End.Add(-took(m.DurationMs))
	}
	call.Output, call.Cut = textIn(c.blocks(m), "\n"), m.Details.Truncation.Truncated
	call.Mark = agentlog.OK
	if m.IsError {
		call.Mark = agentlog.Failed
	}
	if call.IsCommand {
		finish(call)
	}
	for i := range m.Nested.Calls {
		c.nested(call, i, &m.Nested.Calls[i])
	}
}

// finish says how a command ended. Only the end of a failed one has the exit code.
func finish(call *whole.Call) {
	if call.Mark == agentlog.OK {
		call.ExitCode = new(int)
		if call.Output == noOutput {
			call.Output = ""
		}
		return
	}
	found := status.FindStringSubmatchIndex(call.Output)
	if found == nil { // Pi did not run it.
		switch {
		case byUser.MatchString(call.Output):
			call.Mark = agentlog.Denied
		case blocked.MatchString(call.Output):
			call.Mark = agentlog.HookBlocked
		default:
			call.Mark = agentlog.NoResult
		}
		return
	}
	printed := strings.TrimSuffix(call.Output[:found[0]], noOutput)
	call.Result = &printed
	if found[2] >= 0 {
		if code, err := strconv.Atoi(call.Output[found[2]:found[3]]); err == nil {
			call.ExitCode = &code
		}
	}
	if found[4] >= 0 {
		call.Mark = agentlog.Interrupted
	}
}

// nested adds a call that ran inside another one. Only how long it took is known, not when it started.
func (c *converter) nested(outer *whole.Call, i int, n *nested) {
	call := &whole.Call{
		ID: cmp.Or(n.ID, fmt.Sprintf("%s/%d", outer.ID, i+1)), Answer: outer.Answer, Name: n.Name, Input: string(n.Arguments), Title: whole.TitleOf(n.Arguments),
		Start: outer.Start, End: outer.Start.Add(took(n.DurationMs)), Mark: agentlog.OK, Output: n.Error,
	}
	if n.Status != "ok" {
		call.Mark = agentlog.Failed
	}
	c.inside[outer.ID] = append(c.inside[outer.ID], whole.Event{Call: call})
}

func took(ms float64) time.Duration {
	return time.Duration(ms * float64(time.Millisecond)).Round(time.Millisecond)
}

func milli(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func timeOf(text string) time.Time {
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}
	}
	return at.UTC()
}
