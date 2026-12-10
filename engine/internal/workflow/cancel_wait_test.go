package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	enginehistory "github.com/continua-ai/continua/engine/internal/history"
	enginestore "github.com/continua-ai/continua/engine/internal/store"
	enginetest "github.com/continua-ai/continua/engine/internal/testutil"
	publicworkflow "github.com/continua-ai/continua/engine/pkg/workflow"
)

// A cancel request must reach workflow code that waits (#391). The first wait that would
// block after the request returns ErrCancelled, and history records that with a
// wait.cancelled event, so replay gives the same answer even after the wait's own outcome
// arrives.

func cancelWaitStartedRow(t *testing.T) enginedb.EngineHistory {
	t.Helper()
	return historyRow(t, 1, enginehistory.EventWorkflowStarted, enginehistory.WorkflowStartedPayload{
		DefinitionName:    "waiter",
		DefinitionVersion: "v1",
		InstanceKey:       "instance-waiter",
	})
}

func pendingInboxRow(t *testing.T, kind string, payload any, availableAt int64) enginedb.EngineInbox {
	t.Helper()
	return enginedb.EngineInbox{
		ID:          uuid.Must(uuid.NewV7()),
		Kind:        kind,
		Payload:     mustRawJSON(t, payload),
		Status:      enginedb.EngineInboxStatusPending,
		AvailableAt: time.Unix(availableAt, 0).UTC(),
	}
}

func cancelInboxRow(t *testing.T, availableAt int64) enginedb.EngineInbox {
	t.Helper()
	return pendingInboxRow(t, "cancel", enginehistory.CancelRequestedPayload{}, availableAt)
}

func signalInboxRow(t *testing.T, name string, availableAt int64) enginedb.EngineInbox {
	t.Helper()
	return pendingInboxRow(t, "signal", enginehistory.SignalReceivedPayload{SignalName: name}, availableAt)
}

func decisionEventTypes(decision *activationDecision) []string {
	types := make([]string, 0, len(decision.Events))
	for _, event := range decision.Events {
		types = append(types, event.EventType)
	}
	return types
}

func waitCancelledEvent(t *testing.T, decision *activationDecision) enginehistory.WaitCancelledPayload {
	t.Helper()
	for _, event := range decision.Events {
		if event.EventType == enginehistory.EventWaitCancelled {
			return mustHistoryPayload[enginehistory.WaitCancelledPayload](t, event.Payload)
		}
	}
	t.Fatalf("decision has no %s event: %v", enginehistory.EventWaitCancelled, decisionEventTypes(decision))
	return enginehistory.WaitCancelledPayload{}
}

func TestReplayCancelEndsBlockedWait(t *testing.T) {
	projectID := uuid.New()
	runID := uuid.New()
	run := &enginedb.EngineRun{ID: runID, ProjectID: projectID, RootRunID: runID}
	childInstanceKey := defaultChildInstanceKey(projectID, runID, "child")
	deadline := time.Unix(100, 0).UTC()

	signalWait := func(ctx publicworkflow.Context) error { return ctx.ReceiveSignal("approval", nil) }
	timerWait := func(ctx publicworkflow.Context) error { return ctx.SleepUntil("deadline", deadline) }
	activityWait := func(ctx publicworkflow.Context) error { return ctx.Activity("charge", "demo.charge", nil, nil) }
	childWait := func(ctx publicworkflow.Context) error { return ctx.ChildWorkflow("child", "billing", "v1", nil, nil) }

	testCases := []struct {
		name     string
		recorded []enginedb.EngineHistory
		wait     func(publicworkflow.Context) error
		wantKind string
		wantKey  string
	}{
		{name: "signal", wait: signalWait, wantKind: enginehistory.WaitKindSignal, wantKey: "approval"},
		{name: "new timer", wait: timerWait, wantKind: enginehistory.WaitKindTimer, wantKey: "deadline"},
		{
			name: "scheduled timer",
			recorded: []enginedb.EngineHistory{historyRow(t, 2, enginehistory.EventTimerScheduled,
				enginehistory.TimerScheduledPayload{TimerKey: "deadline", DueAt: deadline})},
			wait: timerWait, wantKind: enginehistory.WaitKindTimer, wantKey: "deadline",
		},
		{name: "new activity", wait: activityWait, wantKind: enginehistory.WaitKindActivity, wantKey: "charge"},
		{
			name: "scheduled activity with a recorded retry",
			recorded: []enginedb.EngineHistory{
				historyRow(t, 2, enginehistory.EventActivityScheduled,
					enginehistory.ActivityScheduledPayload{ActivityKey: "charge", ActivityType: "demo.charge"}),
				historyRow(t, 3, enginehistory.EventActivityRetryScheduled,
					enginehistory.ActivityRetryScheduledPayload{ActivityKey: "charge", ActivityType: "demo.charge", FailedAttempt: 1}),
			},
			wait: activityWait, wantKind: enginehistory.WaitKindActivity, wantKey: "charge",
		},
		{name: "new child", wait: childWait, wantKind: enginehistory.WaitKindChildWorkflow, wantKey: "child"},
		{
			name: "started child",
			recorded: []enginedb.EngineHistory{
				historyRow(t, 2, enginehistory.EventChildWorkflowScheduled, enginehistory.ChildWorkflowScheduledPayload{
					ChildKey: "child", DefinitionName: "billing", DefinitionVersion: "v1", ChildInstanceKey: childInstanceKey,
				}),
				historyRow(t, 3, enginehistory.EventChildWorkflowStarted, enginehistory.ChildWorkflowStartedPayload{
					ChildKey: "child", ChildInstanceKey: childInstanceKey, ChildRunID: uuid.NewString(), RootRunID: runID.String(), ChildDepth: 1,
				}),
			},
			wait: childWait, wantKind: enginehistory.WaitKindChildWorkflow, wantKey: "child",
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			history := append([]enginedb.EngineHistory{cancelWaitStartedRow(t)}, testCase.recorded...)
			decision, err := replayDefinitionForRun(
				publicworkflow.Definition{Name: "waiter", Version: "v1", Run: testCase.wait},
				run, history, nil, nil, []enginedb.EngineInbox{cancelInboxRow(t, 1)},
			)
			if err != nil {
				t.Fatalf("replayDefinitionForRun() error = %v", err)
			}
			if decision.Kind != decisionCancelled {
				t.Fatalf("decision = %s (waiting_for %s), want cancelled", decision.Kind, decision.WaitingFor)
			}
			wantEvents := []string{enginehistory.EventCancelRequested, enginehistory.EventWaitCancelled, enginehistory.EventWorkflowCancelled}
			if got := decisionEventTypes(&decision); !slices.Equal(got, wantEvents) {
				t.Fatalf("events = %v, want %v", got, wantEvents)
			}
			if got := waitCancelledEvent(t, &decision); got.Kind != testCase.wantKind || got.Key != testCase.wantKey {
				t.Fatalf("wait.cancelled = %+v, want kind %q key %q", got, testCase.wantKind, testCase.wantKey)
			}
			if decision.NewActivity != nil || decision.NewTimer != nil || decision.NewChildWorkflow != nil {
				t.Fatalf("a cancelled wait scheduled new work: %+v", decision)
			}
		})
	}
}

// After the cancel ends a wait, the workflow can still clean up: later waits block as
// usual. The recorded wait.cancelled keeps replay on that path even when the cancelled
// wait's own outcome arrives later.
func TestReplayCancelledWaitReplaysAfterItsOutcomeArrives(t *testing.T) {
	testCases := []struct {
		name     string
		recorded []enginedb.EngineHistory
		wait     func(publicworkflow.Context) error
		// outcome is the cancelled wait's own outcome, which arrives after the cancel.
		outcomeInbox []enginedb.EngineInbox
		outcomeTasks []enginedb.EngineActivityTask
	}{
		{
			name:         "signal",
			wait:         func(ctx publicworkflow.Context) error { return ctx.ReceiveSignal("approval", nil) },
			outcomeInbox: []enginedb.EngineInbox{signalInboxRow(t, "approval", 2)},
		},
		{
			name: "activity",
			recorded: []enginedb.EngineHistory{historyRow(t, 2, enginehistory.EventActivityScheduled,
				enginehistory.ActivityScheduledPayload{ActivityKey: "charge", ActivityType: "demo.charge"})},
			wait: func(ctx publicworkflow.Context) error { return ctx.Activity("charge", "demo.charge", nil, nil) },
			outcomeTasks: []enginedb.EngineActivityTask{{
				ActivityKey: "charge", ActivityType: "demo.charge", Status: enginedb.EngineActivityTaskStatusCompleted,
			}},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			definition := publicworkflow.Definition{Name: "waiter", Version: "v1", Run: func(ctx publicworkflow.Context) error {
				if err := testCase.wait(ctx); !errors.Is(err, publicworkflow.ErrCancelled) {
					return fmt.Errorf("wait returned %v, want ErrCancelled", err)
				}
				if err := ctx.Activity("cleanup", "demo.cleanup", nil, nil); err != nil {
					return err
				}
				return publicworkflow.ErrCancelled
			}}
			history := append([]enginedb.EngineHistory{cancelWaitStartedRow(t)}, testCase.recorded...)

			first, err := replayDefinition(definition, history, nil, []enginedb.EngineInbox{cancelInboxRow(t, 1)})
			if err != nil {
				t.Fatalf("first replayDefinition() error = %v", err)
			}
			if first.Kind != decisionWaiting || first.NewActivity == nil || first.NewActivity.Scheduled.ActivityKey != "cleanup" {
				t.Fatalf("first decision = %s %+v, want waiting on a new cleanup activity", first.Kind, first.NewActivity)
			}
			for i, event := range first.Events {
				history = append(history, historyRow(t, first.NextSequence+int32(i), event.EventType, event.Payload))
			}

			tasks := append([]enginedb.EngineActivityTask{{
				ActivityKey: "cleanup", ActivityType: "demo.cleanup", Status: enginedb.EngineActivityTaskStatusCompleted,
			}}, testCase.outcomeTasks...)
			second, err := replayDefinition(definition, history, tasks, testCase.outcomeInbox)
			if err != nil {
				t.Fatalf("second replayDefinition() error = %v", err)
			}
			if second.Kind != decisionCancelled {
				t.Fatalf("second decision = %s (%s: %s), want cancelled", second.Kind, second.FailureCode, second.FailureMessage)
			}
			wantEvents := []string{enginehistory.EventActivityCompleted, enginehistory.EventWorkflowCancelled}
			if got := decisionEventTypes(&second); !slices.Equal(got, wantEvents) {
				t.Fatalf("second events = %v, want %v", got, wantEvents)
			}
			if len(second.ConsumedInboxIDs) != 0 {
				t.Fatalf("replay took the cancelled wait's late outcome: consumed %v", second.ConsumedInboxIDs)
			}
		})
	}
}

// Code that already saw the cancel through CancellationRequested cleans up without its
// next wait being cancelled.
func TestReplayCancellationRequestedTakesTheCancel(t *testing.T) {
	definition := publicworkflow.Definition{Name: "waiter", Version: "v1", Run: func(ctx publicworkflow.Context) error {
		if !ctx.CancellationRequested() {
			return errors.New("cancel not seen")
		}
		if err := ctx.Activity("cleanup", "demo.cleanup", nil, nil); err != nil {
			return err
		}
		return publicworkflow.ErrCancelled
	}}

	decision, err := replayDefinition(definition, []enginedb.EngineHistory{cancelWaitStartedRow(t)}, nil,
		[]enginedb.EngineInbox{cancelInboxRow(t, 1)})
	if err != nil {
		t.Fatalf("replayDefinition() error = %v", err)
	}
	if decision.Kind != decisionWaiting || decision.NewActivity == nil || decision.NewActivity.Scheduled.ActivityKey != "cleanup" {
		t.Fatalf("decision = %s %+v, want waiting on the cleanup activity", decision.Kind, decision.NewActivity)
	}
	wantEvents := []string{enginehistory.EventCancelRequested, enginehistory.EventActivityScheduled}
	if got := decisionEventTypes(&decision); !slices.Equal(got, wantEvents) {
		t.Fatalf("events = %v, want %v", got, wantEvents)
	}
}

// A wait that can complete does complete; the cancel ends the next wait that would block,
// even when a signal the workflow never takes is queued ahead of the cancel.
func TestReplayCancelEndsFirstWaitThatWouldBlock(t *testing.T) {
	approval := signalInboxRow(t, "approval", 3)
	cancelRequest := cancelInboxRow(t, 2)
	inbox := []enginedb.EngineInbox{signalInboxRow(t, "unrelated", 1), cancelRequest, approval}
	definition := publicworkflow.Definition{Name: "waiter", Version: "v1", Run: func(ctx publicworkflow.Context) error {
		if err := ctx.ReceiveSignal("approval", nil); err != nil {
			return fmt.Errorf("first wait: %w", err)
		}
		return ctx.ReceiveSignal("approval", nil)
	}}

	decision, err := replayDefinition(definition, []enginedb.EngineHistory{cancelWaitStartedRow(t)}, nil, inbox)
	if err != nil {
		t.Fatalf("replayDefinition() error = %v", err)
	}
	if decision.Kind != decisionCancelled {
		t.Fatalf("decision = %s (%s: %s), want cancelled", decision.Kind, decision.FailureCode, decision.FailureMessage)
	}
	wantEvents := []string{
		enginehistory.EventSignalReceived,
		enginehistory.EventCancelRequested,
		enginehistory.EventWaitCancelled,
		enginehistory.EventWorkflowCancelled,
	}
	if got := decisionEventTypes(&decision); !slices.Equal(got, wantEvents) {
		t.Fatalf("events = %v, want %v", got, wantEvents)
	}
	if want := []uuid.UUID{approval.ID, cancelRequest.ID}; !slices.Equal(decision.ConsumedInboxIDs, want) {
		t.Fatalf("consumed inbox items = %v, want the approval then the cancel %v", decision.ConsumedInboxIDs, want)
	}
}

// History from before cancel requests ended waits records the wait's outcome after the
// cancel. It still replays that way.
func TestReplayCancelKeepsRecordedOutcomeAfterCancel(t *testing.T) {
	deadline := time.Unix(100, 0).UTC()
	history := []enginedb.EngineHistory{
		cancelWaitStartedRow(t),
		historyRow(t, 2, enginehistory.EventTimerScheduled, enginehistory.TimerScheduledPayload{TimerKey: "deadline", DueAt: deadline}),
		historyRow(t, 3, enginehistory.EventCancelRequested, enginehistory.CancelRequestedPayload{}),
		historyRow(t, 4, enginehistory.EventTimerFired, enginehistory.TimerFiredPayload{TimerKey: "deadline"}),
	}
	definition := publicworkflow.Definition{Name: "waiter", Version: "v1", Run: func(ctx publicworkflow.Context) error {
		if err := ctx.SleepUntil("deadline", deadline); err != nil {
			return err
		}
		return ctx.SetResult(map[string]bool{"cancelled": ctx.CancellationRequested()})
	}}

	decision, err := replayDefinition(definition, history, nil, nil)
	if err != nil {
		t.Fatalf("replayDefinitionForRun() error = %v", err)
	}
	if decision.Kind != decisionCompleted {
		t.Fatalf("decision = %s (%s: %s), want completed", decision.Kind, decision.FailureCode, decision.FailureMessage)
	}
	assertRawJSONEqual(t, `{"cancelled":true}`, decision.Result)
}

// A workflow that catches the cancel and goes on to wait for something else leaves no
// work running behind the ended wait: its activity task would still record retries in
// history, and its timer would wake the run on every maintenance pass.
func TestActivatorCancelledWaitStopsItsWork(t *testing.T) {
	testCases := []struct {
		name string
		wait func(publicworkflow.Context) error
		// openWork counts the open work behind the wait.
		openWork string
	}{
		{
			name:     "activity",
			wait:     func(ctx publicworkflow.Context) error { return ctx.Activity("charge", "demo.charge", nil, nil) },
			openWork: `SELECT count(*) FROM engine.activity_tasks WHERE run_id = $1 AND status IN ('queued', 'claimed')`,
		},
		{
			name:     "timer",
			wait:     func(ctx publicworkflow.Context) error { return ctx.Sleep("deadline", time.Hour) },
			openWork: `SELECT count(*) FROM engine.inbox WHERE run_id = $1 AND kind = 'timer' AND status IN ('pending', 'claimed')`,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db := enginetest.NewTestDatabase(t)
			store := enginestore.New(db.Pool)
			ctx := context.Background()
			_, run := createStartedRun(t, store, workflowTestCase{
				projectID:         enginetest.DefaultPlatformProjectID,
				instanceKey:       "instance-cleanup",
				definitionName:    "cleanup",
				definitionVersion: "v1",
			})
			activator := NewActivator(store, mustRegistry(t, publicworkflow.Definition{
				Name:    "cleanup",
				Version: "v1",
				Run: func(ctx publicworkflow.Context) error {
					if err := testCase.wait(ctx); !errors.Is(err, publicworkflow.ErrCancelled) {
						return fmt.Errorf("wait returned %v, want ErrCancelled", err)
					}
					return ctx.ReceiveSignal("cleaned-up", nil)
				},
			}))
			runReadyRuns(t, ctx, store, activator)
			countOpenWork := func() int {
				t.Helper()
				var count int
				if err := db.Pool.QueryRow(ctx, testCase.openWork, run.ID).Scan(&count); err != nil {
					t.Fatalf("count open work: %v", err)
				}
				return count
			}
			if got := countOpenWork(); got != 1 {
				t.Fatalf("open work before the cancel = %d, want 1", got)
			}

			claimed := requestCancelAndClaim(t, ctx, store, run.ID)
			if err := activator.Activate(ctx, &claimed); err != nil {
				t.Fatalf("Activate(cancel) error = %v", err)
			}
			waiting, err := store.GetRun(ctx, run.ID)
			if err != nil {
				t.Fatalf("GetRun() error = %v", err)
			}
			if waiting.Status != enginedb.EngineRunLifecycleStatusWaiting {
				t.Fatalf("run = %s (%v), want waiting for the cleanup signal", waiting.Status, stringValue(waiting.LastErrorMessage))
			}
			assertRawJSONEqual(t, `{"kind":"signal","signal_name":"cleaned-up"}`, waiting.WaitingFor)
			if got := countOpenWork(); got != 0 {
				t.Fatalf("open work after the cancel = %d, want 0", got)
			}
		})
	}
}
