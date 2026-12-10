package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	enginehistory "github.com/continua-ai/continua/engine/internal/history"
	"github.com/continua-ai/continua/engine/internal/store"
	publicjsonraw "github.com/continua-ai/continua/engine/pkg/jsonraw"
	publicprojection "github.com/continua-ai/continua/engine/pkg/projection"
)

// continuationTraceSeed aliases the projection writer's seed type; the writer
// (engine/pkg/projection) owns the SQL that loads and consumes it.
type continuationTraceSeed = publicprojection.TraceShellSeed

type Activator struct {
	store                      *store.Store
	definitions                *Registry
	maxChildDepth              int32
	maxContinuationFollowDepth int32
}

type childWorkflowBindingState struct {
	relationship  *enginedb.EngineChildWorkflow
	childInstance *enginedb.EngineInstance
}

func NewActivator(engineStore *store.Store, definitions *Registry) *Activator {
	return &Activator{
		store:                      engineStore,
		definitions:                definitions,
		maxChildDepth:              maxChildDepth,
		maxContinuationFollowDepth: maxContinuationFollowDepth,
	}
}

func (a *Activator) withDepthLimits(limits DepthLimits) *Activator {
	if limits.MaxChildDepth > 0 {
		a.maxChildDepth = limits.MaxChildDepth
	}
	if limits.MaxContinuationFollowDepth > 0 {
		a.maxContinuationFollowDepth = limits.MaxContinuationFollowDepth
	}
	return a
}

func (a *Activator) Activate(ctx context.Context, claimedRun *enginedb.EngineRun) error {
	tx, err := a.store.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	run, err := lockRunAfterParent(ctx, tx, claimedRun.ID)
	if err != nil {
		return err
	}
	if run.Status != enginedb.EngineRunLifecycleStatusRunning || !sameClaimedBy(run.ClaimedBy, claimedRun.ClaimedBy) {
		return store.ErrStaleClaim
	}

	workerClaimedBy := claimedRun.ClaimedBy
	instance, err := tx.GetInstance(ctx, run.InstanceID)
	if err != nil {
		return err
	}
	historyRows, err := tx.GetHistoryByRun(ctx, run.ID)
	if err != nil {
		return err
	}
	activityTasks, err := tx.ListActivityTasksByRun(ctx, run.ID)
	if err != nil {
		return err
	}
	childWorkflows, err := tx.ListChildWorkflowOutcomesByParentRun(ctx, run.ProjectID, run.ID)
	if err != nil {
		return err
	}
	inboxRows, err := tx.ListPendingInboxByRun(ctx, run.ID)
	if err != nil {
		return err
	}

	definition, ok := a.definitions.Get(instance.DefinitionName, run.DefinitionVersion)
	if !ok {
		decision := activationDecision{
			Kind:         decisionFailed,
			NextSequence: nextHistorySequence(historyRows),
			Events: []queuedHistoryEvent{{
				EventType: enginehistory.EventWorkflowFailed,
				Payload: mustMarshalPayload(enginehistory.WorkflowFailedPayload{
					ErrorCode:    "definition_version_mismatch",
					ErrorMessage: fmt.Sprintf("definition %s@%s is not registered", instance.DefinitionName, run.DefinitionVersion),
				}),
			}},
			CustomStatus:   publicjsonraw.Clone(run.CustomStatus),
			FailureCode:    "definition_version_mismatch",
			FailureMessage: fmt.Sprintf("definition %s@%s is not registered", instance.DefinitionName, run.DefinitionVersion),
		}
		if err := a.commitDecision(ctx, tx, &instance, &run, workerClaimedBy, &decision); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}

	decision, err := replayDefinitionForRunWithOptions(
		definition,
		&run,
		historyRows,
		activityTasks,
		childWorkflows,
		inboxRows,
		func(scheduled enginehistory.ChildWorkflowScheduledPayload) error {
			return a.validateChildWorkflowScheduling(ctx, tx, &run, &scheduled)
		},
		DepthLimits{
			MaxChildDepth:              a.maxChildDepth,
			MaxContinuationFollowDepth: a.maxContinuationFollowDepth,
		},
	)
	if err != nil {
		return err
	}

	if err := a.commitDecision(ctx, tx, &instance, &run, workerClaimedBy, &decision); err != nil {
		return err
	}
	if decision.Kind == decisionCompleted {
		if err := applyTestFinalHook(ctx); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

// quarantineFailedActivation quarantines a claimed run whose activation returned
// activationErr, so a run that can never activate stops retrying. It writes no
// history; resuming the quarantine retries the activation.
func (a *Activator) quarantineFailedActivation(ctx context.Context, claimedRun *enginedb.EngineRun, activationErr error) error {
	tx, err := a.store.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	run, err := lockRunAfterParent(ctx, tx, claimedRun.ID)
	if err != nil {
		return err
	}
	if run.Status != enginedb.EngineRunLifecycleStatusRunning || !sameClaimedBy(run.ClaimedBy, claimedRun.ClaimedBy) {
		return store.ErrStaleClaim
	}
	instance, err := tx.GetInstance(ctx, run.InstanceID)
	if err != nil {
		return err
	}
	detail := activationErr.Error()
	decision := activationDecision{
		Kind: decisionQuarantined,
		WaitingFor: mustMarshalPayload(enginehistory.EngineInvariantWait{
			Kind:   enginehistory.WaitKindEngineInvariant,
			Detail: detail,
		}),
		CustomStatus:   publicjsonraw.Clone(run.CustomStatus),
		FailureCode:    "activation_failed",
		FailureMessage: detail,
	}
	if err := a.commitDecision(ctx, tx, &instance, &run, claimedRun.ClaimedBy, &decision); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// lockRunAfterParent locks a run for its activation, and first locks its parent run.
//
// Lock order for parent/child work, shared by every engine and platform path:
//  1. Run rows, ancestor before descendant: by child_depth, then instance id, then
//     run_number descending. So within one depth, the runs of one instance come
//     together, the current run before its earlier runs (those that continued as new),
//     newest first. Every key is immutable, so the order never changes under a held lock.
//     A child's terminal commit wakes its parent, so the child locks the parent run
//     before its own; parent_run_id never changes, so an unlocked read finds the parent.
//     A cancelled run's cascade and TerminateRun then lock the earlier runs of an
//     instance that still have active children (lockCancelCascade), because those
//     children's relationships name the earlier run, and every write that replaces or
//     ends such a child holds that earlier run. The cascade then locks the current run of
//     each waiting child (one depth lower, by child instance id) to wake it.
//     Every run lock is FOR NO KEY UPDATE. It serializes run writers, but does not
//     conflict with the FOR KEY SHARE that a foreign key check takes when a new row
//     names a run (root_run_id on a new child or continue-as-new run, run_id on a
//     child's cancel inbox item). So those inserts never wait for a run lock, and can
//     come late, after trace locks. No runtime path deletes a run or changes its keys,
//     which would take FOR UPDATE.
//  2. Then the projected trace rows, all of them in one statement in platform ingest's
//     order (project, then external trace id in byte order), before writing any.
//
// Every write about a parent/child pair (the parent's activation and its wait, a child's
// terminal or continuation commit, a terminate) holds the parent run lock first. So a
// parent that reads a child as active commits its wait before that child can check for
// a waiting parent, and no wake is lost.
func lockRunAfterParent(ctx context.Context, tx *store.Tx, runID uuid.UUID) (enginedb.EngineRun, error) {
	unlocked, err := tx.GetRun(ctx, runID)
	if err != nil {
		return enginedb.EngineRun{}, err
	}
	if unlocked.ParentRunID.Valid {
		if _, err := tx.GetRunForUpdate(ctx, unlocked.ParentRunID.Bytes); err != nil {
			return enginedb.EngineRun{}, fmt.Errorf("lock parent run: %w", err)
		}
	}
	return tx.GetRunForUpdate(ctx, runID)
}

// decisionMayWakeParent reports whether committing the decision can wake the run's
// parent, which then writes the parent's projected trace as well as the run's own.
func decisionMayWakeParent(kind decisionKind) bool {
	switch kind {
	case decisionCompleted, decisionFailed, decisionCancelled, decisionContinuedAsNew:
		return true
	default:
		return false
	}
}

func nextHistorySequence(historyRows []enginedb.EngineHistory) int32 {
	if len(historyRows) == 0 {
		return 1
	}
	return historyRows[len(historyRows)-1].SequenceNo + 1
}

func (a *Activator) commitDecision(
	ctx context.Context,
	tx *store.Tx,
	instance *enginedb.EngineInstance,
	run *enginedb.EngineRun,
	workerClaimedBy *string,
	decision *activationDecision,
) error {
	// The cascade's run locks come before the trace locks below.
	var cascade cancelCascade
	if decision.Kind == decisionCancelled {
		var err error
		if cascade, err = lockCancelCascade(ctx, tx, run); err != nil {
			return err
		}
	}
	// Every trace the commit writes besides the run's own: the parent's when the run wakes
	// it, and each child's that the cascade wakes. All of them lock in one statement.
	traceRunIDs := append([]uuid.UUID{run.ID}, cascade.waitingChildRunIDs...)
	if run.ParentRunID.Valid && decisionMayWakeParent(decision.Kind) {
		traceRunIDs = append(traceRunIDs, run.ParentRunID.Bytes)
	}
	if len(traceRunIDs) > 1 {
		if err := publicprojection.NewWriter(tx.Tx()).LockRunTraces(ctx, run.ProjectID, traceRunIDs); err != nil {
			return err
		}
	}

	sequence := decision.NextSequence
	var activityHistoryID *int64
	var timerHistoryID *int64
	var childScheduleHistoryID *int64
	var latestHistoryID *int64

	for _, inboxID := range decision.ConsumedInboxIDs {
		if _, err := tx.MarkInboxProcessed(ctx, inboxID); err != nil && err != store.ErrNotFound {
			return err
		}
	}

	for i := range decision.Events {
		event := decision.Events[i]
		appended, err := tx.AppendHistory(ctx, enginedb.AppendHistoryParams{
			ProjectID:  run.ProjectID,
			InstanceID: run.InstanceID,
			RunID:      run.ID,
			SequenceNo: sequence,
			EventType:  event.EventType,
			Payload:    event.Payload,
		})
		if err != nil {
			return err
		}

		switch event.EventType {
		case enginehistory.EventActivityScheduled:
			activityHistoryID = &appended.ID
		case enginehistory.EventTimerScheduled:
			timerHistoryID = &appended.ID
		case enginehistory.EventChildWorkflowScheduled:
			childScheduleHistoryID = &appended.ID
		}
		latestHistoryID = &appended.ID
		sequence++
	}

	if len(decision.ChildWaitFailures) > 0 {
		if err := a.commitChildWaitFailures(ctx, tx, run, decision.ChildWaitFailures); err != nil {
			return err
		}
	}

	if decision.NewChildWorkflow != nil {
		if childScheduleHistoryID == nil {
			return fmt.Errorf("child workflow schedule event missing history id")
		}
		parentStartedEvent, err := a.commitNewChildWorkflow(ctx, tx, instance, run, decision.NewChildWorkflow, sequence)
		if err != nil {
			return err
		}
		latestHistoryID = &parentStartedEvent.ID
	}

	// Non-cancel activation paths still maintain the stored per-trace freshness
	// checkpoint so projected shells can move into catching_up before the
	// projector catches up. decisionCancelled remains engine-only per the
	// operational hardening change.
	if latestHistoryID != nil && decision.Kind != decisionCancelled && decision.Kind != decisionContinuedAsNew {
		if err := publicprojection.NewWriter(tx.Tx()).UpdateLatestHistory(ctx, run.ProjectID, run.ID, *latestHistoryID); err != nil {
			return err
		}
	}

	if decision.NewActivity != nil {
		if activityHistoryID == nil {
			return fmt.Errorf("activity schedule event missing history id")
		}
		if _, err := tx.CreateActivityTask(ctx, enginedb.CreateActivityTaskParams{
			ProjectID:             run.ProjectID,
			InstanceID:            run.InstanceID,
			RunID:                 run.ID,
			HistoryID:             activityHistoryID,
			ActivityKey:           decision.NewActivity.Scheduled.ActivityKey,
			ActivityType:          decision.NewActivity.Scheduled.ActivityType,
			Input:                 decision.NewActivity.Scheduled.Input,
			AvailableAt:           run.ReadyAt,
			ExecutionTarget:       decision.NewActivity.Options.ExecutionTarget,
			MaxAttempts:           decision.NewActivity.Options.MaxAttempts,
			InitialBackoffMs:      decision.NewActivity.Options.InitialBackoffMS,
			MaxBackoffMs:          decision.NewActivity.Options.MaxBackoffMS,
			BackoffMultiplier:     decision.NewActivity.Options.BackoffMultiplier,
			StartToCloseTimeoutMs: decision.NewActivity.Options.StartToCloseTimeoutMS,
		}); err != nil {
			return err
		}
	}

	if decision.NewTimer != nil {
		if timerHistoryID == nil {
			return fmt.Errorf("timer schedule event missing history id")
		}
		payload, err := enginehistory.MarshalPayload(*decision.NewTimer)
		if err != nil {
			return err
		}
		if _, err := tx.CreateInboxItem(ctx, enginedb.CreateInboxItemParams{
			ProjectID:   run.ProjectID,
			InstanceID:  run.InstanceID,
			RunID:       pgtype.UUID{Bytes: run.ID, Valid: true},
			HistoryID:   timerHistoryID,
			Kind:        "timer",
			Payload:     payload,
			AvailableAt: decision.NewTimer.DueAt,
		}); err != nil {
			return err
		}
	}

	switch decision.Kind {
	case decisionWaiting:
		if err := closeCancelledWait(ctx, tx, run.ID, decision.CancelledWait); err != nil {
			return err
		}
		updatedRun, err := tx.TransitionRunToWaiting(ctx, enginedb.TransitionRunToWaitingParams{
			ID:           run.ID,
			ClaimedBy:    workerClaimedBy,
			WaitingFor:   decision.WaitingFor,
			CustomStatus: decision.CustomStatus,
		})
		if err != nil {
			return err
		}
		// The projector only follows new history rows, and a waiting activation
		// may append none, so project the status change here.
		return publicprojection.NewWriter(tx.Tx()).SyncRunSummary(ctx, &updatedRun)
	case decisionCompleted:
		updatedRun, err := tx.TransitionRunToCompleted(ctx, enginedb.TransitionRunToCompletedParams{
			ID:           run.ID,
			ClaimedBy:    workerClaimedBy,
			Result:       decision.Result,
			CustomStatus: decision.CustomStatus,
		})
		if err != nil {
			return err
		}
		if err := closeFinishedRunOpenWork(ctx, tx, run.ID); err != nil {
			return err
		}
		if err := a.commitChildTerminalTransition(ctx, tx, &updatedRun, enginedb.EngineChildWorkflowStatusCompleted); err != nil {
			return err
		}
		return updateRunInstanceStatus(ctx, tx, run.InstanceID, enginedb.EngineInstanceLifecycleStatusCompleted)
	case decisionFailed:
		updatedRun, err := tx.TransitionRunToFailed(ctx, enginedb.TransitionRunToFailedParams{
			ID:               run.ID,
			ClaimedBy:        workerClaimedBy,
			CustomStatus:     decision.CustomStatus,
			LastErrorCode:    &decision.FailureCode,
			LastErrorMessage: &decision.FailureMessage,
		})
		if err != nil {
			return err
		}
		if err := closeFinishedRunOpenWork(ctx, tx, run.ID); err != nil {
			return err
		}
		if err := a.commitChildTerminalTransition(ctx, tx, &updatedRun, enginedb.EngineChildWorkflowStatusFailed); err != nil {
			return err
		}
		return updateRunInstanceStatus(ctx, tx, run.InstanceID, enginedb.EngineInstanceLifecycleStatusFailed)
	case decisionQuarantined:
		updatedRun, err := tx.TransitionRunToQuarantined(ctx, enginedb.TransitionRunToQuarantinedParams{
			ID:               run.ID,
			ClaimedBy:        workerClaimedBy,
			WaitingFor:       decision.WaitingFor,
			LastErrorCode:    &decision.FailureCode,
			LastErrorMessage: &decision.FailureMessage,
		})
		if err != nil {
			return err
		}
		return publicprojection.NewWriter(tx.Tx()).SyncRunSummary(ctx, &updatedRun)
	case decisionCancelled:
		updatedRun, err := tx.TransitionRunToCancelled(ctx, enginedb.TransitionRunToCancelledParams{
			ID:           run.ID,
			CustomStatus: decision.CustomStatus,
		})
		if err != nil {
			return err
		}
		if _, err := tx.CancelOpenActivityTasksByRun(ctx, run.ID); err != nil {
			return err
		}
		if _, err := tx.DiscardOpenInboxItemsByRun(ctx, run.ID); err != nil {
			return err
		}
		if err := enqueueChildCancelCascade(ctx, tx, &cascade); err != nil {
			return err
		}
		if err := a.commitChildTerminalTransition(ctx, tx, &updatedRun, enginedb.EngineChildWorkflowStatusCancelled); err != nil {
			return err
		}
		return updateRunInstanceStatus(ctx, tx, run.InstanceID, enginedb.EngineInstanceLifecycleStatusCancelled)
	case decisionContinuedAsNew:
		if err := a.commitContinuationDecision(ctx, tx, instance, run, workerClaimedBy, decision); err != nil {
			return err
		}
		if latestHistoryID != nil {
			return publicprojection.NewWriter(tx.Tx()).UpdateLatestHistory(ctx, run.ProjectID, run.ID, *latestHistoryID)
		}
		return nil
	default:
		return fmt.Errorf("unsupported activation decision kind %q", decision.Kind)
	}
}

// closeCancelledWait stops the work behind a wait that a cancel request ended while the
// run goes on to wait for something else (#391). A run that ends closes all its open work
// instead. The caller holds the run lock and has written the run's trace, so the task is
// locked after both, as in closeFinishedRunOpenWork.
func closeCancelledWait(ctx context.Context, tx *store.Tx, runID uuid.UUID, wait *enginehistory.WaitCancelledPayload) error {
	if wait == nil {
		return nil
	}
	switch wait.Kind {
	case enginehistory.WaitKindActivity:
		// A task that still runs would append retry events after the ended wait.
		if _, err := tx.CancelOpenActivityTask(ctx, runID, wait.Key); err != nil {
			return fmt.Errorf("cancel activity task %q of run %s: %w", wait.Key, runID, err)
		}
	case enginehistory.WaitKindTimer:
		// A due timer that no wait takes would wake the run on every maintenance pass.
		if _, err := tx.DiscardOpenTimerInboxItem(ctx, runID, wait.Key); err != nil {
			return fmt.Errorf("discard timer %q of run %s: %w", wait.Key, runID, err)
		}
	}
	return nil
}

// closeFinishedRunOpenWork cancels the open activity tasks and discards the open inbox
// items (timers, signals, cancel requests) of a run that just completed or failed. A
// finished run never activates again, so that work can never resolve. An open task would
// still take reports: a retry report would append history to the finished run, queue the
// task again, and reopen a purged projection (#359). The caller holds the run lock and has
// written the run's trace (the terminal history row moves its freshness checkpoint), so the
// tasks are locked after both, as on the cancel, terminate and continue-as-new paths.
func closeFinishedRunOpenWork(ctx context.Context, tx *store.Tx, runID uuid.UUID) error {
	if _, err := tx.CancelOpenActivityTasksByRun(ctx, runID); err != nil {
		return fmt.Errorf("cancel open activity tasks of finished run %s: %w", runID, err)
	}
	if _, err := tx.DiscardOpenInboxItemsByRun(ctx, runID); err != nil {
		return fmt.Errorf("discard open inbox items of finished run %s: %w", runID, err)
	}
	return nil
}

func (a *Activator) commitContinuationDecision(
	ctx context.Context,
	tx *store.Tx,
	instance *enginedb.EngineInstance,
	run *enginedb.EngineRun,
	workerClaimedBy *string,
	decision *activationDecision,
) error {
	if instance == nil || run == nil || decision == nil {
		return errors.New("continuation commit requires instance, run, and decision")
	}

	traceSeed, err := loadContinuationTraceSeed(ctx, tx, run.ProjectID, run.ID)
	if err != nil {
		return err
	}

	if _, err := tx.CancelOpenActivityTasksByRun(ctx, run.ID); err != nil {
		return err
	}

	startedAt := timeNowUTC()
	var nextRun enginedb.EngineRun
	if run.ParentRunID.Valid {
		nextRun, err = tx.CreateChildRun(ctx, enginedb.CreateChildRunParams{
			ProjectID:          run.ProjectID,
			InstanceID:         run.InstanceID,
			RunNumber:          run.RunNumber + 1,
			DefinitionVersion:  run.DefinitionVersion,
			ReadyAt:            startedAt,
			ContinuedFromRunID: pgtype.UUID{Bytes: run.ID, Valid: true},
			ParentRunID:        run.ParentRunID,
			RootRunID:          run.RootRunID,
			ChildKey:           cloneStringPtr(run.ChildKey),
			ChildDepth:         run.ChildDepth,
		})
	} else {
		nextRun, err = tx.CreateRun(ctx, enginedb.CreateRunParams{
			ProjectID:          run.ProjectID,
			InstanceID:         run.InstanceID,
			RunNumber:          run.RunNumber + 1,
			DefinitionVersion:  run.DefinitionVersion,
			ReadyAt:            startedAt,
			ContinuedFromRunID: pgtype.UUID{Bytes: run.ID, Valid: true},
		})
	}
	if err != nil {
		return err
	}
	// The API accepted these signals and cancel requests for the instance's current run, so
	// the next run takes the ones this run did not (#390). The run's other inbox items end
	// with it.
	if _, err := tx.MovePendingSignalsAndCancelsToRun(ctx, run.ID, nextRun.ID); err != nil {
		return fmt.Errorf("move pending signals and cancels to the next run: %w", err)
	}
	if _, err := tx.DiscardOpenInboxItemsByRun(ctx, run.ID); err != nil {
		return err
	}

	startedPayload, err := enginehistory.MarshalPayload(enginehistory.WorkflowStartedPayload{
		DefinitionName:    instance.DefinitionName,
		DefinitionVersion: run.DefinitionVersion,
		InstanceKey:       instance.InstanceKey,
		Input:             publicjsonraw.Clone(decision.ContinuationInput),
	})
	if err != nil {
		return err
	}
	startedEvent, err := tx.AppendHistory(ctx, enginedb.AppendHistoryParams{
		ProjectID:  nextRun.ProjectID,
		InstanceID: nextRun.InstanceID,
		RunID:      nextRun.ID,
		SequenceNo: 1,
		EventType:  enginehistory.EventWorkflowStarted,
		Payload:    startedPayload,
	})
	if err != nil {
		return err
	}

	if _, err := tx.TransitionRunToContinuedAsNew(ctx, enginedb.TransitionRunToContinuedAsNewParams{
		ID:               run.ID,
		ClaimedBy:        workerClaimedBy,
		ContinuedToRunID: pgtype.UUID{Bytes: nextRun.ID, Valid: true},
		CustomStatus:     decision.CustomStatus,
	}); err != nil {
		return err
	}

	if run.ParentRunID.Valid {
		childWorkflow, err := tx.UpdateChildWorkflowContinuation(ctx, enginedb.UpdateChildWorkflowContinuationParams{
			ProjectID:          run.ProjectID,
			PreviousChildRunID: run.ID,
			NextChildRunID:     nextRun.ID,
		})
		if err != nil {
			return err
		}
		if childWorkflow.ContinuationCount >= a.maxContinuationFollowDepth && !childWorkflow.ParentWaitFailedAt.Valid {
			if err := wakeParentWaitingOnChild(ctx, tx, &childWorkflow); err != nil {
				return err
			}
		}
	}

	if err := createContinuationTraceShell(ctx, tx, instance, &nextRun, traceSeed, &startedEvent, decision.ContinuationInput); err != nil {
		return err
	}

	return updateRunInstanceStatus(ctx, tx, run.InstanceID, enginedb.EngineInstanceLifecycleStatusActive)
}

func (a *Activator) commitChildWaitFailures(
	ctx context.Context,
	tx *store.Tx,
	run *enginedb.EngineRun,
	failures []childWaitFailure,
) error {
	if run == nil {
		return errors.New("run is required")
	}
	for i := range failures {
		failure := failures[i]
		errorCode := failure.ErrorCode
		errorMessage := failure.ErrorMessage
		if _, err := tx.MarkChildWorkflowParentWaitFailed(ctx, enginedb.MarkChildWorkflowParentWaitFailedParams{
			ProjectID:              run.ProjectID,
			ParentRunID:            run.ID,
			ChildKey:               failure.ChildKey,
			ParentWaitErrorCode:    &errorCode,
			ParentWaitErrorMessage: &errorMessage,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (a *Activator) commitNewChildWorkflow(
	ctx context.Context,
	tx *store.Tx,
	parentInstance *enginedb.EngineInstance,
	parentRun *enginedb.EngineRun,
	child *newChildWorkflow,
	sequence int32,
) (enginedb.EngineHistory, error) {
	if parentInstance == nil || parentRun == nil || child == nil {
		return enginedb.EngineHistory{}, errors.New("parent instance, parent run, and child workflow are required")
	}

	childInstance, childRun, childStartedEvent, createdChild, err := a.createOrAttachChildExecution(ctx, tx, parentInstance, parentRun, child)
	if err != nil {
		return enginedb.EngineHistory{}, err
	}

	parentStartedPayload, err := enginehistory.MarshalPayload(enginehistory.ChildWorkflowStartedPayload{
		ChildKey:         child.Scheduled.ChildKey,
		ChildInstanceID:  childInstance.ID.String(),
		ChildInstanceKey: childInstance.InstanceKey,
		ChildRunID:       childRun.ID.String(),
		RootRunID:        childRun.RootRunID.String(),
		ChildDepth:       childRun.ChildDepth,
	})
	if err != nil {
		return enginedb.EngineHistory{}, err
	}
	parentStartedEvent, err := tx.AppendHistory(ctx, enginedb.AppendHistoryParams{
		ProjectID:  parentRun.ProjectID,
		InstanceID: parentRun.InstanceID,
		RunID:      parentRun.ID,
		SequenceNo: sequence,
		EventType:  enginehistory.EventChildWorkflowStarted,
		Payload:    parentStartedPayload,
	})
	if err != nil {
		return enginedb.EngineHistory{}, err
	}

	if createdChild && childStartedEvent != nil {
		traceSeed, err := loadContinuationTraceSeed(ctx, tx, parentRun.ProjectID, parentRun.ID)
		if err != nil {
			return enginedb.EngineHistory{}, err
		}
		traceName := &childInstance.DefinitionName
		if err := createProjectedTraceShell(ctx, tx, &childInstance, &childRun, traceSeed, childStartedEvent, child.Scheduled.Input, traceName); err != nil {
			return enginedb.EngineHistory{}, err
		}
	}

	return parentStartedEvent, nil
}

func (a *Activator) createOrAttachChildExecution(
	ctx context.Context,
	tx *store.Tx,
	parentInstance *enginedb.EngineInstance,
	parentRun *enginedb.EngineRun,
	child *newChildWorkflow,
) (enginedb.EngineInstance, enginedb.EngineRun, *enginedb.EngineHistory, bool, error) {
	if parentInstance == nil || parentRun == nil || child == nil {
		return enginedb.EngineInstance{}, enginedb.EngineRun{}, nil, false, errors.New("parent instance, parent run, and child workflow are required")
	}

	bindingState, err := a.loadChildWorkflowBindingState(ctx, tx, parentRun, &child.Scheduled)
	if err != nil {
		return enginedb.EngineInstance{}, enginedb.EngineRun{}, nil, false, err
	}

	if bindingState.relationship != nil {
		childRun, err := tx.GetRun(ctx, bindingState.relationship.CurrentChildRunID)
		if err != nil {
			return enginedb.EngineInstance{}, enginedb.EngineRun{}, nil, false, err
		}
		return *bindingState.childInstance, childRun, nil, false, nil
	}

	var (
		childInstance enginedb.EngineInstance
	)
	if bindingState.childInstance != nil {
		childInstance = *bindingState.childInstance
	} else {
		childInstance, _, err = a.getOrCreateChildInstance(ctx, tx, parentRun, child)
		if err != nil {
			return enginedb.EngineInstance{}, enginedb.EngineRun{}, nil, false, err
		}
	}

	startedAt := timeNowUTC()
	childKey := child.Scheduled.ChildKey
	childRun, err := tx.CreateChildRun(ctx, enginedb.CreateChildRunParams{
		ProjectID:          parentRun.ProjectID,
		InstanceID:         childInstance.ID,
		RunNumber:          1,
		DefinitionVersion:  child.Scheduled.DefinitionVersion,
		ReadyAt:            startedAt,
		ContinuedFromRunID: pgtype.UUID{},
		ParentRunID:        pgtype.UUID{Bytes: parentRun.ID, Valid: true},
		RootRunID:          parentRun.RootRunID,
		ChildKey:           &childKey,
		ChildDepth:         parentRun.ChildDepth + 1,
	})
	if err != nil {
		return enginedb.EngineInstance{}, enginedb.EngineRun{}, nil, false, err
	}

	childStartedPayload, err := enginehistory.MarshalPayload(enginehistory.WorkflowStartedPayload{
		DefinitionName:    child.Scheduled.DefinitionName,
		DefinitionVersion: child.Scheduled.DefinitionVersion,
		InstanceKey:       child.Scheduled.ChildInstanceKey,
		Input:             publicjsonraw.Clone(child.Scheduled.Input),
	})
	if err != nil {
		return enginedb.EngineInstance{}, enginedb.EngineRun{}, nil, false, err
	}
	childStartedEvent, err := tx.AppendHistory(ctx, enginedb.AppendHistoryParams{
		ProjectID:  childRun.ProjectID,
		InstanceID: childRun.InstanceID,
		RunID:      childRun.ID,
		SequenceNo: 1,
		EventType:  enginehistory.EventWorkflowStarted,
		Payload:    childStartedPayload,
	})
	if err != nil {
		return enginedb.EngineInstance{}, enginedb.EngineRun{}, nil, false, err
	}

	if _, err := tx.CreateChildWorkflow(ctx, enginedb.CreateChildWorkflowParams{
		ProjectID:                  parentRun.ProjectID,
		ParentInstanceID:           parentInstance.ID,
		ParentRunID:                parentRun.ID,
		ChildKey:                   child.Scheduled.ChildKey,
		RequestedDefinitionName:    child.Scheduled.DefinitionName,
		RequestedDefinitionVersion: child.Scheduled.DefinitionVersion,
		ChildInstanceID:            childInstance.ID,
		ChildInstanceKey:           child.Scheduled.ChildInstanceKey,
		CurrentChildRunID:          childRun.ID,
		RootRunID:                  childRun.RootRunID,
		ChildDepth:                 childRun.ChildDepth,
	}); err != nil {
		return enginedb.EngineInstance{}, enginedb.EngineRun{}, nil, false, err
	}

	return childInstance, childRun, &childStartedEvent, true, nil
}

func (a *Activator) validateChildWorkflowScheduling(
	ctx context.Context,
	tx *store.Tx,
	parentRun *enginedb.EngineRun,
	scheduled *enginehistory.ChildWorkflowScheduledPayload,
) error {
	_, err := a.loadChildWorkflowBindingState(ctx, tx, parentRun, scheduled)
	return err
}

func (a *Activator) loadChildWorkflowBindingState(
	ctx context.Context,
	tx *store.Tx,
	parentRun *enginedb.EngineRun,
	scheduled *enginehistory.ChildWorkflowScheduledPayload,
) (childWorkflowBindingState, error) {
	if parentRun == nil || scheduled == nil {
		return childWorkflowBindingState{}, errors.New("parent run and scheduled child workflow are required")
	}

	if existing, err := tx.GetChildWorkflowByParentRunAndKeyForUpdate(ctx, enginedb.GetChildWorkflowByParentRunAndKeyForUpdateParams{
		ProjectID:   parentRun.ProjectID,
		ParentRunID: parentRun.ID,
		ChildKey:    scheduled.ChildKey,
	}); err == nil {
		if existing.RequestedDefinitionName != scheduled.DefinitionName ||
			existing.RequestedDefinitionVersion != scheduled.DefinitionVersion ||
			existing.ChildInstanceKey != scheduled.ChildInstanceKey {
			return childWorkflowBindingState{}, codedWorkflowError{
				code:    "instance_conflict",
				message: "child workflow binding does not match the existing child relationship",
			}
		}
		childInstance, err := tx.GetInstance(ctx, existing.ChildInstanceID)
		if err != nil {
			return childWorkflowBindingState{}, err
		}
		return childWorkflowBindingState{
			relationship:  &existing,
			childInstance: &childInstance,
		}, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return childWorkflowBindingState{}, err
	}

	childInstance, err := tx.GetInstanceByProjectAndKey(ctx, enginedb.GetInstanceByProjectAndKeyParams{
		ProjectID:   parentRun.ProjectID,
		InstanceKey: scheduled.ChildInstanceKey,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return childWorkflowBindingState{}, nil
		}
		return childWorkflowBindingState{}, err
	}
	if childInstance.DefinitionName != scheduled.DefinitionName {
		return childWorkflowBindingState{}, codedWorkflowError{
			code:    "instance_conflict",
			message: "child instance key is already bound to a different definition",
		}
	}

	// A plain read, not a row lock: the row can belong to another parent run (for
	// example an earlier run of this instance), and its writers hold that run's lock.
	// Locking the row here, before the cancel cascade locks earlier runs, would invert
	// the run-before-relationship order. The compared fields never change, and a row
	// whose parent is this run was already found (and locked) by the lookup above.
	relationship, err := tx.GetChildWorkflowByChildInstance(ctx, enginedb.GetChildWorkflowByChildInstanceParams{
		ProjectID:       parentRun.ProjectID,
		ChildInstanceID: childInstance.ID,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return childWorkflowBindingState{}, codedWorkflowError{
				code:    "instance_conflict",
				message: "child instance key is already attached to a different workflow relationship",
			}
		}
		return childWorkflowBindingState{}, err
	}
	if relationship.ParentRunID != parentRun.ID ||
		relationship.ChildKey != scheduled.ChildKey ||
		relationship.RequestedDefinitionName != scheduled.DefinitionName ||
		relationship.RequestedDefinitionVersion != scheduled.DefinitionVersion ||
		relationship.ChildInstanceKey != scheduled.ChildInstanceKey {
		return childWorkflowBindingState{}, codedWorkflowError{
			code:    "instance_conflict",
			message: "child instance key is already attached to a different workflow relationship",
		}
	}
	return childWorkflowBindingState{
		relationship:  &relationship,
		childInstance: &childInstance,
	}, nil
}

func (a *Activator) getOrCreateChildInstance(
	ctx context.Context,
	tx *store.Tx,
	parentRun *enginedb.EngineRun,
	child *newChildWorkflow,
) (enginedb.EngineInstance, bool, error) {
	if _, err := tx.Tx().Exec(ctx, "SAVEPOINT child_create_instance"); err != nil {
		return enginedb.EngineInstance{}, false, err
	}
	instance, err := tx.CreateInstance(ctx, enginedb.CreateInstanceParams{
		ProjectID:      parentRun.ProjectID,
		InstanceKey:    child.Scheduled.ChildInstanceKey,
		DefinitionName: child.Scheduled.DefinitionName,
	})
	if err == nil {
		if _, releaseErr := tx.Tx().Exec(ctx, "RELEASE SAVEPOINT child_create_instance"); releaseErr != nil {
			return enginedb.EngineInstance{}, false, releaseErr
		}
		return instance, true, nil
	}

	if _, rollbackErr := tx.Tx().Exec(ctx, "ROLLBACK TO SAVEPOINT child_create_instance"); rollbackErr != nil {
		return enginedb.EngineInstance{}, false, rollbackErr
	}
	if _, releaseErr := tx.Tx().Exec(ctx, "RELEASE SAVEPOINT child_create_instance"); releaseErr != nil {
		return enginedb.EngineInstance{}, false, releaseErr
	}
	if !errors.Is(err, store.ErrAlreadyExists) {
		return enginedb.EngineInstance{}, false, err
	}

	instance, err = tx.GetInstanceByProjectAndKey(ctx, enginedb.GetInstanceByProjectAndKeyParams{
		ProjectID:   parentRun.ProjectID,
		InstanceKey: child.Scheduled.ChildInstanceKey,
	})
	if err != nil {
		return enginedb.EngineInstance{}, false, err
	}
	if instance.DefinitionName != child.Scheduled.DefinitionName {
		return enginedb.EngineInstance{}, false, codedWorkflowError{
			code:    "instance_conflict",
			message: "child instance key is already bound to a different definition",
		}
	}
	return instance, false, nil
}

// cancelCascade is what a cancelled run's cascade reaches. lockCancelCascade finds and
// locks it before the activation takes any trace lock.
type cancelCascade struct {
	// children are the active children of the run and of its earlier runs.
	children []enginedb.EngineChildWorkflow
	// waitingChildRunIDs are the children's current runs that wait, each locked.
	waitingChildRunIDs []uuid.UUID
}

// lockCancelCascade locks what a cancelled run's cascade changes, and returns it. The
// activation already holds the run and its parent run.
//
// The workflow instance is the logical parent. Continue-as-new leaves a run's active
// children in place, and their relationships keep naming the earlier run, so cancelling
// the instance's current run must reach them too. Every write that adds, replaces or
// ends a child of run X holds X (a child's continue-as-new or terminal commit locks its
// parent first), so the cascade lists the children only after it holds each parent run.
// Otherwise it can enqueue the cancel on a child run that is being replaced, and the run
// that replaces it never sees the cancel.
//
// A child that waits sees the cancel only when it is woken, so the cascade wakes it and
// projects its new status, which writes the child's trace.
func lockCancelCascade(ctx context.Context, tx *store.Tx, run *enginedb.EngineRun) (cancelCascade, error) {
	// Run locks follow the order in lockRunAfterParent. After the parent run and this run:
	//  1. this instance's earlier runs that still have an active child, newest first (same
	//     depth and instance, lower run_number);
	//  2. then the children's current runs that wait, in child instance id order (one depth
	//     lower, the order ListActiveChildWorkflowsByParentRuns returns);
	//  3. then, in commitDecision, every trace the commit writes, in one statement.
	earlier, err := tx.ListContinuedRunsWithActiveChildren(ctx, run.ProjectID, []uuid.UUID{run.InstanceID})
	if err != nil {
		return cancelCascade{}, err
	}
	parentRunIDs := make([]uuid.UUID, 0, len(earlier)+1)
	parentRunIDs = append(parentRunIDs, run.ID)
	for i := range earlier {
		if _, err := tx.GetRunForUpdate(ctx, earlier[i].ID); err != nil {
			return cancelCascade{}, fmt.Errorf("lock earlier run: %w", err)
		}
		parentRunIDs = append(parentRunIDs, earlier[i].ID)
	}

	children, err := tx.ListActiveChildWorkflowsByParentRuns(ctx, run.ProjectID, parentRunIDs)
	if err != nil {
		return cancelCascade{}, err
	}
	cascade := cancelCascade{children: children}
	for i := range children {
		childRunID := children[i].CurrentChildRunID
		// Only a run's own activation makes it wait, and that activation locks the run's
		// parent first, which is held here. So a child read as not waiting stays so until
		// this commit; it sees the cancel when it is next activated. A child read as
		// waiting can still be woken (a signal, a due timer, a cancel through the API) or
		// suspended by a writer that locks only the child, so the status that counts is
		// the one read under the child's lock.
		unlocked, err := tx.GetRun(ctx, childRunID)
		if err != nil {
			return cancelCascade{}, err
		}
		if unlocked.Status != enginedb.EngineRunLifecycleStatusWaiting {
			continue
		}
		locked, err := tx.GetRunForUpdate(ctx, childRunID)
		if err != nil {
			return cancelCascade{}, fmt.Errorf("lock child run: %w", err)
		}
		if locked.Status == enginedb.EngineRunLifecycleStatusWaiting {
			cascade.waitingChildRunIDs = append(cascade.waitingChildRunIDs, childRunID)
		}
	}
	return cascade, nil
}

// enqueueChildCancelCascade asks every child in the cascade to cancel, and wakes each one
// that waits. The caller holds every run lock and trace lock that lockCancelCascade names.
func enqueueChildCancelCascade(ctx context.Context, tx *store.Tx, cascade *cancelCascade) error {
	payload, err := enginehistory.MarshalPayload(enginehistory.CancelRequestedPayload{})
	if err != nil {
		return err
	}
	for i := range cascade.children {
		child := cascade.children[i]
		dedupeKey := "cancel:" + child.CurrentChildRunID.String()
		if _, err := tx.Tx().Exec(ctx, "SAVEPOINT child_cancel_inbox"); err != nil {
			return err
		}
		_, err := tx.CreateInboxItem(ctx, enginedb.CreateInboxItemParams{
			ProjectID:   child.ProjectID,
			InstanceID:  child.ChildInstanceID,
			RunID:       pgtype.UUID{Bytes: child.CurrentChildRunID, Valid: true},
			Kind:        "cancel",
			Payload:     payload,
			AvailableAt: timeNowUTC(),
			DedupeKey:   &dedupeKey,
		})
		if err == nil {
			if _, releaseErr := tx.Tx().Exec(ctx, "RELEASE SAVEPOINT child_cancel_inbox"); releaseErr != nil {
				return releaseErr
			}
			continue
		}
		if _, rollbackErr := tx.Tx().Exec(ctx, "ROLLBACK TO SAVEPOINT child_cancel_inbox"); rollbackErr != nil {
			return rollbackErr
		}
		if _, releaseErr := tx.Tx().Exec(ctx, "RELEASE SAVEPOINT child_cancel_inbox"); releaseErr != nil {
			return releaseErr
		}
		if !errors.Is(err, store.ErrAlreadyExists) {
			return err
		}
	}
	// The wake appends no child history row for the projector to follow, so project the
	// child's new status here.
	for _, childRunID := range cascade.waitingChildRunIDs {
		woken, err := tx.WakeWaitingRun(ctx, childRunID)
		if err != nil {
			return err
		}
		if !woken.Applied {
			continue
		}
		if err := publicprojection.NewWriter(tx.Tx()).SyncRunSummary(ctx, &woken.Run); err != nil {
			return err
		}
	}
	return nil
}

func (a *Activator) commitChildTerminalTransition(
	ctx context.Context,
	tx *store.Tx,
	run *enginedb.EngineRun,
	status enginedb.EngineChildWorkflowStatus,
) error {
	if run == nil || !run.ParentRunID.Valid {
		return nil
	}
	childWorkflow, err := tx.UpdateChildWorkflowTerminal(ctx, enginedb.UpdateChildWorkflowTerminalParams{
		ProjectID:          run.ProjectID,
		CurrentChildRunID:  run.ID,
		TerminalChildRunID: pgtype.UUID{Bytes: run.ID, Valid: true},
		Status:             status,
	})
	if err != nil {
		return err
	}
	if childWorkflow.ParentWaitFailedAt.Valid {
		return nil
	}
	return wakeParentWaitingOnChild(ctx, tx, &childWorkflow)
}

// wakeParentWaitingOnChild queues a parent run that waits on this child and projects the
// parent's new status: the wake appends no parent history row for the projector to
// follow. The caller already holds the parent run lock and both trace locks.
func wakeParentWaitingOnChild(ctx context.Context, tx *store.Tx, childWorkflow *enginedb.EngineChildWorkflow) error {
	woken, err := tx.WakeWaitingChildWorkflowRun(ctx, enginedb.WakeWaitingChildWorkflowRunParams{
		ID:       childWorkflow.ParentRunID,
		ChildKey: childWorkflow.ChildKey,
	})
	if err != nil || !woken.Applied {
		return err
	}
	return publicprojection.NewWriter(tx.Tx()).SyncRunSummary(ctx, &woken.Run)
}

func updateRunInstanceStatus(
	ctx context.Context,
	tx *store.Tx,
	instanceID uuid.UUID,
	status enginedb.EngineInstanceLifecycleStatus,
) error {
	_, err := tx.UpdateInstanceStatus(ctx, enginedb.UpdateInstanceStatusParams{
		ID:     instanceID,
		Status: status,
	})
	return err
}

func sameClaimedBy(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func loadContinuationTraceSeed(
	ctx context.Context,
	tx *store.Tx,
	projectID uuid.UUID,
	runID uuid.UUID,
) (*continuationTraceSeed, error) {
	if tx == nil {
		return nil, errors.New("transaction is required")
	}

	seed, err := publicprojection.NewWriter(tx.Tx()).LoadContinuationSeed(ctx, projectID, runID)
	if err != nil {
		if errors.Is(err, publicprojection.ErrTraceShellMissing) {
			return nil, fmt.Errorf("%w: projected trace shell missing for run %s", store.ErrInvariant, runID)
		}
		return nil, err
	}
	return seed, nil
}

func createContinuationTraceShell(
	ctx context.Context,
	tx *store.Tx,
	instance *enginedb.EngineInstance,
	run *enginedb.EngineRun,
	seed *continuationTraceSeed,
	startedEvent *enginedb.EngineHistory,
	input json.RawMessage,
) error {
	if tx == nil || instance == nil || run == nil || seed == nil || startedEvent == nil {
		return errors.New("continuation trace shell requires tx, instance, run, seed, and started event")
	}

	return createProjectedTraceShell(ctx, tx, instance, run, seed, startedEvent, input, seed.Name)
}

func createProjectedTraceShell(
	ctx context.Context,
	tx *store.Tx,
	instance *enginedb.EngineInstance,
	run *enginedb.EngineRun,
	seed *continuationTraceSeed,
	startedEvent *enginedb.EngineHistory,
	input json.RawMessage,
	traceName *string,
) error {
	if tx == nil || instance == nil || run == nil || seed == nil || startedEvent == nil {
		return errors.New("projected trace shell requires tx, instance, run, seed, and started event")
	}

	return publicprojection.NewWriter(tx.Tx()).CreateTraceShell(ctx, instance, run, seed, startedEvent, input, traceName)
}

func engineTraceID(runID uuid.UUID) string {
	return publicprojection.TraceExternalID(runID)
}

func rootSpanExternalID(runID uuid.UUID) string {
	return publicprojection.RootSpanExternalID(runID)
}

func cloneStringPtr(value *string) *string {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func timeNowUTC() time.Time {
	return time.Now().UTC()
}
