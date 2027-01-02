package calls

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
	"github.com/aryanvijaywargia/continua/internal/engine/proc"
)

// maxCandidates is the most recorded steps that a divergence gate offers in place of the
// call's own result, the oldest first. A tool that the source run called thousands of times
// would otherwise put them all in the gate.
const maxCandidates = 50

// gateTimeout is how long a divergence or in_doubt gate waits for a decision. Then it expires,
// and the call does not run. It is the default gate_timeout of the policy (design 4.1).
const gateTimeout = policy.DefaultGateTimeout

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
//     (an unknown call). A call that was made before takes over the gate that it waited on
//     (gated). A read and a model call run live, as diverged steps, when the policy allows them
//     (ruled). A write that the policy denies gets no gate.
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
	a, err := b.gated(ctx, journal.GateKindDivergence, candidates, b.run.ID)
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
	b.serves(st, recorded)
	st.EndedAt = st.StartedAt
	st.SourceRunID, st.SourceSeq = &recorded.RunID, &recorded.Seq
	return b.insertEnded(ctx, st)
}

// insertEnded inserts a step that has its outcome already, because its call does not run, and
// answers with that.
func (b *beginning) insertEnded(ctx context.Context, st *journal.Step) (Answer, error) {
	inserted, err := b.tx.InsertStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	if err := b.openSpan(ctx, &inserted, *inserted.StartedAt); err != nil {
		return Answer{}, err
	}
	if err := b.closeSpan(ctx, &inserted); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &inserted)
}

// serves gives st the outcome of the recorded step, or the output that a fork put in its place.
func (b *beginning) serves(st, recorded *journal.Step) {
	st.Status, st.Output, st.IsError, st.Error = journal.StepStatusReplayed, recorded.Output, recorded.IsError, nil
	st.EffectiveInput = recorded.EffectiveInput // the agent hears again that the result is of edited arguments
	switch output := override(b.run, recorded); {
	case output != nil:
		// A fork's override replaces the outcome, an error too.
		st.Output, st.IsError, st.EffectiveInput = output, false, nil
	case recorded.Status == journal.StepStatusFailed:
		st.Status, st.Error = journal.StepStatusFailed, recorded.Error
	}
}

// closeSpan shows the outcome of a step that the call did not run in the step's span.
func (b *beginning) closeSpan(ctx context.Context, st *journal.Step) error {
	span := journal.SpanState{
		Status: spanCompleted, StatusMessage: st.Error, StartTime: *st.StartedAt, EndTime: st.EndedAt,
	}
	if st.IsError || st.Status == journal.StepStatusFailed {
		span.Status = spanFailed
	}
	if st.Output != nil {
		value, err := b.tx.Value(ctx, *st.Output)
		if err != nil {
			return err
		}
		output, err := journal.PreparePayload(value)
		if err != nil {
			return err
		}
		span.Output = output.SpanPayload()
	}
	return b.tx.UpdateStepSpan(ctx, b.run.TraceID, st.SpanID, &span)
}

// gated makes a step for the call that waits on a gate of this kind: the one of an equal call whose
// caller is gone (adoptedOf), else a new one, which the run origin opened. The call does not run
// before a user decides. A call that the policy denies gets no gate, also when a user approved an
// equal one: that was before the policy of this run.
func (b *beginning) gated(ctx context.Context, kind journal.GateKind, candidates []int64, origin uuid.UUID) (Answer, error) {
	if b.call.ruling.Verdict == policy.VerdictDeny {
		return b.denied(ctx)
	}
	if a, found, err := b.adoptedOf(ctx, kind, false, origin); found || err != nil {
		return a, err
	}
	st, err := b.newStep(ctx)
	if err != nil {
		return Answer{}, err
	}
	st.Status, st.Diverged = journal.StepStatusAwaitingGate, b.diverged
	inserted, err := b.tx.InsertStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	gate, err := b.openGate(ctx, &inserted, kind, candidates, origin)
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

// armedTime is how long a replay without a process holds each write of the agents that have no run.
// A person arms it in the console, and starts its agent within minutes or not at all.
const armedTime = time.Hour

// armed holds a write of an executor that has no run of its own while the project has an armed
// replay of its server (#592). The executor can be one of the agent that the replay is for,
// which lost both its CONTINUA_RUN_ID and the `continua run` process among its ancestors: then
// its call would run live, and repeat a recorded write. So the call waits on an approval gate in
// its own run, which names the replay as the run that opened it.
//
// The arm ends when a caller binds to the replay run, when the replay run ends or goes live, as
// `continua run` ends it when its command exits, or when the process of `continua run --fork`
// that the replay has is gone. A call of a run that replays is the replay's own: replayed
// decides it. A replay whose source run was deleted does not know its set, and holds nothing.
//
// A replay that got no process for armedTime probably has no agent, so other writes run from then
// on. It still holds a write that equals one of its set, with or without an outcome: an agent that started
// with CONTINUA_RUN_ID, and whose shims did not get it, looks the same.
func (b *beginning) armed(ctx context.Context) (Answer, bool, error) {
	if _, replaying := b.run.ReplaySet(); replaying || !b.call.unbound || b.call.Server == nil ||
		b.call.effect() != journal.StepEffectWrite {
		return Answer{}, false, nil
	}
	replays, err := b.tx.ArmedReplays(ctx, b.run.ProjectID, *b.call.Server)
	if err != nil {
		return Answer{}, false, err
	}
	for i := range replays {
		if replays[i].Process == nil && b.tx.Now().Sub(replays[i].CreatedAt) >= armedTime {
			set, _ := replays[i].ReplaySet()
			if set == nil {
				continue
			}
			recorded, found, err := b.lookupIn(ctx, &replays[i])
			if err != nil {
				return Answer{}, false, err
			}
			if !found {
				continue
			}
			if repeats, err := b.tx.Repeats(ctx, set, recorded); err != nil {
				return Answer{}, false, err
			} else if !repeats {
				continue
			}
		}
		// The process came from this machine (fork, bind): its pid and start are of this
		// system. Reading them is a system call, and waits for nothing.
		if p := replays[i].Process; p == nil || !proc.Gone(int(p.PID), p.StartTime) {
			a, err := b.gated(ctx, journal.GateKindApproval, nil, replays[i].ID)
			return a, true, err
		}
	}
	return Answer{}, false, nil
}
