package cursor

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// line is a line of a transcript.
type line struct {
	// Role is empty for a line that is not a message, and Type says what that is.
	Role    string `json:"role"`
	Type    string `json:"type"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	// Status and Error are those of a turn that ended.
	Status string `json:"status"`
	Error  string `json:"error"`
}

type block struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

func (l *line) blocks() (blocks []block) {
	if text := whole.TextOf(l.Message.Content); text != "" {
		return []block{{Type: "text", Text: text}}
	}
	_ = json.Unmarshal(l.Message.Content, &blocks) // Another shape has nothing to show.
	return blocks
}

// converter turns the lines of a transcript into the shape of all agents.
type converter struct {
	out   *whole.Session
	model string
	at    time.Time
	lines int
	// tagged is true when Cursor marked what the user typed. Then other text of the user is its own.
	tagged bool
	// waiting is text of the user without the mark. It is a request only when an answer comes next.
	waiting  *whole.Prompt
	untagged []*whole.Prompt
	// children has the subagents of the session by their prompt.
	children map[string][]string

	// hash is that of the messages so far, and first the one at the end of the first turn.
	hash   hash.Hash
	first  string
	turns  int
	copies []copied
}

// copied is something that a copy of the session can have too, with the hash of all until there.
type copied struct {
	to  *string
	sum string
}

func read(path, in string, about summary) (*whole.Session, error) {
	c := converter{
		out: &whole.Session{Folder: in, Title: strings.TrimSpace(about.title)}, model: cmp.Or(about.model, agentlog.UnknownModel),
		children: childrenOf(path), hash: sha256.New(),
	}
	if err := whole.ReadLines(c.out, path, c.line); err != nil {
		return nil, err
	}
	if !c.tagged {
		c.ask()
	}
	for _, prompt := range c.untagged {
		prompt.Typed = !c.tagged
	}
	c.copy()
	c.times(changed(path))
	return c.out, nil
}

// childrenOf returns the ids of the subagents that a session started, by their prompt.
func childrenOf(path string) map[string][]string {
	project, id := place(path)
	children := map[string][]string{}
	files, _ := filepath.Glob(filepath.Join(literal.Replace(filepath.Join(project, transcripts, id, subagentsName)), "*"+suffix))
	for _, file := range files {
		var prompt string
		_ = whole.LookFor(file, func(l *line) bool { // Without it nothing says which call it is of.
			if l.Role == "user" {
				prompt, _ = asked(l.blocks())
			}
			return prompt != ""
		})
		if prompt != "" {
			_, child := place(file)
			children[prompt] = append(children[prompt], child)
		}
	}
	return children
}

// line takes a line and returns its type when it is not a known one.
func (c *converter) line(l *line) (unknown string) {
	switch {
	case l.Role == "user":
		c.count(l)
		c.prompt(l.blocks())
	case l.Role == "assistant":
		c.ask()
		c.count(l)
		if c.turns == 1 {
			c.first = c.sum()
		}
		c.answer(l.blocks())
	case l.Role != "":
		return l.Role
	case l.Type == "turn_ended":
		if text, _, _ := strings.Cut(strings.TrimSpace(l.Error), "\n"); l.Status == "error" && text != "" {
			c.ask()
			c.out.Add(whole.Event{Answer: &whole.Answer{ID: fmt.Sprintf("error %d", c.lines), Model: c.model, Text: text}})
		}
	case l.Type != "metadata": // It has a summary of the session.
		return cmp.Or(l.Type, "none")
	}
	return ""
}

func (c *converter) count(l *line) {
	c.lines++
	c.hash.Write([]byte(l.Role))
	c.hash.Write(l.Message.Content)
}

func (c *converter) sum() string { return hex.EncodeToString(c.hash.Sum(nil)[:16]) }

var (
	query = regexp.MustCompile(`(?s)<user_query>(.*)</user_query>`)
	stamp = regexp.MustCompile(`<timestamp>\s*\w+, (\w{3})\w* (\d{1,2}), (\d{4}),? (?:at )?(\d{1,2}:\d{2})(?:[\s\x{202f}]([AP]M))?(?: \(UTC(?:([+-])(\d{1,2})(?::?(\d{2}))?)?\))?\s*</timestamp>`)
	// context is what Cursor adds to a prompt.
	context = func() *regexp.Regexp {
		tags := []string{
			"timestamp", "user_info", "project_layout", "rules", "always_applied_workspace_rules", "agent_requestable_workspace_rules",
			"user_rules", "agent_skills", "available_skills", "manually_attached_skills", "cloud_instructions", "cloud_task_instructions",
			"open_and_recently_viewed_files", "system_reminder", "system-reminder", "instructions_update", "mcp_instructions",
			"mcp_file_system", "mcp_file_system_servers", "git_status", "agent_transcripts", "cursor_rules_context", "attached_files",
			"image_files", "external_links", "system_notification", "task_notification", "agent_notification",
		}
		for i, tag := range tags {
			tags[i] = "<" + tag + `(?:\s[^>]*)?>.*?</` + tag + ">"
		}
		return regexp.MustCompile("(?s)" + strings.Join(tags, "|"))
	}()
)

// asked returns what the user typed, and whether Cursor marked it.
func asked(blocks []block) (text string, tagged bool) {
	var typed, other []string
	for i := range blocks {
		if found := query.FindStringSubmatch(blocks[i].Text); found != nil {
			typed = append(typed, strings.TrimSpace(found[1]))
		} else {
			other = append(other, blocks[i].Text)
		}
	}
	if typed != nil {
		return strings.TrimSpace(strings.Join(typed, "\n")), true
	}
	return strings.TrimSpace(context.ReplaceAllString(strings.Join(other, "\n"), "")), false
}

// timeOf returns the time that Cursor writes before a prompt, or zero. It has no seconds.
func timeOf(text string) time.Time {
	found := stamp.FindStringSubmatch(text)
	if found == nil {
		return time.Time{}
	}
	hours, _ := strconv.Atoi(found[7])
	minutes, _ := strconv.Atoi(found[8])
	offset := (hours*60 + minutes) * 60
	if found[6] == "-" {
		offset = -offset
	}
	zone := time.FixedZone("", offset)
	if !strings.Contains(found[0], "(UTC") {
		zone = time.Local
	}
	layout, clock := "Jan 2 2006 15:04", found[4]
	if found[5] != "" {
		layout, clock = "Jan 2 2006 3:04 PM", clock+" "+found[5]
	}
	at, err := time.ParseInLocation(layout, strings.Join([]string{found[1], found[2], found[3], clock}, " "), zone)
	if err != nil {
		return time.Time{}
	}
	return at.UTC()
}

func (c *converter) prompt(blocks []block) {
	text, tagged := asked(blocks)
	c.tagged = c.tagged || tagged
	if c.waiting != nil && !c.tagged {
		c.ask()
	}
	c.waiting = nil
	if text == "" && !tagged {
		return
	}
	prompt := &whole.Prompt{ID: fmt.Sprintf("prompt %d", c.lines), Typed: true, Text: text}
	for i := range blocks {
		prompt.At = cmp.Or(prompt.At, timeOf(blocks[i].Text))
	}
	if !tagged {
		c.waiting = prompt
		return
	}
	c.add(prompt)
}

// ask adds the text that waits for an answer.
func (c *converter) ask() {
	if c.waiting != nil {
		c.untagged = append(c.untagged, c.waiting)
		c.add(c.waiting)
		c.waiting = nil
	}
}

func (c *converter) add(prompt *whole.Prompt) {
	c.turns++
	c.out.Add(whole.Event{Prompt: prompt})
	c.mark(&prompt.Copy)
}

// mark notes something that a copy of the session has too.
func (c *converter) mark(to *string) {
	if c.turns > 0 {
		c.copies = append(c.copies, copied{to, c.sum()})
	}
}

// copy names what a copy of the session has too. The user can give one prompt to several models at once, so
// a session is only a copy when it has the same first turn, with the time of its prompt.
func (c *converter) copy() {
	first := slices.IndexFunc(c.out.Events, func(e whole.Event) bool { return e.Prompt != nil })
	if c.first == "" || first < 0 || c.out.Events[first].Prompt.At.IsZero() {
		return
	}
	for i := range c.copies {
		*c.copies[i].to = c.first + " " + c.copies[i].sum
	}
}

// redacted is what Cursor writes for thinking that it does not show.
var redacted = regexp.MustCompile(`(?:\s*\[REDACTED\])+\s*$`)

func (c *converter) answer(blocks []block) {
	answer := &whole.Answer{ID: fmt.Sprintf("answer %d", c.lines), Model: c.model}
	c.out.Add(whole.Event{Answer: answer})
	c.mark(&answer.Copy)
	var texts []string
	for i := range blocks {
		switch b := &blocks[i]; b.Type {
		case "text":
			texts = append(texts, redacted.ReplaceAllString(b.Text, ""))
		case "tool_use":
			c.call(b, fmt.Sprintf("call %d.%d", c.lines, i), answer.ID)
		default:
			c.out.Unknown(agentlog.BlockType, cmp.Or(b.Type, "none"))
		}
	}
	answer.Text = strings.TrimSpace(strings.Join(texts, "\n"))
}

// patched finds the files of a patch.
var patched = regexp.MustCompile(`(?m)^\*{3} (?:Add|Update|Delete) File: (.+)$`)

func (c *converter) call(b *block, id, answer string) {
	call := &whole.Call{ID: id, Answer: answer, Name: b.Name, Input: string(b.Input), Title: whole.TitleOf(b.Input), Untold: true}
	c.out.Add(whole.Event{Call: call})
	var in struct {
		Command   string          `json:"command"`
		Folder    string          `json:"working_directory"`
		Path      string          `json:"path"`
		File      string          `json:"file_path"`
		Target    string          `json:"target_file"`
		Notebook  string          `json:"target_notebook"`
		Prompt    string          `json:"prompt"`
		Server    string          `json:"server"`
		Tool      string          `json:"toolName"`
		Arguments json.RawMessage `json:"arguments"`
	}
	_ = json.Unmarshal(b.Input, &in) // A field of another type stays empty.
	file := cmp.Or(in.Path, in.File, in.Target, in.Notebook)
	switch b.Name {
	case "Shell":
		call.Command(in.Command, cmp.Or(in.Folder, c.out.Folder))
	case "Read":
		call.Reads = []string{file}
	case "Write", "StrReplace", "Delete", "EditNotebook":
		call.Changes = []string{file}
	case "ApplyPatch":
		patch := cmp.Or(whole.TextOf(b.Input), string(b.Input))
		for _, found := range patched.FindAllStringSubmatch(patch, -1) {
			call.Changes = append(call.Changes, strings.TrimSpace(found[1]))
		}
		if call.Input = patch; len(call.Changes) > 0 {
			call.Title = call.Changes[0]
		}
	case "CallMcpTool":
		if in.Server != "" && in.Tool != "" {
			call.Name = "mcp__" + in.Server + "__" + in.Tool
			call.Input, call.Title = string(in.Arguments), whole.TitleOf(in.Arguments)
		}
	case "Task":
		prompt := strings.TrimSpace(in.Prompt)
		if children := c.children[prompt]; len(children) > 0 {
			call.Subagent, c.children[prompt] = children[0], children[1:]
		}
	}
}

// times gives each event the time of the prompt before it, the only one that Cursor writes. A session without
// any has the time of its file.
func (c *converter) times(file time.Time) {
	for i := range c.out.Events {
		if prompt := c.out.Events[i].Prompt; prompt != nil && !prompt.At.IsZero() {
			c.at = prompt.At
			break
		}
	}
	c.at = cmp.Or(c.at, file)
	for i := range c.out.Events {
		switch e := &c.out.Events[i]; {
		case e.Prompt != nil:
			e.Prompt.At = cmp.Or(e.Prompt.At, c.at)
			c.at = e.Prompt.At
		case e.Answer != nil:
			e.Answer.Start = c.at
		case e.Call != nil:
			e.Call.Start, e.Call.End = c.at, c.at // Without an end it would seem to go on.
		}
	}
}

var other = regexp.MustCompile(`[^a-zA-Z0-9]+`)

// nameOf returns the name that Cursor has for a folder.
func nameOf(in string) string { return strings.Trim(other.ReplaceAllString(in, "-"), "-") }

// inFolder are the arguments with a file or a folder.
var inFolder = []string{"path", "file_path", "target_file", "working_directory", "target_directory", "target_notebook"}

// folderIn returns the folder with this name for Cursor in which a call of a transcript has a file, or "".
// Only an argument for a file says it, or a command: a text can have a path with something at its end.
func folderIn(path, name string) (in string) {
	_ = whole.LookFor(path, func(l *line) bool { // What can't be read says nothing, and opening the session shows why.
		if l.Role != "assistant" {
			return false
		}
		for _, b := range l.blocks() {
			var input map[string]json.RawMessage
			_ = json.Unmarshal(b.Input, &input) // A patch is a text.
			for _, key := range inFolder {
				in = cmp.Or(in, above(whole.TextOf(input[key]), name))
			}
			for _, found := range patched.FindAllStringSubmatch(whole.TextOf(b.Input), -1) {
				in = cmp.Or(in, above(strings.TrimSpace(found[1]), name))
			}
			if b.Name == "Shell" {
				for _, found := range inCommand.FindAllStringSubmatch(whole.TextOf(input["command"]), -1) {
					in = cmp.Or(in, above(found[1], name))
				}
			}
		}
		return in != ""
	})
	return in
}

var (
	inCommand = regexp.MustCompile(`(?:^|[\s"'=(])((?:/|[A-Za-z]:[\\/])[^\s"'<>|;&),:]+)`)
	windows   = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	slashes   = regexp.MustCompile(`([\\/])[\\/]+`)
)

// above returns the folder with this name for Cursor in which a file is, or "".
func above(file, name string) string {
	isSame := func(in string) bool { return nameOf(in) == name }
	if windows.MatchString(file) {
		isSame = func(in string) bool { return strings.EqualFold(nameOf(in), name) } // The letter of the drive can be small.
	} else if !strings.HasPrefix(file, "/") {
		return ""
	}
	file = slashes.ReplaceAllString(file, "$1")
	for i := 1; i <= len(file) && i <= 4096; i++ {
		if (i == len(file) || file[i] == '/' || file[i] == '\\') && isSame(file[:i]) {
			if strings.ContainsRune(`/\*.,:;?!`, rune(file[i-1])) {
				continue // It is more likely a pattern, or the end of a sentence.
			}
			return file[:i]
		}
	}
	return ""
}
