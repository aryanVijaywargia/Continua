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
	"strings"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/spf13/cobra"
	"go.uber.org/dig"
	"go.uber.org/fx"
	"go.uber.org/fx/fxevent"

	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/maintenance"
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
	rootCmd.AddCommand(demoCmd())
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
	if err := applyLogLevel(slog.LevelInfo); err != nil {
		return err
	}
	app := newServerApp()
	if err := app.Err(); err != nil {
		// Drop Fx's chain of constructor names: the cause is what to fix.
		return dig.RootCause(err)
	}
	app.Run()
	return nil
}

// applyLogLevel sets the default logger's level from LOG_LEVEL, or to fallback
// when LOG_LEVEL is unset.
func applyLogLevel(fallback slog.Level) error {
	level, err := config.LogLevel(fallback)
	if err != nil {
		return err
	}
	slog.SetLogLoggerLevel(level)
	return nil
}

func newServerApp(opts ...fx.Option) *fx.App {
	return fx.New(
		// Fx lifecycle events log at Debug, so they show only with LOG_LEVEL=debug;
		// Fx errors always log at Error. constructionErrorFilter drops the
		// duplicate construction error that runServer returns itself.
		fx.WithLogger(func() fxevent.Logger {
			logger := &fxevent.SlogLogger{Logger: slog.Default()}
			logger.UseLogLevel(slog.LevelDebug)
			return constructionErrorFilter{logger}
		}),

		// Provide configuration
		config.Module,

		// Provide database access
		store.Module,

		// Provide shared engine control orchestration
		enginecontrol.Module,

		// Run engine retention at start and every 24 h, when it is configured
		maintenance.Module,

		// Provide ingest service
		ingest.Module,

		// Provide API handlers
		api.Module,

		// Start HTTP server
		fx.Invoke(startHTTPServer),

		fx.Options(opts...),
	)
}

// constructionErrorFilter drops Fx's reports of a failed constructor or
// invoke. fx.New returns that error, and main prints it once.
type constructionErrorFilter struct{ fxevent.Logger }

func (l constructionErrorFilter) LogEvent(event fxevent.Event) {
	switch e := event.(type) {
	case *fxevent.Run:
		if e.Err != nil {
			return
		}
	case *fxevent.Invoked:
		if e.Err != nil {
			return
		}
	}
	l.Logger.LogEvent(event)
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

	cmd.AddCommand(&cobra.Command{
		Use:   "force <version>",
		Short: "Set the migration version and clear the dirty flag",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			version, err := strconv.Atoi(args[0])
			if err != nil {
				return fmt.Errorf("invalid version %q: must be an integer", args[0])
			}
			return withPlatformMigrator(func(m *migrate.Migrate) error {
				if err := m.Force(version); err != nil {
					return fmt.Errorf("force migration version: %w", err)
				}
				fmt.Printf("Set migration version to %d\n", version)
				return nil
			})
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
	return withPlatformMigrator(func(m *migrate.Migrate) error {
		if err := m.Steps(-steps); err != nil {
			return fmt.Errorf("rollback migrations: %w", err)
		}
		fmt.Printf("Rolled back %d migration step(s)\n", steps)
		return nil
	})
}

func withPlatformMigrator(fn func(*migrate.Migrate) error) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	m, err := store.NewPlatformMigrator(cfg.Database.URL)
	if err != nil {
		return err
	}
	defer closeMigrator(m)
	return fn(m)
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

			addr := listener.Addr().(*net.TCPAddr)
			fmt.Printf("Continua is running at %s\n", serverURL(addr.IP.String(), strconv.Itoa(addr.Port)))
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

// serverURL returns the URL to open for a server on host and port, with no DNS
// lookup. A wildcard bind (0.0.0.0 or ::) is reachable as localhost.
func serverURL(host, port string) string {
	host = strings.Trim(host, "[]")
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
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
