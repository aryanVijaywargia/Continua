package calls

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	plans "github.com/aryanvijaywargia/continua/internal/engine/undo"
)

// Claimant is the caller that claims the decision on a gate: a call whose begin was answered
// with ActionWait, and its executor.
type Claimant struct {
	ClientCallID string
	ExecutorID   string
	// PassID is the pass of the executor for a call that waits as an MCP task, else "". The executor
	// can be another one than the one that began the call (ofTask).
	PassID string
}

// The reasons to deny a claim.
const (
	rejectedReason  = "This call did not run: it was rejected in Continua."
	cancelledReason = "This call did not run: its gate was cancelled before a decision."
	// claimedReason is for a call that waited on the gate of a write in doubt when another
	// waiting call claimed the decision, and has no outcome yet.
	claimedReason = "This call did not run: another call that waited for the same decision runs it."
)

// Claim waits until the gate that the call waits on is decided, claims the decision in one
// transaction and answers as Begin does. It answers ActionWait when wait passes first, or the
// server stops. A claim that the caller sends again gets the same answer.
//
// The caller holds the step of a divergence or approval gate. The step of an in_doubt gate
// stays with the call that may have run until somebody claims the decision (inDoubt), so there
// the caller is one that waits on it, and the claim gives it the step. The first claim wins.
//
// The gate becomes consumed with every decision but a rejection. So an approval runs a call
// once: when the caller dies after the claim, the write is in doubt again and gets a new gate.
// The step of a rejected write in doubt stays in doubt, because it may have run: no equal call
// of the run gets past the rejected gate.
//
// A caller that is gone, or that withdrew the call (Withdraw), claims nothing any more: a later
// equal call takes its gate over (adoptedOf).
func Claim(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, seq int64, c Claimant, wait time.Duration,
) (Answer, error) {
	if c.ClientCallID == "" || c.ExecutorID == "" {
		return Answer{}, fmt.Errorf("%w: client_call_id and executor_id are required", ErrInvalidCall)
	}
	until := time.Now().Add(wait)
	for {
		if _, err := engine.AwaitLiveness(ctx, c.ExecutorID); err != nil {
			return Answer{}, err
		}
		supplied, err := prepareSupplied(ctx, engine, projectID, runID, seq)
		if err != nil {
			return Answer{}, err
		}
		var answer Answer
		err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
			// In the transaction, as in begin: the claim can make a step run.
			if engine.Liveness(c.ExecutorID) != supervisor.LivenessLive {
				return notAttached(ctx, tx, c.ExecutorID)
			}
			if err := notWithdrawn(ctx, tx, c.ExecutorID, c.ClientCallID); err != nil {
				return err
			}
			run, err := projectRun(ctx, tx, projectID, runID)
			if err != nil {
				return err
			}
			if err := holdsRun(ctx, tx, run.ID, c.ExecutorID); err != nil {
				return err
			}
			if ended(&run) && c.PassID == "" {
				return runEnded(&run)
			}
			if answer, err = claim(ctx, tx, engine, &run, seq, c, supplied); err != nil {
				return err
			}
			// In the transaction, as in begin: a damaged value undoes the claim.
			answer.Value, err = value(ctx, tx, &answer, nil)
			return err
		})
		if errors.Is(err, errSuppliedNow) {
			continue
		}
		if err != nil {
			return Answer{}, err
		}
		if answer.Action != ActionWait {
			return answer, nil
		}
		gate, err := gates.Wait(ctx, engine, projectID, answer.Gate.ID, time.Until(until))
		if errors.Is(err, journal.ErrNotFound) {
			continue // a call of another project took the gate over, and the step tells it
		}
		if err != nil || gate.Status == journal.GateStatusPending {
			return answer, err
		}
	}
}

func claim(
	ctx context.Context, tx *journal.Tx, engine *supervisor.Supervisor, run *journal.Run, seq int64, c Claimant, supplied *undo,
) (a Answer, err error) {
	st, err := tx.Step(ctx, run.ID, seq)
	if err != nil {
		return Answer{}, err
	}
	notHeld := fmt.Errorf("step %d of run %s: %w", seq, run.ID, ErrNotHeld)
	if st.PassID == nil {
		return Answer{}, notHeld // a compensation
	}
	holds := equal(st.ClientCallID, &c.ClientCallID)
	passID := *st.PassID
	switch {
	case c.PassID != "" && holds:
		passID = c.PassID
	case c.PassID != "":
		if passID, err = taskCall(ctx, tx, &st, c); err != nil {
			return Answer{}, err
		}
	case !holds:
		var denied int64
		if passID, denied, err = tx.DeniedCall(ctx, run.ID, c.ClientCallID); errors.Is(err, journal.ErrNotFound) {
			return Answer{}, notHeld
		} else if err != nil {
			return Answer{}, err
		} else if denied != seq {
			return Answer{}, notHeld
		}
	}
	b := newBeginning(tx, engine, run, &newCall{
		Call: &Call{
			ClientCallID: c.ClientCallID, ExecutorID: c.ExecutorID, PassID: passID,
			Kind: st.Kind, Server: st.Server, Tool: st.Tool, StepName: st.StepName, JSONRPCID: st.JSONRPCID,
			// Each poll of a task says later whether its agent got the outcome.
			ConfirmsErrors: c.PassID != "",
		},
		// Only a begin evaluates the policy: a decision of a user is about this call already.
		ruling:   ruling{Decision: policy.Decision{Verdict: policy.VerdictAllow, Effect: st.Effect}},
		argsHash: *st.ArgsHash,
		key:      st.StepKey[:strings.LastIndexByte(st.StepKey, '#')],
	}, true)
	found, given := false, false
	if c.PassID != "" {
		b.call.PassID = c.PassID
		if a, found, err = b.ofTask(ctx, &st, holds); err != nil {
			return Answer{}, err
		}
	}
	switch {
	case found:
		given = true
	case st.Status == journal.StepStatusAwaitingGate, st.Status == journal.StepStatusInDoubt && st.GateID != nil:
		a, err = b.decided(ctx, &st, holds, supplied)
		given = true
	case holds:
		a, err = b.answerFor(ctx, &st) // the claim comes again, maybe late
	default:
		a, err = b.settled(ctx, &st)
		given = true
	}
	// As in begin: the session can end before the agent has the outcome. The agent of a task can also
	// make the call again and not poll. Then the outcome of an equal call that has the step now is not
	// lost: that one got it.
	if err == nil && given && equal(a.Step.ClientCallID, &c.ClientCallID) && b.tellsRead(&a) {
		if err := tx.KeepUnreadAnswer(ctx, &a.Step, c.ClientCallID, c.ExecutorID); err != nil {
			return Answer{}, err
		}
	}
	// The gate of a superseded step is of another call. A task that runs learns its tool from the gate.
	if err == nil && (a.Action == ActionDeny || a.Action == ActionExecute) && st.GateID != nil && st.Status != journal.StepStatusSuperseded {
		gate, err := tx.Gate(ctx, *st.GateID)
		if err != nil {
			return Answer{}, err
		}
		gate.ExpireOnRead(tx.Now())
		a.Gate = &gate
	}
	return a, err
}

// settled answers a call that waited on the gate of a step that is no longer in doubt: its
// result arrived, or another call claimed the decision. The call gets the outcome that its pass
// is owed. When the write did not go upstream after all, nobody runs it, and the call can come again.
func (b *beginning) settled(ctx context.Context, st *journal.Step) (Answer, error) {
	if st.Status == journal.StepStatusAbandoned {
		return b.answerDenied(ctx, st)
	}
	owed, err := b.tx.StepsOwed(ctx, b.lookup)
	if err != nil {
		return Answer{}, err
	}
	if !hasOutcome(st) || !slices.ContainsFunc(owed, func(o journal.Step) bool { return o.Seq == st.Seq }) {
		return deny(st, claimedReason), nil
	}
	if err := b.tx.DropDeniedCall(ctx, st.RunID, b.call.ClientCallID); err != nil {
		return Answer{}, err
	}
	st.Resumed = true
	a, err := b.take(ctx, st)
	b.repeats(&a)
	return a, err
}

// decided claims the decision on the gate of the step, or answers that there is none yet.
// holds is true when the step is of the call. supplied is the undo of prepareSupplied.
func (b *beginning) decided(ctx context.Context, st *journal.Step, holds bool, supplied *undo) (Answer, error) {
	gate, err := b.tx.Gate(ctx, *st.GateID)
	if err != nil {
		return Answer{}, err
	}
	stored := gate.Status
	gate.ExpireOnRead(b.tx.Now())
	verdict := journal.GateVerdictApprove // of a gate that allows the call on timeout
	switch gate.Status {
	case journal.GateStatusPending:
		return Answer{Step: *st, Action: ActionWait, Gate: &gate}, nil
	case journal.GateStatusRejected:
		return b.rejected(ctx, st, &gate)
	case journal.GateStatusCancelled:
		return deny(st, cancelledReason), nil
	case journal.GateStatusConsumed:
		return deny(st, inDoubtReason), nil
	case journal.GateStatusExpired:
		if gate.OnTimeout == journal.GateTimeoutDeny {
			return b.timedOut(ctx, st, &gate, stored)
		}
	case journal.GateStatusApproved:
		verdict = gate.Decision.Verdict
	}
	if completesInDoubt(st, &gate) && supplied == nil {
		return Answer{}, errSuppliedNow
	}
	var edited *journal.PayloadRef
	if gate.Decision != nil {
		edited = gate.Decision.EditedInput
	}
	if edited != nil {
		// The gate stays approved. Nothing takes it over from a failed step, so the next equal call asks.
		if refusal, err := b.checkEdits(ctx, st, *edited); err != nil {
			return Answer{}, err
		} else if refusal != "" {
			return b.refused(ctx, st, refusal)
		}
	}
	if _, err := b.tx.UpdateGate(ctx, gate.ID, stored, func(g *journal.Gate) {
		g.Status, g.ConsumedRunID, g.ConsumedSeq = journal.GateStatusConsumed, &st.RunID, &st.Seq
	}); err != nil {
		return Answer{}, err
	}
	// The call gets an answer now, so its pass is owed nothing more for the step.
	if err := b.tx.DropDeniedCall(ctx, st.RunID, b.call.ClientCallID); err != nil {
		return Answer{}, err
	}
	if !holds {
		if err := b.takeCall(ctx, st); err != nil {
			return Answer{}, err
		}
		st.ClientCallID, st.PassID = &b.call.ClientCallID, &b.call.PassID
	}
	st.ExecutorID, st.PassID = &b.call.ExecutorID, &b.call.PassID
	if verdict == journal.GateVerdictUseRecorded || verdict == journal.GateVerdictSupplyResult {
		return b.answered(ctx, st, &gate, holds, supplied)
	}
	if verdict == journal.GateVerdictGoLive {
		b.run.ReplayReleased = true
		if *b.run, err = b.tx.UpdateRun(ctx, b.run); err != nil {
			return Answer{}, err
		}
	}
	if st.Status == journal.StepStatusAwaitingGate {
		// The pass begins the step itself. A step in doubt began before (runAgain).
		if err := b.tx.KeepPassCall(ctx, b.lookup, st, true); err != nil {
			return Answer{}, err
		}
	}
	now := b.tx.Now()
	st.Status, st.Error, st.StartedAt = journal.StepStatusRunning, nil, &now
	st.Attempt++
	if edited != nil {
		st.EffectiveInput = edited // an in_doubt gate takes no edits: the step keeps its own
	}
	updated, err := b.tx.UpdateStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &updated)
}

// answered gives the step the result that a user chose on its gate: the recorded one that the
// step consumes since the decision (use_recorded), or one that the user supplied. A write in
// doubt with a supplied result ran, so it is completed, with its undo. The step of another gate
// did not run.
func (b *beginning) answered(
	ctx context.Context, st *journal.Step, gate *journal.Gate, holds bool, supplied *undo,
) (Answer, error) {
	now := b.tx.Now()
	if gate.Decision.Verdict == journal.GateVerdictUseRecorded {
		recorded, err := b.tx.Step(ctx, *st.SourceRunID, *st.SourceSeq)
		if err != nil {
			return Answer{}, err
		}
		b.serves(st, &recorded)
	} else {
		status := journal.StepStatusReplayed
		if completesInDoubt(st, gate) {
			status = journal.StepStatusCompleted
			if err := supplied.record(ctx, b.tx, b.run, st); err != nil {
				return Answer{}, err
			}
		}
		st.Status, st.Output, st.Error, st.IsError = status, gate.Decision.SuppliedOutput, nil, false
	}
	st.EndedAt, st.Resumed = &now, !holds
	updated, err := b.tx.UpdateStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	if err := plans.Ended(ctx, b.tx, &updated); err != nil {
		return Answer{}, err
	}
	if err := b.closeSpan(ctx, &updated); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &updated)
}

// rejected denies the call. A step that did not run fails (refused).
func (b *beginning) rejected(ctx context.Context, st *journal.Step, gate *journal.Gate) (Answer, error) {
	reason := rejectedReason
	if gate.Kind == journal.GateKindInDoubt {
		reason = heldBy(st) + "It does not run again: that was rejected in Continua."
		if st.StepName != nil {
			reason += " No call with this step name runs in the run any more."
		}
	}
	if comment := gate.Decision.Comment; comment != nil && *comment != "" {
		reason += " The comment: " + *comment
	}
	if st.Status == journal.StepStatusInDoubt {
		return deny(st, reason), nil
	}
	return b.refused(ctx, st, reason)
}
