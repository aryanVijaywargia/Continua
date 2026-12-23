package answers

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
)

const (
	topClaims = 5
	// weeks is how many weeks an overview compares.
	weeks = 4
	week  = 7 * 24 * time.Hour
)

// Totals is what some sessions add up to. A session has a problem as Session.HasProblem says.
type Totals struct {
	Sessions, WithProblems int
	// WithoutResults is how many of the sessions are of an agent that keeps no results, so that a problem in
	// them is not known.
	WithoutResults int
	// Active is how long the main agents worked.
	Active time.Duration
	Tokens agentlog.Tokens
	Spent  coding.Spent
}

// Part is the part of the totals of one agent, project, model or day. The key of its kind is
// set. A session is in the part of each day on which it did something, and of each model that
// answered in it, so these parts can have more sessions than the total.
type Part struct {
	Agent      agentlog.Agent
	Repository coding.Repository
	Model      string
	// Day is the start of a day in the time zone of the server.
	Day time.Time
	// FirstSeen is when the model first answered, also before the period. It is only there for
	// a model, and such a part has no Active.
	FirstSeen time.Time
	Totals
	// Last counts the sessions with their last day of the period here. It is only there for a
	// day, and each session is in one of them, so weeks and months can be added up from it.
	Last coding.Count
}

// ProblemCount is one kind of problem.
type ProblemCount struct {
	Kind            coding.FactKind
	Sessions, Times int
}

// Week has the sessions of seven days.
type Week struct {
	From, To time.Time
	coding.Count
	// NewModels are those that first answered in the week, the first one first.
	NewModels []ModelUse
}

// ModelUse is a model with the time of its first answer.
type ModelUse struct {
	Model   string
	FirstAt time.Time
}

// Past is the same hours of the days before a period.
type Past struct {
	From, To time.Time
	Totals
}

// Overview is the short answer to what the agents did, what went wrong and what it cost.
type Overview struct {
	Total                              Totals
	ByAgent, ByProject, ByModel, ByDay []Part
	Problems                           []ProblemCount
	// For says what the tokens were for.
	For coding.Spending
	// WithoutTokens is how many sessions have no token count, so the sum is too low.
	WithoutTokens int
	// Previous has the period before, or is nil: the period has no start, or nothing is that old.
	Previous *Past
	// Weeks ends with the week before the end of the period, or before now.
	Weeks []Week
	// Claims has the first ones, as Grouped returns them, and ClaimTotal counts all of these.
	Claims     []Claim
	ClaimTotal int
	// NotCovered says in sentences what the numbers leave out.
	NotCovered []string
	// ReadUpTo is the time of the newest step in the file, or zero.
	ReadUpTo time.Time
}

// Summarize answers for the sessions that the filter picks.
func Summarize(ctx context.Context, db *coding.DB, setup *SetupScope, filter *coding.Filter) (*Overview, error) {
	var overview *Overview
	var claims []Claim
	var reads errgroup.Group
	reads.Go(func() (err error) {
		overview, err = Count(ctx, db, filter)
		return err
	})
	reads.Go(func() (err error) {
		claims, err = Claims(ctx, db, setup, filter)
		return err
	})
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	claims = Grouped(claims)
	overview.Claims, overview.ClaimTotal = claims[:min(topClaims, len(claims))], len(claims)
	return overview, nil
}

// Count is Summarize without the claims, which can take much longer.
func Count(ctx context.Context, db *coding.DB, filter *coding.Filter) (*Overview, error) {
	now := time.Now()
	var activity, before *coding.Activity
	var firstUse map[string]time.Time
	var counts []coding.Count
	var limits *coding.Limits
	past, last := pastOf(filter, now), weeksOf(filter, now)
	var reads errgroup.Group
	reads.Go(func() (err error) {
		activity, err = db.Activity(ctx, filter)
		return err
	})
	reads.Go(func() (err error) {
		firstUse, err = db.FirstUses(ctx, filter)
		return err
	})
	reads.Go(func() (err error) {
		if past != nil {
			before, err = db.Activity(ctx, past)
		}
		return err
	})
	reads.Go(func() (err error) {
		counts, err = db.Counts(ctx, last)
		return err
	})
	reads.Go(func() (err error) {
		limits, err = db.Limits(ctx, filter)
		return err
	})
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	overview := &Overview{Total: totalsOf(activity)}
	for i := range activity.Slots {
		overview.For = overview.For.Add(&activity.Slots[i].For)
	}
	overview.addParts(activity, firstUse)
	overview.addProblems(activity)
	if before != nil && len(before.Sessions) > 0 {
		overview.Previous = &Past{From: past.From, To: past.To, Totals: totalsOf(before)}
	}
	overview.addWeeks(last, counts, firstUse)
	overview.addLimits(limits, activity, now)
	return overview, nil
}

func (o *Overview) addProblems(activity *coding.Activity) {
	for _, kind := range coding.ProblemKinds() {
		problem := ProblemCount{Kind: kind}
		for _, s := range activity.Sessions {
			if n := s.Times(kind); n > 0 {
				problem.Sessions++
				problem.Times += n
			}
		}
		if problem.Sessions > 0 {
			o.Problems = append(o.Problems, problem)
		}
	}
}

func totalsOf(activity *coding.Activity) Totals {
	total := Totals{Sessions: len(activity.Sessions)}
	for _, s := range activity.Sessions {
		if s.HasProblem() {
			total.WithProblems++
		}
		if !s.Agent.KeepsResults() {
			total.WithoutResults++
		}
	}
	for i := range activity.Slots {
		total.Tokens = total.Tokens.Add(activity.Slots[i].Tokens)
		total.Spent = total.Spent.Add(activity.Slots[i].Spent)
	}
	for _, span := range activity.Spans {
		total.Active += span.To.Sub(span.From)
	}
	return total
}

// parts adds up the parts of one kind.
type parts[K comparable] struct {
	byKey map[K]*Part
	seen  map[K]map[*coding.Session]bool
}

func newParts[K comparable]() *parts[K] {
	return &parts[K]{byKey: map[K]*Part{}, seen: map[K]map[*coding.Session]bool{}}
}

// of returns the part of a key, with this session counted in it.
func (p *parts[K]) of(key K, s *coding.Session) *Part {
	if p.byKey[key] == nil {
		p.byKey[key], p.seen[key] = &Part{}, map[*coding.Session]bool{}
	}
	part := p.byKey[key]
	if !p.seen[key][s] {
		p.seen[key][s] = true
		part.Sessions++
		if s.HasProblem() {
			part.WithProblems++
		}
		if !s.Agent.KeepsResults() {
			part.WithoutResults++
		}
	}
	return part
}

func (p *parts[K]) list(set func(K, *Part), order func(a, b *Part) int) []Part {
	list := make([]Part, 0, len(p.byKey))
	for key, part := range p.byKey {
		set(key, part)
		list = append(list, *part)
	}
	slices.SortFunc(list, func(a, b Part) int { return order(&a, &b) })
	return list
}

func (o *Overview) addParts(activity *coding.Activity, firstUse map[string]time.Time) {
	agents, projects, models, days := newParts[agentlog.Agent](), newParts[coding.Repository](), newParts[string](), newParts[time.Time]()
	for _, s := range activity.Sessions {
		agents.of(s.Agent, s)
		projects.of(s.Repository, s)
	}
	for i := range activity.Slots {
		slot := &activity.Slots[i]
		all := []*Part{agents.of(slot.Session.Agent, slot.Session), projects.of(slot.Session.Repository, slot.Session), days.of(startOfDay(slot.At.Local()), slot.Session)}
		if slot.Model != "" {
			all = append(all, models.of(slot.Model, slot.Session))
		}
		for _, part := range all {
			part.Tokens, part.Spent = part.Tokens.Add(slot.Tokens), part.Spent.Add(slot.Spent)
		}
	}
	for _, span := range activity.Spans {
		took := span.To.Sub(span.From)
		agents.of(span.Session.Agent, span.Session).Active += took
		projects.of(span.Session.Repository, span.Session).Active += took
		eachDay(span.From.Local(), span.To, func(day time.Time, took time.Duration) { days.of(day, span.Session).Active += took })
	}
	lastDay := map[*coding.Session]time.Time{}
	for day, seen := range days.seen {
		for s := range seen {
			if day.After(lastDay[s]) {
				lastDay[s] = day
			}
		}
	}
	for s, day := range lastDay {
		part := days.byKey[day]
		part.Last.Sessions++
		if s.HasProblem() {
			part.Last.WithProblems++
		}
	}
	bySessions := func(a, b *Part) int {
		return cmp.Or(cmp.Compare(b.Sessions, a.Sessions), cmp.Compare(a.Agent, b.Agent),
			cmp.Compare(a.Repository.Name, b.Repository.Name), cmp.Compare(a.Repository.ID, b.Repository.ID), cmp.Compare(a.Model, b.Model))
	}
	o.ByAgent = agents.list(func(key agentlog.Agent, part *Part) { part.Agent = key }, bySessions)
	o.ByProject = projects.list(func(key coding.Repository, part *Part) { part.Repository = key }, bySessions)
	o.ByModel = models.list(func(key string, part *Part) { part.Model, part.FirstSeen = key, firstUse[key] }, bySessions)
	o.ByDay = days.list(func(key time.Time, part *Part) { part.Day = key }, func(a, b *Part) int { return a.Day.Compare(b.Day) })
}

// eachDay cuts a time at each midnight of the zone of from.
func eachDay(from, to time.Time, add func(day time.Time, took time.Duration)) {
	for from.Before(to) {
		year, month, day := from.Date()
		end := earlier(midnight(year, month, day+1, from.Location()), to)
		add(startOfDay(from), end.Sub(from))
		from = end
	}
}

func startOfDay(at time.Time) time.Time {
	year, month, day := at.Date()
	return midnight(year, month, day, at.Location())
}

// midnight returns the first moment of a day. In a zone where the clock skips midnight,
// time.Date can return 23:00 of the day before.
func midnight(year int, month time.Month, day int, zone *time.Location) time.Time {
	at := time.Date(year, month, day, 0, 0, 0, 0, zone)
	if at.Day() != time.Date(year, month, day, 12, 0, 0, 0, zone).Day() {
		at = at.Add(time.Hour)
	}
	return at
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// daysBefore moves a period back by as few whole days as it needs to be over when it started. So
// the morning of today is compared with the morning of yesterday, and not with the night.
func daysBefore(from, to time.Time) (earlierFrom, earlierTo time.Time) {
	from, to = from.Local(), to.Local()
	days := max(1, int(to.Sub(from)/(24*time.Hour)))
	for to.AddDate(0, 0, -days).After(from) {
		days++
	}
	return from.AddDate(0, 0, -days), to.AddDate(0, 0, -days)
}

// endOf is the end of the period of a filter, or now.
func endOf(filter *coding.Filter, now time.Time) time.Time {
	if filter.To.IsZero() {
		return now
	}
	return earlier(filter.To, now)
}

// pastOf returns the filter for the period before, or nil when the period has no start.
func pastOf(filter *coding.Filter, now time.Time) *coding.Filter {
	end := endOf(filter, now)
	if filter.From.IsZero() || !filter.From.Before(end) {
		return nil
	}
	past := *filter
	past.From, past.To = daysBefore(filter.From, end)
	return &past
}

// weeksOf returns a filter for each of the last weeks.
func weeksOf(filter *coding.Filter, now time.Time) []coding.Filter {
	end, filters := endOf(filter, now), make([]coding.Filter, weeks)
	for i := range filters {
		filters[i] = *filter
		filters[i].From, filters[i].To = end.Add(-time.Duration(weeks-i)*week), end.Add(-time.Duration(weeks-i-1)*week)
	}
	return filters
}

func (o *Overview) addWeeks(filters []coding.Filter, counts []coding.Count, firstUse map[string]time.Time) {
	for i, count := range counts {
		w := Week{From: filters[i].From, To: filters[i].To, Count: count}
		w.NewModels = newModels(firstUse, w.From, w.To)
		o.Weeks = append(o.Weeks, w)
	}
}

// newModels returns the models that first answered in a time, the first one first.
func newModels(firstUse map[string]time.Time, from, to time.Time) (found []ModelUse) {
	for model, at := range firstUse {
		if model != agentlog.UnknownModel && !at.Before(from) && at.Before(to) {
			found = append(found, ModelUse{model, at})
		}
	}
	sortUses(found)
	return found
}

// addLimits says what the numbers do not have.
func (o *Overview) addLimits(limits *coding.Limits, activity *coding.Activity, now time.Time) {
	live := 0
	for _, s := range activity.Sessions {
		if s.Tokens == (agentlog.Tokens{}) && !s.OnlyInherited() {
			o.WithoutTokens++
		}
		if s.Live {
			live++
		}
	}
	o.ReadUpTo = limits.ReadUpTo
	say := func(when bool, format string, args ...any) {
		if when {
			o.NotCovered = append(o.NotCovered, fmt.Sprintf(format, args...))
		}
	}
	say(o.Total.WithoutResults > 0, "%s: the agent keeps no results, so a problem in them is not known.", counted(o.Total.WithoutResults, "session"))
	say(o.WithoutTokens > 0, "%s: the history has no token counts.", counted(o.WithoutTokens, "session"))
	whose := "its"
	if live > 1 {
		whose = "their"
	}
	say(live > 0, "%s: still running, so %s numbers can change.", counted(live, "session"), whose)
	say(limits.HideText, "The text is hidden, so nothing is said about commands and requests.")
	say(!limits.HideText && limits.KeepTextDays > 0 && now.Sub(limits.Oldest) > time.Duration(limits.KeepTextDays)*24*time.Hour,
		"The text of steps older than %d days is deleted, so what is said about commands and requests is newer than that.", limits.KeepTextDays)
	say(limits.SkippedLines > 0, "%s of the histories could not be read.", counted(int(limits.SkippedLines), "line"))
}
