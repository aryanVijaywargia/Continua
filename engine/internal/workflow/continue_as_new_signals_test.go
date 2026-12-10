package workflow

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	enginehistory "github.com/continua-ai/continua/engine/internal/history"
	enginestore "github.com/continua-ai/continua/engine/internal/store"
	enginetest "github.com/continua-ai/continua/engine/internal/testutil"
	publicworkflow "github.com/continua-ai/continua/engine/pkg/workflow"
)

// A signal the API accepted for a run that then continues as new goes to the next run,
// so an entity workflow that takes one signal per run does not lose the rest (#390). The
// run's own timers end with it.
func TestActivatorContinueAsNewCarriesPendingSignalsToNextRun(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	store := enginestore.New(db.Pool)
	ctx := context.Background()

	_, run := createStartedRun(t, store, workflowTestCase{
		projectID:         enginetest.DefaultPlatformProjectID,
		instanceKey:       "instance-entity",
		definitionName:    "entity",
		definitionVersion: "v1",
		input:             mustJSON(t, map[string]int{"run": 1}),
	})
	for i := 1; i <= 3; i++ {
		createSignalInboxItem(t, ctx, store, &run, "go", map[string]int{"i": i})
	}
	timerPayload := mustJSON(t, enginehistory.TimerScheduledPayload{TimerKey: "stale-timer", DueAt: time.Now().Add(time.Hour).UTC()})
	timer, err := store.CreateInboxItem(ctx, enginedb.CreateInboxItemParams{
		ProjectID:   run.ProjectID,
		InstanceID:  run.InstanceID,
		RunID:       pgtype.UUID{Bytes: run.ID, Valid: true},
		Kind:        "timer",
		Payload:     timerPayload,
		AvailableAt: time.Now().Add(time.Hour).UTC(),
	})
	if err != nil {
		t.Fatalf("CreateInboxItem(timer) error = %v", err)
	}

	type signal struct {
		I int `json:"i"`
	}
	activator := NewActivator(store, mustRegistry(t, publicworkflow.Definition{
		Name:    "entity",
		Version: "v1",
		Run: func(ctx publicworkflow.Context) error {
			var input struct {
				Run int `json:"run"`
			}
			if err := ctx.Input(&input); err != nil {
				return err
			}
			var first signal
			if err := ctx.ReceiveSignal("go", &first); err != nil {
				return err
			}
			if input.Run == 1 {
				return publicworkflow.ContinueAsNew(map[string]int{"run": 2})
			}
			var second signal
			if err := ctx.ReceiveSignal("go", &second); err != nil {
				return err
			}
			return ctx.SetResult([]int{first.I, second.I})
		},
	}))
	runReadyRuns(t, ctx, store, activator)

	firstRun, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun(first) error = %v", err)
	}
	if firstRun.Status != enginedb.EngineRunLifecycleStatusContinuedAsNew || !firstRun.ContinuedToRunID.Valid {
		t.Fatalf("first run = %s, want continued_as_new with a next run", firstRun.Status)
	}
	nextRun, err := store.GetRun(ctx, firstRun.ContinuedToRunID.Bytes)
	if err != nil {
		t.Fatalf("GetRun(next) error = %v", err)
	}
	if nextRun.Status != enginedb.EngineRunLifecycleStatusCompleted {
		t.Fatalf("next run = %s (waiting_for %s), want completed with the carried signals", nextRun.Status, nextRun.WaitingFor)
	}
	assertRawJSONEqual(t, `[2,3]`, nextRun.Result)

	var timerRunID pgtype.UUID
	var timerStatus enginedb.EngineInboxStatus
	if err := db.Pool.QueryRow(ctx, `SELECT run_id, status FROM engine.inbox WHERE id = $1`, timer.ID).Scan(&timerRunID, &timerStatus); err != nil {
		t.Fatalf("query timer inbox item: %v", err)
	}
	if timerRunID.Bytes != run.ID || timerStatus != enginedb.EngineInboxStatusDiscarded {
		t.Fatalf("timer inbox item = run %x status %s, want discarded on the first run", timerRunID.Bytes, timerStatus)
	}
}

//nolint:revive // Keep testing.T first in test helper signatures.
func createSignalInboxItem(t *testing.T, ctx context.Context, store *enginestore.Store, run *enginedb.EngineRun, name string, payload any) {
	t.Helper()
	raw := mustJSON(t, enginehistory.SignalReceivedPayload{SignalName: name, Payload: mustJSON(t, payload)})
	if _, err := store.CreateInboxItem(ctx, enginedb.CreateInboxItemParams{
		ProjectID:   run.ProjectID,
		InstanceID:  run.InstanceID,
		RunID:       pgtype.UUID{Bytes: run.ID, Valid: true},
		Kind:        "signal",
		Payload:     raw,
		AvailableAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("CreateInboxItem(signal) error = %v", err)
	}
}

// A cancel request that the run did not take goes to the next run with the signals queued
// ahead of it, so the cancel the API accepted still ends the instance (E1). Without it the
// next run waits for a signal forever.
func TestActivatorContinueAsNewCarriesPendingCancelToNextRun(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	store := enginestore.New(db.Pool)
	ctx := context.Background()

	_, run := createStartedRun(t, store, workflowTestCase{
		projectID:         enginetest.DefaultPlatformProjectID,
		instanceKey:       "instance-entity",
		definitionName:    "entity",
		definitionVersion: "v1",
		input:             mustJSON(t, map[string]int{"run": 1}),
	})
	createSignalInboxItem(t, ctx, store, &run, "go", map[string]int{"i": 1})
	createSignalInboxItem(t, ctx, store, &run, "go", map[string]int{"i": 2})
	requestCancel(t, ctx, store, run.ID)

	activator := NewActivator(store, mustRegistry(t, publicworkflow.Definition{
		Name:    "entity",
		Version: "v1",
		Run: func(ctx publicworkflow.Context) error {
			var input struct {
				Run int `json:"run"`
			}
			if err := ctx.Input(&input); err != nil {
				return err
			}
			for {
				if err := ctx.ReceiveSignal("go", nil); err != nil {
					return err
				}
				if input.Run == 1 {
					return publicworkflow.ContinueAsNew(map[string]int{"run": 2})
				}
			}
		},
	}))
	runReadyRuns(t, ctx, store, activator)

	firstRun, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun(first) error = %v", err)
	}
	if firstRun.Status != enginedb.EngineRunLifecycleStatusContinuedAsNew || !firstRun.ContinuedToRunID.Valid {
		t.Fatalf("first run = %s, want continued_as_new with a next run", firstRun.Status)
	}
	assertRunCancelled(t, ctx, store, firstRun.ContinuedToRunID.Bytes)
}
