package runtime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	enginehistory "github.com/continua-ai/continua/engine/internal/history"
	enginestore "github.com/continua-ai/continua/engine/internal/store"
	enginetest "github.com/continua-ai/continua/engine/internal/testutil"
	publicnotify "github.com/continua-ai/continua/engine/pkg/notify"
	"github.com/continua-ai/continua/engine/pkg/projection"
	engineruntime "github.com/continua-ai/continua/engine/pkg/runtime"
	"github.com/continua-ai/continua/engine/pkg/workflow"
)

const notifyLatencyActivityType = "notifytest.step"

type notifyLatencyValue struct {
	Value int `json:"value"`
}

type notifyLatencyResult struct {
	CompletedSteps int `json:"completed_steps"`
}

func TestRuntimeNotifyLatencyE2E(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	projectID := uuid.New()
	enginetest.EnsurePlatformProject(t, db.Pool, projectID)
	definition := notifyLatencyWorkflow("notifytest.three-steps", 3)

	rt, err := engineruntime.New(engineruntime.Options{
		DatabaseURL:             db.DatabaseURL,
		Workflows:               []workflow.Definition{definition},
		Activities:              notifyLatencyActivities(),
		ProjectID:               &projectID,
		WorkflowPollInterval:    30 * time.Second,
		ActivityPollInterval:    30 * time.Second,
		MaintenancePollInterval: 30 * time.Second,
		NotifyFallbackInterval:  30 * time.Second,
	})
	if err != nil {
		t.Fatalf("runtime.New() error = %v", err)
	}

	store := enginestore.New(db.Pool)
	run := seedNotifyLatencyRun(t, store, projectID, definition, "notify-latency-three")
	cancel, done := runNotifyRuntime(t, rt)
	defer stopNotifyRuntime(t, cancel, done)

	completed := waitForNotifyRun(t, store, run.ID, 10*time.Second)
	var result notifyLatencyResult
	if err := json.Unmarshal(completed.Result, &result); err != nil {
		t.Fatalf("json.Unmarshal(run.Result) error = %v; raw = %s", err, string(completed.Result))
	}
	if result.CompletedSteps != 3 {
		t.Fatalf("run result completed_steps = %d, want 3", result.CompletedSteps)
	}
}

func TestRuntimeLostActivityCompletionNotifyStillWakesRun(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	projectID := uuid.New()
	enginetest.EnsurePlatformProject(t, db.Pool, projectID)
	definition := notifyLatencyWorkflow("notifytest.lost-completion", 1)

	// The runtime resolves the unqualified pg_notify to this shadow, which drops
	// every run wake, so the only run NOTIFY in this test, the one sent by the
	// activity completion, never reaches the listener.
	if _, err := db.Pool.Exec(context.Background(), `
		CREATE SCHEMA chaos;
		CREATE TABLE chaos.dropped_notifies (channel text NOT NULL);
		CREATE FUNCTION chaos.pg_notify(channel text, payload text) RETURNS void
		LANGUAGE plpgsql AS $$
		BEGIN
			IF channel = '`+publicnotify.ChannelRuns+`' THEN
				INSERT INTO chaos.dropped_notifies VALUES (channel);
			ELSE
				PERFORM pg_catalog.pg_notify(channel, payload);
			END IF;
		END $$;
	`); err != nil {
		t.Fatalf("create pg_notify shadow error = %v", err)
	}

	// The activity blocks until the workflow loop is idle. Without the gate, a
	// fast completion can land before the loop's next drain poll, and that poll
	// claims the run without any wake.
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	activities := map[string]engineruntime.ActivityHandler{
		notifyLatencyActivityType: func(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
			startOnce.Do(func() { close(started) })
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return notifyLatencyActivities()[notifyLatencyActivityType](ctx, raw)
		},
	}

	const fallback = 30 * time.Second
	registry := prometheus.NewRegistry()
	databaseURL, err := url.Parse(db.DatabaseURL)
	if err != nil {
		t.Fatalf("parse database URL: %v", err)
	}
	query := databaseURL.Query()
	query.Set("search_path", "chaos,pg_catalog,public")
	databaseURL.RawQuery = query.Encode()
	rt, err := engineruntime.New(engineruntime.Options{
		DatabaseURL:             databaseURL.String(),
		Workflows:               []workflow.Definition{definition},
		Activities:              activities,
		ProjectID:               &projectID,
		MetricsRegistry:         registry,
		WorkflowPollInterval:    fallback,
		ActivityPollInterval:    fallback,
		MaintenancePollInterval: fallback,
		NotifyFallbackInterval:  fallback,
	})
	if err != nil {
		t.Fatalf("runtime.New() error = %v", err)
	}

	store := enginestore.New(db.Pool)
	run := seedNotifyLatencyRun(t, store, projectID, definition, "notify-lost-completion")
	cancel, done := runNotifyRuntime(t, rt)
	defer stopNotifyRuntime(t, cancel, done)

	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("activity did not start within 10s")
	}
	waitForIdleWorkflowLoop(t, store, registry, run.ID)
	close(release)

	waitForNotifyRun(t, store, run.ID, 5*time.Second)
	var dropped int
	if err := db.Pool.QueryRow(context.Background(), "SELECT count(*) FROM chaos.dropped_notifies").Scan(&dropped); err != nil {
		t.Fatalf("count dropped notifications error = %v", err)
	}
	if dropped == 0 {
		t.Fatal("no run notification was dropped, so the test did not exercise a lost wake")
	}
}

// waitForIdleWorkflowLoop returns when the run waits on its activity and the
// workflow loop has polled at least once after the claim and then stopped. Every
// poll after the claim finds no ready run, so a stable count means the loop is
// idle until a wake or the fallback tick.
func waitForIdleWorkflowLoop(t *testing.T, store *enginestore.Store, registry *prometheus.Registry, runID uuid.UUID) {
	t.Helper()

	const stableFor = 250 * time.Millisecond
	deadline := time.Now().Add(10 * time.Second)
	lastCount, stableSince := uint64(0), time.Now()
	for time.Now().Before(deadline) {
		run, err := store.GetRun(context.Background(), runID)
		if err != nil {
			t.Fatalf("GetRun() error = %v", err)
		}
		count := workflowIterationCount(t, registry)
		if count != lastCount {
			lastCount, stableSince = count, time.Now()
		}
		if run.Status == enginedb.EngineRunLifecycleStatusWaiting && count >= 2 && time.Since(stableSince) >= stableFor {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("workflow loop did not become idle within 10s; iterations = %d", lastCount)
}

func workflowIterationCount(t *testing.T, registry *prometheus.Registry) uint64 {
	t.Helper()

	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("registry.Gather() error = %v", err)
	}
	for _, family := range families {
		if family.GetName() != "continua_engine_worker_iteration_duration_seconds" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "worker" && label.GetValue() == "workflow" {
					return metric.GetHistogram().GetSampleCount()
				}
			}
		}
	}
	return 0
}

func TestRuntimeDisableNotifyStillCompletes(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	projectID := uuid.New()
	enginetest.EnsurePlatformProject(t, db.Pool, projectID)
	definition := notifyLatencyWorkflow("notifytest.disabled", 1)

	rt, err := engineruntime.New(engineruntime.Options{
		DatabaseURL:          db.DatabaseURL,
		Workflows:            []workflow.Definition{definition},
		Activities:           notifyLatencyActivities(),
		ProjectID:            &projectID,
		DisableNotify:        true,
		WorkflowPollInterval: 200 * time.Millisecond,
		ActivityPollInterval: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("runtime.New() error = %v", err)
	}

	store := enginestore.New(db.Pool)
	run := seedNotifyLatencyRun(t, store, projectID, definition, "notify-disabled")
	cancel, done := runNotifyRuntime(t, rt)
	defer stopNotifyRuntime(t, cancel, done)

	completed := waitForNotifyRun(t, store, run.ID, 15*time.Second)
	var result notifyLatencyResult
	if err := json.Unmarshal(completed.Result, &result); err != nil {
		t.Fatalf("json.Unmarshal(run.Result) error = %v; raw = %s", err, string(completed.Result))
	}
	if result.CompletedSteps != 1 {
		t.Fatalf("run result completed_steps = %d, want 1", result.CompletedSteps)
	}
}

func notifyLatencyWorkflow(name string, steps int) workflow.Definition {
	return workflow.Definition{
		Name:    name,
		Version: "v1",
		Run: func(ctx workflow.Context) error {
			value := notifyLatencyValue{}
			for step := 1; step <= steps; step++ {
				var next notifyLatencyValue
				if err := ctx.Activity(fmt.Sprintf("step-%d", step), notifyLatencyActivityType, value, &next); err != nil {
					return err
				}
				value = next
			}
			return ctx.SetResult(notifyLatencyResult{CompletedSteps: value.Value})
		},
	}
}

func notifyLatencyActivities() map[string]engineruntime.ActivityHandler {
	return map[string]engineruntime.ActivityHandler{
		notifyLatencyActivityType: func(_ context.Context, raw json.RawMessage) (json.RawMessage, error) {
			var input notifyLatencyValue
			if err := json.Unmarshal(raw, &input); err != nil {
				return nil, err
			}
			return json.Marshal(notifyLatencyValue{Value: input.Value + 1})
		},
	}
}

// seedNotifyLatencyRun adds a run in one transaction, as StartRun does. A runtime
// that already polls could otherwise claim the run before its trace exists, and
// the run would then wait for its lease to end.
func seedNotifyLatencyRun(
	t *testing.T,
	store *enginestore.Store,
	projectID uuid.UUID,
	definition workflow.Definition,
	instanceKey string,
) enginedb.EngineRun {
	t.Helper()

	ctx := context.Background()
	tx, err := store.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx() error = %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	instance, err := tx.CreateInstance(ctx, enginedb.CreateInstanceParams{
		ProjectID:      projectID,
		InstanceKey:    instanceKey,
		DefinitionName: definition.Name,
	})
	if err != nil {
		t.Fatalf("CreateInstance() error = %v", err)
	}
	run, err := tx.CreateRun(ctx, enginedb.CreateRunParams{
		ProjectID:         projectID,
		InstanceID:        instance.ID,
		RunNumber:         1,
		DefinitionVersion: definition.Version,
		ReadyAt:           time.Now(),
	})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	input := json.RawMessage(`{"seeded":true}`)
	startedPayload, err := enginehistory.MarshalPayload(enginehistory.WorkflowStartedPayload{
		DefinitionName:    definition.Name,
		DefinitionVersion: definition.Version,
		InstanceKey:       instanceKey,
		Input:             input,
	})
	if err != nil {
		t.Fatalf("MarshalPayload(workflow started) error = %v", err)
	}
	started, err := tx.AppendHistory(ctx, enginedb.AppendHistoryParams{
		ProjectID:  projectID,
		InstanceID: instance.ID,
		RunID:      run.ID,
		SequenceNo: 1,
		EventType:  enginehistory.EventWorkflowStarted,
		Payload:    startedPayload,
	})
	if err != nil {
		t.Fatalf("AppendHistory(workflow started) error = %v", err)
	}
	if err := projection.NewWriter(tx.Tx()).EnsureStartShell(ctx, &instance, &run, definition.Name, definition.Version, input, started.ID); err != nil {
		t.Fatalf("EnsureStartShell() error = %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("Commit() error = %v", err)
	}
	return run
}

func runNotifyRuntime(t *testing.T, rt *engineruntime.Runtime) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rt.Run(ctx) }()
	return cancel, done
}

func stopNotifyRuntime(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Runtime.Run() after cancellation error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("Runtime.Run() did not stop within 5s after cancellation")
	}
}

func waitForNotifyRun(t *testing.T, store *enginestore.Store, runID uuid.UUID, timeout time.Duration) enginedb.EngineRun {
	t.Helper()
	return waitForRunStatus(t, store, runID, enginedb.EngineRunLifecycleStatusCompleted, timeout)
}

func waitForRunStatus(
	t *testing.T,
	store *enginestore.Store,
	runID uuid.UUID,
	want enginedb.EngineRunLifecycleStatus,
	timeout time.Duration,
) enginedb.EngineRun {
	t.Helper()

	ctx := context.Background()
	deadline := time.Now().Add(timeout)
	var lastStatus enginedb.EngineRunLifecycleStatus
	for time.Now().Before(deadline) {
		run, err := store.GetRun(ctx, runID)
		if err != nil {
			t.Fatalf("GetRun() error = %v", err)
		}
		lastStatus = run.Status
		if run.Status == want {
			return run
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("run did not reach status %s within %s; last observed status = %s", want, timeout, lastStatus)
	return enginedb.EngineRun{}
}
