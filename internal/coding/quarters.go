package coding

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// QuarterLength is how much time a row of the table activity has.
const QuarterLength = 15 * time.Minute

// Quarter is what a session and its subagents did in a quarter of an hour. Model is "" for what
// is no answer.
type Quarter struct {
	Session *Session
	At      time.Time
	Model   string
	Tokens  agentlog.Tokens
	Spent   Spent
}

// setActivity writes the rows of a session again, in the tables with a row for each quarter.
func (u *Update) setActivity(session int64) error {
	for _, write := range []func(context.Context, int64) error{
		u.q.DeleteActivity, u.q.AddActivity, u.q.AddStart,
		u.q.DeleteToolUses, u.q.AddToolUses, u.q.DeleteCommandUses, u.q.AddCommandUses,
	} {
		if err := write(u.ctx, session); err != nil {
			return err
		}
	}
	return nil
}

// quarters returns the first quarter of the period, and the first one after it.
func (f *Filter) quarters() (since, before int64) {
	since, before = math.MinInt64, math.MaxInt64
	if !f.From.IsZero() {
		since = f.From.UnixMicro() / QuarterLength.Microseconds()
	}
	if !f.To.IsZero() {
		before = (f.To.UnixMicro() + QuarterLength.Microseconds() - 1) / QuarterLength.Microseconds()
	}
	return since, before
}

// Quarters returns what the sessions that the filter picks did in its period, all of one session
// together and in the order of time. It reads a small table and no text, so it is fast for years
// too. Its sessions have no title, no branch and no name of their machine.
func (db *DB) Quarters(ctx context.Context, filter *Filter) ([]Quarter, error) {
	picked, err := db.pickAnyTime(ctx, filter)
	if err != nil {
		return nil, err
	}
	since, before := filter.quarters()
	rows, err := db.q.ListActivity(ctx, codingsqlite.ListActivityParams{Since: since, Before: before})
	if err != nil {
		return nil, fmt.Errorf("read what the sessions did: %w", err)
	}
	quarters := make([]Quarter, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		s := picked[row.Session]
		if s == nil {
			continue
		}
		quarters = append(quarters, Quarter{
			Session: s, At: timeOf(row.Quarter * QuarterLength.Microseconds()), Model: modelOf(row.Model),
			Tokens: agentlog.Tokens{
				Input: row.InputTokens, CacheWrite: row.CacheWriteTokens, CacheRead: row.CacheReadTokens, Output: row.OutputTokens,
			},
			Spent: Spent{Nanos: row.CostNanos, Unpriced: row.UnpricedAnswers},
		})
	}
	return quarters, nil
}

// noModel is what Claude Code writes as the model of a message that it made itself, such as one
// about an error of the API.
const noModel = "<synthetic>"

// modelOf returns the model of an answer, or "" when no model made it.
func modelOf(name string) string {
	if name == noModel {
		return ""
	}
	return name
}

// FirstUses says when each model first answered in the projects of the filter, with its agents and
// on its machines. The period does not count, so a model of last year is not new.
func (db *DB) FirstUses(ctx context.Context, filter *Filter) (map[string]time.Time, error) {
	picked, err := db.pickAnyTime(ctx, filter)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListFirstUses(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the first uses of the models: %w", err)
	}
	uses := map[string]time.Time{}
	for _, row := range rows {
		if modelOf(row.Model) == "" {
			continue
		}
		if first, ok := uses[row.Model]; picked[row.Session] != nil && (!ok || timeOf(row.FirstAt).Before(first)) {
			uses[row.Model] = timeOf(row.FirstAt)
		}
	}
	return uses, nil
}

// pickAnyTime returns the sessions that the filter picks when its period does not count.
func (db *DB) pickAnyTime(ctx context.Context, filter *Filter) (map[int64]*Session, error) {
	rows, err := db.q.ListSessionTotals(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the totals of the sessions: %w", err)
	}
	all, now := make([]*Session, len(rows)), time.Now()
	for i := range rows {
		row := &rows[i].Session
		all[i] = &Session{
			ID: row.PublicID, Agent: agentlog.Agent(row.Agent), Machine: Machine{ID: deref(row.Machine)},
			Repository: repositoryOf(rows[i].ProjectID, rows[i].ProjectName, rows[i].ProjectPath, rows[i].ProjectTemporary, rows[i].FolderName, rows[i].FolderPath),
			Live:       isLive(row.LastActivityAt, now), row: row,
		}
	}
	if err := db.nameProjects(ctx, all); err != nil {
		return nil, err
	}
	picked := make(map[int64]*Session, len(rows))
	for _, s := range all {
		if filter.hasProject(s) && filter.hasAgent(s) && filter.hasMachine(s) {
			picked[s.row.ID] = s
		}
	}
	return picked, nil
}
