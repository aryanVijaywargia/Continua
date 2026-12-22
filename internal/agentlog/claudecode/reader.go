// Package claudecode reads the session histories of Claude Code: one JSON record per line in
// a file per session, and a file per subagent in a folder next to it.
//
// The format is not documented and changes with the versions of the agent. The reader takes
// what it knows and counts the rest. It never keeps the model's thinking, signatures, image
// data, account ids or the records of raw API requests.
package claudecode

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// reader turns the lines of one history file into batches.
type reader struct {
	subagent bool
	stored   agentlog.Stored
	state    state

	// steps has the steps of this pass by their SourceID.
	steps map[string]*step
	// seen has the ids of the records of this pass: a file can have a record twice.
	seen map[string]bool

	batch    *agentlog.Batch
	changed  []*step
	branch   string
	branchAt time.Time
	err      error
}

// state is what the reader needs to go on after a batch. It is stored, so it must not have
// private text.
type state struct {
	// Seq is that of the last step, and Request the last request, or nil before the first.
	Seq     int64    `json:"seq"`
	Request *request `json:"request,omitempty"`
	// Last is the time of the last record that had one.
	Last    time.Time `json:"last"`
	Version string    `json:"version,omitempty"`
	Title   titleRank `json:"title,omitempty"`
	// Recent has the ids of the last records: after a crash the agent can write them again.
	Recent []string `json:"recent,omitempty"`
}

// recentRecords is how many ids the state keeps. When the agent writes more records again, and
// a new reader reads them, the text of their answers doubles, but no step and no token.
const recentRecords = 32

type request struct {
	agentlog.Request
	// Command is true for a command of the agent's own prompt, such as /cost. Only some of
	// them start a turn of the model; for the others, Before is the request to go back to.
	Command bool     `json:"command,omitempty"`
	Before  *request `json:"before,omitempty"`
	changed bool
}

type step struct {
	agentlog.Step
	// command is the text of a shell command that has no result yet.
	command string
	changed bool
}

// titleRank says where a title comes from. A higher one wins.
type titleRank int

const (
	noTitle titleRank = iota
	fromPrompt
	fromModel
	fromUser
)

// newReader returns a reader that goes on after the batch with this state.
func newReader(source *agentlog.Source, saved string, stored agentlog.Stored) (*reader, error) {
	r := &reader{
		subagent: source.Subagent != nil, stored: stored,
		steps: map[string]*step{}, seen: map[string]bool{},
	}
	if saved != "" {
		if err := json.Unmarshal([]byte(saved), &r.state); err != nil {
			return nil, fmt.Errorf("read the state of a reader: %w", err)
		}
	}
	for _, id := range r.state.Recent {
		r.seen[id] = true
	}
	r.clear()
	return r, nil
}

func (r *reader) clear() {
	r.batch, r.changed, r.branch = &agentlog.Batch{}, nil, ""
}

// Batch returns what the lines since the last call say, and the state after them.
func (r *reader) Batch() (batch *agentlog.Batch, saved string, err error) {
	if r.err != nil {
		return nil, "", r.err
	}
	r.endRequest()
	for _, s := range r.changed {
		s.changed = false
		r.batch.Steps = append(r.batch.Steps, s.Step)
	}
	if r.branch != "" {
		r.text(agentlog.Branch, 0, r.branchAt, r.branch)
	}
	data, err := json.Marshal(&r.state)
	if err != nil {
		return nil, "", fmt.Errorf("encode the state of a reader: %w", err)
	}
	batch = r.batch
	r.clear()
	return batch, string(data), nil
}

// endRequest puts the current request into the batch when it changed.
func (r *reader) endRequest() {
	if current := r.state.Request; current != nil && current.changed {
		current.changed = false
		r.batch.Requests = append(r.batch.Requests, current.Request)
	}
}

// Line reads one complete line.
func (r *reader) Line(line []byte) {
	var rec record
	if err := json.Unmarshal(line, &rec); err != nil {
		var wrongType *json.UnmarshalTypeError
		if !errors.As(err, &wrongType) || wrongType.Field == "" {
			r.batch.SkippedLines++
			return
		}
		// The decoder has read all other fields.
		r.unknown(agentlog.MissingField, wrongType.Field)
	}
	r.batch.Records++
	r.describe(&rec)
	if !recordTypes[rec.Type] {
		r.unknown(agentlog.RecordType, rec.Type)
		return
	}
	r.batch.KnownRecords++
	if rec.UUID != "" {
		if r.seen[rec.UUID] {
			return
		}
		r.seen[rec.UUID] = true
		r.state.Recent = append(r.state.Recent[max(0, len(r.state.Recent)-recentRecords+1):], rec.UUID)
	}
	at := r.time(&rec)
	switch rec.Type {
	case "user", "assistant", "system":
		if !at.IsZero() { // Else nothing says when it was, also no record before it.
			r.message(&rec, at)
		}
	case "attachment":
		r.attachment(&rec)
	case "ai-title":
		r.title(fromModel, rec.AITitle)
	case "custom-title":
		r.title(fromUser, rec.CustomTitle)
	}
}

func (r *reader) message(rec *record, at time.Time) {
	switch rec.Type {
	case "user":
		r.user(rec, at)
	case "assistant":
		r.assistant(rec, at)
	case "system":
		r.system(rec, at)
	}
}

// describe takes the fields that all kinds of records can have.
func (r *reader) describe(rec *record) {
	if rec.Version != "" {
		r.state.Version, r.batch.Version = rec.Version, rec.Version
		if !slices.Contains(r.batch.Versions, rec.Version) {
			r.batch.Versions = append(r.batch.Versions, rec.Version)
		}
	}
	if r.batch.Folder == "" {
		r.batch.Folder = rec.Cwd
	}
}

// time returns the time of a record. One without a time gets that of the last one.
func (r *reader) time(rec *record) time.Time {
	at, err := time.Parse(time.RFC3339, rec.Timestamp)
	if err != nil {
		if rec.Type == "user" || rec.Type == "assistant" || rec.Type == "system" {
			r.unknown(agentlog.MissingField, "timestamp")
		}
	} else {
		if r.state.Last.IsZero() {
			for i := range r.batch.Texts { // The title can come before.
				r.batch.Texts[i].At = at.UTC()
			}
		}
		r.state.Last = at.UTC()
	}
	if rec.GitBranch != "" {
		r.branch, r.branchAt = rec.GitBranch, r.state.Last
	}
	return r.state.Last
}

func (r *reader) unknown(level agentlog.Level, name string) {
	i := slices.IndexFunc(r.batch.Unknowns, func(u agentlog.Unknown) bool { return u.Level == level && u.Name == name })
	if i < 0 {
		i = len(r.batch.Unknowns)
		r.batch.Unknowns = append(r.batch.Unknowns, agentlog.Unknown{Level: level, Name: name, Version: r.state.Version})
	}
	r.batch.Unknowns[i].Count++
}

func (r *reader) text(role agentlog.Role, n int64, at time.Time, text string) {
	if text != "" {
		r.batch.Texts = append(r.batch.Texts, agentlog.Text{Role: role, N: n, At: at, Text: text})
	}
}

// title keeps the title that the user gave, else the last one of the model, else the first
// prompt. A subagent has its task instead.
func (r *reader) title(from titleRank, text string) {
	if r.subagent || from < r.state.Title || from == fromPrompt && r.state.Title == fromPrompt || strings.TrimSpace(text) == "" {
		return
	}
	r.state.Title = from
	r.text(agentlog.Title, 0, r.state.Last, text)
}

// parts returns the parts of a message, and counts the types that the reader does not know.
func (r *reader) parts(rec *record) []block {
	if rec.Message == nil {
		r.unknown(agentlog.MissingField, "message")
		return nil
	}
	parts := blocks(rec.Message.Content)
	for i := range parts {
		if !blockTypes[parts[i].Type] {
			r.unknown(agentlog.BlockType, parts[i].Type)
		}
	}
	return parts
}

// step returns the step with this id, from this pass or from the store, or nil.
func (r *reader) step(id string) *step {
	if s := r.steps[id]; s != nil || r.stored == nil || r.err != nil {
		return s
	}
	found, command, err := r.stored.Step(id)
	if err != nil {
		r.err = err
	}
	if found == nil {
		return nil
	}
	s := &step{Step: *found, command: command}
	r.steps[id] = s
	return s
}

// add gives a new step its place.
func (r *reader) add(s *step) *step {
	r.state.Seq++
	s.Seq = r.state.Seq
	if current := r.state.Request; current != nil {
		s.Request = current.Number
		if current.FirstSeq == 0 {
			current.FirstSeq = s.Seq
		}
		if current.Answer == "" && s.Kind == agentlog.Answer {
			current.Answer = s.Message
		}
	}
	r.steps[s.SourceID] = s
	r.change(s)
	return s
}

// change puts a step into the batch, and moves the end of its request.
func (r *reader) change(s *step) {
	if !s.changed {
		s.changed = true
		r.changed = append(r.changed, s)
	}
	current := r.state.Request
	if current == nil || s.Request != current.Number {
		return
	}
	current.changed = true
	for _, at := range []time.Time{s.Start, s.End} {
		if at.After(current.End) {
			current.End = at
		}
	}
}

func (r *reader) user(rec *record, at time.Time) {
	parts := r.parts(rec)
	isResult := false
	for i := range parts {
		if parts[i].Type == "tool_result" {
			isResult = true
			r.result(rec, &parts[i], at)
		}
	}
	if isResult || !isPrompt(rec) || rec.IsSidechain && !r.subagent {
		return
	}
	text := plainText(parts)
	if strings.HasPrefix(text, "<local-command-std") {
		r.dropCommand()
		return
	}
	for _, prefix := range notPrompts {
		if strings.HasPrefix(text, prefix) {
			return
		}
	}
	if strings.TrimSpace(text) != "" {
		r.prompt(rec, at, text)
	}
}

// notPrompts are the starts of the texts that the agent writes in the name of the user.
var notPrompts = []string{
	"[Request interrupted by user", "<task-notification>", "<local-command-caveat>",
	"<bash-input>", "<bash-stdout>", "<bash-stderr>",
}

// isPrompt reports whether a user record can start a request.
func isPrompt(rec *record) bool {
	if rec.IsMeta || rec.IsCompactSummary || rec.IsVisibleInTranscriptOnly || rec.SourceToolUseID != "" {
		return false
	}
	for _, from := range []string{rec.kindOfOrigin(), rec.TurnOrigin} {
		switch strings.ReplaceAll(from, "_", "-") {
		case "task-notification", "auto-continuation", "host-synthetic":
			return false
		}
	}
	return true
}

func (rec *record) kindOfOrigin() string {
	if rec.Origin == nil {
		return ""
	}
	return rec.Origin.Kind
}

// isTyped reports whether a person wrote the prompt. Old versions do not say, and then only
// the way in which the agent was started can speak against it.
func isTyped(rec *record) bool {
	human := func(from string) bool { return from == "" || from == "human" }
	return human(rec.kindOfOrigin()) && human(rec.TurnOrigin) &&
		rec.PromptSource != "sdk" && rec.PromptSource != "system" && !strings.HasPrefix(rec.Entrypoint, "sdk")
}

// prompt starts a request.
func (r *reader) prompt(rec *record, at time.Time, text string) {
	if rec.UUID == "" {
		r.unknown(agentlog.MissingField, "uuid")
		return
	}
	if r.stored != nil {
		again, err := r.stored.HasRequest(rec.UUID)
		if err != nil {
			r.err = err
		}
		if again || err != nil {
			return
		}
	}
	r.endRequest()
	next := &request{changed: true}
	name, isCommand := between(text, "<command-name>", "</command-name>")
	if isCommand && strings.HasPrefix(text, "<command-") {
		args, _ := between(text, "<command-args>", "</command-args>")
		text, next.Command = strings.TrimSpace(name+" "+args), true
	}
	next.Request = agentlog.Request{
		Number: 1, RecordID: rec.UUID, PromptID: rec.PromptID, Typed: !r.subagent && isTyped(rec),
		CopyKey: rec.copyKey(), Start: at, End: at,
	}
	if before := r.state.Request; before != nil {
		next.Number = before.Number + 1
		if !before.Command || before.FirstSeq != 0 {
			before.Before = nil // It stays.
		}
		if next.Command {
			next.Before = before
		}
	}
	r.state.Request = next
	r.text(agentlog.Prompt, int64(next.Number), at, text)
	r.title(fromPrompt, text)
}

// copyKey returns the id of the record that this one is a copy of, or its own.
func (rec *record) copyKey() string {
	if rec.ForkedFrom != nil && rec.ForkedFrom.MessageUUID != "" {
		return rec.ForkedFrom.MessageUUID
	}
	return rec.UUID
}

func between(text, start, end string) (string, bool) {
	_, rest, ok := strings.Cut(text, start)
	if !ok {
		return "", false
	}
	text, _, ok = strings.Cut(rest, end)
	return text, ok
}

// dropCommand takes back a request that was only a command of the agent's own prompt: it
// printed something, and the model never saw it.
func (r *reader) dropCommand() {
	current := r.state.Request
	if current == nil || !current.Command || current.FirstSeq != 0 {
		return
	}
	number := int64(current.Number)
	isPromptOf := func(t agentlog.Text) bool { return t.Role == agentlog.Prompt && t.N == number }
	if slices.ContainsFunc(r.batch.Texts, isPromptOf) {
		r.batch.Texts = slices.DeleteFunc(r.batch.Texts, isPromptOf)
		r.batch.Requests = slices.DeleteFunc(r.batch.Requests, func(q agentlog.Request) bool { return q.Number == current.Number })
	} else {
		r.batch.Dropped = append(r.batch.Dropped, current.Number)
	}
	if r.state.Title == fromPrompt && number == 1 {
		r.state.Title = noTitle
	}
	r.state.Request = current.Before
}

func (r *reader) assistant(rec *record, at time.Time) {
	parts := r.parts(rec)
	if rec.Message == nil {
		return
	}
	id := rec.Message.ID
	if id == "" {
		r.unknown(agentlog.MissingField, "message.id")
		if id = rec.UUID; id == "" {
			return
		}
	}
	answer := r.step(id)
	if answer == nil {
		answer = r.add(&step{Step: agentlog.Step{
			SourceID: id, Kind: agentlog.Answer, Name: rec.Message.Model, Message: id, Start: at, End: at,
		}})
	}
	if at.After(answer.End) {
		answer.End = at
	}
	// Each record of an answer has the usage of the whole answer, or of what was there so far.
	if u := rec.Message.Usage; u == nil {
		r.unknown(agentlog.MissingField, "message.usage")
	} else {
		answer.Tokens = agentlog.Tokens{
			Input: max(answer.Tokens.Input, u.Input), CacheWrite: max(answer.Tokens.CacheWrite, u.CacheWrite),
			CacheRead: max(answer.Tokens.CacheRead, u.CacheRead), Output: max(answer.Tokens.Output, u.Output),
		}
	}
	r.change(answer)
	for i := range parts {
		switch part := &parts[i]; part.Type {
		case "text":
			if strings.TrimSpace(part.Text) != "" {
				r.text(agentlog.StepTitle, answer.Seq, at, part.Text)
				r.batch.Texts = append(r.batch.Texts, agentlog.Text{
					Role: agentlog.Output, N: answer.Seq, At: at, Text: part.Text, Append: true,
				})
			}
		case "tool_use":
			r.call(part, id, at)
		}
	}
}

// call adds a tool call. It has the mark no_result until its result comes.
func (r *reader) call(part *block, message string, at time.Time) {
	if part.ID == "" {
		r.unknown(agentlog.MissingField, "message.content.id")
		return
	}
	if r.step(part.ID) != nil {
		return
	}
	var input toolInput
	_ = json.Unmarshal(part.Input, &input) // A field of another type stays empty.
	s := &step{Step: agentlog.Step{
		SourceID: part.ID, Kind: agentlog.Tool, Name: part.Name, Message: message, Start: at, Mark: agentlog.NoResult,
	}}
	switch part.Name {
	case "Bash", "PowerShell":
		s.Command, s.command = true, input.Command
	case "Skill":
		if s.Skill = input.Skill; s.Skill == "" {
			s.Skill = input.Command // Before the argument got its present name.
		}
	}
	r.add(s)
	r.text(agentlog.Input, s.Seq, at, string(part.Input))
	r.text(agentlog.StepTitle, s.Seq, at, input.title())
	if s.Command {
		r.command(s, nil)
	}
}

// result ends a tool call.
func (r *reader) result(rec *record, part *block, at time.Time) {
	s := r.step(part.ToolUseID)
	if s == nil {
		return
	}
	output := plainText(blocks(part.Content))
	var details toolDetails
	_ = json.Unmarshal(rec.ToolUseResult, &details) // A text or a list has no details.
	s.End = at
	if s.Mark != agentlog.HookBlocked { // A hook says so before the result.
		s.Mark = markOf(rec, part.IsError, details.Interrupted, output)
	}
	if details.AgentID != "" {
		s.StartedSubagent = details.AgentID
	}
	r.change(s)
	r.text(agentlog.Output, s.Seq, at, output)
	if s.Command {
		r.command(s, &output)
	}
}

// command says what a shell command does and, when it has an output, how it went.
func (r *reader) command(s *step, output *string) {
	line := shell.Parse(s.command)
	c := agentlog.Command{
		Seq: s.Seq, Text: s.command, ReadsOnly: len(line.Commands) > 0 && line.ReadsOnly(), CheckVersion: shell.CheckVersion,
	}
	if output != nil && (s.Mark == agentlog.OK || s.Mark == agentlog.Failed) {
		result := shell.Result{Output: *output, Marked: s.Mark == agentlog.Failed}
		if code, rest, ok := exitCode(*output); ok && result.Marked {
			result.ExitCode, result.Output, c.ExitCode = &code, rest, &code
		}
		c.ErrorClass = string(line.ErrorClass(result))
		if check := line.Check(result); check != nil {
			c.CheckTool, c.CheckVerdict, c.Evidence = check.Tool, string(check.Verdict), check.Evidence
			c.FeedsPipe = check.FeedsPipe
		}
	}
	r.batch.Commands = append(r.batch.Commands, c)
}

// markOf says what the log says about a call with a result.
func markOf(rec *record, isError, interrupted bool, output string) agentlog.Mark {
	switch {
	case rec.ToolDenialKind == "interrupted", strings.HasPrefix(output, "[Request interrupted by user"):
		return agentlog.Interrupted
	// The agent gives such a call the same kind as one that a rule of the user refused.
	case isError && strings.HasPrefix(output, "PreToolUse:") && strings.Contains(output, "hook error"):
		return agentlog.HookBlocked
	case rec.ToolDenialKind != "":
		return agentlog.Denied
	case !isError && interrupted:
		return agentlog.Interrupted
	case !isError:
		return agentlog.OK
	case textOf(rec.ToolUseResult) == "User rejected tool use",
		strings.HasPrefix(output, "The user doesn't want to proceed with this tool use"),
		strings.HasPrefix(output, "Permission to use ") && strings.Contains(output, "has been denied"),
		strings.HasPrefix(output, "Claude requested permissions ") && strings.Contains(output, "haven't granted it yet"),
		strings.HasPrefix(output, "This command requires approval"),
		strings.HasPrefix(output, "This Bash command contains multiple operations") && strings.Contains(output, "require approval"),
		strings.HasPrefix(output, "This Bash command contains multiple operations") && strings.Contains(output, "requires approval"):
		return agentlog.Denied
	case interrupted && !strings.Contains(output, "timed out"):
		return agentlog.Interrupted
	default:
		return agentlog.Failed
	}
}

// exitCode takes the first line of the output of a command that failed, which the agent adds.
func exitCode(output string) (code int, rest string, ok bool) {
	line, rest, _ := strings.Cut(output, "\n")
	number, ok := strings.CutPrefix(line, "Exit code ")
	if !ok {
		return 0, output, false
	}
	code, err := strconv.Atoi(strings.TrimSpace(number))
	return code, rest, err == nil
}

func (r *reader) system(rec *record, at time.Time) {
	if !systemSubtypes[rec.Subtype] {
		r.unknown(agentlog.Subtype, rec.Subtype)
	}
	if rec.Subtype != "compact_boundary" || rec.UUID == "" || r.step(rec.UUID) != nil {
		return
	}
	r.add(&step{Step: agentlog.Step{
		SourceID: rec.UUID, Kind: agentlog.Compaction, Name: rec.CompactMetadata.Trigger, Message: rec.copyKey(), Start: at,
	}})
}

func (r *reader) attachment(rec *record) {
	a := rec.Attachment
	if a == nil {
		r.unknown(agentlog.MissingField, "attachment")
		return
	}
	if !attachmentTypes[a.Type] {
		r.unknown(agentlog.Subtype, a.Type)
	}
	switch a.Type {
	case "hook_blocking_error":
		if a.HookEvent != "PreToolUse" {
			return
		}
		if s := r.step(a.ToolUseID); s != nil {
			s.Mark = agentlog.HookBlocked
			r.change(s)
		}
	case "skill_listing":
		for line := range strings.Lines(textOf(a.Content)) {
			if name := skillLine.FindStringSubmatch(line); name != nil {
				r.listed(agentlog.Skill, name[1])
			}
		}
	case "deferred_tools_delta":
		for _, tool := range a.AddedNames {
			if server, _, ok := strings.Cut(strings.TrimPrefix(tool, "mcp__"), "__"); ok && strings.HasPrefix(tool, "mcp__") {
				r.listed(agentlog.MCPServer, server)
			}
		}
	}
}

// skillLine is a line that starts a skill. A description can have lists of its own, whose
// items are private text and rarely one word.
var skillLine = regexp.MustCompile(`^- ([\w.-]+(?::[\w.-]+)*)(?:: |\s*$)`)

func (r *reader) listed(kind agentlog.ExtensionKind, name string) {
	extension := agentlog.Extension{Kind: kind, Name: name}
	if name != "" && !slices.Contains(r.batch.Listed, extension) {
		r.batch.Listed = append(r.batch.Listed, extension)
	}
}
