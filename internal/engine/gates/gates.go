// Package gates is the human side of an engine v2 gate (#588): the decision on a gate,
// and the wait for it.
//
// A gate asks a human about one call: an approval, a divergence in a replay, or a call
// that may have run (journal.GateKind). The first decision wins. A decision with the
// same decision id again is the same decision and changes nothing; any other decision on
// a gate that is no longer pending fails with a ConflictError that has the gate.
//
// Expiry is checked on read. A pending gate whose expires_at passed counts as expired for
// every read; a decision on it writes expired, and fails.
//
// A decision reads the gate in the transaction that writes it, so it never writes back a
// copy of the gate that a retried call adopted in the meantime.
//
// No call waits on the gate of a compensation in doubt, so the decision takes effect at once
// (undo.Decided).
package gates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	"github.com/aryanvijaywargia/continua/internal/engine/undo"
)

// ErrInvalidDecision reports a decision whose fields do not fit its verdict or its gate.
var ErrInvalidDecision = errors.New("invalid decision")

// ConflictError reports a decision on a gate that is no longer pending: Gate is the gate
// as stored, with the first decision, or expired or cancelled without one.
type ConflictError struct{ Gate journal.Gate }

func (e *ConflictError) Error() string {
	if e.Gate.Decision != nil {
		return fmt.Sprintf("gate %s has decision %s already", e.Gate.ID, e.Gate.Decision.ID)
	}
	return fmt.Sprintf("gate %s is %s", e.Gate.ID, e.Gate.Status)
}

func (*ConflictError) Unwrap() error { return journal.ErrGateConflict }

// Decision is a human's decision on a gate.
type Decision struct {
	// ID is the decider's id for the decision: the same id again is the same decision.
	ID      string
	Verdict journal.GateVerdict
	// Scope is GateScopeOnce when it is empty. The others are for an approval that a policy asks
	// for, and go with no EditedArgs: a later call sends its own arguments, which nobody approved.
	Scope journal.GateScope
	// EditedArgs, with approve, are the arguments to send upstream in place of the
	// call's.
	EditedArgs json.RawMessage
	// Result, with supply_result, is the result to give the agent.
	Result json.RawMessage
	// CandidateSeq, with use_recorded, is the recorded step to use.
	CandidateSeq *int64
	Comment      *string
	DecidedBy    string
}

// verdicts are the verdicts that a decision can have.
var verdicts = []journal.GateVerdict{
	journal.GateVerdictApprove, journal.GateVerdictReject, journal.GateVerdictUseRecorded,
	journal.GateVerdictSupplyResult, journal.GateVerdictGoLive,
}

// scopes are the scopes that a decision can have.
var scopes = []journal.GateScope{journal.GateScopeOnce, journal.GateScopeRunToolArgs, journal.GateScopeRunTool}

// validate checks the fields that do not depend on the gate.
func (d *Decision) validate() error {
	switch {
	case !slices.Contains(verdicts, d.Verdict):
		return fmt.Errorf("%w: unknown verdict %q", ErrInvalidDecision, d.Verdict)
	case d.Scope != "" && !slices.Contains(scopes, d.Scope):
		return fmt.Errorf("%w: unknown scope %q", ErrInvalidDecision, d.Scope)
	case d.ID == "":
		return fmt.Errorf("%w: decision_id is required", ErrInvalidDecision)
	case d.DecidedBy == "":
		return fmt.Errorf("%w: the decision has no decider", ErrInvalidDecision)
	case d.EditedArgs != nil && d.Verdict != journal.GateVerdictApprove:
		return fmt.Errorf("%w: only approve takes edited_args", ErrInvalidDecision)
	case d.lasts() && d.Verdict != journal.GateVerdictApprove:
		return fmt.Errorf("%w: only approve takes the scope %s", ErrInvalidDecision, d.Scope)
	case d.lasts() && d.EditedArgs != nil:
		return fmt.Errorf("%w: edited_args are for this call alone, so they take no scope but once", ErrInvalidDecision)
	case (d.Result != nil) != (d.Verdict == journal.GateVerdictSupplyResult):
		return fmt.Errorf("%w: supply_result takes a result, and only supply_result does", ErrInvalidDecision)
	case (d.CandidateSeq != nil) != (d.Verdict == journal.GateVerdictUseRecorded):
		return fmt.Errorf("%w: use_recorded takes a candidate_seq, and only use_recorded does", ErrInvalidDecision)
	}
	return nil
}

// lasts reports whether the decision also covers later calls of the run.
func (d *Decision) lasts() bool { return d.Scope != "" && d.Scope != journal.GateScopeOnce }

// inDoubtVerdicts are the choices of design 3.4 for a call that may have run: mark it as done
// and supply its result, mark it as not done and run it live (approve), or reject it.
var inDoubtVerdicts = []journal.GateVerdict{
	journal.GateVerdictSupplyResult, journal.GateVerdictApprove, journal.GateVerdictReject,
}

// fits checks the decision against the gate it decides.
func (d *Decision) fits(g *journal.Gate) error {
	switch {
	case g.Kind == journal.GateKindApproval &&
		d.Verdict != journal.GateVerdictApprove && d.Verdict != journal.GateVerdictReject:
		return fmt.Errorf("%w: an approval gate takes approve or reject, not %s", ErrInvalidDecision, d.Verdict)
	case g.Kind == journal.GateKindInDoubt && !slices.Contains(inDoubtVerdicts, d.Verdict):
		return fmt.Errorf("%w: an in_doubt gate takes supply_result, approve or reject, not %s", ErrInvalidDecision, d.Verdict)
	case g.Kind == journal.GateKindInDoubt && d.EditedArgs != nil:
		// Other arguments make another call, which the gate is not about.
		return fmt.Errorf("%w: an in_doubt gate runs the call that may have run, so it takes no edited_args", ErrInvalidDecision)
	case d.lasts() && (g.Kind != journal.GateKindApproval || g.PolicyVersion == nil):
		return fmt.Errorf("%w: the scope %s is for an approval that a policy asks for, and gate %s is none",
			ErrInvalidDecision, d.Scope, g.ID)
	case d.CandidateSeq != nil && !slices.Contains(g.Candidates, *d.CandidateSeq):
		return fmt.Errorf("%w: step %d is not a candidate of gate %s", ErrInvalidDecision, *d.CandidateSeq, g.ID)
	}
	return nil
}

// checkEdits refuses edited arguments that the call cannot have: they are no object, by whose names
// a tool takes its arguments, or the policy of the run denies the call with them. An approval lets no
// call run that the policy denies. The claim checks the policy again (calls.Claim), because a call of
// another run can take the decision over.
func (d *Decision) checkEdits(ctx context.Context, tx *journal.Tx, g *journal.Gate) error {
	if d.EditedArgs == nil {
		return nil
	}
	run, err := tx.Run(ctx, g.RunID)
	if err != nil {
		return err
	}
	st, err := tx.Step(ctx, g.RunID, g.Seq)
	if err != nil {
		return err
	}
	if st.Kind != journal.StepKindStep && !bytes.HasPrefix(bytes.TrimSpace(d.EditedArgs), []byte("{")) {
		return fmt.Errorf("%w: the edited_args of a tool are a JSON object", ErrInvalidDecision)
	}
	decision, found, err := policy.ForStep(ctx, tx, &run, &st, d.EditedArgs, false)
	if err != nil {
		return err
	}
	if found && decision.Verdict == policy.VerdictDeny {
		return fmt.Errorf("%w: the policy denies this call with the edited_args (%s, version %d)",
			ErrInvalidDecision, decision.By(), *run.PolicyVersion)
	}
	return nil
}

// useRecorded makes the step of the gate consume the recorded step of a use_recorded decision,
// which must be unused in the run of the gate (#592). A divergence gate does not consume its
// candidates, so a later hit, or a decision on another gate, can have taken one since the gate
// opened. From now on no hit and no other decision gets it.
func (d *Decision) useRecorded(ctx context.Context, tx *journal.Tx, g *journal.Gate) error {
	if d.CandidateSeq == nil {
		return nil
	}
	seq, err := tx.ReplayConsumer(ctx, g.RunID, *d.CandidateSeq)
	switch {
	case err == nil:
		return fmt.Errorf("%w: step %d of run %s used recorded step %d already; choose another candidate",
			ErrInvalidDecision, seq, g.RunID, *d.CandidateSeq)
	case !errors.Is(err, journal.ErrNotFound):
		return err
	}
	run, err := tx.Run(ctx, g.RunID)
	if err != nil {
		return err
	}
	st, err := tx.Step(ctx, g.RunID, g.Seq)
	if err != nil {
		return err
	}
	st.SourceRunID, st.SourceSeq = run.SourceRunID, d.CandidateSeq
	_, err = tx.UpdateStep(ctx, &st)
	return err
}

// Decide records d as the decision on the project's gate with this id, and returns the
// gate. The same decision id again returns the gate as it is and changes nothing. A
// decision on a gate that is decided, expired or cancelled fails with a ConflictError.
func Decide(
	ctx context.Context, engine *supervisor.Supervisor, projectID, id uuid.UUID, d *Decision,
) (journal.Gate, error) {
	if err := d.validate(); err != nil {
		return journal.Gate{}, err
	}
	var editedArgs, result *journal.PreparedPayload
	var err error
	if d.EditedArgs != nil {
		if editedArgs, err = journal.PreparePayload(d.EditedArgs); err != nil {
			return journal.Gate{}, err
		}
	}
	if d.Result != nil {
		if result, err = journal.PreparePayload(d.Result); err != nil {
			return journal.Gate{}, err
		}
	}
	var gate journal.Gate
	var decided bool
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		stored, err := tx.Gate(ctx, id)
		if err == nil && stored.ProjectID != projectID {
			err = fmt.Errorf("gate %s: %w", id, journal.ErrNotFound)
		}
		if err != nil {
			return err
		}
		if stored.Expired(tx.Now()) {
			gate, err = tx.UpdateGate(ctx, id, journal.GateStatusPending, func(g *journal.Gate) {
				g.Status = journal.GateStatusExpired
			})
			return err
		}
		gate = stored
		if stored.Status != journal.GateStatusPending {
			return nil
		}
		if err := d.fits(&stored); err != nil {
			return err
		}
		if err := d.checkEdits(ctx, tx, &stored); err != nil {
			return err
		}
		if err := d.useRecorded(ctx, tx, &stored); err != nil {
			return err
		}
		decision, err := d.record(ctx, tx, editedArgs, result)
		if err != nil {
			return err
		}
		gate, err = tx.UpdateGate(ctx, id, journal.GateStatusPending, func(g *journal.Gate) {
			g.Status, g.Decision = journal.GateStatusApproved, decision
			if d.Verdict == journal.GateVerdictReject {
				g.Status = journal.GateStatusRejected
			}
		})
		if err != nil {
			return err
		}
		decided = true
		gate, err = undo.Decided(ctx, tx, &gate)
		return err
	})
	switch {
	case err != nil:
		return journal.Gate{}, err
	case decided, gate.Decision != nil && gate.Decision.ID == d.ID:
		return gate, nil
	}
	return journal.Gate{}, &ConflictError{Gate: gate}
}

// record stores the decision's values and returns it as the journal keeps it.
func (d *Decision) record(
	ctx context.Context, tx *journal.Tx, editedArgs, result *journal.PreparedPayload,
) (*journal.GateDecision, error) {
	decision := &journal.GateDecision{
		ID: d.ID, Verdict: d.Verdict, Scope: d.Scope, CandidateSeq: d.CandidateSeq, Comment: d.Comment,
		DecidedBy: d.DecidedBy, DecidedAt: tx.Now(),
	}
	if decision.Scope == "" {
		decision.Scope = journal.GateScopeOnce
	}
	if editedArgs != nil {
		ref, err := tx.PutPayload(ctx, editedArgs)
		if err != nil {
			return nil, err
		}
		decision.EditedInput = &ref
	}
	if result != nil {
		ref, err := tx.PutPayload(ctx, result)
		if err != nil {
			return nil, err
		}
		decision.SuppliedOutput = &ref
	}
	return decision, nil
}

// parked runs when a wait has read its gate pending and waits for a change. Tests use it
// to decide only once the wait waits.
var parked = func(uuid.UUID) {}

// Wait waits until the project's gate with this id is no longer pending, or expires, and
// returns it. It returns the pending gate when wait passes first, and when the server
// stops. It changes nothing, and wakes only when a transaction that changed a gate
// commits, or when the gate's time passes: it does not poll.
func Wait(
	ctx context.Context, engine *supervisor.Supervisor, projectID, id uuid.UUID, wait time.Duration,
) (journal.Gate, error) {
	reads, err := engine.Journal(ctx)
	if err != nil {
		return journal.Gate{}, err
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		// Every commit that changes any gate wakes every wait, and each wait reads its gate
		// again. That is on purpose: one local operator decides few gates, and a wait per
		// gate would need a registry that each write path keeps.
		changes := engine.GateChanges()
		g, err := reads.GetGate(ctx, projectID, id)
		if err != nil || g.Status != journal.GateStatusPending {
			return g, err
		}
		expiry := time.NewTimer(time.Until(g.ExpiresAt))
		parked(id)
		select {
		case <-changes:
		case <-expiry.C:
		case <-deadline.C:
			return g, nil
		case <-engine.Stopping():
			return g, nil
		case <-ctx.Done():
			expiry.Stop()
			return journal.Gate{}, ctx.Err()
		}
		expiry.Stop()
	}
}
