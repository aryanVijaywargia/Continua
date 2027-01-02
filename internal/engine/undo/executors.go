package undo

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// withDetails adds to the plan what is not in the undo record: the gate that decides an item in
// doubt, and for each compensation that did not complete whether a live executor can run it.
func withDetails(ctx context.Context, engine *supervisor.Supervisor, projectID uuid.UUID, p Plan) (Plan, error) {
	reads, err := engine.Journal(ctx)
	if err != nil {
		return Plan{}, err
	}
	var waiting []*Item
	for i := range p.Items {
		switch item := &p.Items[i]; item.State {
		case StatePlanned, StateQueued, StateRunning, StateFailed:
			waiting = append(waiting, item)
		case StateInDoubt:
			if item.Gate, err = decidingGate(ctx, reads, projectID, item); err != nil {
				return Plan{}, err
			}
		}
	}
	if len(waiting) == 0 {
		return p, nil
	}
	ofRun, err := reads.RunExecutors(ctx, p.RunID)
	if err != nil {
		return Plan{}, err
	}
	live, err := reads.Executors(ctx, engine.Compensators())
	if err != nil {
		return Plan{}, err
	}
	for _, item := range waiting {
		want := target(ofRun, &item.Step)
		fits := want != nil && slices.ContainsFunc(live, func(e journal.Executor) bool { return want.fits(&e) })
		item.Live, item.Upstream = &fits, (*journal.Executor)(want)
	}
	return p, nil
}

// decidingGate returns the in_doubt gate of the item that waits for a decision or for the call that
// takes it, or nil. A step keeps its gate after that, and the gate decides nothing more.
func decidingGate(ctx context.Context, reads *journal.Store, projectID uuid.UUID, item *Item) (*uuid.UUID, error) {
	id := item.Step.GateID
	if item.Compensation != nil {
		id = item.Compensation.GateID
	}
	if id == nil {
		return nil, nil
	}
	gate, err := reads.GetGate(ctx, projectID, *id)
	if err != nil {
		return nil, err
	}
	waits := gate.Status == journal.GateStatusPending || gate.Status == journal.GateStatusApproved
	if gate.Kind != journal.GateKindInDoubt || !waits {
		return nil, nil
	}
	return id, nil
}

// upstream is where a compensation may run: with the exact upstream and the working directory
// that the run used for its server, because another process of the same name can be another
// account or another repository.
type upstream journal.Executor

// target returns the upstream for the compensation of the step, from the executors of the run. It
// is the executor that ran the step. A compensator on another server has the one that the run used for
// that server, and none when the run used several that differ. It returns nil when the journal
// does not know the exact upstream.
func target(ofRun []journal.Executor, st *journal.Step) *upstream {
	server := st.UndoSpec.Server
	var found *upstream
	for i := range ofRun {
		e := &ofRun[i]
		if !serves(e, server) {
			continue
		}
		switch {
		case st.RanExecutorID != nil && e.ID == *st.RanExecutorID:
			return known((*upstream)(e))
		case st.RanExecutorID == nil && st.ExecutorID != nil && e.ID == *st.ExecutorID:
			return nil // it got the recorded result of a step from before the journal kept who ran it
		}
	}
	for i := range ofRun {
		e := &ofRun[i]
		if !serves(e, server) {
			continue
		}
		if found != nil && !found.fits(e) {
			return nil
		}
		found = (*upstream)(e)
	}
	return known(found)
}

// serves reports whether the executor is for the server. The tools of an SDK program have none.
func serves(e *journal.Executor, server string) bool {
	if e.Kind == journal.ExecutorKindSDK {
		return server == policy.SDKServer
	}
	return e.Server != nil && *e.Server == server && server != policy.SDKServer
}

// known returns nil for an upstream that an older shim registered without its hash.
func known(u *upstream) *upstream {
	if u == nil || u.Kind != journal.ExecutorKindSDK && u.UpstreamSHA256 == nil {
		return nil
	}
	return u
}

// fits reports whether the executor has this upstream and working directory. An SDK program fits
// only for its own run.
func (u *upstream) fits(e *journal.Executor) bool {
	if u.Cwd != e.Cwd {
		return false
	}
	if u.Kind == journal.ExecutorKindSDK || e.Kind == journal.ExecutorKindSDK {
		return u.Kind == e.Kind && u.RunID != nil && e.RunID != nil && *u.RunID == *e.RunID
	}
	return e.Server != nil && *u.Server == *e.Server && u.UpstreamSHA256 != nil && e.UpstreamSHA256 != nil && *u.UpstreamSHA256 == *e.UpstreamSHA256
}
