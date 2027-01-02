package journal

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/enginesqlite"
	"github.com/aryanvijaywargia/continua/internal/engine/proc"
)

// quietAfter is how long after its last call an open run without a known agent becomes inactive, while
// nobody knows which agents are connected. A connection that is silent as long starts a new run.
const quietAfter = 10 * time.Minute

// Connected returns the executors that hold an attachment. known is false for a process that does not
// know all of them: it does not own the engine, or just started and the agents come back.
type Connected func() (executorIDs []string, known bool)

// SetConnected tells the journal which agents are connected, for the status of the open runs. Call it
// before the first read. Without it the journal knows of none.
func (s *Store) SetConnected(connected Connected) { s.connected = connected }

// activeRuns are the runs that have an agent.
type activeRuns struct {
	// runs has their ids, one after the other.
	runs string
	// quietSince is the last call, in microseconds, up to which another open run is inactive.
	quietSince int64
}

// activeRuns finds the runs with a connected agent: a connected executor has the run, or runs a call of
// it, or the process of its `continua run` goes on. An executor that went on to a new run does not keep
// the old one active.
func (s *Store) activeRuns(ctx context.Context, r reader, now time.Time) (activeRuns, error) {
	var executors []string
	known := false
	if s.connected != nil {
		executors, known = s.connected()
	}
	runs, err := r.q.ListRunsOfExecutors(ctx, executors)
	if err != nil {
		return activeRuns{}, fmt.Errorf("list the runs of the connected executors: %w", err)
	}
	var ids strings.Builder
	for _, id := range runs {
		ids.WriteString(id.String() + " ")
	}
	processes, err := r.q.ListOpenProcessRuns(ctx)
	if err != nil {
		return activeRuns{}, fmt.Errorf("list the runs of a process: %w", err)
	}
	for _, p := range processes {
		if !proc.Gone(int(*p.ProcessPid), *p.ProcessStartTime) {
			ids.WriteString(p.ID.String() + " ")
		}
	}
	if !known {
		return activeRuns{runs: ids.String(), quietSince: now.Add(-quietAfter).UnixMicro()}, nil
	}
	// A step of an executor that is gone does not stay running.
	running, err := r.q.ListRunsWithARunningStep(ctx)
	if err != nil {
		return activeRuns{}, fmt.Errorf("list the runs with a running step: %w", err)
	}
	for _, id := range running {
		ids.WriteString(id.String() + " ")
	}
	return activeRuns{runs: ids.String(), quietSince: now.UnixMicro()}, nil
}

// statuses returns the status of each of the runs, as a person reads it.
func (a activeRuns) statuses(ctx context.Context, r reader, now time.Time, ids []uuid.UUID) (map[uuid.UUID]RunStatus, error) {
	rows, err := r.q.ListRunStatuses(ctx, enginesqlite.ListRunStatusesParams{
		Now: now.UnixMicro(), QuietSince: a.quietSince, ActiveRuns: a.runs, RunIds: ids,
	})
	if err != nil {
		return nil, fmt.Errorf("list the statuses of %d runs: %w", len(ids), err)
	}
	statuses := make(map[uuid.UUID]RunStatus, len(rows))
	for _, row := range rows {
		statuses[row.ID] = RunStatus(row.Status)
	}
	return statuses, nil
}

// RunStatuses returns the status of each of the runs that the journal has, as ListRuns does.
func (s *Store) RunStatuses(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]RunStatus, error) {
	now := time.Now()
	return read(ctx, s, nil, func(r reader) (map[uuid.UUID]RunStatus, error) {
		active, err := s.activeRuns(ctx, r, now)
		if err != nil {
			return nil, err
		}
		return active.statuses(ctx, r, now, ids)
	})
}
