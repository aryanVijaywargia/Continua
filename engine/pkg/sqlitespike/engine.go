package sqlitespike

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	"github.com/continua-ai/continua/engine/internal/activity"
	"github.com/continua-ai/continua/engine/internal/workflow"
	publichistory "github.com/continua-ai/continua/engine/pkg/history"
)

var (
	// ErrStaleClaim means another claimant owns the run or task now.
	ErrStaleClaim = errors.New("sqlitespike: stale claim")
	// ErrNotPorted marks engine paths the spike does not cover.
	ErrNotPorted = errors.New("sqlitespike: path not ported in the spike")
)

// Engine runs the minimum engine path on one SQLite file.
type Engine struct {
	DB            *DB
	Defs          *workflow.Registry
	Acts          *activity.Registry
	ProjectID     uuid.UUID
	RunLease      time.Duration
	ActivityLease time.Duration
	// Waker, when set, is notified after each commit that creates work, so
	// loops in this process wake at once. Other processes see the commit
	// through their data_version watcher.
	Waker *Waker
	// OnSignalConsumed, when set, gets each signal payload an activation
	// consumed and the time the run was claimed (signal-to-wake latency).
	OnSignalConsumed func(payload json.RawMessage, claimedAt time.Time)
	// BeforeActivityComplete, when set, runs after the handler and before the
	// completion commit. Crash tests exit the process here.
	BeforeActivityComplete func(task *enginedb.EngineActivityTask)
}

func (e *Engine) notify() {
	if e.Waker != nil {
		e.Waker.Notify()
	}
}

func (e *Engine) appendHistory(ctx context.Context, tx *sql.Tx, run *enginedb.EngineRun, seq int32, eventType string, payload []byte) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO engine_history (project_id, instance_id, run_id, sequence_no, event_type, payload, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		run.ProjectID.String(), run.InstanceID.String(), run.ID.String(), seq, eventType, jsonArg(payload), nowUS()).Scan(&id)
	return id, err
}

func insertInstance(ctx context.Context, tx *sql.Tx, id, projectID uuid.UUID, key, definitionName string) error {
	now := nowUS()
	_, err := tx.ExecContext(ctx, `INSERT INTO engine_instances (id, project_id, instance_key, definition_name, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`, id.String(), projectID.String(), key, definitionName, now, now)
	return err
}

func insertRun(ctx context.Context, tx *sql.Tx, run *enginedb.EngineRun) error {
	now := nowUS()
	_, err := tx.ExecContext(ctx, `INSERT INTO engine_runs (id, project_id, instance_id, run_number, definition_version,
		status, ready_at, created_at, updated_at, parent_run_id, root_run_id, child_key, child_depth)
		VALUES (?, ?, ?, ?, ?, 'queued', ?, ?, ?, ?, ?, ?, ?)`,
		run.ID.String(), run.ProjectID.String(), run.InstanceID.String(), run.RunNumber, run.DefinitionVersion,
		now, now, now, uuidArg(run.ParentRunID), run.RootRunID.String(), run.ChildKey, run.ChildDepth)
	return err
}

// Start creates an instance and its first run, with workflow.started at sequence 1.
func (e *Engine) Start(ctx context.Context, instanceKey, name, version string, input any) (uuid.UUID, error) {
	rawInput, err := publichistory.MarshalPayload(input)
	if err != nil {
		return uuid.Nil, err
	}
	started, err := publichistory.MarshalPayload(publichistory.WorkflowStartedPayload{
		DefinitionName: name, DefinitionVersion: version, InstanceKey: instanceKey, Input: rawInput,
	})
	if err != nil {
		return uuid.Nil, err
	}
	run := enginedb.EngineRun{
		ID: uuid.New(), ProjectID: e.ProjectID, InstanceID: uuid.New(), RunNumber: 1, DefinitionVersion: version,
	}
	run.RootRunID = run.ID
	err = e.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := insertInstance(ctx, tx, run.InstanceID, e.ProjectID, instanceKey, name); err != nil {
			return err
		}
		if err := insertRun(ctx, tx, &run); err != nil {
			return err
		}
		_, err := e.appendHistory(ctx, tx, &run, 1, publichistory.EventWorkflowStarted, started)
		return err
	})
	if err != nil {
		return uuid.Nil, err
	}
	e.notify()
	return run.ID, nil
}

// claimRunSQL is ClaimNextRun without FOR NO KEY UPDATE SKIP LOCKED: the
// immediate transaction already holds the only write lock.
const claimRunSQL = `UPDATE engine_runs
SET status = 'running', claimed_by = :worker, claimed_at = :now, lease_expires_at = :now + :lease,
    attempt_count = attempt_count + 1, updated_at = :now
WHERE id = (
    SELECT id FROM engine_runs
    WHERE (status = 'queued' AND ready_at <= :now)
       OR (status = 'running' AND lease_expires_at IS NOT NULL AND lease_expires_at < :now)
    ORDER BY ready_at, id
    LIMIT 1)
RETURNING ` + runCols

// ClaimRun leases the next ready run, or a run whose lease expired. It returns
// sql.ErrNoRows when there is none.
func (e *Engine) ClaimRun(ctx context.Context, workerID string) (enginedb.EngineRun, error) {
	var run enginedb.EngineRun
	err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		var err error
		run, err = scanRun(tx.QueryRowContext(ctx, claimRunSQL,
			sql.Named("worker", workerID), sql.Named("now", nowUS()), sql.Named("lease", e.RunLease.Microseconds())))
		return err
	})
	return run, err
}

// Activate replays a claimed run and commits its decision in one immediate
// transaction, the port of Activator.Activate.
func (e *Engine) Activate(ctx context.Context, claimed *enginedb.EngineRun, claimedAt time.Time) error {
	var consumedSignals []json.RawMessage
	err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		consumedSignals = consumedSignals[:0]
		run, err := getRun(ctx, tx, claimed.ID)
		if err != nil {
			return err
		}
		if run.Status != enginedb.EngineRunLifecycleStatusRunning || !sameClaim(run.ClaimedBy, claimed.ClaimedBy) {
			return ErrStaleClaim
		}
		instance, err := getInstance(ctx, tx, run.InstanceID)
		if err != nil {
			return err
		}
		historyRows, err := HistoryByRun(ctx, tx, run.ID)
		if err != nil {
			return err
		}
		tasks, err := queryAll(ctx, tx, scanTask, `SELECT `+taskCols+` FROM engine_activity_tasks WHERE run_id = ? ORDER BY created_at, id`, run.ID.String())
		if err != nil {
			return err
		}
		children, err := queryAll(ctx, tx, scanChildOutcome, childOutcomeQuery, run.ProjectID.String(), run.ID.String())
		if err != nil {
			return err
		}
		inbox, err := queryAll(ctx, tx, scanInbox, `SELECT `+inboxCols+` FROM engine_inbox
			WHERE run_id = ? AND status = 'pending' AND available_at <= ? ORDER BY available_at, ordinal`, run.ID.String(), nowUS())
		if err != nil {
			return err
		}
		definition, ok := e.Defs.Get(instance.DefinitionName, run.DefinitionVersion)
		if !ok {
			return fmt.Errorf("%w: definition %s@%s not registered", ErrNotPorted, instance.DefinitionName, run.DefinitionVersion)
		}
		decision, err := workflow.SpikeReplay(definition, &run, historyRows, tasks, children, inbox)
		if err != nil {
			return err
		}
		for _, item := range inbox {
			if item.Kind == "signal" && containsUUID(decision.ConsumedInboxIDs, item.ID) {
				consumedSignals = append(consumedSignals, item.Payload)
			}
		}
		return e.commit(ctx, tx, &instance, &run, &decision)
	})
	if err != nil {
		return err
	}
	e.notify()
	if e.OnSignalConsumed != nil {
		for _, payload := range consumedSignals {
			e.OnSignalConsumed(payload, claimedAt)
		}
	}
	return nil
}

func containsUUID(ids []uuid.UUID, id uuid.UUID) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}

func sameClaim(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

// commit is the port of Activator.commitDecision for the waiting, completed and
// failed decisions, with new activities, timers and child workflows.
func (e *Engine) commit(ctx context.Context, tx *sql.Tx, instance *enginedb.EngineInstance, run *enginedb.EngineRun, d *workflow.SpikeDecision) error {
	if len(d.ChildWaitFailures) > 0 || d.CancelledWait != nil {
		return fmt.Errorf("%w: child wait failures and cancelled waits", ErrNotPorted)
	}
	now := nowUS()
	for _, id := range d.ConsumedInboxIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE engine_inbox SET status = 'processed', resolved_at = ?, claimed_by = NULL,
			claimed_at = NULL, lease_expires_at = NULL, updated_at = ? WHERE id = ? AND status = 'pending'`, now, now, id.String()); err != nil {
			return err
		}
	}

	seq := d.NextSequence
	var activityHistoryID, timerHistoryID int64
	for _, event := range d.Events {
		id, err := e.appendHistory(ctx, tx, run, seq, event.EventType, event.Payload)
		if err != nil {
			return fmt.Errorf("append %s at %d: %w", event.EventType, seq, err)
		}
		switch event.EventType {
		case publichistory.EventActivityScheduled:
			activityHistoryID = id
		case publichistory.EventTimerScheduled:
			timerHistoryID = id
		}
		seq++
	}

	if d.NewChildWorkflow != nil {
		if err := e.startChild(ctx, tx, instance, run, &d.NewChildWorkflow.Scheduled, seq); err != nil {
			return err
		}
	}
	if d.NewActivity != nil {
		opts := d.NewActivity.Options
		_, err := tx.ExecContext(ctx, `INSERT INTO engine_activity_tasks (id, project_id, instance_id, run_id, history_id,
			activity_key, activity_type, input, available_at, execution_target, max_attempts, initial_backoff_ms,
			max_backoff_ms, backoff_multiplier, start_to_close_timeout_ms, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			uuid.NewString(), run.ProjectID.String(), run.InstanceID.String(), run.ID.String(), activityHistoryID,
			d.NewActivity.Scheduled.ActivityKey, d.NewActivity.Scheduled.ActivityType, jsonArg(d.NewActivity.Scheduled.Input),
			run.ReadyAt.UnixMicro(), opts.ExecutionTarget, opts.MaxAttempts, opts.InitialBackoffMS,
			opts.MaxBackoffMS, opts.BackoffMultiplier, opts.StartToCloseTimeoutMS, now, now)
		if err != nil {
			return fmt.Errorf("create activity task: %w", err)
		}
	}
	if d.NewTimer != nil {
		payload, err := publichistory.MarshalPayload(*d.NewTimer)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO engine_inbox (id, project_id, instance_id, run_id, history_id, kind,
			payload, available_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 'timer', ?, ?, ?, ?)`,
			uuid.NewString(), run.ProjectID.String(), run.InstanceID.String(), run.ID.String(), timerHistoryID,
			jsonArg(payload), d.NewTimer.DueAt.UnixMicro(), now, now); err != nil {
			return fmt.Errorf("create timer: %w", err)
		}
	}

	switch string(d.Kind) {
	case workflow.SpikeDecisionWaiting:
		return expectOne(tx.ExecContext(ctx, `UPDATE engine_runs SET status = 'waiting', waiting_for = ?, custom_status = ?,
			result = NULL, completed_at = NULL, last_error_code = NULL, last_error_message = NULL, claimed_by = NULL,
			claimed_at = NULL, lease_expires_at = NULL, updated_at = ? WHERE id = ? AND status = 'running' AND claimed_by = ?`,
			jsonArg(d.WaitingFor), jsonArg(d.CustomStatus), now, run.ID.String(), run.ClaimedBy))
	case workflow.SpikeDecisionCompleted:
		if err := expectOne(tx.ExecContext(ctx, `UPDATE engine_runs SET status = 'completed', result = ?, custom_status = ?,
			waiting_for = NULL, completed_at = ?, last_error_code = NULL, last_error_message = NULL, claimed_by = NULL,
			claimed_at = NULL, lease_expires_at = NULL, updated_at = ? WHERE id = ? AND status = 'running' AND claimed_by = ?`,
			jsonArg(d.Result), jsonArg(d.CustomStatus), now, now, run.ID.String(), run.ClaimedBy)); err != nil {
			return err
		}
		return e.finishRun(ctx, tx, run, "completed")
	case workflow.SpikeDecisionFailed:
		if err := expectOne(tx.ExecContext(ctx, `UPDATE engine_runs SET status = 'failed', result = NULL, custom_status = ?,
			waiting_for = NULL, completed_at = ?, last_error_code = ?, last_error_message = ?, claimed_by = NULL,
			claimed_at = NULL, lease_expires_at = NULL, updated_at = ? WHERE id = ? AND status = 'running' AND claimed_by = ?`,
			jsonArg(d.CustomStatus), now, d.FailureCode, d.FailureMessage, now, run.ID.String(), run.ClaimedBy)); err != nil {
			return err
		}
		return e.finishRun(ctx, tx, run, "failed")
	default:
		return fmt.Errorf("%w: decision %s", ErrNotPorted, d.Kind)
	}
}

func expectOne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStaleClaim
	}
	return nil
}

// finishRun closes the run's open work, settles its child relationship, wakes a
// parent that waits on it, and settles the instance.
func (e *Engine) finishRun(ctx context.Context, tx *sql.Tx, run *enginedb.EngineRun, status string) error {
	now := nowUS()
	if _, err := tx.ExecContext(ctx, `UPDATE engine_activity_tasks SET status = 'cancelled', claimed_by = NULL, claimed_at = NULL,
		lease_expires_at = NULL, updated_at = ? WHERE run_id = ? AND status IN ('queued', 'claimed')`, now, run.ID.String()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE engine_inbox SET status = 'discarded', resolved_at = ?, claimed_by = NULL,
		claimed_at = NULL, lease_expires_at = NULL, updated_at = ? WHERE run_id = ? AND status IN ('pending', 'claimed')`,
		now, now, run.ID.String()); err != nil {
		return err
	}
	if run.ParentRunID.Valid {
		var parentRunID, childKey string
		var waitFailedAt sql.NullInt64
		err := tx.QueryRowContext(ctx, `UPDATE engine_child_workflows SET terminal_child_run_id = ?, status = ?, updated_at = ?
			WHERE project_id = ? AND current_child_run_id = ? AND status = 'active'
			RETURNING parent_run_id, child_key, parent_wait_failed_at`,
			run.ID.String(), status, now, run.ProjectID.String(), run.ID.String()).Scan(&parentRunID, &childKey, &waitFailedAt)
		if err != nil {
			return fmt.Errorf("settle child relationship: %w", err)
		}
		if !waitFailedAt.Valid {
			// WakeWaitingChildWorkflowRun: `waiting_for @> jsonb_build_object(...)` becomes json_extract.
			if _, err := tx.ExecContext(ctx, `UPDATE engine_runs SET status = 'queued', waiting_for = NULL, claimed_by = NULL,
				claimed_at = NULL, lease_expires_at = NULL, ready_at = ?, updated_at = ?
				WHERE id = ? AND status = 'waiting'
				  AND json_extract(waiting_for, '$.kind') = 'child_workflow'
				  AND json_extract(waiting_for, '$.child_key') = ?`, now, now, parentRunID, childKey); err != nil {
				return err
			}
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE engine_instances SET status = ?, updated_at = ? WHERE id = ?`, status, now, run.InstanceID.String())
	return err
}

// startChild is the create path of createOrAttachChildExecution plus the
// parent's child_workflow.started event.
func (e *Engine) startChild(ctx context.Context, tx *sql.Tx, parentInstance *enginedb.EngineInstance, parent *enginedb.EngineRun,
	scheduled *publichistory.ChildWorkflowScheduledPayload, seq int32,
) error {
	childKey := scheduled.ChildKey
	child := enginedb.EngineRun{
		ID: uuid.New(), ProjectID: parent.ProjectID, InstanceID: uuid.New(), RunNumber: 1,
		DefinitionVersion: scheduled.DefinitionVersion, RootRunID: parent.RootRunID, ChildKey: &childKey,
		ChildDepth: parent.ChildDepth + 1,
	}
	child.ParentRunID.Bytes, child.ParentRunID.Valid = parent.ID, true
	if err := insertInstance(ctx, tx, child.InstanceID, parent.ProjectID, scheduled.ChildInstanceKey, scheduled.DefinitionName); err != nil {
		return fmt.Errorf("create child instance: %w", err)
	}
	if err := insertRun(ctx, tx, &child); err != nil {
		return fmt.Errorf("create child run: %w", err)
	}
	started, err := publichistory.MarshalPayload(publichistory.WorkflowStartedPayload{
		DefinitionName: scheduled.DefinitionName, DefinitionVersion: scheduled.DefinitionVersion,
		InstanceKey: scheduled.ChildInstanceKey, Input: scheduled.Input,
	})
	if err != nil {
		return err
	}
	if _, err := e.appendHistory(ctx, tx, &child, 1, publichistory.EventWorkflowStarted, started); err != nil {
		return err
	}
	now := nowUS()
	if _, err := tx.ExecContext(ctx, `INSERT INTO engine_child_workflows (id, project_id, parent_instance_id, parent_run_id,
		child_key, requested_definition_name, requested_definition_version, child_instance_id, child_instance_key,
		current_child_run_id, root_run_id, child_depth, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), parent.ProjectID.String(), parentInstance.ID.String(), parent.ID.String(), childKey,
		scheduled.DefinitionName, scheduled.DefinitionVersion, child.InstanceID.String(), scheduled.ChildInstanceKey,
		child.ID.String(), child.RootRunID.String(), child.ChildDepth, now, now); err != nil {
		return fmt.Errorf("create child relationship: %w", err)
	}
	parentStarted, err := publichistory.MarshalPayload(publichistory.ChildWorkflowStartedPayload{
		ChildKey: childKey, ChildInstanceID: child.InstanceID.String(), ChildInstanceKey: scheduled.ChildInstanceKey,
		ChildRunID: child.ID.String(), RootRunID: child.RootRunID.String(), ChildDepth: child.ChildDepth,
	})
	if err != nil {
		return err
	}
	_, err = e.appendHistory(ctx, tx, parent, seq, publichistory.EventChildWorkflowStarted, parentStarted)
	return err
}

const claimTaskSQL = `UPDATE engine_activity_tasks
SET status = 'claimed', claimed_by = :worker, claimed_at = :now, lease_expires_at = :now + :lease,
    lease_duration_ms = :lease / 1000, attempt_count = attempt_count + 1, updated_at = :now
WHERE id = (
    SELECT id FROM engine_activity_tasks
    WHERE execution_target = 'local'
      AND ((status = 'queued' AND available_at <= :now)
        OR (status = 'claimed' AND lease_expires_at IS NOT NULL AND lease_expires_at < :now))
    ORDER BY available_at, id
    LIMIT 1)
RETURNING ` + taskCols

// ClaimActivity leases the next local activity task. sql.ErrNoRows means none.
func (e *Engine) ClaimActivity(ctx context.Context, workerID string) (enginedb.EngineActivityTask, error) {
	var task enginedb.EngineActivityTask
	err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		var err error
		task, err = scanTask(tx.QueryRowContext(ctx, claimTaskSQL,
			sql.Named("worker", workerID), sql.Named("now", nowUS()), sql.Named("lease", e.ActivityLease.Microseconds())))
		return err
	})
	return task, err
}

// RunActivity runs the handler outside any transaction, then records the
// outcome and wakes the run. A handler error fails the task (no retries in
// the spike).
func (e *Engine) RunActivity(ctx context.Context, task *enginedb.EngineActivityTask, workerID string) error {
	handler, ok := e.Acts.Get(task.ActivityType)
	if !ok {
		return fmt.Errorf("%w: activity %s not registered", ErrNotPorted, task.ActivityType)
	}
	output, handlerErr := handler(ctx, task.Input)
	if e.BeforeActivityComplete != nil {
		e.BeforeActivityComplete(task)
	}
	err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		now := nowUS()
		var res sql.Result
		var err error
		if handlerErr == nil {
			res, err = tx.ExecContext(ctx, `UPDATE engine_activity_tasks SET status = 'completed', output = ?, completed_at = ?,
				claimed_by = NULL, claimed_at = NULL, lease_expires_at = NULL, updated_at = ?
				WHERE id = ? AND status = 'claimed' AND claimed_by = ?`, jsonArg(output), now, now, task.ID.String(), workerID)
		} else {
			res, err = tx.ExecContext(ctx, `UPDATE engine_activity_tasks SET status = 'failed', last_error_code = 'activity_failed',
				last_error_message = ?, completed_at = ?, claimed_by = NULL, claimed_at = NULL, lease_expires_at = NULL, updated_at = ?
				WHERE id = ? AND status = 'claimed' AND claimed_by = ?`, handlerErr.Error(), now, now, task.ID.String(), workerID)
		}
		if err := expectOne(res, err); err != nil {
			return err
		}
		return wakeWaitingRun(ctx, tx, task.RunID)
	})
	if err != nil {
		return err
	}
	e.notify()
	return nil
}

func wakeWaitingRun(ctx context.Context, tx *sql.Tx, runID uuid.UUID) error {
	now := nowUS()
	_, err := tx.ExecContext(ctx, `UPDATE engine_runs SET status = 'queued', waiting_for = NULL, claimed_by = NULL,
		claimed_at = NULL, lease_expires_at = NULL, ready_at = ?, updated_at = ? WHERE id = ? AND status = 'waiting'`,
		now, now, runID.String())
	return err
}

// Signal records a signal in the inbox of the instance's latest run and wakes it.
func (e *Engine) Signal(ctx context.Context, instanceKey, name string, payload any) error {
	rawPayload, err := publichistory.MarshalPayload(payload)
	if err != nil {
		return err
	}
	signal, err := publichistory.MarshalPayload(publichistory.SignalReceivedPayload{SignalName: name, Payload: rawPayload})
	if err != nil {
		return err
	}
	err = e.DB.Write(ctx, func(tx *sql.Tx) error {
		run, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runCols+` FROM engine_runs WHERE instance_id =
			(SELECT id FROM engine_instances WHERE project_id = ? AND instance_key = ?) ORDER BY run_number DESC LIMIT 1`,
			e.ProjectID.String(), instanceKey))
		if err != nil {
			return fmt.Errorf("signal %s: %w", instanceKey, err)
		}
		switch run.Status {
		case enginedb.EngineRunLifecycleStatusCompleted, enginedb.EngineRunLifecycleStatusFailed,
			enginedb.EngineRunLifecycleStatusCancelled, enginedb.EngineRunLifecycleStatusTerminated:
			return fmt.Errorf("signal %s: run is %s", instanceKey, run.Status)
		}
		now := nowUS()
		if _, err := tx.ExecContext(ctx, `INSERT INTO engine_inbox (id, project_id, instance_id, run_id, kind, payload,
			available_at, created_at, updated_at) VALUES (?, ?, ?, ?, 'signal', ?, ?, ?, ?)`,
			uuid.NewString(), run.ProjectID.String(), run.InstanceID.String(), run.ID.String(), jsonArg(signal), now, now, now); err != nil {
			return err
		}
		return wakeWaitingRun(ctx, tx, run.ID)
	})
	if err != nil {
		return err
	}
	e.notify()
	return nil
}

// FireDueTimers wakes every waiting run with a due timer (MaintenanceWorker.PollOnce).
func (e *Engine) FireDueTimers(ctx context.Context) (int, error) {
	var woken int
	err := e.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE engine_runs SET status = 'queued', waiting_for = NULL, claimed_by = NULL,
			claimed_at = NULL, lease_expires_at = NULL, ready_at = :now, updated_at = :now
			WHERE status = 'waiting' AND id IN (SELECT run_id FROM engine_inbox
				WHERE kind = 'timer' AND run_id IS NOT NULL AND status = 'pending' AND available_at <= :now)`,
			sql.Named("now", nowUS()))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		woken = int(n)
		return err
	})
	if err == nil && woken > 0 {
		e.notify()
	}
	return woken, err
}

// NextTimerDue returns the due time of the earliest pending timer of a waiting run.
func (e *Engine) NextTimerDue(ctx context.Context) (time.Time, bool, error) {
	var due sql.NullInt64
	err := e.DB.R.QueryRowContext(ctx, `SELECT MIN(i.available_at) FROM engine_inbox AS i
		JOIN engine_runs AS r ON r.id = i.run_id
		WHERE i.kind = 'timer' AND i.status = 'pending' AND r.status = 'waiting'`).Scan(&due)
	if err != nil || !due.Valid {
		return time.Time{}, false, e.DB.Note(err)
	}
	return fromUS(due.Int64), true, nil
}

// NextLeaseExpiry returns the earliest lease expiry of claimed runs (runs
// true) or claimed activity tasks. An expired lease creates claimable work
// without a commit, so no data_version change wakes the loops: they must
// sleep until this time instead of the fallback poll.
func (e *Engine) NextLeaseExpiry(ctx context.Context, runs bool) (time.Time, bool, error) {
	q := `SELECT MIN(lease_expires_at) FROM engine_activity_tasks WHERE status = 'claimed'`
	if runs {
		q = `SELECT MIN(lease_expires_at) FROM engine_runs WHERE status = 'running'`
	}
	var at sql.NullInt64
	if err := e.DB.R.QueryRowContext(ctx, q).Scan(&at); err != nil || !at.Valid {
		return time.Time{}, false, e.DB.Note(err)
	}
	return fromUS(at.Int64), true, nil
}

// RunStatus returns a run's status, result and error code by instance key.
func (e *Engine) RunStatus(ctx context.Context, instanceKey string) (enginedb.EngineRun, error) {
	return scanRun(e.DB.R.QueryRowContext(ctx, `SELECT `+runCols+` FROM engine_runs WHERE instance_id =
		(SELECT id FROM engine_instances WHERE project_id = ? AND instance_key = ?) ORDER BY run_number DESC LIMIT 1`,
		e.ProjectID.String(), instanceKey))
}
