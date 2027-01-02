package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"go.uber.org/fx"

	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// openReadOnlyStore opens the SQLite file of cfg for reads only (sqlite.OpenReadOnly). It
// creates no file and applies no migration. closeStore releases the store.
func openReadOnlyStore(ctx context.Context, cfg *config.Config) (s *sqlite.Store, closeStore func() error, err error) {
	s, err = sqlite.OpenReadOnly(ctx, cfg.Database.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("%s does not exist: start continua once to create it, or set CONTINUA_HOME to the directory that has it", cfg.Database.Path)
	}
	if err != nil {
		return nil, nil, err
	}
	return s, s.Close, nil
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
