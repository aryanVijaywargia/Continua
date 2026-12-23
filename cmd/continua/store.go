package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// openReadOnlyStore opens the platform store that cfg picks for reads only, and applies
// no migration: SQLite with sqlite.OpenReadOnly, Postgres on a pool whose transactions
// are read-only. It creates no SQLite file. closeStore releases the store.
func openReadOnlyStore(ctx context.Context, cfg *config.Config) (s store.Store, closeStore func() error, err error) {
	if cfg.Database.URL == "" {
		sqliteStore, err := sqlite.OpenReadOnly(ctx, cfg.Database.Path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("%s does not exist: start continua once to create it, or set CONTINUA_HOME to the directory that has it", cfg.Database.Path)
		}
		if err != nil {
			return nil, nil, err
		}
		return sqliteStore, sqliteStore.Close, nil
	}

	pool, err := pg.NewReadOnlyPool(ctx, cfg.Database.URL)
	if err != nil {
		return nil, nil, fmt.Errorf("open the database: %w", err)
	}
	return pg.New(pool), func() error { pool.Close(); return nil }, nil
}

// repairTotals makes the server of serve --repair-totals recompute the totals of every trace
// from its spans, while it answers requests: the repair commits a batch of traces at a time.
func repairTotals(lc fx.Lifecycle, db *sqlite.Store) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	lc.Append(fx.StartStopHook(func() {
		go func() {
			defer close(done)
			repaired, err := db.RepairTraceTotals(ctx)
			if ctx.Err() != nil {
				slog.Warn("repair_totals_stopped", "repaired_traces", repaired, "hint", "start with --repair-totals again to repair the others")
				return
			}
			if err != nil {
				slog.Error("repair_totals_failed", "repaired_traces", repaired, "err", err)
				return
			}
			slog.Info("repair_totals_done", "repaired_traces", repaired)
		}()
	}, func() {
		cancel()
		<-done
	}))
}
