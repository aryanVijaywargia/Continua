package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
)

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
	run, _, err := tx.CreateRun(ctx, r, func() (uuid.UUID, error) {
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
	})
	return run, err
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
// keeps running, and Complete records its result. Cancelling also cancels the run's
// pending gates.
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
			if err := tx.CancelGates(ctx, runID); err != nil {
				return err
			}
		}
		return tx.EndRunTrace(ctx, &run)
	})
	return run, err
}

// resolveRun returns the run that a call without a run id joins, and creates it when
// there is none: the run that the baggage names, else the run of the caller's trace, else
// the run that the executor is bound to, as long as it goes on.
//
// The process chain of the executor and the 10 minutes between calls that end a run
// (design 2.2) are not here yet: they come with the identity of runs (#584).
func resolveRun(ctx context.Context, tx *journal.Tx, projectID uuid.UUID, c *Call) (journal.Run, error) {
	if id, ok := c.Trace.runID(); ok {
		return projectRun(ctx, tx, projectID, id)
	}
	executor, err := tx.Executor(ctx, c.ExecutorID)
	if err != nil {
		return journal.Run{}, err
	}
	if traceID, _ := c.Trace.parent(); traceID != nil {
		run, err := tx.RunByTrace(ctx, projectID, *traceID)
		if !errors.Is(err, journal.ErrNotFound) {
			return run, err
		}
		return createRun(ctx, tx, runOf(projectID, &executor), c.Trace, ingest.TraceNameFallback)
	}
	if executor.RunID != nil {
		run, err := tx.Run(ctx, *executor.RunID)
		if err != nil {
			return journal.Run{}, err
		}
		if run.ProjectID == projectID && !ended(&run) {
			return run, nil
		}
	}
	run, err := createRun(ctx, tx, runOf(projectID, &executor), nil, ingest.TraceNameFallback)
	if err != nil {
		return journal.Run{}, err
	}
	executor.RunID = &run.ID
	_, err = tx.RegisterExecutor(ctx, &executor)
	return run, err
}

// runOf returns a new run for the calls of an executor. Its name is the agent's, which
// the executor knows from the agent's initialize.
func runOf(projectID uuid.UUID, e *journal.Executor) *journal.Run {
	run := &journal.Run{
		ProjectID: projectID, Origin: journal.RunOriginGateway, Name: string(e.Kind), CaptureGroup: e.CaptureGroup,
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
