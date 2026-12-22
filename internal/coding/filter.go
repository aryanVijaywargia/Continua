package coding

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// NoProject stands in a Filter for the sessions without a project.
const NoProject = "none"

// Filter picks sessions, in the same way for every list and every number. An empty field picks
// all.
type Filter struct {
	// Projects has ids of repositories, or NoProject.
	Projects []string
	Agents   []agentlog.Agent
	Machines []string
	// From is the first moment of the period, and To the first one after it. A session is in the
	// period when it started in it, or one of its own steps did.
	From, To time.Time
}

func (f *Filter) hasProject(s *Session) bool {
	return len(f.Projects) == 0 || slices.Contains(f.Projects, cmp.Or(s.Repository.ID, NoProject))
}

func (f *Filter) hasAgent(s *Session) bool {
	return len(f.Agents) == 0 || slices.Contains(f.Agents, s.Agent)
}

func (f *Filter) hasMachine(s *Session) bool {
	return len(f.Machines) == 0 || slices.Contains(f.Machines, s.Machine.ID)
}

func (f *Filter) covers(at time.Time) bool {
	return !at.Before(f.From) && (f.To.IsZero() || at.Before(f.To))
}

// period returns From and To as the store has times.
func (f *Filter) period() (from, to int64) {
	from, to = math.MinInt64, math.MaxInt64
	if !f.From.IsZero() {
		from = f.From.UnixMicro()
	}
	if !f.To.IsZero() {
		to = f.To.UnixMicro()
	}
	return from, to
}

// pick returns the sessions that the filter picks, by their row.
func (db *DB) pick(ctx context.Context, all []Session, f *Filter) (map[int64]*Session, error) {
	inPeriod, err := db.inPeriod(ctx, all, f)
	if err != nil {
		return nil, err
	}
	picked := map[int64]*Session{}
	for i := range all {
		if s := &all[i]; inPeriod[s.row.ID] && f.hasProject(s) && f.hasAgent(s) && f.hasMachine(s) {
			picked[s.row.ID] = s
		}
	}
	return picked, nil
}

// inPeriod says which sessions have a step in the period. Only for one that is on both sides of
// it, or that ended in it, the steps have to be read.
func (db *DB) inPeriod(ctx context.Context, all []Session, f *Filter) (map[int64]bool, error) {
	in := make(map[int64]bool, len(all))
	var unsure []int64
	for i := range all {
		s := &all[i]
		switch {
		case f.covers(s.StartedAt):
			in[s.row.ID] = true
		case s.StartedAt.Before(f.From) && !s.LastActivity.Before(f.From):
			unsure = append(unsure, s.row.ID)
		}
	}
	from, to := f.period()
	for ids := range slices.Chunk(unsure, maxIDs) {
		active, err := db.q.ListActiveSessions(ctx, codingsqlite.ListActiveSessionsParams{Since: from, Before: to, Sessions: ids})
		if err != nil {
			return nil, fmt.Errorf("look for the sessions of a period: %w", err)
		}
		for _, id := range active {
			in[id] = true
		}
	}
	return in, nil
}

// maxIDs is how many ids one query takes: SQLite has a limit.
const maxIDs = 10_000
