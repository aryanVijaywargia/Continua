package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // The charts take a time zone by its name, and Windows has no list of them.

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/spf13/cobra"
	"go.uber.org/dig"
	"go.uber.org/fx"
	"go.uber.org/fx/fxevent"

	"github.com/continua-ai/continua/db/schema"
	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/engine/supervisor"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/ingest"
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
		var exit exitError
		if errors.As(err, &exit) {
			os.Exit(int(exit))
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	var flags serveFlags
	serve := serveCmd(&flags)
	rootCmd := &cobra.Command{
		Use:   "continua",
		Short: "Continua - AI Agent Observability Platform",
		Long: "Continua helps you debug AI agents by capturing and replaying their execution traces.\n" +
			"With no subcommand it starts the server, as `continua serve` does.\n\n" + storageHelp,
		// continua with no subcommand starts the server. An argument that names no
		// subcommand fails as an unknown command: Cobra checks that on a root command
		// with subcommands.
		RunE: serve.RunE,
		// --version prints the line that continua version prints.
		Version: versionLine(),
		// main prints the error once, and a failed start is not a usage mistake.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	rootCmd.SetVersionTemplate("{{.Version}}\n")
	flags.add(rootCmd)

	rootCmd.AddCommand(serve)
	rootCmd.AddCommand(demoCmd())
	rootCmd.AddCommand(doctorCmd())
	rootCmd.AddCommand(engineCmd())
	rootCmd.AddCommand(exportCmd())
	rootCmd.AddCommand(mcpCmd())
	rootCmd.AddCommand(migrateCmd())
	rootCmd.AddCommand(repairTotalsCmd())
	rootCmd.AddCommand(resetCmd())
	rootCmd.AddCommand(runCmd())
	rootCmd.AddCommand(skillsCmd())
	rootCmd.AddCommand(changesCmd())
	rootCmd.AddCommand(toolsCmd())
	rootCmd.AddCommand(versionCmd())
	return rootCmd
}

// serveFlags are the flags of serve, which continua with no subcommand takes too.
type serveFlags struct {
	open bool
}

func (f *serveFlags) add(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.open, "open", false, "open the console in the default browser once the server listens")
}

func serveCmd(flags *serveFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the Continua server",
		Long: "Start the server: the REST API, OTLP ingest and the embedded console. It applies\n" +
			"the migrations first.\n\n" + storageHelp,
		// serve takes no argument: continua serve 9000 must not start on 8080.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			serve := serveOptions{out: cmd.OutOrStdout()}
			if flags.open {
				serve.openBrowser = openBrowser
			}
			return runServer(serve)
		},
	}
	flags.add(cmd)
	return cmd
}

// serveOptions are what the serve command adds to the server's start.
type serveOptions struct {
	// out receives the server's address and data lines.
	out io.Writer
	// openBrowser, when set, opens the console's URL once the server listens (--open).
	openBrowser func(url string) error
}

// storageHelp says where the server stores its data, and the address settings.
const storageHelp = `Storage:
  DATABASE_URL not set  SQLite at $CONTINUA_HOME/continua.db (CONTINUA_HOME defaults to
                        ~/.continua). It holds the engine journal. Go workflows cannot
                        run: /v1/engine answers 501.
  DATABASE_URL set      Postgres at that URL. Go workflows need it.

Address: HOST (default 127.0.0.1) and PORT (default 8080). When PORT is not set and 8080
is in use, the server takes the next free port and prints its URL. A HOST that is not a
loopback address needs CONTINUA_AUTH_TOKEN.`

func runServer(serve serveOptions) error {
	if err := applyLogLevel(slog.LevelInfo); err != nil {
		return err
	}
	app := newServerApp(serve)
	if err := app.Err(); err != nil {
		// Drop Fx's chain of constructor names: the cause is what to fix.
		return dig.RootCause(err)
	}
	// app.Run would log a failed start and exit; main prints the error once instead.
	startCtx, cancelStart := context.WithTimeout(context.Background(), app.StartTimeout())
	defer cancelStart()
	if err := app.Start(startCtx); err != nil {
		return err
	}
	<-app.Wait()
	stopCtx, cancelStop := context.WithTimeout(context.Background(), app.StopTimeout())
	defer cancelStop()
	return app.Stop(stopCtx)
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

func newServerApp(serve serveOptions, opts ...fx.Option) *fx.App {
	// Fx lifecycle events log at Debug, so they show only with LOG_LEVEL=debug;
	// Fx errors always log at Error. constructionErrorFilter drops the
	// duplicate construction or start error that runServer returns itself.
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
	if cfg.Database.URL == "" {
		ctx := context.Background()
		announceMigration(ctx, serve.out, cfg.Database.Path, sqlite.Component{Name: "platform", Migrations: schema.Platform})
		announceMigration(ctx, serve.out, cfg.Database.CodingFile(), codingFile)
	}

	return fx.New(
		logger,
		fx.Supply(cfg, serve, api.BuildVersion(version)),

		// Provide the platform store, and the engine control plane on Postgres
		storeModule(cfg),

		// Provide ingest service
		ingest.Module,

		// Provide API handlers
		api.Module,

		// Start HTTP server
		fx.Invoke(fx.Annotate(startHTTPServer, fx.ParamTags(``, ``, ``, ``, ``, `optional:"true"`))),

		fx.Options(opts...),
	)
}

// storeModule provides the platform store that cfg picks. Without DATABASE_URL it is
// the SQLite file cfg.Database.Path, which holds the journal of engine v2 (#578), and
// the server has no control plane for Go workflows: every /v1/engine request answers
// 501 engine_unavailable. The coding agents section (internal/coding) has its own SQLite
// file next to it. With DATABASE_URL it is Postgres, which also serves the
// control plane of Go workflows and the engine retention timer.
func storeModule(cfg *config.Config) fx.Option {
	if cfg.Database.URL == "" {
		return fx.Options(sqlite.Module, supervisor.Module, coding.Module)
	}
	return fx.Options(pg.Module, enginecontrol.Module, maintenance.Module, api.EngineModule)
}

// dataLocation names the store that the server writes to, so that a user who forgot
// DATABASE_URL sees that the server runs on SQLite. It never shows the password.
func dataLocation(db config.DatabaseConfig) string {
	if db.URL == "" {
		return db.Path
	}
	pgCfg, err := pgconn.ParseConfig(db.URL)
	if err != nil {
		return "Postgres (DATABASE_URL)"
	}
	return fmt.Sprintf("Postgres database %s on %s:%d (DATABASE_URL)", pgCfg.Database, pgCfg.Host, pgCfg.Port)
}

// constructionErrorFilter drops Fx's reports of a failed constructor, invoke or
// start hook. fx.New or app.Start returns that error, and main prints it once. A
// failed rollback after a failed start still logs.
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
	case *fxevent.OnStartExecuted:
		if e.Err != nil {
			return
		}
	case *fxevent.RollingBack:
		return
	case *fxevent.Started:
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

// startHTTPServer starts the HTTP server with graceful shutdown. engine is nil on
// Postgres.
func startHTTPServer(
	lc fx.Lifecycle, cfg *config.Config, serve serveOptions, handler http.Handler, apiServer *api.Server,
	engine *supervisor.Supervisor,
) {
	server := &http.Server{
		Handler:      handler,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	lc.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			listener, err := listen(serve.out, &cfg.Server)
			if err != nil {
				return err
			}

			addr := listener.Addr().(*net.TCPAddr)
			url := serverURL(addr.IP.String(), strconv.Itoa(addr.Port))
			fmt.Fprintf(serve.out, "Continua is running at %s\n", url)
			fmt.Fprintln(serve.out, "Data: "+dataLocation(cfg.Database))
			go func() {
				if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
					slog.Error("http server stopped unexpectedly", "err", err)
				}
			}()
			if serve.openBrowser != nil {
				if err := serve.openBrowser(url); err != nil {
					slog.Warn("open_browser_failed", "url", url, "err", err)
				}
			}
			return nil
		},
		OnStop: func(ctx context.Context) error {
			fmt.Fprintln(serve.out, "Stopping HTTP server...")
			// The MCP sessions of the front record the ends of their calls in the engine.
			apiServer.StopMCPFront()
			if engine != nil {
				// Shutdown waits for every request, and an executor holds its
				// attachment open for its whole life.
				engine.Stop()
			}
			// An AI event stream lasts as long as its run.
			apiServer.StopAI()
			return server.Shutdown(ctx)
		},
	})
}

// portFallbacks is how many ports after the default port the server tries when the
// default port is in use.
const portFallbacks = 10

// listen binds the server's address. When PORT is not set and another program holds the
// default port, it binds the first free port of the next portFallbacks, and says so on
// out: the SDK sends to the default port unless CONTINUA_ENDPOINT names another. Any
// other listen error stops the start.
func listen(out io.Writer, server *config.ServerConfig) (net.Listener, error) {
	listener, err := net.Listen("tcp", server.Address())
	if err == nil {
		return listener, nil
	}
	if !portUnavailable(err) {
		return nil, err
	}
	if server.PortSet {
		return nil, fmt.Errorf("%w: set PORT to a free port, or unset it to take the first free port "+
			"from %d", err, config.DefaultPort)
	}
	for next := config.DefaultPort + 1; next <= config.DefaultPort+portFallbacks; next++ {
		nextPort := strconv.Itoa(next)
		listener, nextErr := net.Listen("tcp", net.JoinHostPort(server.Host, nextPort))
		if nextErr == nil {
			fmt.Fprintf(out, "Port %s is not available (%v), so Continua listens on port %s. Point the SDK "+
				"at it with CONTINUA_ENDPOINT=%s.\n", server.Port, listenCause(err), nextPort,
				serverURL(server.Host, nextPort))
			return listener, nil
		}
		if !portUnavailable(nextErr) {
			return nil, nextErr
		}
	}
	return nil, fmt.Errorf("%w, and ports %d to %d are not available either: set PORT to a free port",
		err, config.DefaultPort+1, config.DefaultPort+portFallbacks)
}

// listenCause returns the system's reason for a failed listen, such as "address already
// in use", or err itself when it holds none.
func listenCause(err error) error {
	var sysErr *os.SyscallError
	if errors.As(err, &sysErr) {
		return sysErr.Err
	}
	return err
}

// openBrowser opens url in the default browser. The browser opens after it returns.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// Ends when the opener exits, which it does once it has handed url to the browser.
	go func() {
		if err := cmd.Wait(); err != nil {
			slog.Warn("open_browser_failed", "url", url, "err", err)
		}
	}()
	return nil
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
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(cmd.OutOrStdout(), versionLine())
		},
	}
}

// versionLine is what continua version and continua --version print.
func versionLine() string {
	return fmt.Sprintf("continua %s (commit: %s, built: %s)", version, commit, date)
}
