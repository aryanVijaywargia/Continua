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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/spf13/cobra"
	"go.uber.org/dig"
	"go.uber.org/fx"
	"go.uber.org/fx/fxevent"

	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/journal"
	"github.com/continua-ai/continua/internal/maintenance"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/store/sqlite"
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
		Long: "Continua helps you debug AI agents by capturing and replaying their execution traces.\n" +
			"With no subcommand it starts the server, as `continua serve` does.\n\n" + storageHelp,
		// continua with no subcommand starts the server.
		RunE: serve.RunE,
		// main prints the error once, and a failed start is not a usage mistake.
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	rootCmd.AddCommand(serve)
	rootCmd.AddCommand(demoCmd())
	rootCmd.AddCommand(migrateCmd())
	rootCmd.AddCommand(repairTotalsCmd())
	rootCmd.AddCommand(versionCmd())
	rootCmd.AddCommand(mcpCmd())
	rootCmd.AddCommand(runCmd())
	return rootCmd
}

func serveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Start the Continua server",
		Long: "Start the server: the REST API, OTLP ingest and the embedded console. It applies\n" +
			"the migrations first.\n\n" + storageHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServer()
		},
	}
}

// storageHelp says where the server stores its data, and the address settings.
const storageHelp = `Storage:
  DATABASE_URL not set  SQLite at $CONTINUA_HOME/continua.db (CONTINUA_HOME defaults to
                        ~/.continua). The engine is not available: /v1/engine answers 501.
  DATABASE_URL set      Postgres at that URL. The durable engine needs it until the next
                        release.

Address: HOST (default 127.0.0.1) and PORT (default 8080). A HOST that is not a loopback
address needs CONTINUA_AUTH_TOKEN.`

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
	// Fx lifecycle events log at Debug, so they show only with LOG_LEVEL=debug;
	// Fx errors always log at Error. constructionErrorFilter drops the
	// duplicate construction error that runServer returns itself.
	logger := fx.WithLogger(func() fxevent.Logger {
		l := &fxevent.SlogLogger{Logger: slog.Default()}
		l.UseLogLevel(slog.LevelDebug)
		return constructionErrorFilter{l}
	})
	// The configuration picks the modules, so it loads before the app.
	cfg, err := config.LoadServer()
	if err != nil {
		// app.Err returns err, as for a constructor that failed.
		return fx.New(logger, fx.Error(err))
	}

	return fx.New(
		logger,
		fx.Supply(cfg),

		// Provide the platform store, and the engine control plane on Postgres
		storeModule(cfg),

		// Provide ingest service
		ingest.Module,

		// Provide API handlers
		api.Module,

		// Start HTTP server
		fx.Invoke(startHTTPServer),

		fx.Options(opts...),
	)
}

// storeModule provides the platform store that cfg picks. Without DATABASE_URL it is
// the SQLite file cfg.Database.Path, and the server has no engine control plane:
// every /v1/engine request answers 501 engine_unavailable. With DATABASE_URL it is
// Postgres, which also serves the engine control plane and the engine retention
// timer, until the engine moves to SQLite (#462).
func storeModule(cfg *config.Config) fx.Option {
	if cfg.Database.URL == "" {
		// The engine v2 prototype's journal (#579) runs on the SQLite file only.
		return fx.Options(sqlite.Module, journal.Module)
	}
	return fx.Options(pg.Module, enginecontrol.Module, maintenance.Module, api.EngineModule)
}

// dataLine names the store that the server writes to, so that a user who forgot
// DATABASE_URL sees that the server runs on SQLite. It never shows the password.
func dataLine(db config.DatabaseConfig) string {
	if db.URL == "" {
		return "Data: " + db.Path
	}
	pgCfg, err := pgconn.ParseConfig(db.URL)
	if err != nil {
		return "Data: Postgres (DATABASE_URL)"
	}
	return fmt.Sprintf("Data: Postgres database %s on %s:%d (DATABASE_URL)", pgCfg.Database, pgCfg.Host, pgCfg.Port)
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

	ctx := context.Background()
	if cfg.Database.URL == "" {
		// Open applies the SQLite migrations, as every start does.
		s, err := sqlite.Open(ctx, cfg.Database.Path)
		if err != nil {
			return err
		}
		if err := s.Close(); err != nil {
			return err
		}
	} else if err := pg.MigratePlatform(ctx, cfg.Database.URL); err != nil {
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
	if cfg.Database.URL == "" {
		return errors.New("migrate down and migrate force need DATABASE_URL: " +
			"the SQLite schema has no down migrations and no version to force")
	}

	m, err := pg.NewPlatformMigrator(cfg.Database.URL)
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
			fmt.Println(dataLine(cfg.Database))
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
