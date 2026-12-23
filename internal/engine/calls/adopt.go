package calls

import (
	"context"

	"github.com/continua-ai/continua/internal/engine/journal"
)

// adopted lets a call that nothing else holds take over a decision on an equal call whose caller is
// gone. A gate without a decision is not for it: what opened the gate can be over, such as an armed
// replay that the user released, and then the call runs. A call that needs a gate now takes an open
// one over too (gated).
func (b *beginning) adopted(ctx context.Context) (Answer, bool, error) {
	for _, kind := range []journal.GateKind{journal.GateKindDivergence, journal.GateKindApproval} {
		if a, found, err := b.adoptedOf(ctx, kind, true); found || err != nil {
			return a, found, err
		}
	}
	return Answer{}, false, nil
}

// adoptedOf lets the call take over the gate of an equal call whose caller is gone (#589, design
// D10): a gate of this kind, and with decided only one that has a decision. An agent that waits
// longer than its own limit, or that died, makes its call again after the user decided. The approval
// was for this server, tool and arguments, so it also covers the call of another run and another
// project: an agent that starts again can have either.
//
// An approval counts for one call. So the call becomes the holder of the gate, in one transaction,
// and the step that held it can no longer claim the decision. The gate moves to the inbox of the
// run of the call, and keeps the run that opened it. The step of the call then waits like one that
// opened the gate: only its claim uses the decision up (Claim).
//
// The caller is gone when it gave the call up (Abandon, Withdraw), or when its executor holds no
// attachment after the start grace. During the grace the begin waits. The gate of a caller that
// still waits is not for this call: two equal calls are two writes, and each gets its own gate.
//
// Three kinds of gates stay in their run. The candidates of a divergence gate are recorded steps of
// the source of the run. An in_doubt gate is about a write that may have run there, and every equal
// call of the run waits on it (inDoubt), so nothing adopts it. A step or tool of an SDK program has
// a name that means nothing in another program.
func (b *beginning) adoptedOf(ctx context.Context, kind journal.GateKind, decided bool) (Answer, bool, error) {
	inRun := kind == journal.GateKindDivergence || b.call.Kind != journal.StepKindMCP
	found, err := b.tx.AdoptableGates(ctx, b.lookup, kind, inRun)
	if err != nil {
		return Answer{}, false, err
	}
	held := false
	for i := range found {
		if decided && found[i].Status == journal.GateStatusPending {
			continue
		}
		holder, err := b.tx.Step(ctx, found[i].RunID, found[i].Seq)
		if err != nil {
			return Answer{}, false, err
		}
		if holder.Status == journal.StepStatusAwaitingGate {
			if gone, err := b.gone(*holder.ExecutorID); err != nil {
				return Answer{}, false, err
			} else if !gone {
				held = true
				continue
			}
		}
		a, err := b.adopt(ctx, &found[i], &holder)
		return a, true, err
	}
	if held {
		// A caller that just died looks alive for a moment. Its gate is for this call.
		return Answer{}, false, b.leaving()
	}
	return Answer{}, false, nil
}

// adopt makes a step for the call that holds the gate in place of the step holder.
func (b *beginning) adopt(ctx context.Context, gate *journal.Gate, holder *journal.Step) (Answer, error) {
	st, err := b.newStep(ctx)
	if err != nil {
		return Answer{}, err
	}
	st.Status, st.GateID, st.Diverged = journal.StepStatusAwaitingGate, &gate.ID, gate.Kind == journal.GateKindDivergence
	// A decision use_recorded made the holder consume a recorded step (gates.Decide).
	st.SourceRunID, st.SourceSeq = holder.SourceRunID, holder.SourceSeq
	if err := b.supersede(ctx, holder); err != nil {
		return Answer{}, err
	}
	inserted, err := b.tx.InsertStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	if _, err := b.tx.UpdateGate(ctx, gate.ID, gate.Status, func(g *journal.Gate) {
		g.ProjectID, g.RunID, g.Seq = b.run.ProjectID, inserted.RunID, inserted.Seq
	}); err != nil {
		return Answer{}, err
	}
	if err := b.openSpan(ctx, &inserted, *inserted.StartedAt); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &inserted)
}

// takenOver denies the call of a superseded step.
const takenOver = "A later call took over the approval of this one."

// supersede ends the step that held a gate. One that its caller gave up ended before.
func (b *beginning) supersede(ctx context.Context, st *journal.Step) error {
	waits := st.Status == journal.StepStatusAwaitingGate
	st.SourceRunID, st.SourceSeq = nil, nil
	if waits {
		now := b.tx.Now()
		st.Status, st.EndedAt = journal.StepStatusSuperseded, &now
	}
	updated, err := b.tx.UpdateStep(ctx, st)
	if err != nil || !waits {
		return err
	}
	run, err := b.tx.Run(ctx, updated.RunID)
	if err != nil {
		return err
	}
	message := NotUpstream
	return b.tx.UpdateStepSpan(ctx, run.TraceID, updated.SpanID, &journal.SpanState{
		Status: spanCompleted, StatusMessage: &message, StartTime: *updated.StartedAt, EndTime: updated.EndedAt,
	})
}
