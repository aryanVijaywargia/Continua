package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/jobargs"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestRetentionArgs_InsertOpts_UsesMaintenanceQueueAndActiveUniqueStates(t *testing.T) {
	opts := jobargs.RetentionArgs{}.InsertOpts()

	assert.Equal(t, jobargs.QueueMaintenance, opts.Queue)
	require.True(t, opts.UniqueOpts.ByArgs)
	assert.ElementsMatch(t, jobargs.ActiveUniqueStates(), opts.UniqueOpts.ByState)
	assert.NotContains(t, opts.UniqueOpts.ByState, rivertype.JobStateCompleted)
	assert.NotContains(t, opts.UniqueOpts.ByState, rivertype.JobStateCancelled)
	assert.NotContains(t, opts.UniqueOpts.ByState, rivertype.JobStateDiscarded)
}

func TestRetentionInterval_IsDaily(t *testing.T) {
	assert.Equal(t, 24*time.Hour, jobargs.RetentionInterval)
}

func TestNewClient_WithoutRetentionConfig_DoesNotRegisterRetentionWorker(t *testing.T) {
	client := newRetentionModuleTestClient(t, nil)

	_, err := client.Insert(context.Background(), jobargs.RetentionArgs{}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), jobargs.RetentionArgs{}.Kind())
}

func TestNewClient_WithRetentionConfig_RegistersRetentionWorker(t *testing.T) {
	client := newRetentionModuleTestClient(t, &config.Config{
		Engine: config.EngineConfig{
			ProjectionRetentionAfter: 24 * time.Hour,
		},
		Jobs: config.JobsConfig{
			MaintenanceWorkers: 1,
			DefaultWorkers:     1,
		},
	})

	inserted, err := client.Insert(context.Background(), jobargs.RetentionArgs{}, nil)
	require.NoError(t, err)
	assert.Equal(t, jobargs.RetentionArgs{}.Kind(), inserted.Job.Kind)
	assert.Equal(t, jobargs.QueueMaintenance, inserted.Job.Queue)
	assert.ElementsMatch(t, jobargs.ActiveUniqueStates(), inserted.Job.UniqueStates)
}

func newRetentionModuleTestClient(t *testing.T, cfg *config.Config) *river.Client[pgx.Tx] {
	t.Helper()

	pool := testutil.TestDB(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, "DELETE FROM river_job WHERE kind = $1", jobargs.RetentionArgs{}.Kind())
	require.NoError(t, err)

	s := store.New(pool)
	client, err := NewClient(pool, s, enginecontrol.NewService(s), cfg)
	require.NoError(t, err)
	return client
}
