package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/mcpserver"
)

// mcpServeFlags are the flags of continua mcp serve.
type mcpServeFlags struct {
	project    string
	consoleURL string
	noPayloads bool
}

func mcpServeCmd() *cobra.Command {
	var flags mcpServeFlags
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve the traces of a project to a coding agent over MCP (preview)",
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
runs and while it does not, and refuses a SQLite file with another schema version.`,
		// Hidden until the AI features pass their release gate (#625).
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMCPServe(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), &flags)
		},
	}
	cmd.Flags().StringVar(&flags.project, "project", middleware.DefaultProjectName, "the name of the project to read")
	cmd.Flags().StringVar(&flags.consoleURL, "console-url", "",
		"the `URL` that links in the results start with (default: from HOST and PORT, http://127.0.0.1:8080)")
	cmd.Flags().BoolVar(&flags.noPayloads, "no-payloads", false, "never return the text of prompts, outputs, metadata and events")
	return cmd
}

// runMCPServe serves one client on in and out until in ends. Only protocol messages go to
// out.
func runMCPServe(ctx context.Context, in io.Reader, out io.Writer, flags *mcpServeFlags) error {
	if err := applyLogLevel(slog.LevelWarn); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if !cfg.AI.Enabled {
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

	// An agent keeps its MCP servers running for days. A database that stays open would
	// block continua reset, and a newer continua could migrate it under this process. So
	// each call opens it, which also checks its schema version.
	open := func(ctx context.Context) (mcpserver.Source, func() error, error) {
		st, project, closeStore, err := openProjectReadOnly(ctx, cfg, flags.project)
		if err != nil {
			return mcpserver.Source{}, nil, err
		}
		redact, err := ai.NewService(st, &cfg.AI).Redacts(ctx, project.ID)
		if err != nil {
			return mcpserver.Source{}, nil, errors.Join(err, closeStore())
		}
		router := api.NewInProcessRouter(api.NewServer(st, nil), middleware.NewLocalProjectResolver(st))
		return mcpserver.Source{Router: router, ProjectID: project.ID, Redact: redact}, closeStore, nil
	}
	// A wrong project or database fails the start, where the user sees it.
	_, closeStore, err := open(ctx)
	if err != nil {
		return err
	}
	if err := closeStore(); err != nil {
		return err
	}

	server, err := mcpserver.New(&mcpserver.Options{
		Open: open, ConsoleURL: consoleURL, NoPayloads: flags.noPayloads, Version: version,
	})
	if err != nil {
		return err
	}
	return server.Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopWriteCloser{out}})
}

// nopWriteCloser keeps standard output open when the MCP session ends.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
