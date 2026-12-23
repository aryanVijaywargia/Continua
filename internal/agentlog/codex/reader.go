// Package codex reads the session histories of Codex: one JSON record per line in a file per
// thread, which is a session or the work of a subagent. Codex compresses old files.
//
// The format is not documented and has changed often. The reader takes what it knows and
// counts the rest. It never keeps the model's reasoning, encrypted content, image data,
// account data such as rate limits, or the address of a repository.
package codex

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/build"
)

// reader turns the lines of one history file into batches.
type reader struct {
	*build.Builder
	// key is that of the file. A thread can have several files.
	key      string
	subagent *agentlog.Subagent
	state    state

	// printed has what the running commands of this pass printed so far, by the id of their
	// call.
	printed map[string]*printed
}

// state is what the reader needs to go on after a batch. It is stored, so it must not have
// private text.
type state struct {
	build.Progress
	// Thread is the id of the thread, and Typed whether a person types its prompts.
	Thread string `json:"thread"`
	Typed  bool   `json:"typed,omitempty"`
	Titled bool   `json:"titled,omitempty"`
	Model  string `json:"model,omitempty"`
	// Next is the lowest ordinal that the next record can have.
	Next int64 `json:"next,omitempty"`

	// Forked is true when the file can have copies of the records of its source, and Copied
	// while the turn that the file is in is one of them. From the ordinal OwnStart on, only
	// a record with the id of an old turn is a copy. HasTurns is true when the records so far had ids of turns.
	Forked   bool      `json:"forked,omitempty"`
	Copied   bool      `json:"copied,omitempty"`
	HasTurns bool      `json:"has_turns,omitempty"`
	OwnStart int64     `json:"own_start,omitempty"`
	ForkedAt time.Time `json:"forked_at"`

	// Answer is the SourceID of the last answer and Message its Message. Open is true while
	// more parts of it can come, and Counted when it has its tokens.
	Answer  string `json:"answer,omitempty"`
	Message string `json:"message,omitempty"`
	Open    bool   `json:"open,omitempty"`
	Counted bool   `json:"counted,omitempty"`
	// Records is true when the file has a record of the tokens of each answer. Else Total,
	// the running total, shows which counts are new.
	Records bool  `json:"records,omitempty"`
	Total   int64 `json:"total,omitempty"`

	// Programs has those whose only tool call has no result yet, the last one last. Running
	// and Cells have the calls of the commands and programs that still run, by the name that
	// Codex gave them, and Waits the call that a waiting one waits for.
	Programs []programCall         `json:"programs,omitempty"`
	Running  map[string]string     `json:"running,omitempty"`
	Cells    map[string]waitingFor `json:"cells,omitempty"`
	Waits    map[string]waitingFor `json:"waits,omitempty"`
	// Read has the last programs, with the skills whose files they read.
	Read []programSkills `json:"read,omitempty"`
	// Stopped is a program that the user interrupted, until the next turn.
	Stopped string `json:"stopped,omitempty"`
	// Forms has the forms in which the last prompt came.
	Forms []promptForm `json:"forms,omitempty"`
	// Skill is the skill that the user named in the last prompt, until the model answers.
	Skill string `json:"skill,omitempty"`
	// Named has the names of the listed skills by the name of their folder.
	Named map[string][]string `json:"named,omitempty"`
}

// programCall is the only call of a program.
type programCall struct {
	ID    string `json:"id"`
	Proof proof  `json:"proof"`
	// Shared is true when another one ran the same command at the same time, so that nothing
	// says which item belongs to which. Taken is true when it has an item.
	Shared bool `json:"shared,omitempty"`
	Taken  bool `json:"taken,omitempty"`
}

// waitingFor is a call that still runs. Proof is that of the program whose output comes, or
// nothing when it is no program.
type waitingFor struct {
	Call  string `json:"call"`
	Proof proof  `json:"proof"`
	// Polls is true when that program did not make the call, and only looks after it.
	Polls bool `json:"polls,omitempty"`
}

// promptForm is a kind of record that has a prompt. Some versions write two for one prompt.
type promptForm string

const (
	fromEvent promptForm = "event"
	fromItem  promptForm = "item"
	fromTask  promptForm = "task"
)

// programSkills has the skills whose files the commands of a program print, often none.
type programSkills struct {
	ID     string   `json:"id"`
	Skills []string `json:"skills,omitempty"`
}

// maxPrograms is how many programs of each kind the state keeps.
const maxPrograms = 32

// newReader returns a reader that goes on after the batch with this state.
func newReader(source *agentlog.Source, saved string, stored agentlog.Stored) (*reader, error) {
	r := &reader{key: source.Key, subagent: source.Subagent, printed: map[string]*printed{}}
	r.Builder = build.New(&r.state.Progress, stored)
	if saved != "" {
		if err := json.Unmarshal([]byte(saved), &r.state); err != nil {
			return nil, fmt.Errorf("read the state of a reader: %w", err)
		}
	}
	if r.state.Running == nil {
		r.state.Running = map[string]string{}
	}
	for _, m := range []*map[string]waitingFor{&r.state.Cells, &r.state.Waits} {
		if *m == nil {
			*m = map[string]waitingFor{}
		}
	}
	return r, nil
}

// Batch returns what the lines since the last call say, and the state after them.
func (r *reader) Batch() (batch *agentlog.Batch, saved string, err error) {
	if r.Err != nil {
		return nil, "", r.Err
	}
	r.notePrinted()
	if batch = r.Take(); r.Err != nil {
		return nil, "", r.Err
	}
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
		r.Part.SkippedLines++
		return
	}
	r.Part.Records++
	if !recordTypes[rec.Type] {
		r.Unknown(agentlog.RecordType, rec.Type)
		return
	}
	r.Part.KnownRecords++
	if rec.Ordinal != nil {
		if *rec.Ordinal < r.state.Next {
			return // After a crash the agent can write a record again.
		}
		r.state.Next = *rec.Ordinal + 1
	}
	var p payload
	if err := json.Unmarshal(rec.Payload, &p); err != nil {
		var wrongType *json.UnmarshalTypeError
		if !errors.As(err, &wrongType) || wrongType.Field == "" {
			r.Unknown(agentlog.MissingField, "payload")
			return
		}
		// The decoder has read all other fields.
		r.Unknown(agentlog.MissingField, wrongType.Field)
	}
	at, err := time.Parse(time.RFC3339, rec.Timestamp)
	if err != nil {
		r.Unknown(agentlog.MissingField, "timestamp")
		if at = r.state.Last; at.IsZero() {
			return
		}
	}
	at = at.UTC()
	if rec.Type == "session_meta" {
		r.session(&rec, &p, at)
		return
	}
	if r.state.Forked && r.isCopy(&rec, &p, at) {
		// A copied total between two own ones says nothing about the next own one.
		if p.Type == "token_count" && p.Info != nil && p.Info.Total != nil && r.state.Answer == "" {
			r.state.Total = p.Info.Total.Total
		}
		return
	}
	r.state.Last = at
	r.record(rec.Type, &p, at)
}

func (r *reader) record(kind string, p *payload, at time.Time) {
	switch kind {
	case "turn_context":
		r.state.Model = cmp.Or(p.Model, r.state.Model)
	case "world_state":
		for tool := range p.State.Tools {
			if server, ok := strings.CutPrefix(tool, "mcp__"); ok {
				r.Listed(agentlog.MCPServer, server)
			}
		}
	case "token_usage_record":
		if p.Usage != nil {
			r.state.Records = true
			r.usage(p.Usage, p.Model, p.ResponseID, at)
		}
	case "compacted":
		r.state.Open = false
		id := "compaction:" + cmp.Or(numberOf(p.WindowID), strconv.FormatInt(r.state.Seq+1, 10))
		if r.Step(id) == nil {
			r.Add(&build.Step{Step: agentlog.Step{SourceID: id, Kind: agentlog.Compaction, Message: r.unique(id), Start: at}})
		}
	case "event_msg":
		if !eventTypes[p.Type] {
			r.Unknown(agentlog.Subtype, p.Type)
		}
		r.event(p, at)
	case "response_item":
		if !responseTypes[p.Type] {
			r.Unknown(agentlog.BlockType, p.Type)
		}
		r.response(p, at)
	}
}

// session reads the first record. The file of a fork can have that of its source too.
func (r *reader) session(rec *record, p *payload, at time.Time) {
	if r.state.Thread != "" {
		return
	}
	var about header
	_ = json.Unmarshal(rec.Payload, &about) // Line has counted a field of another type.
	r.state.Thread, r.state.Last = about.ID, at
	switch p.Originator {
	case "codex_exec", "codex_sdk_ts", "codex_sdk_py":
	default:
		r.state.Typed = r.subagent == nil
	}
	r.Version(p.CLIVersion)
	r.Part.Folder, r.Part.Remote = p.Cwd, p.Git.Remote
	r.Text(agentlog.Branch, 0, at, p.Git.Branch)
	r.state.ForkedAt = at
	if forkedAt, err := time.Parse(time.RFC3339, p.Timestamp); err == nil {
		r.state.ForkedAt = forkedAt.UTC()
	}
	if p.OwnStart != nil {
		r.state.OwnStart = *p.OwnStart
	}
	r.state.Forked = p.OwnStart != nil || about.ForkedOf != "" && about.HistoryBase == nil
	r.state.Copied = r.state.Forked
}

// turnID is the form of the ids of turns and threads, which start with their time.
var turnID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// turnTime is how much of such an id is its time.
const turnTime = len("019a0000-0000")

// isCopy reports whether a record of a fork is a copy. A copy has a new time, but the ids of
// its source. Records without an id belong to the turn that started before them.
func (r *reader) isCopy(rec *record, p *payload, at time.Time) bool {
	starts, turn := p.Type == "task_started", cmp.Or(p.TurnID, p.Metadata.TurnID)
	switch {
	case turnID.MatchString(turn) && turnID.MatchString(r.state.Thread):
		older := turn[:turnTime] < r.state.Thread[:turnTime]
		if starts || !older {
			r.state.Copied = older
		}
		r.state.HasTurns = true
		return older
	case r.state.OwnStart != 0 && rec.Ordinal != nil && *rec.Ordinal >= r.state.OwnStart:
		r.state.Copied = false
	case starts && p.StartedAt != 0 && r.state.OwnStart == 0:
		r.state.Copied = p.StartedAt < r.state.ForkedAt.Unix()
	case r.state.OwnStart != 0 || r.state.HasTurns:
		// Codex can put a too high OwnStart in the file of a subagent, so records before it can
		// be its own. Only the id of their turn says so.
	case !at.Before(r.state.ForkedAt.Add(2 * time.Second)):
		r.state.Copied = false // The copies are written at once.
	}
	return r.state.Copied
}

// unique makes an id of this file one that no other file has: some model providers count
// their ids from 1 in each session. The copies in a fork are left out before that.
func (r *reader) unique(id string) string { return r.key + "/" + id }

func (r *reader) event(p *payload, at time.Time) {
	switch p.Type {
	case "task_started", "task_complete", "turn_aborted":
		r.state.Open = false
		if p.Type == "task_started" && r.state.Stopped != "" {
			r.forget(r.state.Stopped)
			r.state.Stopped = ""
		}
	case "user_message":
		r.user(fromEvent, "", p.Message, at)
	case "token_count":
		if p.Info == nil || p.Info.Total == nil || p.Info.Last == nil || p.Info.Total.Total == r.state.Total {
			return
		}
		r.state.Total = p.Info.Total.Total
		if !r.state.Records {
			r.usage(p.Info.Last, "", "", at)
		}
	case "item_completed":
		if p.Item == nil {
			r.Unknown(agentlog.MissingField, "item")
			return
		}
		if !itemTypes[p.Item.Type] {
			r.Unknown(agentlog.Subtype, "item_completed/"+p.Item.Type)
		}
		if p.Item.Type == "UserMessage" {
			r.user(fromItem, p.Item.ID, textOf(p.Item.Content), at)
			return
		}
		r.item(p, at)
	}
}

func (r *reader) response(p *payload, at time.Time) {
	switch p.Type {
	case "message":
		r.message(p, at)
	case "agent_message":
		// The task of a subagent can be encrypted. The parent gets the answer in the same way.
		text := textOf(p.Content)
		if _, task, ok := strings.Cut(text, "\nPayload:\n"); ok && r.subagent != nil && strings.HasPrefix(text, "Message Type: NEW_TASK") {
			r.request(fromTask, p.ID, cmp.Or(strings.TrimSpace(task), r.subagent.Task), at)
		}
	case "function_call", "custom_tool_call", "local_shell_call", "web_search_call", "tool_search_call", "image_generation_call":
		r.call(p, at)
	case "function_call_output", "custom_tool_call_output", "tool_search_output":
		r.output(p, at)
	}
}

var (
	// skillLine lists a skill and its folder. A name can have that of a plugin before it. Newer
	// versions leave out the description.
	skillLine = regexp.MustCompile(`(?m)^- ([\w.-]+(?::[\w.-]+)*)(?:: .*\(file: (.*)[/\\]SKILL\.md\)|:? \(?(?:file: )?(\S+)[/\\]SKILL\.md\)?)$`)
	// descriptionIn is a line of that list with a description before the file.
	descriptionIn = regexp.MustCompile(`^- \S+: .*\S \(file: `)
	skillName     = regexp.MustCompile(`^<skill>\s*<name>([\w.:-]+)</name>`)
)

func (r *reader) message(p *payload, at time.Time) {
	switch p.Role {
	case "developer":
		for _, text := range textsOf(p.Content) {
			if strings.HasPrefix(text, "<skills_instructions>") || strings.Contains(text, "\n## Skills\n") {
				for _, skill := range skillLine.FindAllStringSubmatch(text, -1) {
					r.listed(skill[1], cmp.Or(skill[2], skill[3]), descriptionIn.MatchString(skill[0]))
				}
			}
		}
	case "user":
		// The words of the user come again in an event. Here are the skills that they named.
		for _, text := range textsOf(p.Content) {
			if name := skillName.FindStringSubmatch(text); name != nil {
				if before := r.state.Skill; before != "" && before != name[1] {
					r.Part.Invoked = append(r.Part.Invoked, agentlog.Invoked{Skill: before, At: at})
				}
				r.state.Skill = name[1]
			}
		}
	case "assistant":
		text := textOf(p.Content)
		if strings.TrimSpace(text) == "" {
			return
		}
		answer := r.answer(p.ID, at)
		r.Text(agentlog.StepTitle, answer.Seq, at, text)
		r.AddText(agentlog.Output, answer.Seq, at, text)
	}
}

// listed notes a skill that the session can use, and the last part of its folder.
func (r *reader) listed(name, folder string, description bool) {
	r.Shown(name, description)
	folder = folder[strings.LastIndexAny(folder, `/\\`)+1:]
	if r.state.Named == nil {
		r.state.Named = map[string][]string{}
	}
	if !slices.Contains(r.state.Named[folder], name) {
		r.state.Named[folder] = append(r.state.Named[folder], name)
	}
}

// answer returns the answer that is being written, or starts one.
func (r *reader) answer(id string, at time.Time) *build.Step {
	if r.state.Open {
		if answer := r.Step(r.state.Answer); answer != nil {
			if at.After(answer.End) {
				answer.End = at
				r.Change(answer)
			}
			return answer
		}
	}
	id = cmp.Or(id, strconv.FormatInt(r.state.Seq+1, 10))
	if r.Step(id) != nil { // Not expected: an id of another kind of step, or one that came twice.
		id += ":" + strconv.FormatInt(r.state.Seq+1, 10)
	}
	if r.state.Request == nil {
		r.Unknown(agentlog.MissingField, "user_message")
	}
	r.state.Answer, r.state.Message, r.state.Open, r.state.Counted = id, r.unique(id), true, false
	answer := r.Add(&build.Step{Step: agentlog.Step{
		SourceID: id, Kind: agentlog.Answer, Name: r.state.Model, Message: r.state.Message, Start: at, End: at, Skill: r.state.Skill,
	}})
	r.state.Skill = ""
	return answer
}

// usage gives the last answer its tokens. An answer that had only reasoning starts here.
func (r *reader) usage(u *tokenUsage, model, response string, at time.Time) {
	if r.state.Answer == "" || r.state.Counted {
		r.state.Open = false
		if response != "" {
			response = "answer:" + response
		}
		r.answer(response, at)
	}
	r.state.Open, r.state.Counted = false, true
	answer := r.Step(r.state.Answer)
	if answer == nil {
		return
	}
	answer.Name = cmp.Or(model, answer.Name)
	answer.Tokens = agentlog.Tokens{
		Input: max(0, u.Input-u.Cached-u.CacheWrite), CacheWrite: u.CacheWrite, CacheRead: u.Cached, Output: u.Output,
	}
	r.Change(answer)
}

// notPrompts are the starts of the texts that Codex writes in the name of the user.
var notPrompts = []string{
	"<environment_context>", "# AGENTS.md instructions", "<user_instructions>", "<recommended_plugins>", "<skill>", "<turn_aborted>",
	"<subagent_notification>", "<codex_internal_context", "<guardian_tool_descriptions>", "<in-app-browser-context",
	"<realtime_delegation>", "<user_action>", "<user_shell_command>", "<hook_prompt",
}

// user reads a prompt.
func (r *reader) user(form promptForm, id, text string, at time.Time) {
	if strings.HasPrefix(strings.TrimSpace(text), "<user_shell_command>") {
		r.Part.Elsewhere = append(r.Part.Elsewhere, at)
	}
	for _, start := range notPrompts {
		if strings.HasPrefix(strings.TrimSpace(text), start) {
			return
		}
	}
	// A program that starts Codex can write its prompt in this form too.
	if r.subagent != nil && strings.HasPrefix(strings.TrimSpace(text), "<task>") {
		return
	}
	if strings.HasPrefix(text, "# ") { // An editor puts what is open in it before the prompt.
		if i := strings.LastIndex(text, "\n## My request for Codex:"); i >= 0 {
			_, text, _ = strings.Cut(text[i+1:], "\n")
		}
	}
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	// The other form of the same prompt comes before anything else happens.
	if current := r.state.Request; current != nil && current.FirstSeq == 0 && !slices.Contains(r.state.Forms, form) {
		r.state.Forms = append(r.state.Forms, form)
		return
	}
	r.request(form, id, text, at)
}

// request starts a request.
func (r *reader) request(form promptForm, id, text string, at time.Time) {
	next := &build.Request{Changed: true}
	number := 1
	if before := r.state.Request; before != nil {
		number = before.Number + 1
	}
	id = cmp.Or(id, "prompt:"+strconv.Itoa(number))
	if r.HasRequest(id) || r.Err != nil {
		return
	}
	r.EndRequest()
	next.Request = agentlog.Request{
		Number: number, RecordID: id, Typed: r.state.Typed, CopyKey: r.unique(id), Start: at, End: at,
	}
	r.state.Request, r.state.Forms, r.state.Open, r.state.Skill = next, []promptForm{form}, false, ""
	r.Text(agentlog.Prompt, int64(number), at, text)
	if r.state.Titled {
		return
	}
	r.state.Titled = true
	if r.subagent == nil {
		r.Text(agentlog.Title, 0, at, text)
	} else if r.subagent.Task == "" {
		r.Text(agentlog.Task, 0, at, text)
	}
}

// forget removes a call from those that wait for a result.
func (r *reader) forget(id string) {
	r.state.Programs = slices.DeleteFunc(r.state.Programs, func(p programCall) bool { return p.ID == id })
	maps.DeleteFunc(r.state.Running, func(_, call string) bool { return call == id })
	maps.DeleteFunc(r.state.Cells, func(_ string, w waitingFor) bool { return w.Call == id })
	delete(r.printed, id)
}

// proofOf returns what the end of the program with this call proves.
func (r *reader) proofOf(call string) proof {
	for i := range r.state.Programs {
		if r.state.Programs[i].ID == call {
			return r.state.Programs[i].Proof
		}
	}
	return proof{}
}
