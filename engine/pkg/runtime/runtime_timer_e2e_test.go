package runtime_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	enginestore "github.com/continua-ai/continua/engine/internal/store"
	enginetest "github.com/continua-ai/continua/engine/internal/testutil"
	engineruntime "github.com/continua-ai/continua/engine/pkg/runtime"
	"github.com/continua-ai/continua/engine/pkg/workflow"
)

// A timer fires near its due time, not at the next maintenance poll.
func TestRuntimeFiresTimersWithoutWaitingForMaintenancePoll(t *testing.T) {
	for _, tc := range []struct {
		name          string
		disableNotify bool
	}{
		{name: "notify"},
		{name: "poll only", disableNotify: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := enginetest.NewTestDatabase(t)
			projectID := uuid.New()
			enginetest.EnsurePlatformProject(t, db.Pool, projectID)
			definition := workflow.Definition{
				Name:    "timertest.sleeps",
				Version: "v1",
				Run: func(ctx workflow.Context) error {
					for _, key := range []string{"first", "second", "third"} {
						if err := ctx.Sleep(key, 300*time.Millisecond); err != nil {
							return err
						}
					}
					return nil
				},
			}

			rt, err := engineruntime.New(engineruntime.Options{
				DatabaseURL:             db.DatabaseURL,
				Workflows:               []workflow.Definition{definition},
				ProjectID:               &projectID,
				DisableNotify:           tc.disableNotify,
				WorkflowPollInterval:    50 * time.Millisecond,
				ActivityPollInterval:    50 * time.Millisecond,
				MaintenancePollInterval: time.Minute,
			})
			if err != nil {
				t.Fatalf("runtime.New() error = %v", err)
			}

			store := enginestore.New(db.Pool)
			run := seedNotifyLatencyRun(t, store, projectID, definition, "timer-"+tc.name)
			cancel, done := runNotifyRuntime(t, rt)
			defer stopNotifyRuntime(t, cancel, done)

			// Three 300ms sleeps; a 1m maintenance poll would take minutes.
			waitForNotifyRun(t, store, run.ID, 5*time.Second)
		})
	}
}
