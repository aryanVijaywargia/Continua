package opencode

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// converter turns the rows of a session into the shape of all agents.
type converter struct {
	about   *session
	servers []string
	out     *whole.Session
	// background has the shell commands that went on in the background, by the id of their shell.
	background map[string]*whole.Call
	// byUser has the ids of the messages with which the user ran a command.
	byUser map[string]bool
	// notTyped is what a plugin asked for. It is a request when an answer follows, and not a note before what
	// the user writes.
	notTyped *whole.Prompt
	// working is true while the model works on a request.
	working bool
}

func newConverter(about *session, servers []string) *converter {
	return &converter{
		about: about, servers: servers, background: map[string]*whole.Call{}, byUser: map[string]bool{},
		out: &whole.Session{Version: about.version, Folder: about.directory},
	}
}

// unnamed is the title of a session until the model finds one.
var unnamed = regexp.MustCompile(`^(?:New|Child) session - \d{4}-`)

func (c *converter) finish() *whole.Session {
	if !unnamed.MatchString(c.about.title) {
		c.out.Title = c.about.title
	}
	return c.out
}

// tokens are those of an answer. The input is without what came from the cache, and the output without
// the thinking.
type tokens struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Cache     struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}

func (t *tokens) counts() agentlog.Tokens {
	return agentlog.Tokens{Input: t.Input, CacheWrite: t.Cache.Write, CacheRead: t.Cache.Read, Output: t.Output + t.Reasoning}
}

// failure is an error in the way of OpenCode 1.x, with Name, or of 2.x, with Type. The answer of the
// server that both can have stays out: it can have headers with secrets.
type failure struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Data struct {
		Message string `json:"message"`
	} `json:"data"`
	Message string `json:"message"`
}

func (f *failure) text() string {
	if f == nil || f.Name == "MessageAbortedError" || strings.HasSuffix(f.Type, "interrupted") || strings.HasSuffix(f.Type, "aborted") {
		return ""
	}
	// The next lines can be the answer of the server.
	message, _, _ := strings.Cut(strings.TrimSpace(cmp.Or(f.Data.Message, f.Message)), "\n")
	return strings.TrimSpace(cmp.Or(f.Name, f.Type, "Error") + ": " + message)
}

// answer is a message of the model. OpenCode 1.x has the first fields of the model, and 2.x Model.
type answer struct {
	ParentID string   `json:"parentID"`
	ModelID  string   `json:"modelID"`
	Tokens   tokens   `json:"tokens"`
	Error    *failure `json:"error"`
	Time     times    `json:"time"`
	Model    model    `json:"model"`
	Finish   string   `json:"finish"`
	// Summary is true for an answer of 1.x that is a summary. A compaction of 2.x has the text of it here.
	Summary json.RawMessage `json:"summary"`
}

type model struct {
	ID string `json:"id"`
}

type times struct {
	Created   int64 `json:"created"`
	Start     int64 `json:"start"`
	Ran       int64 `json:"ran"`
	Streamed  int64 `json:"streamed"`
	Completed int64 `json:"completed"`
	End       int64 `json:"end"`
}

// block is a part of a message, in the way of either version.
type block struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	Synthetic bool   `json:"synthetic"`
	// Of a file, of a task for a subagent and of a compaction.
	Filename    string `json:"filename"`
	Description string `json:"description"`
	Auto        *bool  `json:"auto"`
	// Of a tool.
	Tool   string    `json:"tool"`
	CallID string    `json:"callID"`
	Name   string    `json:"name"`
	ID     string    `json:"id"`
	State  toolState `json:"state"`
	Time   times     `json:"time"`
}

type toolState struct {
	Status  string          `json:"status"`
	Input   json.RawMessage `json:"input"`
	Output  string          `json:"output"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Error    json.RawMessage `json:"error"`
	Metadata metadata        `json:"metadata"`
	Time     times           `json:"time"`
}

type metadata struct {
	Exit      *int   `json:"exit"`
	Truncated bool   `json:"truncated"`
	Status    string `json:"status"`
	ShellID   string `json:"shellID"`
	// The session of a subagent, in 1.x and in 2.x.
	SessionID1 string `json:"sessionId"`
	SessionID2 string `json:"sessionID"`
	ToolCalls  []struct {
		Tool   string          `json:"tool"`
		Status string          `json:"status"`
		Input  json.RawMessage `json:"input"`
	} `json:"toolCalls"`
}

// partTypes and messageTypes are those that the reader knows.
var (
	partTypes = map[string]bool{
		"text": true, "tool": true, "reasoning": true, "step-start": true, "step-finish": true, "snapshot": true,
		"patch": true, "file": true, "agent": true, "retry": true, "compaction": true, "subtask": true,
	}
	messageTypes = map[string]bool{
		"user": true, "assistant": true, "synthetic": true, "system": true, "shell": true, "compaction": true,
		"idle": true, "agent-switched": true, "model-switched": true,
	}
)

// parse decodes a row. A field of another type stays empty.
func (c *converter) parse(data json.RawMessage, to any) bool {
	c.out.Records++
	if err := json.Unmarshal(data, to); err != nil {
		if _, ok := err.(*json.UnmarshalTypeError); !ok { //nolint:errorlint // Unmarshal returns it as it is.
			c.out.Records--
			c.out.Skipped++
			return false
		}
		c.out.Unknown(agentlog.MissingField, err.(*json.UnmarshalTypeError).Field) //nolint:errorlint // The same.
	}
	return true
}

func (c *converter) blocks(parts []part) (blocks []block) {
	for i := range parts {
		var b block
		if !c.parse(parts[i].data, &b) {
			continue
		}
		if !partTypes[b.Type] {
			c.out.Unknown(agentlog.BlockType, b.Type)
			continue
		}
		c.out.Known++
		blocks = append(blocks, b)
	}
	return blocks
}

// copyOf is the same for a message in a session and in the copies that forks have of it. They get another
// id, and OpenCode 2.x also gives them another time at which they were complete. calls are the ids of the
// calls in the message.
func copyOf(kind string, at int64, t *times, used *tokens, text string, calls ...string) string {
	sum := sha256.New() // Subagents can start in the same millisecond.
	for _, part := range append(calls, text) {
		fmt.Fprintf(sum, "%d %s", len(part), part)
	}
	return fmt.Sprintf("%s %d %d %x", kind, cmp.Or(t.Created, at), used.Output, sum.Sum(nil)[:8])
}

// own returns a time of a message, or 0 for one that the message got when a fork copied it. created is that
// of the message.
func (c *converter) own(at, created int64) int64 {
	if created < c.about.created && at >= c.about.created {
		return 0
	}
	return at
}

func milli(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

const executedByUser = "The following tool was executed by the user"

// oldMessage takes a message of OpenCode 1.x.
func (c *converter) oldMessage(m *message, parts []part) {
	var about struct {
		Role string `json:"role"`
	}
	if !c.parse(m.data, &about) {
		return
	}
	blocks := c.blocks(parts)
	switch about.Role {
	case "user":
		c.out.Known++
		c.oldPrompt(m, blocks)
	case "assistant":
		c.out.Known++
		var a answer
		_ = json.Unmarshal(m.data, &a) // parse has seen the same.
		if c.byUser[a.ParentID] {
			at := milli(cmp.Or(a.Time.Created, m.at))
			c.out.Add(whole.Event{Elsewhere: &at})
			return
		}
		c.answer(m, &a, blocks)
	default:
		c.out.Unknown(agentlog.RecordType, about.Role)
	}
}

func (c *converter) oldPrompt(m *message, blocks []block) {
	var user struct {
		Time times `json:"time"`
	}
	_ = json.Unmarshal(m.data, &user) // The same.
	var texts, others, notTyped []string
	for i := range blocks {
		switch b := &blocks[i]; b.Type {
		case "text":
			if b.Synthetic {
				c.byUser[m.id] = c.byUser[m.id] || strings.HasPrefix(b.Text, executedByUser)
				notTyped = append(notTyped, b.Text)
				continue
			}
			texts = append(texts, b.Text)
		case "file":
			others = append(others, b.Filename)
		case "subtask":
			others = append(others, b.Description)
		case "compaction":
			trigger := "manual"
			if b.Auto != nil && *b.Auto {
				trigger = "auto"
			}
			c.compaction(m, trigger, &user.Time)
		}
	}
	if len(texts)+len(others) == 0 && !c.byUser[m.id] {
		c.synthetic(m, &user.Time, strings.Join(notTyped, "\n\n"))
		return
	}
	c.prompt(m, &user.Time, texts, others)
}

// notes are the starts of texts that OpenCode itself adds for the model.
var notes = []string{"<background-result", "<fork-notice", "<system-reminder", "<task"}

// synthetic takes a text that a plugin or OpenCode added for the model.
func (c *converter) synthetic(m *message, t *times, text string) {
	text = strings.TrimSpace(text)
	isNote := slices.ContainsFunc(notes, func(start string) bool { return strings.HasPrefix(text, start) })
	if text == "" || isNote || c.working {
		return
	}
	c.notTyped = &whole.Prompt{ID: m.id, Copy: copyOf("synthetic", m.at, t, &tokens{}, text), At: milli(cmp.Or(t.Created, m.at)), Text: text}
}

// prompt adds what the user wrote, or without a text the names of the files that came with it.
func (c *converter) prompt(m *message, t *times, texts, others []string) {
	text := strings.TrimSpace(strings.Join(texts, "\n\n"))
	if text = cmp.Or(text, strings.TrimSpace(strings.Join(others, ", "))); text == "" {
		return
	}
	c.notTyped, c.working = nil, true
	c.out.Add(whole.Event{Prompt: &whole.Prompt{
		ID: m.id, Copy: copyOf("user", m.at, t, &tokens{}, text), At: milli(cmp.Or(t.Created, m.at)), Typed: true, Text: text,
	}})
}

func (c *converter) compaction(m *message, trigger string, t *times) {
	c.out.Add(whole.Event{Compaction: &whole.Compaction{
		ID: m.id + " compaction", Copy: copyOf("compaction", m.at, t, &tokens{}, ""), Trigger: trigger, At: milli(cmp.Or(t.Created, m.at)),
	}})
}

// newMessage takes a message of OpenCode 2.x.
func (c *converter) newMessage(m *message, parts []part) {
	var data struct {
		answer
		Text     string            `json:"text"`
		Content  []json.RawMessage `json:"content"`
		Reason   string            `json:"reason"`
		Metadata struct {
			ShellID   string `json:"shellID"`
			Exit      *int   `json:"exit"`
			State     string `json:"state"`
			Truncated bool   `json:"truncated"`
		} `json:"metadata"`
		Files []struct {
			Name     string `json:"name"`
			Filename string `json:"filename"`
		} `json:"files"`
	}
	if !c.parse(m.data, &data) {
		return
	}
	if !messageTypes[m.kind] {
		c.out.Unknown(agentlog.RecordType, m.kind)
		return
	}
	c.out.Known++
	at := milli(cmp.Or(data.Time.Created, m.at))
	switch m.kind {
	case "user":
		var files []string
		for _, file := range data.Files {
			files = append(files, cmp.Or(file.Name, file.Filename))
		}
		c.prompt(m, &data.Time, []string{strings.TrimPrefix(data.Text, ofSubagent)}, files)
	case "assistant":
		if len(parts) == 0 {
			for _, content := range data.Content {
				parts = append(parts, part{data: content})
			}
		}
		c.answer(m, &data.answer, c.blocks(parts))
	case "compaction":
		c.compaction(m, data.Reason, &data.Time)
	case "shell":
		c.out.Add(whole.Event{Elsewhere: &at})
	case "synthetic":
		if call := c.background[data.Metadata.ShellID]; call != nil && data.Metadata.State != "running" {
			c.ended(call, data.Text, data.Metadata.Exit, data.Metadata.Truncated, at)
		}
		c.synthetic(m, &data.Time, data.Text)
	case "idle":
		c.working = false
	}
}

// ofSubagent is before the task of a subagent.
const ofSubagent = "You are a subagent spawned by another session.\n"

// ended adds the result of a command that went on in the background.
func (c *converter) ended(call *whole.Call, text string, exit *int, cut bool, at time.Time) {
	_, printed, _ := strings.Cut(text, ">\n")
	printed = strings.TrimSuffix(strings.TrimSpace(printed), "</background-result>")
	call.Output, call.Result, call.ExitCode, call.Cut, call.End = printed, nil, exit, cut, at
	call.Mark = agentlog.NoResult
	if exit != nil {
		call.Mark = markOf(*exit)
	}
}

func markOf(exit int) agentlog.Mark {
	if exit != 0 {
		return agentlog.Failed
	}
	return agentlog.OK
}

func (c *converter) answer(m *message, a *answer, blocks []block) {
	if c.notTyped != nil {
		c.out.Add(whole.Event{Prompt: c.notTyped})
	}
	// OpenCode goes on after a summary by itself, with a text that nobody typed.
	c.notTyped, c.working = nil, string(a.Summary) == "true" || a.Finish != "stop" && a.Error == nil
	var texts []string
	for i := range blocks {
		if b := &blocks[i]; b.Type == "text" && !b.Synthetic && strings.TrimSpace(b.Text) != "" {
			texts = append(texts, b.Text)
		}
	}
	if failed := a.Error.text(); failed != "" {
		texts = append(texts, failed)
	}
	created := cmp.Or(a.Time.Created, m.at)
	end := cmp.Or(c.own(a.Time.Streamed, created), c.own(a.Time.Completed, created))
	var calls []string
	for i := range blocks { // OpenCode 1.x completes an answer after its calls.
		if blocks[i].Type != "tool" {
			continue
		}
		calls = append(calls, cmp.Or(blocks[i].CallID, blocks[i].ID))
		if t := blocks[i].State.Time.Start; a.Time.Streamed == 0 && t > 0 && (end == 0 || t < end) {
			end = t
		}
	}
	text := strings.Join(texts, "\n\n")
	c.out.Add(whole.Event{Answer: &whole.Answer{
		ID: m.id, Copy: copyOf("assistant", m.at, &a.Time, &a.Tokens, text, calls...), Model: cmp.Or(a.ModelID, a.Model.ID),
		Start: milli(created), End: milli(end), Tokens: a.Tokens.counts(),
		Text: text,
	}})
	for i := range blocks {
		if blocks[i].Type == "tool" {
			c.call(m, &blocks[i], created)
		}
	}
}

func (c *converter) call(m *message, b *block, created int64) {
	t := &b.Time
	if t.Created == 0 && t.Ran == 0 {
		t = &b.State.Time
	}
	start := cmp.Or(c.own(cmp.Or(t.Ran, t.Start, t.Created), created), created)
	end := cmp.Or(t.Completed, t.End)
	if end > 0 {
		end = cmp.Or(c.own(end, created), start)
	}
	state := &b.State
	tool := cmp.Or(b.Tool, b.Name)
	call := &whole.Call{
		ID: cmp.Or(b.CallID, b.ID, m.id), Answer: m.id, Name: c.nameOf(tool), Input: string(state.Input), Title: whole.TitleOf(state.Input),
		Start: milli(start), End: milli(end), Cut: state.Metadata.Truncated,
		Subagent: cmp.Or(state.Metadata.SessionID1, state.Metadata.SessionID2),
	}
	c.out.Add(whole.Event{Call: call})
	c.arguments(call, tool, state.Input)
	switch state.Status {
	case "completed":
		call.Mark = agentlog.OK
		if tool == "invalid" { // The model wrote the call in a wrong way.
			call.Mark = agentlog.Failed
		}
		call.Output = state.Output
		var texts, printed []string
		for _, content := range state.Content {
			if content.Type == "text" {
				texts = append(texts, content.Text)
				if !strings.HasPrefix(content.Text, "Exit code: ") {
					printed = append(printed, content.Text)
				}
			}
		}
		if len(texts) > 0 {
			call.Output = strings.Join(texts, "\n")
			result := strings.Join(printed, "\n")
			call.Result = &result
		}
		if call.IsCommand {
			c.finished(call, &state.Metadata)
		}
	case "error":
		call.Output = errorText(state.Error)
		call.Mark = markOfError(state.Error, call.Output)
		if call.IsCommand && call.Mark == agentlog.Failed {
			call.Mark = agentlog.NoResult // The error is about the call, and the shell has none to give.
		}
	default: // It runs, or OpenCode ended before it.
		call.End, call.Mark = time.Time{}, agentlog.NoResult
	}
	for i, inner := range state.Metadata.ToolCalls {
		mark := agentlog.OK
		if inner.Status != "completed" {
			mark = agentlog.Failed
		}
		c.out.Add(whole.Event{Call: &whole.Call{
			ID: fmt.Sprintf("%s/%d", call.ID, i+1), Answer: m.id, Name: innerName(inner.Tool), Input: string(inner.Input),
			Title: whole.TitleOf(inner.Input), Start: call.Start, End: call.End, Mark: mark,
		}})
	}
}

// arguments takes what the arguments of the tools of OpenCode say.
func (c *converter) arguments(call *whole.Call, tool string, input json.RawMessage) {
	var in struct {
		Command  string `json:"command"`
		Workdir  string `json:"workdir"`
		FilePath string `json:"filePath"`
		Path     string `json:"path"`
		Name     string `json:"name"`
		ID       string `json:"id"`
	}
	_ = json.Unmarshal(input, &in) // A field of another type stays empty.
	file := cmp.Or(in.FilePath, in.Path)
	switch tool {
	case "bash", "shell":
		call.Command(in.Command, cmp.Or(in.Workdir, c.about.directory))
	case "read":
		call.Reads = []string{file}
	case "edit", "write", "multiedit":
		call.Changes = []string{file}
	case "skill":
		call.Skill = cmp.Or(in.Name, in.ID)
	}
}

// finished says how a command went that OpenCode calls completed, also when it failed.
func (c *converter) finished(call *whole.Call, about *metadata) {
	switch {
	case about.Status == "running":
		call.Mark = agentlog.NoResult
		if about.ShellID != "" {
			c.background[about.ShellID] = call
		}
	case about.Exit != nil:
		call.ExitCode, call.Mark = about.Exit, markOf(*about.Exit)
	case strings.Contains(call.Output, "User aborted the command"):
		call.Mark = agentlog.Interrupted
	case strings.Contains(call.Output, "terminated command after exceeding timeout"):
		call.Mark = agentlog.Failed
	default:
		call.Mark = agentlog.NoResult
	}
}

func errorText(value json.RawMessage) string {
	if text := whole.TextOf(value); text != "" {
		return text
	}
	var f failure
	_ = json.Unmarshal(value, &f) // Then there is no text.
	return cmp.Or(f.Message, f.Data.Message)
}

func markOfError(value json.RawMessage, text string) agentlog.Mark {
	var f failure
	_ = json.Unmarshal(value, &f) // OpenCode 1.x has only a text.
	switch {
	case strings.HasPrefix(f.Type, "permission."),
		strings.HasPrefix(text, "The user rejected permission to use"),
		strings.HasPrefix(text, "The user has specified a rule which prevents you"):
		return agentlog.Denied
	case strings.HasSuffix(f.Type, "interrupted"), text == "Tool execution aborted":
		return agentlog.Interrupted
	default:
		return agentlog.Failed
	}
}
