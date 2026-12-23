// Package claudecode reads the session histories of Claude Code: one JSON record per line in
// a file per session, and a file per subagent in a folder next to it.
//
// The format is not documented and changes with the versions of the agent. The reader takes
// what it knows and counts the rest. It never keeps the model's thinking, signatures, image
// data, account ids or the records of raw API requests.
package claudecode

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/build"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// reader turns the lines of one history file into batches.
type reader struct {
	*build.Builder
	subagent bool
	state    state

	// seen has the ids of the records of this pass: a file can have a record twice.
	seen map[string]bool

	branch   string
	branchAt time.Time
	// copied is the folder in the records that a fork copied.
	copied string
	// typed is the command that the last prompt was, until the model answers.
	typed string
}

// state is what the reader needs to go on after a batch. It is stored, so it must not have
// private text.
type state struct {
	build.Progress
	Title titleRank `json:"title,omitempty"`
	// Recent has the ids of the last records: after a crash the agent can write them again.
	Recent []string `json:"recent,omitempty"`
	// Skill is the skill that the user started with the last prompt, until the model answers.
	Skill string `json:"skill,omitempty"`
	// Expanded is true when the text of that skill came, so that the model has it.
	Expanded bool `json:"expanded,omitempty"`
	// Joined has the ids of the other prompts that are in the current request.
	Joined []string `json:"joined,omitempty"`
	// Read has the call that first read the file of a skill, by the skill. It is empty for one
	// that the session started in another way, or whose file it changed.
	Read map[string]string `json:"read,omitempty"`
	// Files has the calls without a result that read or change files of skills.
	Files map[string]skillFiles `json:"files,omitempty"`
	// Folder says where the folder so far comes from.
	Folder folderFrom `json:"folder,omitempty"`
}

// skillFiles are the skills whose files a call reads or changes.
type skillFiles struct {
	Skills  []string `json:"skills"`
	Changes bool     `json:"changes,omitempty"`
}

// recentRecords is how many ids the state keeps. When the agent writes more records again, and
// a new reader reads them, the text of their answers doubles, but no step and no token.
const recentRecords = 32

// folderFrom says which records have the folder of a session.
type folderFrom string

// What a fork copied can have the folder of the other session, so it holds only until the first
// record of its own.
const (
	fromCopy    folderFrom = "copy"
	fromSession folderFrom = "session"
)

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
	r := &reader{subagent: source.Subagent != nil, seen: map[string]bool{}}
	r.Builder = build.New(&r.state.Progress, stored)
	if saved != "" {
		if err := json.Unmarshal([]byte(saved), &r.state); err != nil {
			return nil, fmt.Errorf("read the state of a reader: %w", err)
		}
	}
	for _, id := range r.state.Recent {
		r.seen[id] = true
	}
	return r, nil
}

// Batch returns what the lines since the last call say, and the state after them.
func (r *reader) Batch() (batch *agentlog.Batch, saved string, err error) {
	if r.Err != nil {
		return nil, "", r.Err
	}
	r.Text(agentlog.Branch, 0, r.branchAt, r.branch)
	r.branch = ""
	batch = r.Take()
	switch {
	case batch.Folder != "":
		batch.Moved, r.state.Folder = r.state.Folder == fromCopy, fromSession
	case r.copied != "" && r.state.Folder == "":
		batch.Folder, r.state.Folder = r.copied, fromCopy
	}
	r.copied = ""
	data, err := json.Marshal(&r.state)
	if err != nil {
		return nil, "", fmt.Errorf("encode the state of a reader: %w", err)
	}
	return batch, string(data), nil
}

// Line reads one complete line.
func (r *reader) Line(line []byte) {
	var rec record
	if err := json.Unmarshal(line, &rec); err != nil {
		var wrongType *json.UnmarshalTypeError
		if !errors.As(err, &wrongType) || wrongType.Field == "" {
			r.Part.SkippedLines++
			return
		}
		// The decoder has read all other fields.
		r.Unknown(agentlog.MissingField, wrongType.Field)
	}
	r.Part.Records++
	r.describe(&rec)
	if !recordTypes[rec.Type] {
		r.Unknown(agentlog.RecordType, rec.Type)
		return
	}
	r.Part.KnownRecords++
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
	r.Version(rec.Version)
	switch {
	case rec.ForkedFrom != nil: // Where the agent of the other session worked.
		r.copied = cmp.Or(r.copied, rec.Cwd)
	case r.Part.Folder == "":
		r.Part.Folder = rec.Cwd
	}
}

// time returns the time of a record. One without a time gets that of the last one.
func (r *reader) time(rec *record) time.Time {
	at, err := time.Parse(time.RFC3339, rec.Timestamp)
	if err != nil {
		if rec.Type == "user" || rec.Type == "assistant" || rec.Type == "system" {
			r.Unknown(agentlog.MissingField, "timestamp")
		}
	} else {
		if r.state.Last.IsZero() {
			for i := range r.Part.Texts { // The title can come before.
				r.Part.Texts[i].At = at.UTC()
			}
		}
		r.state.Last = at.UTC()
	}
	if rec.GitBranch != "" {
		r.branch, r.branchAt = rec.GitBranch, r.state.Last
	}
	return r.state.Last
}

// title keeps the title that the user gave, else the last one of the model, else the first
// prompt. A subagent has its task instead.
func (r *reader) title(from titleRank, text string) {
	if r.subagent || from < r.state.Title || from == fromPrompt && r.state.Title == fromPrompt || strings.TrimSpace(text) == "" {
		return
	}
	r.state.Title = from
	r.Text(agentlog.Title, 0, r.state.Last, text)
}

// parts returns the parts of a message, and counts the types that the reader does not know.
func (r *reader) parts(rec *record) []block {
	if rec.Message == nil {
		r.Unknown(agentlog.MissingField, "message")
		return nil
	}
	parts := blocks(rec.Message.Content)
	for i := range parts {
		if !blockTypes[parts[i].Type] {
			r.Unknown(agentlog.BlockType, parts[i].Type)
		}
	}
	return parts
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
	text := plainText(parts)
	for i := range parts {
		if rec.IsMeta && rec.SourceToolUseID == "" && strings.HasPrefix(parts[i].Text, expansion) {
			// The other part of the record can have the whole name.
			name, _ := between(parts[0].Text, "<command-name>", "</command-name>")
			r.expanded(strings.TrimPrefix(name, "/"), parts[i].Text, at)
		}
	}
	if rec.IsCompactSummary && r.state.Request == nil || strings.HasPrefix(text, "<bash-input>") {
		r.Part.Elsewhere = append(r.Part.Elsewhere, at)
	}
	if isResult || !isPrompt(rec) || rec.IsSidechain && !r.subagent {
		return
	}
	if strings.HasPrefix(text, "<local-command-std") {
		r.dropCommand()
		return
	}
	if strings.HasPrefix(text, interruption) {
		r.unanswered(at)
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

const interruption = "[Request interrupted by user"

// notPrompts are the starts of the texts that the agent writes in the name of the user.
var notPrompts = []string{
	interruption, "<task-notification>", "<local-command-caveat>",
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
		r.Unknown(agentlog.MissingField, "uuid")
		return
	}
	if r.HasRequest(rec.UUID) || slices.Contains(r.state.Joined, rec.UUID) || r.Err != nil {
		return
	}
	next := &build.Request{Changed: true}
	name, isCommand := between(text, "<command-name>", "</command-name>")
	isCommand = isCommand && strings.HasPrefix(text, "<command-")
	goesOn := isCommand && r.goesOn(rec, at)
	r.unanswered(at)
	if isCommand {
		args, _ := between(text, "<command-args>", "</command-args>")
		text, next.Command = strings.TrimSpace(name+" "+args), true
		if r.typed = strings.TrimPrefix(strings.TrimSpace(name), "/"); r.IsListed(agentlog.Skill, r.typed) {
			r.state.Skill = r.typed
		}
	}
	if goesOn {
		r.state.Joined = append(r.state.Joined, rec.UUID)
		r.AddText(agentlog.Prompt, int64(r.state.Request.Number), at, text)
		return
	}
	r.EndRequest()
	r.state.Joined = nil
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
	r.Text(agentlog.Prompt, int64(next.Number), at, text)
	r.title(fromPrompt, text)
}

// unanswered ends a prompt that got no answer. A skill that it started is still in use.
func (r *reader) unanswered(at time.Time) {
	if r.state.Expanded {
		r.invoked(r.state.Skill, at)
	}
	r.typed, r.state.Skill, r.state.Expanded = "", "", false
}

// joinWithin is how long the agent can take to load the skills of one prompt.
const joinWithin = time.Minute

// goesOn reports whether a command is in the same prompt as the skill before it: the agent writes
// "/tidy /notes" as two prompts, each with the text of its skill.
func (r *reader) goesOn(rec *record, at time.Time) bool {
	current := r.state.Request
	if current == nil || !current.Command || !r.state.Expanded || current.FirstSeq != 0 {
		return false
	}
	if rec.PromptID != "" && current.PromptID != "" {
		return rec.PromptID == current.PromptID && at.Sub(current.Start) <= joinWithin
	}
	return at.Sub(current.Start) <= time.Second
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
	if current == nil || !current.Command || current.FirstSeq != 0 || len(r.state.Joined) > 0 {
		return
	}
	number := int64(current.Number)
	isPromptOf := func(t agentlog.Text) bool { return t.Role == agentlog.Prompt && t.N == number }
	if slices.ContainsFunc(r.Part.Texts, isPromptOf) {
		r.Part.Texts = slices.DeleteFunc(r.Part.Texts, isPromptOf)
		r.Part.Requests = slices.DeleteFunc(r.Part.Requests, func(q agentlog.Request) bool { return q.Number == current.Number })
	} else {
		r.Part.Dropped = append(r.Part.Dropped, current.Number)
	}
	if r.state.Title == fromPrompt && number == 1 {
		r.state.Title = noTitle
	}
	r.state.Request, r.typed, r.state.Skill, r.state.Expanded = current.Before, "", "", false
}

func (r *reader) assistant(rec *record, at time.Time) {
	parts := r.parts(rec)
	if rec.Message == nil {
		return
	}
	id := rec.Message.ID
	if id == "" {
		r.Unknown(agentlog.MissingField, "message.id")
		if id = rec.UUID; id == "" {
			return
		}
	}
	answer := r.Step(id)
	if answer == nil {
		answer = r.Add(&build.Step{Step: agentlog.Step{
			SourceID: id, Kind: agentlog.Answer, Name: rec.Message.Model, Message: id, Start: at, End: at,
			Skill: r.typedSkill(),
		}})
	}
	if at.After(answer.End) {
		answer.End = at
	}
	// Each record of an answer has the usage of the whole answer, or of what was there so far.
	if u := rec.Message.Usage; u == nil {
		r.Unknown(agentlog.MissingField, "message.usage")
	} else {
		answer.Tokens = agentlog.Tokens{
			Input: max(answer.Tokens.Input, u.Input), CacheWrite: max(answer.Tokens.CacheWrite, u.CacheWrite),
			CacheRead: max(answer.Tokens.CacheRead, u.CacheRead), Output: max(answer.Tokens.Output, u.Output),
		}
		answer.CacheWriteLong = max(answer.CacheWriteLong, u.CacheCreation.Long)
		answer.Fast = answer.Fast || u.Speed == "fast"
	}
	r.Change(answer)
	for i := range parts {
		switch part := &parts[i]; part.Type {
		case "text":
			if strings.TrimSpace(part.Text) != "" {
				r.Text(agentlog.StepTitle, answer.Seq, at, part.Text)
				r.AddText(agentlog.Output, answer.Seq, at, part.Text)
			}
		case "tool_use":
			r.call(part, id, rec.Cwd, at)
		}
	}
}

// typedSkill returns the skill that the user started with the last prompt, as in "/name". The
// model gets it without a call. Other commands look the same, but the agent does not list them.
func (r *reader) typedSkill() string {
	skill := r.state.Skill
	if skill == "" && r.typed != "" && r.IsListed(agentlog.Skill, r.typed) {
		skill = r.typed
	}
	r.typed, r.state.Skill = "", ""
	r.started(skill, "")
	return skill
}

// expansion is the start of the text of a skill, which the agent adds after the prompt or the
// call that started it.
const expansion = "Base directory for this skill: "

// expanded notes the skill whose text comes after a prompt, also when the agent never listed
// it. The name that the user typed is not saved before that, because it can be anything. When
// it is in an earlier batch, the folder has the name, without that of a plugin. A subagent gets
// the skills of its definition after its first prompt, with their names.
func (r *reader) expanded(name, text string, at time.Time) {
	folder, _, _ := strings.Cut(strings.TrimPrefix(text, expansion), "\n")
	folder = strings.TrimSpace(folder)
	folder = folder[strings.LastIndexAny(folder, `/\\`)+1:]
	current := r.state.Request
	switch {
	case current != nil && current.Answer != "":
	case current != nil && current.Command:
		if skill := cmp.Or(r.state.Skill, r.typed, folder); skillName.MatchString(skill) {
			r.state.Skill, r.state.Expanded = skill, true
		}
	case r.subagent && (current == nil || current.Number == 1):
		r.invoked(cmp.Or(name, folder), at)
	}
}

// invoked notes a skill that the model has in use without a step that started it.
func (r *reader) invoked(skill string, at time.Time) {
	if skillName.MatchString(skill) {
		r.Part.Invoked = append(r.Part.Invoked, agentlog.Invoked{Skill: skill, At: at})
	}
}

// installed is in the path of a skill that the agent can use. A repository can have others that
// somebody works on.
var installed = regexp.MustCompile(`(?:^|/)\.claude[\w.-]*/(?:skills|plugins)/`)

// skillIn returns the skill of a file, or "". The path has the name of its plugin.
func (r *reader) skillIn(file string) string {
	file = strings.ReplaceAll(file, `\`, "/")
	skill := build.SkillOf(file)
	if skill == "" || !installed.MatchString(file) {
		return ""
	}
	if _, plugin, ok := strings.Cut(file, "/plugins/"); ok {
		for _, part := range strings.Split(plugin, "/") {
			if name := part + ":" + skill; skillName.MatchString(name) && r.IsListed(agentlog.Skill, name) {
				return name
			}
		}
	}
	return skill
}

// uses notes the skills whose files a call reads or changes, until its result comes.
func (r *reader) uses(call string, changes bool, files ...string) {
	var skills []string
	for _, file := range files {
		if skill := r.skillIn(file); skill != "" && !slices.Contains(skills, skill) {
			skills = append(skills, skill)
		}
	}
	if len(skills) == 0 {
		return
	}
	if r.state.Files == nil {
		r.state.Files = map[string]skillFiles{}
	}
	r.state.Files[call] = skillFiles{skills, changes}
}

// used notes the use of the skills whose files a call read, once for each skill. The agent has to
// read a file before it changes it, and then that was work on the skill.
func (r *reader) used(s *build.Step, output string) {
	files, ok := r.state.Files[s.SourceID]
	if !ok {
		return
	}
	delete(r.state.Files, s.SourceID)
	if hasPrinted := s.Mark == agentlog.Failed && s.Command && printed(output); s.Mark != agentlog.OK && !hasPrinted {
		return
	}
	for _, skill := range files.Skills {
		reader, known := r.state.Read[skill]
		switch {
		case files.Changes:
			if before := r.Step(reader); reader != "" && before != nil {
				before.Skill = ""
				r.Change(before)
			}
			r.started(skill, "")
		case known:
		case s.Skill == "":
			s.Skill = skill
			r.started(skill, s.SourceID)
		default:
			r.started(skill, "")
			r.invoked(skill, s.Start)
		}
	}
}

// printed is true when a failed line still printed the file of a skill: another command failed.
func printed(output string) bool {
	if _, rest, ok := exitCode(output); ok {
		output = rest
	}
	return strings.TrimSpace(output) != "" && !noSkillFile.MatchString(output)
}

var noSkillFile = regexp.MustCompile(`SKILL\.md['"’]?: `)

// started notes that the session has a skill in use, and which call read its file.
func (r *reader) started(skill, reader string) {
	if skill == "" {
		return
	}
	if r.state.Read == nil {
		r.state.Read = map[string]string{}
	}
	r.state.Read[skill] = reader
}

// call adds a tool call. It has the mark no_result until its result comes.
func (r *reader) call(part *block, message, cwd string, at time.Time) {
	if part.ID == "" {
		r.Unknown(agentlog.MissingField, "message.content.id")
		return
	}
	if r.Step(part.ID) != nil {
		return
	}
	var input toolInput
	_ = json.Unmarshal(part.Input, &input) // A field of another type stays empty.
	s := &build.Step{Step: agentlog.Step{
		SourceID: part.ID, Kind: agentlog.Tool, Name: part.Name, Message: message, Start: at, Mark: agentlog.NoResult,
	}}
	switch part.Name {
	case "Bash", "PowerShell":
		s.Command, s.Line = true, input.Command
		r.uses(part.ID, false, build.SkillFiles(input.Command, cwd)...)
	case "Read":
		r.uses(part.ID, false, input.FilePath)
	case "Edit", "MultiEdit", "Write":
		r.uses(part.ID, true, input.FilePath)
	case "Skill":
		if s.Skill = input.Skill; s.Skill == "" {
			s.Skill = input.Command // Before the argument got its present name.
		}
		s.Skill = strings.TrimPrefix(s.Skill, "/")
		r.started(s.Skill, "")
	}
	r.Add(s)
	r.Text(agentlog.Input, s.Seq, at, string(part.Input))
	r.Text(agentlog.StepTitle, s.Seq, at, input.title())
	if s.Command {
		r.ran(s, nil)
	}
}

// result ends a tool call.
func (r *reader) result(rec *record, part *block, at time.Time) {
	s := r.Step(part.ToolUseID)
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
	r.used(s, output)
	r.Change(s)
	r.Text(agentlog.Output, s.Seq, at, output)
	if s.Command {
		r.ran(s, &output)
	}
}

// ran says what a shell command does and, when it has an output, how it went.
func (r *reader) ran(s *build.Step, output *string) {
	if output == nil || s.Mark != agentlog.OK && s.Mark != agentlog.Failed {
		r.Ran(s, nil)
		return
	}
	result := &shell.Result{Output: *output, Marked: s.Mark == agentlog.Failed}
	if code, rest, ok := exitCode(*output); ok && result.Marked {
		result.ExitCode, result.Output = &code, rest
	}
	r.Ran(s, result)
}

// cancelled is the result of a call that did not run, because one that the agent made at the same time failed.
var cancelled = regexp.MustCompile(`^(<tool_use_error>)?(Cancelled: parallel tool call|Sibling tool call errored)`)

// markOf says what the log says about a call with a result.
func markOf(rec *record, isError, interrupted bool, output string) agentlog.Mark {
	switch {
	case rec.ToolDenialKind == "interrupted", strings.HasPrefix(output, interruption), isError && cancelled.MatchString(output):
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
		r.Unknown(agentlog.Subtype, rec.Subtype)
	}
	for _, hook := range rec.HookInfos {
		if testsByHook.MatchString(hook.Command) {
			r.Part.Elsewhere = append(r.Part.Elsewhere, at)
		}
	}
	if rec.Subtype != "compact_boundary" || rec.UUID == "" || r.Step(rec.UUID) != nil {
		return
	}
	r.Add(&build.Step{Step: agentlog.Step{
		SourceID: rec.UUID, Kind: agentlog.Compaction, Name: rec.CompactMetadata.Trigger, Message: rec.copyKey(), Start: at,
	}})
}

func (r *reader) attachment(rec *record) {
	a := rec.Attachment
	if a == nil {
		r.Unknown(agentlog.MissingField, "attachment")
		return
	}
	if !attachmentTypes[a.Type] {
		r.Unknown(agentlog.Subtype, a.Type)
	}
	if strings.HasPrefix(a.Type, "hook_") && !slices.Contains([]string{"SessionStart", "UserPromptSubmit"}, a.HookEvent) && !r.state.Last.IsZero() &&
		testsByHook.MatchString(strings.Join([]string{a.Command, a.Stdout, a.Stderr, string(a.Content)}, "\n")) {
		r.Part.Elsewhere = append(r.Part.Elsewhere, r.state.Last)
	}
	switch a.Type {
	case "hook_blocking_error":
		if a.HookEvent != "PreToolUse" {
			return
		}
		if s := r.Step(a.ToolUseID); s != nil {
			s.Mark = agentlog.HookBlocked
			r.Change(s)
		}
	case "skill_listing":
		r.skillList(textOf(a.Content))
	case "invoked_skills":
		for _, skill := range a.Skills {
			if skillName.MatchString(skill.Name) && !r.state.Last.IsZero() {
				r.Listed(agentlog.Skill, skill.Name)
				r.Part.Invoked = append(r.Part.Invoked, agentlog.Invoked{Skill: skill.Name, At: r.state.Last})
			}
		}
	case "deferred_tools_delta":
		for _, tool := range a.AddedNames {
			if server, _, ok := strings.Cut(strings.TrimPrefix(tool, "mcp__"), "__"); ok && strings.HasPrefix(tool, "mcp__") {
				r.Listed(agentlog.MCPServer, server)
			}
		}
	}
}

// skillList notes the skills of a list. When it is too long, the agent leaves out the descriptions of
// those that the user needs least.
func (r *reader) skillList(text string) {
	for line := range strings.Lines(text) {
		if skill := skillLine.FindStringSubmatch(line); skill != nil {
			r.Shown(skill[1], strings.TrimSpace(line[len(skill[0]):]) != "")
		}
	}
}

// testsByHook is in a hook that can have run tests, or in what it says.
var testsByHook = regexp.MustCompile(`(?i)(\b|_)(tests?|specs?|pytest|vitest|jest|pass(ed|es|ing)?|ok|check|verify)(\b|_)|[✓✔✅]`)

// skillLine is a line that starts a skill. A description can have lists of its own, whose
// items are private text and rarely one word.
var skillLine = regexp.MustCompile(`^- ([\w.-]+(?::[\w.-]+)*)(?:: |\s*$)`)

var skillName = regexp.MustCompile(`^[\w.-]+(:[\w.-]+)*$`)
