package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	publicnotify "github.com/continua-ai/continua/engine/pkg/notify"
)

//nolint:gocritic // Mirror sqlc's generated value-based params in thin store wrappers.
func (o *storeOps) CreateActivityTask(
	ctx context.Context,
	arg enginedb.CreateActivityTaskParams,
) (enginedb.EngineActivityTask, error) {
	var task enginedb.EngineActivityTask
	err := o.mutateAndNotify(ctx, publicnotify.ChannelActivity, func(q *enginedb.Queries) error {
		var err error
		task, err = q.CreateActivityTask(ctx, arg)
		return err
	})
	return mapResult(task, err)
}

func (o *storeOps) GetActivityTask(ctx context.Context, id uuid.UUID) (enginedb.EngineActivityTask, error) {
	return mapResult(o.q.GetActivityTask(ctx, id))
}

func (o *storeOps) GetActivityTaskByRunAndKey(
	ctx context.Context,
	arg enginedb.GetActivityTaskByRunAndKeyParams,
) (enginedb.EngineActivityTask, error) {
	return mapResult(o.q.GetActivityTaskByRunAndKey(ctx, arg))
}

func (o *storeOps) ListActivityTasksByRun(
	ctx context.Context,
	runID uuid.UUID,
) ([]enginedb.EngineActivityTask, error) {
	return o.q.ListActivityTasksByRun(ctx, runID)
}

func (o *storeOps) ListOpenActivityTasksByRun(
	ctx context.Context,
	runID uuid.UUID,
) ([]enginedb.EngineActivityTask, error) {
	return o.q.ListOpenActivityTasksByRun(ctx, runID)
}

func (o *storeOps) ListCancelledActivityTasksByRun(
	ctx context.Context,
	runID uuid.UUID,
) ([]enginedb.EngineActivityTask, error) {
	return o.q.ListCancelledActivityTasksByRun(ctx, runID)
}

// ListEndedActivityTasksByRun returns the run's completed and failed tasks, in
// completion order.
func (o *storeOps) ListEndedActivityTasksByRun(
	ctx context.Context,
	runID uuid.UUID,
) ([]enginedb.EngineActivityTask, error) {
	return o.q.ListEndedActivityTasksByRun(ctx, runID)
}

func (o *storeOps) ClaimNextActivityTask(
	ctx context.Context,
	workerID string,
	leaseDuration time.Duration,
) (enginedb.EngineActivityTask, error) {
	if o.projectFilter != nil {
		return mapResult(o.q.ClaimNextActivityTaskByProject(ctx, enginedb.ClaimNextActivityTaskByProjectParams{
			ProjectFilterID:     *o.projectFilter,
			ClaimedBy:           nullableWorkerID(workerID),
			LeaseDurationMicros: leaseDurationMicros(leaseDuration),
		}))
	}
	return mapResult(o.q.ClaimNextActivityTask(ctx, enginedb.ClaimNextActivityTaskParams{
		ClaimedBy:           nullableWorkerID(workerID),
		LeaseDurationMicros: leaseDurationMicros(leaseDuration),
	}))
}

func (o *storeOps) ReleaseActivityTasksByClaimant(
	ctx context.Context,
	claimant string,
) ([]enginedb.EngineActivityTask, error) {
	return o.q.ReleaseActivityTasksByClaimant(ctx, &claimant)
}

func (o *storeOps) ClaimRemoteActivityTasks(
	ctx context.Context,
	projectID uuid.UUID,
	workerID string,
	activityTypes []string,
	maxTasks int32,
	leaseDuration time.Duration,
) ([]enginedb.EngineActivityTask, error) {
	leaseDurationMS := leaseDuration.Milliseconds()
	return o.q.ClaimRemoteActivityTasks(ctx, enginedb.ClaimRemoteActivityTasksParams{
		ProjectFilterID: projectID,
		ClaimedBy:       nullableWorkerID(workerID),
		ActivityTypes:   activityTypes,
		MaxTasks:        maxTasks,
		LeaseDurationMs: &leaseDurationMS,
	})
}

func (o *storeOps) HeartbeatRemoteActivityTask(
	ctx context.Context,
	projectID uuid.UUID,
	id uuid.UUID,
	claimedBy string,
	attempt int32,
) (enginedb.EngineActivityTask, error) {
	task, err := o.q.HeartbeatRemoteActivityTask(ctx, enginedb.HeartbeatRemoteActivityTaskParams{
		ID:           id,
		ProjectID:    projectID,
		ClaimedBy:    nullableWorkerID(claimedBy),
		AttemptCount: attempt,
	})
	if err == nil {
		return task, nil
	}
	return enginedb.EngineActivityTask{}, o.classifyRemoteActivityTaskCASMiss(ctx, projectID, id, err)
}

// The heartbeat, complete, fail, and retry methods, local and remote, act only
// on the claim that claimedBy made at attempt.
func (o *storeOps) HeartbeatLocalActivityTask(
	ctx context.Context,
	id uuid.UUID,
	claimedBy string,
	attempt int32,
) (enginedb.EngineActivityTask, error) {
	task, err := o.q.HeartbeatLocalActivityTask(ctx, enginedb.HeartbeatLocalActivityTaskParams{
		ID:           id,
		ClaimedBy:    nullableWorkerID(claimedBy),
		AttemptCount: attempt,
	})
	if err == nil {
		return task, nil
	}
	return enginedb.EngineActivityTask{}, o.classifyActivityTaskCASMiss(ctx, id, err)
}

func (o *storeOps) CompleteActivityTask(
	ctx context.Context,
	id uuid.UUID,
	claimedBy string,
	attempt int32,
	output []byte,
) (enginedb.EngineActivityTask, error) {
	task, err := o.q.CompleteActivityTask(ctx, enginedb.CompleteActivityTaskParams{
		ID:           id,
		ClaimedBy:    nullableWorkerID(claimedBy),
		Output:       output,
		AttemptCount: attempt,
	})
	if err == nil {
		return task, nil
	}
	return enginedb.EngineActivityTask{}, o.classifyActivityTaskCASMiss(ctx, id, err)
}

func (o *storeOps) CompleteRemoteActivityTask(
	ctx context.Context,
	projectID uuid.UUID,
	id uuid.UUID,
	claimedBy string,
	attempt int32,
	output []byte,
) (enginedb.EngineActivityTask, error) {
	task, err := o.q.CompleteRemoteActivityTask(ctx, enginedb.CompleteRemoteActivityTaskParams{
		ID:                id,
		ProjectID:         projectID,
		ClaimedBy:         nullableWorkerID(claimedBy),
		AttemptCount:      attempt,
		Output:            output,
		CompletionGraceMs: o.completionGrace.Milliseconds(),
	})
	if err == nil {
		return task, nil
	}
	return enginedb.EngineActivityTask{}, o.classifyRemoteActivityTaskCASMiss(ctx, projectID, id, err)
}

func (o *storeOps) FailActivityTask(
	ctx context.Context,
	id uuid.UUID,
	claimedBy string,
	attempt int32,
	errorCode *string,
	errorMessage *string,
) (enginedb.EngineActivityTask, error) {
	task, err := o.q.FailActivityTask(ctx, enginedb.FailActivityTaskParams{
		ID:               id,
		ClaimedBy:        nullableWorkerID(claimedBy),
		LastErrorCode:    errorCode,
		LastErrorMessage: errorMessage,
		AttemptCount:     attempt,
	})
	if err == nil {
		return task, nil
	}
	return enginedb.EngineActivityTask{}, o.classifyActivityTaskCASMiss(ctx, id, err)
}

func (o *storeOps) RetryRemoteActivityTask(
	ctx context.Context,
	projectID uuid.UUID,
	id uuid.UUID,
	claimedBy string,
	attempt int32,
	retryDelayMS int64,
	errorCode *string,
	errorMessage *string,
) (enginedb.EngineActivityTask, error) {
	var task enginedb.EngineActivityTask
	err := o.mutateAndNotify(ctx, publicnotify.ChannelActivity, func(q *enginedb.Queries) error {
		var err error
		task, err = q.RetryRemoteActivityTask(ctx, enginedb.RetryRemoteActivityTaskParams{
			ID:                id,
			ProjectID:         projectID,
			ClaimedBy:         nullableWorkerID(claimedBy),
			AttemptCount:      attempt,
			RetryDelayMs:      retryDelayMS,
			LastErrorCode:     errorCode,
			LastErrorMessage:  errorMessage,
			CompletionGraceMs: o.completionGrace.Milliseconds(),
		})
		return err
	})
	if err == nil {
		return task, nil
	}
	return enginedb.EngineActivityTask{}, o.classifyRemoteActivityTaskCASMiss(ctx, projectID, id, err)
}

func (o *storeOps) FailRemoteActivityTask(
	ctx context.Context,
	projectID uuid.UUID,
	id uuid.UUID,
	claimedBy string,
	attempt int32,
	errorCode *string,
	errorMessage *string,
) (enginedb.EngineActivityTask, error) {
	task, err := o.q.FailRemoteActivityTask(ctx, enginedb.FailRemoteActivityTaskParams{
		ID:                id,
		ProjectID:         projectID,
		ClaimedBy:         nullableWorkerID(claimedBy),
		AttemptCount:      attempt,
		LastErrorCode:     errorCode,
		LastErrorMessage:  errorMessage,
		CompletionGraceMs: o.completionGrace.Milliseconds(),
	})
	if err == nil {
		return task, nil
	}
	return enginedb.EngineActivityTask{}, o.classifyRemoteActivityTaskCASMiss(ctx, projectID, id, err)
}

func (o *storeOps) RetryActivityTask(
	ctx context.Context,
	id uuid.UUID,
	claimedBy string,
	attempt int32,
	retryDelayMS int64,
) (enginedb.EngineActivityTask, error) {
	var task enginedb.EngineActivityTask
	err := o.mutateAndNotify(ctx, publicnotify.ChannelActivity, func(q *enginedb.Queries) error {
		var err error
		task, err = q.RetryActivityTask(ctx, enginedb.RetryActivityTaskParams{
			ID:           id,
			ClaimedBy:    nullableWorkerID(claimedBy),
			RetryDelayMs: retryDelayMS,
			AttemptCount: attempt,
		})
		return err
	})
	if err == nil {
		return task, nil
	}
	return enginedb.EngineActivityTask{}, o.classifyActivityTaskCASMiss(ctx, id, err)
}

func (o *storeOps) CancelOpenActivityTasksByRun(
	ctx context.Context,
	runID uuid.UUID,
) ([]enginedb.EngineActivityTask, error) {
	return o.q.CancelOpenActivityTasksByRun(ctx, runID)
}

func (o *storeOps) CancelOpenActivityTask(ctx context.Context, runID uuid.UUID, activityKey string) (int64, error) {
	return o.q.CancelOpenActivityTask(ctx, enginedb.CancelOpenActivityTaskParams{RunID: runID, ActivityKey: activityKey})
}

func (o *storeOps) classifyActivityTaskCASMiss(ctx context.Context, id uuid.UUID, err error) error {
	if !errors.Is(err, pgx.ErrNoRows) {
		return normalizeError(err)
	}

	if _, lookupErr := o.GetActivityTask(ctx, id); lookupErr != nil {
		return lookupErr
	}
	return ErrStaleClaim
}

func (o *storeOps) classifyRemoteActivityTaskCASMiss(
	ctx context.Context,
	projectID uuid.UUID,
	id uuid.UUID,
	err error,
) error {
	if !errors.Is(err, pgx.ErrNoRows) {
		return normalizeError(err)
	}

	_, lookupErr := o.q.GetActivityTaskRemoteConflictState(ctx, enginedb.GetActivityTaskRemoteConflictStateParams{
		ID:        id,
		ProjectID: projectID,
	})
	if lookupErr != nil {
		return normalizeError(lookupErr)
	}
	return ErrStaleClaim
}
