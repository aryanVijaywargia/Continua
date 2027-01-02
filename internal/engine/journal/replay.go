package journal

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/enginesqlite"
)

// ReplaySet is the recorded steps that a replay run serves (#590): the steps of its source
// run up to ThroughSeq. A step of the set is consumed once a step of the replay run has it as
// its SourceSeq.
type ReplaySet struct {
	// RunID is the replay run.
	RunID       uuid.UUID
	SourceRunID uuid.UUID
	ThroughSeq  int64
	// Overridden has the seqs of the steps whose output the fork replaced.
	Overridden []int64
}

// ReplaySet returns the replay set of r. replaying is false for a live run, and for a replay
// run that went live (ReplayReleased). A replay run whose source run was deleted is replaying
// with a nil set: what it would replay is not known.
func (r *Run) ReplaySet() (set *ReplaySet, replaying bool) {
	if r.Mode != RunModeReplay || r.ReplayReleased {
		return nil, false
	}
	if r.SourceRunID == nil {
		return nil, true
	}
	set = &ReplaySet{RunID: r.ID, SourceRunID: *r.SourceRunID, ThroughSeq: math.MaxInt64}
	if r.ReplayThroughSeq != nil {
		set.ThroughSeq = *r.ReplayThroughSeq
	}
	for i := range r.Overrides {
		set.Overridden = append(set.Overridden, r.Overrides[i].Seq)
	}
	return set, true
}

// ReplayHit returns the oldest step of the set with an outcome for the call: the same tool or
// step name, and the same arguments, that no step of the replay run consumed. It returns
// ErrNotFound when there is none.
func (r reader) ReplayHit(ctx context.Context, set *ReplaySet, c *PassCall) (Step, error) {
	row, err := r.q.GetReplayHit(ctx, enginesqlite.GetReplayHitParams{
		SourceRunID: set.SourceRunID, ThroughSeq: set.ThroughSeq, Server: c.Server, Tool: c.Tool,
		ArgsHash: &c.ArgsHash, StepName: c.StepName, Kind: string(c.Kind), RunID: set.RunID,
		Overridden: set.Overridden,
	})
	if err != nil {
		return Step{}, rowErr(err, fmt.Sprintf("recorded step %q of run %s", c.Key, set.SourceRunID))
	}
	return stepFromRow(&row)
}

// Repeats reports whether the write c is equal to one of the set that ran, may have run or can still
// run, and that no step of the replay run consumed.
func (r reader) Repeats(ctx context.Context, set *ReplaySet, c *PassCall) (bool, error) {
	n, err := r.q.CountReplayedWrites(ctx, enginesqlite.CountReplayedWritesParams{
		SourceRunID: set.SourceRunID, ThroughSeq: set.ThroughSeq, Server: c.Server, Tool: c.Tool,
		ArgsHash: &c.ArgsHash, StepName: c.StepName, Kind: string(c.Kind), RunID: set.RunID,
	})
	if err != nil {
		return false, fmt.Errorf("find the write %q in run %s: %w", c.Key, set.SourceRunID, err)
	}
	return n > 0, nil
}

// ReplayCandidates returns the seqs of the first steps of the set, at most limit, that the
// call can use in place of its own result: of the same tool or step name, with any
// arguments, and not consumed.
func (r reader) ReplayCandidates(ctx context.Context, set *ReplaySet, c *PassCall, limit int64) ([]int64, error) {
	seqs, err := r.q.ListReplayCandidates(ctx, enginesqlite.ListReplayCandidatesParams{
		SourceRunID: set.SourceRunID, ThroughSeq: set.ThroughSeq, Server: c.Server, Tool: c.Tool,
		StepName: c.StepName, Kind: string(c.Kind), RunID: set.RunID, MaxCandidates: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list the recorded steps like %q of run %s: %w", c.Key, set.SourceRunID, err)
	}
	return seqs, nil
}

// ReplaySetLeft reports whether the set has a step that the replay run did not consume. A
// write of the source without an outcome stays left: one that runs or is in doubt may have
// run, and one that waits on a gate or is pending can run once somebody decides. The exception is
// one that waits on a gate of the policy, for which the replay run asks itself. It reads the
// steps of the source from the first each time; a cursor could keep where it got to.
func (r reader) ReplaySetLeft(ctx context.Context, set *ReplaySet) (bool, error) {
	_, err := r.q.GetReplayStepLeft(ctx, enginesqlite.GetReplayStepLeftParams{
		SourceRunID: set.SourceRunID, ThroughSeq: set.ThroughSeq, RunID: set.RunID, Overridden: set.Overridden,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find a step of run %s that run %s did not replay: %w", set.SourceRunID, set.RunID, err)
	}
	return true, nil
}

// ReplayToolCatalogs returns the tools/list results that the project's run answers tools/list
// with while it replays: those of its source run, by server name. It returns ErrNotFound for a
// run that does not replay, and for one whose source run was deleted.
func (s *Store) ReplayToolCatalogs(ctx context.Context, projectID, id uuid.UUID) (map[string]json.RawMessage, error) {
	absent := fmt.Errorf("run %s: %w", id, ErrNotFound)
	return read(ctx, s, absent, func(r reader) (map[string]json.RawMessage, error) {
		row, err := r.q.GetProjectRun(ctx, enginesqlite.GetProjectRunParams{ID: id, ProjectID: projectID})
		if err != nil {
			return nil, rowErr(err, "run "+id.String())
		}
		run, err := runFromRow(&row)
		if err != nil {
			return nil, err
		}
		set, _ := run.ReplaySet()
		if set == nil {
			return nil, fmt.Errorf("run %s replays no run: %w", id, ErrNotFound)
		}
		source, err := r.Run(ctx, set.SourceRunID)
		if err != nil {
			return nil, err
		}
		return r.ToolCatalogs(ctx, &source)
	})
}

// ReplayConsumer returns the seq of the step of the replay run that consumed the recorded
// step sourceSeq of its source. It returns ErrNotFound while the recorded step is unused.
func (r reader) ReplayConsumer(ctx context.Context, runID uuid.UUID, sourceSeq int64) (int64, error) {
	seq, err := r.q.GetReplayConsumer(ctx, enginesqlite.GetReplayConsumerParams{RunID: runID, SourceSeq: &sourceSeq})
	if err != nil {
		return 0, rowErr(err, fmt.Sprintf("the step of run %s that replayed step %d", runID, sourceSeq))
	}
	return seq, nil
}

// ArmedReplays returns the armed runs of the project whose replay set has a call of the server,
// the oldest first.
func (r reader) ArmedReplays(ctx context.Context, projectID uuid.UUID, server string) ([]Run, error) {
	rows, err := r.q.ListArmedReplaysOfServer(ctx, enginesqlite.ListArmedReplaysOfServerParams{
		ProjectID: projectID, Server: &server,
	})
	if err != nil {
		return nil, fmt.Errorf("list the armed replays of server %q: %w", server, err)
	}
	runs := make([]Run, 0, len(rows))
	for i := range rows {
		run, err := runFromRow(&rows[i])
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// LastSeq returns the seq of the last step of the run, or 0 for a run without a step.
func (r reader) LastSeq(ctx context.Context, runID uuid.UUID) (int64, error) {
	next, err := r.q.NextStepSeq(ctx, runID)
	if err != nil {
		return 0, fmt.Errorf("read the last step of run %s: %w", runID, err)
	}
	return next - 1, nil
}

// ArmedRunOfGroup returns the oldest armed run of the project that waits for the next run of
// the capture group. It returns ErrNotFound when there is none.
func (r reader) ArmedRunOfGroup(ctx context.Context, projectID uuid.UUID, captureGroup string) (Run, error) {
	row, err := r.q.GetArmedRunOfGroup(ctx, enginesqlite.GetArmedRunOfGroupParams{
		ProjectID: projectID, CaptureGroup: &captureGroup,
	})
	if err != nil {
		return Run{}, rowErr(err, fmt.Sprintf("armed run of capture group %q", captureGroup))
	}
	return runFromRow(&row)
}
