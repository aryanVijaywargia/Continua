// Package jobs runs the engine retention job on River.
package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/jobargs"
	"github.com/continua-ai/continua/internal/store"
)

// Module provides the jobs module for Fx dependency injection.
var Module = fx.Module("jobs",
	fx.Provide(NewClient),
	fx.Invoke(startWorker),
)

// startWorker starts River when engine retention is configured. Without it River has
// no job to run, and a River client with no worker cannot start.
func startWorker(lc fx.Lifecycle, cfg *config.Config, client *river.Client[pgx.Tx]) {
	if !cfg.Engine.RetentionEnabled() {
		return
	}
	lc.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			// Use a non-deadline context for the long-lived worker runtime.
			// Fx startup context is short-lived and can be canceled immediately
			// after startup, which causes River internals to reconnect-loop.
			return client.Start(context.Background())
		},
		OnStop: func(ctx context.Context) error {
			return client.Stop(ctx)
		},
	})
}

// NewClient creates a River client that runs the engine retention job when engine
// retention is configured.
func NewClient(
	pool *pgxpool.Pool,
	s *store.Store,
	sharedControl *enginecontrol.Service,
	cfg *config.Config,
) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()

	retentionPeriod := 7 * 24 * time.Hour
	var periodicJobs []*river.PeriodicJob

	if cfg != nil && cfg.Engine.RetentionEnabled() {
		retentionWorker := NewRetentionWorker(
			s,
			sharedControl,
			cfg.Engine.ProjectionRetentionAfter,
			cfg.Engine.HistoryRetentionAfter,
		)
		river.AddWorker(workers, retentionWorker)
		periodicJobs = append(periodicJobs, river.NewPeriodicJob(
			river.PeriodicInterval(jobargs.RetentionInterval),
			func() (river.JobArgs, *river.InsertOpts) {
				args := jobargs.RetentionArgs{}
				opts := args.InsertOpts()
				return args, &opts
			},
			&river.PeriodicJobOpts{
				ID:         "engine-retention-maintenance",
				RunOnStart: false,
			},
		))
	}

	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues: map[string]river.QueueConfig{
			jobargs.QueueMaintenance: {MaxWorkers: queueWorkers(cfg, func(c *config.Config) int { return c.Jobs.MaintenanceWorkers }, 1)},
			river.QueueDefault:       {MaxWorkers: queueWorkers(cfg, func(c *config.Config) int { return c.Jobs.DefaultWorkers }, 1)},
		},
		PeriodicJobs:                periodicJobs,
		Workers:                     workers,
		JobTimeout:                  5 * time.Minute,
		RescueStuckJobsAfter:        10 * time.Minute,
		CancelledJobRetentionPeriod: retentionPeriod,
		CompletedJobRetentionPeriod: retentionPeriod,
		DiscardedJobRetentionPeriod: retentionPeriod,
	})
	if err != nil {
		return nil, fmt.Errorf("create river client: %w", err)
	}

	return client, nil
}

func queueWorkers(cfg *config.Config, getter func(*config.Config) int, fallback int) int {
	if cfg == nil {
		return fallback
	}
	return getter(cfg)
}
