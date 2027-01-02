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
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"go.uber.org/dig"
	"go.uber.org/fx"
	"go.uber.org/fx/fxevent"

	"github.com/aryanvijaywargia/continua/internal/api"
	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	"github.com/aryanvijaywargia/continua/internal/ingest"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// The release build and the Makefile set these with -X.
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

// go install and a plain go build set no -X flags, but Go writes the version of the module
// into the binary, and go build also the commit.
func init() {
	if info, ok := debug.ReadBuildInfo(); ok && version == "dev" {
		version, commit, date = moduleBuild(info, version, commit, date)
	}
}

// moduleBuild returns the version, commit and date that Go recorded in a build, and the given
// ones where it recorded none.
func moduleBuild(info *debug.BuildInfo, version, commit, date string) (moduleVersion, revision, builtAt string) {
	if v := info.Main.Version; v != "" && v != "(devel)" {
		version = strings.TrimPrefix(v, "v")
	}
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			commit = setting.Value
		case "vcs.time":
			date = setting.Value
		}
	}
	return version, commit, date
}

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
	rootCmd.AddCommand(resetCmd())
	rootCmd.AddCommand(runCmd())
	rootCmd.AddCommand(toolsCmd())
	rootCmd.AddCommand(versionCmd())
	return rootCmd
}

// serveFlags are the flags of serve, which continua with no subcommand takes too.
type serveFlags struct {
	open         bool
	repairTotals bool
}

func (f *serveFlags) add(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.open, "open", false, "open the console in the default browser once the server listens")
	// Maintenance only: for a data file whose spans a program other than continua changed.
	cmd.Flags().BoolVar(&f.repairTotals, "repair-totals", false, "recompute the totals of every trace from its spans (SQLite)")
	_ = cmd.Flags().MarkHidden("repair-totals")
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
			serve := serveOptions{out: cmd.OutOrStdout(), repairTotals: flags.repairTotals}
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
	// repairTotals recomputes the totals of every trace (--repair-totals).
	repairTotals bool
}

// storageHelp says where the server stores its data, and the address settings.
const storageHelp = `Storage:
  SQLite at $CONTINUA_HOME/continua.db (CONTINUA_HOME defaults to ~/.continua). It
  holds the engine journal too.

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
	repair := fx.Options()
	if serve.repairTotals {
		repair = fx.Invoke(repairTotals)
	}

	return fx.New(
		logger,
		fx.Supply(cfg, serve, api.BuildVersion(version)),

		// Provide the platform store and the engine, whose journal is in the same file
		sqlite.Module,
		supervisor.Module,

		// Provide ingest service
		ingest.Module,

		// Provide API handlers
		api.Module,

		repair,

		// Start HTTP server
		fx.Invoke(startHTTPServer),

		fx.Options(opts...),
	)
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

// startHTTPServer starts the HTTP server with graceful shutdown.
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
			fmt.Fprintln(serve.out, "Data: "+cfg.Database.Path)
			if cfg.Database.UnusedURL {
				fmt.Fprintln(serve.out, "DATABASE_URL is set, but Continua no longer uses Postgres. Traces that an earlier "+
					"version stored there stay there, and v0.2.0 is the last release that reads them.")
			}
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
			// Shutdown waits for every request, and an executor holds its attachment open
			// for its whole life.
			engine.Stop()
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
