package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/engine/upstreams"
)

// The commands of the MCP servers that the HTTP front of the server reaches (#585).

func mcpAddCmd() *cobra.Command {
	var address string
	var headers []string
	cmd := &cobra.Command{
		Use:   "add NAME --url URL [--header 'NAME: VALUE']...",
		Short: "Add an MCP server that agents reach through Continua over HTTP",
		Long: `Add a Streamable HTTP MCP server. An agent then connects to Continua in place of the
server, at http://<continua>/mcp/NAME, and Continua records each tool call before it goes to
the server:

  continua mcp add docs --url https://mcp.example.com/mcp --header 'Authorization: Bearer ${DOCS_TOKEN}'

Write a secret as ${VAR}: Continua stores the name of the variable, and the server reads its
value from its own environment when a session opens. A header without a variable is stored
as it is, in a file that only its owner can read. "continua mcp list" shows only the names
of the headers.

At /mcp/r/RUN_KEY/NAME, all the sessions of the agent are one run with this key. A call
that the agent made before, and that ran, does not run again for an agent that starts again:
it gets the result. On MCP 2026-07-28 that holds only after 10 minutes without a request,
because the agent has no session: an agent that starts again sooner is the same agent to
Continua, and its calls run again.

The servers are in mcp-servers.json in CONTINUA_HOME. The front works only on SQLite: with
DATABASE_URL this command refuses.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			registry, cfg, err := mcpServers()
			if err != nil {
				return err
			}
			s := upstreams.Server{Name: args[0], URL: address, Headers: headers}
			if err := registry.Add(&s); err != nil {
				if errors.Is(err, upstreams.ErrExists) {
					return fmt.Errorf("%s: %w. Remove it first with continua mcp remove %s", s.Name, err, s.Name)
				}
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added %s. Give the agent this URL: http://localhost:%s/mcp/%s\n",
				s.Name, cfg.Server.Port, s.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&address, "url", "", "URL of the Streamable HTTP endpoint of the MCP server (required)")
	cmd.Flags().StringArrayVar(&headers, "header", nil, "header 'NAME: VALUE' of each request to the server, also more than one")
	_ = cmd.MarkFlagRequired("url")
	return cmd
}

func mcpListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the MCP servers that agents reach through Continua over HTTP",
		Long: `List the MCP servers of "continua mcp add": the name, the scheme and host of the URL,
and the names of the headers. It never shows a value of a header, or the path of a URL.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			registry, _, err := mcpServers()
			if err != nil {
				return err
			}
			servers, err := registry.List()
			if err != nil {
				return err
			}
			return printMCPServers(cmd.OutOrStdout(), servers, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func mcpRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove NAME",
		Short: "Remove an MCP server of continua mcp add",
		Long:  `Remove an MCP server. A session that is open keeps the server until it ends.`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			registry, _, err := mcpServers()
			if err != nil {
				return err
			}
			if err := registry.Remove(args[0]); err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s.\n", args[0])
			return nil
		},
	}
}

// mcpServers returns the file of the MCP servers of the front, and the configuration.
func mcpServers() (*upstreams.Registry, *config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	path := cfg.Database.MCPServersFile()
	if path == "" {
		return nil, nil, errors.New("the MCP servers of the HTTP front are for the SQLite store, and DATABASE_URL is set: " +
			"unset DATABASE_URL to use the file in CONTINUA_HOME")
	}
	return upstreams.New(path), cfg, nil
}

// shownServer is what list shows of a server.
type shownServer struct {
	Name    string   `json:"name"`
	URL     string   `json:"url"`
	Headers []string `json:"headers"`
}

func printMCPServers(out io.Writer, servers []upstreams.Server, asJSON bool) error {
	shown := make([]shownServer, 0, len(servers))
	for i := range servers {
		shown = append(shown, shownServer{Name: servers[i].Name, URL: servers[i].ShownURL(), Headers: servers[i].HeaderNames()})
	}
	if asJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(map[string]any{"servers": shown})
	}
	if len(shown) == 0 {
		_, err := fmt.Fprintln(out, "No MCP servers. Add one with continua mcp add NAME --url URL.")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tURL\tHEADERS")
	for _, s := range shown {
		fmt.Fprintf(w, "%s\t%s\t%s\n", s.Name, s.URL, strings.Join(s.Headers, ", "))
	}
	return w.Flush()
}
