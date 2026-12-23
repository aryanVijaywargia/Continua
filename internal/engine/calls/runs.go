package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
)

// RegisterExecutor stores the executor e. Without a RunID it gets the run of the nearest
// `continua run` process in its process chain: an agent does not always give the
// CONTINUA_RUN_ID of its environment to the MCP servers that it starts. Either run is fixed
// for the executor, and an armed run in the project of the request, projectID, is bound from then
// on (#592). A run of another project stays armed: the calls of the executor fail there
// (ErrOtherProject). The journal does not get the hash of its upstream as it is (SealUpstream).
func RegisterExecutor(
	ctx context.Context, engine *supervisor.Supervisor, projectID uuid.UUID, e *journal.Executor,
) (executor journal.Executor, err error) {
	if e.UpstreamSHA256 != nil {
		sealed, err := engine.SealUpstream(ctx, *e.UpstreamSHA256)
		if err != nil {
			return journal.Executor{}, err
		}
		e.UpstreamSHA256 = &sealed
	}
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		var run journal.Run
		var err error
		if e.RunID != nil {
			if run, err = tx.Run(ctx, *e.RunID); err != nil {
				return err
			}
		}
		for i := 0; e.RunID == nil && i < len(e.PIDChain); i++ {
			run, err = tx.RunByProcess(ctx, e.PIDChain[i])
			if errors.Is(err, journal.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			e.RunID = &run.ID
		}
		if e.RunID != nil {
			e.RunBinding = journal.RunBindingFixed
		}
		if e.RunID != nil && run.ProjectID == projectID {
			if err := bind(ctx, tx, &run); err != nil {
				return err
			}
		}
		if e.RunID != nil && e.Kind == journal.ExecutorKindSDK {
			if err := takeRun(ctx, tx, engine, e); err != nil {
				return err
			}
		}
		executor, err = tx.RegisterExecutor(ctx, e)
		return err
	})
	return executor, err
}

// CreateRun opens the live run r on the trace that tc names, or on a new one. A repeated
// create with the same name and run key returns the first run.
func CreateRun(ctx context.Context, engine *supervisor.Supervisor, r *journal.Run, tc *TraceContext) (run journal.Run, err error) {
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		run, err = createRun(ctx, tx, r, tc, ingest.TraceNameProducer)
		return err
	})
	return run, err
}

// createRun also says how the run got its name: a weaker name gives way to the name that
// the exporter of the trace sends.
func createRun(
	ctx context.Context, tx *journal.Tx, r *journal.Run, tc *TraceContext, source ingest.TraceNameSource,
) (journal.Run, error) {
	r.Status, r.Mode = journal.RunStatusOpen, journal.RunModeLive
	// The run keeps the policy that is active now, so that its call keys do not change when
	// the policy does (ignoredArgs).
	policy, err := tx.ActivePolicy(ctx)
	switch {
	case err == nil:
		r.PolicyVersion = &policy.Version
	case !errors.Is(err, journal.ErrNotFound):
		return journal.Run{}, err
	}
	run, _, err := tx.CreateRun(ctx, r, runTrace(ctx, tx, r, tc, source))
	return run, err
}

// runTrace returns the newTrace of Tx.CreateRun: it starts the trace that tc names, or a new
// one, with the name of the run.
func runTrace(
	ctx context.Context, tx *journal.Tx, r *journal.Run, tc *TraceContext, source ingest.TraceNameSource,
) func() (uuid.UUID, error) {
	return func() (uuid.UUID, error) {
		traceID, _ := tc.parent()
		if traceID == nil {
			id := newTraceID()
			traceID = &id
		}
		now := tx.Now()
		trace, err := tx.Platform.UpsertTrace(ctx, &store.UpsertTraceParams{
			ProjectID: r.ProjectID, TraceID: *traceID, Name: &r.Name, NameSource: int16(source),
			Status: "running", StartTime: &now,
		})
		if err != nil {
			return uuid.Nil, err
		}
		return trace.ID, nil
	}
}

// RunEnd is how a run ends.
type RunEnd struct {
	// Status is completed, failed or cancelled.
	Status journal.RunStatus
	// Output is nil for a run without one.
	Output json.RawMessage
	Error  *string
}

// EndRun ends the project's run and its trace. Ending a run again with the same status
// changes nothing, and with another one fails with ErrRunEnded. A call that still runs
// keeps running, and Complete records its result, while its executor lives. A read of an
// executor that is gone ends as failed. Cancelling also cancels the run's
// pending gates, and each other end those that no later run can take over (endWaits).
func EndRun(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, end *RunEnd,
) (run journal.Run, err error) {
	var output *journal.PreparedPayload
	if end.Output != nil {
		if output, err = journal.PrepareTruncated(end.Output); err != nil {
			return journal.Run{}, err
		}
	}
	err = engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		run, err = projectRun(ctx, tx, projectID, runID)
		if err != nil || run.Status == end.Status {
			return err
		}
		if ended(&run) {
			return runEnded(&run)
		}
		if end.Output != nil {
			ref, err := tx.PutPayload(ctx, output)
			if err != nil {
				return err
			}
			run.Output = &ref
		}
		now := tx.Now()
		run.Status, run.Error, run.EndedAt = end.Status, end.Error, &now
		if run, err = tx.UpdateRun(ctx, &run); err != nil {
			return err
		}
		if end.Status == journal.RunStatusCancelled {
			err = tx.CancelGates(ctx, runID)
		} else {
			err = endWaits(ctx, tx, &run)
		}
		if err != nil {
			return err
		}
		reading, err := tx.ReadingExecutors(ctx, runID)
		if err != nil {
			return err
		}
		for _, executorID := range reading {
			// The end of an executor that is attached ends its reads later (markInDoubt).
			if !engine.Lost(executorID) {
				continue
			}
			if err := tx.EndLostReads(ctx, executorID); err != nil {
				return err
			}
		}
		return tx.EndRunTrace(ctx, &run)
	})
	return run, err
}

// endWaits gives up the calls of an SDK program that wait for a decision when their run ends: nobody
// can make them again in this run, and no other run can take their gates over (adoptedOf). Else the
// inbox asks the user for a decision that changes nothing.
func endWaits(ctx context.Context, tx *journal.Tx, run *journal.Run) error {
	seqs, err := tx.CancelProgramGates(ctx, run.ID)
	if err != nil {
		return err
	}
	for _, seq := range seqs {
		st, err := tx.Step(ctx, run.ID, seq)
		if err != nil {
			return err
		}
		if st.Status != journal.StepStatusAwaitingGate {
			continue // the caller gave it up before, or it may have run
		}
		if _, err := abandon(ctx, tx, run, &st); err != nil {
			return err
		}
	}
	return nil
}

// idleWindow is how long the connection of an executor can be silent before its next call
// starts a new run: a long-lived agent keeps one connection for days.
const idleWindow = 10 * time.Minute

// resolveRun returns the run that a call without a run id joins, and creates it when there
// is none. Only what can name a run for sure comes before the fixed run of the executor. A
// write that runs twice is worse than two pieces of work in one run, so in doubt the call
// joins a run that is there. The first rule that applies decides:
//
//  1. A begin that is sent again stays in its run.
//  2. The run that the baggage names, in this project only.
//  3. The run with an equal call of the pass whose outcome the pass does not know. Without an
//     occurrence run, the call is answered with that run (RunChangedError): its answer settles
//     the equal call, so only rule 1 finds the run again for a begin that is sent again.
//  4. The run of the caller's trace, or the run that took the trace in (rule 6). So a trace has
//     one run, for every agent that sends it, and it comes before the fixed run: if the fixed run
//     won, a restart under `continua run` would run the writes of the trace again (#741).
//  5. The fixed run of the executor: of CONTINUA_RUN_ID, or of the `continua run` process that
//     started it.
//  6. The run of the connection, unless it ended, or the call starts a new piece of work: after
//     the idleWindow, or with a new trace (leavesConnection). For a call without a trace, an
//     executor without a run has the connection of the newest executor of its pass, and so has
//     one that leaves its own (#735). So all the MCP sessions of one agent life share their
//     run: else a trace on some of their calls only splits the life. A new session whose first
//     call has a new trace starts a run for that trace. A run that keeps a call with a new
//     trace takes that trace in (Tx.TakeTrace), so rule 4 finds the run by it later, also
//     after the idleWindow.
//  7. The oldest armed run that waits for the next run of the executor's capture group (#592),
//     else a new run, on the caller's trace.
//
// A call that rules 4, 6 or 7 give a live run is unbound: nothing named its run, and an armed
// replay holds its writes (armed). So is one of rule 3 whose executor has no fixed run, for when it
// does not get the outcome: another pass can have taken the step over for a task.
//
// The run key in the URL of the HTTP front (#585) comes between 5 and 6.
func resolveRun(ctx context.Context, tx *journal.Tx, projectID uuid.UUID, c *newCall) (journal.Run, error) {
	c.unsettled, c.unbound, c.named, c.traced = false, false, false, false
	if c.OccurrenceRunID != nil {
		if known, err := tx.KnowsCall(ctx, *c.OccurrenceRunID, c.ClientCallID); err != nil {
			return journal.Run{}, err
		} else if known {
			return projectRun(ctx, tx, projectID, *c.OccurrenceRunID)
		}
	}
	executor, err := tx.Executor(ctx, c.ExecutorID)
	if err != nil {
		return journal.Run{}, err
	}
	executor.PassID = &c.PassID // connect records it with the run
	if id, ok := c.Trace.RunID(); ok {
		run, err := projectRun(ctx, tx, projectID, id)
		if err != nil {
			return journal.Run{}, err
		}
		c.named = true
		err = connect(ctx, tx, &executor, &run, journal.RunBindingContext)
		return run, err
	}
	if run, err := unsettledRun(ctx, tx, projectID, c); !errors.Is(err, journal.ErrNotFound) {
		c.unsettled = err == nil
		c.unbound = err == nil && executor.RunBinding != journal.RunBindingFixed
		return run, err
	}
	traceID, _ := c.Trace.parent()
	if traceID != nil {
		run, err := tx.RunByTrace(ctx, projectID, *traceID)
		if err == nil {
			c.unbound, c.traced = true, true
			err = connect(ctx, tx, &executor, &run, journal.RunBindingContext)
		}
		if !errors.Is(err, journal.ErrNotFound) {
			return run, err
		}
	}
	connections := []*journal.Executor{&executor}
	if traceID == nil {
		if connections, err = passConnections(ctx, tx, projectID, &executor); err != nil {
			return journal.Run{}, err
		}
	}
	for _, connection := range connections {
		if connection.RunID == nil {
			continue
		}
		run, err := tx.Run(ctx, *connection.RunID)
		if err != nil {
			return journal.Run{}, err
		}
		if connection.RunBinding == journal.RunBindingFixed {
			if run.ProjectID != projectID {
				return journal.Run{}, fmt.Errorf("%w: start it with the CONTINUA_PROJECT of that run", ErrOtherProject)
			}
			return run, nil
		}
		leaves, err := leavesConnection(ctx, tx, connection.RunBinding, &run, traceID != nil)
		if err != nil {
			return journal.Run{}, err
		}
		if run.ProjectID == projectID && !leaves {
			c.unbound = true
			if traceID != nil {
				if err := tx.TakeTrace(ctx, projectID, *traceID, run.ID); err != nil {
					return journal.Run{}, err
				}
			}
			err = connect(ctx, tx, &executor, &run, connection.RunBinding)
			return run, err
		}
	}
	binding := journal.RunBindingConnection
	if traceID != nil {
		binding = journal.RunBindingContext
	}
	if executor.CaptureGroup != nil {
		run, err := tx.ArmedRunOfGroup(ctx, projectID, *executor.CaptureGroup)
		if err == nil {
			err = connect(ctx, tx, &executor, &run, binding)
		}
		if !errors.Is(err, journal.ErrNotFound) {
			return run, err
		}
	}
	run, err := createRun(ctx, tx, runOf(projectID, &executor), c.Trace, ingest.TraceNameFallback)
	if err != nil {
		return journal.Run{}, err
	}
	c.unbound = true
	err = connect(ctx, tx, &executor, &run, binding)
	return run, err
}

// unsettledRun returns the newest run of the project that has an equal call of the pass whose
// outcome the pass does not know. There the call is denied, or gets the outcome; in another
// run it would run beside the one that may have run.
func unsettledRun(ctx context.Context, tx *journal.Tx, projectID uuid.UUID, c *newCall) (journal.Run, error) {
	unsettled, err := tx.UnsettledCalls(ctx, c.PassID, c.keyPrefix())
	if err != nil {
		return journal.Run{}, err
	}
	var run journal.Run
	var key string
	for i := range unsettled {
		if id := unsettled[i].RunID; id != run.ID { // the calls of a run follow each other
			key = ""
			if run, err = projectRun(ctx, tx, projectID, id); errors.Is(err, journal.ErrNotFound) {
				run.ID = id
				continue
			} else if err != nil {
				return journal.Run{}, err
			}
			// The pass began a call of the tool there, so a policy that cannot be read now is damaged. An
			// error keeps the call from running beside an equal one.
			argsHash, _, err := c.hashIn(ctx, tx, run.Keying())
			if err != nil {
				return journal.Run{}, err
			}
			key = c.callKey(argsHash)
		}
		if key != "" && unsettled[i].HasKey(key) {
			return run, nil
		}
	}
	return journal.Run{}, journal.ErrNotFound
}

// passConnections returns the connections that a call without a trace can join, in order: the
// one of the executor, then the newest one of its pass in the project, when its run is another
// (#735). Another session of the agent life can have started a run with a trace, or a new one
// after the idleWindow. A call with a new trace does not look for them: a new session whose
// first call has a new trace starts a run for that trace.
func passConnections(
	ctx context.Context, tx *journal.Tx, projectID uuid.UUID, e *journal.Executor,
) ([]*journal.Executor, error) {
	newest, err := tx.PassExecutor(ctx, projectID, *e.PassID)
	sameRun := err == nil && e.RunID != nil && *newest.RunID == *e.RunID
	if errors.Is(err, journal.ErrNotFound) || sameRun {
		return []*journal.Executor{e}, nil
	}
	return []*journal.Executor{e, &newest}, err
}

// connect makes the run the one of the executor's connection, which its next calls without
// a trace context join. It does not replace a fixed run.
func connect(
	ctx context.Context, tx *journal.Tx, e *journal.Executor, run *journal.Run, binding journal.RunBinding,
) error {
	if e.RunBinding == journal.RunBindingFixed || ended(run) ||
		e.RunID != nil && *e.RunID == run.ID && e.RunBinding == binding {
		return nil
	}
	e.RunID, e.RunBinding = &run.ID, binding
	_, err := tx.RegisterExecutor(ctx, e)
	return err
}

// leavesConnection reports whether a call starts a new run and does not join run, the one of
// its connection, which got it by binding. newTrace is true when the call has a trace that no
// run has. The first such trace gets its own run, so the calls are in the trace of the agent.
// The later ones do not: an agent can start a trace for each call, and would get a run for each.
// A run that keeps such a call takes its trace in, so the trace has a run from then on.
//
// A call that still runs does not keep the run: the server does not know the ones that the
// agent cancelled, and their steps run until the executor is gone. Their results still go to
// the run that they are in.
//
// A run from a trace context has no idle time for the calls without one: an earlier pass can
// have left a write in doubt there, which only this run shows. The price is that such a
// connection keeps all its calls without a new trace in one run, however many days it lives.
func leavesConnection(
	ctx context.Context, tx *journal.Tx, binding journal.RunBinding, run *journal.Run, newTrace bool,
) (bool, error) {
	if ended(run) || newTrace && binding == journal.RunBindingConnection {
		return true, nil
	}
	if !newTrace && binding == journal.RunBindingContext {
		return false, nil
	}
	last := run.CreatedAt
	if run.LastCallAt != nil {
		last = *run.LastCallAt
	}
	if tx.Now().Sub(last) < idleWindow {
		return false, nil
	}
	end, err := tx.LastStepEnd(ctx, run.ID)
	return tx.Now().Sub(end) >= idleWindow, err
}

// runOf returns a new run for the calls of an executor. Its name is the agent's, which
// the executor knows from the agent's initialize.
func runOf(projectID uuid.UUID, e *journal.Executor) *journal.Run {
	run := &journal.Run{
		ProjectID: projectID, Origin: journal.RunOriginGateway, Name: string(e.Kind), CaptureGroup: e.CaptureGroup,
	}
	if e.CaptureGroup != nil && *e.CaptureGroup == UnknownAgent {
		run.CaptureGroup = nil
	}
	if e.Kind == journal.ExecutorKindSDK {
		run.Origin = journal.RunOriginSDK
	}
	switch {
	case e.ClientInfo != nil && e.ClientInfo.Name != "":
		run.Name = e.ClientInfo.Name
	case e.Server != nil && *e.Server != "":
		run.Name = *e.Server
	}
	return run
}

// projectRun returns the run with this id. A run of another project does not exist for
// the caller.
func projectRun(ctx context.Context, tx *journal.Tx, projectID, runID uuid.UUID) (journal.Run, error) {
	run, err := tx.Run(ctx, runID)
	if err != nil {
		return journal.Run{}, err
	}
	if run.ProjectID != projectID {
		return journal.Run{}, fmt.Errorf("run %s: %w", runID, journal.ErrNotFound)
	}
	return run, nil
}

func ended(r *journal.Run) bool {
	switch r.Status {
	case journal.RunStatusCompleted, journal.RunStatusFailed, journal.RunStatusCancelled:
		return true
	default:
		return false
	}
}

func runEnded(r *journal.Run) error {
	return fmt.Errorf("run %s is %s: %w", r.ID, r.Status, ErrRunEnded)
}

// tracedRunEnded is runEnded for a call that its trace gives the run: a call with this trace
// reaches no other run, also not the one of the `continua run` that started its agent.
func tracedRunEnded(r *journal.Run) error {
	return fmt.Errorf("the trace of this call belongs to run %s, which is %s (send another trace, or none, to reach another run): %w",
		r.ID, r.Status, ErrRunEnded)
}
