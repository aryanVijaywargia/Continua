package codex

import (
	"cmp"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/build"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// shellTools are the tools that run a shell command, from the oldest versions to the newest.
var shellTools = setOf("exec_command", "shell_command", "shell", "container.exec", "local_shell")

// call adds a tool call. It has the mark no_result until its result comes.
func (r *reader) call(p *payload, at time.Time) {
	id := cmp.Or(p.CallID, p.ID, "call:"+strconv.FormatInt(r.state.Seq+1, 10))
	if r.Step(id) != nil {
		return
	}
	r.answer("answer:"+id, at)
	s := &build.Step{Step: agentlog.Step{
		SourceID: id, Kind: agentlog.Tool, Name: toolName(p.Namespace, p.Name), Message: r.state.Message, Start: at, Mark: agentlog.NoResult,
	}}
	input := textOf(p.Arguments)
	title := ""
	var args arguments
	switch p.Type {
	case "function_call":
		_ = json.Unmarshal([]byte(input), &args) // A field of another type stays empty.
	case "custom_tool_call":
		input = textOf(p.Input)
		if s.Name == "exec" {
			title = r.program(s, input)
		}
	case "local_shell_call":
		s.Name, input = "local_shell", string(p.Action)
		_ = json.Unmarshal(p.Action, &args)
	case "tool_search_call":
		s.Name, input = "tool_search", string(p.Arguments)
		_ = json.Unmarshal(p.Arguments, &args)
	default: // These have no result of their own.
		s.Name, input = strings.TrimSuffix(p.Type, "_call"), string(p.Action)
		_ = json.Unmarshal(p.Action, &args)
		s.Mark, s.End = agentlog.OK, at
	}
	if shellTools[s.Name] && s.Line == "" {
		s.Line = args.line()
	}
	s.Command = s.Line != ""
	s.Skill = skillOf(s.Line)
	switch {
	case s.Name == "write_stdin" && args.SessionID != nil:
		r.waitFor(id, r.state.Running[numberOf(args.SessionID)])
	case s.Name == "wait":
		r.waitFor(id, r.state.Cells[numberOf(args.CellID)])
	}
	r.Add(s)
	r.Text(agentlog.Input, s.Seq, at, input)
	r.Text(agentlog.StepTitle, s.Seq, at, cmp.Or(s.Line, title, args.title(), patchTitle(input)))
	if s.Command {
		r.Ran(s, nil)
	}
}

// program makes the step of a program the one tool call that the program has, and returns
// its title.
func (r *reader) program(s *build.Step, source string) string {
	p := parseProgram(source)
	if p.tool == "" {
		return ""
	}
	s.Name, s.Line = p.tool, p.line
	r.state.Programs = append(r.state.Programs[max(0, len(r.state.Programs)-maxPrograms+1):], s.SourceID)
	r.waitFor(s.SourceID, r.state.Running[p.session])
	return p.title
}

func (r *reader) waitFor(call, other string) {
	if other != "" {
		r.state.Waits[call] = other
	}
}

var (
	// skillFile is a skill in a folder of skills. A repository can have such a file elsewhere.
	skillFile = regexp.MustCompile(`/skills/(?:\.system/)?([\w.-]+)/SKILL\.md\b`)
	patchFile = regexp.MustCompile(`(?m)^\*{3} (?:Add|Update|Delete) File: (.+)$`)
)

// skillOf returns the skill whose file a command reads: that is how the model starts one.
func skillOf(line string) string {
	name := skillFile.FindStringSubmatch(line)
	if name == nil {
		return ""
	}
	if parsed := shell.Parse(line); len(parsed.Commands) == 0 || !parsed.ReadsOnly() {
		return ""
	}
	return name[1]
}

// patchTitle returns the first file of a patch.
func patchTitle(input string) string {
	if file := patchFile.FindStringSubmatch(input); file != nil {
		return file[1]
	}
	return ""
}

// ending is how a call ended.
type ending struct {
	mark   agentlog.Mark
	at     time.Time
	output string
	// size is that of the output before it was cut, or 0.
	size int64
	// code is that of a shell command, or nil.
	code *int
}

func markOf(code int) agentlog.Mark {
	switch {
	case code < 0: // Codex stopped the command.
		return agentlog.Interrupted
	case code == 0:
		return agentlog.OK
	default:
		return agentlog.Failed
	}
}

// end ends a call.
func (r *reader) end(s *build.Step, e *ending) {
	s.Mark, s.End = e.mark, e.at
	r.Change(s)
	r.outputOf(s, e.output, e.size, e.at)
	switch {
	case e.mark == agentlog.NoResult:
	case e.mark == agentlog.Interrupted && slices.Contains(r.state.Programs, s.SourceID):
		// The item of the call that was stopped still comes.
		r.state.Stopped = s.SourceID
	default:
		r.forget(s.SourceID)
	}
	delete(r.printed, s.SourceID)
	if !s.Command {
		return
	}
	if e.mark != agentlog.OK && e.mark != agentlog.Failed {
		r.Ran(s, nil)
		return
	}
	result := &shell.Result{
		Output: e.output, Marked: e.mark == agentlog.Failed, ExitCode: e.code, Cut: e.size > 0 || cut.MatchString(e.output),
	}
	r.Ran(s, result)
}

// output reads the output of a call, as the model got it.
func (r *reader) output(p *payload, at time.Time) {
	r.state.Open = false
	s := r.Step(p.CallID)
	if s == nil {
		return
	}
	texts := textsOf(p.Output)
	if other := r.state.Waits[p.CallID]; other != "" {
		delete(r.state.Waits, p.CallID)
		r.waited(s, r.Step(other), texts, at)
		return
	}
	if id := startedAgent(texts); id != "" && s.Name == "spawn_agent" {
		s.StartedSubagent = id
		r.Change(s)
	}
	if s.Mark == agentlog.NoResult { // Else the item had more than this text.
		r.settle(s, texts, at)
	}
}

// waited reads the output of a call that waits for another one, or writes to it. It can end
// both. When the call itself was refused or failed, that says nothing about the other one.
func (r *reader) waited(s, other *build.Step, texts []string, at time.Time) {
	program, isProgram := parseScript(texts)
	if isProgram {
		texts = program.texts
	}
	text := strings.Join(texts, "\n")
	mark, stopped := refusal(text)
	switch {
	case stopped && (!isProgram || s.Name != "wait"):
	case !isProgram && failed(text), isProgram && program.status == "failed" && s.Name != "wait":
		mark, stopped = agentlog.Failed, true
	default:
		mark, stopped = agentlog.OK, false
	}
	if s.Mark == agentlog.NoResult {
		r.end(s, &ending{mark: mark, at: at, output: text})
	}
	if stopped || other == nil || other.Mark != agentlog.NoResult {
		return
	}
	switch {
	case s.Name == "wait" && isProgram: // The output is that of the program.
		r.settleProgram(other, &program, at)
	case s.Name == "wait":
		r.settle(other, texts, at)
	case isProgram && program.cell != "":
		r.state.Cells[program.cell] = other.SourceID
	default:
		found := parseResult(text)
		if isProgram {
			found = parsePrinted(texts)
		}
		if found.known {
			r.ran(other, &found, at)
		}
	}
}

// startedAgent returns the thread of the subagent that a call started. Newer versions have it
// in an item.
func startedAgent(texts []string) string {
	for _, text := range texts {
		var started struct {
			AgentID string `json:"agent_id"`
		}
		if json.Unmarshal([]byte(text), &started) == nil && started.AgentID != "" {
			return started.AgentID
		}
	}
	return ""
}

// settle finds in an output how a call ended.
func (r *reader) settle(s *build.Step, texts []string, at time.Time) {
	if printed, ok := parseScript(texts); ok {
		r.settleProgram(s, &printed, at)
		return
	}
	text := strings.Join(texts, "\n")
	if mark, ok := refusal(text); ok {
		r.end(s, &ending{mark: mark, at: at, output: wallTime.ReplaceAllString(text, "")})
		return
	}
	found := parseResult(text)
	switch {
	case s.Command && found.known:
		r.ran(s, &found, at)
	case s.Name == "write_stdin" && found.known: // The command that it waits for has its result.
		r.end(s, &ending{mark: agentlog.OK, at: at, output: text})
	case failed(text), !s.Command && found.code != nil && *found.code != 0:
		r.end(s, &ending{mark: agentlog.Failed, at: at, output: text})
	case s.Command:
		r.end(s, &ending{mark: agentlog.NoResult, at: at, output: text})
	default:
		r.end(s, &ending{mark: agentlog.OK, at: at, output: wallTime.ReplaceAllString(text, "")})
	}
}

// maxPrinted is how much is kept of the output of a running command. The store must keep it
// whole, or a later pass goes on with less than this one had.
const maxPrinted = 12 << 10

// printed is what a running command printed so far: all in head, or without the middle.
type printed struct {
	head, tail string
	size       int64
	cut        bool
	// changed is true when the batch does not have it yet, and at the time of the last part.
	changed bool
	at      time.Time
}

func (p *printed) add(text string) {
	const head, tail = maxPrinted - maxPrinted/4, maxPrinted / 4
	p.size += int64(len(text))
	switch {
	case p.cut:
		p.tail += text
	case len(p.head)+len(text) <= maxPrinted:
		p.head += text
	default:
		all := p.head + text
		p.head, p.tail, p.cut = all[:head], all, true
	}
	p.tail = p.tail[max(0, len(p.tail)-tail):]
}

// text returns the output, and its size when that is not all of it.
func (p *printed) text() (text string, size int64) {
	if !p.cut {
		return p.head, 0
	}
	return agentlog.LeaveOut(p.head, p.tail, p.size), p.size
}

// printedBy returns what a running command printed so far.
func (r *reader) printedBy(s *build.Step) *printed {
	if p := r.printed[s.SourceID]; p != nil {
		return p
	}
	p := &printed{}
	if r.isRunning(s.SourceID) { // An earlier pass had the first part.
		p.head, p.size = r.Output(s.SourceID)
		if p.cut = p.size > int64(len(p.head)); p.cut {
			p.head, p.tail = agentlog.SplitLeftOut(p.head)
		}
	}
	r.printed[s.SourceID] = p
	return p
}

// notePrinted puts into the batch what the running commands printed.
func (r *reader) notePrinted() {
	for _, id := range slices.Sorted(maps.Keys(r.printed)) {
		s, p := r.Step(id), r.printed[id]
		if s == nil || !p.changed {
			continue
		}
		p.changed = false
		r.Change(s)
		text, size := p.text()
		r.outputOf(s, text, size, p.at)
	}
}

func (r *reader) outputOf(s *build.Step, text string, size int64, at time.Time) {
	if text = imageData.ReplaceAllString(text, "$1…"); text != "" {
		r.Part.Texts = append(r.Part.Texts, agentlog.Text{Role: agentlog.Output, N: s.Seq, At: at, Text: text, Size: size})
	}
}

// ran takes a part of the output of a command, and its end when the part has it.
func (r *reader) ran(s *build.Step, found *result, at time.Time) {
	p := r.printedBy(s)
	p.add(found.output)
	if found.code == nil {
		if found.session != "" {
			r.state.Running[found.session] = s.SourceID
			p.changed, p.at = true, at
		}
		return
	}
	e := &ending{mark: markOf(*found.code), at: at, output: found.output, code: found.code}
	if p.size > int64(len(found.output)) {
		e.output, e.size = p.text()
	}
	r.end(s, e)
}

func (r *reader) isRunning(call string) bool {
	for _, running := range r.state.Running {
		if running == call {
			return true
		}
	}
	return false
}

func (r *reader) settleProgram(s *build.Step, printed *script, at time.Time) {
	if printed.cell != "" {
		r.state.Cells[printed.cell] = s.SourceID
		return
	}
	e := &ending{mark: agentlog.OK, at: at, output: strings.Join(printed.texts, "\n")}
	switch {
	case printed.status == "terminated":
		e.mark = agentlog.Interrupted
	case printed.status == "failed" && s.Name == "exec":
		e.mark = agentlog.Failed
	case printed.status == "failed":
		e.mark = markOfError(printed.texts[len(printed.texts)-1])
	}
	if s.Name != "exec_command" {
		for _, text := range printed.texts {
			var result toolResult
			if strings.HasPrefix(s.Name, "mcp__") && json.Unmarshal([]byte(text), &result) == nil && result.failed() {
				e.mark, _ = refusal(textOf(result.Content))
				e.mark = cmp.Or(e.mark, agentlog.Failed)
			}
		}
		r.end(s, e)
		return
	}
	if found := parsePrinted(printed.texts); found.known {
		r.ran(s, &found, at)
		return
	}
	if printed.status != "failed" { // The end of the program says nothing about the command.
		e.mark = agentlog.NoResult
	}
	r.end(s, e)
}

// markOfError returns the mark of the only call of a program that failed with this error. The
// program can also fail after the call, and then nothing says how that one ended.
func markOfError(text string) agentlog.Mark {
	text = strings.TrimPrefix(text, "Error: ")
	if mark, ok := refusal(text); ok {
		return mark
	}
	if failed(text) {
		return agentlog.Failed
	}
	return agentlog.NoResult
}

// item reads something that Codex did. The item of a direct call has the id of the call. In a
// program each call has an id of its own.
func (r *reader) item(p *payload, at time.Time) {
	i := p.Item
	end := at
	if p.CompletedMS != 0 {
		end = time.UnixMilli(p.CompletedMS).UTC()
	}
	done := itemStep{id: i.ID, start: end, ending: ending{mark: agentlog.OK, at: end}}
	switch {
	case p.StartedMS != 0:
		done.start = time.UnixMilli(p.StartedMS).UTC()
	case i.Duration != nil:
		done.start = end.Add(-time.Duration(i.Duration.Secs)*time.Second - time.Duration(i.Duration.Nanos))
	}
	if i.Status == "failed" {
		done.mark = agentlog.Failed
	}
	switch i.Type {
	case "CommandExecution":
		if i.Source == "user_shell" || i.Source == "unified_exec_interaction" {
			return // The user ran it, or it is another call that waits for the command.
		}
		done.name, done.line, done.output, done.code = "exec_command", shellLine(i.Command), i.Output, i.ExitCode
		switch {
		case i.Status == "declined":
			done.mark, done.code = agentlog.Denied, nil
		case i.ExitCode != nil:
			done.mark = markOf(*i.ExitCode)
		default:
			return // It did not start, and the output of the call says why.
		}
	case "McpToolCall":
		done.name, done.input = toolName("mcp__"+i.Server, i.Tool), string(i.Arguments)
		var result toolResult
		_ = json.Unmarshal(i.Result, &result)
		done.output = textOf(result.Content)
		if i.Error != nil {
			done.output = i.Error.Message
		}
		if result.failed() {
			done.mark = agentlog.Failed
		}
	case "DynamicToolCall":
		done.name, done.input = i.Tool, string(i.Arguments)
	case "FileChange":
		done.name, done.input, done.title = "apply_patch", string(i.Changes), firstKey(i.Changes)
		done.output = cmp.Or(i.Stderr, i.Stdout)
		if i.Status == "declined" {
			done.mark = agentlog.Denied
		}
	case "SubAgentActivity", "CollabAgentToolCall":
		r.agent(i, done.start)
		return
	default:
		return
	}
	if mark, ok := refusal(done.output); ok && done.mark == agentlog.Failed && done.code == nil {
		done.mark = mark
	}
	r.done(&done)
}

func firstKey(object json.RawMessage) string {
	decoder := json.NewDecoder(strings.NewReader(string(object)))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return ""
	}
	key, err := decoder.Token()
	if err != nil {
		return ""
	}
	name, _ := key.(string)
	return name
}

// itemStep is the step that an item describes.
type itemStep struct {
	ending
	id, name, input, title string
	// line is that of a shell command.
	line  string
	start time.Time
}

// done ends the call that the item belongs to, or adds a step for a call of a program that
// makes several.
func (r *reader) done(i *itemStep) {
	s := r.Step(i.id)
	if s == nil {
		s = r.programOf(i)
	}
	if s == nil {
		s = r.Add(&build.Step{
			Step: agentlog.Step{
				SourceID: i.id, Kind: agentlog.Tool, Name: i.name, Message: cmp.Or(r.state.Message, r.unique(i.id)), Start: i.start,
				Mark: agentlog.NoResult,
			},
			Line: i.line,
		})
		r.Text(agentlog.Input, s.Seq, i.start, cmp.Or(i.input, i.line))
		r.Text(agentlog.StepTitle, s.Seq, i.start, cmp.Or(i.line, i.title))
	}
	switch s.Mark {
	case agentlog.Denied, agentlog.HookBlocked, agentlog.Interrupted:
		r.forget(s.SourceID)
		return
	}
	if s.Line == "" && i.line != "" {
		s.Line = i.line
		r.Text(agentlog.StepTitle, s.Seq, s.Start, i.line)
	}
	if s.Line != "" {
		s.Command, s.Skill = true, cmp.Or(s.Skill, skillOf(s.Line))
	}
	r.end(s, &i.ending)
}

// programOf returns the last program whose only call can be this one: it ran when the call
// started. One with the same command comes before one that computed its command.
func (r *reader) programOf(i *itemStep) *build.Step {
	var found *build.Step
	for _, id := range slices.Backward(r.state.Programs) {
		s := r.Step(id)
		if s == nil || s.Name != i.name || i.start.Before(s.Start.Add(-time.Second)) {
			continue
		}
		if !s.End.IsZero() && i.start.After(s.End) && id != r.state.Stopped {
			continue
		}
		if s.Line == i.line {
			return s
		}
		if s.Line == "" && found == nil {
			found = s
		}
	}
	return found
}

// agent notes which subagent a call started.
func (r *reader) agent(i *item, at time.Time) {
	id := i.AgentThreadID
	switch {
	case i.Type == "CollabAgentToolCall" && i.Tool == "spawn_agent" && len(i.ReceiverIDs) > 0:
		id = i.ReceiverIDs[0]
	case i.Type != "SubAgentActivity" || i.Kind != "started":
		return
	}
	s := r.Step(i.ID)
	if s == nil {
		s = r.programOf(&itemStep{name: "spawn_agent", start: at})
	}
	if s != nil && id != "" {
		s.StartedSubagent = id
		r.Change(s)
	}
}
