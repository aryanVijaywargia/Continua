package calls

import (
	"context"
	"errors"
	"time"

	"github.com/continua-ai/continua/internal/engine/journal"
)

// maxCandidates is the most recorded steps that a divergence gate offers in place of the
// call's own result, the oldest first. A tool that the source run called thousands of times
// would otherwise put them all in the gate.
const maxCandidates = 50

// gateTimeout is how long a divergence or in_doubt gate waits for a decision. Then it expires,
// and the call does not run. It is the default gate_timeout of the policy (design 4.1).
const gateTimeout = 24 * time.Hour

// replayed matches a new call of a replay run to the replay set (design 3.3, #590): the
// recorded steps of its source run up to replay_through_seq. A replay never repeats a
// recorded write without a decision of a user. found is false when the call runs live as a
// new step. The first case that applies decides:
//
//  1. Hit: the set has a step with the outcome of the same call (call key and arguments, as
//     in a resume) that no step of the run consumed. The call gets that outcome and does not
//     run: a recorded result as replay, a recorded error as deny. The new step consumes the
//     recorded one, so an equal call later gets the next one.
//  2. Extra call: every step of the set is consumed. The call runs live: this is the fork
//     frontier.
//  3. Miss: a write waits on a divergence gate, whose candidates are the steps of the set that
//     it can use: the same tool or step name with other arguments (changed arguments), or none
//     (an unknown call). A read and a model call run live, as diverged steps.
//
// A replay run whose source run was deleted does not know its set: each call misses. A run
// that went live (release, or the decision go_live) matches nothing. A step of the set that
// the run never calls (a missing call) needs no action here.
func (b *beginning) replayed(ctx context.Context) (Answer, bool, error) {
	set, replaying := b.run.ReplaySet()
	if !replaying {
		return Answer{}, false, nil
	}
	if set != nil {
		hit, err := b.tx.ReplayHit(ctx, set, b.lookup)
		if err == nil {
			a, err := b.serve(ctx, &hit)
			return a, true, err
		}
		if !errors.Is(err, journal.ErrNotFound) {
			return Answer{}, false, err
		}
		if left, err := b.tx.ReplaySetLeft(ctx, set); err != nil || !left {
			return Answer{}, false, err
		}
	}
	b.diverged = true
	if b.call.Kind == journal.StepKindModel || b.call.effect() == journal.StepEffectRead {
		return Answer{}, false, nil
	}
	candidates := []int64{}
	if set != nil {
		var err error
		if candidates, err = b.tx.ReplayCandidates(ctx, set, b.lookup, maxCandidates); err != nil {
			return Answer{}, false, err
		}
	}
	a, err := b.gated(ctx, journal.GateKindDivergence, candidates)
	return a, true, err
}

// serve makes a step for the call that serves the outcome of the recorded step, or the output
// that a fork put in its place (override), and nothing goes upstream. The step keeps a reference
// to the payload, which it does not copy. Either way the recorded step is consumed, so an
// override is served once, to the call that hits its step.
func (b *beginning) serve(ctx context.Context, recorded *journal.Step) (Answer, error) {
	st, err := b.newStep(ctx)
	if err != nil {
		return Answer{}, err
	}
	st.Status, st.Output, st.IsError, st.EndedAt = journal.StepStatusReplayed, recorded.Output, recorded.IsError, st.StartedAt
	switch output := override(b.run, recorded); {
	case output != nil:
		// A fork's override replaces the outcome, an error too.
		st.Output, st.IsError = output, false
	case recorded.Status == journal.StepStatusFailed:
		st.Status, st.Error = journal.StepStatusFailed, recorded.Error
	}
	st.SourceRunID, st.SourceSeq = &recorded.RunID, &recorded.Seq
	inserted, err := b.tx.InsertStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	if err := b.openSpan(ctx, &inserted, *inserted.StartedAt); err != nil {
		return Answer{}, err
	}
	span := journal.SpanState{
		Status: spanCompleted, StatusMessage: inserted.Error, StartTime: *inserted.StartedAt, EndTime: inserted.EndedAt,
	}
	if inserted.IsError || inserted.Status == journal.StepStatusFailed {
		span.Status = spanFailed
	}
	if inserted.Output != nil {
		value, err := b.tx.Value(ctx, *inserted.Output)
		if err != nil {
			return Answer{}, err
		}
		output, err := journal.PreparePayload(value)
		if err != nil {
			return Answer{}, err
		}
		span.Output = output.SpanPayload()
	}
	if err := b.tx.UpdateStepSpan(ctx, b.run.TraceID, inserted.SpanID, &span); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &inserted)
}

// gated makes a step for the call that waits on a new gate of this kind. The call does not
// run before a user decides.
func (b *beginning) gated(ctx context.Context, kind journal.GateKind, candidates []int64) (Answer, error) {
	st, err := b.newStep(ctx)
	if err != nil {
		return Answer{}, err
	}
	st.Status, st.Diverged = journal.StepStatusAwaitingGate, b.diverged
	inserted, err := b.tx.InsertStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	gate, err := b.openGate(ctx, &inserted, kind, candidates)
	if err != nil {
		return Answer{}, err
	}
	inserted.GateID = &gate.ID
	updated, err := b.tx.UpdateStep(ctx, &inserted)
	if err != nil {
		return Answer{}, err
	}
	if err := b.openSpan(ctx, &updated, *updated.StartedAt); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &updated)
}

// armed holds a write of an executor that has no run of its own while the project has an armed
// replay of its server (#592). The executor can be one of the agent that the replay is for,
// which lost both its CONTINUA_RUN_ID and the `continua run` process among its ancestors: then
// its call would run live, and repeat a recorded write. So the call waits on an approval gate in
// its own run. The arm ends when a caller binds to the replay run, or when the replay run ends,
// as `continua run` ends it when its command exits.
func (b *beginning) armed(ctx context.Context) (Answer, bool, error) {
	if !b.call.unbound || b.run.Mode != journal.RunModeLive || b.call.Server == nil ||
		b.call.effect() != journal.StepEffectWrite {
		return Answer{}, false, nil
	}
	if _, err := b.tx.ArmedReplay(ctx, b.run.ProjectID, *b.call.Server); err != nil {
		if errors.Is(err, journal.ErrNotFound) {
			err = nil
		}
		return Answer{}, false, err
	}
	a, err := b.gated(ctx, journal.GateKindApproval, nil)
	return a, true, err
}
