// Package undo plans, runs and settles the undo of a run (design 5, #602, #603): the compensations
// of its writes, in the reverse of the order in which they completed.
//
// The undo of a write is fixed when the write completes (calls.Complete): the call of a
// compensator, a text for the user, or nothing. A plan is the list of the writes that a user chose
// to undo. Each has one item, whatever number of times somebody undoes it, and at most one
// compensation: a step of kind undo in the same run. The items of a plan run one at a time, and
// the plan waits at the first one that needs the user.
//
// A compensation needs the connection and the secrets of its MCP server, which the server of
// continua does not have. So an executor asks for it (Poll): a live shim, or `continua engine undo`.
// It runs at least once. When its executor is lost, it runs again only if the policy says that this
// is safe, and otherwise a gate asks the user (journal.Tx.LoseCompensation).
//
// The state of an item is not stored. It follows from the original step, its compensation and the
// outcome of the item, so a late result of the original step changes the plan by itself.
package undo

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
)

// The errors of a request.
var (
	// ErrInvalidRequest reports steps or an outcome that no plan can have.
	ErrInvalidRequest = errors.New("invalid undo request")
	// ErrRunning reports a change of an item whose compensation, or whose step itself, runs.
	ErrRunning = errors.New("the call runs")
	// ErrNotAttached reports a request for a compensation by an executor that holds no attachment:
	// nobody would see that it died with the compensation.
	ErrNotAttached = errors.New("the executor holds no attachment")
	// ErrNotEnded reports a write whose undo has to end first.
	ErrNotEnded = errors.New("the undo has not ended")
	// ErrConflict reports an outcome that the item cannot have now.
	ErrConflict = errors.New("the undo item does not allow this")
)

// State is where an item of a plan is.
type State string

// The states of an item.
const (
	// StatePlanned is an item of a preview.
	StatePlanned State = "planned"
	// StateQueued waits for its turn, or for an executor.
	StateQueued  State = "queued"
	StateRunning State = "running"
	StateDone    State = "done"
	StateFailed  State = "failed"
	// StateManual waits for the user, who undoes the step by hand.
	StateManual State = "manual"
	// StateCannot is a step that nothing can undo. The plan waits for it only when the user did not
	// see it before the plan started.
	StateCannot State = "cannot_undo"
	// StateInDoubt is a step, or a compensation, that may have run.
	StateInDoubt State = "in_doubt"
	StateSkipped State = "skipped"
)

// Item is one step of a plan.
type Item struct {
	Step         journal.Step
	Compensation *journal.Step
	State        State
	Reason       string
	Note         *string
	// Blocks is true for an item that holds up the items after it until the user settles it, or
	// until the outcome of its call arrives.
	Blocks bool
	// Settled is true for a step that does not hold up a fork after the undo (Settled).
	Settled bool
	// Gate is the gate that decides an item in doubt, if it has one.
	Gate *uuid.UUID
	// Live is whether a live executor can run the compensation. It is nil for an item without a
	// compensation, and for one that completed.
	Live *bool
	// Upstream is the executor of the run whose upstream and working directory the compensation
	// needs. It is nil when Live is, and when the journal does not know which one it is.
	Upstream *journal.Executor
}

// open reports whether the plan waits for the item.
func (i *Item) open() bool {
	switch i.State {
	case StateDone, StateSkipped, StateCannot:
		return i.Blocks
	default:
		return true
	}
}

// Plan is the undo of a run, in the order in which the compensations run.
type Plan struct {
	RunID uuid.UUID
	// Preview is true when the request queued nothing.
	Preview bool
	Items   []Item
}

// Open reports whether the plan waits for something.
func (p *Plan) Open() bool {
	return slices.ContainsFunc(p.Items, func(i Item) bool { return i.open() })
}

// NeedsCLI reports whether the plan has a compensation that `continua engine undo` can run, and
// that no live executor can. It cannot run a tool of an SDK program.
func (p *Plan) NeedsCLI() bool {
	return slices.ContainsFunc(p.Items, func(i Item) bool {
		return i.Live != nil && !*i.Live && i.Step.UndoSpec.Server != policy.SDKServer
	})
}

// Selection is the steps to undo: each write from the step From on, or Seqs.
type Selection struct {
	From *int64
	Seqs []int64
}

// book is the undo record of a run with its current plan.
type book struct {
	journal.UndoRecord
	runID uuid.UUID
	// plan is the number of the last plan, or 0, and open is whether it waits for something.
	plan int64
	open bool
}

func newBook(runID uuid.UUID, record *journal.UndoRecord) *book {
	b := &book{UndoRecord: *record, runID: runID}
	for _, item := range b.Items {
		b.plan = max(b.plan, item.Plan)
	}
	current := b.current()
	b.open = current.Open()
	return b
}

// current returns the last plan. It has no items for a run that nobody undid.
func (b *book) current() Plan {
	p := Plan{RunID: b.runID}
	for i := range b.Writes {
		st := &b.Writes[i]
		if item, ok := b.Items[st.Seq]; ok && item.Plan == b.plan {
			p.Items = append(p.Items, b.item(st))
		}
	}
	p.sort()
	return p
}

// preview returns what a plan of the steps would have: a step that is fresh as if it were
// planned now, and each other one as it is.
func (b *book) preview(steps []*journal.Step) Plan {
	p := Plan{RunID: b.runID, Preview: true}
	for _, st := range steps {
		if !b.fresh(st) {
			p.Items = append(p.Items, b.item(st))
			continue
		}
		item := Item{Step: *st, Settled: b.settled(st)}
		if item.State, item.Reason = stateOf(st, nil); item.State == StateQueued {
			item.State = StatePlanned
		}
		item.Blocks = item.State == StateManual || item.State == StateInDoubt
		p.Items = append(p.Items, item)
	}
	p.sort()
	return p
}

// sort puts the items in the order in which they run: the reverse of the completion order. A
// step that may have run comes first. When its result arrives, it completes after all the others.
func (p *Plan) sort() {
	slices.SortFunc(p.Items, func(a, b Item) int {
		x, y := a.Step.CompletionOrder, b.Step.CompletionOrder
		switch {
		case x == nil && y != nil:
			return -1
		case x != nil && y == nil:
			return 1
		case x == nil:
			return cmp.Compare(b.Step.Seq, a.Step.Seq)
		}
		return cmp.Compare(*y, *x)
	})
}

// selected returns the steps of the selection. Only a write that completed or that may have run
// has an effect to undo. A step that is in a plan stays one, so the same request finds it again.
func (b *book) selected(sel *Selection) ([]*journal.Step, error) {
	if (sel.From == nil) == (len(sel.Seqs) == 0) {
		return nil, fmt.Errorf("%w: give from_seq or seqs, not both", ErrInvalidRequest)
	}
	if sel.From != nil && *sel.From < 1 {
		return nil, fmt.Errorf("%w: from_seq is at least 1", ErrInvalidRequest)
	}
	var steps []*journal.Step
	found := map[int64]bool{}
	for i := range b.Writes {
		st := &b.Writes[i]
		if _, planned := b.Items[st.Seq]; !planned && !hadEffect(st) {
			continue
		}
		if sel.From != nil && st.Seq >= *sel.From || slices.Contains(sel.Seqs, st.Seq) {
			steps = append(steps, st)
			found[st.Seq] = true
		}
	}
	for _, seq := range sel.Seqs {
		if !found[seq] {
			return nil, fmt.Errorf("%w: step %d is not a write of the run that completed or may have run", ErrInvalidRequest, seq)
		}
	}
	return steps, nil
}

// hadEffect reports whether the write ran, or may have run. A replayed step served a recorded
// result, so it had no effect of its own.
func hadEffect(st *journal.Step) bool {
	switch st.Status {
	case journal.StepStatusCompleted, journal.StepStatusInDoubt, journal.StepStatusRunning:
		return true
	default:
		return false
	}
}

// fresh reports whether a request plans the step: it has no item yet, the user skipped it in a
// plan that ended, or it ran again after the user undid it by hand.
func (b *book) fresh(st *journal.Step) bool {
	item, ok := b.Items[st.Seq]
	if !ok {
		return true
	}
	if item.Outcome == nil || !hadEffect(st) {
		return false
	}
	switch *item.Outcome {
	case journal.UndoOutcomeSkipped:
		return !b.open || item.Plan != b.plan
	case journal.UndoOutcomeDone:
		return ranAgain(st, &item)
	default:
		return false
	}
}

// ranAgain reports whether the step ran after its item ended. A step that was in doubt can: after
// a decision on its gate, or because its tool is idempotent. A late result of the call that the
// user undid is no new run.
func ranAgain(st *journal.Step, item *journal.UndoItem) bool {
	return st.RanAt != nil && item.EndedAt != nil && st.RanAt.After(*item.EndedAt)
}

// item returns the item of a step that has one.
func (b *book) item(st *journal.Step) Item {
	stored := b.Items[st.Seq]
	item := Item{Step: *st, Compensation: b.compensation(st.Seq), Note: stored.Note}
	item.State, item.Reason = b.state(st, &stored)
	switch item.State {
	case StateFailed, StateManual, StateInDoubt:
		item.Blocks = true
	case StateCannot:
		// The call was in doubt when the plan started, so the user did not know of it.
		item.Blocks = stored.Outcome == nil
	}
	item.Settled = !item.open()
	if (item.State == StateDone || item.State == StateSkipped) && hadEffect(st) && ranAgain(st, &stored) {
		// What the user said was about an earlier run of the call.
		state, _ := stateOf(st, nil)
		item.Settled = state == StateCannot
	}
	return item
}

// settled reports whether the step leaves nothing that somebody can undo or has to decide.
func (b *book) settled(st *journal.Step) bool {
	if _, ok := b.Items[st.Seq]; ok {
		item := b.item(st)
		return item.Settled
	}
	state, _ := stateOf(st, nil)
	return !hadEffect(st) || state == StateDone || state == StateCannot
}

func (b *book) compensation(seq int64) *journal.Step {
	if st, ok := b.Compensations[seq]; ok {
		return &st
	}
	return nil
}

// state returns the state of the step's stored item, and why it is in it.
func (b *book) state(st *journal.Step, item *journal.UndoItem) (state State, reason string) {
	if item.Outcome != nil {
		switch *item.Outcome {
		case journal.UndoOutcomeDone:
			if hadEffect(st) && ranAgain(st, item) {
				return StateDone, "This call ran again after the undo. A new undo includes it."
			}
			return StateDone, ""
		case journal.UndoOutcomeSkipped:
			return StateSkipped, ""
		}
	}
	return stateOf(st, b.compensation(st.Seq))
}

// stateOf returns the state of a step in a plan with this compensation, or nil before it has one.
func stateOf(st, compensation *journal.Step) (state State, reason string) {
	switch st.Status {
	case journal.StepStatusCompleted:
	case journal.StepStatusInDoubt:
		return StateInDoubt, "Nobody knows whether this call ran. Undo waits for its result or for a decision."
	case journal.StepStatusRunning, journal.StepStatusAwaitingGate:
		return StateInDoubt, "This call has not ended yet. Undo waits for its end."
	default:
		return StateSkipped, "This call did not run, so there is nothing to undo."
	}
	switch st.UndoState {
	case journal.UndoStateNone:
		return StateCannot, "The policy of the run does not say how to undo this call."
	case journal.UndoStateIrreversible:
		return StateCannot, "The policy says that nothing can undo this call."
	case journal.UndoStateManual:
		return StateManual, st.UndoSpec.Reason
	case journal.UndoStateDone:
		return StateDone, ""
	}
	if compensation == nil {
		return StateQueued, ""
	}
	switch compensation.Status {
	case journal.StepStatusRunning:
		return StateRunning, ""
	case journal.StepStatusInDoubt:
		return StateInDoubt, "Nobody knows whether the undo of this call ran."
	case journal.StepStatusFailed:
		if compensation.Error != nil {
			return StateFailed, *compensation.Error
		}
		return StateFailed, ""
	case journal.StepStatusCompleted:
		if compensation.IsError {
			return StateFailed, "The tool that undoes this call reported an error."
		}
		return StateDone, ""
	default:
		return StateQueued, "" // pending, or abandoned by a skip in an earlier plan
	}
}
