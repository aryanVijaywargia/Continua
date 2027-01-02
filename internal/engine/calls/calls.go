// Package calls is the call protocol of engine v2 (#455): it decides what a caller does
// with a call before the call goes upstream, and journals the result.
//
// A caller begins every call (Begin). The step, its span and the answer commit in one
// transaction, so a call that the server told a caller to execute is in the journal
// before it runs. The caller then completes it with the result (Complete).
//
// Who may run a call. The server answers Execute for a step only to the caller that holds
// it: the one whose client call id the step has. A step begins to run only for an
// executor that holds its attachment in the same transaction. After that the call can be
// lost in two ways, and a write then becomes in_doubt: the attachment ends, or the caller
// lives and reports that the answer of the upstream is lost (Completion.OutcomeUnknown).
//
// Resume. A pass is one life of an agent: one walk through the run, which counts its own
// calls. The second identical call of a pass has occurrence 2. An agent can open many MCP
// sessions, each with its own executor, and all of them are one pass. When an agent dies, the
// next one makes the same calls again and takes the steps of the dead one over, until it runs
// a call itself: beginning.answer has the rules. An agent is dead when all its executors are
// gone for the supervisor. The steps of an agent that lives, or whose executor may still attach
// again, are not touched: two agents that work in one run at the same time both run their
// calls. The server sees a death a little late, so a write that another live agent made too
// waits for that agent a moment (leaveWait) before it runs. Two passes of an SDK program do not
// live at the same time: one SDK executor holds a run (holdsRun).
//
// A write runs at most once without a decision of a user. A write that ran when its
// executor died may have reached the upstream, so nobody gets Execute for it again, and
// no further call with its key runs in the run while it is in doubt: an agent that
// retries after the denial would otherwise run it twice. The journal keeps each denied
// call. It stays denied, and its pass is owed the outcome of the step: when a late result
// settles the step, the next equal call of the pass gets it, also while the executor of
// the step is attached again. A pass that lost the answer of its own write is owed it in the
// same way. A read that ran may run again.
//
// Replay (#590). A replay run replays the recorded steps of its source run (its replay set) to
// the calls that a pass makes for the first time in it: replayed has the rules. Its own steps
// resume as those of any run.
//
// A caller that does not send a call upstream abandons it (Abandon). Then the call did not
// run, and the next equal one is answered as if it was never made. A decision that the call
// waited for, or claimed, is then for the next equal one (adoptedOf).
package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

var (
	// ErrInvalidCall reports a call whose fields do not name what it calls.
	ErrInvalidCall = errors.New("invalid call")
	// ErrRunEnded reports a call on a run that has ended, or a second end of a run.
	ErrRunEnded = errors.New("the run has ended")
	// ErrOtherProject reports a call of an executor whose fixed run is in another project.
	ErrOtherProject = errors.New("the run of this process is in another project")
	// ErrNotAttached reports a call by an executor that holds no attachment.
	ErrNotAttached = errors.New("the executor holds no attachment")
	// ErrWithdrawn reports the begin or the claim of a call that its executor withdrew before
	// (Withdraw).
	ErrWithdrawn = errors.New("the caller withdrew this call")
	// ErrAnswerUnread reports a write while another session of its agent has an equal one, and did
	// not say yet how it ended for the agent: it has the recorded outcome on its way to the agent,
	// or the agent cancelled it and it still runs. The begin can go again.
	ErrAnswerUnread = errors.New("another session of this agent did not say yet how an equal call ended")
	// ErrCallIDReused reports a client call id that another call of the run has.
	ErrCallIDReused = errors.New("another call of the run has this client call id")
	// ErrNotHeld reports a result from a caller that does not hold the step, or for a
	// step that did not go upstream.
	ErrNotHeld = errors.New("the caller does not hold the step")
)

// RunChangedError reports a call that belongs to another run than the one for which its
// caller counted the occurrence, or a call without that run that joins the run of an
// unsettled equal call (resolveRun rule 3). A begin that is sent again finds that run only
// by its occurrence_run_id: the first answer settles the equal call. It also reports a call that was
// keyed by other arguments than its run does (Call.IgnoreArgs). No step was made.
type RunChangedError struct {
	RunID uuid.UUID
	// IgnoreArgs are the paths that the run leaves out of the key of the call, or nil for a caller
	// that did not say its own.
	IgnoreArgs []string
}

func (e *RunChangedError) Error() string {
	message := fmt.Sprintf("the call belongs to run %s: count its occurrence for that run", e.RunID)
	if e.IgnoreArgs != nil {
		message += fmt.Sprintf(" without the arguments %q", e.IgnoreArgs)
	}
	return message + ", and begin it again"
}

// Call is one call that a caller is about to make.
type Call struct {
	// ClientCallID is the caller's id for the call. A begin with the same id is the same
	// request, sent again.
	ClientCallID string
	ExecutorID   string
	PassID       string
	// Occurrence counts the calls of the pass with the same call key, from 1.
	Occurrence int64
	// OccurrenceRunID is the run for which the caller counted, or nil when it does not say.
	OccurrenceRunID *uuid.UUID
	// IgnoreArgs are the paths that the caller left out of the call key by which it counts and holds
	// its calls. Nil is for a caller that knows of none, and counts by all the arguments.
	IgnoreArgs []string
	JSONRPCID  *string
	Kind       journal.StepKind
	Server     *string
	Tool       *string
	StepName   *string
	// Args is any JSON value.
	Args json.RawMessage
	// EffectHint is the effect that the caller knows, or nil: of the SDK tool, or the readOnlyHint
	// of the MCP tool. The policy decides whether it counts (ruleOn).
	EffectHint *journal.StepEffect
	Trace      *TraceContext
	// ConfirmsErrors is true when the caller says later whether its agent got a recorded error
	// (Answer.Recorded), as each shim does for a recorded result.
	ConfirmsErrors bool
}

func (c *Call) validate() error {
	missing := ""
	switch {
	case c.ClientCallID == "":
		missing = "client_call_id"
	case c.ExecutorID == "":
		missing = "executor_id"
	case c.PassID == "":
		missing = "pass_id"
	case c.Occurrence < 1:
		missing = "occurrence"
	case c.Args == nil:
		missing = "args"
	case c.Kind == journal.StepKindMCP && isBlank(c.Server):
		missing = "server"
	case (c.Kind == journal.StepKindMCP || c.Kind == journal.StepKindTool) && isBlank(c.Tool):
		missing = "tool"
	case c.Kind == journal.StepKindStep && isBlank(c.StepName), c.StepName != nil && *c.StepName == "":
		missing = "step_name"
	default:
		return nil
	}
	return fmt.Errorf("%w: %s is required", ErrInvalidCall, missing)
}

func isBlank(s *string) bool { return s == nil || *s == "" }

// Action is what the caller does with its call.
type Action string

// The actions.
const (
	// ActionExecute sends the call upstream, with the arguments in Answer.Value.
	ActionExecute Action = "execute"
	// ActionReplay uses the recorded result in Answer.Value, and shows Answer.Reason with it.
	ActionReplay Action = "replay"
	// ActionWait waits for the decision on Answer.Gate.
	ActionWait Action = "wait"
	// ActionDeny does not run the call, for Answer.Reason. With Answer.Recorded the reason is the
	// recorded outcome of the call.
	ActionDeny Action = "deny"
)

// Answer is the server's answer to a begin.
type Answer struct {
	Step   journal.Step
	Action Action
	Value  json.RawMessage
	Gate   *journal.Gate
	// HoldFor is, with ActionWait, how long the caller holds the agent's call. After that it tells
	// the agent to make the call again. A claim does not say it.
	HoldFor time.Duration
	// Reason is why the call is denied. With ActionReplay it is empty, or what the agent must
	// know about the result.
	Reason string
	// Recorded is true for a denial that is the recorded error of the step, which the call has
	// now: it is an outcome, as that of ActionReplay.
	Recorded bool
}

// IdempotencyKey is the key that the caller sends upstream with a call. It is the same
// each time that the step runs.
func IdempotencyKey(st *journal.Step) string {
	return st.RunID.String() + ":" + st.StepKey
}

// newCall is a call with what begin needs from its arguments, made before the
// transaction.
type newCall struct {
	*Call
	// fullHash is the hash of all the arguments. argsHash and key are those of the call in its run,
	// which can leave some out (ignoredArgs).
	fullHash string
	argsHash string
	key      string
	// ruling is what the policy of the run says about the call. inRun sets it.
	ruling ruling
	input  *journal.PreparedPayload
	span   journal.SpanPayload
	// unsettled is true when resolveRun found the run by an unsettled equal call.
	unsettled bool
	// traced is true when resolveRun found the run by the trace of the call.
	traced bool
	// named is true when the caller named the run of the call: it is no other one.
	named bool
	// unbound is true when nothing named the run of the call: resolveRun found it by the
	// trace or the connection, or made it. An armed replay holds its writes (armed).
	unbound bool
}

func prepareCall(c *Call) (*newCall, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	input, err := journal.PreparePayload(c.Args)
	if err != nil {
		return nil, err
	}
	fullHash, err := hashArgs(input.Value(), nil)
	if err != nil {
		return nil, err
	}
	return &newCall{Call: c, fullHash: fullHash, input: input, span: input.SpanPayload()}, nil
}

// inRun returns the call as the policy of the run sees it: with its verdict and effect (ruleOn),
// and keyed without the arguments that the policy ignores (ignoredArgs).
func (c *newCall) inRun(ctx context.Context, tx *journal.Tx, run *journal.Run) (*newCall, error) {
	inRun := *c
	var err error
	if inRun.ruling, err = ruleOn(ctx, tx, run, c.Call); err != nil {
		return nil, err
	}
	if inRun.argsHash, inRun.ruling.ignores, err = c.hashIn(ctx, tx, run.Keying()); err != nil {
		return nil, err
	}
	inRun.key = c.callKey(inRun.argsHash)
	return &inRun, nil
}

// effect returns whether the call can change the world.
func (c *newCall) effect() journal.StepEffect { return c.ruling.Effect }

// Begin journals a call of the project's run and answers what the caller does with it.
func Begin(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, c *Call,
) (Answer, error) {
	return begin(ctx, engine, c, func(ctx context.Context, tx *journal.Tx, c *newCall) (journal.Run, error) {
		c.named = true
		return projectRun(ctx, tx, projectID, runID)
	})
}

// Resolve is Begin for a caller that does not know the run: resolveRun finds or creates it
// in the transaction of the step.
func Resolve(ctx context.Context, engine *supervisor.Supervisor, projectID uuid.UUID, c *Call) (Answer, error) {
	return begin(ctx, engine, c, func(ctx context.Context, tx *journal.Tx, c *newCall) (journal.Run, error) {
		return resolveRun(ctx, tx, projectID, c)
	})
}

// undecidedError reports that a begin depends on an executor that may still be alive.
type undecidedError struct{ executorID string }

func (e undecidedError) Error() string {
	return fmt.Sprintf("whether executor %q is alive is not known yet", e.executorID)
}

// leaveWait is how long a write waits for another pass that made the same call and looks
// alive. The server sees the end of an attachment a little after the executor is gone: in
// less than 1 ms on a free machine, and in up to 211 ms in crash tests on one CPU.
const leaveWait = 250 * time.Millisecond

// leavingError reports that a write would run beside an equal call of another pass whose
// executor looks alive, and can be one that just died.
type leavingError struct{ executorIDs []string }

func (e leavingError) Error() string {
	return fmt.Sprintf("executors %q have the same call and hold an attachment", e.executorIDs)
}

// endedError reports that the write would run beside an equal call of another session of the pass
// that just ended. The agent can have cancelled that call before it got the result, and the word
// of its session can be on its way until this time.
type endedError struct{ until time.Time }

func (e endedError) Error() string {
	return "an equal call of another session of the agent just ended"
}

// CrossingWait is how long after the answer to a call its cancellation still means that the agent
// did not take the answer: the two crossed. An MCP client can also send one for a call that ended
// long ago, when its user stops it.
const CrossingWait = 2 * time.Second

// unreadWait is how long a write waits until another session of its agent says how an equal
// call ended for the agent. It says whether the agent got a recorded outcome right after it wrote
// that.
const unreadWait = time.Second

// unreadError reports that the write would run beside an equal call of another session of the
// pass, which got a recorded outcome that its agent may not have, or which the agent cancelled
// while it runs.
type unreadError struct{ executorID string }

func (e unreadError) Error() string {
	return fmt.Sprintf("executor %q did not say how its call ended for the agent", e.executorID)
}

// awaitRead waits a moment for that word. It returns true when the session is gone and said
// nothing for leaveWait: then its agent counts as one that did not get the result. A live
// session that says nothing until the time is over gives ErrAnswerUnread.
func awaitRead(ctx context.Context, engine *supervisor.Supervisor, unread unreadError, since time.Time) (lost bool, err error) {
	waited := time.Since(since)
	switch gone := engine.Liveness(unread.executorID) == supervisor.LivenessGone; {
	case gone && waited >= leaveWait:
		return true, nil
	case waited >= unreadWait:
		return false, fmt.Errorf("executor %q: %w", unread.executorID, ErrAnswerUnread)
	}
	return false, sleep(ctx, 20*time.Millisecond)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func begin(
	ctx context.Context, engine *supervisor.Supervisor, c *Call,
	findRun func(context.Context, *journal.Tx, *newCall) (journal.Run, error),
) (Answer, error) {
	prepared, err := prepareCall(c)
	if err != nil {
		return Answer{}, err
	}
	// The executor of the call, and then each executor that the answer depends on.
	undecided := undecidedError{executorID: c.ExecutorID}
	var leaving leavingError
	var until time.Time
	waited := false
	var unread unreadError
	var unreadSince time.Time
	lost := false
	var justEnded endedError
	var heldSince time.Time
	arrived := time.Now()
	for {
		// Not in the transaction, which the marking of a dead executor's steps waits for.
		if _, err := engine.AwaitLiveness(ctx, undecided.executorID); err != nil {
			return Answer{}, err
		}
		var answer Answer
		var changed *RunChangedError
		err := engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
			// In the transaction: if the attachment ends from here on, the marking finds
			// the step that this transaction writes.
			if engine.Liveness(c.ExecutorID) != supervisor.LivenessLive {
				return notAttached(ctx, tx, c.ExecutorID)
			}
			if err := notWithdrawn(ctx, tx, c.ExecutorID, c.ClientCallID); err != nil {
				return err
			}
			run, err := findRun(ctx, tx, prepared)
			if err != nil {
				return err
			}
			if err := holdsRun(ctx, tx, run.ID, c.ExecutorID); err != nil {
				return err
			}
			if ended(&run) {
				if prepared.traced {
					return tracedRunEnded(&run)
				}
				return runEnded(&run)
			}
			if err := prepared.decideKeying(ctx, tx, &run); err != nil {
				return err
			}
			ignored, sameKey, err := prepared.ignoredIn(ctx, tx, &run)
			if err != nil {
				return err
			}
			if !sameKey || c.OccurrenceRunID == nil && prepared.unsettled ||
				c.OccurrenceRunID != nil && *c.OccurrenceRunID != run.ID {
				// Not an error here: the transaction keeps a run that findRun created.
				changed = &RunChangedError{RunID: run.ID, IgnoreArgs: ignored}
				return nil
			}
			if err := bind(ctx, tx, &run); err != nil {
				return err
			}
			keyed, err := prepared.inRun(ctx, tx, &run)
			if err != nil {
				return err
			}
			b := newBeginning(tx, engine, &run, keyed, waited)
			b.lost, b.arrived, b.heldSince = lost, arrived, heldSince
			answer, err = b.answer(ctx)
			if err != nil {
				return err
			}
			if b.moved != nil {
				ignored, _, err := prepared.ignoredIn(ctx, tx, b.moved)
				changed = &RunChangedError{RunID: b.moved.ID, IgnoreArgs: ignored}
				return err
			}
			// In the transaction: a damaged value undoes the begin. Else the next equal call would
			// find the result handed over, and a write would run again.
			if answer.Value, err = value(ctx, tx, &answer, prepared.input); err != nil {
				return err
			}
			if answer.Action == ActionWait {
				if answer.HoldFor, err = holdFor(ctx, tx, keyed); err != nil {
					return err
				}
			}
			// A begin that comes again, maybe late, tells nothing new about what the agent has.
			if b.again || !b.tellsRead(&answer) {
				return nil
			}
			return tx.KeepUnreadAnswer(ctx, &answer.Step, c.ClientCallID, c.ExecutorID)
		})
		if errors.As(err, &undecided) {
			continue
		}
		if errors.As(err, &leaving) {
			if until.IsZero() {
				until = time.Now().Add(leaveWait)
			}
			detached, err := engine.AwaitDetach(ctx, leaving.executorIDs, until)
			if err != nil {
				return Answer{}, err
			}
			waited = !detached
			continue
		}
		if errors.As(err, &justEnded) {
			if heldSince.IsZero() {
				heldSince = time.Now()
			}
			if err := sleep(ctx, time.Until(justEnded.until)); err != nil {
				return Answer{}, err
			}
			continue
		}
		if errors.As(err, &unread) {
			if unreadSince.IsZero() {
				unreadSince = time.Now()
			}
			if lost, err = awaitRead(ctx, engine, unread, unreadSince); err != nil {
				return Answer{}, err
			}
			continue
		}
		if err != nil {
			return Answer{}, err
		}
		if changed != nil {
			return Answer{}, changed
		}
		return answer, nil
	}
}

// notWithdrawn fails for a call that its executor withdrew before.
func notWithdrawn(ctx context.Context, tx *journal.Tx, executorID, clientCallID string) error {
	withdrawn, err := tx.Withdrawn(ctx, executorID, clientCallID)
	if err == nil && withdrawn {
		err = fmt.Errorf("call %q: %w", clientCallID, ErrWithdrawn)
	}
	return err
}

// value returns the value that the caller needs: the arguments to send, or the recorded
// result. input is the arguments of the call when the caller sent them, else nil.
func value(
	ctx context.Context, tx *journal.Tx, a *Answer, input *journal.PreparedPayload,
) (json.RawMessage, error) {
	var ref *journal.PayloadRef
	switch a.Action {
	case ActionExecute:
		ref = a.Step.Input
		if a.Step.EffectiveInput != nil {
			ref = a.Step.EffectiveInput
		}
	case ActionReplay:
		ref = a.Step.Output
	case ActionWait, ActionDeny:
		return nil, nil
	}
	switch {
	case ref.SHA256 == "":
		return ref.Value, nil
	case input != nil && ref.SHA256 == input.SHA256():
		return input.Value(), nil
	}
	return tx.Payload(ctx, ref.SHA256)
}
