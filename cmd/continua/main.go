package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/spf13/cobra"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/jobs"
	"github.com/continua-ai/continua/internal/store"
)

var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	serve := serveCmd()
	rootCmd := &cobra.Command{
		Use:   "continua",
		Short: "Continua - AI Agent Observability Platform",
		Long:  `Continua helps you debug AI agents by capturing and replaying their execution traces.`,
		// continua with no subcommand starts the server.
		RunE: serve.RunE,
		// main prints the error once, and a failed start is not a usage mistake.
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	rootCmd.AddCommand(serve)
	rootCmd.AddCommand(migrateCmd())
	rootCmd.AddCommand(versionCmd())
	return rootCmd
}

func serveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Start the Continua server",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServer()
		},
	}
}

func runServer() error {
	app := newServerApp()
	if err := app.Err(); err != nil {
		return err
	}
	app.Run()
	return nil
}

func newServerApp(opts ...fx.Option) *fx.App {
	return fx.New(
		// Provide configuration
		config.Module,

		// Provide database access
		store.Module,

		// Provide shared engine control orchestration
		enginecontrol.Module,

		// Provide async job processing (River)
		jobs.Module,

		// Provide ingest service
		ingest.Module,

		// Provide API handlers
		api.Module,

		// Fx runs every invoke before any OnStart hook, so the schema is
		// current before River starts and the server listens.
		fx.Invoke(migrateDatabase),

		// Start HTTP server
		fx.Invoke(startHTTPServer),

		fx.Options(opts...),
	)
}

// migrateDatabase applies the platform migrations. The engine schema waits for
// the first /v1/engine request, unless engine retention is on: its River job
// reads the engine tables from its first run.
func migrateDatabase(cfg *config.Config) error {
	ctx := context.Background()
	if err := store.MigratePlatform(ctx, cfg.Database.URL); err != nil {
		return err
	}
	if cfg.Engine.ProjectionRetentionAfter > 0 {
		return store.MigrateEngine(ctx, cfg.Database.URL)
	}
	return nil
}

func migrateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Run database migrations",
		// Maintenance only: serve applies the platform migrations itself.
		Hidden: true,
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "up",
		Short: "Apply all pending migrations",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMigrationsUp()
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "down [steps]",
		Short: "Rollback migrations (default: 1 step)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			steps := 1
			if len(args) == 1 {
				n, err := strconv.Atoi(args[0])
				if err != nil || n < 1 {
					return fmt.Errorf("invalid steps %q: must be a positive integer", args[0])
				}
				steps = n
			}
			return runMigrationsDown(steps)
		},
	})

	return cmd
}

func runMigrationsUp() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	if err := store.MigratePlatform(context.Background(), cfg.Database.URL); err != nil {
		return err
	}

	fmt.Println("Migrations applied successfully")
	return nil
}

func runMigrationsDown(steps int) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	m, err := store.NewPlatformMigrator(cfg.Database.URL)
	if err != nil {
		return err
	}
	defer closeMigrator(m)

	if err := m.Steps(-steps); err != nil {
		return fmt.Errorf("rollback migrations: %w", err)
	}

	fmt.Printf("Rolled back %d migration step(s)\n", steps)
	return nil
}

func closeMigrator(m *migrate.Migrate) {
	srcErr, dbErr := m.Close()
	if srcErr != nil {
		fmt.Fprintf(os.Stderr, "warning: close migration source: %v\n", srcErr)
	}
	if dbErr != nil {
		fmt.Fprintf(os.Stderr, "warning: close migration db: %v\n", dbErr)
	}
}

// startHTTPServer starts the HTTP server with graceful shutdown.
func startHTTPServer(lc fx.Lifecycle, cfg *config.Config, handler http.Handler) {
	server := &http.Server{
		Addr:         cfg.Server.Address(),
		Handler:      handler,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	lc.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			listener, err := net.Listen("tcp", cfg.Server.Address())
			if err != nil {
				return fmt.Errorf("listen on %s: %w", cfg.Server.Address(), err)
			}

			fmt.Printf("Starting Continua server on %s\n", cfg.Server.Address())
			go func() {
				if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
					slog.Error("http server stopped unexpectedly", "err", err)
				}
			}()

			return nil
		},
		OnStop: func(ctx context.Context) error {
			fmt.Println("Stopping HTTP server...")
			return server.Shutdown(ctx)
		},
	})
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("continua %s (commit: %s, built: %s)\n", version, commit, date)
		},
	}
}
