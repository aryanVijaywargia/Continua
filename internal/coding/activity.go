package coding

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// Activity is what the picked sessions did in the period of a filter.
type Activity struct {
	// Sessions are those that the filter picks, without their models and facts.
	Sessions []*Session
	Slots    []Slot
	Spans    []Span
}

// Slot is what a session did in a minute, from the first step in it. Model is "" for what is no
// answer.
type Slot struct {
	Session *Session
	At      time.Time
	Model   string
	Tokens  agentlog.Tokens
	Spent   Spent
}

// Span is a time in which the main agent of a session worked on a request, as Session.Length
// counts it. It is cut at the ends of the period.
type Span struct {
	Session  *Session
	From, To time.Time
}

// Activity reads what the sessions that the filter picks did in its period.
func (db *DB) Activity(ctx context.Context, filter *Filter) (*Activity, error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	picked, err := db.pick(ctx, all, filter)
	if err != nil {
		return nil, err
	}
	activity := &Activity{}
	for i := range all {
		if s := &all[i]; picked[s.row.ID] != nil {
			activity.Sessions = append(activity.Sessions, s)
		}
	}
	from, to := filter.period()
	requests, err := db.q.ListRequestSpans(ctx, codingsqlite.ListRequestSpansParams{Since: from, Before: to})
	if err != nil {
		return nil, fmt.Errorf("read the times of the requests: %w", err)
	}
	params := codingsqlite.SumActivityParams{PeriodFrom: from, PeriodTo: to, Since: from, Before: to, LongestUs: longestStep.Microseconds()}
	asked, did := map[int64][]span{}, map[int64][]span{}
	for _, row := range requests {
		if picked[row.Session] != nil {
			asked[row.Session] = append(asked[row.Session], span{row.StartedAt, row.EndedAt})
			// A step from before the request can still run in it.
			params.Since = min(params.Since, max(0, row.StartedAt-maxCall.Microseconds()))
			params.Before = max(params.Before, row.EndedAt)
		}
	}
	rows, err := inParts(ctx, "steps", slices.Sorted(maps.Keys(picked)), func(ctx context.Context, part []int64) ([]codingsqlite.SumActivityRow, error) {
		params := params
		params.Sessions = part
		return db.q.SumActivity(ctx, params)
	})
	if err != nil {
		return nil, err
	}
	for i := range rows {
		row := &rows[i]
		s := picked[row.Session]
		if s == nil {
			continue
		}
		did[row.Session] = append(did[row.Session], span{row.StartedAt, row.EndedAt})
		if row.InPeriod == 1 {
			activity.Slots = append(activity.Slots, Slot{
				Session: s, At: timeOf(row.StartedAt), Model: row.Model,
				Tokens: agentlog.Tokens{
					Input: row.InputTokens, CacheWrite: row.CacheWriteTokens, CacheRead: row.CacheReadTokens, Output: row.OutputTokens,
				},
				Spent: Spent{Nanos: row.CostNanos, Unpriced: row.UnpricedAnswers},
			})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(asked)) {
		for _, work := range workIn(asked[id], did[id]) {
			if work.from < to && work.to > from {
				activity.Spans = append(activity.Spans, Span{Session: picked[id], From: timeOf(max(from, work.from)), To: timeOf(min(to, work.to))})
			}
		}
	}
	return activity, nil
}

// FirstUses says when each model first answered in the projects of the filter, with its agents and
// on its machines. The period does not count, so a model of last year is not new.
func (db *DB) FirstUses(ctx context.Context, filter *Filter) (map[string]time.Time, error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	var sessions []int64
	for i := range all {
		if s := &all[i]; filter.hasProject(s) && filter.hasAgent(s) && filter.hasMachine(s) {
			sessions = append(sessions, s.row.ID)
		}
	}
	models, err := inParts(ctx, "first uses of the models", sessions, db.q.ListFirstModelUses)
	if err != nil {
		return nil, err
	}
	first := map[string]time.Time{}
	for _, row := range models {
		if at, ok := first[row.Name]; !ok || timeOf(row.FirstAt).Before(at) {
			first[row.Name] = timeOf(row.FirstAt)
		}
	}
	return first, nil
}

// Count is how many sessions a filter picks, and how many of them have a problem.
type Count struct {
	Sessions, WithProblems int
}

// Counts counts the sessions of each filter.
func (db *DB) Counts(ctx context.Context, filters []Filter) ([]Count, error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	counts := make([]Count, len(filters))
	for i := range filters {
		picked, err := db.pick(ctx, all, &filters[i])
		if err != nil {
			return nil, err
		}
		counts[i].Sessions = len(picked)
		for _, s := range picked {
			counts[i].WithProblems += int(flag(s.HasProblem()))
		}
	}
	return counts, nil
}

// ProblemKinds returns the facts that make a session one with a problem.
func ProblemKinds() []FactKind { return slices.Clone(problemFacts) }

// Times returns how often a session has one of ProblemKinds, or 0 when that is no fact of it.
func (s *Session) Times(kind FactKind) int {
	switch {
	case !s.has(kind):
		return 0
	case kind == FailedAgain:
		return int(s.row.FailedAgain)
	case kind == SaidPassed:
		return int(s.row.SaidWrongly)
	case kind == UnmarkedFailures:
		return int(s.row.UnmarkedFailures)
	case kind == BlockedCalls:
		return int(s.row.BlockedCalls)
	default:
		return 1
	}
}

// OnlyInherited reports whether every step of the session is a copy that counts in another one.
func (s *Session) OnlyInherited() bool { return s.Steps == 0 && s.row.InheritedSteps > 0 }

// Limits is what the file cannot say.
type Limits struct {
	Settings
	// ReadUpTo is the time of the newest step in the file, or zero.
	ReadUpTo time.Time
	// Oldest is the time of the first step of the sessions that the filter picks, or zero.
	Oldest time.Time
	// SkippedLines is how many lines of the histories of these sessions are not valid.
	SkippedLines int64
}

// Limits reads what the file cannot say about the projects, agents and machines of a filter. The
// period makes no difference.
func (db *DB) Limits(ctx context.Context, filter *Filter) (*Limits, error) {
	settings, err := db.Settings(ctx)
	if err != nil {
		return nil, err
	}
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	ever := *filter
	ever.From, ever.To = time.Time{}, time.Time{}
	picked, err := db.pick(ctx, all, &ever)
	if err != nil {
		return nil, err
	}
	skipped, err := db.q.ListSkippedLines(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which lines are not valid: %w", err)
	}
	limits := &Limits{Settings: settings}
	for i := range all {
		s := &all[i]
		if s.LastActivity.After(limits.ReadUpTo) {
			limits.ReadUpTo = s.LastActivity
		}
		if picked[s.row.ID] != nil && s.row.StartedAt != nil && (limits.Oldest.IsZero() || s.StartedAt.Before(limits.Oldest)) {
			limits.Oldest = s.StartedAt
		}
	}
	for _, row := range skipped {
		if picked[row.Session] != nil {
			limits.SkippedLines += row.Lines
		}
	}
	return limits, nil
}
