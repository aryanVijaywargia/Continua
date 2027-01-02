package calls

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// undo is the undo of a step that completes, prepared before the transaction that stores it.
type undo struct {
	state journal.UndoState
	spec  *journal.UndoSpec
	args  *journal.PreparedPayload
}

// prepareUndo finds the undo of a step that completes with this result, in the policy version of
// its run, and fills its arguments (design 5.1, #601). Only a write that ran and gave a result
// has one, whoever reports the result and whenever it comes:
//
//   - A call that failed without a result, was abandoned or was denied has none.
//   - A step in doubt has none until its result arrives.
//   - A step that served a recorded result had no effect of its own (serve), so it has none. A
//     step that a later pass resumed keeps its own.
//   - A step that runs again (runAgain) has the undo of the run that completes it, with the
//     arguments of that run.
//   - A model call and a compensation have none.
//
// The arguments are those that went upstream: the ones of an approval with edits, when the step
// has them. The claim of a supply_result completes a write in doubt too, and stores the undo for
// the supplied result (prepareSupplied). A use_recorded serves a recorded one.
//
// It reads outside of the transaction, because the arguments and the policy can be large. The
// call holds the step, so neither its arguments nor the policy version of its run change until
// it completes. It never fails: a completion stores its result in any case, and a user has to
// undo the step by hand when its undo could not be read.
func prepareUndo(ctx context.Context, engine *supervisor.Supervisor, runID uuid.UUID, seq int64, c *Completion) undo {
	if c.Result == nil {
		return undo{state: journal.UndoStateNone}
	}
	prepared, err := readUndo(ctx, engine, runID, seq, c)
	if err != nil {
		slog.WarnContext(ctx, "engine_undo_not_read", "run_id", runID, "seq", seq, "error", err)
		manual := policy.ByHand(&journal.UndoSpec{}, "Continua could not read what the policy says about the undo of this call.")
		return undo{state: manual.State, spec: manual.Spec}
	}
	return prepared
}

// errSuppliedNow reports that a user supplied the result of a write in doubt after the claim
// looked for one. The claim then starts again, and prepares the undo.
var errSuppliedNow = errors.New("the result was supplied during the claim")

// completesInDoubt reports whether the claim of the decision on the gate completes the step: it
// is a write in doubt, and a user supplied the result that it gave.
func completesInDoubt(st *journal.Step, gate *journal.Gate) bool {
	return st.Status == journal.StepStatusInDoubt && gate.Status == journal.GateStatusApproved &&
		gate.Decision.Verdict == journal.GateVerdictSupplyResult
}

// prepareSupplied is prepareUndo for the claim of a decision that completes the step
// (completesInDoubt). It returns nil when there is no such decision yet, or none at all.
func prepareSupplied(ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, seq int64) (*undo, error) {
	reads, err := engine.Journal(ctx)
	if err != nil {
		return nil, err
	}
	st, err := reads.Step(ctx, runID, seq)
	if errors.Is(err, journal.ErrNotFound) || err == nil && st.GateID == nil {
		return nil, nil // the claim refuses a step that is not there
	}
	if err != nil {
		return nil, err
	}
	gate, err := reads.GetGate(ctx, projectID, *st.GateID)
	if errors.Is(err, journal.ErrNotFound) || err == nil && !completesInDoubt(&st, &gate) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	result, err := reads.Value(ctx, *gate.Decision.SuppliedOutput)
	if err != nil {
		return nil, err
	}
	prepared := prepareUndo(ctx, engine, runID, seq, &Completion{Result: result})
	return &prepared, nil
}

func readUndo(ctx context.Context, engine *supervisor.Supervisor, runID uuid.UUID, seq int64, c *Completion) (undo, error) {
	none := undo{state: journal.UndoStateNone}
	reads, err := engine.Journal(ctx)
	if err != nil {
		return undo{}, err
	}
	run, err := reads.Run(ctx, runID)
	if errors.Is(err, journal.ErrNotFound) || err == nil && run.PolicyVersion == nil {
		return none, nil
	}
	if err != nil {
		return undo{}, err
	}
	st, err := reads.Step(ctx, runID, seq)
	if errors.Is(err, journal.ErrNotFound) || err == nil && (hasOutcome(&st) || !canUndo(&run, &st)) {
		return none, nil
	}
	if err != nil {
		return undo{}, err
	}
	doc, err := policy.Version(ctx, reads, *run.PolicyVersion)
	if err != nil {
		return undo{}, err
	}
	sent := st.Input
	if st.EffectiveInput != nil {
		sent = st.EffectiveInput
	}
	args, err := reads.Value(ctx, *sent)
	if err != nil {
		return undo{}, err
	}
	server, tool := policy.Names(&st)
	found := doc.Undo(&policy.Write{
		Server: server, Tool: tool, Args: args, Result: c.Result, MCP: st.Kind == journal.StepKindMCP, IsError: c.IsError,
	})
	prepared := undo{state: found.State, spec: found.Spec}
	if found.Args != nil {
		if prepared.args, err = journal.PreparePayload(found.Args); err != nil {
			return undo{}, err
		}
	}
	return prepared, nil
}

// canUndo reports whether the step can have an undo: it is a write of a run with a policy, and
// the policy can have a rule for it.
func canUndo(run *journal.Run, st *journal.Step) bool {
	_, tool := policy.Names(st)
	return run.PolicyVersion != nil && st.Effect == journal.StepEffectWrite && tool != ""
}

// record gives the undo to the step of the run that completes in this transaction. The caller
// then writes the step.
func (u *undo) record(ctx context.Context, tx *journal.Tx, run *journal.Run, st *journal.Step) error {
	if u.spec == nil || !canUndo(run, st) {
		return nil // the step keeps UndoStateNone
	}
	spec := *u.spec // the transaction can run more than once
	spec.PolicyVersion = *run.PolicyVersion
	if u.args != nil {
		ref, err := tx.PutPayload(ctx, u.args)
		if err != nil {
			return err
		}
		spec.Args = &ref
	}
	st.UndoState, st.UndoSpec = u.state, &spec
	return nil
}
