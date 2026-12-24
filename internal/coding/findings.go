package coding

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

const (
	// A failed check is a finding when it came back this often, in this many sessions.
	unmarkedCases    = 3
	unmarkedSessions = 2
	// The other kinds need this many sessions, on this many days.
	findingSessions = 3
	findingDays     = 2
	// RepeatedSessions is in how many sessions work has to come back to be a finding.
	RepeatedSessions = findingSessions
	// RepeatedDays is on how many days.
	RepeatedDays = findingDays
	// RepeatedCommands is how many commands in a row are work, when none of them is long.
	RepeatedCommands = chainLength
	// soon is how many shell calls after a failure can have worked instead.
	soon = 3
	// moreCommon is how much more common a command has to be soon after the failure than soon
	// after anything else. A command that is common everywhere follows every failure.
	moreCommon = 2
	// comparedChecks is how many failed checks after the change a comparison needs, and
	// comparedShare how far the understood parts of both sides can differ.
	comparedChecks = 20
	comparedShare  = 0.05
	// A failure was not seen again after quietFor, with quietSessions that used its command.
	quietFor      = 14 * 24 * time.Hour
	quietSessions = 8
	// maxQuietSessions is how many sessions such a finding shows.
	maxQuietSessions = 40
	// A kind of finding is proven when this part of at least so many reviews says "right".
	provenReviews = 10
	provenShare   = 0.7
)

// FindingKind is a kind of Finding, as in the contract.
type FindingKind string

// The kinds.
const (
	FindingUnmarked      FindingKind = "unmarked_failures"
	FindingWorkedInstead FindingKind = "worked_instead"
	FindingRepeated      FindingKind = "repeated"
	FindingNotSeenAgain  FindingKind = "not_seen_again"
)

// DecisionState is what the user did with a finding, as in the contract.
type DecisionState string

// The states.
const (
	DecisionOpen     DecisionState = "open"
	DecisionApplied  DecisionState = "applied"
	DecisionRejected DecisionState = "rejected"
)

// Decision is what the user did with a finding.
type Decision struct {
	State  DecisionState
	Reason string
	// Skill is the skill that the user made, or "".
	Skill string
	// At is zero while the state is DecisionOpen.
	At time.Time
}

// Review says whether a finding is right. Verdict is "" without a review.
type Review struct {
	Verdict, Reason string
}

// Finding is something that came back in one repository with one agent. The field of its
// kind is set and the other three are nil.
type Finding struct {
	ID         string
	Kind       FindingKind
	Trial      bool
	Agent      agentlog.Agent
	Repository Repository
	Sessions   int
	// OfSessions is how many sessions could have had it: those that ran the command, or all of
	// the agent in the project.
	OfSessions int
	FirstSeen  time.Time
	LastSeen   time.Time
	StillTrue  Truth

	Unmarked      *Unmarked
	WorkedInstead *WorkedInstead
	Repeated      *Repeated
	NotSeenAgain  *NotSeenAgain

	Decision Decision
	Review   Review
	// Change is the text for the user to copy, or "".
	Change string
	// Comparison is only there for an applied Unmarked, and Since for an applied
	// WorkedInstead or Repeated.
	Comparison *Comparison
	Since      *SinceChange
	// DraftsOff says why no draft can be written, as in the contract, or is "".
	DraftsOff string

	// cases has the newest first, and uses are all runs of the command, in which it could have come up.
	cases      []*run
	uses       []*run
	hint       string
	answeredAs storedAs
	// times are the newest ones of repeated work.
	times []oneTime
	// checks counts the runs of the check of an Unmarked until the change.
	checks   CheckCount
	measured *measured
}

// Unmarked counts the failed runs of a check.
type Unmarked struct {
	Check                       string
	Failed, Unmarked, FeedsPipe int
}

// WorkedInstead is a command that failed, and the one that worked soon after it.
type WorkedInstead struct {
	Failed, Worked                 string
	Class                          shell.ErrorClass
	FailedSessions, WorkedSessions int
	Within                         int
}

// Repeated has either Commands or Request.
type Repeated struct {
	// Row is the part of Commands that came back in the most sessions, when the user changed something:
	// the change is judged by it.
	Row      []string
	Commands []string
	Request  string
	Times    int
}

// NotSeenAgain is a command that stopped failing.
type NotSeenAgain struct {
	Command       string
	Failed        int
	Sessions      []SessionUse
	SessionsSince int
}

// SessionUse is a session that used a command.
type SessionUse struct {
	SessionID string
	At        time.Time
	Failed    int
}

// SinceChange is what came after the user applied a change.
type SinceChange struct {
	Sessions, Again int
	// WithSkill is nil when the decision names no skill.
	WithSkill *int
}

// CheckCount counts the runs of a check.
type CheckCount struct {
	Failed, Unmarked, Understood, Unknown int
}

// Comparison has a check before and after a change. Result is as in the contract.
type Comparison struct {
	Result        string
	Before, After CheckCount
}

// run is a shell command that an agent ran, or a prompt that a person typed.
type run struct {
	session *Session
	ref     StepRef
	source  int64
	request int64
	at      time.Time
	mark    agentlog.Mark
	// text is "" when it is hidden or deleted, and so are program and what comes from it.
	text, program, subcommand, normalized, evidence string
	class                                           shell.ErrorClass
	tool, verdict                                   string
	feedsPipe, readsOnly                            bool
	checkByMain                                     bool
	// extension is the skill or the MCP server of a call that failed, and "" for a command.
	extension string
	// said is what the last test run showed, for an answer that says that the tests pass.
	said Shown
	// bytes is the size of a large result.
	bytes        int64
	checkVersion int64
	// afterBlock is true for a call that was refused and for what the same agent did after it
	// in the same request, which can be a way around the refusal. It teaches nothing.
	afterBlock bool
	// nearBlock is true for all of that, and for what any agent of the session did until a
	// person typed the next prompt. No advice comes from it.
	nearBlock bool
	// next has the shell commands that the same agent ran after it.
	next []*run
}

func (r *run) worked() bool { return r.mark == agentlog.OK && r.verdict != string(shell.Failed) }

func (r *run) unmarked() bool { return r.mark == agentlog.OK && r.verdict == string(shell.Failed) }

func (r *run) blocked() bool {
	return r.mark == agentlog.Denied || r.mark == agentlog.HookBlocked || r.class == shell.Permission
}

// failure names what went wrong, or is "" for a run that no finding may use: one that
// worked, a check, an error of no known class, and above all a call that was blocked or not
// permitted. A finding about such a call would teach an agent a way around a safety rule.
func (r *run) failure() string {
	if r.mark != agentlog.Failed || r.blocked() || r.class == "" || r.program == "" || r.tool != "" {
		return ""
	}
	return r.what() + " " + string(r.class)
}

// what names the command without its arguments.
func (r *run) what() string { return strings.TrimSpace(r.program + " " + r.subcommand) }

// skillUse is one call of a skill.
type skillUse struct {
	session *Session
	skill   string
	at      time.Time
	// failed is true when the skill did not load.
	failed bool
}

// group is what one agent did in one repository.
type group struct {
	agent      agentlog.Agent
	repository Repository
	project    *project
	sessions   []*Session
	// lanes has the commands of each history file in their order.
	lanes    [][]*run
	requests []*run
	skills   []skillUse
	// outputs has the calls with a large result, by what they called.
	outputs map[string][]*run
	// arguments has those of the MCP tools among them.
	arguments map[string][]string
	// said has the answers that say that the tests pass.
	said []*run
	// compacted has when a session that filled its context again and again did it last.
	compacted map[*Session]time.Time
	answers   *answers
	now       time.Time
	// Older sessions than textSince have no text.
	textSince time.Time
	// leftOut has the failures for which something worked instead, but it was refused elsewhere.
	leftOut map[string]bool
	// hooks has what a hook said that blocked a command.
	hooks map[*run]hookBlock
}

type answer struct {
	decision Decision
	review   Review
}

// answers has what the user said about the findings and the habits.
type answers struct {
	byID map[string]answer
	// folders has the ids of the other folders that are or were a part of each project.
	folders map[string][]string
	// joined has those of them that the user can make a project of their own again.
	joined map[string]bool
	// isWorkedOn has the ids of the findings for which an agent works, or did something that is still there.
	isWorkedOn map[string]bool
}

// storedAs is the id that finding_answers has for what the user said about a finding. The row stays
// when it is about a project that the user joined with another one, for the time after they undo it.
type storedAs struct {
	id    string
	stays bool
}

// find returns what the user said about something in a project, its id, and the id that
// finding_answers has for it: the user can have answered before the folder became a part of
// this project.
func (a *answers) find(repository string, key ...string) (id string, answeredAs storedAs, said answer) {
	id = idOf(append([]string{repository}, key...)...)
	if said, ok := a.byID[id]; ok {
		return id, storedAs{id: id}, said
	}
	for _, folder := range a.folders[repository] {
		before := idOf(append([]string{folder}, key...)...)
		if said := a.byID[before]; said.decision.State != "" {
			return id, storedAs{before, a.joined[folder]}, said
		}
	}
	return id, storedAs{id: id}, answer{}
}

// foundAll is what one reading of all commands finds.
type foundAll struct {
	findings []Finding
	habits   []Habit
	// rare has what was a habit until the user changed something. Only Changes needs it.
	rare []Habit
}

func (all foundAll) known() map[string]known {
	ids := make(map[string]known, len(all.findings)+len(all.habits))
	for i := range all.findings {
		ids[all.findings[i].ID] = known{all.findings[i].answeredAs, string(all.findings[i].Kind)}
	}
	for i := range all.habits {
		ids[all.habits[i].ID] = known{all.habits[i].answeredAs, string(all.habits[i].Kind)}
	}
	return ids
}

// decided returns a copy in which these findings and habits have the decision, which was made
// just now. It is not ok when an older change of the user ends: then its cases count again.
func (all foundAll) decided(ids []string, decision Decision) (found foundAll, ok bool) {
	found = foundAll{slices.Clone(all.findings), slices.Clone(all.habits), slices.Clone(all.rare)}
	for i := range found.habits {
		if slices.Contains(ids, found.habits[i].ID) {
			found.habits[i].Decision, found.habits[i].answeredAs = decision, storedAs{id: found.habits[i].ID}
		}
	}
	for i := range found.findings {
		f := &found.findings[i]
		if !slices.Contains(ids, f.ID) {
			continue
		}
		if f.Decision.State == DecisionApplied {
			return foundAll{}, false
		}
		f.Decision, f.answeredAs = decision, storedAs{id: f.ID}
		if decision.State != DecisionApplied {
			continue
		}
		switch f.Kind {
		case FindingUnmarked:
			f.Comparison = &Comparison{Result: "still_measuring", Before: f.checks}
		case FindingWorkedInstead, FindingRepeated:
			f.Since = &SinceChange{}
			if decision.Skill != "" {
				f.Since.WithSkill = new(int)
			}
		}
	}
	sortFindings(found.findings)
	return found, true
}

// reviewed returns a copy in which this finding has the review. The kinds in trial are not proven.
func (all foundAll) reviewed(id string, review Review, trial map[FindingKind]bool) foundAll {
	found := foundAll{slices.Clone(all.findings), all.habits, all.rare}
	for i := range found.findings {
		f := &found.findings[i]
		f.Trial = trial[f.Kind]
		if f.ID == id {
			f.Review, f.answeredAs = review, storedAs{id: id}
		}
	}
	return found
}

// Findings finds what came back, the open findings first and then by the last case.
func (db *DB) Findings(ctx context.Context) ([]Finding, error) {
	found, err := db.findAll(ctx)
	return slices.Clone(found.findings), err
}

// FindingsOf returns the findings with a case that the filter picks, in the order of Findings.
// The numbers of such a finding are still those of all its cases.
func (db *DB) FindingsOf(ctx context.Context, filter *Filter) ([]Finding, error) {
	findings, err := db.Findings(ctx)
	return slices.DeleteFunc(findings, func(f Finding) bool { return !filter.picksOne(f.cases) }), err
}

// picksOne reports whether the filter picks one of these cases.
func (f *Filter) picksOne(cases []*run) bool {
	return slices.ContainsFunc(cases, func(r *run) bool {
		return f.covers(r.at) && f.hasProject(r.session) && f.hasAgent(r.session) && f.hasMachine(r.session)
	})
}

func (db *DB) find(ctx context.Context, settings Settings) (foundAll, error) {
	said, trial, err := db.answers(ctx)
	if err != nil {
		return foundAll{}, err
	}
	all, err := db.allSessions(ctx)
	if err != nil {
		return foundAll{}, err
	}
	picked := all
	if db.only != "" {
		picked = slices.DeleteFunc(slices.Clone(all), func(s Session) bool { return s.Repository.ID != db.only })
	}
	var groups []*group
	var habits []Habit
	var reads errgroup.Group
	reads.Go(func() (err error) {
		groups, err = db.groups(ctx, picked, said)
		return err
	})
	reads.Go(func() (err error) {
		habits, err = db.extensionHabits(ctx, all, said)
		return err
	})
	if err := reads.Wait(); err != nil {
		return foundAll{}, err
	}
	var findings []Finding
	textSince := expiry(int64(settings.KeepTextDays), time.Now())
	if settings.HideText {
		textSince = time.Now()
	}
	for _, g := range groups {
		g.textSince = textSince
		findings = append(findings, g.unmarkedFailures()...)
		failures := g.failures()
		findings = append(findings, failures...)
		findings = append(findings, g.repeated()...)
		if err := db.readHooks(ctx, g); err != nil {
			return foundAll{}, err
		}
		habits = append(habits, g.habits(failures)...)
		// The findings keep their cases, and without this each case keeps all commands after it.
		for _, lane := range g.lanes {
			for _, r := range lane {
				r.next = nil
			}
		}
	}
	for i := range findings {
		findings[i].Trial = trial[findings[i].Kind]
		if settings.HideText {
			findings[i].DraftsOff = "text_hidden"
		}
	}
	sortFindings(findings)
	slices.SortStableFunc(habits, func(a, b Habit) int {
		return cmp.Or(b.LastSeen.Compare(a.LastSeen), cmp.Compare(a.ID, b.ID))
	})
	found := foundAll{findings: findings}
	for i := range habits {
		if habits[i].rare {
			found.rare = append(found.rare, habits[i])
		} else {
			found.habits = append(found.habits, habits[i])
		}
	}
	return found, nil
}

func sortFindings(findings []Finding) {
	slices.SortStableFunc(findings, func(a, b Finding) int {
		closed := func(f *Finding) int { return int(flag(f.Decision.State != DecisionOpen)) }
		return cmp.Or(cmp.Compare(closed(&a), closed(&b)), b.LastSeen.Compare(a.LastSeen), cmp.Compare(a.ID, b.ID))
	})
}

// Finding finds one finding again.
func (db *DB) Finding(ctx context.Context, id string) (*Finding, error) {
	findings, err := db.Findings(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(findings, func(f Finding) bool { return f.ID == id })
	if i < 0 {
		return nil, ErrNotFound
	}
	return &findings[i], nil
}

// answers reads what the user said, and which kinds of findings are not proven yet.
func (db *DB) answers(ctx context.Context) (said *answers, trial map[FindingKind]bool, err error) {
	rows, err := db.q.ListAnswers(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the answers to the findings: %w", err)
	}
	former, err := db.q.ListFormerFolders(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the folders of the projects: %w", err)
	}
	said = &answers{byID: make(map[string]answer, len(rows)), folders: map[string][]string{}, joined: map[string]bool{}, isWorkedOn: map[string]bool{}}
	subjects, err := db.q.ListSubjects(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the findings that an agent works on: %w", err)
	}
	for _, subject := range subjects {
		said.isWorkedOn[subject] = true
	}
	for _, row := range former {
		said.folders[*row.Project] = append(said.folders[*row.Project], row.ID)
	}
	joined, err := db.joined(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, project := range slices.Sorted(maps.Keys(joined)) {
		other := joined[project].ID
		for _, folder := range append([]string{project}, said.folders[project]...) {
			said.folders[other], said.joined[folder] = append(said.folders[other], folder), true
		}
	}
	reviews, right := map[FindingKind]int{}, map[FindingKind]int{}
	for i := range rows {
		row := &rows[i]
		a := answer{
			decision: Decision{State: DecisionState(row.State), Reason: deref(row.Reason), Skill: deref(row.Skill)},
			review:   Review{Verdict: deref(row.Verdict), Reason: deref(row.ReviewReason)},
		}
		if row.DecidedAt != nil {
			a.decision.At = timeOf(*row.DecidedAt)
		}
		said.byID[row.Finding] = a
		if row.Verdict != nil {
			reviews[FindingKind(row.Kind)]++
			right[FindingKind(row.Kind)] += int(flag(*row.Verdict == "right"))
		}
	}
	trial = map[FindingKind]bool{}
	for _, kind := range []FindingKind{FindingUnmarked, FindingWorkedInstead, FindingRepeated, FindingNotSeenAgain} {
		trial[kind] = reviews[kind] < provenReviews || float64(right[kind]) < provenShare*float64(reviews[kind])
	}
	return said, trial, nil
}

// groups reads the commands and the typed requests, without inherited ones.
func (db *DB) groups(ctx context.Context, all []Session, said *answers) ([]*group, error) {
	var groups []*group
	byKey, bySession := map[[2]string]*group{}, map[int64]*group{}
	projects := map[string]*project{}
	sessions := make(map[int64]*Session, len(all))
	for i := range all {
		session := &all[i]
		if session.row.Repository == nil {
			continue
		}
		key := [2]string{session.Repository.ID, string(session.Agent)}
		g := byKey[key]
		if g == nil {
			if projects[key[0]] == nil {
				projects[key[0]] = newProject()
			}
			g = &group{
				agent: session.Agent, repository: session.Repository, project: projects[key[0]],
				answers: said, now: time.Now(), leftOut: map[string]bool{}, compacted: map[*Session]time.Time{},
			}
			byKey[key] = g
			groups, g.project.groups = append(groups, g), append(g.project.groups, g)
		}
		g.sessions = append(g.sessions, session)
		sessions[session.row.ID], bySession[session.row.ID] = session, g
	}
	rows, err := db.readRows(ctx, slices.Sorted(maps.Keys(sessions)))
	if err != nil {
		return nil, err
	}
	rows.addRuns(sessions, bySession)
	for _, g := range groups {
		slices.SortFunc(g.lanes, func(a, b []*run) int { return cmp.Compare(a[0].source, b[0].source) })
	}
	for i := range rows.refused {
		row := &rows.refused[i]
		if g := bySession[row.Session]; g != nil {
			g.project.refuse(refusedRun(sessions[row.Session], row))
		}
	}
	for i := range rows.requests {
		row := &rows.requests[i]
		if g := bySession[row.Session]; g != nil {
			session := sessions[row.Session]
			g.requests = append(g.requests, &run{
				session: session, source: row.Source, request: row.Number, at: timeOf(row.StartedAt), text: row.Prompt,
				ref: StepRef{ID: publicID(row.Source, *row.FirstSeq), SessionID: session.ID, Seq: *row.FirstSeq},
			})
		}
	}
	for _, row := range rows.skills {
		if g := bySession[row.Session]; g != nil {
			g.skills = append(g.skills, skillUse{
				session: sessions[row.Session], skill: deref(row.Skill), at: timeOf(row.StartedAt), failed: g.didNotLoad(agentlog.Mark(deref(row.Mark)), row.Name),
			})
		}
	}
	for _, row := range rows.invoked {
		if g := bySession[row.Session]; g != nil {
			g.skills = append(g.skills, skillUse{session: sessions[row.Session], skill: row.Name, at: timeOf(row.LastAt)})
		}
	}
	rows.addOutputs(sessions, bySession)
	for _, row := range rows.compactions {
		if g := bySession[row.Session]; g != nil {
			g.compacted[sessions[row.Session]] = timeOf(row.At)
		}
	}
	rows.addSaid(sessions, bySession)
	return groups, nil
}

// blocks has the refused calls. What comes after one can be a way around it. The agent and its
// subagents tell each other what was refused, until the user says something new.
type blocks struct {
	// first has the Seq of the first refused call by its file and request.
	first map[[2]int64]int64
	// spans has the times from a refused call to the next prompt, by the session.
	spans map[int64][]span
}

// span is a time in microseconds. It does not have its end.
type span struct{ from, to int64 }

// cover returns afterBlock and nearBlock of a run.
func (b *blocks) cover(session, source, request, seq, startedAt int64) (after, near bool) {
	if first, ok := b.first[[2]int64{source, request}]; ok && seq >= first {
		return true, true
	}
	return false, slices.ContainsFunc(b.spans[session], func(s span) bool { return s.from <= startedAt && startedAt < s.to })
}

func (db *DB) blocks(ctx context.Context, sessions []int64) (*blocks, error) {
	refused, err := inParts(ctx, "refused calls", sessions, db.q.ListBlocks)
	if err != nil {
		return nil, err
	}
	requests, err := inParts(ctx, "times of the requests", sessions, db.q.ListRequestStarts)
	if err != nil {
		return nil, err
	}
	starts := map[int64][]int64{}
	for _, request := range requests {
		starts[request.Session] = append(starts[request.Session], request.StartedAt)
	}
	b := &blocks{first: map[[2]int64]int64{}, spans: map[int64][]span{}}
	for _, block := range refused {
		key := [2]int64{block.Source, block.Request}
		if _, ok := b.first[key]; !ok {
			b.first[key] = block.Seq
		}
		s := span{from: block.StartedAt, to: math.MaxInt64}
		if next, _ := slices.BinarySearch(starts[block.Session], block.StartedAt+1); next < len(starts[block.Session]) {
			s.to = starts[block.Session][next]
		}
		b.spans[block.Session] = append(b.spans[block.Session], s)
	}
	return b, nil
}

func (all *rows) addRuns(sessions map[int64]*Session, groups map[int64]*group) {
	rows := all.commands
	for start := 0; start < len(rows); {
		end := start + 1
		for end < len(rows) && rows[end].Source == rows[start].Source {
			end++
		}
		if g := groups[rows[start].Session]; g != nil {
			lane := make([]*run, 0, end-start)
			for i := start; i < end; i++ {
				row, session := &rows[i], sessions[rows[i].Session]
				after, near := all.blocks.cover(row.Session, row.Source, row.Request, row.Seq, row.StartedAt)
				lane = append(lane, &run{
					session: session, source: row.Source, request: row.Request, at: timeOf(row.StartedAt), mark: agentlog.Mark(row.Mark),
					ref:  StepRef{ID: publicID(row.Source, row.Seq), SessionID: session.ID, SubagentID: row.SubagentID, Seq: row.Seq},
					text: deref(row.Command), program: deref(row.Program), subcommand: deref(row.Subcommand),
					normalized: deref(row.Normalized), evidence: deref(row.Evidence), class: shell.ErrorClass(deref(row.ErrorClass)),
					tool: deref(row.CheckTool), verdict: deref(row.CheckVerdict), feedsPipe: row.FeedsPipe == 1,
					readsOnly: row.ReadsOnly == 1, checkByMain: row.CheckByMain == 1, checkVersion: row.CheckVersion,
					afterBlock: after, nearBlock: near,
				})
			}
			for i, r := range lane {
				r.next = lane[i+1:]
			}
			g.lanes = append(g.lanes, lane)
		}
		start = end
	}
}

// finding returns a finding with what all kinds have. key says what came back.
func (g *group) finding(kind FindingKind, key ...string) Finding {
	id, answeredAs, said := g.answers.find(g.repository.ID, append([]string{string(g.agent), string(kind)}, key...)...)
	f := Finding{
		ID: id, Kind: kind, Agent: g.agent, Repository: g.repository,
		answeredAs: answeredAs, Decision: said.decision, Review: said.review,
	}
	if f.Decision.State == "" {
		f.Decision.State = DecisionOpen
	}
	return f
}

func idOf(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// counts reports whether a case at this time came before the user applied a change, which
// ends the counting.
func (f *Finding) counts(at time.Time) bool {
	return f.Decision.State != DecisionApplied || !at.After(f.Decision.At)
}

// split returns the runs before and after the change.
func (f *Finding) split(runs []*run) (before, after []*run) {
	for _, r := range runs {
		if f.counts(r.at) {
			before = append(before, r)
		} else {
			after = append(after, r)
		}
	}
	return before, after
}

// setCases describes the finding from all its cases, also those after the change.
func (f *Finding) setCases(cases []*run) {
	f.cases = slices.Clone(cases)
	slices.SortStableFunc(f.cases, func(a, b *run) int { return b.at.Compare(a.at) })
	f.Sessions = len(sessionsOf(cases))
	f.FirstSeen, f.LastSeen = f.cases[len(f.cases)-1].at, f.cases[0].at
	if !slices.ContainsFunc(f.cases, func(r *run) bool { return r.text != "" }) {
		f.DraftsOff = "text_deleted"
	}
}

// didNotLoad says it of a step with a skill. A command that printed the skill can fail all the same, but
// only the reader of Claude Code looks whether it did.
func (g *group) didNotLoad(mark agentlog.Mark, name string) bool {
	switch mark {
	case agentlog.Denied, agentlog.HookBlocked:
		return true
	case agentlog.Failed:
		return name == "Skill" || g.agent != agentlog.ClaudeCode
	default:
		return false
	}
}

func (g *group) sinceChange(f *Finding, chances map[*Session]bool, again []*run) {
	if f.Decision.State != DecisionApplied {
		return
	}
	f.Since = &SinceChange{Sessions: len(chances), Again: len(sessionsOf(again))}
	if f.Decision.Skill == "" {
		return
	}
	with := map[*Session]bool{}
	for _, use := range g.skills {
		if use.skill == f.Decision.Skill && !use.failed && !f.counts(use.at) && chances[use.session] {
			with[use.session] = true
		}
	}
	count := len(with)
	f.Since.WithSkill = &count
}

func sessionsOf(runs []*run) map[*Session]bool {
	sessions := map[*Session]bool{}
	for _, r := range runs {
		sessions[r.session] = true
	}
	return sessions
}

// cameBack reports whether the runs are in enough sessions on enough days.
func cameBack(runs []*run) bool {
	days := map[string]bool{}
	for _, r := range runs {
		days[r.at.Local().Format(time.DateOnly)] = true
	}
	return len(days) >= findingDays && len(sessionsOf(runs)) >= findingSessions
}

// shown is the text for commands that are equal but for paths, numbers and names: the
// command itself when it was the same each time.
func shown(runs []*run) string {
	text := oneLine(runs[0].text)
	for _, r := range runs {
		if r.text != runs[0].text {
			return shell.Readable(r.normalized)
		}
	}
	if text == "" || text != strings.TrimSpace(runs[0].text) {
		return shell.Readable(runs[0].normalized) // It has several lines.
	}
	return text
}

const pipefailChange = "For tests, builds and lint: start the command with `set -o pipefail`, put no other command after it, " +
	"and shorten the output only with `tail`."

// checksByTool returns the runs of each check. Only its output says what a script of the
// repository ran, so a run of such a script that says nothing counts, as unknown, for the
// checks that other runs of it showed.
func (g *group) checksByTool() map[string][]*run {
	byTool, byScript := map[string][]*run{}, map[string]map[string]bool{}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if r.tool == "" {
				continue
			}
			byTool[r.tool] = append(byTool[r.tool], r)
			if r.checkByMain && shell.IsCheckScript(r.program, r.subcommand) {
				if byScript[r.what()] == nil {
					byScript[r.what()] = map[string]bool{}
				}
				byScript[r.what()][r.tool] = true
			}
		}
	}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if r.tool == "" && (r.mark == agentlog.OK || r.mark == agentlog.Failed) {
				for tool := range byScript[r.what()] {
					byTool[tool] = append(byTool[tool], r)
				}
			}
		}
	}
	return byTool
}

// unmarkedFailures finds the checks that failed without an error mark.
func (g *group) unmarkedFailures() (findings []Finding) {
	byTool := g.checksByTool()
	for _, tool := range sortedKeys(byTool) {
		f := g.finding(FindingUnmarked, tool)
		// An agent that looks for the failures knows of them.
		runs := slices.DeleteFunc(slices.Clone(byTool[tool]), func(r *run) bool { return r.unmarked() && shell.Parse(r.text).LooksForFailures() })
		var cases []*run
		for _, r := range runs {
			if r.unmarked() {
				cases = append(cases, r)
			}
		}
		if counted, _ := f.split(cases); len(counted) < unmarkedCases || len(sessionsOf(counted)) < unmarkedSessions {
			continue
		}
		f.setCases(cases)
		before, after := f.split(runs)
		count := countChecks(before)
		f.checks = count
		f.Unmarked = &Unmarked{Check: tool, Failed: count.Failed, Unmarked: count.Unmarked}
		for _, r := range before {
			if r.unmarked() && r.feedsPipe {
				f.Unmarked.FeedsPipe++
			}
		}
		f.Change = pipefailChange
		f.uses = runs
		// Only a failure says whether the log still has no mark for one.
		f.OfSessions = len(sessionsOf(runs))
		f.StillTrue = g.truth(cases, slices.DeleteFunc(slices.Clone(runs), func(r *run) bool { return r.verdict != string(shell.Failed) }))
		if f.Decision.State == DecisionApplied {
			f.Comparison = compare(before, after)
			// A run whose text is gone, or that wrote its result into a file, can be one of them. Many
			// checks print nothing when they pass.
			isKnown := func(r *run) bool {
				isRead := r.verdict == string(shell.Passed) || r.verdict == string(shell.Failed) || r.mark == agentlog.Failed
				return r.text != "" && (isRead || !intoFile.MatchString(r.text))
			}
			f.measured = f.Decision.measure(runsWith(cases, isKnown), sessionsOf(runsWith(byTool[tool], isKnown)))
		}
		findings = append(findings, f)
	}
	return findings
}

// intoFile is a redirect, but not one such as 2>&1.
var intoFile = regexp.MustCompile(`>\s*[^\s&>]`)

func countChecks(runs []*run) (count CheckCount) {
	for _, r := range runs {
		switch shell.Verdict(r.verdict) {
		case shell.Failed:
			count.Failed++
			count.Understood++
			count.Unmarked += int(flag(r.unmarked()))
		case shell.Passed:
			count.Understood++
		default:
			count.Unknown++
		}
	}
	return count
}

func compare(runsBefore, runsAfter []*run) *Comparison {
	c := &Comparison{Before: countChecks(runsBefore), After: countChecks(runsAfter)}
	share := func(count CheckCount) float64 {
		return float64(count.Understood) / float64(max(1, count.Understood+count.Unknown))
	}
	// Rounded, so that 5 points are not a little more than 5.
	difference := math.Round(math.Abs(share(c.Before)-share(c.After))*1000) / 1000
	version := runsBefore[0].checkVersion
	otherVersion := func(r *run) bool { return r.checkVersion != version }
	switch {
	case c.After.Failed < comparedChecks:
		c.Result = "still_measuring"
	case difference > comparedShare,
		slices.ContainsFunc(runsBefore, otherVersion), slices.ContainsFunc(runsAfter, otherVersion):
		c.Result = "cannot_compare"
	case c.After.Unmarked > 0:
		c.Result = "seen_again"
	default:
		c.Result = "not_seen"
	}
	return c
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
