package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/spf13/cobra"

	codingschema "github.com/continua-ai/continua/db/schema/coding"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// openStore opens the platform store that cfg picks, as the server does, and applies
// its migrations. closeStore releases it.
func openStore(ctx context.Context, cfg *config.Config) (s store.Store, closeStore func() error, err error) {
	if cfg.Database.URL == "" {
		sqliteStore, err := sqlite.Open(ctx, cfg.Database.Path)
		if err != nil {
			return nil, nil, err
		}
		return sqliteStore, sqliteStore.Close, nil
	}

	if err := pg.MigratePlatform(ctx, cfg.Database.URL); err != nil {
		return nil, nil, err
	}
	pool, err := pg.NewPool(ctx, cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("open the database: %w", err)
	}
	return pg.New(pool), func() error { pool.Close(); return nil }, nil
}

// codingFile is what the file of the coding agents section holds.
var codingFile = sqlite.Component{Name: coding.SchemaComponent, Migrations: codingschema.Migrations}

// announceMigration prints a line when an earlier version wrote the SQLite file at path. Opening the
// file changes it to this version, and nothing else shows meanwhile.
func announceMigration(ctx context.Context, out io.Writer, path string, component sqlite.Component) {
	// What cannot be read here fails again when the file opens, with its reason.
	if old, err := sqlite.NeedsMigration(ctx, path, component); err != nil || !old {
		return
	}
	size, wal, err := sqlite.Sizes(path)
	if err != nil {
		return
	}
	fmt.Fprintf(out, "Changing %s (%s) to the format of this version. It happens once, and takes some minutes when the "+
		"file is large. You can stop it: the file then stays as it was, and the next start begins again.\n", path, byteSize(size+wal))
}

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

func repairTotalsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "repair-totals",
		Short: "Recompute the totals of every trace from its spans (SQLite)",
		Long: `Recompute the span count, tokens, cost and failed spans of every trace from its
spans, and then the trace's cost, errors and duration. The SQLite store keeps these
totals as each span is written; run this when a program other than continua, such as a
sqlite3 shell, changed the spans. The server may keep running: the repair commits a
batch of traces at a time.

With DATABASE_URL there is nothing to repair: Postgres computes a trace's totals from
all its spans at each write.`,
		// Maintenance only, like migrate.
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRepairTotals(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func runRepairTotals(ctx context.Context, out io.Writer) (err error) {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.Database.URL != "" {
		return errors.New("repair-totals repairs the SQLite store, and DATABASE_URL is set: " +
			"Postgres computes a trace's totals from all its spans at each write")
	}

	s, err := sqlite.Open(ctx, cfg.Database.Path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	repaired, err := s.RepairTraceTotals(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Repaired the totals of %d traces in %s.\n", repaired, cfg.Database.Path)
	return nil
}
