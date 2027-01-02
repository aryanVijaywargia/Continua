package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// beginning is one begin in its transaction.
type beginning struct {
	tx     *journal.Tx
	engine *supervisor.Supervisor
	run    *journal.Run
	call   *newCall
	// lookup is the call for the lookups of the steps of other passes.
	lookup *journal.PassCall
	// waited is true after the wait for the passes of live, the other live executors that
	// have the same call.
	waited bool
	live   []string
	// lost is true after the wait for a session that is gone, and did not say whether the agent
	// got its answer (unread).
	lost bool
	// arrived is when the server got the begin, and heldSince when it first waited for the word of a
	// session whose equal call just ended (justEnded), or zero.
	arrived, heldSince time.Time
	// moved is the run that has the outcome for the call, or nil. The call belongs there.
	moved *journal.Run
	// again is true when the caller sent the begin before (repeated).
	again bool
	// diverged is true when the call missed the replay set of its run and runs anyway.
	diverged bool
	// approvedBy is the approval of an earlier call that lets the call run without a gate
	// (approvedInRun), or nil.
	approvedBy *uuid.UUID
}

func newBeginning(tx *journal.Tx, engine *supervisor.Supervisor, run *journal.Run, c *newCall, waited bool) *beginning {
	return &beginning{tx: tx, engine: engine, run: run, call: c, waited: waited, lookup: &journal.PassCall{
		RunID: run.ID, PassID: c.PassID, Key: c.key, Kind: c.Kind, Server: c.Server, Tool: c.Tool,
		StepName: c.StepName, ArgsHash: c.argsHash,
	}}
}

// answer finds or makes the step of the call, and answers for it. A pass is one life of an
// agent process. It can open many MCP sessions, also one for each call, and each session has
// its own executor. What one session of the pass got is used up for all of them.
//
// A new pass replays the history of the agents that are gone, and only of those: an agent
// lives while one of its executors does. The pass gets each recorded outcome at most once. A
// write is never dropped and never repeated in silence: when the server can be sure of
// neither, it denies the call. The first rule that applies decides:
//
//  1. repeated: a begin that the caller sends again gets the answer for its step.
//  2. owed: the pass was denied for an equal call, or did not get its answer, and the outcome
//     is known now. It gets it, with a note (recorded).
//  3. Began: the pass began a step for this call itself and did not abandon it, so it is
//     past the history of the call and on its own. It gets no outcome of another pass any
//     more: go on with rule 7. The same after it ran a read of a gone agent again.
//  4. sameOccurrence: the step of a gone agent with the arguments and the number of the call.
//  5. leftOver: the oldest outcome of a gone agent for these arguments at any other number.
//  6. otherArguments: for a step with a name, the one of a gone agent with the same number
//     and other arguments, unless the pass is on its own for the name or was denied for it.
//     A read does not get the outcome of a read with other arguments: it runs.
//  7. heldUp: a write that may have run, in another pass or for another call of this one,
//     is denied, or waits on the in_doubt gate of a step in doubt (inDoubt). One that a live
//     agent made too waits for that agent a moment. One that the agent cancelled in another
//     session, or that just ended there, waits until that session said how it ended.
//  8. begun: the call runs, as a new step. In a replay run the replay set decides first
//     (replayed): the call can get a recorded outcome, or wait on a divergence gate. Then the
//     policy of the run does (ruled): it can deny the call, or ask for an approval. A call
//     that was made before and waited for a decision takes its gate over (adopted, gated), and
//     an approval for the rest of the run covers a later call (approvedInRun).
//
// A step in doubt of rules 4 and 6 is a write that may have run: the call waits on its in_doubt
// gate, or runs it again when it is idempotent (inDoubt). A read of a gone agent runs again.
//
// The outcome of rules 4 to 6 can be one that this agent got already, when its executor cannot
// tell (maybeSameAgent). Then the call is denied, and the next equal one gets it by rule 2.
//
// An abandoned step did not run, so no rule gives it to a call. A write whose caller lost the
// answer (Completion.OutcomeUnknown) is in doubt, and its pass counts as denied for it. So does
// a pass whose MCP session ended before the answer (Completion.Undelivered), or before the
// answer to the begin (Withdraw): an answer that the agent did not get does not use up the
// outcome.
//
// Rule 3 has a price. A write that runs beside a pass that died unseen (leaveWait) puts the
// new pass on its own, and its next equal calls run too.
func (b *beginning) answer(ctx context.Context) (Answer, error) {
	if a, found, err := b.repeated(ctx); found || err != nil {
		return a, err
	}
	if err := b.tx.TouchRun(ctx, b.run.ID); err != nil {
		return Answer{}, err
	}
	onItsOwn, err := b.tx.Began(ctx, b.lookup, false)
	if err != nil {
		return Answer{}, err
	}
	rules := []func(context.Context) (Answer, bool, error){b.owed}
	if !onItsOwn {
		rules = append(rules, b.sameOccurrence, b.leftOver, b.otherArguments)
	}
	for _, find := range append(rules, b.heldUp) {
		if a, found, err := find(ctx); found || err != nil {
			return a, err
		}
	}
	return b.begun(ctx)
}

// repeated answers a begin that the caller sent before, for its step as it is now. It
// changes nothing and takes no decision: only a claim does (#588). But it fails the step of a gate
// that nobody decided in time (timedOut).
func (b *beginning) repeated(ctx context.Context) (a Answer, found bool, err error) {
	for _, known := range []struct {
		step   func(ctx context.Context, runID uuid.UUID, clientCallID string) (journal.Step, error)
		answer func(context.Context, *journal.Step) (Answer, error)
	}{
		{b.tx.StepByClientCallID, b.answerHolder},
		{b.tx.TakenStep, b.answerFormerHolder},
		{b.tx.DeniedStep, b.answerDenied},
	} {
		st, err := known.step(ctx, b.run.ID, b.call.ClientCallID)
		if errors.Is(err, journal.ErrNotFound) {
			continue
		}
		if err != nil {
			return Answer{}, false, err
		}
		if !b.sameCall(&st) {
			return Answer{}, false, b.reused()
		}
		b.again = true
		a, err := known.answer(ctx, &st)
		return a, true, err
	}
	return Answer{}, false, nil
}

// reused reports that another call has the id of this one, and would get its answer.
func (b *beginning) reused() error {
	return fmt.Errorf("%s of run %s: %w", b.call.ClientCallID, b.run.ID, ErrCallIDReused)
}

func (b *beginning) answerHolder(ctx context.Context, st *journal.Step) (Answer, error) {
	// A step that the call resumed, or took over to run it again, keeps the occurrence that the
	// call before it counted.
	if !equal(st.ExecutorID, &b.call.ExecutorID) || !equal(st.PassID, &b.call.PassID) ||
		!st.Resumed && st.Attempt <= 1 && !equal(st.Occurrence, &b.call.Occurrence) {
		return Answer{}, b.reused()
	}
	a, err := b.answerFor(ctx, st)
	if err != nil || a.Action != ActionReplay && !a.Recorded || !st.Resumed {
		return a, err
	}
	// The pass was owed the outcome when it was denied for the step: the answer says so again.
	denied, err := b.tx.StepsDenied(ctx, b.lookup)
	if err != nil {
		return Answer{}, err
	}
	if slices.ContainsFunc(denied, func(d journal.Step) bool { return d.Seq == st.Seq }) {
		b.repeats(&a)
	}
	return a, nil
}

func (b *beginning) answerFormerHolder(ctx context.Context, st *journal.Step) (Answer, error) {
	if hasOutcome(st) && b.sameArgs(st) {
		return b.answerFor(ctx, st)
	}
	return deny(st, "A later pass of the run took this call over."), nil
}

func (b *beginning) answerDenied(ctx context.Context, st *journal.Step) (Answer, error) {
	const was = "The same call was in doubt when this one began, so this one was denied. "
	switch {
	case st.Status == journal.StepStatusAbandoned && b.call.StepName == nil:
		return deny(st, was+"It did not run after all. "+MakeAgain), nil
	case !hasOutcome(st):
		return b.answerFor(ctx, st)
	case !b.sameArgs(st):
		return deny(st, notToldApart), nil
	}
	if _, err := b.tx.GivenAway(ctx, b.lookup); err == nil {
		return deny(st, givenAway), nil
	} else if !errors.Is(err, journal.ErrNotFound) {
		return Answer{}, err
	}
	if same, err := b.maybeSameAgent(ctx, st); err != nil {
		return Answer{}, err
	} else if same && *st.PassID != b.call.PassID {
		return deny(st, maybeGot), nil
	}
	return deny(st, was+"Its outcome is known now. "+MakeAgain), nil
}

// MakeAgain ends the reason for a denial that is over: the same call, made again with a new
// id, gets another answer.
const MakeAgain = "Make the call again."

// The reasons to deny a write with a name.
const (
	// givenAway is for a call whose outcome another call of the pass got.
	givenAway = "Another call of this pass with the same step name got the recorded outcome of this call, because " +
		"their order changed. This call ran before, so it does not run again. Give each step its own name."
	// notToldApart is for a pass that was denied for the name.
	notToldApart = "This pass was denied for a step with this name, so the calls of that name can no longer be told " +
		"apart. This call may have run before, so it does not run in this pass. A new pass can make it again when the " +
		"outcome of that step is known."
)

// sameOccurrence gives the call the step that an earlier pass left for it: the first one
// with its arguments and occurrence whose executor is gone.
func (b *beginning) sameOccurrence(ctx context.Context) (Answer, bool, error) {
	return b.atOccurrence(ctx, true)
}

// otherArguments is sameOccurrence for a step with a name: with other arguments it is the
// same step too, while the numbers of the pass can be those of the earlier one. They no
// longer are after the pass began a step of the name itself, or was denied for the name and
// counted that call.
func (b *beginning) otherArguments(ctx context.Context) (Answer, bool, error) {
	if b.call.StepName == nil {
		return Answer{}, false, nil
	}
	if onItsOwn, err := b.tx.Began(ctx, b.lookup, true); onItsOwn || err != nil {
		return Answer{}, false, err
	}
	if denied, err := b.tx.StepsDenied(ctx, b.lookup); len(denied) > 0 || err != nil {
		return Answer{}, false, err
	}
	return b.atOccurrence(ctx, false)
}

func (b *beginning) atOccurrence(ctx context.Context, sameArgs bool) (a Answer, found bool, err error) {
	steps, err := b.tx.StepsByOccurrence(ctx, b.lookup, b.call.Occurrence)
	if err != nil {
		return Answer{}, false, err
	}
	for i := range steps {
		st := &steps[i]
		// A step that did not go upstream leaves no outcome. Its gate is for adopted.
		open := st.Status == journal.StepStatusRunning || st.Status == journal.StepStatusInDoubt
		if st.ExecutorID == nil || !b.sameCall(st) || b.sameArgs(st) != sameArgs || !open && !leavesOutcome(st) {
			continue
		}
		if left, err := b.left(ctx, st); err != nil {
			return Answer{}, false, err
		} else if !left {
			continue
		}
		if hasOutcome(st) && !sameArgs && st.Effect == journal.StepEffectRead && b.call.effect() == journal.StepEffectRead {
			continue // another read can have another result, and it can run any number of times (#803)
		}
		if st.Status == journal.StepStatusRunning && !b.coveredBy(st) {
			continue // a read that ran with other arguments: this call gets a step and a verdict of its own
		}
		switch {
		case hasOutcome(st):
			a, err = b.replay(ctx, st)
		case st.Status == journal.StepStatusInDoubt:
			a, err = b.inDoubt(ctx, st)
		case st.Kind == journal.StepKindMCP && b.call.effect() == journal.StepEffectWrite:
			// Only the hint of the server said that the step is a read, and this call does not have
			// it: the tool changed since, or its agent did not list the tools. So it may have written.
			st.Status, st.Effect = journal.StepStatusInDoubt, journal.StepEffectWrite
			a, err = b.inDoubt(ctx, st)
		default:
			// A read runs again. The call can be a write for this pass.
			if a, found, err := b.heldUp(ctx); found || err != nil {
				return a, found, err
			}
			a, err = b.runAgain(ctx, st)
		}
		return a, true, err
	}
	return Answer{}, false, nil
}

// left reports whether the step of another pass is left for the call: its agent is gone, or
// only used its outcome for a call with other arguments than those that ran. An agent whose
// session ended can have others.
func (b *beginning) left(ctx context.Context, st *journal.Step) (bool, error) {
	if st.Resumed && st.Diverged && b.sameArgs(st) {
		return true, nil
	}
	if gone, err := b.gone(*st.ExecutorID); !gone || err != nil {
		return false, err
	}
	if same, err := b.maybeSameAgent(ctx, st); same || err != nil {
		return same, err
	}
	executor, err := b.tx.Executor(ctx, *st.ExecutorID)
	if err != nil || executor.CaptureGroup == nil {
		return err == nil, err
	}
	others := b.engine.LiveInGroup(*executor.CaptureGroup)
	b.live = append(b.live, others...)
	return len(others) == 0, nil
}

// UnknownAgent is the capture group of an executor that cannot tell for which agent it works.
const UnknownAgent = "unknown"

// maybeSameAgent reports whether the agent of the step, which is of another pass, can be the
// one of the call: both executors name the same capture group, or one of them does not know
// its agent. An executor without a group has a pass_id that tells its agent for sure.
func (b *beginning) maybeSameAgent(ctx context.Context, st *journal.Step) (bool, error) {
	var groups [2]*string
	for i, id := range []string{b.call.ExecutorID, *st.ExecutorID} {
		executor, err := b.tx.Executor(ctx, id)
		if err != nil {
			return false, err
		}
		if executor.CaptureGroup == nil {
			return false, nil
		}
		groups[i] = executor.CaptureGroup
	}
	return *groups[0] == *groups[1] || *groups[0] == UnknownAgent || *groups[1] == UnknownAgent, nil
}

// gone reports whether the executor, which has the same call, is gone. It fails while
// nobody knows.
func (b *beginning) gone(executorID string) (bool, error) {
	liveness := b.engine.Liveness(executorID)
	if liveness == supervisor.LivenessUnknown {
		return false, undecidedError{executorID: executorID}
	}
	if liveness == supervisor.LivenessLive && executorID != b.call.ExecutorID {
		b.live = append(b.live, executorID)
	}
	return liveness == supervisor.LivenessGone, nil
}

// leaving fails before a write runs beside the same call of another live pass, unless the
// begin waited for that pass.
func (b *beginning) leaving() error {
	if b.waited || len(b.live) == 0 {
		return nil
	}
	return leavingError{executorIDs: b.live}
}

// recorded tells the agent that its call did not run: it can have wanted a new one.
const (
	recorded      = "This call did not run. This is the recorded result of an earlier equal call."
	recordedError = "This call did not run. This is the recorded error of an earlier equal call: "
)

// repeats says in the answer that its outcome is the one of an earlier call. An SDK program gets a
// recorded error as it is.
func (b *beginning) repeats(a *Answer) {
	switch {
	case a.Action == ActionReplay:
		a.Reason = recorded
	case a.Recorded && b.call.Kind == journal.StepKindMCP:
		a.Reason = recordedError + a.Reason
	}
}

// owed gives the call the outcome of a step for which the pass was denied, or whose answer
// it did not get: the agent makes the call again, and counts it as another occurrence. The
// executor of the step can be live, because it attached again to report the outcome, and it
// can be this one: only the server knows then that the outcome arrived.
func (b *beginning) owed(ctx context.Context) (a Answer, found bool, err error) {
	steps, err := b.tx.StepsOwed(ctx, b.lookup)
	if err != nil {
		return Answer{}, false, err
	}
	for i := range steps {
		if st := &steps[i]; b.sameCall(st) && b.sameArgs(st) && leavesOutcome(st) {
			a, err := b.resume(ctx, st)
			b.repeats(&a)
			return a, true, err
		}
	}
	return Answer{}, false, nil
}

// leftOver gives the call the oldest outcome that a gone agent left for it at any other
// occurrence. Passes do not count the same: a pass that was denied made its call more
// often, two passes that lived at the same time had the same numbers, each session of a pass
// counts from 1, and the calls of one step name can change their order.
func (b *beginning) leftOver(ctx context.Context) (a Answer, found bool, err error) {
	var oldest *journal.Step
	for passID := ""; ; {
		passID, err = b.tx.NextPassWithOutcomes(ctx, b.run.ID, passID)
		if errors.Is(err, journal.ErrNotFound) {
			break
		}
		if err != nil {
			return Answer{}, false, err
		}
		if passID == b.call.PassID {
			continue
		}
		st, err := b.tx.OldestOutcome(ctx, b.lookup, passID)
		if errors.Is(err, journal.ErrNotFound) {
			continue
		}
		if err != nil {
			return Answer{}, false, err
		}
		if left, err := b.left(ctx, &st); err != nil {
			return Answer{}, false, err
		} else if left && (oldest == nil || st.Seq < oldest.Seq) {
			oldest = &st
		}
	}
	if oldest == nil {
		return Answer{}, false, nil
	}
	a, err = b.replay(ctx, oldest)
	return a, true, err
}

// maybeGot denies a call for an outcome that its agent may have got before. The pass of the
// call is owed the outcome then. A new session of the agent can be another pass: a shim that
// does not find its agent is a pass of its own.
const maybeGot = "An equal call of this run ran before, and Continua cannot tell whether this agent made it. " +
	"This call did not run. An equal call in this MCP session gets the recorded result, and one in a new " +
	"session can be denied again. " + MakeAgain

// replay gives the call the outcome that a gone agent left. An agent that got it itself would
// lose a call that it wants, so one that may be the same agent is denied first. A call that was
// not allowed to run is no loss.
func (b *beginning) replay(ctx context.Context, st *journal.Step) (Answer, error) {
	if same, err := b.maybeSameAgent(ctx, st); err != nil {
		return Answer{}, err
	} else if same && !neverRan(st) {
		return b.deny(ctx, st, maybeGot)
	}
	return b.resume(ctx, st)
}

// resume gives the call the outcome of a step of an earlier pass.
func (b *beginning) resume(ctx context.Context, st *journal.Step) (Answer, error) {
	st.Resumed, st.Diverged = true, !b.sameArgs(st)
	if err := b.keepWhoseStep(ctx, st); err != nil {
		return Answer{}, err
	}
	return b.take(ctx, st)
}

// keepWhoseStep records whether the outcome of the step goes to a call with other arguments. The
// call with the arguments of the step ran then, so it does not run in this pass (heldUp). A claim
// does not say which arguments its call has, so this happens before the call waits.
func (b *beginning) keepWhoseStep(ctx context.Context, st *journal.Step) error {
	switch {
	case b.call.StepName == nil:
		return nil // each call has the arguments of its step
	case b.sameArgs(st):
		return b.tx.DropPassCall(ctx, b.call.PassID, st, false)
	default:
		return b.tx.KeepPassCall(ctx, b.lookup, st, false)
	}
}

// runAgain gives the call a read that ran when its executor died, or an idempotent write in
// doubt (inDoubt). The step runs with the arguments and the effect of this call: those of a
// read with a name can differ. It keeps its step key, so the idempotency key that goes upstream
// is the same. It needs no new approval (coveredBy).
//
// A write runs with the arguments that may have run, also with the ignored ones: a tool can be
// idempotent only because it knows the request id again.
func (b *beginning) runAgain(ctx context.Context, st *journal.Step) (Answer, error) {
	if st.Effect != journal.StepEffectRead && st.Status != journal.StepStatusInDoubt {
		// A gone executor has no running write: the supervisor marked it.
		return Answer{}, fmt.Errorf("step %d of run %s runs without an executor", st.Seq, st.RunID)
	}
	if st.Status == journal.StepStatusInDoubt && b.call.ruling.ignores {
		ran, err := b.tx.Value(ctx, *st.Input)
		if err != nil {
			return Answer{}, err
		}
		c := *b.call
		if c.input, err = journal.PreparePayload(ran); err != nil {
			return Answer{}, err
		}
		c.span = c.input.SpanPayload()
		b.call = &c
	}
	input, err := b.tx.PutPayload(ctx, b.call.input)
	if err != nil {
		return Answer{}, err
	}
	if st.Effect == journal.StepEffectRead && b.call.effect() == journal.StepEffectRead {
		// The pass has a new result now, so no equal read of it gets an older one (rule 3).
		if err := b.tx.KeepPassCall(ctx, b.lookup, &journal.Step{RunID: st.RunID, Seq: st.Seq, ArgsHash: &b.call.argsHash}, true); err != nil {
			return Answer{}, err
		}
	}
	now := b.tx.Now()
	st.Diverged = !b.sameArgs(st)
	if st.Diverged {
		st.EffectiveInput = nil // the edits of an approval were for the other arguments
	}
	st.Input, st.ArgsHash, st.Effect = &input, &b.call.argsHash, b.call.effect()
	st.PolicyVersion, st.PolicyRule = b.call.ruling.version, b.call.ruling.rule()
	st.Status, st.Error = journal.StepStatusRunning, nil
	st.Attempt++
	st.StartedAt = &now
	a, err := b.take(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	return a, b.openSpan(ctx, st, now)
}

// take gives the step to the call, so no other pass resumes it.
func (b *beginning) take(ctx context.Context, st *journal.Step) (Answer, error) {
	if err := b.takeCall(ctx, st); err != nil {
		return Answer{}, err
	}
	st.ClientCallID, st.ExecutorID, st.PassID = &b.call.ClientCallID, &b.call.ExecutorID, &b.call.PassID
	st.JSONRPCID = b.call.JSONRPCID
	updated, err := b.tx.UpdateStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &updated)
}

// takeCall records that the step leaves the call that holds it. An approval of the step for the rest
// of the run is for the MCP server of that call. The step has only one executor, so when the next one
// has another server, the approval is for no later call any more (approvedInRun).
func (b *beginning) takeCall(ctx context.Context, st *journal.Step) error {
	if st.ExecutorID != nil {
		if same, err := b.sameUpstream(ctx, *st.ExecutorID); err != nil {
			return err
		} else if !same {
			if err := b.tx.NarrowGateScopes(ctx, st); err != nil {
				return err
			}
		}
	}
	return b.tx.TakeCall(ctx, st)
}

// heldUp is the last check before a call runs. A write waits while an equal write of the
// run is in doubt (inDoubt), also when the executor of that one is live again: its result is
// still not known. It fails while nobody knows whether an equal write that runs is in
// doubt. A step with a name is equal with any arguments. It is denied too when another call
// of the pass got its outcome, and when the pass was denied for its name (deniedForName): then
// nothing tells whether a call that found no outcome with its arguments ran before.
func (b *beginning) heldUp(ctx context.Context) (a Answer, found bool, err error) {
	if b.call.effect() != journal.StepEffectWrite {
		return Answer{}, false, nil
	}
	open, err := b.tx.OpenWrites(ctx, b.lookup)
	if err != nil {
		return Answer{}, false, err
	}
	for i := range open {
		st := &open[i]
		switch {
		case !b.sameCall(st):
		case st.Status == journal.StepStatusInDoubt:
			a, err := b.inDoubt(ctx, st)
			return a, true, err
		case st.ExecutorID != nil:
			if _, err := b.gone(*st.ExecutorID); err != nil {
				return Answer{}, false, err
			}
			if cancelled, err := b.cancelled(ctx, st); err != nil {
				return Answer{}, false, err
			} else if cancelled {
				return Answer{}, false, unreadError{executorID: *st.ExecutorID}
			}
		}
	}
	if b.call.StepName == nil {
		if a, found, err := b.unread(ctx); found || err != nil {
			return a, found, err
		}
		if err := b.inOtherRuns(ctx); b.moved != nil || err != nil {
			return Answer{}, true, err
		}
		if err := b.justEnded(ctx, b.lookup); err != nil {
			return Answer{}, false, err
		}
		return Answer{}, false, b.leaving()
	}
	if st, err := b.tx.GivenAway(ctx, b.lookup); err == nil {
		a, err := b.deny(ctx, &st, givenAway)
		return a, true, err
	} else if !errors.Is(err, journal.ErrNotFound) {
		return Answer{}, false, err
	}
	if st, err := b.deniedForName(ctx); err != nil {
		return Answer{}, false, err
	} else if st != nil {
		a, err := b.deny(ctx, st, notToldApart)
		return a, true, err
	}
	return Answer{}, false, b.leaving()
}

// cancelled reports whether the write st, which runs in another session of the pass, is one that
// the agent cancelled (a completion without an end). The call can be the same one, made again, so
// it does not run beside it: the end of st, or the word that it is in doubt, is on its way.
func (b *beginning) cancelled(ctx context.Context, st *journal.Step) (bool, error) {
	if *st.PassID != b.call.PassID || *st.ExecutorID == b.call.ExecutorID {
		return false, nil // a session knows its own calls
	}
	denied, err := b.tx.DeniedStep(ctx, st.RunID, *st.ClientCallID)
	if errors.Is(err, journal.ErrNotFound) {
		return false, nil
	}
	return err == nil && denied.Seq == st.Seq, err
}

// justEnded holds up a write when an equal one of another session of the pass ended, or got its
// recorded outcome, less than CrossingWait before it came, or a little more: the agent gets the
// result after the end. The agent can have cancelled that one before it got the result: then its
// session says so within leaveWait, and the call gets the result (owed). A write that began after
// this call is another one. After unreadWait the call waits for no further one. The lookup is the
// call in its run, or in another run of the pass.
func (b *beginning) justEnded(ctx context.Context, lookup *journal.PassCall) error {
	now := b.tx.Now()
	if !b.heldSince.IsZero() && now.Sub(b.heldSince) >= unreadWait {
		return nil
	}
	since := b.arrived.Add(-CrossingWait - leaveWait)
	last, err := b.tx.LastOutcomes(ctx, lookup, since)
	if err != nil {
		return err
	}
	// Both the word and the call can be late on a busy machine, so the wait starts with the later
	// of the end and the call.
	wait := func(end time.Time) error {
		if end.Before(b.arrived) {
			end = b.arrived
		}
		if until := end.Add(leaveWait); now.Before(until) {
			return endedError{until: until}
		}
		return nil
	}
	for i := range last {
		st := &last[i]
		if !b.call.is(st, lookup.ArgsHash) || equal(st.ExecutorID, &b.call.ExecutorID) || st.Resumed ||
			st.Effect != journal.StepEffectWrite || st.StartedAt.After(b.arrived) {
			continue
		}
		if err := wait(*st.EndedAt); err != nil {
			return err
		}
	}
	read, err := b.tx.ReadSteps(ctx, lookup.RunID, lookup.PassID, since)
	if err != nil {
		return err
	}
	for i := range read {
		if st := &read[i]; b.call.is(&st.Step, lookup.ArgsHash) && st.HeldBy != b.call.ExecutorID && !st.StartedAt.After(b.arrived) {
			if err := wait(*st.ReadAt); err != nil {
				return err
			}
		}
	}
	return nil
}

// inOtherRuns looks for equal writes of the other sessions of the pass in other runs: each session
// can have its own, for the trace of its first call. Once the agent cancelled such a write, the
// call joins its run (resolveRun rule 3). But the word of that can be on its way, so the call waits
// as it does for a write of its own run: for one that runs (live), that just ended, or whose
// recorded outcome is on its way to the agent. It moves to the run of an outcome that is lost
// (moved).
func (b *beginning) inOtherRuns(ctx context.Context) error {
	if b.call.named {
		return nil // the caller says which run the call belongs to
	}
	unread, err := b.tx.UnreadStepsOfOtherRuns(ctx, b.run.ID, b.call.PassID)
	if err != nil {
		return err
	}
	for i := range unread {
		st := &unread[i]
		run, err := projectRun(ctx, b.tx, b.run.ProjectID, st.RunID)
		if errors.Is(err, journal.ErrNotFound) {
			continue
		} else if err != nil {
			return err
		}
		if lookup, found, err := b.lookupIn(ctx, &run); err != nil {
			return err
		} else if !found || !b.call.is(&st.Step, lookup.ArgsHash) {
			continue
		}
		if waits, lost, err := b.unreadStep(st); err != nil {
			return err
		} else if waits {
			return unreadError{executorID: st.HeldBy}
		} else if lost {
			b.moved = &run
			if err := b.tx.DenyCall(ctx, &st.Step, *st.ClientCallID, *st.PassID); err != nil {
				return err
			}
			return b.tx.DropUnreadAnswer(ctx, &st.Step, *st.ClientCallID)
		}
	}
	runs, err := b.otherRunsOfCall(ctx)
	if err != nil {
		return err
	}
	for _, runID := range runs {
		run, err := projectRun(ctx, b.tx, b.run.ProjectID, runID)
		if errors.Is(err, journal.ErrNotFound) {
			continue
		} else if err != nil {
			return err
		}
		lookup, found, err := b.lookupIn(ctx, &run)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		open, err := b.tx.OpenWrites(ctx, lookup)
		if err != nil {
			return err
		}
		for i := range open {
			st := &open[i]
			if !b.call.is(st, lookup.ArgsHash) || st.Status != journal.StepStatusRunning || !equal(st.PassID, &b.call.PassID) || st.ExecutorID == nil {
				continue
			}
			if _, err := b.gone(*st.ExecutorID); err != nil {
				return err
			}
		}
		if err := b.justEnded(ctx, lookup); err != nil {
			return err
		}
	}
	return nil
}

// otherRunsOfCall returns the newest other runs in which the pass began an equal call, by the
// arguments that count there.
func (b *beginning) otherRunsOfCall(ctx context.Context) ([]uuid.UUID, error) {
	keyings, err := b.tx.OtherKeyings(ctx, b.lookup)
	if err != nil {
		return nil, err
	}
	var runs []uuid.UUID
	searched := map[string]bool{}
	for _, keying := range keyings {
		lookup := *b.lookup
		// The pass began a call of the tool there, so the policy could be read then (unsettledRun).
		if lookup.ArgsHash, _, err = b.call.hashIn(ctx, b.tx, keying); err != nil {
			return nil, err
		}
		if searched[lookup.ArgsHash] {
			continue
		}
		searched[lookup.ArgsHash] = true
		more, err := b.tx.OtherRunsOfCall(ctx, &lookup)
		if err != nil {
			return nil, err
		}
		runs = append(runs, more...)
	}
	return runs, nil
}

// lookupIn returns the lookup for the steps of another run that are equal to the call. found is false
// when that run cannot have one.
func (b *beginning) lookupIn(ctx context.Context, run *journal.Run) (lookup *journal.PassCall, found bool, err error) {
	argsHash, found, err := b.call.hashInOther(ctx, b.tx, run.Keying())
	if !found || err != nil {
		return nil, false, err
	}
	other := *b.lookup
	other.RunID, other.ArgsHash, other.Key = run.ID, argsHash, b.call.callKey(argsHash)
	return &other, true, nil
}

// tellsRead reports whether the answer is the recorded outcome of a write, and the caller says
// later if its agent got it. A shim does, with a completion of the step (Completion.Undelivered).
// An SDK program has no second session, so nothing waits for it.
func (b *beginning) tellsRead(a *Answer) bool {
	given := a.Action == ActionReplay || a.Recorded && b.call.ConfirmsErrors
	return given && b.call.StepName == nil && a.Step.Effect == journal.StepEffectWrite
}

// unread holds up a write while an equal call of another session of the pass has a recorded
// outcome that the agent may not have: the agent can have cancelled that call and made it again.
// When that session is gone without a word (lost), the call gets the outcome.
func (b *beginning) unread(ctx context.Context) (a Answer, found bool, err error) {
	steps, err := b.tx.UnreadSteps(ctx, b.run.ID, b.call.PassID)
	if err != nil {
		return Answer{}, false, err
	}
	for i := range steps {
		st := &steps[i]
		if !b.sameCall(&st.Step) {
			continue
		}
		waits, lost, err := b.unreadStep(st)
		switch {
		case err != nil:
			return Answer{}, false, err
		case waits:
			return Answer{}, false, unreadError{executorID: st.HeldBy}
		case lost:
			a, err := b.resume(ctx, &st.Step)
			b.repeats(&a)
			return a, true, err
		}
	}
	return Answer{}, false, nil
}

// unreadStep reports whether the call waits for the session that has the recorded outcome of the
// equal step, or gets the outcome because that session is lost. Neither is true for one of the own
// session: a session answers its calls itself, so it knows what became of an equal one.
func (b *beginning) unreadStep(st *journal.UnreadStep) (waits, lost bool, err error) {
	if st.HeldBy == b.call.ExecutorID {
		return false, false, nil
	}
	gone, err := b.gone(st.HeldBy)
	lost = gone && b.lost
	return err == nil && !lost, lost, err
}

// deniedForName returns a step with the name of the call for which the pass was denied, while
// the call can be one that ran before, or while a later pass could take the call for another
// one. The call is new after the pass got the outcome of each step with the name, and when the
// pass does not count a call that got the step of an earlier call. Then the next pass counts
// the same, and finds the step also with other arguments.
func (b *beginning) deniedForName(ctx context.Context) (*journal.Step, error) {
	denied, err := b.tx.StepsDenied(ctx, b.lookup)
	if err != nil {
		return nil, err
	}
	first := slices.IndexFunc(denied, func(st journal.Step) bool { return b.sameCall(&st) })
	if first < 0 {
		return nil, nil
	}
	if each, err := b.tx.HasEachStep(ctx, b.lookup, b.call.Occurrence); !each || err != nil {
		return &denied[first], err
	}
	owed, err := b.tx.StepsOwed(ctx, b.lookup)
	if err != nil {
		return nil, err
	}
	for i := range owed {
		if st := &owed[i]; b.sameCall(st) && st.Status != journal.StepStatusAbandoned {
			return st, nil
		}
	}
	return nil, nil
}

// deny denies the call because of the step, for good: a begin that the caller sends again
// gets no other answer.
func (b *beginning) deny(ctx context.Context, st *journal.Step, reason string) (Answer, error) {
	return deny(st, reason), b.tx.DenyCall(ctx, st, b.call.ClientCallID, b.call.PassID)
}

// sameCall reports whether the step is for the same call: the same SDK step, or the same
// tool with the same arguments. Two other calls can have one call key, because a name can
// have the separators of the key and the key has only a part of the hash.
func (b *beginning) sameCall(st *journal.Step) bool { return b.call.is(st, b.call.argsHash) }

// is is sameCall for a step of any run, in which the call has the hash argsHash (hashIn).
func (c *newCall) is(st *journal.Step, argsHash string) bool {
	return st.Kind == c.Kind && equal(st.Server, c.Server) && equal(st.Tool, c.Tool) &&
		equal(st.StepName, c.StepName) && (c.StepName != nil || equal(st.ArgsHash, &argsHash))
}

func (b *beginning) sameArgs(st *journal.Step) bool { return equal(st.ArgsHash, &b.call.argsHash) }

// leavesOutcome reports whether another call can get the outcome of the step. A read that failed
// leaves none: it runs again. The queries GetOldestOutcome, GetReplayHit and GetReplayStepLeft say
// the same.
func leavesOutcome(st *journal.Step) bool {
	failedRead := st.Effect == journal.StepEffectRead && (st.IsError || st.Status == journal.StepStatusFailed)
	return hasOutcome(st) && !failedRead
}

// hasOutcome reports whether the call of the step ended, with a result or an error.
func hasOutcome(st *journal.Step) bool {
	switch st.Status {
	case journal.StepStatusCompleted, journal.StepStatusReplayed, journal.StepStatusFailed:
		return true
	default:
		return false
	}
}

func equal[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// begun makes a new step for the call. In a replay run the replay set comes first
// (replayed), and in the run of an executor without a run of its own an armed replay (armed). Then
// comes the verdict of the policy (ruled), and a decision that an equal call left (adopted). Each
// other call runs.
func (b *beginning) begun(ctx context.Context) (Answer, error) {
	for _, held := range []func(context.Context) (Answer, bool, error){b.replayed, b.armed, b.ruled, b.adopted} {
		if a, found, err := held(ctx); found || err != nil {
			return a, err
		}
	}
	st, err := b.newStep(ctx)
	if err != nil {
		return Answer{}, err
	}
	st.Status, st.Attempt, st.Diverged = journal.StepStatusRunning, 1, b.diverged
	inserted, err := b.tx.InsertStep(ctx, st)
	if err != nil {
		return Answer{}, err
	}
	if err := b.tx.KeepPassCall(ctx, b.lookup, &inserted, true); err != nil {
		return Answer{}, err
	}
	if err := b.openSpan(ctx, &inserted, *inserted.StartedAt); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, &inserted)
}

// newStep returns a new step of the call that is not inserted yet and has no status: with the
// run's next step key for the call key, and the arguments stored.
func (b *beginning) newStep(ctx context.Context) (*journal.Step, error) {
	c := b.call
	key, err := b.tx.NextStepKey(ctx, b.run.ID, c.key)
	if err != nil {
		return nil, err
	}
	input, err := b.tx.PutPayload(ctx, c.input)
	if err != nil {
		return nil, err
	}
	now := b.tx.Now()
	return &journal.Step{
		RunID: b.run.ID, StepKey: key, PassID: &c.PassID, Occurrence: &c.Occurrence,
		Kind: c.Kind, Server: c.Server, Tool: c.Tool, StepName: c.StepName, ArgsHash: &c.argsHash,
		Effect: c.effect(), Input: &input, ClientCallID: &c.ClientCallID, JSONRPCID: c.JSONRPCID,
		ExecutorID: &c.ExecutorID, UndoState: journal.UndoStateNone, SpanID: newSpanID(), StartedAt: &now,
		PolicyVersion: c.ruling.version, PolicyRule: c.ruling.rule(),
	}, nil
}

// The statuses of a step's span.
const (
	spanRunning   = "running"
	spanCompleted = "completed"
	spanFailed    = "failed"
)

// openSpan shows the step in the run's trace, running from now: a call of a tool as a tool
// span, of a model as an llm span.
func (b *beginning) openSpan(ctx context.Context, st *journal.Step, now time.Time) error {
	type engineStep struct {
		RunID   string             `json:"run_id"`
		Seq     int64              `json:"seq"`
		StepKey string             `json:"step_key"`
		Kind    journal.StepKind   `json:"kind"`
		Effect  journal.StepEffect `json:"effect"`
		// Replayed is true for a step that served the result of the recorded one, and GateID
		// names the gate that the step waits on.
		Replayed bool       `json:"replayed,omitempty"`
		GateID   *uuid.UUID `json:"gate_id,omitempty"`
		// ApprovedBy is the gate whose approval also covers this call.
		ApprovedBy *uuid.UUID `json:"approved_by_gate_id,omitempty"`
	}
	metadata, err := json.Marshal(map[string]engineStep{"engine": {
		RunID: st.RunID.String(), Seq: st.Seq, StepKey: st.StepKey, Kind: st.Kind, Effect: st.Effect,
		Replayed: st.SourceSeq != nil, GateID: st.GateID, ApprovedBy: b.approvedBy,
	}})
	if err != nil {
		return fmt.Errorf("encode the metadata of span %s: %w", st.SpanID, err)
	}
	c := b.call
	name := string(c.Kind)
	switch {
	case c.StepName != nil:
		name = *c.StepName
	case c.Tool != nil && c.Server != nil:
		name = *c.Server + "/" + *c.Tool
	case c.Tool != nil:
		name = *c.Tool
	}
	spanType := "default"
	switch c.Kind {
	case journal.StepKindMCP, journal.StepKindTool:
		spanType = "tool"
	case journal.StepKindModel:
		spanType = "llm"
	case journal.StepKindStep, journal.StepKindUndo:
	}
	parentTrace, parentSpan := c.Trace.parent()
	return b.tx.OpenStepSpan(ctx, &journal.StepSpan{
		ProjectID: b.run.ProjectID, TraceID: b.run.TraceID, SpanID: st.SpanID,
		ParentTraceID: parentTrace, ParentSpanID: parentSpan, Name: name, Type: spanType,
		Input: c.span, Metadata: metadata, Sequence: st.Seq,
		SpanState: journal.SpanState{Status: spanRunning, StartTime: now},
	})
}

// inDoubtReason denies a call for a step in doubt that has no gate.
const inDoubtReason = "This call may have run, but its result was lost. It does not run again. Check whether it took effect."

// AskTheUser ends what an executor tells the agent of a call that stays denied: the same call gets
// the same answer until somebody finds out what is true.
const AskTheUser = "Do not call the tool again. Ask the user what to do."

// The texts for the agent of a call that meets a write in doubt with an in_doubt gate.
const (
	// mayHaveRun says why the call is held: the earlier equal call is not this one.
	mayHaveRun = "An equal call may have run before, and its result was lost. "
	// checkIt keeps the agent from making the write another way, such as with another tool
	// or other arguments, which no gate would catch.
	checkIt = "Check whether it took effect, and do not do it another way."
	// WaitsInDoubt is for a call that waits on the gate, when its executor holds it no longer. Then
	// the executor also says how the call can run after the decision.
	WaitsInDoubt = mayHaveRun + "This call did not run: it waits for a decision in Continua. " + checkIt
)

// expired is the reason to deny a call whose gate expired without a decision, and denies the call
// on timeout.
func expired(st *journal.Step, gate *journal.Gate) string {
	switch gate.Kind {
	case journal.GateKindApproval:
		return "This call did not run: nobody approved it in time."
	case journal.GateKindDivergence:
		return "This call did not run: it differs from the recorded run, and nobody decided in time."
	case journal.GateKindInDoubt:
	}
	return heldBy(st) + "Nobody decided in time, so this call does not run. " + checkIt
}

// heldBy is mayHaveRun for the write in doubt st. A step with a name also holds the calls of its
// name that have other arguments.
func heldBy(st *journal.Step) string {
	if st.StepName == nil {
		return mayHaveRun
	}
	return "The call " + st.StepKey + " may have run before, and its result was lost. "
}

// inDoubt answers a call that meets an equal write in doubt: it may have run, and its result
// is lost (design 3.4). The write never runs again by itself:
//
//   - A write that the run's policy marks idempotent, with the arguments that ran, runs again
//     as a read does (runAgain). It keeps its idempotency key.
//   - Any other call waits on the in_doubt gate of the step. The first call that meets the step
//     opens the gate, and each later one waits on the same gate. A user checks the target
//     system and decides, and the first of the calls that claims the decision takes the step
//     (Claim). A step that ran after an approval and is in doubt again gets a new gate.
//
// The step stays with its call, whose late result can still settle it: that cancels the gate
// (settleGate). The pass of a call that waits counts as denied for the step, as after a
// denial, so that its next equal call gets that result.
func (b *beginning) inDoubt(ctx context.Context, st *journal.Step) (Answer, error) {
	if b.sameArgs(st) && b.coveredBy(st) {
		if retry, err := idempotent(ctx, b.tx, b.run, st); err != nil {
			return Answer{}, err
		} else if retry {
			return b.runAgain(ctx, st)
		}
	}
	if asks, err := b.asks(ctx, st); err != nil {
		return Answer{}, err
	} else if !asks {
		gate, err := b.openGate(ctx, st, journal.GateKindInDoubt, nil, st.RunID)
		if err != nil {
			return Answer{}, err
		}
		st.GateID = &gate.ID
		if *st, err = b.tx.UpdateStep(ctx, st); err != nil {
			return Answer{}, err
		}
	}
	if err := b.keepWhoseStep(ctx, st); err != nil {
		return Answer{}, err
	}
	if err := b.tx.DenyCall(ctx, st, b.call.ClientCallID, b.call.PassID); err != nil {
		return Answer{}, err
	}
	return b.answerFor(ctx, st)
}

// asks reports whether the step in doubt has a gate for that. A gate that a claim consumed is
// about the call before it ran.
func (b *beginning) asks(ctx context.Context, st *journal.Step) (bool, error) {
	if st.GateID == nil {
		return false, nil
	}
	gate, err := b.tx.Gate(ctx, *st.GateID)
	return err == nil && gate.Status != journal.GateStatusConsumed, err
}

// openGate opens a pending gate of this kind for the step, which holds it. origin is the run
// that opened it: the run of the step, or the armed replay that holds the call (armed).
func (b *beginning) openGate(
	ctx context.Context, st *journal.Step, kind journal.GateKind, candidates []int64, origin uuid.UUID,
) (journal.Gate, error) {
	input := st.Input
	if st.EffectiveInput != nil {
		input = st.EffectiveInput // a write in doubt ran with edits, and an approval sends them again
	}
	gate := b.newGate(kind, st.RunID, origin)
	gate.ProjectID, gate.Seq, gate.Server, gate.Tool = b.run.ProjectID, st.Seq, st.Server, st.Tool
	gate.ArgsHash, gate.Input, gate.Candidates = st.ArgsHash, input, candidates
	return b.tx.InsertGate(ctx, gate)
}

// newGate returns a pending gate of this kind with its terms: how long it waits, what happens then,
// and the rule of the policy that asks for it.
func (b *beginning) newGate(kind journal.GateKind, runID, origin uuid.UUID) *journal.Gate {
	gate := &journal.Gate{
		Kind: kind, Status: journal.GateStatusPending, RunID: runID, OriginRunID: origin,
		OnTimeout: journal.GateTimeoutDeny, ExpiresAt: b.tx.Now().Add(gateTimeout),
	}
	if kind != journal.GateKindInDoubt { // the policy allowed the write in doubt before it ran
		b.call.ruling.hold(gate, b.tx.Now())
	}
	return gate
}

// answerFor answers for a step as it is.
func (b *beginning) answerFor(ctx context.Context, st *journal.Step) (Answer, error) {
	switch st.Status {
	case journal.StepStatusRunning:
		return Answer{Step: *st, Action: ActionExecute}, nil
	case journal.StepStatusCompleted, journal.StepStatusReplayed:
		return Answer{Step: *st, Action: ActionReplay}, nil
	case journal.StepStatusAwaitingGate:
		return b.wait(ctx, st)
	case journal.StepStatusFailed:
		reason := "The call failed."
		if st.Error != nil {
			reason = *st.Error
		}
		a := deny(st, reason)
		a.Recorded = equal(st.ClientCallID, &b.call.ClientCallID)
		return a, nil
	case journal.StepStatusInDoubt:
		if asks, err := b.asks(ctx, st); err != nil {
			return Answer{}, err
		} else if asks {
			return b.wait(ctx, st)
		}
		return deny(st, inDoubtReason), nil
	case journal.StepStatusAbandoned:
		return deny(st, GaveUp), nil
	case journal.StepStatusSuperseded:
		return deny(st, TakenOver), nil
	case journal.StepStatusPending:
	}
	return Answer{}, fmt.Errorf("step %d of run %s has no answer for a caller: it is %s", st.Seq, st.RunID, st.Status)
}

// wait answers that the call waits on the gate of the step, as the gate is now. A gate that
// expired and denies on timeout waits for nothing any more: the call is denied.
func (b *beginning) wait(ctx context.Context, st *journal.Step) (Answer, error) {
	gate, err := b.tx.Gate(ctx, *st.GateID)
	if err != nil {
		return Answer{}, err
	}
	stored := gate.Status
	gate.ExpireOnRead(b.tx.Now())
	if gate.Status == journal.GateStatusExpired && gate.OnTimeout == journal.GateTimeoutDeny {
		return b.timedOut(ctx, st, &gate, stored)
	}
	return Answer{Step: *st, Action: ActionWait, Gate: &gate}, nil
}

func deny(st *journal.Step, reason string) Answer {
	return Answer{Step: *st, Action: ActionDeny, Reason: reason}
}
