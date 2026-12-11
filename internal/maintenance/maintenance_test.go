package maintenance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/enginecontrol"
)

func TestInterval_IsDaily(t *testing.T) {
	assert.Equal(t, 24*time.Hour, Interval)
}

// runEvery runs once at start, then once on each tick and never without one. A
// failed run does not stop it, and it returns when its context ends.
func TestRunEvery_RunsAtStartAndOnEachTick(t *testing.T) {
	ticks := make(chan time.Time)
	runs := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runEvery(ctx, ticks, func(context.Context) error {
			runs <- struct{}{}
			return errors.New("run failed")
		})
	}()

	<-runs
	for range 2 {
		// runEvery takes a tick only while it waits between runs, so a run that came
		// without a tick would block this send.
		select {
		case ticks <- time.Now():
		case <-time.After(10 * time.Second):
			t.Fatal("runEvery did not wait for the next tick")
		}
		<-runs
	}

	cancel()
	<-done
}

func TestStartTimer_WithoutRetentionConfig_StartsNothing(t *testing.T) {
	var lc recordingLifecycle
	startTimer(&lc, &config.Config{}, nil, nil)
	assert.Empty(t, lc.hooks)
}

// With retention configured, the timer purges at start, and stop ends it.
func TestStartTimer_WithRetentionConfig_RunsRetentionAtStart(t *testing.T) {
	fixture := newRetentionFixture(t)
	record := fixture.seedCompletedRun(t, retentionFixtureCompletedAt(), "up_to_date")

	var lc recordingLifecycle
	cfg := &config.Config{Engine: config.EngineConfig{ProjectionRetentionAfter: 24 * time.Hour}}
	startTimer(&lc, cfg, fixture.store, enginecontrol.NewService(fixture.store))
	require.Len(t, lc.hooks, 1)

	require.NoError(t, lc.hooks[0].OnStart(fixture.ctx))
	require.Eventually(t, func() bool {
		return retentionEndState(t, fixture, record) == "summary_only spans=1 events=0 history=1"
	}, 10*time.Second, 10*time.Millisecond, "the timer did not run retention at start")
	require.NoError(t, lc.hooks[0].OnStop(fixture.ctx))
}

// recordingLifecycle is an fx.Lifecycle that keeps the hooks it is given.
type recordingLifecycle struct {
	hooks []fx.Hook
}

func (l *recordingLifecycle) Append(hook fx.Hook) {
	l.hooks = append(l.hooks, hook)
}
