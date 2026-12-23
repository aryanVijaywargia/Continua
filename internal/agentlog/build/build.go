// Package build has what the readers of all agents do in the same way: it numbers the steps
// and requests that a reader finds in a history file, and puts what changed into batches.
package build

import (
	"slices"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// Progress is the part of a reader's state that the Builder keeps. It is stored, so it must
// not have private text.
type Progress struct {
	// Seq is that of the last step, and Request the last request, or nil before the first.
	Seq     int64    `json:"seq"`
	Request *Request `json:"request,omitempty"`
	// Last is the time of the last record that had one.
	Last    time.Time `json:"last"`
	Version string    `json:"version,omitempty"`
}

// Request is a request that can still change.
type Request struct {
	agentlog.Request
	// Command is true for a command of the agent's own prompt, such as /cost. Only some of
	// them start a turn of the model; for the others, Before is the request to go back to.
	Command bool     `json:"command,omitempty"`
	Before  *Request `json:"before,omitempty"`
	Changed bool     `json:"-"`
}

// Step is a step that can still change.
type Step struct {
	agentlog.Step
	// Line is the text of a shell command that has no result yet.
	Line    string
	changed bool
}

// Builder makes the batches of one history file.
type Builder struct {
	Stored agentlog.Stored
	// Part is the batch so far.
	Part *agentlog.Batch
	// Err is the first error of Stored.
	Err error

	progress *Progress
	// steps has the steps of this pass by their SourceID.
	steps   map[string]*Step
	changed []*Step
	listed  map[agentlog.Extension]bool
	// ended has the RecordIDs of the requests that this pass has put into a batch.
	ended map[string]bool
}

// New returns a Builder that goes on after progress, which it changes. stored is nil at the
// start of a file.
func New(progress *Progress, stored agentlog.Stored) *Builder {
	return &Builder{Stored: stored, Part: &agentlog.Batch{}, progress: progress, steps: map[string]*Step{}, listed: map[agentlog.Extension]bool{}, ended: map[string]bool{}}
}

// Take returns the batch and starts the next one.
func (b *Builder) Take() *agentlog.Batch {
	b.EndRequest()
	for _, s := range b.changed {
		s.changed = false
		b.Part.Steps = append(b.Part.Steps, s.Step)
	}
	batch := b.Part
	b.Part, b.changed = &agentlog.Batch{}, nil
	return batch
}

// EndRequest puts the current request into the batch when it changed.
func (b *Builder) EndRequest() {
	if current := b.progress.Request; current != nil && current.Changed {
		current.Changed = false
		b.Part.Requests = append(b.Part.Requests, current.Request)
		b.ended[current.RecordID] = true
	}
}

// HasRequest reports whether the history already had a request with this RecordID.
func (b *Builder) HasRequest(recordID string) bool {
	if current := b.progress.Request; b.ended[recordID] || current != nil && current.RecordID == recordID {
		return true
	}
	if b.Stored == nil || b.Err != nil {
		return false
	}
	found, err := b.Stored.HasRequest(recordID)
	if err != nil {
		b.Err = err
	}
	return found
}

// Version notes the agent's version.
func (b *Builder) Version(version string) {
	if version == "" {
		return
	}
	b.progress.Version, b.Part.Version = version, version
	if !slices.Contains(b.Part.Versions, version) {
		b.Part.Versions = append(b.Part.Versions, version)
	}
}

// Unknown counts something that the reader does not know.
func (b *Builder) Unknown(level agentlog.Level, name string) {
	i := slices.IndexFunc(b.Part.Unknowns, func(u agentlog.Unknown) bool { return u.Level == level && u.Name == name })
	if i < 0 {
		i = len(b.Part.Unknowns)
		b.Part.Unknowns = append(b.Part.Unknowns, agentlog.Unknown{Level: level, Name: name, Version: b.progress.Version})
	}
	b.Part.Unknowns[i].Count++
}

// Text adds a text that takes the place of the one that is there.
func (b *Builder) Text(role agentlog.Role, n int64, at time.Time, text string) {
	if text != "" {
		b.Part.Texts = append(b.Part.Texts, agentlog.Text{Role: role, N: n, At: at, Text: text})
	}
}

// AddText adds a text at the end of the one that is there.
func (b *Builder) AddText(role agentlog.Role, n int64, at time.Time, text string) {
	if text != "" {
		b.Part.Texts = append(b.Part.Texts, agentlog.Text{Role: role, N: n, At: at, Text: text, Append: true})
	}
}

// Listed notes a skill or an MCP server that the agent could use.
func (b *Builder) Listed(kind agentlog.ExtensionKind, name string) {
	extension := agentlog.Extension{Kind: kind, Name: name}
	if name != "" && !slices.Contains(b.Part.Listed, extension) {
		b.Part.Listed = append(b.Part.Listed, extension)
		b.listed[extension] = true
	}
}

// Shown notes a skill of the list that the agent got. Of several lists in a file, the best one counts.
func (b *Builder) Shown(skill string, description bool) {
	b.Listed(agentlog.Skill, skill)
	i := slices.IndexFunc(b.Part.Shown, func(s agentlog.Shown) bool { return s.Skill == skill })
	if i < 0 {
		b.Part.Shown = append(b.Part.Shown, agentlog.Shown{Skill: skill, Description: description})
		return
	}
	b.Part.Shown[i].Description = b.Part.Shown[i].Description || description
}

// IsListed reports whether the file has listed the skill or the MCP server so far.
func (b *Builder) IsListed(kind agentlog.ExtensionKind, name string) bool {
	extension := agentlog.Extension{Kind: kind, Name: name}
	if b.listed[extension] || b.Stored == nil || b.Err != nil {
		return b.listed[extension]
	}
	found, err := b.Stored.HasListed(extension)
	if err != nil {
		b.Err = err
	}
	return found
}

// Step returns the step with this id, from this pass or from the store, or nil.
func (b *Builder) Step(id string) *Step {
	if s := b.steps[id]; s != nil || b.Stored == nil || b.Err != nil {
		return s
	}
	found, line, err := b.Stored.Step(id)
	if err != nil {
		b.Err = err
	}
	if found == nil {
		return nil
	}
	s := &Step{Step: *found, Line: line}
	b.steps[id] = s
	return s
}

// Output returns what the store has of the output of a step, and its size before it was cut.
func (b *Builder) Output(id string) (text string, size int64) {
	if b.Stored == nil || b.Err != nil {
		return "", 0
	}
	text, size, err := b.Stored.Output(id)
	if err != nil {
		b.Err = err
	}
	return text, size
}

// Add gives a new step its place.
func (b *Builder) Add(s *Step) *Step {
	b.progress.Seq++
	s.Seq = b.progress.Seq
	if current := b.progress.Request; current != nil {
		s.Request = current.Number
		if current.FirstSeq == 0 {
			current.FirstSeq = s.Seq
		}
		if current.Answer == "" && s.Kind == agentlog.Answer {
			current.Answer = s.Message
		}
	}
	b.steps[s.SourceID] = s
	b.Change(s)
	return s
}

// Change puts a step into the batch, and moves the end of its request.
func (b *Builder) Change(s *Step) {
	if !s.changed {
		s.changed = true
		b.changed = append(b.changed, s)
	}
	current := b.progress.Request
	if current == nil || s.Request != current.Number {
		return
	}
	current.Changed = true
	for _, at := range []time.Time{s.Start, s.End} {
		if at.After(current.End) {
			current.End = at
		}
	}
}

// Ran says what the shell command of a step does and how it went. result is nil for a command
// that has none, or whose result the history does not say.
func (b *Builder) Ran(s *Step, result *shell.Result) {
	line := shell.Parse(s.Line)
	c := agentlog.Command{
		Seq: s.Seq, Text: s.Line, ReadsOnly: len(line.Commands) > 0 && line.ReadsOnly(), CheckVersion: shell.CheckVersion,
	}
	if result != nil {
		c.ExitCode = result.ExitCode
		c.ErrorClass, c.MainFailed = string(line.ErrorClass(*result)), line.MainFailed(*result)
		if check := line.Check(*result); check != nil {
			c.CheckTool, c.CheckVerdict, c.Evidence = check.Tool, string(check.Verdict), check.Evidence
			c.FeedsPipe, c.CheckByMain, c.RanNothing = check.FeedsPipe, check.ByMain, check.RanNothing
		}
	}
	b.Part.Commands = append(b.Part.Commands, c)
}
