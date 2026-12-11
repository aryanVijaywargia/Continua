package activity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	enginehistory "github.com/continua-ai/continua/engine/internal/history"
	"github.com/continua-ai/continua/engine/internal/store"
	publicprojection "github.com/continua-ai/continua/engine/pkg/projection"
	publicworkflow "github.com/continua-ai/continua/engine/pkg/workflow"
)

// maxLostLeaseReruns is how many times a task may run past its attempt budget.
// Those extra claims re-run an attempt whose lease expired, usually because its
// worker crashed, so an activity still runs at least once across a crash. The
// bound stops a handler that kills its process from crash-looping every worker.
const maxLostLeaseReruns = 2

var (
	errHandlerPanic        = errors.New("activity handler panicked")
	errInvalidOutput       = errors.New("activity handler returned output that cannot be stored as JSON")
	errStartToCloseTimeout = errors.New("activity start-to-close timeout exceeded")
)

type Worker struct {
	store            *store.Store
	registry         *Registry
	activityLeaseTTL time.Duration
	logger           *slog.Logger
	retryWaker       func(time.Duration)
	runWaker         func()
}

// WithRetryWaker schedules an activity poll when a local retry becomes available.
func (w *Worker) WithRetryWaker(waker func(time.Duration)) *Worker {
	w.retryWaker = waker
	return w
}

// WithRunWaker schedules a workflow poll after a task outcome makes its run ready,
// so the run does not depend only on the NOTIFY that the commit sends.
func (w *Worker) WithRunWaker(waker func()) *Worker {
	w.runWaker = waker
	return w
}

func NewWorker(engineStore *store.Store, registry *Registry, activityLeaseTTL time.Duration, logger *slog.Logger) *Worker {
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		store:            engineStore,
		registry:         registry,
		activityLeaseTTL: activityLeaseTTL,
		logger:           logger,
	}
}

// PollOnce claims and runs at most one activity task and reports whether it claimed one.
func (w *Worker) PollOnce(ctx context.Context, workerID string) (bool, error) {
	task, claimed, err := w.claim(ctx, workerID)
	if err != nil || !claimed {
		return false, err
	}
	return true, w.run(ctx, &task, workerID)
}

// Pool runs claimed activity tasks on their own goroutines, at most size at
// once, so one slow handler does not hold up the other tasks.
type Pool struct {
	worker  *Worker
	workCtx context.Context
	slots   chan struct{}
	running sync.WaitGroup
}

// NewPool returns a pool that claims w's tasks and runs them under workCtx.
// size must be positive.
func NewPool(workCtx context.Context, w *Worker, size int32) *Pool {
	return &Pool{worker: w, workCtx: workCtx, slots: make(chan struct{}, size)}
}

// PollOnce waits for a free slot, then claims at most one task and starts it on
// its own goroutine. It reports whether it claimed a task. ctx ends the wait and
// stops new claims; a started task runs under the pool's work context.
func (p *Pool) PollOnce(ctx context.Context, workerID string) (bool, error) {
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return false, nil
	}
	var (
		task    enginedb.EngineActivityTask
		claimed bool
		err     error
	)
	if ctx.Err() == nil {
		task, claimed, err = p.worker.claim(p.workCtx, workerID)
	}
	if err != nil || !claimed {
		<-p.slots
		return false, err
	}

	p.running.Add(1)
	go func() {
		defer p.running.Done()
		defer func() { <-p.slots }()
		// After the shutdown grace the outcome cannot be recorded; the runtime
		// releases the claim instead.
		if err := p.worker.run(p.workCtx, &task, workerID); err != nil && p.workCtx.Err() == nil {
			p.worker.logger.Error("activity worker could not record the task outcome",
				"worker", "activity",
				"worker_id", workerID,
				"project_id", task.ProjectID,
				"run_id", task.RunID,
				"task_id", task.ID,
				"event", "task_outcome_failed",
				"err", err,
			)
		}
	}()
	return true, nil
}

// Wait blocks until every task the pool started has finished.
func (p *Pool) Wait() {
	p.running.Wait()
}

func (w *Worker) claim(ctx context.Context, workerID string) (enginedb.EngineActivityTask, bool, error) {
	task, err := w.store.ClaimNextActivityTask(ctx, workerID, w.activityLeaseTTL)
	if errors.Is(err, store.ErrNotFound) {
		w.store.Metrics().IncClaim("activity_task", "empty")
		return task, false, nil
	}
	if err != nil {
		return task, false, err
	}
	w.store.Metrics().IncClaim("activity_task", "claimed")
	return task, true, nil
}

// run executes a claimed task's handler and records the attempt's outcome.
func (w *Worker) run(ctx context.Context, task *enginedb.EngineActivityTask, workerID string) error {
	if task.AttemptCount > task.MaxAttempts+maxLostLeaseReruns {
		code := "activity_lease_expired"
		message := fmt.Sprintf("activity task was claimed %d times for %d attempts; its lease kept expiring", task.AttemptCount, task.MaxAttempts)
		return w.failTask(ctx, task, workerID, &code, &message)
	}

	handler, ok := w.registry.Get(task.ActivityType)
	if !ok {
		code := "activity_not_registered"
		message := "no handler registered for activity type " + task.ActivityType
		return w.failTask(ctx, task, workerID, &code, &message)
	}

	output, handlerErr := w.runHandlerWithHeartbeat(ctx, handler, task, workerID)
	if handlerErr == nil && len(output) > 0 && !json.Valid(output) {
		handlerErr = errInvalidOutput
	}
	if handlerErr == nil {
		err := w.completeTask(ctx, task, workerID, output)
		if !errors.Is(err, errInvalidOutput) {
			return err
		}
		handlerErr = err
	}
	code := activityErrorCode(handlerErr)
	message := storableText(handlerErr.Error())
	if w.shouldRetryTask(task, handlerErr) {
		return w.retryTask(ctx, task, workerID, code, message)
	}
	return w.failTask(ctx, task, workerID, &code, &message)
}

// completeTask records the attempt's output. Output that is valid JSON but that
// jsonb rejects, such as a \u0000 escape, returns an errInvalidOutput error.
func (w *Worker) completeTask(ctx context.Context, task *enginedb.EngineActivityTask, workerID string, output json.RawMessage) error {
	tx, err := w.store.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the run before the task, as an activation or a terminate does when it cancels
	// the run's open tasks; holding the task while waiting for the run deadlocks (#352).
	if _, err := tx.GetRunForUpdate(ctx, task.RunID); err != nil {
		return err
	}
	_, err = tx.CompleteActivityTask(ctx, task.ID, workerID, task.AttemptCount, output)
	if store.IsDataException(err) {
		return fmt.Errorf("%w: %w", errInvalidOutput, err)
	}
	if err != nil {
		if errors.Is(err, store.ErrStaleClaim) {
			w.store.Metrics().IncClaim("activity_task", "stale")
			w.logger.Warn("activity worker stale completion",
				"worker", "activity",
				"worker_id", workerID,
				"project_id", task.ProjectID,
				"run_id", task.RunID,
				"task_id", task.ID,
				"event", "stale_completion",
			)
			return nil
		}
		return err
	}

	wake, err := tx.WakeWaitingRun(ctx, task.RunID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err == nil {
		if syncErr := publicprojection.NewWriter(tx.Tx()).SyncRunSummary(ctx, &wake.Run); syncErr != nil {
			return syncErr
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	w.wakeRun(wake.Applied)
	w.store.Metrics().IncActivityAttempt("completed")
	return nil
}

type handlerResult struct {
	output json.RawMessage
	err    error
}

func (w *Worker) runHandlerWithHeartbeat(
	ctx context.Context,
	handler Handler,
	task *enginedb.EngineActivityTask,
	workerID string,
) (json.RawMessage, error) {
	handlerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if task.StartToCloseTimeoutMs != nil {
		timeout := time.Duration(*task.StartToCloseTimeoutMs) * time.Millisecond
		var cancelTimeout context.CancelFunc
		handlerCtx, cancelTimeout = context.WithTimeoutCause(handlerCtx, timeout, fmt.Errorf("%w after %s", errStartToCloseTimeout, timeout))
		defer cancelTimeout()
	}

	results := make(chan handlerResult, 1)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				w.logger.Error("activity handler panicked",
					"worker", "activity",
					"worker_id", workerID,
					"project_id", task.ProjectID,
					"run_id", task.RunID,
					"task_id", task.ID,
					"event", "handler_panic",
					"panic", recovered,
					"stack", string(debug.Stack()),
				)
				results <- handlerResult{err: fmt.Errorf("%w: %v", errHandlerPanic, recovered)}
			}
		}()
		output, err := handler(handlerCtx, task.Input)
		results <- handlerResult{output: output, err: err}
	}()

	heartbeatInterval := w.activityLeaseTTL / 2
	if heartbeatInterval <= 0 {
		heartbeatInterval = 50 * time.Millisecond
	}
	heartbeatTimeout := heartbeatInterval / 2
	if heartbeatTimeout <= 0 {
		heartbeatTimeout = heartbeatInterval
	}
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	heartbeatC := ticker.C

	for {
		select {
		case result := <-results:
			if cause := context.Cause(handlerCtx); errors.Is(cause, errStartToCloseTimeout) {
				return nil, cause
			}
			return result.output, result.err
		case <-handlerCtx.Done():
			// Shutdown, a lost lease, or the start-to-close timeout cancelled the
			// handler, so its result no longer counts. Do not wait for it: a handler
			// that ignores its context would hold a pool slot, outlive its lease, and
			// block shutdown. Such a handler's goroutine leaks until it returns, then
			// exits because results is buffered. Handlers must honour ctx.
			return nil, context.Cause(handlerCtx)
		case <-heartbeatC:
			heartbeatCtx, heartbeatCancel := context.WithTimeout(ctx, heartbeatTimeout)
			_, err := w.store.HeartbeatLocalActivityTask(heartbeatCtx, task.ID, workerID, task.AttemptCount)
			heartbeatCancel()
			if err != nil {
				if errors.Is(err, store.ErrStaleClaim) || errors.Is(err, store.ErrNotFound) {
					w.logger.Warn("activity worker lost lease",
						"worker", "activity",
						"worker_id", workerID,
						"project_id", task.ProjectID,
						"run_id", task.RunID,
						"task_id", task.ID,
						"event", "lease_lost",
					)
					cancel()
					ticker.Stop()
					heartbeatC = nil
					continue
				}
				w.logger.Warn("activity worker heartbeat failed",
					"worker", "activity",
					"worker_id", workerID,
					"project_id", task.ProjectID,
					"run_id", task.RunID,
					"task_id", task.ID,
					"event", "heartbeat_failed",
					"err", err,
				)
			}
		}
	}
}

func (w *Worker) retryTask(
	ctx context.Context,
	task *enginedb.EngineActivityTask,
	workerID string,
	errorCode string,
	errorMessage string,
) error {
	if task == nil {
		return errors.New("activity task is required")
	}

	retryDelayMS, err := computeRetryDelayMS(task)
	if err != nil {
		return err
	}

	tx, err := w.store.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	run, err := tx.GetRunForUpdate(ctx, task.RunID)
	if err != nil {
		return err
	}

	retriedTask, err := tx.RetryActivityTask(ctx, task.ID, workerID, task.AttemptCount, retryDelayMS)
	if err != nil {
		if errors.Is(err, store.ErrStaleClaim) {
			w.store.Metrics().IncClaim("activity_task", "stale")
			w.logger.Warn("activity worker stale retry",
				"worker", "activity",
				"worker_id", workerID,
				"project_id", task.ProjectID,
				"run_id", task.RunID,
				"task_id", task.ID,
				"event", "stale_retry",
			)
			return nil
		}
		return err
	}

	nextSequence, err := nextHistorySequence(ctx, tx, run.ID)
	if err != nil {
		return err
	}

	payload, err := enginehistory.MarshalPayload(enginehistory.ActivityRetryScheduledPayload{
		ActivityKey:     retriedTask.ActivityKey,
		ActivityType:    retriedTask.ActivityType,
		FailedAttempt:   retriedTask.AttemptCount,
		NextAvailableAt: retriedTask.AvailableAt,
		ErrorCode:       errorCode,
		ErrorMessage:    errorMessage,
	})
	if err != nil {
		return err
	}

	appended, err := tx.AppendHistory(ctx, enginedb.AppendHistoryParams{
		ProjectID:  run.ProjectID,
		InstanceID: run.InstanceID,
		RunID:      run.ID,
		SequenceNo: nextSequence,
		EventType:  enginehistory.EventActivityRetryScheduled,
		Payload:    payload,
	})
	if err != nil {
		return err
	}

	if err := publicprojection.NewWriter(tx.Tx()).UpdateLatestHistory(ctx, run.ProjectID, run.ID, appended.ID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if w.retryWaker != nil {
		w.retryWaker(time.Duration(retryDelayMS) * time.Millisecond)
	}
	w.store.Metrics().IncActivityAttempt("retried")
	return nil
}

func (w *Worker) wakeRun(applied bool) {
	if applied && w.runWaker != nil {
		w.runWaker()
	}
}

func (w *Worker) shouldRetryTask(task *enginedb.EngineActivityTask, handlerErr error) bool {
	if task == nil || handlerErr == nil {
		return false
	}
	if publicworkflow.IsNonRetryable(handlerErr) {
		return false
	}
	return task.AttemptCount < task.MaxAttempts
}

func nextHistorySequence(ctx context.Context, tx *store.Tx, runID uuid.UUID) (int32, error) {
	maxSequence, err := tx.GetMaxHistorySequenceByRun(ctx, runID)
	if err != nil {
		return 0, err
	}
	return maxSequence + 1, nil
}

func activityErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errHandlerPanic):
		return "activity_panic"
	case errors.Is(err, errInvalidOutput):
		return "activity_invalid_output"
	case errors.Is(err, errStartToCloseTimeout):
		return "activity_timeout"
	default:
		return "activity_failed"
	}
}

// storableText drops what a TEXT column or a jsonb string cannot hold: NUL
// bytes, and in TEXT, invalid UTF-8.
func storableText(s string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
}

func computeRetryDelayMS(task *enginedb.EngineActivityTask) (int64, error) {
	if task == nil {
		return 0, errors.New("activity task is required")
	}
	retryDelayMS, err := publicworkflow.ComputeActivityRetryDelayMS(
		task.AttemptCount,
		task.InitialBackoffMs,
		task.MaxBackoffMs,
		task.BackoffMultiplier,
	)
	if err != nil {
		return 0, fmt.Errorf("activity task %s retry policy: %w", task.ID, err)
	}
	return retryDelayMS, nil
}

func (w *Worker) failTask(
	ctx context.Context,
	task *enginedb.EngineActivityTask,
	workerID string,
	errorCode *string,
	errorMessage *string,
) error {
	tx, err := w.store.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Run before task, as in completeTask.
	if _, err := tx.GetRunForUpdate(ctx, task.RunID); err != nil {
		return err
	}
	_, err = tx.FailActivityTask(ctx, task.ID, workerID, task.AttemptCount, errorCode, errorMessage)
	if err != nil {
		if errors.Is(err, store.ErrStaleClaim) {
			w.store.Metrics().IncClaim("activity_task", "stale")
			w.logger.Warn("activity worker stale failure",
				"worker", "activity",
				"worker_id", workerID,
				"run_id", task.RunID,
				"task_id", task.ID,
				"event", "stale_failure",
			)
			return nil
		}
		return err
	}

	wake, err := tx.WakeWaitingRun(ctx, task.RunID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err == nil {
		if syncErr := publicprojection.NewWriter(tx.Tx()).SyncRunSummary(ctx, &wake.Run); syncErr != nil {
			return syncErr
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	w.wakeRun(wake.Applied)
	w.store.Metrics().IncActivityAttempt("failed")
	return nil
}
