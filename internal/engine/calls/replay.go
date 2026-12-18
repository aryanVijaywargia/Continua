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

// divergenceTimeout is how long a divergence gate waits for a decision. Then it expires, and
// the call does not run. It is the default gate_timeout of the policy (design 4.1).
const divergenceTimeout = 24 * time.Hour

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
	a, err := b.gated(ctx, candidates)
	return a, true, err
}

// serve makes a step for the call that serves the outcome of the recorded step, and nothing
// goes upstream. The step keeps a reference to the recorded payload, which it does not copy.
func (b *beginning) serve(ctx context.Context, recorded *journal.Step) (Answer, error) {
	st, err := b.newStep(ctx)
	if err != nil {
		return Answer{}, err
	}
	st.Status, st.Output, st.IsError, st.EndedAt = journal.StepStatusReplayed, recorded.Output, recorded.IsError, st.StartedAt
	if recorded.Status == journal.StepStatusFailed {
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

// gated makes a step for the call that waits on a new divergence gate. The call does not
// run before a user decides.
func (b *beginning) gated(ctx context.Context, candidates []int64) (Answer, error) {
	st, err := b.newStep(ctx)
	if err != nil {
		return Answer{}, err
	}
	st.Status, st.Diverged = journal.StepStatusAwaitingGate, true
	inserted, err := b.tx.InsertStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	gate, err := b.tx.InsertGate(ctx, &journal.Gate{
		ProjectID: b.run.ProjectID, Kind: journal.GateKindDivergence, Status: journal.GateStatusPending,
		RunID: inserted.RunID, Seq: inserted.Seq, OriginRunID: inserted.RunID, Server: inserted.Server,
		Tool: inserted.Tool, ArgsHash: inserted.ArgsHash, Input: inserted.Input, Candidates: candidates,
		OnTimeout: journal.GateTimeoutDeny, ExpiresAt: b.tx.Now().Add(divergenceTimeout),
	})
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
