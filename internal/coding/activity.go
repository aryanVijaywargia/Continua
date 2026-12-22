package coding

import (
	"context"
	"fmt"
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
	// FirstUse says when each model first answered in the projects of the filter, with its agents
	// and on its machines. The period does not count, so a model of last year is not new.
	FirstUse map[string]time.Time
}

// Slot is what a session did in a quarter of an hour. Model is "" for what is no answer.
type Slot struct {
	Session *Session
	At      time.Time
	Model   string
	Tokens  agentlog.Tokens
	Spent   Spent
}

// Span is a time in which the main agent of a session worked on a request. It is cut at the
// ends of the period.
type Span struct {
	Session  *Session
	From, To time.Time
}

const quarter = 15 * time.Minute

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
	activity := &Activity{FirstUse: map[string]time.Time{}}
	anyTime := map[int64]bool{}
	for i := range all {
		s := &all[i]
		anyTime[s.row.ID] = filter.hasProject(s) && filter.hasAgent(s) && filter.hasMachine(s)
		if picked[s.row.ID] != nil {
			activity.Sessions = append(activity.Sessions, s)
		}
	}
	from, to := filter.period()
	slots, err := db.q.SumActivity(ctx, codingsqlite.SumActivityParams{Since: from, Before: to})
	if err != nil {
		return nil, fmt.Errorf("sum up the steps: %w", err)
	}
	for i := range slots {
		row := &slots[i]
		if s := picked[row.Session]; s != nil {
			activity.Slots = append(activity.Slots, Slot{
				Session: s, At: timeOf(row.Quarter * quarter.Microseconds()), Model: row.Model,
				Tokens: agentlog.Tokens{
					Input: row.InputTokens, CacheWrite: row.CacheWriteTokens, CacheRead: row.CacheReadTokens, Output: row.OutputTokens,
				},
				Spent: Spent{Nanos: row.CostNanos, Unpriced: row.UnpricedAnswers},
			})
		}
	}
	spans, err := db.q.ListRequestSpans(ctx, codingsqlite.ListRequestSpansParams{Since: from, Before: to})
	if err != nil {
		return nil, fmt.Errorf("read the times of the requests: %w", err)
	}
	for _, row := range spans {
		if s := picked[row.Session]; s != nil {
			activity.Spans = append(activity.Spans, Span{Session: s, From: timeOf(max(from, row.StartedAt)), To: timeOf(min(to, row.EndedAt))})
		}
	}
	models, err := db.q.ListFirstModelUses(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the first uses of the models: %w", err)
	}
	for _, row := range models {
		if first, ok := activity.FirstUse[row.Name]; anyTime[row.Session] && (!ok || timeOf(row.FirstAt).Before(first)) {
			activity.FirstUse[row.Name] = timeOf(row.FirstAt)
		}
	}
	return activity, nil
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
	case kind == UnmarkedFailures:
		return int(s.row.UnmarkedFailures)
	case kind == BlockedCalls:
		return int(s.row.BlockedCalls)
	default:
		return 1
	}
}

// Limits is what the file cannot say.
type Limits struct {
	Settings
	// Oldest and ReadUpTo are the times of the first and the last step, or zero.
	Oldest, ReadUpTo time.Time
	// SkippedLines is how many lines of the histories are not valid.
	SkippedLines int64
}

// Limits reads what the file cannot say.
func (db *DB) Limits(ctx context.Context) (*Limits, error) {
	settings, err := db.Settings(ctx)
	if err != nil {
		return nil, err
	}
	row, err := db.q.ReadLimits(ctx)
	if err != nil {
		return nil, fmt.Errorf("read how far the histories are read: %w", err)
	}
	limits := &Limits{Settings: settings, SkippedLines: row.SkippedLines}
	if row.LastAt != 0 {
		limits.Oldest, limits.ReadUpTo = timeOf(row.FirstAt), timeOf(row.LastAt)
	}
	return limits, nil
}
