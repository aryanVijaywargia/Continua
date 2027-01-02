package calls

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
)

// ruling is what the policy version of the run says about a call (#595). The server makes it once
// for each begin, before the first rule of beginning.answer, because the effect decides there too.
type ruling struct {
	policy.Decision
	// version is the policy version, or nil when no policy says anything about the call.
	version *int64
	// ignores is true when the argument hash of the call leaves arguments out (ignoredArgs).
	ignores bool
}

// ruleOn evaluates the policy version of the run for the call. The run keeps that version, so an
// equal call gets the same verdict for the life of the run. A run that began before the first
// policy was stored has none, and allows each call.
//
// The effect comes from the rule, else from what the caller knows (Call.EffectHint), else it is
// write. The hint for an MCP tool is the readOnlyHint of its server, and counts only when the
// policy trusts the server for it (D5): a write that counts as a read can run twice.
//
// A model call has no effect outside, and no rule is for it, so it always runs. An MCP server with
// the name sdk gets the defaults, and not the rules of SDK tools.
//
// It fails for a policy that cannot be read for this call. Then nobody knows whether the call needs
// an approval, nor whether it is a write, so it gets no answer at all.
func ruleOn(ctx context.Context, tx *journal.Tx, run *journal.Run, c *Call) (ruling, error) {
	reads := c.EffectHint != nil && *c.EffectHint == journal.StepEffectRead
	allowed := ruling{Decision: policy.Decision{Verdict: policy.VerdictAllow, Effect: journal.StepEffectWrite}}
	if reads && c.Kind != journal.StepKindMCP {
		allowed.Effect = journal.StepEffectRead
	}
	st := &journal.Step{Kind: c.Kind, Server: c.Server, Tool: c.Tool, StepName: c.StepName}
	decision, found, err := policy.ForStep(ctx, tx, run, st, c.Args, reads)
	if err != nil {
		return ruling{}, err
	}
	if !found {
		return allowed, nil
	}
	return ruling{Decision: decision, version: run.PolicyVersion}, nil
}

// rule returns the place of the rule that decided, or nil when a default did.
func (r *ruling) rule() *string {
	if r.Rule == nil {
		return nil
	}
	return &r.Rule.Place
}

// ruled applies the verdict to a call that would run as a new step. A call that gets a recorded
// outcome does not come here: nothing runs, so nobody has to allow it. Neither does one that meets
// a write in doubt: it waits on the in_doubt gate, whose approval is the decision of a user.
//
// A call gets at most one gate. One that a replay holds (replayed, armed) waits on that gate alone,
// also when the policy asks for an approval, because an approval there runs the call too. The gate
// then has the rule, and waits no longer than it allows (hold). A decision on it also counts for the
// approval when the call comes again and no replay holds it any more (adopted). A call that the policy
// denies gets no gate at all (gated): no approval can run it.
func (b *beginning) ruled(ctx context.Context) (a Answer, found bool, err error) {
	switch b.call.ruling.Verdict {
	case policy.VerdictAllow:
		return Answer{}, false, nil
	case policy.VerdictRequireApproval:
		if a, found, err := b.adopted(ctx); found || err != nil {
			return a, found, err
		}
		if b.approvedBy, err = b.approvedInRun(ctx); b.approvedBy != nil || err != nil {
			return Answer{}, false, err
		}
		a, err = b.gated(ctx, journal.GateKindApproval, nil, b.run.ID)
	default:
		a, err = b.denied(ctx)
	}
	return a, true, err
}

// approvedInRun returns the approval of an earlier call of the run that covers this one too, or nil
// (#596). A user gave it for the tool and arguments (GateScopeRunToolArgs), or for the tool
// (GateScopeRunTool), in the rest of the run. It stands only for the approval that a rule asks for,
// and only for the same rule. So it covers nothing that another rule of beginning.answer or begun
// holds before: a write in doubt, a divergence, a call that an armed replay holds, and what the
// policy denies. As one that is adopted, it is for one exact MCP server and for the arguments that
// the user saw.
func (b *beginning) approvedInRun(ctx context.Context) (*uuid.UUID, error) {
	found, err := b.tx.RunApprovals(ctx, b.lookup, *b.call.ruling.version, b.call.ruling.rule())
	if err != nil {
		return nil, err
	}
	for i := range found {
		g := &found[i]
		if g.Decision.Scope == journal.GateScopeRunTool && b.call.ruling.Ambiguous {
			continue // another rule may ask for this call, and a user approved none of its calls
		}
		if g.Decision.Scope == journal.GateScopeRunToolArgs {
			if covers, err := b.covers(ctx, g); err != nil {
				return nil, err
			} else if !covers {
				continue
			}
		}
		holder, err := b.tx.Step(ctx, g.RunID, g.Seq)
		if err != nil {
			return nil, err
		}
		if same, err := b.sameUpstream(ctx, *holder.ExecutorID); err != nil {
			return nil, err
		} else if same {
			return &g.ID, nil
		}
	}
	return nil, nil
}

// checkEdits applies the policy version of the run to the arguments that a user put in place of
// those of the call. They are new to it: gates.Decide checked them for the run that held the gate
// then, and the run of a call that adopted the decision can have another version. refusal is why the
// call does not run, or "". A read whose edited arguments make a write is one from now on, so it never
// runs twice in silence.
func (b *beginning) checkEdits(ctx context.Context, st *journal.Step, edited journal.PayloadRef) (refusal string, err error) {
	args, err := b.tx.Value(ctx, edited)
	if err != nil {
		return "", err
	}
	readOnlyHint, err := b.countedAsRead(ctx, st)
	if err != nil {
		return "", err
	}
	d, found, err := policy.ForStep(ctx, b.tx, b.run, st, args, readOnlyHint)
	if err != nil || !found {
		return "", err
	}
	if d.Verdict == policy.VerdictDeny {
		return fmt.Sprintf("This call did not run: a person edited its arguments, and the policy in Continua denies the edited ones "+
			"(%s, version %d).", d.By(), *b.run.PolicyVersion), nil
	}
	if d.Effect == journal.StepEffectWrite {
		st.Effect = journal.StepEffectWrite
	}
	return "", nil
}

// countedAsRead reports whether the step is a read because its begin said so (Call.EffectHint), and no
// rule. The step does not keep the hint.
func (b *beginning) countedAsRead(ctx context.Context, st *journal.Step) (bool, error) {
	if st.Effect != journal.StepEffectRead {
		return false, nil
	}
	args, err := b.tx.Value(ctx, *st.Input)
	if err != nil {
		return false, err
	}
	d, _, err := policy.ForStep(ctx, b.tx, b.run, st, args, false)
	return d.Effect == journal.StepEffectWrite, err
}

// denied makes a failed step for a call that the policy denies.
func (b *beginning) denied(ctx context.Context) (Answer, error) {
	st, err := b.newStep(ctx)
	if err != nil {
		return Answer{}, err
	}
	reason := fmt.Sprintf("This call did not run: the policy in Continua denies it (%s, version %d).",
		b.call.ruling.By(), *b.call.ruling.version)
	st.Status, st.Error, st.EndedAt, st.Diverged = journal.StepStatusFailed, &reason, st.StartedAt, b.diverged
	return b.insertEnded(ctx, st)
}

// hold puts what the policy says about an approval into a new gate for the call. The gate of the
// policy itself waits and ends as the policy says. The gate of a replay always denies on timeout:
// it holds a call that may repeat a recorded write. An approval that comes after the time of the
// policy would be too late there too.
func (r *ruling) hold(g *journal.Gate, now time.Time) {
	if r.Verdict != policy.VerdictRequireApproval {
		return
	}
	g.PolicyVersion, g.PolicyRule = r.version, r.rule()
	expires := now.Add(r.GateTimeout)
	switch {
	case g.Kind == journal.GateKindApproval && g.OriginRunID == g.RunID:
		g.OnTimeout, g.ExpiresAt = r.OnTimeout, expires
	case r.OnTimeout == journal.GateTimeoutDeny && expires.Before(g.ExpiresAt):
		g.ExpiresAt = expires
	}
}

// coveredBy reports whether the call can run the step st again without a new verdict. The verdict,
// or the approval, that let the step run was about its arguments, so it covers each further attempt
// with the same ones: one approval runs one step. Other arguments can have another verdict. They
// are other ones for a read with a name, and can be for a call whose hash leaves some out.
func (b *beginning) coveredBy(st *journal.Step) bool {
	return b.call.ruling.Verdict == policy.VerdictAllow || b.sameArgs(st) && !b.call.ruling.ignores
}

// neverRan reports whether the step failed because its call was not allowed to run: the policy
// denied it, or its gate was rejected or expired.
//
// A later pass gets this denial as any other recorded error, also for a named SDK step with other
// arguments: the step with the name is the same one. A new step in its place would put the pass on
// its own for the name (rule 3 of beginning.answer), and its later writes could run twice. To
// decide the step anew, a user forks the run before it, or starts a new run after a change of the
// policy.
func neverRan(st *journal.Step) bool {
	return st.Status == journal.StepStatusFailed && st.Attempt == 0 && st.SourceSeq == nil
}

// refused fails the step of a call that a gate held and that does not run. So a new pass of the
// run gets the reason for its equal write too, and no new gate.
func (b *beginning) refused(ctx context.Context, st *journal.Step, reason string) (Answer, error) {
	now := b.tx.Now()
	st.Status, st.Error, st.EndedAt = journal.StepStatusFailed, &reason, &now
	updated, err := b.tx.UpdateStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	if err := b.closeSpan(ctx, &updated); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &updated)
}

// timedOut denies the call of a gate that expired without a decision, and denies on timeout. It is
// the end of the step, so it is written, whenever the caller comes back: with a claim, or with its
// begin again. stored is the status of the gate in the journal. A write in doubt may have run, so
// its step stays in doubt.
func (b *beginning) timedOut(ctx context.Context, st *journal.Step, gate *journal.Gate, stored journal.GateStatus) (Answer, error) {
	reason := expired(st, gate)
	if st.Status != journal.StepStatusAwaitingGate {
		return deny(st, reason), nil
	}
	if stored == journal.GateStatusPending {
		if _, err := b.tx.UpdateGate(ctx, gate.ID, stored, func(g *journal.Gate) { g.Status = journal.GateStatusExpired }); err != nil {
			return Answer{}, err
		}
	}
	return b.refused(ctx, st, reason)
}
