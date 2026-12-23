package grok

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// converter turns the updates of a session into the shape of all agents.
type converter struct {
	// paths has the file of each session by its id.
	paths map[string]string
	out   *whole.Session
	model string
	calls map[string]*whole.Call
	// background has the commands that went on in the background, by the id of their task.
	background map[string]*whole.Call

	// host is a line such as "/compact" that Grok itself handles, until something says otherwise.
	host *whole.Prompt
	// prompt and promptIndex are the last prompt, which can come in more than one update.
	prompt      *whole.Prompt
	promptIndex int
	compaction  *whole.Compaction
	// answer is the last one, stream tells it from the next one, and texts are its parts so far.
	answer *whole.Answer
	stream string
	texts  strings.Builder
	// answers are those of the turn so far, ended is when its last call did, and children are the subagents
	// that ended in it. spawned is when each subagent of the session started.
	answers  []*whole.Answer
	ended    time.Time
	children []string
	spawned  map[string]int64
}

func read(path string, paths map[string]string) (*whole.Session, error) {
	about := summaryOf(path)
	c := converter{
		paths: paths, spawned: map[string]int64{}, model: cmp.Or(about.Model, agentlog.UnknownModel), calls: map[string]*whole.Call{}, background: map[string]*whole.Call{},
		out: &whole.Session{Folder: about.Info.Cwd, Branch: about.Branch, Title: strings.TrimSpace(cmp.Or(about.GeneratedTitle, about.SessionSummary))},
	}
	if len(about.Remotes) > 0 {
		c.out.Remote = about.Remotes[0]
	}
	var servers struct {
		MCP map[string]json.RawMessage `json:"mcp_server_fingerprints"`
	}
	_ = readJSON(filepath.Join(filepath.Dir(path), serversFile), &servers) // Without it the servers are not known.
	for _, name := range slices.Sorted(maps.Keys(servers.MCP)) {
		c.out.Listing(agentlog.MCPServer, name)
	}
	if err := whole.ReadLines(c.out, path, c.line); err != nil {
		return nil, err
	}
	c.endAnswer()
	return c.out, nil
}

// line takes an update and returns its type when it is not a known one.
func (c *converter) line(l *line) (unknown string) {
	u, at := &l.Params.Update, milli(l.Params.Meta.At)
	switch u.Type {
	case "user_message_chunk":
		c.asked(u, at)
	case "agent_message_chunk":
		c.answerOf(l, at)
		c.texts.WriteString(textOf(u.Content))
	case "tool_call":
		c.answerOf(l, at)
		c.call(u, at)
	case "tool_call_update":
		c.result(u, at)
	case "task_completed":
		if call := c.background[u.Task.ID]; call != nil {
			call.Output, call.ExitCode, call.Cut, call.End = u.Task.Output, u.Task.ExitCode, u.Task.Truncated, at
			call.Mark = markOf(u.Task.ExitCode)
		}
	case "subagent_spawned":
		c.spawned[u.ChildSessionID] = l.Params.Meta.At
	case "rewind_marker":
		c.prompt = nil // The next prompt has the number of the one that it replaces.
	case "subagent_finished":
		c.children = append(c.children, u.ChildSessionID)
	case "auto_compact_completed":
		c.endAnswer()
		c.compaction = &whole.Compaction{ID: fmt.Sprintf("compaction %d", l.Params.Meta.At), Trigger: "auto", At: at}
		c.compaction.Copy = fmt.Sprintf("%s %d", c.compaction.ID, u.TokensBefore)
		c.out.Add(whole.Event{Compaction: c.compaction})
	case "model_changed":
		c.model = cmp.Or(u.NewModelID, c.model)
	case "turn_completed":
		c.turn(u, at)
	default:
		if !quiet[u.Type] {
			return u.Type
		}
	}
	return ""
}

var reminder = regexp.MustCompile(`</?system-reminder>\n?`)

func (c *converter) asked(u *update, at time.Time) {
	text := strings.TrimSpace(textOf(u.Content))
	if c.prompt != nil && u.Meta.Prompt != nil && *u.Meta.Prompt == c.promptIndex {
		c.prompt.Text = strings.TrimSpace(c.prompt.Text + "\n" + text) // An image comes in an update of its own.
		return
	}
	c.endAnswer()
	c.prompt = nil
	if u.Meta.Interjection { // The user typed it during the turn, which goes on.
		text = typedIn(u.Content, text)
		c.ended = at
	} else {
		c.answers, c.children, c.ended = nil, nil, time.Time{}
	}
	sum := sha256.Sum256([]byte(text))
	id := fmt.Sprintf("prompt %d %x", at.UnixMilli(), sum[:8])
	prompt := &whole.Prompt{ID: id, Copy: id, At: at, Typed: !u.Meta.Synthetic, Text: text}
	if u.Meta.Synthetic {
		prompt.Text = strings.TrimSpace(reminder.ReplaceAllString(text, ""))
	}
	c.model = cmp.Or(u.Meta.ModelID, c.model)
	if u.Meta.Host {
		if strings.HasPrefix(text, "/compact") && c.compaction != nil && c.compaction == c.out.Events[len(c.out.Events)-1].Compaction {
			c.compaction.Trigger = "manual" // Grok writes what the user typed after it.
		}
		c.host = prompt
		return
	}
	c.host = nil
	if u.Meta.Prompt != nil {
		c.prompt, c.promptIndex = prompt, *u.Meta.Prompt
	}
	c.out.Add(whole.Event{Prompt: prompt})
}

var interjected = regexp.MustCompile(`(?s)<user_query>(.*)</user_query>`)

// typedIn returns what the user typed during a turn, without what Grok tells the model about it.
func typedIn(content json.RawMessage, text string) string {
	var shown struct {
		Meta struct {
			Text string `json:"displayText"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(content, &shown) // Another version has it only in the text.
	if shown.Meta.Text != "" {
		return shown.Meta.Text
	}
	if found := interjected.FindStringSubmatch(text); found != nil {
		return strings.TrimSpace(found[1])
	}
	return text
}

// answerOf finds the answer that an update is a part of.
func (c *converter) answerOf(l *line, at time.Time) {
	meta := &l.Params.Meta
	stream := fmt.Sprintf("%s %d", meta.Prompt, meta.Stream)
	if c.answer != nil && stream == c.stream {
		c.answer.End = at
		return
	}
	c.endAnswer()
	if c.host != nil {
		c.out.Add(whole.Event{Prompt: c.host})
		c.host = nil
	}
	c.prompt = nil
	c.answer = &whole.Answer{ID: "answer " + stream, Model: c.model, Start: cmp.Or(milli(meta.Stream), at), End: at}
	if meta.Prompt != "" && meta.Stream > 0 {
		c.answer.Copy = stream
	}
	// The model began to work when the turn started, or when the last call ended.
	if asked := cmp.Or(c.ended, milli(meta.Turn)); !asked.IsZero() && asked.Before(c.answer.Start) {
		c.answer.Start = asked
	}
	c.stream = stream
	c.answers = append(c.answers, c.answer)
	c.out.Add(whole.Event{Answer: c.answer})
}

func (c *converter) endAnswer() {
	if c.answer != nil {
		c.answer.Text = strings.TrimSpace(c.texts.String())
	}
	c.answer, c.stream = nil, ""
	c.texts.Reset()
}

func (c *converter) call(u *update, at time.Time) {
	call := &whole.Call{
		ID: u.ToolCallID, Answer: c.answer.ID, Name: cmp.Or(u.Meta.Tool.Name, u.Title), Input: string(u.RawInput), Title: whole.TitleOf(u.RawInput), Start: at,
	}
	c.calls[call.ID] = call
	c.out.Add(whole.Event{Call: call})
	var in struct {
		Command    string          `json:"command"`
		TargetFile string          `json:"target_file"`
		FilePath   string          `json:"file_path"`
		ToolName   string          `json:"tool_name"`
		ToolInput  json.RawMessage `json:"tool_input"`
	}
	_ = json.Unmarshal(u.RawInput, &in) // A field of another type stays empty.
	switch call.Name {
	case "run_terminal_command":
		call.Command(in.Command, c.out.Folder)
	case "read_file":
		call.Reads = []string{in.TargetFile}
	case "search_replace", "write":
		call.Changes = []string{cmp.Or(in.FilePath, in.TargetFile)}
	case "use_tool":
		if in.ToolName != "" {
			call.Name = "mcp__" + in.ToolName // It has the server before the tool.
			call.Input, call.Title = string(in.ToolInput), whole.TitleOf(in.ToolInput)
		}
	}
}

func markOf(exit *int) agentlog.Mark {
	switch {
	case exit == nil:
		return agentlog.NoResult
	case *exit != 0:
		return agentlog.Failed
	default:
		return agentlog.OK
	}
}

// The words are those that the program has. Only its first line says why a call failed.
var (
	byHook    = regexp.MustCompile(`(?i)^[^\n]*\b(?:denied|blocked|cancell?ed) by [^\n]*\bhook\b`)
	refused   = regexp.MustCompile(`(?i)^[^\n]*(?:\bdenied by (?:permission|prompt) policy\b|\bdenied by a .deny. entry\b|\buser (?:rejected|declined|denied)\b)`)
	cancelled = regexp.MustCompile(`(?i)^[^\n]*(?:\buser (?:cancell?ed|interrupted)\b|\bcancell?ed by (?:the )?user\b)`)
	notRun    = regexp.MustCompile("^Tool `[^`]*` (?:was not executed|failed)\\b")
	started   = regexp.MustCompile(`(?m)^subagent_id: ([\w-]+)$`)
)

func (c *converter) result(u *update, at time.Time) {
	call := c.calls[u.ToolCallID]
	if call == nil || u.Status != "completed" && u.Status != "failed" {
		return
	}
	call.End, c.ended = at, at
	out := &u.RawOutput
	call.Output, call.Cut = textOf(u.Content), out.Truncated
	call.Mark = agentlog.OK
	if u.Status == "failed" {
		call.Mark = agentlog.Failed
		switch {
		case byHook.MatchString(call.Output):
			call.Mark = agentlog.HookBlocked
		case refused.MatchString(call.Output):
			call.Mark = agentlog.Denied
		case cancelled.MatchString(call.Output):
			call.Mark = agentlog.Interrupted
		case call.IsCommand && notRun.MatchString(call.Output):
			call.Mark = agentlog.NoResult
		}
	}
	switch out.Type {
	case "Bash":
		call.ExitCode = out.ExitCode
		if out.ExitCode != nil || call.Mark == agentlog.OK { // Without a code somebody or something stopped it.
			call.Mark = markOf(out.ExitCode)
		}
	case "BackgroundTaskStarted":
		call.Mark, call.End = agentlog.NoResult, time.Time{}
		if out.TaskID != "" {
			c.background[out.TaskID] = call
		}
	case "MCP":
		if out.Server != "" && out.Tool != "" {
			call.Name = "mcp__" + out.Server + "__" + out.Tool
		}
		call.Output = cmp.Or(answerOf(out.Output), call.Output)
	case "SubagentCompleted":
		call.Subagent = out.SubagentID
		call.Output = cmp.Or(whole.TextOf(out.Output), call.Output)
	default:
		if id := started.FindStringSubmatch(call.Output); id != nil && call.Name == "spawn_subagent" {
			call.Subagent = id[1]
		}
	}
}

// turn takes the end of a turn. Grok counts the tokens of a turn and not of an answer, so they are with the
// last answer, and those of the others stay unknown.
func (c *converter) turn(u *update, at time.Time) {
	c.endAnswer()
	c.prompt = nil
	models := u.Usage.Models
	if len(models) == 0 && u.Usage.tokens != (tokens{}) {
		models = map[string]tokens{c.model: u.Usage.tokens}
	}
	if len(models) > 0 && u.Usage.Calls > u.Usage.Turns && u.Usage.Turns > 0 {
		models = c.withoutChildren(models, u.Usage.Calls-u.Usage.Turns)
	}
	names := slices.SortedFunc(maps.Keys(models), func(a, b string) int { return cmp.Or(cmp.Compare(models[b].Calls, models[a].Calls), cmp.Compare(a, b)) })
	for i, name := range names {
		if i == 0 && len(c.answers) > 0 {
			for _, answer := range c.answers {
				answer.Model = name
			}
			c.answers[len(c.answers)-1].Tokens = models[name].counts()
		} else if used := models[name].counts(); used != (agentlog.Tokens{}) {
			id := u.PromptID + " " + name
			c.out.Add(whole.Event{Answer: &whole.Answer{ID: "answer " + id, Copy: id, Model: name, Start: at, Tokens: used}})
		}
	}
	if u.StopReason == "error" && u.AgentResult != "" && c.host == nil {
		id := u.PromptID + " error"
		text, _, _ := strings.Cut(strings.TrimSpace(u.AgentResult), "\n") // The next lines can be the answer of the server.
		c.out.Add(whole.Event{Answer: &whole.Answer{ID: "answer " + id, Copy: id, Model: c.model, Start: at, Text: text}})
	}
	c.answers, c.children = nil, nil
}

// withoutChildren takes away what the subagents used that a turn waited for: Grok counts it in both sessions.
// extra is how many answers of the turn were theirs. When they have more, the counts stay as they are.
func (c *converter) withoutChildren(models map[string]tokens, extra int64) map[string]tokens {
	var calls int64
	rest := maps.Clone(models)
	for _, id := range c.children {
		path, ok := c.paths[id]
		if !ok {
			continue // Its files are gone.
		}
		used, err := usageOf(path, c.spawned[id])
		if err != nil {
			continue
		}
		for name, tokens := range used {
			calls += tokens.Calls
			rest[name] = rest[name].without(tokens)
		}
	}
	if calls > extra {
		return models
	}
	return rest
}

// usageOf returns what the turns of a subagent used since it started. One that goes on from another subagent
// has the turns of that one too, with their times.
func usageOf(path string, since int64) (map[string]tokens, error) {
	used := map[string]tokens{}
	var ignored whole.Session
	err := whole.ReadLines(&ignored, path, func(l *line) string {
		if l.Params.Meta.At < since {
			return ""
		}
		for name, more := range l.Params.Update.Usage.Models {
			sum := used[name]
			used[name] = tokens{
				Input: sum.Input + more.Input, Output: sum.Output + more.Output, CacheRead: sum.CacheRead + more.CacheRead,
				CacheWrite: sum.CacheWrite + more.CacheWrite, Calls: sum.Calls + more.Calls,
			}
		}
		return ""
	})
	return used, err
}
