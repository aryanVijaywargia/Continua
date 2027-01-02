package calls

import (
	"bytes"
	"cmp"
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
)

// adopted lets the call take over a decision on an equal call whose caller is gone, of a gate of any
// kind, also when the policy asks for an approval (ruled): the user decided about this call. A gate
// without a decision is not for it: what opened the gate can be over, such as an armed replay that
// the user released or a policy that the user changed, and then the call runs. A call that needs a
// gate now takes an open one over too (gated).
func (b *beginning) adopted(ctx context.Context) (Answer, bool, error) {
	for _, kind := range []journal.GateKind{journal.GateKindDivergence, journal.GateKindApproval} {
		if a, found, err := b.adoptedOf(ctx, kind, true, b.run.ID); found || err != nil {
			return a, found, err
		}
	}
	return Answer{}, false, nil
}

// adoptedOf lets the call take over the gate of an equal call whose caller is gone (#589, design
// D10): a gate of this kind, and with decided only one that has a decision. An agent that waits
// longer than its own limit, or that died, makes its call again after the user decided. The approval
// was for this server, tool and arguments, so it also covers the call of another run and another
// project: an agent that starts again can have either. That run can have a later policy version. The
// call comes here only when that version does not deny it, and an open gate gets its terms (renew).
// The server is the exact one, not only its name (sameUpstream).
// The step has the effect of this call, and not that of the first one: the approval lets it run once
// in either case, and only a read runs again after that.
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
//
// origin is the run that would open a new gate for the call.
func (b *beginning) adoptedOf(ctx context.Context, kind journal.GateKind, decided bool, origin uuid.UUID) (Answer, bool, error) {
	inRun := kind == journal.GateKindDivergence || b.call.Kind != journal.StepKindMCP
	found, err := b.adoptable(ctx, kind, inRun)
	if err != nil {
		return Answer{}, false, err
	}
	held := false
	for i := range found {
		if decided && found[i].Status == journal.GateStatusPending {
			continue
		}
		if covers, err := b.covers(ctx, &found[i]); err != nil {
			return Answer{}, false, err
		} else if !covers {
			continue
		}
		holder, err := b.tx.Step(ctx, found[i].RunID, found[i].Seq)
		if err != nil {
			return Answer{}, false, err
		}
		if same, err := b.sameUpstream(ctx, *holder.ExecutorID); err != nil {
			return Answer{}, false, err
		} else if !same {
			continue
		}
		if holder.Status == journal.StepStatusAwaitingGate {
			if gone, err := b.gone(*holder.ExecutorID); err != nil {
				return Answer{}, false, err
			} else if !gone {
				held = true
				continue
			}
		}
		a, err := b.adopt(ctx, &found[i], &holder, origin)
		return a, true, err
	}
	if held {
		// A caller that just died looks alive for a moment. Its gate is for this call.
		return Answer{}, false, b.leaving()
	}
	return Answer{}, false, nil
}

// adoptable returns the gates of this kind of the equal calls: of the run of the call, or with inRun
// false of all runs, the decided ones first and then the oldest. A gate of a run that leaves other
// arguments out of its hashes is one of an equal call when all the arguments are the same.
func (b *beginning) adoptable(ctx context.Context, kind journal.GateKind, inRun bool) ([]journal.Gate, error) {
	own := b.run.Keying()
	if inRun {
		return b.tx.AdoptableGates(ctx, b.lookup, kind, true)
	}
	keyings, err := b.tx.GateKeyings(ctx, b.lookup, kind)
	if err != nil {
		return nil, err
	}
	var gates []journal.Gate
	for _, keying := range keyings {
		lookup := *b.lookup
		var found bool
		if lookup.ArgsHash, found, err = b.call.hashInOther(ctx, b.tx, keying); err != nil {
			return nil, err
		} else if !found {
			continue
		}
		more, err := b.tx.AdoptableGates(ctx, &lookup, kind, false)
		if err != nil {
			return nil, err
		}
		for i := range more {
			run, err := b.tx.Run(ctx, more[i].RunID)
			if err != nil {
				return nil, err
			}
			if run.Keying() != keying {
				continue // it comes with its own keying
			}
			if keying != own {
				if same, err := b.shows(ctx, &more[i]); err != nil {
					return nil, err
				} else if !same {
					continue
				}
			}
			gates = append(gates, more[i])
		}
	}
	slices.SortStableFunc(gates, func(a, b journal.Gate) int {
		if pending := a.Status == journal.GateStatusPending; pending != (b.Status == journal.GateStatusPending) {
			if pending {
				return 1
			}
			return -1
		}
		return cmp.Or(a.RequestedAt.Compare(b.RequestedAt), bytes.Compare(a.ID[:], b.ID[:]))
	})
	return gates, nil
}

// sameUpstream reports whether the MCP server of the call is the one of the executor, which made an
// equal call. Two repositories can each have a server with the name git, and the approval of a
// commit in one is not for the other. So a stdio server has the same command and the same working
// directory, and a remote one the same URL. Otherwise the call asks for its own decision.
func (b *beginning) sameUpstream(ctx context.Context, executorID string) (bool, error) {
	if b.call.Kind != journal.StepKindMCP || executorID == b.call.ExecutorID {
		return true, nil
	}
	var executors [2]journal.Executor
	for i, id := range []string{executorID, b.call.ExecutorID} {
		var err error
		if executors[i], err = b.tx.Executor(ctx, id); err != nil {
			return false, err
		}
	}
	one, other := &executors[0], &executors[1]
	remote := one.UpstreamURL != nil && other.UpstreamURL != nil
	return equal(one.UpstreamSHA256, other.UpstreamSHA256) && (remote || one.Cwd == other.Cwd), nil
}

// covers reports whether a decision on the gate is about this call. The arguments have the same hash.
// When the policy asks for an approval and the hash leaves some out, those have to be the same too: a
// user approves the arguments that the gate shows (as in coveredBy).
func (b *beginning) covers(ctx context.Context, gate *journal.Gate) (bool, error) {
	if b.call.ruling.Verdict == policy.VerdictAllow || !b.call.ruling.ignores {
		return true, nil
	}
	return b.shows(ctx, gate)
}

// shows reports whether the gate shows exactly the arguments of the call.
func (b *beginning) shows(ctx context.Context, gate *journal.Gate) (bool, error) {
	shown, err := b.tx.Value(ctx, *gate.Input)
	if err != nil {
		return false, err
	}
	shownHash, err := hashArgs(shown, nil)
	return shownHash == b.call.fullHash, err
}

// adopt makes a step for the call that holds the gate in place of the step holder.
func (b *beginning) adopt(ctx context.Context, gate *journal.Gate, holder *journal.Step, origin uuid.UUID) (Answer, error) {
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
		if g.RunID != inserted.RunID && g.Decision != nil {
			decision := *g.Decision
			decision.Scope = journal.GateScopeOnce // "for this run" was about the run that the user saw
			g.Decision = &decision
		}
		g.ProjectID, g.RunID, g.Seq = b.run.ProjectID, inserted.RunID, inserted.Seq
		b.renew(g, origin)
	}); err != nil {
		return Answer{}, err
	}
	if err := b.openSpan(ctx, &inserted, *inserted.StartedAt); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &inserted)
}

// renew gives an open gate the terms of the gate that the call would open, when these are of another
// policy version, or end another way: a gate that allows its call on timeout must not do that for a
// call that an armed replay holds, or that a later policy denies then. The time starts again, as for
// a new gate. With the same terms it goes on, so an agent that repeats its call does not extend it.
// A decision stays as it is, but for its scope in another run (adopt).
func (b *beginning) renew(g *journal.Gate, origin uuid.UUID) {
	if g.Status != journal.GateStatusPending {
		return
	}
	terms := b.newGate(g.Kind, b.run.ID, origin)
	if terms.OnTimeout == g.OnTimeout && (terms.PolicyVersion == nil || equal(terms.PolicyVersion, g.PolicyVersion)) {
		return
	}
	g.OnTimeout, g.ExpiresAt = terms.OnTimeout, terms.ExpiresAt
	if terms.PolicyVersion != nil {
		g.PolicyVersion, g.PolicyRule = terms.PolicyVersion, terms.PolicyRule
	}
}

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
