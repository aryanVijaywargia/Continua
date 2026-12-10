package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	enginehistory "github.com/continua-ai/continua/engine/internal/history"
	enginestore "github.com/continua-ai/continua/engine/internal/store"
	enginetest "github.com/continua-ai/continua/engine/internal/testutil"
	publicworkflow "github.com/continua-ai/continua/engine/pkg/workflow"
)

// An activation error that is not a replay mismatch, such as history that does
// not decode, must not retry forever: the run is quarantined after
// maxFailedActivations claims in a row fail (#508).
func TestWorkerQuarantinesRunAfterRepeatedActivationErrors(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	store := enginestore.New(db.Pool)
	ctx := context.Background()

	testCase := workflowTestCase{
		projectID:         enginetest.DefaultPlatformProjectID,
		instanceKey:       "instance-poison",
		definitionName:    "poison",
		definitionVersion: "v1",
	}
	instance, run := createStartedRun(t, store, testCase)
	appendHistoryEvent(t, store, testCase.projectID, instance.ID, run.ID, 2, "bogus.event", map[string]string{})

	registry := mustRegistry(t, publicworkflow.Definition{
		Name:    "poison",
		Version: "v1",
		Run:     func(publicworkflow.Context) error { return nil },
	})
	worker := NewWorker(store, registry, time.Minute, nil)

	for attempt := 1; attempt <= maxFailedActivations; attempt++ {
		// A failed activation keeps its claim; expire the lease so this poll reclaims the run.
		if _, err := db.Pool.Exec(ctx, `UPDATE engine.runs SET lease_expires_at = NOW() - INTERVAL '1 second' WHERE id = $1 AND status = 'running'`, run.ID); err != nil {
			t.Fatalf("expire lease: %v", err)
		}
		claimed, err := worker.PollOnce(ctx, "worker-a")
		if !claimed || err == nil || !strings.Contains(err.Error(), `unknown event type "bogus.event"`) {
			t.Fatalf("attempt %d: PollOnce() = (%v, %v), want a claimed run and the decode error", attempt, claimed, err)
		}
		current, err := store.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatalf("GetRun() error = %v", err)
		}
		want := enginedb.EngineRunLifecycleStatusRunning
		if attempt == maxFailedActivations {
			want = enginedb.EngineRunLifecycleStatusQuarantined
		}
		if current.Status != want {
			t.Fatalf("attempt %d: status = %q, want %q", attempt, current.Status, want)
		}
	}

	quarantined, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if quarantined.LastErrorCode == nil || *quarantined.LastErrorCode != "activation_failed" {
		t.Fatalf("last_error_code = %v, want activation_failed", quarantined.LastErrorCode)
	}
	if quarantined.LastErrorMessage == nil || !strings.Contains(*quarantined.LastErrorMessage, "bogus.event") {
		t.Fatalf("last_error_message = %v, want the activation error", quarantined.LastErrorMessage)
	}
	var wait enginehistory.EngineInvariantWait
	if err := json.Unmarshal(quarantined.WaitingFor, &wait); err != nil {
		t.Fatalf("decode waiting_for: %v", err)
	}
	if wait.Kind != enginehistory.WaitKindEngineInvariant || wait.Detail != *quarantined.LastErrorMessage {
		t.Fatalf("waiting_for = %+v, want engine_invariant with the error detail", wait)
	}
	if quarantined.ClaimedBy != nil || quarantined.LeaseExpiresAt.Valid {
		t.Fatalf("expected quarantine to release the claim, got claimed_by=%v lease=%v", quarantined.ClaimedBy, quarantined.LeaseExpiresAt)
	}
	if claimed, err := worker.PollOnce(ctx, "worker-a"); claimed || err != nil {
		t.Fatalf("PollOnce() after quarantine = (%v, %v), want nothing to claim", claimed, err)
	}

	resumed, err := store.TransitionRunToQueuedFromQuarantined(ctx, run.ID)
	if err != nil {
		t.Fatalf("TransitionRunToQueuedFromQuarantined() error = %v", err)
	}
	if resumed.AttemptCount != 0 {
		t.Fatalf("attempt_count after resume = %d, want 0", resumed.AttemptCount)
	}
}

// A successful activation resets the failed-attempt count, so failures spread
// over a long-lived run's activations do not add up to a quarantine (#508).
func TestActivatorWaitingDecisionResetsAttemptCount(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	store := enginestore.New(db.Pool)
	ctx := context.Background()

	testCase := workflowTestCase{
		projectID:         enginetest.DefaultPlatformProjectID,
		instanceKey:       "instance-attempt-reset",
		definitionName:    "attempt-reset",
		definitionVersion: "v1",
	}
	_, run := createStartedRun(t, store, testCase)
	if _, err := db.Pool.Exec(ctx, `UPDATE engine.runs SET attempt_count = $2 WHERE id = $1`, run.ID, maxFailedActivations-1); err != nil {
		t.Fatalf("seed attempt_count: %v", err)
	}

	registry := mustRegistry(t, publicworkflow.Definition{
		Name:    "attempt-reset",
		Version: "v1",
		Run: func(ctx publicworkflow.Context) error {
			return ctx.ReceiveSignal("go", nil)
		},
	})
	activateNextRun(t, ctx, store, NewActivator(store, registry), "worker-a")

	waiting, err := store.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if waiting.Status != enginedb.EngineRunLifecycleStatusWaiting {
		t.Fatalf("status = %q, want waiting", waiting.Status)
	}
	if waiting.AttemptCount != 0 {
		t.Fatalf("attempt_count after waiting = %d, want 0", waiting.AttemptCount)
	}
}
