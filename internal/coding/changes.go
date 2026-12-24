package coding

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
)

const (
	// comparedFor is how long before and after a change the sessions are compared.
	comparedFor = 60 * 24 * time.Hour
	// Changes that came close together are one for no longer than togetherFor, and so are edits of the
	// instructions. In made-up histories without any effect, longer ones got a wrong answer up to three times as
	// often as a single change, and nobody recognizes what changed in half a year.
	togetherFor = 7 * 24 * time.Hour
	// A list of extensions can show with so much delay what the user said about one, or before it.
	saidWithin = 7 * 24 * time.Hour
	// writtenWithin is how long after a session with a new skill began the agent can have written it there.
	writtenWithin = 24 * time.Hour
	// Things that the user switched off within sameVisit are one change, and so are edits of the
	// instructions with less than sameWork between them.
	sameVisit = 10 * time.Minute
	sameWork  = 48 * time.Hour
	// A model is the main one from the first of modelSessions sessions of which modelShare used it
	// most. At the end of the history leastModelSessions are enough.
	modelSessions, leastModelSessions = 10, 5
	modelShare                        = 0.7
	// A skill or a server is new, or gone, when so many sessions on each side say so. One that is
	// often missing has to be missing for so long that chance does it less often than byGap.
	listedSessions = 3
	byGap          = 0.01
)

// ChangeKind is a kind of Change, as in the contract.
type ChangeKind string

// The kinds.
const (
	ChangeSuggestion   ChangeKind = "suggestion"
	ChangeSwitchedOff  ChangeKind = "switched_off"
	ChangeModel        ChangeKind = "model"
	ChangeAdded        ChangeKind = "added"
	ChangeRemoved      ChangeKind = "removed"
	ChangeInstructions ChangeKind = "instructions"
	// ChangeSeveral is for changes that came close together.
	ChangeSeveral ChangeKind = "several"
)

// Changed is a thing that a change was about. Kind is an ExtensionKind, KindRule, KindPlugin,
// "model" or "file".
type Changed struct{ Kind, Name string }

// Answered is a suggestion that the user took, with how many of the sessions that could have its
// problem had it. One of Finding and Habit is set.
type Answered struct {
	Finding *Finding
	Habit   *Habit
	Compared
	// Again is how many of the later sessions had it.
	Again int
	// StillFails is true when the command, or the one in its place, fails for other reasons more often
	// now, so that much of the gain is lost.
	StillFails bool
	// Unsure is true when there is no trend because some sessions used a new skill, which can be the one that
	// the user made for it.
	Unsure bool
}

// Scope says of which projects the sessions count, as in the contract.
type Scope string

// The scopes. ScopeNoProject is the home folder.
const (
	ScopeProject      Scope = "project"
	ScopeSomeProjects Scope = "some_projects"
	ScopeAllProjects  Scope = "all_projects"
	ScopeNoProject    Scope = "no_project"
)

// Change is something that is different in the setup of an agent since a day, with the sessions of
// before and after it. It says what came after the change and not that the change is the reason: the
// work can be another one too.
type Change struct {
	ID    string
	Kind  ChangeKind
	Agent agentlog.Agent
	Scope Scope
	// Repository is only there for ScopeProject.
	Repository Repository
	// From is when it began and At when it was done: only edits of the instructions take longer.
	From, At time.Time
	// Until is when the user took it back, or zero.
	Until time.Time
	Names []Changed
	// Answered is only there for ChangeSuggestion.
	Answered []Answered
	// Together is only there for ChangeSeveral, in the order of time.
	Together []*Change
	// Elsewhere is how many more came with them that no project of the filter had: changes for ChangeSeveral,
	// and names for the others.
	Elsewhere int
	// Before and After are how many sessions are compared. Open is true while more can come.
	Before, After int
	Open          bool
	// Crowded is true when other changes came so close that too few sessions are between them and this
	// one. Then the next three have no trend, because nobody knows which change it is from.
	Crowded bool
	// Unseen is true for a crowded change when the reason is that the text of sessions close to it is hidden
	// or deleted: nobody knows if one of them changed the instructions. It can be during the change too.
	Unseen bool
	// Problems is the part of the sessions with a problem, Cost what one request took in dollars, and
	// Setup how many tokens the agent read before it began.
	Problems, Cost, Setup Compared
	// AllProblems is false when too few of the sessions still have their text. Then Problems has only
	// what can be seen without it.
	AllProblems bool
	// Moved is true when no project has sessions on both sides, so that Before and After are 0.
	Moved bool
	// Near are the other changes while the compared sessions ran, the nearest first. Each of them can
	// be the reason too.
	Near []*Change

	// outside is true for a change that the filter leaves out. The others have to know of it, or the same
	// change would get another answer in another view.
	outside bool
	// elsewhere are the outside ones that came with Together.
	elsewhere []*Change
	// isAlone is true when no session counts that another change had a part in.
	isAlone bool
	// projects has those whose sessions count, or is nil for all.
	projects map[string]bool
	// since and until are the times between which the sessions count.
	since, until time.Time
}

// Changes compares the sessions before and after each change of the setup in the period of the
// filter, the last change first. A session counts when it is of the same agent, and of the same
// project or of all in which the change was.
func (db *DB) Changes(ctx context.Context, filter *Filter) ([]*Change, error) {
	found, err := db.findAll(ctx)
	if err != nil {
		return nil, err
	}
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	finder := &changeFinder{db: db, byRow: map[int64]*Session{}, byAgent: map[agentlog.Agent][]*Session{}, filter: filter}
	for i := range all {
		s := &all[i]
		finder.byRow[s.row.ID] = s
		// A test run in a folder of its own is other work, and it can come with any setup. But it can change
		// the setup of all.
		if s.Repository.Temporary {
			continue
		}
		if filter.hasMachine(s) && !s.OnlyInherited() {
			finder.byAgent[s.Agent] = append(finder.byAgent[s.Agent], s)
		}
	}
	for _, sessions := range finder.byAgent {
		slices.SortFunc(sessions, func(a, b *Session) int { return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.ID, b.ID)) })
	}
	if err := finder.find(ctx, &found); err != nil {
		return nil, err
	}
	settings, err := db.Settings(ctx)
	if err != nil {
		return nil, err
	}
	noText, err := db.q.ListSessionsWithoutText(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which sessions have no text: %w", err)
	}
	now := time.Now()
	textSince, hasNoText := expiry(int64(settings.KeepTextDays), now), make(map[int64]bool, len(noText))
	for _, session := range noText {
		hasNoText[session] = true
	}
	hasText := func(s *Session) bool {
		return !settings.HideText && !s.StartedAt.Before(textSince) && !hasNoText[s.row.ID]
	}
	changes := finder.changes
	compare := func(c *Change, all []*Change) { c.compare(finder.byAgent[c.Agent], all, finder.unseen, hasText, now) }
	for _, c := range changes {
		if !c.outside {
			compare(c, changes)
		}
	}
	shown := slices.DeleteFunc(slices.Clone(changes), func(c *Change) bool { return c.outside })
	near := slices.Clone(shown)
	slices.SortFunc(near, lastFirst)
	for _, group := range closeTogether(changes, finder.byAgent) {
		isPart := func(c *Change) bool { return slices.Contains(group, c) }
		isNoAnswer := func(c *Change) bool { return isPart(c) && !c.StandsAlone() }
		if !slices.ContainsFunc(shown, isNoAnswer) {
			continue
		}
		one := asOne(group)
		compare(one, slices.DeleteFunc(slices.Clone(changes), isPart))
		shown = append(slices.DeleteFunc(shown, isNoAnswer), one)
	}
	for _, c := range slices.Concat(near, shown) {
		c.setNear(near)
	}
	slices.SortFunc(shown, lastFirst)
	isCovered := func(c *Change) bool {
		return filter.covers(c.At) || slices.ContainsFunc(c.Together, func(part *Change) bool { return filter.covers(part.At) })
	}
	return slices.DeleteFunc(slices.Clone(shown), func(c *Change) bool {
		// One that also has an entry of its own stays with its group.
		return !isCovered(c) && !slices.ContainsFunc(shown, func(group *Change) bool { return slices.Contains(group.Together, c) && isCovered(group) })
	}), nil
}

func lastFirst(a, b *Change) int { return cmp.Or(b.At.Compare(a.At), cmp.Compare(a.ID, b.ID)) }

// setNear finds which of the others were while the compared sessions ran.
func (c *Change) setNear(others []*Change) {
	c.Near = nil
	if c.isAlone {
		return
	}
	for _, other := range others {
		undone := other.Until.After(c.since) && other.Until.Before(c.until)
		if c.meets(other) && !slices.Contains(c.Together, other) && (undone || other.From.Before(c.until) && other.At.After(c.since)) {
			c.Near = append(c.Near, other)
		}
	}
	slices.SortStableFunc(c.Near, func(a, b *Change) int { return cmp.Compare(a.At.Sub(c.At).Abs(), b.At.Sub(c.At).Abs()) })
}

// meets reports whether the sessions of both changes can be the same ones.
func (c *Change) meets(other *Change) bool {
	if other == c || other.Agent != c.Agent {
		return false
	}
	if c.projects == nil || other.projects == nil {
		return true
	}
	return sharesKey(c.projects, other.projects)
}

func sharesKey[V any](a, b map[string]V) bool {
	for key := range a {
		if _, ok := b[key]; ok {
			return true
		}
	}
	return false
}

// sides returns the sessions before the change and after it, and those that began during it. One that ran on
// into the change or beyond the end is not among them: more goes wrong in a long session, so both sides leave
// out the same ones.
func (c *Change) sides(sessions []*Session, in func(project string) window) (before, during, after []*Session) {
	for _, s := range sessions {
		if s.Live || s.StartedAt.Before(c.since) || !s.StartedAt.Before(c.until) || c.projects != nil && !c.projects[s.Repository.ID] {
			continue
		}
		w := in(s.Repository.ID)
		switch {
		case !s.StartedAt.Before(c.At) && s.LastActivity.Before(w.until):
			after = append(after, s)
		case !s.StartedAt.Before(w.since) && s.LastActivity.Before(c.From):
			before = append(before, s)
		case !s.StartedAt.Before(c.From) && s.StartedAt.Before(c.At):
			during = append(during, s)
		}
	}
	return before, during, after
}

// window is the time between which the sessions of a project count.
type window struct{ since, until time.Time }

// whole is the time that counts when no other change does.
func (c *Change) whole(string) window { return window{c.since, c.until} }

// between returns the longest time around the change without any of the others, for each project: what
// changed in one says nothing about the sessions of another. It is empty when one came at the same time. An
// unseen edit can be such a change in its project.
func (c *Change) between(others []*Change, unseen map[agentIn][]window) func(project string) window {
	found := map[string]window{}
	return func(project string) window {
		w, ok := found[project]
		if !ok {
			w = c.whole(project)
			for _, other := range others {
				if other != c && other.Agent == c.Agent && (other.projects == nil || other.projects[project]) {
					w = c.without(other, w)
				}
			}
			for _, edits := range unseen[agentIn{c.Agent, project}] {
				if !edits.since.Before(c.From) && !edits.until.After(c.At) {
					w = window{since: c.From, until: c.At}
				}
				if edits.since.Before(c.From) && w.since.Before(edits.until) {
					w.since = edits.until
				}
				if edits.until.After(c.At) && w.until.After(edits.since) {
					w.until = edits.since
				}
			}
			found[project] = w
		}
		return w
	}
}

// without ends the window at the other change.
func (c *Change) without(other *Change, w window) window {
	isDuring := func(from, at time.Time) bool { return !from.After(c.At) && !at.Before(c.From) }
	if isDuring(other.From, other.At) || isDuring(other.Until, other.Until) {
		return window{since: c.From, until: c.At}
	}
	for _, at := range []time.Time{other.From, other.At, other.Until} { // Taking it back is a change too.
		if at.Before(c.From) && at.After(w.since) {
			w.since = at
		}
		if at.After(c.At) && at.Before(w.until) {
			w.until = at
		}
	}
	return w
}

// endAtModels leaves out the sessions beyond another change of the main model, which changes all numbers,
// when enough are left without them.
func (c *Change) endAtModels(sessions []*Session, changes []*Change) {
	w := c.whole("")
	for _, other := range changes {
		if other.Kind == ChangeModel && c.meets(other) {
			w = c.without(other, w)
		}
	}
	before, _, after := c.sides(sessions, func(string) window { return w })
	if c.hasEnough(before) {
		c.since = w.since
	}
	if c.hasEnough(after) {
		c.until = w.until
	}
}

// hasEnough reports whether one side has enough sessions, and for each suggestion enough that can show
// its problem.
func (c *Change) hasEnough(side []*Session) bool {
	for i := range c.Answered {
		could := 0
		for _, s := range side {
			m := c.Answered[i].measured()
			could += int(flag(m == nil || m.could[s.ID]))
		}
		if could < comparedSessions {
			return false
		}
	}
	return len(side) >= comparedSessions
}

// inProject has the compared sessions of one project, and how many ran during the change.
type inProject struct {
	before, after []*Session
	during        int
}

// compare counts the sessions on both sides. The problem that the change was for is compared in all of
// them, because most other changes have no part in it. Every change can move the other numbers, so only the
// sessions between this one and the next ones say something about them.
func (c *Change) compare(sessions []*Session, changes []*Change, unseen map[agentIn][]window, hasText func(s *Session) bool, now time.Time) {
	c.since, c.until = c.From.Add(-comparedFor), c.At.Add(comparedFor)
	if back := c.takenBack(); !back.IsZero() && back.Before(c.until) {
		c.until = back
	}
	alone, in := *c, c.between(changes, unseen)
	between := alone.count(sessions, in)
	// As long as one project has no other change since then, more sessions can come that show this one alone.
	until := c.At
	before, _, _ := alone.sides(sessions, in)
	for _, s := range before {
		if at := in(s.Repository.ID).until; at.After(until) {
			until = at
		}
	}
	c.endAtModels(sessions, changes)
	projects := c.count(sessions, c.whole)
	for i := range c.Answered {
		c.Answered[i].compare(projects)
	}
	isClosed := len(c.Answered) > 0 || !until.After(now)
	c.Crowded = c.Before >= comparedSessions && (alone.Before < comparedSessions || alone.After < comparedSessions && alone.After < c.After && isClosed)
	switch {
	case c.Crowded:
		seen := *c
		seen.count(sessions, c.between(changes, nil))
		c.Unseen = min(seen.Before, seen.After) >= comparedSessions
	case len(c.Answered) == 0:
		c.isAlone, c.Before, c.After, c.Moved, c.until = true, alone.Before, alone.After, alone.Moved, until
		projects = between
	case min(alone.Before, alone.After) >= comparedSessions:
		projects = between
	}
	c.compareProblems(projects, hasText)
	c.endAtCounted(now)
	c.Cost = valuesIn(projects, func(s *Session) (float64, bool) {
		return float64(s.row.CostNanos) / 1e9 / float64(max(1, s.Requests)), s.row.CostNanos > 0 && s.row.UnpricedAnswers == 0 && s.Requests > 0
	})
	c.Setup = valuesIn(projects, func(s *Session) (float64, bool) { return float64(s.row.SetupTokens), s.row.SetupTokens > 0 })
	if c.Crowded {
		for _, number := range []*Compared{&c.Problems, &c.Cost, &c.Setup} {
			number.Trend, number.Gradual = TrendUnknown, false
		}
		c.Open = c.Open && len(c.Answered) > 0
	}
}

// endAtCounted moves both ends to the sessions that the verdict goes by. Of many only the nearest count, and
// then no later one can change the answer.
func (c *Change) endAtCounted(now time.Time) {
	numbers := []*Compared{&c.Problems}
	if len(c.Answered) > 0 {
		numbers = numbers[:0]
		for i := range c.Answered {
			numbers = append(numbers, &c.Answered[i].Compared)
		}
	}
	c.Open = c.until.After(now) && slices.ContainsFunc(numbers, func(n *Compared) bool { return !n.isFull })
	var first, last time.Time
	for _, n := range numbers {
		if n.SessionsBefore == 0 || n.SessionsAfter == 0 {
			return
		}
		if first.IsZero() || n.first.Before(first) {
			first = n.first
		}
		if n.last.After(last) {
			last = n.last
		}
	}
	c.since, c.until = first, last
}

// count returns the compared sessions of each project, and sets how many they are.
func (c *Change) count(sessions []*Session, in func(project string) window) (projects []*inProject) {
	before, during, after := c.sides(sessions, in)
	byProject := map[string]*inProject{}
	project := func(s *Session) *inProject {
		if byProject[s.Repository.ID] == nil {
			byProject[s.Repository.ID] = &inProject{}
		}
		return byProject[s.Repository.ID]
	}
	for _, s := range before {
		project(s).before = append(project(s).before, s)
	}
	for _, s := range after {
		project(s).after = append(project(s).after, s)
	}
	for _, s := range during {
		if p := byProject[s.Repository.ID]; p != nil {
			p.during++
		}
	}
	c.Before, c.After = 0, 0
	for _, id := range slices.Sorted(maps.Keys(byProject)) {
		p := byProject[id]
		// A project that is only on one side is other work, and says nothing about the change.
		if len(p.before) == 0 && len(before) > 0 || len(p.after) == 0 && len(after) > 0 {
			continue
		}
		projects = append(projects, p)
		c.Before, c.After = c.Before+len(p.before), c.After+len(p.after)
	}
	c.Moved = len(projects) == 0 && len(before) > 0
	return projects
}

// compareProblems leaves out the sessions without text, or when too few are left, the problems that only
// text shows. Then nobody knows if these others are the same.
func (c *Change) compareProblems(projects []*inProject, hasText func(s *Session) bool) {
	c.AllProblems = true
	c.Problems = sharesIn(projects, hasText, (*Session).HasProblem, ofOther)
	hasNone := func(s *Session) bool { return !hasText(s) }
	if min(c.Problems.SessionsBefore, c.Problems.SessionsAfter) >= comparedSessions ||
		!slices.ContainsFunc(projects, func(p *inProject) bool {
			return slices.ContainsFunc(p.before, hasNone) || slices.ContainsFunc(p.after, hasNone)
		}) {
		return
	}
	c.AllProblems = false
	c.Problems = sharesIn(projects, func(*Session) bool { return true }, (*Session).failedVisibly, ofOther)
	if c.Problems.Trend == TrendSame {
		c.Problems.Trend = TrendUnknown
	}
}

// failedVisibly is HasProblem for what no text is needed for. Of a session that was already old when
// Continua read it first, or that ran while text was hidden, nobody knows the rest.
func (s *Session) failedVisibly() bool {
	return s.has(EndedFailing) || s.has(UnmarkedFailures) || s.has(BlockedCalls)
}

// sharesIn compares how many of the sessions that could have something had it.
func sharesIn(projects []*inProject, could, had func(s *Session) bool, strict strictness) Compared {
	found := nearest(projects, func(s *Session) (float64, bool) { return float64(flag(had(s))), could(s) })
	all := make([]counts, len(projects))
	for _, s := range found {
		n := &all[s.project]
		if s.after {
			n.withAfter, n.allAfter = n.withAfter+int(s.value), n.allAfter+1
		} else {
			n.with, n.all = n.with+int(s.value), n.all+1
		}
	}
	c := compareShares(all, strict.chance)
	c.leaveOutGradual(found, strict.jump)
	c.setEnds(found)
	return c
}

func valuesIn(projects []*inProject, of func(s *Session) (value float64, isKnown bool)) Compared {
	found := nearest(projects, of)
	all := make([]values, len(projects))
	for _, s := range found {
		if v := &all[s.project]; s.after {
			v.after = append(v.after, s.value)
		} else {
			v.before = append(v.before, s.value)
		}
	}
	c := compareValues(all)
	c.leaveOutGradual(ranked(found), ofOther.jump)
	return c
}

// nearest returns the value of the sessions that have one, in their order: of each side only the nearest,
// because what lies far from the change says more about other work.
func nearest(projects []*inProject, of func(s *Session) (value float64, isKnown bool)) []sample {
	var before, after []sample
	for i, p := range projects {
		for _, s := range p.before {
			if value, ok := of(s); ok {
				before = append(before, sample{project: i, at: s.StartedAt, value: value})
			}
		}
		for _, s := range p.after {
			if value, ok := of(s); ok {
				after = append(after, sample{project: i, at: s.StartedAt, value: value, after: true})
			}
		}
	}
	byTime := func(a, b sample) int { return a.at.Compare(b.at) }
	slices.SortStableFunc(before, func(a, b sample) int { return byTime(b, a) })
	slices.SortStableFunc(after, byTime)
	for {
		nearBefore, nearAfter := before[:howMany(before)], after[:howMany(after)]
		alone := onOneSide(nearBefore, nearAfter, before, after)
		if alone < 0 {
			found := slices.Concat(nearBefore, nearAfter)
			slices.SortStableFunc(found, byTime)
			skipped, isIn := 0, map[int]bool{}
			for _, s := range found {
				if !isIn[s.project] {
					isIn[s.project] = true
					skipped += projects[s.project].during
				}
			}
			for i := range found {
				found[i].skipped = skipped * int(flag(found[i].after))
			}
			return found
		}
		isIt := func(s sample) bool { return s.project == alone }
		before, after = slices.DeleteFunc(before, isIt), slices.DeleteFunc(after, isIt)
	}
}

// howMany is how many of the samples count, which are in order with the nearest first: the nearestSessions, or
// those of the nearestDays when they are more. A few days say little, however many sessions they have.
func howMany(samples []sample) int {
	days := map[string]bool{}
	for i, s := range samples {
		day := s.at.Local().Format(time.DateOnly)
		if i >= nearestSessions && (len(days) > nearestDays || len(days) == nearestDays && !days[day]) {
			return i
		}
		days[day] = true
	}
	return len(samples)
}

// onOneSide returns a project that has sessions on only one of the sides, or -1. Such a project is other work.
// Of more than one it is the one with the fewest sessions to compare when all count, so that the best is left.
func onOneSide(nearBefore, nearAfter, before, after []sample) int {
	if len(before) == 0 || len(after) == 0 {
		return -1
	}
	count := func(samples []sample) map[int]int {
		of := map[int]int{}
		for _, s := range samples {
			of[s.project]++
		}
		return of
	}
	inBefore, inAfter, allBefore, allAfter := count(nearBefore), count(nearAfter), count(before), count(after)
	found, least := -1, 0
	for _, in := range []map[int]int{inBefore, inAfter} {
		for _, project := range slices.Sorted(maps.Keys(in)) {
			if inBefore[project] > 0 && inAfter[project] > 0 {
				continue
			}
			if all := min(allBefore[project], allAfter[project]); found < 0 || all < least {
				found, least = project, all
			}
		}
	}
	return found
}

// compare counts the sessions with the problem of the suggestion.
func (a *Answered) compare(projects []*inProject) {
	m := a.measured()
	if m == nil { // The user took it a moment ago.
		for _, p := range projects {
			a.SessionsBefore += len(p.before)
		}
		a.Trend = TrendUnknown
		return
	}
	in := func(ids map[string]bool) func(s *Session) bool { return func(s *Session) bool { return ids[s.ID] } }
	isSure := func(s *Session) bool { return m.could[s.ID] && !m.unsure[s.ID] }
	a.Compared = sharesIn(projects, isSure, in(m.had), ofOwn)
	if len(m.unsure) > 0 {
		// Those that nobody is sure of can be the very ones with the problem, or have it no more.
		isStill := func(s *Session) bool { return m.had[s.ID] && !m.unsure[s.ID] }
		for _, had := range []func(s *Session) bool{in(m.had), isStill} {
			all := sharesIn(projects, in(m.could), had, ofOwn)
			if all.Trend != a.Trend || a.SessionsAfter < comparedSessions && min(all.SessionsBefore, all.SessionsAfter) >= comparedSessions {
				a.Trend, a.Unsure = TrendUnknown, true
			}
		}
	}
	a.Again = int(math.Round(a.After * float64(a.SessionsAfter)))
	if m.otherwise != nil && a.Trend == TrendLower {
		others := sharesIn(projects, in(m.could), in(m.otherwise), ofOwn)
		a.StillFails = others.After-others.Before >= (a.Before-a.After)/2
	}
}

func (a *Answered) measured() *measured {
	if a.Finding != nil {
		return a.Finding.measured
	}
	return a.Habit.measured
}

// changeFinder finds the changes that the histories and the answers of the user show.
type changeFinder struct {
	db      *DB
	filter  *Filter
	byRow   map[int64]*Session
	byAgent map[agentlog.Agent][]*Session
	changes []*Change
	// listed has which sessions had each extension.
	listed map[extensionOf]map[*Session]bool
	// switched has what the user switched off here, or back on.
	switched []SetupChange
	// unseen has when a session changed files whose names are hidden or deleted.
	unseen map[agentIn][]window
	// said has the extensions of which the user said that they switched them off or made them.
	said []answerAbout
}

// agentIn is an agent in a project.
type agentIn struct {
	agent   agentlog.Agent
	project string
}

// answerAbout is what the user said about an extension, or that an agent wrote it.
type answerAbout struct {
	extensionOf
	at     time.Time
	isMade bool
	// within is how far the lists can be from it: what the user says can come days later.
	within time.Duration
}

func (f *changeFinder) find(ctx context.Context, found *foundAll) error {
	listed, err := f.db.q.ListListed(ctx)
	if err != nil {
		return fmt.Errorf("read the listed extensions: %w", err)
	}
	f.listed = map[extensionOf]map[*Session]bool{}
	for _, row := range listed {
		if s := f.byRow[row.Session]; s != nil && !s.Repository.Temporary {
			key := extensionOf{s.Agent, extensionKey{agentlog.ExtensionKind(row.Kind), row.Name}}
			if f.listed[key] == nil {
				f.listed[key] = map[*Session]bool{}
			}
			f.listed[key][s] = true
		}
	}
	if f.switched, err = f.db.SetupChanges(ctx); err != nil {
		return err
	}
	switched := slices.Clone(f.switched)
	f.switched = slices.DeleteFunc(f.switched, func(c SetupChange) bool {
		// What the user said about the suggestion has the advice already, and it switched nothing off.
		return c.Kind == KindAdvice || c.Kind == KindSharedRules || c.Kind == KindSharedSkills || c.State == SetupKept || c.State == SetupBack && !f.wasOff(&c)
	})
	f.suggestions(found)
	f.switchedOff()
	f.shared(switched)
	if err := f.instructions(ctx); err != nil {
		return err
	}
	f.extensions()
	return f.models(ctx)
}

// add keeps a change that the filter picks. No projects means all.
func (f *changeFinder) add(c *Change, projects []Repository) {
	c.Scope = ScopeAllProjects
	switch {
	case len(f.filter.Agents) > 0 && !slices.Contains(f.filter.Agents, c.Agent), c.Repository.Temporary:
		return
	case len(projects) > 0:
		c.projects = map[string]bool{}
		for _, project := range projects {
			c.projects[project.ID] = true
		}
		switch {
		case len(c.projects) > 1:
			c.Scope = ScopeSomeProjects
		case projects[0].ID == "":
			c.Scope = ScopeNoProject
		default:
			c.Scope, c.Repository = ScopeProject, projects[0]
		}
	}
	if len(f.filter.Projects) > 0 && c.projects != nil &&
		!slices.ContainsFunc(f.filter.Projects, func(id string) bool { return c.projects[id] || id == NoProject && c.projects[""] }) {
		c.outside = true
	}
	names := make([]string, 0, len(c.Names))
	for _, name := range c.Names {
		names = append(names, name.Kind+" "+name.Name)
	}
	for i := range c.Answered {
		names = append(names, c.Answered[i].id())
	}
	c.ID = "effect_" + idOf(append([]string{string(c.Kind), string(c.Agent), c.Repository.ID, strconv.FormatInt(c.At.UnixMicro(), 10)}, names...)...)
	f.changes = append(f.changes, c)
}

func (a *Answered) id() string {
	if a.Finding != nil {
		return a.Finding.ID
	}
	return a.Habit.ID
}

// suggestions adds the suggestions that the user took. Those that they took with one click are one change.
func (f *changeFinder) suggestions(found *foundAll) {
	type key struct {
		at         time.Time
		agent      agentlog.Agent
		repository string
		kind       ChangeKind
	}
	byKey := map[key]*Change{}
	add := func(kind ChangeKind, agent agentlog.Agent, repository Repository, at time.Time) *Change {
		key := key{at, agent, repository.ID, kind}
		if byKey[key] == nil {
			byKey[key] = &Change{Kind: kind, Agent: agent, Repository: repository, From: at, At: at}
		}
		return byKey[key]
	}
	for i := range found.findings {
		if finding := &found.findings[i]; finding.Decision.State == DecisionApplied && finding.Kind != FindingNotSeenAgain {
			c := add(ChangeSuggestion, finding.Agent, finding.Repository, finding.Decision.At)
			c.Answered = append(c.Answered, Answered{Finding: finding})
			if skill := finding.Decision.Skill; skill != "" {
				f.said = append(f.said, answerAbout{extensionOf{finding.Agent, extensionKey{agentlog.Skill, skill}}, finding.Decision.At, true, saidWithin})
			}
		}
	}
	habits := slices.Concat(found.habits, found.rare)
	isSwitched := func(habit *Habit) bool { // Then switchedOff has it.
		return slices.ContainsFunc(f.switched, func(s SetupChange) bool {
			return s.State == SetupOff && slices.Contains(strings.Fields(s.Subject), habit.ID)
		})
	}
	for i := range habits {
		habit := &habits[i]
		switch {
		case habit.Decision.State != DecisionApplied || isSwitched(habit):
		case habit.Kind != HabitUnused:
			c := add(ChangeSuggestion, habit.Agent, habit.Repository, habit.Decision.At)
			c.Answered = append(c.Answered, Answered{Habit: habit})
			if habit.Kind == HabitFailingExtension { // That it is gone can be what the user did about it.
				f.said = append(f.said, answerAbout{extensionOf{habit.Agent, extensionKey{habit.Extension, habit.Name}}, habit.Decision.At, false, saidWithin})
			}
		default:
			c := add(ChangeSwitchedOff, habit.Agent, habit.Repository, habit.Decision.At)
			c.Names = append(c.Names, Changed{string(habit.Extension), habit.Name})
			f.said = append(f.said, answerAbout{extensionOf{habit.Agent, extensionKey{habit.Extension, habit.Name}}, habit.Decision.At, false, saidWithin})
		}
	}
	for _, c := range byKey {
		c.outside = c.Kind == ChangeSwitchedOff && !f.hadHere(c)
		var projects []Repository
		if c.Repository.ID != "" {
			projects = []Repository{c.Repository}
		}
		f.add(c, projects)
	}
}

// hadHere leaves out the names of what no project of the filter had, and counts them. It reports whether one
// is left.
func (f *changeFinder) hadHere(c *Change) bool {
	if len(f.filter.Projects) == 0 || c.Repository.ID != "" {
		return true
	}
	all := len(c.Names)
	c.Names = slices.DeleteFunc(c.Names, func(name Changed) bool {
		if name.Kind == KindPlugin {
			return !f.hadPlugin(c.Agent, name.Name)
		}
		if name.Kind != string(agentlog.Skill) && name.Kind != string(agentlog.MCPServer) {
			return false
		}
		for s := range f.listed[extensionOf{c.Agent, extensionKey{agentlog.ExtensionKind(name.Kind), name.Name}}] {
			if f.filter.hasProject(s) {
				return false
			}
		}
		return true
	})
	c.Elsewhere = all - len(c.Names)
	return len(c.Names) > 0
}

// hadPlugin reports whether a project of the filter had a skill or a server of the plugin.
func (f *changeFinder) hadPlugin(agent agentlog.Agent, plugin string) bool {
	for key, sessions := range f.listed {
		if key.agent != agent || !agentsetup.IsOfPlugin(plugin, key.kind, key.name) {
			continue
		}
		for s := range sessions {
			if f.filter.hasProject(s) {
				return true
			}
		}
	}
	return false
}

// wasOff reports whether a change that was taken back was there for a session. What was off only between two
// sessions changed nothing for anyone.
func (f *changeFinder) wasOff(c *SetupChange) bool {
	project := ""
	if c.Project != "" {
		project = f.repositoryIn(c.Project).ID
	}
	for _, s := range f.byRow {
		if s.Agent == c.Agent && (project == "" || s.Repository.ID == project) && !s.StartedAt.Before(c.At) && s.StartedAt.Before(c.UndoneAt) {
			return true
		}
	}
	return false
}

// switchedOff adds what the user switched off with Continua.
func (f *changeFinder) switchedOff() {
	rows := slices.Clone(f.switched)
	slices.SortFunc(rows, func(a, b SetupChange) int {
		return cmp.Or(cmp.Compare(a.Agent, b.Agent), cmp.Compare(a.Project, b.Project), a.At.Compare(b.At))
	})
	var last *SetupChange
	var change *Change
	flush := func() {
		if change == nil {
			return
		}
		change.outside = !f.hadHere(change)
		if change.Repository.ID == "" {
			f.add(change, nil)
			return
		}
		f.add(change, []Repository{change.Repository})
	}
	for i := range rows {
		row := &rows[i]
		if last == nil || row.Agent != last.Agent || row.Project != last.Project || row.At.Sub(last.At) > sameVisit || !near(row.UndoneAt, last.UndoneAt) {
			flush()
			change = &Change{Kind: ChangeSwitchedOff, Agent: row.Agent, From: row.At}
			if row.Project != "" {
				change.Repository = f.repositoryIn(row.Project)
			}
		}
		change.At, change.Until = row.At, row.UndoneAt
		// Two rules can begin with the same words, and only their number shows.
		if name := (Changed{row.Kind, row.Name}); row.Kind == KindRule || !slices.Contains(change.Names, name) {
			change.Names = append(change.Names, name)
		}
		last = row
	}
	flush()
}

func near(a, b time.Time) bool { return a.Sub(b).Abs() <= sameVisit }

// repositoryIn is the project in a folder as the sessions have it, because its text can be hidden.
func (f *changeFinder) repositoryIn(folder string) Repository {
	repository := RepositoryIn(folder)
	for _, s := range f.byRow {
		if s.own.ID == repository.ID || s.Repository.ID == repository.ID {
			return s.Repository
		}
	}
	return repository
}

// move is one extension that is new in the lists, or gone: after the session at from, and not later than at.
type move struct {
	kind     ChangeKind
	key      extensionOf
	from, at time.Time
	where    map[string]Repository
}

// extensions adds the skills and the MCP servers that are new in the sessions, or gone.
func (f *changeFinder) extensions() {
	var moves []move
	// Of these sessions the list is known.
	lists := map[extensionOf][]*Session{}
	seen := map[extensionOf]map[*Session]bool{}
	for key, sessions := range f.listed {
		of := extensionOf{key.agent, extensionKey{kind: key.kind}}
		if seen[of] == nil {
			seen[of] = map[*Session]bool{}
		}
		maps.Copy(seen[of], sessions)
	}
	for of, sessions := range seen {
		for _, s := range f.byAgent[of.agent] {
			if sessions[s] {
				lists[of] = append(lists[of], s)
			}
		}
	}
	for key, with := range f.listed {
		if key.isBuiltIn() {
			continue
		}
		where := map[string]Repository{}
		for s := range with {
			where[s.Repository.ID] = s.Repository
		}
		var could []*Session
		for _, s := range lists[extensionOf{key.agent, extensionKey{kind: key.kind}}] {
			if _, ok := where[s.Repository.ID]; ok {
				could = append(could, s)
			}
		}
		first := slices.IndexFunc(could, func(s *Session) bool { return with[s] })
		if first < 0 {
			continue
		}
		last := first
		for i, s := range could {
			if with[s] {
				last = i
			}
		}
		// One that comes and goes, such as a server that often does not start, changed nothing.
		had, between := 0, last+1-first
		for _, s := range could[first : last+1] {
			had += int(flag(with[s]))
		}
		if had*2 < between || had < listedSessions {
			continue
		}
		isLong := func(gap int) bool {
			return gap >= listedSessions && math.Pow(float64(between-had+1)/float64(between+2), float64(gap)) < byGap
		}
		if isLong(first) && !f.switchedHere(&key, could[first-1].StartedAt, could[first].StartedAt, true) {
			moves = append(moves, move{ChangeAdded, key, could[first-1].StartedAt, could[first].StartedAt, where})
		}
		if after := last + 1; isLong(len(could)-after) && !f.switchedHere(&key, could[last].StartedAt, could[after].StartedAt, false) {
			moves = append(moves, move{ChangeRemoved, key, could[last].StartedAt, could[after].StartedAt, where})
		}
	}
	f.addMoves(moves)
}

// addMoves makes one change of the moves that can have been at the same moment, when a project had them both.
// Each can have been in other projects too, so the next session that shows it can be another one, but no session
// can tell them apart.
func (f *changeFinder) addMoves(moves []move) {
	slices.SortFunc(moves, func(a, b move) int { //nolint:gocritic // hugeParam: slices.SortFunc takes them by value.
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.key.agent, b.key.agent), a.at.Compare(b.at), cmp.Compare(a.key.kind, b.key.kind), cmp.Compare(a.key.name, b.key.name))
	})
	for len(moves) > 0 {
		first := moves[0] // Of its kind, a session showed it first.
		c, where := &Change{Kind: first.kind, Agent: first.key.agent, From: first.at, At: first.at}, maps.Clone(first.where)
		for last := -1; last != len(c.Names); { // Each can bring another project.
			last = len(c.Names)
			moves = slices.DeleteFunc(moves, func(m move) bool { //nolint:gocritic // hugeParam: slices.DeleteFunc takes it by value.
				isIt := m.kind == first.kind && m.key.agent == first.key.agent && m.from.Before(first.at) && sharesKey(m.where, where)
				if isIt {
					c.Names = append(c.Names, Changed{string(m.key.kind), m.key.name})
					maps.Copy(where, m.where)
				}
				return isIt
			})
		}
		slices.SortFunc(c.Names, func(a, b Changed) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name)) })
		projects := make([]Repository, 0, len(where))
		for _, id := range slices.Sorted(maps.Keys(where)) {
			projects = append(projects, where[id])
		}
		c.outside = !f.hadHere(c)
		f.add(c, projects)
	}
}

// switchedHere reports whether the user switched it off with Continua between two sessions, or back on,
// or said about that time that they did. That is a change of its own.
func (f *changeFinder) switchedHere(key *extensionOf, from, to time.Time, back bool) bool {
	if slices.ContainsFunc(f.said, func(s answerAbout) bool {
		return s.extensionOf == *key && s.isMade == back && s.at.After(from.Add(-s.within)) && s.at.Before(to.Add(s.within))
	}) {
		return true
	}
	return slices.ContainsFunc(f.switched, func(c SetupChange) bool {
		at := c.At
		if back {
			at = c.UndoneAt
		}
		isIt := c.Kind == string(key.kind) && c.Name == key.name || c.Kind == KindPlugin && agentsetup.IsOfPlugin(c.Name, key.kind, key.name)
		return c.Agent == key.agent && isIt && at.After(from) && at.Before(to)
	})
}

// models adds the days on which another model became the main one of an agent.
func (f *changeFinder) models(ctx context.Context) error {
	rows, err := f.db.q.ListAnswersByModel(ctx)
	if err != nil {
		return fmt.Errorf("count the answers of the models: %w", err)
	}
	type most struct {
		model   string
		answers int64
	}
	main := map[int64]most{}
	for _, row := range rows {
		if row.Answers > main[row.Session].answers {
			main[row.Session] = most{row.Name, row.Answers}
		}
	}
	for agent, all := range f.byAgent {
		sessions := slices.DeleteFunc(slices.Clone(all), func(s *Session) bool { return main[s.row.ID].model == "" })
		now := ""
		for i, s := range sessions {
			model, next := main[s.row.ID].model, sessions[i:min(i+modelSessions, len(sessions))]
			if model == now || len(next) < leastModelSessions {
				continue
			}
			with := 0
			for _, s := range next {
				with += int(flag(main[s.row.ID].model == model))
			}
			if float64(with) < modelShare*float64(len(next)) {
				continue
			}
			if now != "" {
				f.add(&Change{Kind: ChangeModel, Agent: agent, From: s.StartedAt, At: s.StartedAt, Names: []Changed{{"model", model}, {"model", now}}}, nil)
			}
			now = model
		}
	}
	return nil
}

var (
	ofHome = regexp.MustCompile(`^(?:/root|/(?:home|Users)/[^/]+)/\.(?:(claude|codex|agents|gemini|cursor|grok|pi)|config/(opencode))/(.+)$`)
	// A skill is in a folder of its own.
	ofSkill = regexp.MustCompile(`^skills/([^/]+)/SKILL\.md$`)
)

// instructions adds the edits that agents made in the files with instructions, and in skills. What
// the user wrote in an editor is not in any history.
func (f *changeFinder) instructions(ctx context.Context) error {
	rows, err := f.db.q.ListInstructionEdits(ctx)
	if err != nil {
		return fmt.Errorf("read the edits of the instructions: %w", err)
	}
	type place struct {
		agent      agentlog.Agent
		repository string
	}
	last := map[place]*Change{}
	var order []*Change
	projects := map[*Change][]Repository{}
	for _, row := range rows {
		s := f.byRow[row.Session]
		if s == nil || row.File == nil {
			continue
		}
		changed, agents, everywhere := instructionFile(*row.File, s)
		for _, agent := range agents {
			at, in := timeOf(row.StartedAt), place{agent, ""}
			if !everywhere {
				in.repository = s.Repository.ID
			}
			if !slices.ContainsFunc(f.byAgent[agent], func(s *Session) bool { return everywhere || s.Repository.ID == in.repository }) {
				continue // Nobody reads it there.
			}
			c := last[in]
			if c == nil || at.Sub(c.At) > sameWork || at.Sub(c.From) > togetherFor {
				c = &Change{Kind: ChangeInstructions, Agent: agent, From: at}
				if !everywhere {
					projects[c] = []Repository{s.Repository}
				}
				last[in], order = c, append(order, c)
			}
			c.At = at
			if changed.Kind == string(agentlog.Skill) { // That it is new in the lists is this change.
				f.said = append(f.said, answerAbout{extensionOf{agent, extensionKey{agentlog.Skill, changed.Name}}, at, true, writtenWithin})
			}
			if !slices.Contains(c.Names, changed) {
				c.Names = append(c.Names, changed)
			}
		}
	}
	for _, c := range order {
		in := projects[c]
		c.outside = in == nil && !f.hadHere(c)
		f.add(c, in)
	}
	unseen, err := f.db.q.ListUnseenEdits(ctx)
	if err != nil {
		return fmt.Errorf("read the edits without text: %w", err)
	}
	f.unseen = map[agentIn][]window{}
	for _, row := range unseen {
		if s := f.byRow[row.Session]; s != nil {
			in := agentIn{s.Agent, s.Repository.ID}
			f.unseen[in] = append(f.unseen[in], window{timeOf(row.FirstAt), timeOf(row.LastAt)})
		}
	}
	return nil
}

// readShared are the agents that read AGENTS.md and the skills in .agents.
var readShared = []agentlog.Agent{
	agentlog.Codex, agentlog.OpenCode, agentlog.Antigravity, agentlog.Pi, agentlog.Grok, agentlog.Cursor,
}

// instructionFile says for which agents a file has instructions, and whether they are for all their
// projects. It returns no agent for a file that only looks like one, such as an example deep in a
// repository.
func instructionFile(file string, s *Session) (changed Changed, agents []agentlog.Agent, everywhere bool) {
	file = strings.TrimSpace(file)
	if strings.ContainsAny(file, "\n\"'") {
		return Changed{}, nil, false
	}
	folder := ""
	switch home := ofHome.FindStringSubmatch(file); {
	case home != nil:
		folder, file, everywhere = home[1]+home[2], home[3], true
	case path.IsAbs(file):
		inside, ok := strings.CutPrefix(worktree.ReplaceAllString(file, ""), s.own.Path+"/")
		if !ok { // A worktree can be anywhere.
			inside, ok = strings.CutPrefix(file, s.folder+"/")
		}
		if s.own.Path == "" || s.folder == "" || !ok {
			return Changed{}, nil, false
		}
		file = inside
	}
	if folder == "pi" { // It has its own files in a folder below.
		file = strings.TrimPrefix(file, "agent/")
	}
	if folder == "" {
		file = strings.TrimPrefix(file, "./")
		if dot, inside, ok := strings.Cut(file, "/"); ok && slices.Contains([]string{".claude", ".codex", ".agents", ".gemini", ".opencode", ".cursor", ".grok", ".pi"}, dot) {
			folder, file = dot[1:], inside
		}
	}
	switch folder {
	case "claude":
		agents = []agentlog.Agent{agentlog.ClaudeCode}
	case "codex":
		agents = []agentlog.Agent{agentlog.Codex}
	case "agents":
		agents = readShared
	case "gemini":
		agents = []agentlog.Agent{agentlog.Antigravity}
	case "opencode", "cursor", "grok", "pi":
		agents = []agentlog.Agent{agentlog.Agent(folder)}
	}
	if skill := ofSkill.FindStringSubmatch(file); skill != nil && folder != "" {
		return Changed{string(agentlog.Skill), skill[1]}, agents, everywhere
	}
	switch file {
	case "CLAUDE.md":
		return Changed{"file", file}, []agentlog.Agent{agentlog.ClaudeCode}, everywhere
	case "GEMINI.md":
		return Changed{"file", file}, []agentlog.Agent{agentlog.Antigravity}, everywhere
	case "AGENTS.md":
		if agents == nil { // Claude Code reads it only when CLAUDE.md says so, which nobody knows here.
			agents = readShared
			if s.Agent == agentlog.ClaudeCode {
				agents = append(slices.Clone(readShared), s.Agent)
			}
		}
		return Changed{"file", file}, agents, everywhere
	default:
		return Changed{}, nil, false
	}
}
