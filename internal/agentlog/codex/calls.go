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
	skills := r.skillsOf(s.Line, args.Workdir)
	if p.Type == "custom_tool_call" && toolName(p.Namespace, p.Name) == "exec" {
		skills = r.skillsOfProgram(id, input, skills)
	}
	if len(skills) > 0 {
		s.Skill = skills[0]
	}
	switch {
	case s.Name == "write_stdin" && args.SessionID != nil:
		r.waitFor(id, waitingFor{Call: r.state.Running[numberOf(args.SessionID)]})
	case s.Name == "wait":
		r.waitFor(id, r.state.Cells[numberOf(args.CellID)])
	}
	r.Add(s)
	r.alsoUsed(skills, at)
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
	r.state.Programs = append(r.state.Programs[max(0, len(r.state.Programs)-maxPrograms+1):], programCall{ID: s.SourceID, Proof: p.proof})
	r.waitFor(s.SourceID, waitingFor{Call: r.state.Running[p.session], Proof: p.proof})
	return p.title
}

func (r *reader) waitFor(call string, other waitingFor) {
	if other.Call != "" {
		r.state.Waits[call] = other
	}
}

var patchFile = regexp.MustCompile(`(?m)^\*{3} (?:Add|Update|Delete) File: (.+)$`)

// skillsOf returns the skills whose files a line prints: that is how the model starts one.
func (r *reader) skillsOf(line, folder string) (skills []string) {
	for _, file := range build.SkillFiles(line, folder) {
		for _, skill := range r.skillsIn(file) {
			if !slices.Contains(skills, skill) {
				skills = append(skills, skill)
			}
		}
	}
	return skills
}

// skillsOfProgram adds the skills whose files the commands of a program print. The items of
// these commands do not count them again.
func (r *reader) skillsOfProgram(id, source string, skills []string) []string {
	for _, command := range commandsOf(source) {
		for _, skill := range r.skillsOf(command.line, command.folder) {
			if !slices.Contains(skills, skill) {
				skills = append(skills, skill)
			}
		}
	}
	r.state.Read = append(r.state.Read[max(0, len(r.state.Read)-maxPrograms+1):], programSkills{ID: id, Skills: skills})
	return skills
}

// notCounted returns the skills of an item without those that the program counts which ran it.
// That is the last program before the item, or one that started together with it.
func (r *reader) notCounted(skills []string, i *itemStep) []string {
	if len(skills) == 0 {
		return nil
	}
	message := ""
	for _, program := range slices.Backward(r.state.Read) {
		s := r.Step(program.ID)
		if s == nil || i.start.Before(s.Start.Add(-time.Second)) {
			continue
		}
		if message != "" && s.Message != message {
			break
		}
		if !i.start.Before(s.Start) { // Else an earlier one can have run it.
			message = s.Message
		}
		skills = slices.DeleteFunc(skills, func(skill string) bool { return slices.Contains(program.Skills, skill) })
	}
	return skills
}

// skillsIn returns the skill that has this file. The folder can have another name than the skill,
// and says nothing of its plugin. When it can be from several skills, it returns them all, because
// nobody should take one of them for unused.
func (r *reader) skillsIn(file string) []string {
	parts := strings.Split(file, "/")
	if len(parts) < 2 {
		return nil
	}
	named := r.state.Named[parts[len(parts)-2]]
	if len(named) == 0 {
		if skill := build.SkillOf(file); skill != "" {
			return []string{skill}
		}
		return nil
	}
	if len(named) == 1 {
		return named
	}
	var ofPlugin, own []string
	for _, name := range named {
		if plugin, _, ok := strings.Cut(name, ":"); !ok {
			own = append(own, name)
		} else if slices.Contains(parts, plugin) {
			ofPlugin = append(ofPlugin, name)
		}
	}
	switch {
	case len(ofPlugin) == 1 && (len(own) == 0 || slices.Contains(parts, "plugins")):
		return ofPlugin
	case len(ofPlugin) == 0 && len(own) == 1 && len(own) < len(named):
		return own
	}
	return named
}

// alsoUsed notes the skills of a command after the first one, which is that of its step.
func (r *reader) alsoUsed(skills []string, at time.Time) {
	for _, skill := range skills[min(1, len(skills)):] {
		r.Part.Invoked = append(r.Part.Invoked, agentlog.Invoked{Skill: skill, At: at})
	}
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
	case e.mark == agentlog.Interrupted && slices.ContainsFunc(r.state.Programs, func(p programCall) bool { return p.ID == s.SourceID }):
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
	if other, ok := r.state.Waits[p.CallID]; ok {
		delete(r.state.Waits, p.CallID)
		r.waited(s, other, texts, at)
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
func (r *reader) waited(s *build.Step, waiting waitingFor, texts []string, at time.Time) {
	other := r.Step(waiting.Call)
	program, isProgram := parseScript(texts)
	if isProgram {
		texts = program.texts
	}
	text := strings.Join(texts, "\n")
	mark, stopped := refusal(text)
	switch {
	case stopped && (!isProgram || s.Name != "wait"):
	case !isProgram && failed(text):
		mark, stopped = agentlog.Failed, true
	case isProgram && s.Name != "wait" && program.status == "failed":
		mark, stopped = markOfError(program.texts, waiting.Proof), true
	case isProgram && s.Name != "wait" && program.cell == "" && !waiting.Proof.Returns:
		mark, stopped = agentlog.NoResult, false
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
	case s.Name == "wait" && !waiting.Polls: // The output is that of the program.
		if isProgram {
			r.settleProgram(other, &program, waiting.Proof, at)
		} else {
			r.settle(other, texts, at)
		}
	case isProgram && program.cell != "":
		waiting.Polls = true
		r.state.Cells[program.cell] = waiting
	default:
		var found result
		switch {
		case !isProgram && s.Name != "wait":
			found = parseResult(text)
		case waiting.Proof.Prints:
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
		r.settleProgram(s, &printed, r.proofOf(s.SourceID), at)
		return
	}
	text := strings.Join(texts, "\n")
	if mark, ok := refusal(text); ok {
		r.end(s, &ending{mark: mark, at: at, output: wallTime.ReplaceAllString(text, "")})
		return
	}
	found := parseResult(text)
	isShell := s.Command || shellTools[s.Name]
	switch {
	case isShell && found.known:
		r.ran(s, &found, at)
	case s.Name == "write_stdin" && found.known: // The command that it waits for has its result.
		r.end(s, &ending{mark: agentlog.OK, at: at, output: text})
	case failed(text), s.Name == "apply_patch" && found.code != nil && *found.code != 0:
		r.end(s, &ending{mark: agentlog.Failed, at: at, output: text})
	case isShell:
		r.end(s, &ending{mark: agentlog.NoResult, at: at, output: text})
	default:
		e := &ending{mark: agentlog.OK, at: at, output: wallTime.ReplaceAllString(text, "")}
		if errorWord.MatchString(e.output) { // The tool can have failed, and can have quoted an error.
			e.mark = agentlog.NoResult
		}
		r.end(s, e)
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

// settleProgram reads the output of the program that made the call s.
func (r *reader) settleProgram(s *build.Step, printed *script, proves proof, at time.Time) {
	if printed.cell != "" {
		r.state.Cells[printed.cell] = waitingFor{Call: s.SourceID, Proof: proves}
		return
	}
	e := &ending{mark: agentlog.NoResult, at: at, output: strings.Join(printed.texts, "\n")}
	isMCP := strings.HasPrefix(s.Name, "mcp__")
	if proves.Prints {
		if found := parsePrinted(printed.texts); s.Name == "exec_command" && found.known {
			r.ran(s, &found, at)
			return
		}
		if mark, ok := printedMark(printed.texts); isMCP && ok {
			e.mark = mark
			r.end(s, e)
			return
		}
	}
	switch {
	case printed.status == "terminated":
		e.mark = agentlog.Interrupted
	case printed.status == "failed" && s.Name == "exec":
		e.mark = agentlog.Failed
	case printed.status == "failed":
		e.mark = markOfError(printed.texts, proves)
	case s.Name == "exec":
		e.mark = agentlog.OK
	case s.Name != "exec_command" && !isMCP && proves.Returns:
		// The others return also when they failed, and only what they returned says so.
		e.mark = agentlog.OK
	}
	r.end(s, e)
}

// printedMark returns how the call of an MCP tool ended whose result a program printed.
func printedMark(texts []string) (mark agentlog.Mark, ok bool) {
	for _, text := range texts {
		var printed toolResult
		if json.Unmarshal([]byte(text), &printed) != nil || printed.Content == nil {
			continue
		}
		if ok {
			return "", false // Nothing says which one is that of the call.
		}
		mark, ok = agentlog.OK, true
		if printed.failed() {
			mark, _ = refusal(textOf(printed.Content))
			mark = cmp.Or(mark, agentlog.Failed)
		}
	}
	return mark, ok
}

// markOfError returns the mark of the only call of a program that failed and printed its error
// last. The program can also fail after the call, and then nothing says how that one ended.
func markOfError(texts []string, proves proof) agentlog.Mark {
	if !proves.Fails {
		return agentlog.NoResult
	}
	text := strings.TrimPrefix(texts[len(texts)-1], "Error: ")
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
		done.start, done.started = time.UnixMilli(p.StartedMS).UTC(), true
	case i.Duration != nil:
		done.start, done.started = end.Add(-time.Duration(i.Duration.Secs)*time.Second-time.Duration(i.Duration.Nanos)), true
	}
	if i.Status == "failed" {
		done.mark = agentlog.Failed
	}
	switch i.Type {
	case "CommandExecution":
		switch i.Source {
		case "user_shell":
			r.Part.Elsewhere = append(r.Part.Elsewhere, end)
			return
		case "unified_exec_interaction": // Another call that waits for the command.
			return
		}
		done.name, done.line, done.folder = "exec_command", shellLine(i.Command), i.Cwd
		done.output, done.code = i.Output, i.ExitCode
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
		r.agent(i, done.start, done.started)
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
	line string
	// folder is where it ran.
	folder string
	// started is false when start is only the end, or less.
	started bool
	start   time.Time
}

// appServer is the MCP server that has all apps of the user. A program calls the tool of an app
// mcp__codex_apps__boards__add, and its item has the tool boards_add.
const appServer = "mcp__codex_apps__"

// isOf reports whether the item can be from a call with this name in a program. There a server
// has an underscore for each character that code cannot have in a name.
func (i *itemStep) isOf(name string) bool {
	if name == i.name {
		return true
	}
	if !strings.HasPrefix(i.name, "mcp__") {
		return false
	}
	of := notInCode.ReplaceAllString(i.name, "_")
	if of == name {
		return true
	}
	of, isApp := strings.CutPrefix(of, appServer)
	called, ok := strings.CutPrefix(name, appServer)
	app, tool, _ := strings.Cut(called, "__")
	return isApp && ok && of == app+"_"+tool
}

var notInCode = regexp.MustCompile(`[^A-Za-z0-9_]`)

// done ends the call that the item belongs to, or adds a step for a call of a program that
// makes several.
func (r *reader) done(i *itemStep) {
	s := r.Step(i.id)
	ofProgram := s == nil
	if ofProgram {
		var shared bool
		if s, shared = r.programOf(i); shared {
			return
		}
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
		ofProgram = true // The program computed it.
		s.Line = i.line
		r.Text(agentlog.StepTitle, s.Seq, s.Start, i.line)
	}
	if s.Line != "" {
		s.Command = true
		skills := r.skillsOf(s.Line, i.folder)
		if ofProgram {
			skills = r.notCounted(skills, i)
		}
		switch {
		case len(skills) == 0:
		case s.Skill == "":
			s.Skill = skills[0]
			r.alsoUsed(skills, s.Start)
		case ofProgram:
			r.alsoUsed(append([]string{s.Skill}, skills...), s.Start)
		}
	}
	r.end(s, &i.ending)
}

// programOf returns the last program whose only call can be this one: it ran when the call
// started. One with the same command comes before one that computed its command. shared is
// true when several had the same command, and nothing says which of them this one is.
func (r *reader) programOf(i *itemStep) (found *build.Step, shared bool) {
	var same, computed []*programCall
	for n := range r.state.Programs {
		p := &r.state.Programs[n]
		s := r.Step(p.ID)
		if p.Taken || s == nil || !i.isOf(s.Name) || i.start.Before(s.Start.Add(-time.Second)) {
			continue
		}
		if !s.End.IsZero() && i.start.After(s.End) && p.ID != r.state.Stopped {
			continue
		}
		switch s.Line {
		case i.line:
			same = append(same, p)
		case "":
			computed = append(computed, p)
		}
	}
	if len(same) == 0 {
		// The item says what ran, so it is a step also when nothing says which program ran it.
		return r.pick(computed, i.started), false
	}
	found = r.pick(same, i.started)
	return found, found == nil
}

// pick returns the call of these programs that an item belongs to, or nil when nothing says
// which one that is.
func (r *reader) pick(programs []*programCall, started bool) *build.Step {
	if len(programs) == 0 {
		return nil
	}
	last := programs[len(programs)-1]
	if len(programs) > 1 {
		// Each of them starts its call at once, so the time of a start says which one it was.
		before := r.Step(programs[len(programs)-2].ID)
		if !started || r.Step(last.ID).Start.Sub(before.Start) <= time.Second {
			for _, p := range programs {
				p.Shared = true
			}
		}
	}
	if last.Shared {
		programs[0].Taken = true
		return nil
	}
	last.Taken = true
	return r.Step(last.ID)
}

// agent notes which subagent a call started.
func (r *reader) agent(i *item, at time.Time, started bool) {
	id := i.AgentThreadID
	switch {
	case i.Type == "CollabAgentToolCall" && i.Tool == "spawn_agent" && len(i.ReceiverIDs) > 0:
		id = i.ReceiverIDs[0]
	case i.Type != "SubAgentActivity" || i.Kind != "started":
		return
	}
	s := r.Step(i.ID)
	if s == nil {
		s, _ = r.programOf(&itemStep{name: "spawn_agent", start: at, started: started})
	}
	if s != nil && id != "" {
		s.StartedSubagent = id
		r.Change(s)
	}
}
