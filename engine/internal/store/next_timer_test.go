package store

import (
	"errors"
	"testing"
	"time"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	enginetest "github.com/continua-ai/continua/engine/internal/testutil"
)

func TestNextTimerDelaySkipsDueTimersAndOtherProjects(t *testing.T) {
	ts := newTestStore(t)
	if _, err := ts.store.NextTimerDelay(ts.ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("NextTimerDelay() with no timers error = %v, want ErrNotFound", err)
	}

	run := createInboxOrderingRun(t, ts, "next-timer")
	for key, dueIn := range map[string]time.Duration{"due": -time.Second, "next": time.Minute, "later": time.Hour} {
		if _, err := ts.store.CreateInboxItem(ts.ctx, enginedb.CreateInboxItemParams{
			ProjectID:   run.ProjectID,
			InstanceID:  run.InstanceID,
			RunID:       enginetest.NullableUUID(run.ID),
			Kind:        "timer",
			Payload:     []byte(`{}`),
			AvailableAt: time.Now().Add(dueIn),
			DedupeKey:   enginetest.Ptr("next-timer-" + key),
		}); err != nil {
			t.Fatalf("CreateInboxItem(%s) error = %v", key, err)
		}
	}

	for name, store := range map[string]*Store{"unscoped": ts.store, "run project": ts.store.WithProjectFilter(run.ProjectID)} {
		delay, err := store.NextTimerDelay(ts.ctx)
		if err != nil {
			t.Fatalf("%s NextTimerDelay() error = %v", name, err)
		}
		if delay <= 50*time.Second || delay > time.Minute {
			t.Fatalf("%s NextTimerDelay() = %s, want about 1m for the earliest timer not yet due", name, delay)
		}
	}
	if _, err := ts.store.WithProjectFilter(uuidOrFatal(t)).NextTimerDelay(ts.ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("NextTimerDelay() for another project error = %v, want ErrNotFound", err)
	}
}
