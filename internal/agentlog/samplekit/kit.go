// Package samplekit writes made-up session histories of coding agents to a folder, with an
// answer sheet that says what a reader must find in them. Tests of the reader and of the
// store use it, so that no real session is ever needed in this repository.
//
// Every name, path, prompt and output in it is invented. The record shapes of Codex are those
// that it writes with a made-up model, and those of Claude Code come from public descriptions
// of its history format:
//
//   - https://docs.rs/crate/claude-code-transcripts/0.1.11/source/src/types.rs
//   - https://lin-guanguo.github.io/llm-memory-research/agent-cli/claude-session-file-schema/
//   - https://frederick-douglas-pearce.github.io/blog/2026/inside-the-subagent-trace-file/
//   - https://wal.sh/research/claude-code-version-drift/
//   - https://dev.to/tznthou/parsing-claude-codes-jsonl-patterns-for-a-schema-that-keeps-moving-2dcj
//
// The same Options give the same bytes: each id comes from a hash of the place where it is
// used, and each time is a fixed distance from Options.End. The ids of Codex start with their
// time, so other Options give other ones.
package samplekit

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// DefaultEnd is the time of the newest record when Options.End is zero.
var DefaultEnd = time.Date(2026, time.March, 14, 15, 0, 0, 0, time.UTC)

// Options changes what the kit writes.
type Options struct {
	// End is about the time of the newest record. A demo sets it to now.
	End time.Time
}

// Answers says what a reader must find in the kit.
type Answers struct {
	Sessions   []*Session
	Extensions []Extension
	// Unknown has what the reader must count as unknown, and nothing else may be.
	Unknown []Unknown
	// MustNotStore has texts that no stored byte may contain: secrets, account ids, the
	// model's thinking and image data.
	MustNotStore []string
	// MustNotReport has names from the histories that a health report must not show. The
	// store may have them.
	MustNotReport []string
	// Skipped is how many lines are not valid JSON and stay out of every count.
	Skipped int
}

// Session is one main history file, or a folder of subagents whose main file is gone.
type Session struct {
	// Scenario says why the session is in the kit.
	Scenario string
	// ID is the name of the history file without its extension.
	ID string
	// File is the path below the kit's folder.
	File   string
	Title  string
	Folder string
	Branch string
	// Version is the agent's version in the last record that has one.
	Version string
	// ParentFileMissing is true when only the subagents of the session exist.
	ParentFileMissing bool
	// ContinuedFrom is the session whose steps this one starts with.
	ContinuedFrom string
	Main          Run
	Subagents     []*Subagent
	// Facts has the kinds of the session's facts, in the order of the contract.
	Facts []string
}

// Subagent is the history of one subagent.
type Subagent struct {
	// ID is the name of the subagent's file without "agent-" and its extension.
	ID   string
	File string
	Name string
	Task string
	// StartedBy is the id of the tool call that started it.
	StartedBy string
	// ParentID is the subagent that started it, or "" for the main agent.
	ParentID string
	Run      Run
}

// Run is what one agent did, in its own file.
type Run struct {
	Requests []Request
	Steps    []Step
}

// Request is one prompt of the user, or the task that a subagent got.
type Request struct {
	// RecordID is the uuid of the prompt's record. PromptID is not unique.
	RecordID  string
	PromptID  string
	Prompt    string
	At        time.Time
	Length    time.Duration
	Inherited bool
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

// The kinds of a step, as in the contract.
const (
	KindAnswer     = "LLM"
	KindTool       = "TOOL"
	KindCompaction = "COMPACTION"
)

// Step is one answer of the model, one tool call or one compaction.
type Step struct {
	// SourceID is the message id of an answer, the id of a tool call, or the uuid of a
	// compaction's record.
	SourceID string
	Kind     string
	// Name is the tool, or the model of an answer.
	Name string
	At   time.Time
	// Took is the time from a call to its result. HasResult is false for a call without one.
	Took      time.Duration
	HasResult bool
	// Mark is what the log says about a tool call, as in the contract.
	Mark  string
	Check *Check
	// Tokens are those of an answer. An inherited step keeps them here, but they count in
	// the session CountedIn.
	Tokens    Tokens
	Inherited bool
	CountedIn string
}

// Check is what the output of a test, build, lint or type check shows.
type Check struct {
	Tool      string
	Verdict   string
	Unmarked  bool
	FeedsPipe bool
}

// Extension is a skill or an MCP server.
type Extension struct {
	Kind           string
	Name           string
	ListedSessions int
	UsedSessions   int
	Uses           int
}

// Unknown is one kind of record, or one missing field, that the reader does not know.
type Unknown struct {
	Level string
	Name  string
	Count int
}

// Tokens returns the tokens that count in the session: those of its own steps, its
// subagents' included, and none of the inherited ones.
func (s *Session) Tokens() Tokens {
	total := s.Main.ownTokens()
	for _, subagent := range s.Subagents {
		total = total.Add(subagent.Run.ownTokens())
	}
	return total
}

func (r *Run) ownTokens() Tokens {
	var total Tokens
	for i := range r.Steps {
		if !r.Steps[i].Inherited {
			total = total.Add(r.Steps[i].Tokens)
		}
	}
	return total
}

// file is one history file of the kit, with its path below the kit's folder.
type file struct {
	path string
	data []byte
}

// Write writes the kit to dir, which it creates, and returns the answer sheet. The history
// folder of Claude Code is dir/claude/projects.
func Write(dir string, options Options) (*Answers, error) {
	kit := build(options, false)
	return kit.answers, writeFiles(dir, kit.files)
}

// WriteCodex writes made-up sessions of Codex to dir, which it creates, and returns their
// answer sheet. The home folder of Codex is dir/codex.
func WriteCodex(dir string, options Options) (*Answers, error) {
	kit := buildCodex(options, false)
	return kit.answers, writeFiles(dir, kit.files)
}

// Advance changes the files that Write wrote, as a running agent does: it ends a line that
// was half written, and writes one file again with other, shorter content. It returns the
// answer sheet for the kit after the change.
func Advance(dir string, options Options) (*Answers, error) {
	return advance(dir, build(options, false), build(options, true))
}

// AdvanceCodex ends the line that WriteCodex left half written, and adds what comes after it.
func AdvanceCodex(dir string, options Options) (*Answers, error) {
	return advance(dir, buildCodex(options, false), buildCodex(options, true))
}

func advance(dir string, before, after *builder) (*Answers, error) {
	old := make(map[string][]byte, len(before.files))
	for _, f := range before.files {
		old[f.path] = f.data
	}
	var changed []file
	for _, f := range after.files {
		if !bytes.Equal(old[f.path], f.data) {
			changed = append(changed, f)
		}
	}
	return after.answers, writeFiles(dir, changed)
}

// writeFiles writes in place, without a rename, because that is what an agent does.
func writeFiles(dir string, files []file) error {
	for _, f := range files {
		path := filepath.Join(dir, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return fmt.Errorf("create the folder of %s: %w", f.path, err)
		}
		if err := os.WriteFile(path, f.data, 0o600); err != nil {
			return fmt.Errorf("write %s: %w", f.path, err)
		}
	}
	return nil
}
