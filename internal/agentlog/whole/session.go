// Package whole has what the readers of the agents share whose history Continua reads whole at each
// change: the history is a database, or a later line of a file changes what an earlier one means.
//
// Such a reader turns the history of a session into a Session. Encode writes it as the lines of a
// made-up file, which the importer reads like the history file of any other agent.
package whole

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/build"
)

// Session is what the history has of one session, or of one subagent.
type Session struct {
	// Sum is a hash of all the rest. Encode sets it. It is the first field, so that every change also changes
	// the start of the made-up file: the importer looks there to see if it can go on, and a Reader cannot.
	Sum string

	Version, Folder, Branch, Remote string
	// Title is the one of the agent, or "": then the first prompt is the title.
	Title string
	// Listed has the skills and MCP servers that the agent could use, and Shown how it saw the skills.
	Listed []agentlog.Extension
	Shown  []agentlog.Shown
	// Records, Known and Skipped are as in a Batch.
	Records, Known, Skipped int64
	Unknowns                []agentlog.Unknown

	// Events are in the order in which they happened.
	Events []Event `json:"-"`
}

// Event is what happened. One of its fields is set.
type Event struct {
	Prompt     *Prompt     `json:",omitempty"`
	Answer     *Answer     `json:",omitempty"`
	Call       *Call       `json:",omitempty"`
	Compaction *Compaction `json:",omitempty"`
	// Elsewhere is the time of something that ran and that no step shows.
	Elsewhere *time.Time `json:",omitempty"`
}

// Prompt is what the user or a parent agent asked.
type Prompt struct {
	ID string
	// Copy is the same in every copy of the prompt, in another session of the agent that goes on from this
	// one, and in nothing else. Without it the prompt has no copies.
	Copy  string
	At    time.Time
	Typed bool
	Text  string
}

// Answer is one answer of the model.
type Answer struct {
	ID, Copy string
	Model    string
	// Start or End can be zero, and then they are the same.
	Start, End     time.Time
	Tokens         agentlog.Tokens
	CacheWriteLong int64
	Text           string
	// Skill is the skill that the user started with the prompt before the answer, or "".
	Skill string
}

// Call is one call of a tool.
type Call struct {
	ID string
	// Answer is the ID of the answer that made the call.
	Answer string
	Name   string
	// Input has the arguments, and Title the one that says best what the call did.
	Input, Title string
	Start        time.Time
	// End is zero for a call without a result.
	End    time.Time
	Mark   agentlog.Mark
	Output string
	// Result is the part of Output that the program printed, when the agent added something to it.
	Result *string `json:",omitempty"`
	// Cut is true when the history does not have the whole output.
	Cut bool

	// IsCommand is true for a shell command, and Line is its text.
	IsCommand bool
	Line      string
	ExitCode  *int
	// Subagent is the id of the subagent that the call started, or "".
	Subagent string
	// Skill is the skill that the call started. Reads and Changes have the files that it read or changed.
	Skill          string
	Reads, Changes []string `json:"-"`
	// Untold is true when the agent never stores how a call ended. Reading a skill then counts as its use.
	Untold bool `json:"-"`
}

// Compaction is a place where the agent made its context smaller.
type Compaction struct {
	ID, Copy string
	// Trigger says why, such as "auto".
	Trigger string
	At      time.Time
}

// Unknown counts something that the reader does not know.
func (s *Session) Unknown(level agentlog.Level, name string) {
	i := slices.IndexFunc(s.Unknowns, func(u agentlog.Unknown) bool { return u.Level == level && u.Name == name })
	if i < 0 {
		i = len(s.Unknowns)
		s.Unknowns = append(s.Unknowns, agentlog.Unknown{Level: level, Name: name, Version: s.Version})
	}
	s.Unknowns[i].Count++
}

// Listing notes a skill or an MCP server that the agent could use.
func (s *Session) Listing(kind agentlog.ExtensionKind, name string) {
	if e := (agentlog.Extension{Kind: kind, Name: name}); name != "" && !slices.Contains(s.Listed, e) {
		s.Listed = append(s.Listed, e)
	}
}

// ShowSkill notes a skill of the list that the agent got.
func (s *Session) ShowSkill(name string, description bool) {
	s.Listing(agentlog.Skill, name)
	if name != "" && !slices.ContainsFunc(s.Shown, func(shown agentlog.Shown) bool { return shown.Skill == name }) {
		s.Shown = append(s.Shown, agentlog.Shown{Skill: name, Description: description})
	}
}

// Add adds events at the end.
func (s *Session) Add(events ...Event) { s.Events = append(s.Events, events...) }

// Encode writes the session as the lines of a file.
func (s *Session) Encode() ([]byte, error) {
	s.complete()
	var events bytes.Buffer
	encoder := json.NewEncoder(&events)
	encoder.SetEscapeHTML(false)
	for i := range s.Events {
		if err := encoder.Encode(&s.Events[i]); err != nil {
			return nil, fmt.Errorf("write a session as lines: %w", err)
		}
	}
	s.Sum = ""
	head := struct{ Session *Session }{s}
	first, err := json.Marshal(head)
	if err != nil {
		return nil, fmt.Errorf("write a session as lines: %w", err)
	}
	sum := sha256.New()
	sum.Write(first)
	sum.Write(events.Bytes())
	s.Sum = hex.EncodeToString(sum.Sum(nil))
	if first, err = json.Marshal(head); err != nil {
		return nil, fmt.Errorf("write a session as lines: %w", err)
	}
	return append(append(first, '\n'), events.Bytes()...), nil
}

// ids gives each step and each prompt an ID that nothing else of its kind has.
type ids map[string]int

func (seen ids) unique(id, copied *string) {
	seen[*id]++
	n := seen[*id]
	if n == 1 && *id != "" {
		return
	}
	*id = fmt.Sprintf("%s#%d", *id, n)
	if copied != nil {
		*copied = "" // Nothing says which message it is a copy of.
	}
}

// isTime reports whether the store can have a time. An agent can write one in another unit.
func isTime(at time.Time) bool { return at.Year() > 1970 && at.Year() < 3000 }

// complete fills in what follows from the rest: times, ids that are there twice, and skills in use.
func (s *Session) complete() {
	for i := range s.Events {
		for _, at := range s.Events[i].times() {
			if !isTime(*at) {
				*at = time.Time{}
			}
		}
	}
	last := time.Time{}
	fill := func(at *time.Time) {
		*at = cmp.Or(*at, last)
		if at.After(last) {
			last = *at
		}
	}
	for i := range s.Events { // The first events can lack a time.
		if at := s.Events[i].start(); !at.IsZero() {
			last = at
			break
		}
	}
	prompts, steps := ids{}, ids{}
	answers := map[string]string{} // The new ID of the last answer with an ID.
	first := map[string]*Call{}
	for i := range s.Events {
		switch e := &s.Events[i]; {
		case e.Prompt != nil:
			prompts.unique(&e.Prompt.ID, &e.Prompt.Copy)
			fill(&e.Prompt.At)
		case e.Answer != nil:
			a := e.Answer
			before := a.ID
			steps.unique(&a.ID, &a.Copy)
			answers[before] = a.ID
			a.Start = cmp.Or(a.Start, a.End)
			fill(&a.Start)
			if a.End.Before(a.Start) {
				a.End = a.Start
			}
			if _, known := first[a.Skill]; a.Skill != "" && !known {
				first[a.Skill] = nil // Its text came with the prompt.
			}
		case e.Call != nil:
			steps.unique(&e.Call.ID, nil)
			if id, ok := answers[e.Call.Answer]; ok {
				e.Call.Answer = id
			}
			fill(&e.Call.Start)
			if c := e.Call; !c.End.IsZero() && c.End.Before(c.Start) {
				c.End = c.Start
			}
			useSkills(e.Call, first)
		case e.Compaction != nil:
			steps.unique(&e.Compaction.ID, &e.Compaction.Copy)
			fill(&e.Compaction.At)
		case e.Elsewhere != nil:
			fill(e.Elsewhere)
		}
	}
}

func (e *Event) times() []*time.Time {
	switch {
	case e.Prompt != nil:
		return []*time.Time{&e.Prompt.At}
	case e.Answer != nil:
		return []*time.Time{&e.Answer.Start, &e.Answer.End}
	case e.Call != nil:
		return []*time.Time{&e.Call.Start, &e.Call.End}
	case e.Compaction != nil:
		return []*time.Time{&e.Compaction.At}
	case e.Elsewhere != nil:
		return []*time.Time{e.Elsewhere}
	default:
		return nil
	}
}

func (e *Event) start() time.Time {
	switch {
	case e.Prompt != nil:
		return e.Prompt.At
	case e.Answer != nil:
		return cmp.Or(e.Answer.Start, e.Answer.End)
	case e.Call != nil:
		return e.Call.Start
	case e.Compaction != nil:
		return e.Compaction.At
	default:
		return time.Time{}
	}
}

var (
	// installed is in the path of a skill that an agent can use. A repository can have others that
	// somebody works on.
	installed = regexp.MustCompile(`(?:^|/)\.[\w-][\w.-]*/(?:[^/]+/)*?skills/`)
	worktree  = regexp.MustCompile(`/worktrees/`)
)

// skillIn returns the skill of a file, or "".
func skillIn(file string) string {
	file = strings.ReplaceAll(file, `\`, "/")
	if parts := worktree.Split(file, -1); len(parts) > 1 {
		file = parts[len(parts)-1]
	}
	if !installed.MatchString(file) {
		return ""
	}
	return build.SkillOf(file)
}

// useSkills says which skill a call started: the first one that reads the file of a skill does. When
// the agent changes the file later, reading it was work on the skill. first has these calls.
func useSkills(c *Call, first map[string]*Call) {
	if c.Mark != agentlog.OK && !c.Untold {
		return
	}
	if c.Skill != "" {
		if _, known := first[c.Skill]; !known {
			first[c.Skill] = nil
		}
		return
	}
	for _, file := range c.Changes {
		skill := skillIn(file)
		if skill == "" {
			continue
		}
		if reader := first[skill]; reader != nil {
			reader.Skill = ""
		}
		first[skill] = nil
	}
	for _, file := range c.Reads {
		skill := skillIn(file)
		if _, known := first[skill]; skill != "" && !known && c.Skill == "" {
			c.Skill = skill
			first[skill] = c
		}
	}
}

// Command makes a call one of a shell command.
func (c *Call) Command(line, folder string) {
	c.IsCommand, c.Line = true, line
	c.Reads = append(c.Reads, build.SkillFiles(line, folder)...)
}

// titles are the arguments that say best what a call did, the best one first.
var titles = []string{
	"command", "cmd", "file_path", "filePath", "target_file", "notebook_path", "AbsolutePath", "TargetFile", "CommandLine",
	"pattern", "query", "Query", "url", "Url", "skill", "name", "description", "path", "DirectoryPath", "SearchPath", "tool_name",
}

// TitleOf returns the argument of a call that says best what it did.
func TitleOf(input json.RawMessage) string {
	var arguments map[string]json.RawMessage
	if json.Unmarshal(input, &arguments) != nil {
		return ""
	}
	for _, name := range titles {
		if text := TextOf(arguments[name]); text != "" {
			return text
		}
	}
	return ""
}

// TextOf returns a JSON text, or "" for anything else.
func TextOf(value json.RawMessage) (text string) {
	if json.Unmarshal(value, &text) != nil {
		return ""
	}
	return text
}

// Key names a history file by its agent and by what tells it from the agent's other ones. It is a hash,
// because this can be private text.
func Key(agent agentlog.Agent, name string) string {
	sum := sha256.Sum256([]byte(string(agent) + "/" + name))
	return hex.EncodeToString(sum[:16])
}
