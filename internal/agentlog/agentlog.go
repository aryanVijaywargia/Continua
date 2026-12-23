// Package agentlog has the one shape that the session histories of all coding agents are
// read into: requests, their steps, and the texts of both. A package per agent, such as
// claudecode, turns that agent's files into it, and internal/coding stores it.
package agentlog

import (
	"fmt"
	"regexp"
	"time"
	"unicode/utf8"
)

// Agent names a coding agent, as in the contract.
type Agent string

// The agents whose histories the packages with their names read.
const (
	ClaudeCode  Agent = "claude_code"
	Codex       Agent = "codex"
	OpenCode    Agent = "opencode"
	Antigravity Agent = "antigravity"
	Pi          Agent = "pi"
	Grok        Agent = "grok"
	Cursor      Agent = "cursor"
)

// Agents has them all.
var Agents = []Agent{ClaudeCode, Codex, OpenCode, Antigravity, Pi, Grok, Cursor}

// Name returns the agent as its users call it.
func (a Agent) Name() string {
	switch a {
	case ClaudeCode:
		return "Claude Code"
	case Codex:
		return "Codex"
	case OpenCode:
		return "OpenCode"
	case Antigravity:
		return "Antigravity"
	case Pi:
		return "Pi"
	case Grok:
		return "Grok"
	case Cursor:
		return "Cursor"
	default:
		return string(a)
	}
}

// UnknownModel is the model of an answer whose history does not name it.
const UnknownModel = "unknown"

// KeepsResults reports whether the history says how a call ended. Without that nobody sees a problem.
func (a Agent) KeepsResults() bool { return a != Cursor }

// Source is one history file: the main file of a session, or the file of a subagent.
type Source struct {
	Agent Agent
	// Key names the file on this machine. It is a hash, because a path is private text.
	Key string
	// SessionID is the name of the session's main file, and MainKey the Key of that file,
	// also when only the files of its subagents are left.
	SessionID string
	MainKey   string
	// GoesOnFrom is the MainKey of the session that this one goes on from, when the history
	// says so and has no copy of the earlier steps, or "".
	GoesOnFrom string
	// Subagent is nil for a main file.
	Subagent *Subagent
	// Parents has the Keys of the subagents that this one was started by, directly or not.
	Parents []string
}

// Subagent says which subagent wrote a file.
type Subagent struct {
	ID string
	// Name is the type of the subagent, such as "Explore".
	Name string
	// Task is the short description that the parent agent gave. It is private text.
	Task string
	// StartedBy is the id of the tool call that started it, or "" when nothing says so.
	StartedBy string
}

// Reader turns the lines of one history file into batches.
type Reader interface {
	// Line reads one complete line.
	Line(line []byte)
	// Batch returns what the lines since the last call say, and what a new Reader needs to
	// go on after them. That state has no private text.
	Batch() (batch *Batch, state string, err error)
}

// Stored has what earlier batches of the same file left in the store. A Reader that goes on
// in the middle of a file asks it for a step whose first line it did not see.
type Stored interface {
	// Step returns nil when there is no step with this SourceID. command is the text of a
	// shell command, as far as it is stored.
	Step(sourceID string) (step *Step, command string, err error)
	// Output returns the output that earlier batches gave a step, and its size before it was
	// cut.
	Output(sourceID string) (text string, size int64, err error)
	HasRequest(recordID string) (bool, error)
	HasListed(extension Extension) (bool, error)
}

// Batch is what a reader found in one part of a file. A request or a step that a later
// batch changes comes again, whole, with the same number.
type Batch struct {
	Requests []Request
	// Dropped has the numbers of requests of earlier batches that were none after all, the
	// last one first. The next requests take the numbers.
	Dropped  []int
	Steps    []Step
	Commands []Command
	Texts    []Text
	// Listed has the skills and MCP servers that the agent could use.
	Listed []Extension
	// Shown says how the agent saw the skills of its list. Its description is what tells it when to
	// open one, and an agent with many skills leaves some of them out.
	Shown []Shown
	// Invoked has the skills that the agent says it has in use. It can have started them long
	// before, also in a step that the history has.
	Invoked []Invoked
	// Elsewhere has the times at which something ran that no step shows: a command that the user
	// ran in the prompt of the agent, or the work before a file that starts with a summary.
	Elsewhere []time.Time

	// Folder is where the agent worked, and Version the agent's version in the last record
	// that has one. Both are "" when the part does not say.
	Folder  string
	Version string
	// Remote is the address of the repository of Folder on a server, or "". It can have a password, so
	// only a hash of it is stored.
	Remote string
	// Moved is true when Folder takes the place of the one in an earlier part of the file.
	Moved bool
	// Versions has every version in the part.
	Versions []string

	// Records counts the lines that are valid JSON, KnownRecords those of a type that the
	// reader knows, and SkippedLines the others.
	Records, KnownRecords, SkippedLines int64
	Unknowns                            []Unknown
}

// Request is one prompt of the user, or the task that a subagent got, and what the agent did
// until the next one.
type Request struct {
	// Number counts from 1 in the file.
	Number   int
	RecordID string
	// PromptID is the agent's own id of the prompt, or "". Several prompts can have one.
	PromptID string
	// Typed is true for a prompt that a person typed, and false for one that a program, a
	// schedule or a parent agent sent.
	Typed bool
	// CopyKey is the same in every copy of the prompt's record.
	CopyKey string
	// Answer is the Message of the first answer, or "" without one.
	Answer string
	Start  time.Time
	// End is the end of the last step so far, or Start without one. A step that ends after
	// the next request started moves it later.
	End time.Time
	// FirstSeq is the Seq of the first step, or 0.
	FirstSeq int64
}

// Kind is the kind of a step, as in the contract.
type Kind string

// The kinds of a step.
const (
	Answer     Kind = "LLM"
	Tool       Kind = "TOOL"
	Compaction Kind = "COMPACTION"
)

// Mark is what the log says about a tool call, as in the contract. A call with NoResult and an
// End has ended, and the log does not say how, or it never started.
type Mark string

// The marks of a tool call.
const (
	OK          Mark = "ok"
	Failed      Mark = "error"
	Denied      Mark = "denied"
	HookBlocked Mark = "hook_blocked"
	Interrupted Mark = "interrupted"
	NoResult    Mark = "no_result"
)

// Step is one answer of the model, one tool call with its result, or one compaction. It has
// no private text.
type Step struct {
	// Seq counts from 1 in the file.
	Seq int64
	// Request is the Number of its request, or 0 before the first one.
	Request int
	// SourceID is the agent's id of the answer, of the call or of the compaction.
	SourceID string
	Kind     Kind
	// Name is the tool, or the model of an answer.
	Name string
	// Message is the same in every copy of the answer that the step belongs to. The session
	// that owns the answer owns the step.
	Message string
	Start   time.Time
	// End is zero for a call without a result.
	End time.Time
	// Mark is "" for a step that is no tool call.
	Mark Mark
	// Command is true for a shell command, which has a Command in the batch too.
	Command bool
	Tokens  Tokens
	// CacheWriteLong is the part of Tokens.CacheWrite that the cache keeps for an hour, and Fast
	// is true for an answer in the fast mode. Both only change the price.
	CacheWriteLong int64
	Fast           bool
	// StartedSubagent is the id of the subagent that the call started, when its result has it.
	StartedSubagent string
	// Skill is the skill that the call started, or "".
	Skill string
}

// Command says what a shell command did. Text and Evidence are private.
type Command struct {
	// Seq is that of its step.
	Seq  int64
	Text string
	// ReadsOnly is true for a command that changes nothing, such as ls.
	ReadsOnly bool
	// ExitCode is nil when the log does not say.
	ExitCode *int
	// ErrorClass says why the command failed, or is "".
	ErrorClass string
	// MainFailed is true when only the main command of the line can be why it has an error mark.
	MainFailed bool
	// CheckTool is the test runner, compiler, linter or type checker that ran, or "", and
	// CheckVerdict is what the output shows, as in the contract. Evidence is the line that
	// shows a failure. With FeedsPipe the shell returns the result of the next command in the
	// pipe, not that of the check. With CheckByMain the check is the main command of the line.
	// CheckVersion is that of the code which found all this.
	CheckTool, CheckVerdict, Evidence string
	FeedsPipe, CheckByMain            bool
	// RanNothing is true for a test run that ran no test.
	RanNothing   bool
	CheckVersion int
}

// ExtensionKind is the kind of an Extension, as in the contract.
type ExtensionKind string

// The kinds of an extension.
const (
	Skill     ExtensionKind = "skill"
	MCPServer ExtensionKind = "mcp_server"
)

// Extension is a skill or an MCP server.
type Extension struct {
	Kind ExtensionKind
	Name string
}

// Shown is a skill in the list that an agent got, with its description or only with its name.
type Shown struct {
	Skill       string
	Description bool
}

// Invoked is a skill in use, and when the agent said so.
type Invoked struct {
	Skill string
	At    time.Time
}

// Tokens has the counts that the contract keeps apart.
type Tokens struct {
	Input, CacheWrite, CacheRead, Output int64
}

// Add returns the sum of t and other.
func (t Tokens) Add(other Tokens) Tokens {
	return Tokens{
		Input:      t.Input + other.Input,
		CacheWrite: t.CacheWrite + other.CacheWrite,
		CacheRead:  t.CacheRead + other.CacheRead,
		Output:     t.Output + other.Output,
	}
}

// Role says what a text is.
type Role string

// The roles of a text. The first three belong to the file, so their N is 0; a prompt has the
// number of its request, and the others the seq of their step.
const (
	Title     Role = "title"
	Branch    Role = "branch"
	Task      Role = "task"
	Prompt    Role = "prompt"
	StepTitle Role = "step_title"
	Input     Role = "input"
	Output    Role = "output"
)

// Text is private text as the history has it. The store masks its secrets and cuts it.
type Text struct {
	Role Role
	N    int64
	// At is zero for a title when no record had a time yet.
	At   time.Time
	Text string
	// Append adds the text to the one that is there. Otherwise it takes its place.
	Append bool
	// Size is the length of a text that the reader has cut with LeaveOut, or 0.
	Size int64
}

// LeaveOut returns the start and the end of a text of this size, and says between them how much
// is not there. Each can be cut inside a character.
func LeaveOut(first, last string, size int64) string {
	for first != "" {
		if r, n := utf8.DecodeLastRuneInString(first); r != utf8.RuneError || n != 1 {
			break
		}
		first = first[:len(first)-1]
	}
	for last != "" && !utf8.RuneStart(last[0]) {
		last = last[1:]
	}
	return fmt.Sprintf("%s\n[... %d bytes left out ...]\n%s", first, size-int64(len(first)+len(last)), last)
}

var leftOut = regexp.MustCompile(`\n\[\.{3} \d+ bytes left out \.{3}\]\n`)

// SplitLeftOut returns the two parts that LeaveOut put together.
func SplitLeftOut(text string) (first, last string) {
	at := leftOut.FindStringIndex(text)
	if at == nil {
		return text, ""
	}
	return text[:at[0]], text[at[1]:]
}

// Level says what a reader did not know, as in the contract.
type Level string

// The levels of an Unknown.
const (
	RecordType   Level = "record_type"
	Subtype      Level = "subtype"
	BlockType    Level = "block_type"
	MissingField Level = "missing_field"
)

// Unknown is one kind of record that the reader does not know, or one field that a record
// lacks. A new version of the agent brings them.
type Unknown struct {
	Level Level
	Name  string
	// Version is the agent's version that had it first.
	Version string
	Count   int64
}

// File is a history file on this machine.
type File struct {
	Source Source
	// Path is private text: it must not be stored.
	Path    string
	Size    int64
	ModTime time.Time
	// Err is why nothing of the file can be read, or nil. Its Source can lack the rest of what
	// the file says about itself then.
	Err error
}

// History finds and reads the history files of one agent.
type History interface {
	Agent() Agent
	// Folder is where the history is. It need not exist.
	Folder() string
	// Files lists the files. With all false it looks only for new files and at those that
	// changed in the last day, and has the others as they were at the call before. It is safe
	// for use by several goroutines. The files that it returns with an error are good: the
	// error says what else could not be read.
	Files(all bool) ([]File, error)
	// Count returns how many files Files would list, and their size. It opens none of them, so
	// it can be called before the user lets Continua read them.
	Count() (files int, bytes int64)
	// Where returns the folder in which the session of a file started, or "" when the file does not
	// say it yet, also when it has only a copy of another session so far. It reads only the start of
	// the file.
	Where(file *File) (folder string, err error)
	// Checked reports whether the reader was compared with real files of this version of the
	// agent.
	Checked(version string) bool
	// ReaderVersion changes when a Reader finds something else in the same file.
	ReaderVersion() int
	// NewReader returns a Reader that goes on after the batch with this state. For the start
	// of a file the state is "" and stored is nil.
	NewReader(source *Source, state string, stored Stored) (Reader, error)
}
