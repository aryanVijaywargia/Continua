package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/mcpserver"
)

// mcpServeFlags are the flags of continua mcp serve.
type mcpServeFlags struct {
	tools      string
	project    string
	consoleURL string
	noPayloads bool
}

func mcpServeCmd() *cobra.Command {
	var flags mcpServeFlags
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve traces or past agent sessions to a coding agent over MCP (preview)",
		Long: `Run an MCP server on standard input and output. It gives a coding agent the tools that
continua tools list shows, for one project, and changes nothing. Put the command in the
MCP configuration of the agent, which starts it. It is a preview: it runs only with
CONTINUA_AI_PREVIEW=1 in its environment, and never with CONTINUA_AI_DISABLED=1.

A result holds names, status, timings, tokens, cost, ids and links. The agent gets the
text of prompts, outputs, metadata and events when it sets include_payload on a call;
--no-payloads removes that argument and the text. The server redacts secrets and
personal data when the project's setting says so, which is the default.

Each call opens the database for reads only (the SQLite file in $CONTINUA_HOME, or
DATABASE_URL) and closes it. The server never migrates it, works while continua serve
runs and while it does not, and refuses a SQLite file with another schema version.

With --tools coding, the tools answer about the past sessions of the coding agents instead:
how a command went, what goes wrong, which skills are used. They read only the project of the
folder in which the agent runs, from coding.db in $CONTINUA_HOME, which has the sessions that
the user lets Continua read. For a project without that permission, coding_checkup lets the
agent ask the user, and reads its sessions after a yes. coding_clean_up changes the settings of
the agents, and only after the user said yes to its question. coding_skill_test saves the test of
a skill beside coding.db and tries its checks. Only the user starts its runs. These tools need no CONTINUA_AI_PREVIEW, and stop with CONTINUA_AI_DISABLED=1. --tools all serves both.`,
		// Hidden until the AI features pass their release gate (#625).
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMCPServe(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), &flags)
		},
	}
	cmd.Flags().StringVar(&flags.tools, "tools", mcpTraces, "the tools to serve: traces, coding (past sessions of coding agents) or all")
	cmd.Flags().StringVar(&flags.project, "project", middleware.DefaultProjectName, "the name of the project to read")
	cmd.Flags().StringVar(&flags.consoleURL, "console-url", "",
		"the `URL` that links in the results start with (default: from HOST and PORT, http://127.0.0.1:8080)")
	cmd.Flags().BoolVar(&flags.noPayloads, "no-payloads", false, "never return the text of prompts, outputs, metadata and events (only with --tools traces)")
	return cmd
}

// The values of --tools.
const (
	mcpTraces = "traces"
	mcpCoding = "coding"
	mcpAll    = "all"
)

// runMCPServe serves one client on in and out until in ends. Only protocol messages go to
// out.
func runMCPServe(ctx context.Context, in io.Reader, out io.Writer, flags *mcpServeFlags) error {
	if err := applyLogLevel(slog.LevelWarn); err != nil {
		return err
	}
	if !slices.Contains([]string{mcpTraces, mcpCoding, mcpAll}, flags.tools) {
		return fmt.Errorf("--tools %q must be traces, coding or all", flags.tools)
	}
	if flags.noPayloads && flags.tools != mcpTraces {
		return errors.New("--no-payloads is only for --tools traces: the tools about coding agents answer with commands and quotes from sessions")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if flags.tools != mcpCoding && !cfg.AI.Enabled {
		return errors.New("continua mcp serve is a preview: set CONTINUA_AI_PREVIEW=1 to use it, and do not set CONTINUA_AI_DISABLED")
	}
	consoleURL := serverURL(cfg.Server.Host, cfg.Server.Port)
	if flags.consoleURL != "" {
		u, err := url.Parse(flags.consoleURL)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || strings.ContainsAny(flags.consoleURL, "?#") {
			return fmt.Errorf("--console-url %q must be an http:// or https:// URL without a query or a fragment", flags.consoleURL)
		}
		consoleURL = strings.TrimSuffix(flags.consoleURL, "/")
	}
	opts := &mcpserver.Options{ConsoleURL: consoleURL, NoPayloads: flags.noPayloads, Version: version}
	if flags.tools != mcpTraces {
		if cfg.AI.Disabled {
			return errors.New("CONTINUA_AI_DISABLED is set, so no agent gets an answer from Continua")
		}
		if opts.Coding, err = codingSource(cfg); err != nil {
			return err
		}
	}
	if flags.tools != mcpCoding {
		if opts.Open, err = traceSource(ctx, cfg, flags.project); err != nil {
			return err
		}
	}
	server, err := mcpserver.New(opts)
	if err != nil {
		return err
	}
	return server.Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopWriteCloser{out}})
}

// codingSource returns the sessions of the coding agents, for the folder in which the agent runs.
// A missing file is no error: the tools say what the user can do.
func codingSource(cfg *config.Config) (*mcpserver.Coding, error) {
	path := cfg.Database.CodingFile()
	if path == "" {
		return nil, errors.New("the tools about coding agents need the SQLite store: unset DATABASE_URL")
	}
	// Claude Code names the folder of the project. Others start their servers in it.
	folder := os.Getenv("CLAUDE_PROJECT_DIR")
	if folder == "" {
		var err error
		if folder, err = os.Getwd(); err != nil {
			return nil, fmt.Errorf("find the folder of the project: %w", err)
		}
	}
	places, err := agentsetup.DefaultPlaces()
	if err != nil {
		return nil, err
	}
	return &mcpserver.Coding{Path: path, Folder: folder, Histories: coding.LocalHistories(), Places: places}, nil
}

// traceSource opens the traces of a project for one call.
func traceSource(ctx context.Context, cfg *config.Config, name string) (
	func(ctx context.Context) (mcpserver.Source, func() error, error), error,
) {
	// An agent keeps its MCP servers running for days. A database that stays open would
	// block continua reset, and a newer continua could migrate it under this process. So
	// each call opens it, which also checks its schema version.
	open := func(ctx context.Context) (mcpserver.Source, func() error, error) {
		st, project, closeStore, err := openProjectReadOnly(ctx, cfg, name)
		if err != nil {
			return mcpserver.Source{}, nil, err
		}
		redact, err := ai.NewService(st, &cfg.AI).Redacts(ctx, project.ID)
		if err != nil {
			return mcpserver.Source{}, nil, errors.Join(err, closeStore())
		}
		return mcpserver.Source{Router: readRouter(st), ProjectID: project.ID, Redact: redact}, closeStore, nil
	}
	// A wrong project or database fails the start, where the user sees it.
	_, closeStore, err := open(ctx)
	if err != nil {
		return nil, err
	}
	return open, closeStore()
}

// nopWriteCloser keeps standard output open when the MCP session ends.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
