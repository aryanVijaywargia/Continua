package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/proc"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	plans "github.com/aryanvijaywargia/continua/internal/engine/undo"
	"github.com/aryanvijaywargia/continua/internal/ingest"
)

var (
	// ErrInvalidFork reports a fork whose through_seq or overrides do not fit its source run.
	ErrInvalidFork = errors.New("invalid fork")
	// ErrNotReplay reports a release of a run that replays no run.
	ErrNotReplay = errors.New("the run replays no run")
	// ErrNotArmed reports a bind of a run that is not armed, or that another process has.
	ErrNotArmed = errors.New("the run is not armed for this process")
)

// Fork is how a fork replays its source run (design 3.6).
type Fork struct {
	// ThroughSeq is the last source step to replay; nil is the last step that the source run has
	// now, and 0 none.
	ThroughSeq *int64
	// Overrides are the results that the fork serves in place of the recorded ones.
	Overrides []Override
	// UndoAfter refuses the fork while a write of the source after ThroughSeq is not undone.
	UndoAfter bool
	// CaptureGroup arms the fork for the next run of the agent with this capture group.
	CaptureGroup *string
	// Launch is the command of `continua run --fork`, or nil for that of the source run.
	Launch *journal.Launch
	// Process is the `continua run --fork` process, or nil.
	Process *journal.Process
}

// Override is a result that a fork serves in place of the result of the recorded step Seq.
type Override struct {
	Seq int64
	// Output is any JSON value.
	Output json.RawMessage
}

// ForkRun makes an armed replay run of the project's run: its replay set is the source's steps
// through f.ThroughSeq (#592), or through its last step now: a source that still runs does not
// add to the set. It has the mode replay and the source's policy version from the start, so the
// calls hash as the source's did and the shim reads the recorded tool catalogs from its first
// tools/list.
//
// The run is armed until a caller binds to it (bind): a shim of the `continua run` process, a
// shim with its id, the next run of its capture group, or a call with its id. While it is armed,
// a write of an executor without a run of its own waits on a gate (armed). A fork with the
// process of a `continua run` that has a fork of the source already returns that fork, so a
// request that is sent again makes one run.
//
// With f.UndoAfter, it makes no run before the undo of the later writes of the source ended
// (undo.ErrNotEnded, #605). It gives up the later calls that wait for a decision without a caller: a
// caller that comes back would run its call beside the fork. An equal call takes the gate over.
func ForkRun(
	ctx context.Context, engine *supervisor.Supervisor, projectID, sourceID uuid.UUID, f *Fork,
) (run journal.Run, err error) {
	outputs, err := f.prepare()
	if err != nil {
		return journal.Run{}, err
	}
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		source, err := projectRun(ctx, tx, projectID, sourceID)
		if err != nil {
			return err
		}
		if source.Status == journal.RunStatusArmed {
			return fmt.Errorf("%w: run %s is armed and has no step yet: bind it, as `continua run --fork %s` "+
				"without --through does", ErrInvalidFork, source.ID, source.ID)
		}
		if f.Process != nil {
			run, err = tx.RunByProcess(ctx, *f.Process)
			if err == nil && !ended(&run) && run.SourceRunID != nil && *run.SourceRunID == source.ID {
				return nil
			}
			if err != nil && !errors.Is(err, journal.ErrNotFound) {
				return err
			}
		}
		through := f.ThroughSeq
		if through == nil {
			last, err := tx.LastSeq(ctx, source.ID)
			if err != nil {
				return err
			}
			through = &last
		}
		if f.UndoAfter {
			left, err := plans.Settled(ctx, engine, tx, &source, *through)
			if err != nil {
				return err
			}
			for i := range left {
				if _, err := abandon(ctx, tx, &source, &left[i]); err != nil {
					return err
				}
			}
		}
		fork := &journal.Run{
			ProjectID: projectID, Origin: source.Origin, Name: source.Name, Status: journal.RunStatusArmed,
			Mode: journal.RunModeReplay, SourceRunID: &source.ID, ReplayThroughSeq: through,
			CaptureGroup: f.CaptureGroup, Launch: f.Launch, Process: f.Process,
			PolicyVersion: source.PolicyVersion, MCPIgnoreArgs: source.MCPIgnoreArgs,
		}
		if fork.Launch == nil {
			fork.Launch = source.Launch
		}
		if fork.Overrides, err = overrides(ctx, tx, &source, f.Overrides, outputs); err != nil {
			return err
		}
		run, _, err = tx.CreateRun(ctx, fork, runTrace(ctx, tx, fork, nil, ingest.TraceNameProducer))
		return err
	})
	return run, err
}

// prepare checks what does not depend on the source run, and prepares the outputs of the
// overrides, in their order.
func (f *Fork) prepare() ([]*journal.PreparedPayload, error) {
	if f.ThroughSeq != nil && *f.ThroughSeq < 0 {
		return nil, fmt.Errorf("%w: through_seq cannot be negative", ErrInvalidFork)
	}
	if f.CaptureGroup != nil && (*f.CaptureGroup == "" || *f.CaptureGroup == UnknownAgent) {
		// A shim that does not know its agent would take the fork of any agent.
		return nil, fmt.Errorf("%w: capture_group must name one agent", ErrInvalidFork)
	}
	outputs := make([]*journal.PreparedPayload, len(f.Overrides))
	seen := make(map[int64]bool, len(f.Overrides))
	for i, o := range f.Overrides {
		switch {
		case o.Seq < 1:
			return nil, fmt.Errorf("%w: the seq of an override is at least 1", ErrInvalidFork)
		case f.ThroughSeq != nil && o.Seq > *f.ThroughSeq:
			return nil, fmt.Errorf("%w: step %d is after through_seq %d, so the fork does not replay it",
				ErrInvalidFork, o.Seq, *f.ThroughSeq)
		case seen[o.Seq]:
			return nil, fmt.Errorf("%w: step %d has two overrides", ErrInvalidFork, o.Seq)
		case o.Output == nil:
			return nil, fmt.Errorf("%w: the override of step %d has no output", ErrInvalidFork, o.Seq)
		}
		seen[o.Seq] = true
		var err error
		if outputs[i], err = journal.PreparePayload(o.Output); err != nil {
			return nil, err
		}
	}
	return outputs, nil
}

// overrides stores the outputs of the overrides. Each one replaces the result of a recorded
// call of the source that has an outcome: a hit on that step serves the override, once, as it
// would serve the step (serve).
func overrides(
	ctx context.Context, tx *journal.Tx, source *journal.Run, in []Override, outputs []*journal.PreparedPayload,
) ([]journal.RunOverride, error) {
	out := make([]journal.RunOverride, 0, len(in))
	for i, o := range in {
		st, err := tx.Step(ctx, source.ID, o.Seq)
		if errors.Is(err, journal.ErrNotFound) {
			return nil, fmt.Errorf("%w: run %s has no step %d", ErrInvalidFork, source.ID, o.Seq)
		}
		if err != nil {
			return nil, err
		}
		if !hasOutcome(&st) || st.Kind == journal.StepKindUndo {
			return nil, fmt.Errorf("%w: step %d is %s %s, and has no result to replace",
				ErrInvalidFork, o.Seq, st.Kind, st.Status)
		}
		ref, err := tx.PutPayload(ctx, outputs[i])
		if err != nil {
			return nil, err
		}
		out = append(out, journal.RunOverride{Seq: o.Seq, Output: ref})
	}
	return out, nil
}

// override returns the output that the run serves in place of the recorded step's, or nil. The
// recorded step is one of the run's replay set.
func override(run *journal.Run, recorded *journal.Step) *journal.PayloadRef {
	for i := range run.Overrides {
		if run.Overrides[i].Seq == recorded.Seq {
			return &run.Overrides[i].Output
		}
	}
	return nil
}

// BindRun binds the `continua run` process p to the project's armed run, which has no process
// yet, such as a fork armed in the console, or a process that is gone (#592). The shims that the
// process starts join the run. Binding the same process again changes nothing.
func BindRun(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, p journal.Process, launch *journal.Launch,
) (run journal.Run, err error) {
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		run, err = projectRun(ctx, tx, projectID, runID)
		switch {
		case err != nil:
			return err
		case run.Process != nil && *run.Process == p:
			return nil
		case run.Status != journal.RunStatusArmed || run.Process != nil && !proc.Gone(int(run.Process.PID), run.Process.StartTime):
			return fmt.Errorf("run %s is %s: %w", run.ID, run.Status, ErrNotArmed)
		}
		run.Process = &p
		if launch != nil {
			run.Launch = launch
		}
		run, err = tx.UpdateRun(ctx, &run)
		return err
	})
	return run, err
}

// ReleaseRun is "go live" for the project's replay run: it drops the rest of the replay set,
// and its later calls run as in a live run. Releasing a run again changes nothing.
func ReleaseRun(ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID) (run journal.Run, err error) {
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		run, err = projectRun(ctx, tx, projectID, runID)
		switch {
		case err != nil || run.ReplayReleased:
			return err
		case run.Mode != journal.RunModeReplay:
			return fmt.Errorf("run %s: %w", run.ID, ErrNotReplay)
		case ended(&run):
			return runEnded(&run)
		}
		run.ReplayReleased = true
		run, err = tx.UpdateRun(ctx, &run)
		return err
	})
	return run, err
}

// bind opens the armed run: a caller has it now, so the run is no longer armed (#592).
func bind(ctx context.Context, tx *journal.Tx, run *journal.Run) error {
	if run.Status != journal.RunStatusArmed {
		return nil
	}
	run.Status = journal.RunStatusOpen
	bound, err := tx.UpdateRun(ctx, run)
	*run = bound
	return err
}
