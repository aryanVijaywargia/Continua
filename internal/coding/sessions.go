package coding

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// ErrNotFound reports that the file has no such session, step or request.
var ErrNotFound = errors.New("coding: not found")

const (
	// liveFor is how long a session counts as live after its last record.
	liveFor = 2 * time.Minute
	// longWait is when a command is a problem because it took so long. The view
	// step_details has the same number.
	longWait = 5 * time.Minute
	// blockedCalls is how many calls that did not run make a fact.
	blockedCalls = 3
	// maxTitle is how many characters of a prompt can stand for a title.
	maxTitle = 200
)

// FactKind is a kind of Fact, as in the contract.
type FactKind string

// The facts in the order of their weight.
const (
	EndedFailing     FactKind = "ended_failing"
	FailedAgain      FactKind = "failed_again"
	UnmarkedFailures FactKind = "unmarked_failures"
	SaidPassed       FactKind = "said_passed"
	BlockedCalls     FactKind = "blocked_calls"
	LongWait         FactKind = "long_wait"
	SubagentOutput   FactKind = "subagent_output"
	Compacted        FactKind = "compacted"
)

var factKinds = []FactKind{EndedFailing, FailedAgain, SaidPassed, UnmarkedFailures, BlockedCalls, LongWait, SubagentOutput, Compacted}

// problemFacts are the facts that make a session one with a problem. The others are worth a
// look, but nothing went wrong.
var problemFacts = []FactKind{EndedFailing, FailedAgain, SaidPassed, UnmarkedFailures, BlockedCalls}

// Fact is something about a session, a request or a subagent that is worth a look.
type Fact struct {
	Kind FactKind
	// Count is 0 for EndedFailing, LongWait and SubagentOutput.
	Count int
	// Shown is what the last test run before the step showed, for SaidPassed.
	Shown Shown
	// Duration is that of the longest command, for LongWait.
	Duration time.Duration
	// Label is the command, for LongWait and FailedAgain, and the name of the check, for
	// EndedFailing.
	Label string
	// Share is the part of the output tokens that subagents wrote, for SubagentOutput.
	Share float64
	Step  *StepRef
}

// StepRef says where a step is.
type StepRef struct {
	ID, SessionID string
	// SubagentID is "" for a step of the main agent.
	SubagentID string
	Seq        int64
}

// Repository is the project of a session: a repository with its worktrees and subfolders, or a
// folder without Git. It is zero for a session in the home folder. When the text is hidden, Path
// is "" and Name has a part of the ID, so a filter still works.
type Repository struct {
	ID, Name, Path string
	// Parent is set when another project has the same name: the end of the path above the folder, as
	// long as it takes to tell them apart. LastUsed is there instead when the path is not known.
	Parent   string
	LastUsed time.Time
	// Temporary is set for a folder that is made for a short time, such as that of a test run.
	Temporary bool
}

// Machine is one that sessions ran on.
type Machine struct {
	ID, Name string
}

// Link says which session another one continues.
type Link struct {
	SessionID, Title string
	InheritedSteps   int64
}

// Session is one session with the work of its subagents.
type Session struct {
	ID    string
	Agent agentlog.Agent
	// AgentVersion is the newest one, and Versions has all of the session.
	AgentVersion  string
	Versions      []string
	Title, Branch string
	Repository    Repository
	// Copy is the folder of the project that it was in, when there are several, such as two copies of a
	// repository.
	Copy         *Repository
	Machine      Machine
	StartedAt    time.Time
	LastActivity time.Time
	Live         bool
	// Length is how long the main agent worked. Of a long wait only the first minutes count, as
	// maxPause and maxCall say.
	Length time.Duration
	// LongestCommand is nil for a session without a command that returned.
	LongestCommand *time.Duration
	Tokens         agentlog.Tokens
	Cost           *Cost
	Requests       int64
	Steps          int64
	Subagents      int64
	Models         []string
	Facts          []Fact
	ContinuedFrom  *Link
	// SourceMissing is true when the agent's own main history file is gone.
	SourceMissing bool
	// Found is nil when the list was asked for without a text, or only the title, the
	// repository, the branch or the ID has it.
	Found *Found

	// folder is where it began, which can be a worktree of its Repository.
	folder string
	// inTemporary is true when that folder is a temporary one. Its Repository can be another one.
	inTemporary bool
	row         *codingsqlite.Session
	// own is the project that its folder is in. Repository is another one when the two are joined.
	own Repository
}

// HasProblem reports whether something went wrong in the session. Every count of sessions with
// problems goes by it.
func (s *Session) HasProblem() bool { return slices.ContainsFunc(problemFacts, s.has) }

// Cost is an estimate at the list prices of the APIs.
type Cost struct {
	Dollars float64
	// Partial is true when the model of some answers has no known price.
	Partial bool
}

// Spent is a sum of costs, in billionths of a dollar, and how many answers have no price.
type Spent struct {
	Nanos, Unpriced int64
}

// Add returns the sum of both.
func (s Spent) Add(other Spent) Spent {
	return Spent{Nanos: s.Nanos + other.Nanos, Unpriced: s.Unpriced + other.Unpriced}
}

// Dollars returns the sum of the known costs.
func (s Spent) Dollars() float64 { return float64(s.Nanos) / 1e9 }

// Cost returns nil without an answer that has a known price.
func (s Spent) Cost() *Cost { return costOf(s.Nanos, s.Unpriced) }

// costOf returns nil without an answer that has a known price.
func costOf(nanos, unpriced int64) *Cost {
	if nanos == 0 {
		return nil
	}
	return &Cost{Dollars: Spent{Nanos: nanos}.Dollars(), Partial: unpriced > 0}
}

// Sort is an order of the session list, as in the contract.
type Sort string

// The orders. The largest value is first, and equal ones are in the order of ByLastActivity.
const (
	ByLastActivity Sort = "last_activity"
	ByLength       Sort = "length"
	ByOutputTokens Sort = "output_tokens"
	ByLongestWait  Sort = "longest_wait"
	ByCost         Sort = "estimated_cost"
)

// SessionQuery picks sessions. An empty field picks all.
type SessionQuery struct {
	Filter
	Fact FactKind
	// Problem picks the sessions with a problem, as HasProblem says.
	Problem bool
	// Model picks the sessions with an answer of it in the period.
	Model string
	// Extension picks the sessions that used this skill or MCP server in the period, as Extensions counts
	// them. ExtensionKind says which of the two it is.
	ExtensionKind agentlog.ExtensionKind
	Extension     string
	// Text is in the title, the project, the branch or the ID, or in a stored text.
	Text string
	Sort Sort
	// Limit 0 returns no session, only the counts.
	Limit, Offset int
}

// FacetValue is a value of a filter with its number of sessions.
type FacetValue struct {
	Value, Label string
	Count        int
}

// SessionPage is one page of the list. A filter's own values are counted without it. Fact and Problem are
// one filter here.
type SessionPage struct {
	Sessions                              []Session
	Total                                 int
	Agents, Repositories, Machines, Facts []FacetValue
	// Problems is how many sessions have a problem.
	Problems int
}

// Sessions lists the sessions.
func (db *DB) Sessions(ctx context.Context, query *SessionQuery) (*SessionPage, error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	inPeriod, err := db.inPeriod(ctx, all, &query.Filter)
	if err != nil {
		return nil, err
	}
	if query.Model != "" {
		since, before := query.quarters()
		ofModel, err := db.q.ListSessionsOfModel(ctx, codingsqlite.ListSessionsOfModelParams{Model: query.Model, Since: since, Before: before})
		if err != nil {
			return nil, fmt.Errorf("look for the sessions of a model: %w", err)
		}
		maps.DeleteFunc(inPeriod, func(id int64, _ bool) bool { return !slices.Contains(ofModel, id) })
	}
	if query.Extension != "" {
		users, err := db.usersOf(ctx, all, query.ExtensionKind, query.Extension, &query.Filter)
		if err != nil {
			return nil, err
		}
		maps.DeleteFunc(inPeriod, func(id int64, _ bool) bool { return !users[id] })
	}
	var inTexts map[int64]*codingsqlite.SearchSessionsRow
	if query.Text != "" {
		if inTexts, err = db.searchSessions(ctx, query.Text); err != nil {
			return nil, err
		}
	}
	page := &SessionPage{}
	var found []Session
	for i := range all {
		session := &all[i]
		if !inPeriod[session.row.ID] || inTexts[session.row.ID] == nil && !session.contains(query.Text) {
			continue
		}
		agent, repository, machine, fact := query.hasAgent(session), query.hasProject(session), query.hasMachine(session),
			(query.Fact == "" || session.has(query.Fact)) && (!query.Problem || session.HasProblem())
		if repository && machine && fact {
			page.Agents = count(page.Agents, string(session.Agent), "")
		}
		if agent && machine && fact {
			page.Repositories = count(page.Repositories, cmp.Or(session.Repository.ID, NoProject), session.Repository.Name)
		}
		if agent && repository && fact {
			page.Machines = count(page.Machines, session.Machine.ID, session.Machine.Name)
		}
		if agent && repository && machine {
			for _, kind := range factKinds {
				if session.has(kind) {
					page.Facts = count(page.Facts, string(kind), "")
				}
			}
			if session.HasProblem() {
				page.Problems++
			}
			if fact {
				found = append(found, *session)
			}
		}
	}
	for _, facet := range [][]FacetValue{page.Agents, page.Repositories, page.Machines} {
		slices.SortStableFunc(facet, func(a, b FacetValue) int { return cmp.Compare(b.Count, a.Count) })
	}
	slices.SortFunc(page.Facts, func(a, b FacetValue) int {
		return cmp.Compare(slices.Index(factKinds, FactKind(a.Value)), slices.Index(factKinds, FactKind(b.Value)))
	})
	slices.SortStableFunc(found, func(a, b Session) int { return cmp.Compare(b.sortValue(query.Sort), a.sortValue(query.Sort)) })
	page.Total = len(found)
	start := min(query.Offset, len(found))
	page.Sessions = found[start:min(start+query.Limit, len(found))]
	if err := db.addFound(ctx, page.Sessions, query.Text, inTexts); err != nil {
		return nil, err
	}
	return page, db.addDetails(ctx, page.Sessions)
}

// repositoryOf returns the project, and with its name gone the folder of the session.
func repositoryOf(projectID, projectName, projectPath *string, temporary *int64, folderName, folderPath *string) Repository {
	id, name, path := deref(projectID), deref(projectName), deref(projectPath)
	if id != "" && name == "" { // The name of the folder came back, and the project is gone.
		name, path = deref(folderName), deref(folderPath)
	}
	return repositoryNamed(id, name, path, temporary)
}

func repositoryNamed(id, name, path string, temporary *int64) Repository {
	if name == "" && id != "" {
		name = "repository-" + id[:min(6, len(id))]
	}
	return Repository{ID: id, Name: name, Path: path, Temporary: deref(temporary) == 1}
}

func count(values []FacetValue, value, label string) []FacetValue {
	i := slices.IndexFunc(values, func(v FacetValue) bool { return v.Value == value })
	if i < 0 {
		return append(values, FacetValue{Value: value, Label: label, Count: 1})
	}
	values[i].Count++
	return values
}

// isLive reports whether an agent still works in a session with this last activity.
func isLive(lastActivity *int64, now time.Time) bool {
	return now.Sub(timeOf(deref(lastActivity))) < liveFor
}

// allSessions returns every session without its models and facts, the last activity first. The
// caller can change the list, but not what a row or a link points to.
func (db *DB) allSessions(ctx context.Context) ([]Session, error) {
	if db.background == nil {
		return db.readSessions(ctx)
	}
	return db.sessions.get(db.found.written(), func() ([]Session, error) { return db.readSessions(ctx) })
}

// maxSessionsAge is how long the list of all sessions is good without a write of this process.
// Another one can write too.
const maxSessionsAge = time.Second

// sessionsCache keeps the list for the reads of one page: each of them starts with it.
type sessionsCache struct {
	mu     sync.Mutex
	at     time.Time
	writes int
	all    []Session
}

func (c *sessionsCache) get(writes int, read func() ([]Session, error)) ([]Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || c.writes != writes || time.Since(c.at) >= maxSessionsAge {
		at := time.Now()
		all, err := read()
		if err != nil {
			return nil, err
		}
		c.at, c.writes, c.all = at, writes, all
	}
	return slices.Clone(c.all), nil
}

func (db *DB) readSessions(ctx context.Context) ([]Session, error) {
	rows, err := db.q.ListSessionRows(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the sessions: %w", err)
	}
	sessions := make([]Session, len(rows))
	pointers, byID := make([]*Session, len(rows)), make(map[int64]*Session, len(rows))
	now := time.Now()
	for i := range rows {
		row := &rows[i].Session
		session := &sessions[i]
		*session = Session{
			ID: row.PublicID, Agent: agentlog.Agent(row.Agent), AgentVersion: deref(row.AgentVersion),
			Title: sessionTitle(rows[i].Title), Branch: deref(rows[i].Branch),
			Repository: repositoryOf(rows[i].ProjectID, rows[i].ProjectName, rows[i].ProjectPath, rows[i].ProjectTemporary, rows[i].FolderName, rows[i].FolderPath),
			Machine:    Machine{ID: deref(row.Machine), Name: deref(rows[i].MachineName)},
			StartedAt:  timeOf(deref(row.StartedAt)), LastActivity: timeOf(deref(row.LastActivityAt)),
			Live:   isLive(row.LastActivityAt, now),
			Length: microseconds(row.LengthUs),
			Tokens: agentlog.Tokens{
				Input: row.InputTokens, CacheWrite: row.CacheWriteTokens, CacheRead: row.CacheReadTokens, Output: row.OutputTokens,
			},
			Cost:     costOf(row.CostNanos, row.UnpricedAnswers),
			Requests: row.RequestCount, Steps: row.StepCount, Subagents: rows[i].Subagents,
			SourceMissing: rows[i].MainMissing == nil || *rows[i].MainMissing == 1,
			folder:        deref(rows[i].FolderPath),
			inTemporary:   deref(rows[i].FolderTemporary) == 1,
			row:           row,
		}
		if row.LongestCommandUs != nil {
			longest := microseconds(*row.LongestCommandUs)
			session.LongestCommand = &longest
		}
		pointers[i], byID[row.ID] = session, session
	}
	for i := range sessions {
		row := sessions[i].row
		if row.ContinuedFrom == nil {
			continue
		}
		if from := byID[*row.ContinuedFrom]; from != nil {
			sessions[i].ContinuedFrom = &Link{SessionID: from.ID, Title: from.Title, InheritedSteps: row.InheritedSteps}
		}
	}
	return sessions, db.nameProjects(ctx, pointers)
}

// addDetails reads the models, the versions and the facts of these sessions.
func (db *DB) addDetails(ctx context.Context, sessions []Session) error {
	if len(sessions) == 0 {
		return nil
	}
	ids := make([]int64, len(sessions))
	byID := make(map[int64]*Session, len(sessions))
	for i := range sessions {
		ids[i] = sessions[i].row.ID
		byID[ids[i]] = &sessions[i]
	}
	models, err := db.q.ListModels(ctx, ids)
	if err != nil {
		return fmt.Errorf("read the models: %w", err)
	}
	for _, row := range models {
		session := byID[row.Session]
		if modelOf(row.Name) != "" && !slices.Contains(session.Models, row.Name) {
			session.Models = append(session.Models, row.Name)
		}
	}
	versions, err := db.q.ListVersions(ctx, ids)
	if err != nil {
		return fmt.Errorf("read the versions: %w", err)
	}
	for _, row := range versions {
		byID[row.Session].Versions = append(byID[row.Session].Versions, row.Version)
	}
	notable, err := db.q.ListNotableSteps(ctx, ids)
	if err != nil {
		return fmt.Errorf("read the facts: %w", err)
	}
	steps := make(map[int64][]notableStep, len(sessions))
	for i := range notable {
		if row := &notable[i]; row.CountedIn == nil {
			steps[row.Session] = append(steps[row.Session], notableOf(row, byID[row.Session]))
		}
	}
	for i := range sessions {
		row := sessions[i].row
		sessions[i].Facts = factsOf(steps[row.ID], row.OutputTokens, row.SubagentOutputTokens)
	}
	return nil
}

func (s *Session) has(kind FactKind) bool {
	switch kind {
	case EndedFailing:
		return s.row.FailedCheckSource != nil && !s.Live
	case FailedAgain:
		return s.row.FailedAgain > 0
	case SaidPassed:
		return s.row.SaidWrongly > 0
	case UnmarkedFailures:
		return s.row.UnmarkedFailures > 0
	case LongWait:
		return s.LongestCommand != nil && *s.LongestCommand >= longWait
	case BlockedCalls:
		return s.row.BlockedCalls >= blockedCalls
	case SubagentOutput:
		return s.row.SubagentOutputTokens*2 > s.row.OutputTokens
	case Compacted:
		return s.row.Compactions > 0
	}
	return false
}

func (s *Session) contains(text string) bool {
	text = strings.ToLower(text)
	return slices.ContainsFunc([]string{s.Title, s.Repository.Name, s.Branch, s.ID}, func(field string) bool {
		return strings.Contains(strings.ToLower(field), text)
	})
}

func (s *Session) sortValue(by Sort) int64 {
	switch by {
	case ByLength:
		return int64(s.Length)
	case ByOutputTokens:
		return s.Tokens.Output
	case ByCost:
		return s.row.CostNanos
	case ByLongestWait:
		if s.LongestCommand != nil {
			return int64(*s.LongestCommand)
		}
	}
	return 0
}

// notableStep is a step that a fact or a problem can be made of.
type notableStep struct {
	ref       StepRef
	kind      agentlog.Kind
	problem   Problem
	title     string
	start     time.Time
	took      time.Duration
	isCommand bool
	// inherited is true for a copy that counts in another session.
	inherited bool
	// endedFailing is the name of the check, for the failed one that a session ended with.
	endedFailing string
	// failedAgain is how often the command failed, for the first of the failures.
	failedAgain int
	// saidWrongly is how often the agent said without ground that the tests pass, for the first
	// such answer.
	saidWrongly int
	shown       Shown
	source      int64
	request     int64
}

func notableOf(row *codingsqlite.ListNotableStepsRow, session *Session) notableStep {
	step := notableStep{
		ref:  StepRef{ID: publicID(row.Source, row.Seq), SessionID: session.ID, SubagentID: row.SubagentID, Seq: row.Seq},
		kind: agentlog.Kind(row.Kind), problem: Problem(row.Problem), title: deref(row.Title), start: timeOf(row.StartedAt),
		isCommand: row.IsCommand == 1, inherited: row.CountedIn != nil, source: row.Source, request: row.Request,
	}
	if row.EndedAt != nil {
		step.took = microseconds(*row.EndedAt - row.StartedAt)
	}
	isStep := func(source, seq *int64) bool { return source != nil && *source == row.Source && *seq == row.Seq }
	if session.has(EndedFailing) && isStep(session.row.FailedCheckSource, session.row.FailedCheckSeq) {
		step.endedFailing = deref(row.CheckTool)
	}
	if isStep(session.row.FailedAgainSource, session.row.FailedAgainSeq) {
		step.failedAgain = int(session.row.FailedAgain)
	}
	if isStep(session.row.SaidWronglySource, session.row.SaidWronglySeq) {
		step.saidWrongly, step.shown = int(session.row.SaidWrongly), Shown(deref(row.Shown))
	}
	return step
}

// factsOf returns the facts of steps that are in the order of time.
func factsOf(steps []notableStep, output, bySubagents int64) []Fact {
	counts := map[FactKind]*Fact{}
	add := func(kind FactKind, step *notableStep) *Fact {
		if counts[kind] == nil {
			counts[kind] = &Fact{Kind: kind, Step: &step.ref}
		}
		return counts[kind]
	}
	for i := range steps {
		step := &steps[i]
		switch {
		case step.problem == UnmarkedFailure:
			add(UnmarkedFailures, step).Count++
		case step.problem == Blocked:
			add(BlockedCalls, step).Count++
		case step.kind == agentlog.Compaction:
			add(Compacted, step).Count++
		}
		if step.endedFailing != "" {
			add(EndedFailing, step).Label = step.endedFailing
		}
		if step.failedAgain > 0 {
			fact := add(FailedAgain, step)
			fact.Count, fact.Label = step.failedAgain, step.title
		}
		if step.saidWrongly > 0 {
			fact := add(SaidPassed, step)
			fact.Count, fact.Shown = step.saidWrongly, step.shown
		}
		if step.isCommand && step.took >= longWait {
			if fact := add(LongWait, step); step.took > fact.Duration {
				fact.Duration, fact.Label, fact.Step = step.took, step.title, &step.ref
			}
		}
	}
	if blocked := counts[BlockedCalls]; blocked != nil && blocked.Count < blockedCalls {
		delete(counts, BlockedCalls)
	}
	if bySubagents*2 > output {
		counts[SubagentOutput] = &Fact{Kind: SubagentOutput, Share: float64(bySubagents) / float64(output)}
	}
	var facts []Fact
	for _, kind := range factKinds {
		if counts[kind] != nil {
			facts = append(facts, *counts[kind])
		}
	}
	return facts
}

var (
	// escape is one of the five characters that a program escapes in a prompt with tags, or in a title.
	escape = regexp.MustCompile(`&(#0*(34|38|39|60|62)|#[xX]0*(22|26|27|3[cCeE])|amp|lt|gt|quot|apos);`)
	// cutEscape is what the limit of a stored title can leave of one.
	cutEscape = regexp.MustCompile(`&(#\w*|am?p?|apos?|lt?|gt?|qu?o?t?)?…$`)
)

// sessionTitle is a stored title, or a first prompt in its place, as a person reads it.
func sessionTitle(text string) string {
	line := firstLine(text)
	if strings.Contains(line, "&") {
		plain := escape.ReplaceAllStringFunc(cutEscape.ReplaceAllString(line, "…"), html.UnescapeString)
		if plain != line { // An escape can hide a secret from the redactor.
			line = maskName(plain)
		}
	}
	return shorten(line, maxTitle)
}

// oneLine returns the first line of a text that has words, cut to the length of a title.
func oneLine(text string) string { return shorten(firstLine(text), maxTitle) }

func firstLine(text string) string {
	line, _, _ := strings.Cut(insideTags(text), "\n")
	return strings.Join(strings.Fields(line), " ")
}

func timeOf(us int64) time.Time { return time.UnixMicro(us).UTC() }

func microseconds(us int64) time.Duration { return time.Duration(us) * time.Microsecond }

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
