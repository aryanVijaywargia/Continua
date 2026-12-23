package whole

import (
	"encoding/json"
	"fmt"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/build"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// Version returns what ReaderVersion of a history says for a reader of this version. A change of what
// this package or that reader finds needs a new one, and so does a new shell.CheckVersion.
func Version(reader int) int { return (reader*100+version)*1000 + shell.CheckVersion }

// version is that of this package.
const version = 2

// reader turns the lines of a Session into batches. Each change of the history gives a file with
// another start, so it always reads the whole file.
type reader struct {
	*build.Builder
	progress build.Progress
	source   *agentlog.Source
	subagent bool
	hasTitle bool
	// answers has the message of each answer by its ID.
	answers map[string]string
}

// NewReader returns a Reader for the lines that Encode writes.
func NewReader(source *agentlog.Source) agentlog.Reader {
	r := &reader{source: source, subagent: source.Subagent != nil, answers: map[string]string{}}
	r.Builder = build.New(&r.progress, nil)
	return r
}

// message returns the key of a message. The keys of all sessions of all agents are in one place, and an ID
// says nothing outside its session.
func (r *reader) message(id, copied string) string {
	if copied != "" {
		return string(r.source.Agent) + " " + copied
	}
	return r.source.Key + " " + id
}

// Batch implements agentlog.Reader.
func (r *reader) Batch() (batch *agentlog.Batch, state string, err error) {
	return r.Take(), "", r.Err
}

// Line implements agentlog.Reader.
func (r *reader) Line(line []byte) {
	var record struct {
		Session *Session
		Event
	}
	if line == nil { // It was too long.
		r.Part.SkippedLines++
		return
	}
	if err := json.Unmarshal(line, &record); err != nil {
		r.Err = fmt.Errorf("read the lines of a session: %w", err)
		return
	}
	switch {
	case record.Session != nil:
		r.session(record.Session)
	case record.Prompt != nil:
		r.prompt(record.Prompt)
	case record.Answer != nil:
		r.answer(record.Answer)
	case record.Call != nil:
		r.call(record.Call)
	case record.Compaction != nil:
		c := record.Compaction
		r.Add(&build.Step{Step: agentlog.Step{SourceID: c.ID, Kind: agentlog.Compaction, Name: c.Trigger, Message: r.message(c.ID, c.Copy), Start: c.At}})
	case record.Elsewhere != nil:
		r.Part.Elsewhere = append(r.Part.Elsewhere, *record.Elsewhere)
	}
}

func (r *reader) session(s *Session) {
	r.Version(s.Version)
	r.Part.Folder, r.Part.Remote = s.Folder, s.Remote
	r.Part.Records, r.Part.KnownRecords, r.Part.SkippedLines = s.Records, s.Known, s.Skipped
	r.Part.Unknowns = s.Unknowns
	for _, listed := range s.Listed {
		r.Listed(listed.Kind, listed.Name)
	}
	r.Part.Shown = s.Shown
	// Without a time a text gets that of the file.
	r.Part.Texts = append(r.Part.Texts, agentlog.Text{Role: agentlog.Branch, Text: s.Branch})
	if s.Branch == "" {
		r.Part.Texts = nil
	}
	if s.Title != "" && !r.subagent {
		r.hasTitle = true
		r.Part.Texts = append(r.Part.Texts, agentlog.Text{Role: agentlog.Title, Text: s.Title})
	}
}

func (r *reader) prompt(p *Prompt) {
	r.EndRequest()
	next := &build.Request{Changed: true, Request: agentlog.Request{
		Number: 1, RecordID: p.ID, Typed: p.Typed && !r.subagent, CopyKey: r.message(p.ID, p.Copy), Start: p.At, End: p.At,
	}}
	if before := r.progress.Request; before != nil {
		next.Number = before.Number + 1
	}
	r.progress.Request = next
	r.Text(agentlog.Prompt, int64(next.Number), p.At, p.Text)
	if !r.hasTitle && !r.subagent && p.Text != "" {
		r.hasTitle = true
		r.Text(agentlog.Title, 0, p.At, p.Text)
	}
}

func (r *reader) answer(a *Answer) {
	message := r.message(a.ID, a.Copy)
	r.answers[a.ID] = message
	s := r.Add(&build.Step{Step: agentlog.Step{
		SourceID: a.ID, Kind: agentlog.Answer, Name: a.Model, Message: message, Start: a.Start, End: a.End,
		Tokens: a.Tokens, CacheWriteLong: a.CacheWriteLong, Skill: a.Skill,
	}})
	r.Text(agentlog.StepTitle, s.Seq, a.Start, a.Text)
	r.Text(agentlog.Output, s.Seq, a.Start, a.Text)
}

func (r *reader) call(c *Call) {
	message, ok := r.answers[c.Answer]
	if !ok {
		message = r.message(c.ID, "")
	}
	if c.Mark == "" {
		c.Mark = agentlog.NoResult
	}
	s := r.Add(&build.Step{Line: c.Line, Step: agentlog.Step{
		SourceID: c.ID, Kind: agentlog.Tool, Name: c.Name, Message: message, Start: c.Start, End: c.End, Mark: c.Mark,
		Command: c.IsCommand, StartedSubagent: c.Subagent, Skill: c.Skill,
	}})
	r.Text(agentlog.Input, s.Seq, c.Start, c.Input)
	r.Text(agentlog.StepTitle, s.Seq, c.Start, c.Title)
	r.Text(agentlog.Output, s.Seq, c.Start, c.Output)
	if !c.IsCommand {
		return
	}
	if c.Mark != agentlog.OK && c.Mark != agentlog.Failed {
		r.Ran(s, nil)
		return
	}
	result := &shell.Result{Output: c.Output, Marked: c.Mark == agentlog.Failed, ExitCode: c.ExitCode, Cut: c.Cut}
	if c.Result != nil {
		result.Output = *c.Result
	}
	r.Ran(s, result)
}
