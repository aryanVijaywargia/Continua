package runtime_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	enginestore "github.com/continua-ai/continua/engine/internal/store"
	enginetest "github.com/continua-ai/continua/engine/internal/testutil"
	engineruntime "github.com/continua-ai/continua/engine/pkg/runtime"
	"github.com/continua-ai/continua/engine/pkg/workflow"
)

// One hung, one panicking, and one malformed activity must neither stop the
// runtime nor block the other activities on the worker.
func TestRuntimeKeepsRunningPastPoisonAndHungActivities(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	projectID := uuid.New()
	enginetest.EnsurePlatformProject(t, db.Pool, projectID)

	hungStarted := make(chan struct{})
	activities := map[string]engineruntime.ActivityHandler{
		"robusttest.hang": func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
			close(hungStarted)
			<-ctx.Done()
			return nil, ctx.Err()
		},
		"robusttest.panic": func(context.Context, json.RawMessage) (json.RawMessage, error) {
			panic("activity boom")
		},
		"robusttest.bad-output": func(context.Context, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{not json`), nil
		},
		"robusttest.ok": func(context.Context, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"ok":true}`), nil
		},
	}
	definitions := map[string]workflow.Definition{}
	for activityType := range activities {
		definitions[activityType] = singleActivityWorkflow(activityType)
	}
	workflows := make([]workflow.Definition, 0, len(definitions))
	for _, definition := range definitions {
		workflows = append(workflows, definition)
	}

	rt, err := engineruntime.New(engineruntime.Options{
		DatabaseURL:             db.DatabaseURL,
		Workflows:               workflows,
		Activities:              activities,
		ProjectID:               &projectID,
		WorkflowPollInterval:    25 * time.Millisecond,
		ActivityPollInterval:    25 * time.Millisecond,
		MaintenancePollInterval: 100 * time.Millisecond,
		ShutdownGrace:           100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("runtime.New() error = %v", err)
	}

	store := enginestore.New(db.Pool)
	hung := seedNotifyLatencyRun(t, store, projectID, definitions["robusttest.hang"], "robust-hang")
	cancel, done := runNotifyRuntime(t, rt)
	defer stopNotifyRuntime(t, cancel, done)
	select {
	case <-hungStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("hung activity did not start within 10s")
	}

	panicked := seedNotifyLatencyRun(t, store, projectID, definitions["robusttest.panic"], "robust-panic")
	badOutput := seedNotifyLatencyRun(t, store, projectID, definitions["robusttest.bad-output"], "robust-bad-output")
	ok := seedNotifyLatencyRun(t, store, projectID, definitions["robusttest.ok"], "robust-ok")

	for _, tc := range []struct {
		run      enginedb.EngineRun
		wantCode string
	}{
		{run: panicked, wantCode: "activity_panic"},
		{run: badOutput, wantCode: "activity_invalid_output"},
	} {
		failed := waitForRunStatus(t, store, tc.run.ID, enginedb.EngineRunLifecycleStatusFailed, 10*time.Second)
		if failed.LastErrorCode == nil || *failed.LastErrorCode != tc.wantCode {
			t.Fatalf("run %s error code = %v, want %s", tc.run.ID, failed.LastErrorCode, tc.wantCode)
		}
	}
	waitForNotifyRun(t, store, ok.ID, 10*time.Second)

	stillRunning, err := store.GetRun(context.Background(), hung.ID)
	if err != nil {
		t.Fatalf("GetRun(hung) error = %v", err)
	}
	if stillRunning.Status != enginedb.EngineRunLifecycleStatusWaiting {
		t.Fatalf("hung run status = %s, want waiting on its activity", stillRunning.Status)
	}
	select {
	case err := <-done:
		t.Fatalf("Runtime.Run() returned %v while the runtime should keep running", err)
	default:
	}
}

func singleActivityWorkflow(activityType string) workflow.Definition {
	return workflow.Definition{
		Name:    activityType,
		Version: "v1",
		Run: func(ctx workflow.Context) error {
			var output json.RawMessage
			if err := ctx.Activity("step", activityType, struct{}{}, &output); err != nil {
				return err
			}
			return ctx.SetResult(output)
		},
	}
}
