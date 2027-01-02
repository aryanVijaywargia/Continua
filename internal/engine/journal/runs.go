package journal

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/enginesqlite"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// ErrTraceHasRun reports a new run on a trace that another run has: a run is one trace.
var ErrTraceHasRun = errors.New("journal: the trace has a run already")

// RunOrigin is what created a run.
type RunOrigin string

const (
	// RunOriginGateway is an MCP shim, the HTTP front or `continua run`.
	RunOriginGateway RunOrigin = "gateway"
	// RunOriginSDK is an SDK wrapper.
	RunOriginSDK RunOrigin = "sdk"
)

// RunStatus is where a run is in its life.
type RunStatus string

const (
	// RunStatusArmed is a fork or replay run that no caller has bound yet.
	RunStatusArmed RunStatus = "armed"
	// RunStatusOpen is a run that calls can join.
	RunStatusOpen RunStatus = "open"
	// RunStatusWaitingGate and RunStatusInactive are open runs: one has a gate without a decision, and the
	// other has no connected agent (#910). No row has them: ListRuns, GetRun and RunStatuses find them.
	RunStatusWaitingGate RunStatus = "waiting_gate"
	RunStatusInactive    RunStatus = "inactive"
	RunStatusCompleted   RunStatus = "completed"
	RunStatusFailed      RunStatus = "failed"
	RunStatusCancelled   RunStatus = "cancelled"
)

// RunMode tells a live run from a replay run, which has a source run.
type RunMode string

const (
	RunModeLive   RunMode = "live"
	RunModeReplay RunMode = "replay"
)

// Launch is the command that started the agent. It holds no environment value.
type Launch struct {
	Argv []string `json:"argv"`
	Cwd  string   `json:"cwd"`
}

// Process is one OS process. StartTime, in Unix milliseconds as the OS reports it, tells
// it apart from a later process with the same PID.
type Process struct {
	PID       int64 `json:"pid"`
	StartTime int64 `json:"start_time"`
}

// RunOverride is a result that a fork serves in place of the recorded one.
type RunOverride struct {
	Seq    int64      `json:"seq"`
	Output PayloadRef `json:"output"`
}

// Run is one journal run: an agent session's calls, and one trace.
type Run struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	Origin    RunOrigin
	Name      string
	// RunKey, with ProjectID and Name, makes CreateRun idempotent.
	RunKey *string
	Status RunStatus
	Mode   RunMode
	// SourceRunID is the run that a fork or replay run replays.
	SourceRunID *uuid.UUID
	// ReplayThroughSeq is the last source step of the replay set; nil is the whole
	// source run.
	ReplayThroughSeq *int64
	// ReplayReleased is true after "go live" dropped the rest of the replay set.
	ReplayReleased bool
	Overrides      []RunOverride
	CaptureGroup   *string
	Launch         *Launch
	// Process is the `continua run` process that the run is bound to.
	Process       *Process
	PolicyVersion *int64
	// MCPIgnoreArgs is whether the MCP calls of the run are keyed without the ignore_args of its
	// policy. It is nil before the first MCP call, which decides it.
	MCPIgnoreArgs *bool
	// ToolCatalog is a JSON object that maps each server name to its tools/list result.
	ToolCatalog *PayloadRef
	// TraceID is the run's trace (traces.id).
	TraceID    uuid.UUID
	SessionID  *uuid.UUID
	Output     *PayloadRef
	Error      *string
	LastCallAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
	EndedAt    *time.Time
}

// RunDetail is a run with its steps, in seq order, and the gates that it holds or
// opened, oldest first.
type RunDetail struct {
	Run
	Steps []Step
	Gates []Gate
}

// RunFilter selects a page of one project's runs, newest first. A nil filter field
// matches every run.
type RunFilter struct {
	ProjectID uuid.UUID
	Status    *RunStatus
	Origin    *RunOrigin
	Name      *string
	// SourceRunID keeps the forks and replay runs of this run.
	SourceRunID *uuid.UUID
	// CreatedFrom keeps the runs created at or after it.
	CreatedFrom *time.Time
	// Ended keeps the runs that ended, or with false the ones that did not.
	Ended  *bool
	Limit  int
	Offset int
}

// RunList is one page of runs, and the number of runs that the filter selects.
type RunList struct {
	Runs []Run
	// Steps has the step counts of each run of the page that has a step.
	Steps map[uuid.UUID]StepCounts
	Total int
}

// CreateRun creates r with a new id, and the transaction's time as CreatedAt and
// UpdatedAt, and gives it its trace: the trace runs, and ingest no longer changes its
// status. When r has a RunKey and the project has a run with the same name and key, it
// returns that run, and created is false.
//
// newTrace creates the run's trace in this transaction and returns its id, which
// replaces r.TraceID. CreateRun calls it only for a new run, so a repeated create leaves
// no trace without a run. newTrace can also set the fields of r that depend on what it
// writes, such as SessionID. A trace that has a run already is ErrTraceHasRun.
func (t *Tx) CreateRun(
	ctx context.Context, r *Run, newTrace func() (uuid.UUID, error),
) (run Run, created bool, err error) {
	if r.RunKey != nil {
		run, err := t.RunByKey(ctx, r.ProjectID, r.Name, *r.RunKey)
		if !errors.Is(err, ErrNotFound) {
			return run, false, err
		}
	}
	traceID, err := newTrace()
	if err != nil {
		return Run{}, false, fmt.Errorf("create the trace of run %q: %w", r.Name, err)
	}
	var c codec
	pid, startTime := processColumns(r.Process)
	params := enginesqlite.CreateRunParams{
		ID:               uuid.Must(uuid.NewV7()),
		ProjectID:        r.ProjectID,
		Origin:           string(r.Origin),
		Name:             r.Name,
		RunKey:           r.RunKey,
		Status:           string(r.Status),
		Mode:             string(r.Mode),
		SourceRunID:      r.SourceRunID,
		ReplayThroughSeq: r.ReplayThroughSeq,
		ReplayReleased:   flag(r.ReplayReleased),
		Overrides:        c.encode(r.Overrides),
		CaptureGroup:     r.CaptureGroup,
		Launch:           c.encode(r.Launch),
		ProcessPid:       pid,
		ProcessStartTime: startTime,
		PolicyVersion:    r.PolicyVersion,
		ToolCatalogRef:   c.encode(r.ToolCatalog),
		TraceID:          traceID,
		SessionID:        r.SessionID,
		OutputRef:        c.encode(r.Output),
		Error:            r.Error,
		LastCallAt:       microsPtr(r.LastCallAt),
		Now:              t.now.UnixMicro(),
		EndedAt:          microsPtr(r.EndedAt),
		McpIgnoreArgs:    flagPtr(r.MCPIgnoreArgs),
	}
	if c.err != nil {
		return Run{}, false, fmt.Errorf("encode run %q: %w", r.Name, c.err)
	}
	row, err := t.q.CreateRun(ctx, params)
	// The name and key are free, as checked above, so only trace_id can be taken.
	if sqlite.IsUniqueViolation(err) {
		return Run{}, false, fmt.Errorf("create run %q on trace %s: %w", r.Name, traceID, ErrTraceHasRun)
	}
	if err != nil {
		return Run{}, false, fmt.Errorf("create run %q: %w", r.Name, err)
	}
	if err := t.q.StartRunTrace(ctx, enginesqlite.StartRunTraceParams{
		RunID: &row.ID, Now: t.now.UnixMicro(), TraceID: traceID,
	}); err != nil {
		return Run{}, false, fmt.Errorf("give trace %s to run %s: %w", traceID, row.ID, err)
	}
	run, err = runFromRow(&row)
	return run, true, err
}

// UpdateRun writes the fields of r that change after a run is created: Status,
// ReplayReleased, Overrides, CaptureGroup, Launch, Process, PolicyVersion, MCPIgnoreArgs, ToolCatalog,
// SessionID, Output, Error, LastCallAt and EndedAt. It sets UpdatedAt to the
// transaction's time.
func (t *Tx) UpdateRun(ctx context.Context, r *Run) (Run, error) {
	var c codec
	pid, startTime := processColumns(r.Process)
	params := enginesqlite.UpdateRunParams{
		ID:               r.ID,
		Status:           string(r.Status),
		ReplayReleased:   flag(r.ReplayReleased),
		Overrides:        c.encode(r.Overrides),
		CaptureGroup:     r.CaptureGroup,
		Launch:           c.encode(r.Launch),
		ProcessPid:       pid,
		ProcessStartTime: startTime,
		PolicyVersion:    r.PolicyVersion,
		ToolCatalogRef:   c.encode(r.ToolCatalog),
		SessionID:        r.SessionID,
		OutputRef:        c.encode(r.Output),
		Error:            r.Error,
		LastCallAt:       microsPtr(r.LastCallAt),
		EndedAt:          microsPtr(r.EndedAt),
		McpIgnoreArgs:    flagPtr(r.MCPIgnoreArgs),
		Now:              t.now.UnixMicro(),
	}
	if c.err != nil {
		return Run{}, fmt.Errorf("encode run %s: %w", r.ID, c.err)
	}
	row, err := t.q.UpdateRun(ctx, params)
	if err != nil {
		return Run{}, rowErr(err, "run "+r.ID.String())
	}
	return runFromRow(&row)
}

// TakeTrace records that the run took in a trace of its project that no run had: a call with
// that trace stayed in it. RunByTrace finds the run by the trace then. A trace keeps the first
// run that took it in.
func (t *Tx) TakeTrace(ctx context.Context, projectID uuid.UUID, externalTraceID string, runID uuid.UUID) error {
	err := t.q.TakeTrace(ctx, enginesqlite.TakeTraceParams{
		ProjectID: projectID, ExternalTraceID: externalTraceID, RunID: runID,
	})
	if err != nil {
		return fmt.Errorf("record trace %s in run %s: %w", externalTraceID, runID, err)
	}
	return nil
}

// TouchRun sets the time of the run's last call to the transaction's time.
func (t *Tx) TouchRun(ctx context.Context, id uuid.UUID) error {
	now := t.now.UnixMicro()
	if err := t.q.SetRunLastCall(ctx, enginesqlite.SetRunLastCallParams{Now: &now, ID: id}); err != nil {
		return fmt.Errorf("set the last call of run %s: %w", id, err)
	}
	return nil
}

// EndRunTrace gives the trace of a run the run's end status, and an end that is not
// before the transaction's time, and rolls the trace up.
func (t *Tx) EndRunTrace(ctx context.Context, r *Run) error {
	now := t.now.UnixMicro()
	if err := t.q.EndRunTrace(ctx, enginesqlite.EndRunTraceParams{
		Status: string(r.Status), EndedAt: now, Now: now, TraceID: r.TraceID,
	}); err != nil {
		return fmt.Errorf("end the trace of run %s: %w", r.ID, err)
	}
	if err := t.Platform.RollupTrace(ctx, r.TraceID); err != nil {
		return fmt.Errorf("roll up the trace of run %s: %w", r.ID, err)
	}
	return nil
}

// RunByTrace returns the run of the project's trace with this external id: the run on the
// trace, or else the one that took it in (TakeTrace).
func (r reader) RunByTrace(ctx context.Context, projectID uuid.UUID, externalTraceID string) (Run, error) {
	row, err := r.q.GetRunByTraceID(ctx, enginesqlite.GetRunByTraceIDParams{
		ProjectID: projectID, ExternalTraceID: externalTraceID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		row, err = r.q.GetRunByTakenTrace(ctx, enginesqlite.GetRunByTakenTraceParams{
			ProjectID: projectID, ExternalTraceID: externalTraceID,
		})
	}
	if err != nil {
		return Run{}, rowErr(err, "run of trace "+externalTraceID)
	}
	return runFromRow(&row)
}

// Run returns the run with this id, in any project.
func (r reader) Run(ctx context.Context, id uuid.UUID) (Run, error) {
	row, err := r.q.GetRun(ctx, id)
	if err != nil {
		return Run{}, rowErr(err, "run "+id.String())
	}
	return runFromRow(&row)
}

// RunByProcess returns the run of a `continua run` process, in any project.
func (r reader) RunByProcess(ctx context.Context, p Process) (Run, error) {
	row, err := r.q.GetRunByProcess(ctx, enginesqlite.GetRunByProcessParams{ProcessPid: &p.PID, ProcessStartTime: &p.StartTime})
	if err != nil {
		return Run{}, rowErr(err, fmt.Sprintf("run of process %d", p.PID))
	}
	return runFromRow(&row)
}

// RunByKey returns the project's run with this name and run key.
func (r reader) RunByKey(ctx context.Context, projectID uuid.UUID, name, runKey string) (Run, error) {
	row, err := r.q.GetRunByKey(ctx, enginesqlite.GetRunByKeyParams{ProjectID: projectID, Name: name, RunKey: &runKey})
	if err != nil {
		return Run{}, rowErr(err, fmt.Sprintf("run %q with key %q", name, runKey))
	}
	return runFromRow(&row)
}

// Run returns the run with this id, in any project.
func (s *Store) Run(ctx context.Context, id uuid.UUID) (Run, error) {
	return read(ctx, s, fmt.Errorf("run %s: %w", id, ErrNotFound), func(r reader) (Run, error) {
		return r.Run(ctx, id)
	})
}

// RunByKey returns the project's run with this name and run key.
func (s *Store) RunByKey(ctx context.Context, projectID uuid.UUID, name, runKey string) (Run, error) {
	return read(ctx, s, fmt.Errorf("run %q with key %q: %w", name, runKey, ErrNotFound), func(r reader) (Run, error) {
		return r.RunByKey(ctx, projectID, name, runKey)
	})
}

// GetRun returns the project's run with this id, with its steps and gates. A gate whose
// time passed is expired.
func (s *Store) GetRun(ctx context.Context, projectID, id uuid.UUID) (RunDetail, error) {
	now := time.Now()
	return read(ctx, s, fmt.Errorf("run %s: %w", id, ErrNotFound), func(r reader) (RunDetail, error) {
		row, err := r.q.GetProjectRun(ctx, enginesqlite.GetProjectRunParams{ID: id, ProjectID: projectID})
		if err != nil {
			return RunDetail{}, rowErr(err, "run "+id.String())
		}
		run, err := runFromRow(&row)
		if err != nil {
			return RunDetail{}, err
		}
		steps, err := r.runSteps(ctx, id)
		if err != nil {
			return RunDetail{}, err
		}
		gates, err := r.runGates(ctx, id, now)
		if err != nil {
			return RunDetail{}, err
		}
		active, err := s.activeRuns(ctx, r, now)
		if err != nil {
			return RunDetail{}, err
		}
		statuses, err := active.statuses(ctx, r, now, []uuid.UUID{id})
		if err != nil {
			return RunDetail{}, err
		}
		run.Status = statuses[id]
		return RunDetail{Run: run, Steps: steps, Gates: gates}, nil
	})
}

// ToolCatalogs returns the tools/list results that the run has, by server name.
func (r reader) ToolCatalogs(ctx context.Context, run *Run) (map[string]json.RawMessage, error) {
	catalogs := map[string]json.RawMessage{}
	if run.ToolCatalog == nil {
		return catalogs, nil
	}
	value, err := r.Value(ctx, *run.ToolCatalog)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(value, &catalogs); err != nil {
		return nil, fmt.Errorf("decode the tool catalogs of run %s: %w", run.ID, err)
	}
	return catalogs, nil
}

// ToolCatalogs returns the tools/list results that the project's run has, by server name.
func (s *Store) ToolCatalogs(ctx context.Context, projectID, id uuid.UUID) (map[string]json.RawMessage, error) {
	absent := fmt.Errorf("run %s: %w", id, ErrNotFound)
	return read(ctx, s, absent, func(r reader) (map[string]json.RawMessage, error) {
		row, err := r.q.GetProjectRun(ctx, enginesqlite.GetProjectRunParams{ID: id, ProjectID: projectID})
		if err != nil {
			return nil, rowErr(err, "run "+id.String())
		}
		run, err := runFromRow(&row)
		if err != nil {
			return nil, err
		}
		return r.ToolCatalogs(ctx, &run)
	})
}

// ListRuns returns the page of runs that f selects, and their number.
//
//nolint:gocritic // hugeParam: by value, as store.Store takes its filters.
func (s *Store) ListRuns(ctx context.Context, f RunFilter) (RunList, error) {
	now := time.Now()
	return read(ctx, s, nil, func(r reader) (RunList, error) {
		active, err := s.activeRuns(ctx, r, now)
		if err != nil {
			return RunList{}, err
		}
		status, origin, createdFrom := optionalText(f.Status), optionalText(f.Origin), microsPtr(f.CreatedFrom)
		var ended *int64
		if f.Ended != nil {
			value := flag(*f.Ended)
			ended = &value
		}
		rows, err := r.q.ListRuns(ctx, enginesqlite.ListRunsParams{
			ProjectID: f.ProjectID, Status: status, Origin: origin, Name: f.Name, SourceRunID: f.SourceRunID,
			CreatedFrom: createdFrom, Ended: ended, Now: now.UnixMicro(), QuietSince: active.quietSince, ActiveRuns: active.runs,
			PageLimit: int64(f.Limit), PageOffset: int64(f.Offset),
		})
		if err != nil {
			return RunList{}, fmt.Errorf("list runs: %w", err)
		}
		total, err := r.q.CountRuns(ctx, enginesqlite.CountRunsParams{
			ProjectID: f.ProjectID, Status: status, Origin: origin, Name: f.Name, SourceRunID: f.SourceRunID,
			CreatedFrom: createdFrom, Ended: ended, Now: now.UnixMicro(), QuietSince: active.quietSince, ActiveRuns: active.runs,
		})
		if err != nil {
			return RunList{}, fmt.Errorf("count runs: %w", err)
		}
		list := RunList{Runs: make([]Run, 0, len(rows)), Total: int(total)}
		ids := make([]uuid.UUID, 0, len(rows))
		for i := range rows {
			run, err := runFromRow(&rows[i])
			if err != nil {
				return RunList{}, err
			}
			list.Runs = append(list.Runs, run)
			ids = append(ids, run.ID)
		}
		statuses, err := active.statuses(ctx, r, now, ids)
		if err != nil {
			return RunList{}, err
		}
		for i := range list.Runs {
			list.Runs[i].Status = statuses[list.Runs[i].ID]
		}
		list.Steps, err = r.countSteps(ctx, ids)
		return list, err
	})
}

func runFromRow(row *enginesqlite.EngineRun) (Run, error) {
	run := Run{
		ID:               row.ID,
		ProjectID:        row.ProjectID,
		Origin:           RunOrigin(row.Origin),
		Name:             row.Name,
		RunKey:           row.RunKey,
		Status:           RunStatus(row.Status),
		Mode:             RunMode(row.Mode),
		SourceRunID:      row.SourceRunID,
		ReplayThroughSeq: row.ReplayThroughSeq,
		ReplayReleased:   row.ReplayReleased != 0,
		CaptureGroup:     row.CaptureGroup,
		PolicyVersion:    row.PolicyVersion,
		TraceID:          row.TraceID,
		SessionID:        row.SessionID,
		Error:            row.Error,
		LastCallAt:       fromMicrosPtr(row.LastCallAt),
		CreatedAt:        fromMicros(row.CreatedAt),
		UpdatedAt:        fromMicros(row.UpdatedAt),
		EndedAt:          fromMicrosPtr(row.EndedAt),
		MCPIgnoreArgs:    boolPtr(row.McpIgnoreArgs),
	}
	// The schema sets both process columns or neither.
	if row.ProcessPid != nil {
		run.Process = &Process{PID: *row.ProcessPid, StartTime: *row.ProcessStartTime}
	}
	var c codec
	c.decode(row.Overrides, &run.Overrides)
	c.decode(row.Launch, &run.Launch)
	c.decode(row.ToolCatalogRef, &run.ToolCatalog)
	c.decode(row.OutputRef, &run.Output)
	if c.err != nil {
		return Run{}, fmt.Errorf("decode run %s: %w", row.ID, c.err)
	}
	return run, nil
}

// processColumns binds a process as its two columns, both NULL for none.
func processColumns(p *Process) (pid, startTime *int64) {
	if p == nil {
		return nil, nil
	}
	return &p.PID, &p.StartTime
}

// flagPtr binds an optional bool, and boolPtr reads one.
func flagPtr(v *bool) *int64 {
	if v == nil {
		return nil
	}
	n := flag(*v)
	return &n
}

func boolPtr(v *int64) *bool {
	if v == nil {
		return nil
	}
	b := *v != 0
	return &b
}

// optionalText binds an optional enum filter as nullable text.
func optionalText[T ~string](v *T) *string {
	if v == nil {
		return nil
	}
	text := string(*v)
	return &text
}
