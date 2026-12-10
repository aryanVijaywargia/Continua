package sqlitespike

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
)

// The replay core takes the sqlc row structs, so SQLite rows are scanned into
// them. pgtype here is only an in-memory value type, not a Postgres call.

type rowScanner interface{ Scan(dest ...any) error }

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func nowUS() int64 { return time.Now().UnixMicro() }

func fromUS(us int64) time.Time { return time.UnixMicro(us).UTC() }

func ts(v sql.NullInt64) pgtype.Timestamptz {
	if !v.Valid {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: fromUS(v.Int64), Valid: true}
}

func optUUID(v sql.NullString) pgtype.UUID {
	if !v.Valid {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: uuid.MustParse(v.String), Valid: true}
}

func optString(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func optInt(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

// jsonArg binds JSON bytes as TEXT: a []byte binds as a BLOB, which the JSON
// functions read as JSONB.
func jsonArg(b []byte) any {
	if b == nil {
		return nil
	}
	return string(b)
}

func uuidArg(v pgtype.UUID) any {
	if !v.Valid {
		return nil
	}
	return uuid.UUID(v.Bytes).String()
}

const runCols = `id, project_id, instance_id, run_number, definition_version, status, ready_at,
	attempt_count, last_error_code, last_error_message, claimed_by, claimed_at, lease_expires_at,
	created_at, updated_at, result, custom_status, waiting_for, completed_at, continued_from_run_id,
	continued_to_run_id, parent_run_id, root_run_id, child_key, child_depth`

func scanRun(s rowScanner) (enginedb.EngineRun, error) {
	var (
		r                                      enginedb.EngineRun
		id, project, instance, status, root    string
		readyAt, createdAt, updatedAt          int64
		lastCode, lastMsg, claimedBy, childKey sql.NullString
		claimedAt, leaseExp, completedAt       sql.NullInt64
		contFrom, contTo, parent               sql.NullString
	)
	err := s.Scan(&id, &project, &instance, &r.RunNumber, &r.DefinitionVersion, &status, &readyAt,
		&r.AttemptCount, &lastCode, &lastMsg, &claimedBy, &claimedAt, &leaseExp,
		&createdAt, &updatedAt, &r.Result, &r.CustomStatus, &r.WaitingFor, &completedAt, &contFrom,
		&contTo, &parent, &root, &childKey, &r.ChildDepth)
	if err != nil {
		return r, err
	}
	r.ID, r.ProjectID, r.InstanceID, r.RootRunID = uuid.MustParse(id), uuid.MustParse(project), uuid.MustParse(instance), uuid.MustParse(root)
	r.Status = enginedb.EngineRunLifecycleStatus(status)
	r.ReadyAt, r.CreatedAt, r.UpdatedAt = fromUS(readyAt), fromUS(createdAt), fromUS(updatedAt)
	r.LastErrorCode, r.LastErrorMessage, r.ClaimedBy, r.ChildKey = optString(lastCode), optString(lastMsg), optString(claimedBy), optString(childKey)
	r.ClaimedAt, r.LeaseExpiresAt, r.CompletedAt = ts(claimedAt), ts(leaseExp), ts(completedAt)
	r.ContinuedFromRunID, r.ContinuedToRunID, r.ParentRunID = optUUID(contFrom), optUUID(contTo), optUUID(parent)
	return r, nil
}

func getRun(ctx context.Context, q queryer, id uuid.UUID) (enginedb.EngineRun, error) {
	return scanRun(q.QueryRowContext(ctx, `SELECT `+runCols+` FROM engine_runs WHERE id = ?`, id.String()))
}

const instanceCols = `id, project_id, instance_key, definition_name, status, metadata, created_at, updated_at`

func scanInstance(s rowScanner) (enginedb.EngineInstance, error) {
	var (
		in                   enginedb.EngineInstance
		id, project, status  string
		createdAt, updatedAt int64
	)
	err := s.Scan(&id, &project, &in.InstanceKey, &in.DefinitionName, &status, &in.Metadata, &createdAt, &updatedAt)
	if err != nil {
		return in, err
	}
	in.ID, in.ProjectID = uuid.MustParse(id), uuid.MustParse(project)
	in.Status = enginedb.EngineInstanceLifecycleStatus(status)
	in.CreatedAt, in.UpdatedAt = fromUS(createdAt), fromUS(updatedAt)
	return in, nil
}

func getInstance(ctx context.Context, q queryer, id uuid.UUID) (enginedb.EngineInstance, error) {
	return scanInstance(q.QueryRowContext(ctx, `SELECT `+instanceCols+` FROM engine_instances WHERE id = ?`, id.String()))
}

const historyCols = `id, project_id, instance_id, run_id, sequence_no, event_type, payload, created_at`

func scanHistory(s rowScanner) (enginedb.EngineHistory, error) {
	var (
		h                      enginedb.EngineHistory
		project, instance, run string
		createdAt              int64
	)
	if err := s.Scan(&h.ID, &project, &instance, &run, &h.SequenceNo, &h.EventType, &h.Payload, &createdAt); err != nil {
		return h, err
	}
	h.ProjectID, h.InstanceID, h.RunID = uuid.MustParse(project), uuid.MustParse(instance), uuid.MustParse(run)
	h.CreatedAt = fromUS(createdAt)
	return h, nil
}

// HistoryByRun returns a run's history in sequence order.
func HistoryByRun(ctx context.Context, q queryer, runID uuid.UUID) ([]enginedb.EngineHistory, error) {
	return queryAll(ctx, q, scanHistory, `SELECT `+historyCols+` FROM engine_history WHERE run_id = ? ORDER BY sequence_no, id`, runID.String())
}

const taskCols = `id, project_id, instance_id, run_id, history_id, activity_key, activity_type, input, output,
	status, available_at, attempt_count, claimed_by, claimed_at, lease_expires_at, last_error_code,
	last_error_message, completed_at, created_at, updated_at, max_attempts, initial_backoff_ms,
	max_backoff_ms, backoff_multiplier, execution_target, lease_duration_ms, start_to_close_timeout_ms`

func scanTask(s rowScanner) (enginedb.EngineActivityTask, error) {
	var (
		t                                     enginedb.EngineActivityTask
		id, project, instance, run, status    string
		historyID, initialBackoff, maxBackoff sql.NullInt64
		leaseDuration, startToClose           sql.NullInt64
		claimedAt, leaseExp, completedAt      sql.NullInt64
		availableAt, createdAt, updatedAt     int64
		claimedBy, lastCode, lastMsg          sql.NullString
		multiplier                            sql.NullFloat64
	)
	err := s.Scan(&id, &project, &instance, &run, &historyID, &t.ActivityKey, &t.ActivityType, &t.Input, &t.Output,
		&status, &availableAt, &t.AttemptCount, &claimedBy, &claimedAt, &leaseExp, &lastCode,
		&lastMsg, &completedAt, &createdAt, &updatedAt, &t.MaxAttempts, &initialBackoff,
		&maxBackoff, &multiplier, &t.ExecutionTarget, &leaseDuration, &startToClose)
	if err != nil {
		return t, err
	}
	t.ID, t.ProjectID, t.InstanceID, t.RunID = uuid.MustParse(id), uuid.MustParse(project), uuid.MustParse(instance), uuid.MustParse(run)
	t.HistoryID, t.InitialBackoffMs, t.MaxBackoffMs = optInt(historyID), optInt(initialBackoff), optInt(maxBackoff)
	t.LeaseDurationMs, t.StartToCloseTimeoutMs = optInt(leaseDuration), optInt(startToClose)
	if multiplier.Valid {
		m := multiplier.Float64
		t.BackoffMultiplier = &m
	}
	t.Status = enginedb.EngineActivityTaskStatus(status)
	t.AvailableAt, t.CreatedAt, t.UpdatedAt = fromUS(availableAt), fromUS(createdAt), fromUS(updatedAt)
	t.ClaimedBy, t.LastErrorCode, t.LastErrorMessage = optString(claimedBy), optString(lastCode), optString(lastMsg)
	t.ClaimedAt, t.LeaseExpiresAt, t.CompletedAt = ts(claimedAt), ts(leaseExp), ts(completedAt)
	return t, nil
}

const inboxCols = `id, project_id, instance_id, run_id, history_id, kind, payload, status, available_at,
	claimed_by, claimed_at, lease_expires_at, dedupe_key, resolved_at, created_at, updated_at, ordinal`

func scanInbox(s rowScanner) (enginedb.EngineInbox, error) {
	var (
		in                                         enginedb.EngineInbox
		id, project, instance, status              string
		run, claimedBy, dedupe                     sql.NullString
		historyID, claimedAt, leaseExp, resolvedAt sql.NullInt64
		availableAt, createdAt, updatedAt, ordinal int64
	)
	err := s.Scan(&id, &project, &instance, &run, &historyID, &in.Kind, &in.Payload, &status, &availableAt,
		&claimedBy, &claimedAt, &leaseExp, &dedupe, &resolvedAt, &createdAt, &updatedAt, &ordinal)
	if err != nil {
		return in, err
	}
	in.ID, in.ProjectID, in.InstanceID = uuid.MustParse(id), uuid.MustParse(project), uuid.MustParse(instance)
	in.RunID, in.HistoryID = optUUID(run), optInt(historyID)
	in.Status = enginedb.EngineInboxStatus(status)
	in.AvailableAt, in.CreatedAt, in.UpdatedAt = fromUS(availableAt), fromUS(createdAt), fromUS(updatedAt)
	in.ClaimedBy, in.DedupeKey = optString(claimedBy), optString(dedupe)
	in.ClaimedAt, in.LeaseExpiresAt, in.ResolvedAt = ts(claimedAt), ts(leaseExp), ts(resolvedAt)
	in.Ordinal = &ordinal
	return in, nil
}

// childOutcomeQuery is ListChildWorkflowOutcomesByParentRun; the LEFT JOIN
// ports as is.
const childOutcomeQuery = `SELECT cw.id, cw.project_id, cw.parent_instance_id, cw.parent_run_id, cw.child_key,
	cw.requested_definition_name, cw.requested_definition_version, cw.child_instance_id, cw.child_instance_key,
	cw.current_child_run_id, cw.terminal_child_run_id, cw.root_run_id, cw.child_depth, cw.continuation_count,
	cw.status, cw.parent_wait_failed_at, cw.parent_wait_error_code, cw.parent_wait_error_message,
	cw.created_at, cw.updated_at,
	terminal.result, terminal.last_error_code, terminal.last_error_message, terminal.status
FROM engine_child_workflows AS cw
LEFT JOIN engine_runs AS terminal ON terminal.id = cw.terminal_child_run_id
WHERE cw.project_id = ? AND cw.parent_run_id = ?
ORDER BY cw.child_key, cw.created_at`

func scanChildOutcome(s rowScanner) (enginedb.ListChildWorkflowOutcomesByParentRunRow, error) {
	var (
		c                                                                            enginedb.ListChildWorkflowOutcomesByParentRunRow
		id, project, parentInstance, parentRun, childInstance, current, root, status string
		terminalRun, waitCode, waitMsg, termCode, termMsg, termStatus                sql.NullString
		waitFailedAt                                                                 sql.NullInt64
		createdAt, updatedAt                                                         int64
	)
	err := s.Scan(&id, &project, &parentInstance, &parentRun, &c.ChildKey,
		&c.RequestedDefinitionName, &c.RequestedDefinitionVersion, &childInstance, &c.ChildInstanceKey,
		&current, &terminalRun, &root, &c.ChildDepth, &c.ContinuationCount,
		&status, &waitFailedAt, &waitCode, &waitMsg,
		&createdAt, &updatedAt,
		&c.TerminalResult, &termCode, &termMsg, &termStatus)
	if err != nil {
		return c, err
	}
	c.ID, c.ProjectID, c.ParentInstanceID, c.ParentRunID = uuid.MustParse(id), uuid.MustParse(project), uuid.MustParse(parentInstance), uuid.MustParse(parentRun)
	c.ChildInstanceID, c.CurrentChildRunID, c.RootRunID = uuid.MustParse(childInstance), uuid.MustParse(current), uuid.MustParse(root)
	c.TerminalChildRunID = optUUID(terminalRun)
	c.Status = enginedb.EngineChildWorkflowStatus(status)
	c.ParentWaitFailedAt, c.ParentWaitErrorCode, c.ParentWaitErrorMessage = ts(waitFailedAt), optString(waitCode), optString(waitMsg)
	c.CreatedAt, c.UpdatedAt = fromUS(createdAt), fromUS(updatedAt)
	c.TerminalLastErrorCode, c.TerminalLastErrorMessage = optString(termCode), optString(termMsg)
	if termStatus.Valid {
		c.TerminalRunStatus = enginedb.NullEngineRunLifecycleStatus{EngineRunLifecycleStatus: enginedb.EngineRunLifecycleStatus(termStatus.String), Valid: true}
	}
	return c, nil
}

func queryAll[T any](ctx context.Context, q queryer, scan func(rowScanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
