package coding

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

const (
	// maxProblems is how many problems a session shows.
	maxProblems = 200
	// maxPrompt is how many characters of a prompt a session shows.
	maxPrompt = 500
)

// ProblemStep is a step that is worth a look.
type ProblemStep struct {
	Problem Problem
	Step    StepRef
	At      time.Time
	Title   string
}

// Request is one prompt of the user with what the agent and its subagents did for it.
type Request struct {
	ID        string
	Number    int64
	Prompt    string
	PromptCut bool
	StartedAt time.Time
	EndedAt   time.Time
	// Length is how long the agent worked on it, as Session.Length.
	Length time.Duration
	Tokens agentlog.Tokens
	// Steps are those of the main agent.
	Steps int64
	// FirstSeq is nil for a request without a step.
	FirstSeq  *int64
	Inherited bool
	// Automatic is true when nobody typed the prompt.
	Automatic bool
	Facts     []Fact
}

// Subagent is one subagent, without the subagents that it started.
type Subagent struct {
	ID, Name, Task, Model string
	// ParentStep is the call that started it, or nil when the history does not say.
	ParentStep *StepRef
	StartedAt  time.Time
	Length     time.Duration
	Tokens     agentlog.Tokens
	Steps      int64
	Facts      []Fact
}

// SessionDetail is a session with its parts.
type SessionDetail struct {
	Session   Session
	Requests  []Request
	Subagents []Subagent
	// Problems has the first ones in the order of time, and ProblemTotal counts all.
	Problems     []ProblemStep
	ProblemTotal int
}

// sum is what the steps of one request or of one subagent add up to.
type sum struct {
	steps, bySubagents int64
	tokens             agentlog.Tokens
	first, last        int64
	notable            []notableStep
}

func (p *sum) add(row *codingsqlite.SumStepsRow, bySubagent bool) {
	p.tokens.Input += row.InputTokens
	p.tokens.CacheWrite += row.CacheWriteTokens
	p.tokens.CacheRead += row.CacheReadTokens
	p.tokens.Output += row.OutputTokens
	if bySubagent {
		p.bySubagents += row.OutputTokens
		return
	}
	p.steps += row.Steps
	if p.first == 0 || row.FirstAt < p.first {
		p.first = row.FirstAt
	}
	p.last = max(p.last, row.LastAt)
}

func (p *sum) facts() []Fact {
	slices.SortStableFunc(p.notable, func(a, b notableStep) int { return a.start.Compare(b.start) })
	return factsOf(p.notable, p.tokens.Output, p.bySubagents)
}

// Session reads one session with its requests and subagents.
func (db *DB) Session(ctx context.Context, id string) (*SessionDetail, error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(all, func(s Session) bool { return s.ID == id })
	if i < 0 {
		return nil, ErrNotFound
	}
	detail := &SessionDetail{Session: all[i]}
	if err := db.addDetails(ctx, all[i:i+1]); err != nil {
		return nil, err
	}
	detail.Session = all[i]
	if err := db.addParts(ctx, detail); err != nil {
		return nil, fmt.Errorf("read the session %s: %w", id, err)
	}
	return detail, nil
}

// addParts reads the requests, the subagents and the problems.
func (db *DB) addParts(ctx context.Context, detail *SessionDetail) error {
	session := detail.Session.row.ID
	rows, err := db.q.ListSubagentRows(ctx, session)
	if err != nil {
		return err
	}
	starts, err := db.q.ListSubagentStarts(ctx, session)
	if err != nil {
		return err
	}
	sums, err := db.q.SumSteps(ctx, session)
	if err != nil {
		return err
	}
	notable, err := db.q.ListNotableSteps(ctx, []int64{session})
	if err != nil {
		return err
	}

	tree := newTree(rows, starts)
	requests, subagents := map[int64]*sum{}, map[int64]*sum{}
	partOf := func(parts map[int64]*sum, id int64) *sum {
		if parts[id] == nil {
			parts[id] = &sum{}
		}
		return parts[id]
	}
	for i := range sums {
		row := &sums[i]
		isSubagent := tree.names[row.Source] != ""
		if isSubagent {
			partOf(subagents, row.Source).add(row, false)
		}
		if request, ok := tree.requestOf(row.Source, row.Request); ok {
			partOf(requests, request).add(row, isSubagent)
		}
	}
	for i := range notable {
		step := notableOf(&notable[i], &detail.Session)
		if tree.names[step.source] != "" {
			own := partOf(subagents, step.source)
			own.notable = append(own.notable, step)
		}
		if request, ok := tree.requestOf(step.source, step.request); ok {
			whole := partOf(requests, request)
			whole.notable = append(whole.notable, step)
		}
		if step.problem == "" || step.inherited {
			continue
		}
		detail.ProblemTotal++
		if len(detail.Problems) < maxProblems {
			detail.Problems = append(detail.Problems, ProblemStep{Problem: step.problem, Step: step.ref, At: step.start, Title: step.title})
		}
	}
	for i := range rows {
		detail.Subagents = append(detail.Subagents, subagentOf(&rows[i], tree.starts[rows[i].ID], partOf(subagents, rows[i].ID), detail.Session.ID, tree))
	}
	slices.SortStableFunc(detail.Subagents, func(a, b Subagent) int { return a.StartedAt.Compare(b.StartedAt) })
	return db.addRequests(ctx, detail, func(number int64) *sum { return partOf(requests, number) })
}

func subagentOf(row *codingsqlite.ListSubagentRowsRow, start *codingsqlite.ListSubagentStartsRow, all *sum, session string, tree *subagentTree) Subagent {
	subagent := Subagent{
		ID: row.SubagentID, Name: deref(row.SubagentName), Task: deref(row.Task), Model: row.Model,
		StartedAt: timeOf(all.first), Length: microseconds(all.last - all.first), Tokens: all.tokens, Steps: all.steps,
		Facts: all.facts(),
	}
	if start != nil {
		subagent.ParentStep = &StepRef{
			ID: publicID(start.ParentSource, start.ParentSeq), SessionID: session,
			SubagentID: tree.names[start.ParentSource], Seq: start.ParentSeq,
		}
	}
	return subagent
}

func (db *DB) addRequests(ctx context.Context, detail *SessionDetail, partOf func(int64) *sum) error {
	source, err := db.q.GetSourceID(ctx, codingsqlite.GetSourceIDParams{Session: detail.Session.ID})
	if isNoRows(err) {
		return nil // Only the subagents are left.
	}
	if err != nil {
		return err
	}
	rows, err := db.q.ListRequests(ctx, source.ID)
	if err != nil {
		return err
	}
	times, err := readTimes(ctx, db.q, detail.Session.row.ID)
	if err != nil {
		return err
	}
	for i := range rows {
		row, sum := &rows[i], partOf(rows[i].Number)
		prompt := deref(row.Prompt)
		shown := prompt
		if strings.HasPrefix(strings.TrimSpace(prompt), "<") {
			shown = insideTags(prompt)
		}
		shown = shorten(shown, maxPrompt)
		detail.Requests = append(detail.Requests, Request{
			ID: publicID(source.ID, row.Number), Number: row.Number, Prompt: shown, PromptCut: shown != prompt,
			StartedAt: timeOf(row.StartedAt), EndedAt: timeOf(row.EndedAt), Length: microseconds(times.ofRequest(row.Number)),
			Tokens: sum.tokens, Steps: sum.steps, FirstSeq: row.FirstSeq, Inherited: row.CountedIn != nil, Automatic: row.Typed == 0, Facts: sum.facts(),
		})
	}
	return nil
}

// subagentTree says which request the work of a subagent belongs to.
type subagentTree struct {
	// names has the id of each subagent by its source. The main agent has none.
	names  map[int64]string
	starts map[int64]*codingsqlite.ListSubagentStartsRow
}

func newTree(rows []codingsqlite.ListSubagentRowsRow, starts []codingsqlite.ListSubagentStartsRow) *subagentTree {
	tree := &subagentTree{names: map[int64]string{}, starts: map[int64]*codingsqlite.ListSubagentStartsRow{}}
	for i := range rows {
		tree.names[rows[i].ID] = rows[i].SubagentID
	}
	for i := range starts {
		tree.starts[starts[i].ID] = &starts[i]
	}
	return tree
}

// requestOf follows the calls that started a subagent up to a request of the main agent.
func (t *subagentTree) requestOf(source, request int64) (number int64, ok bool) {
	for range len(t.names) + 1 {
		if t.names[source] == "" {
			return request, true
		}
		start := t.starts[source]
		if start == nil {
			return 0, false
		}
		source, request = start.ParentSource, start.ParentRequest
	}
	return 0, false // The history has a circle.
}
