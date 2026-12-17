package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
	"github.com/continua-ai/continua/internal/tools"
)

func toolsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tools",
		Short: "List and call the read tools that the AI features use",
		Long: `The tools are the API operations that the AI features call: each one reads traces,
spans, sessions or engine runs of one project. contracts/openapi/openapi.yaml marks them with
x-continua-tool, and make generate writes the registry from it.`,
	}
	cmd.AddCommand(toolsListCmd(), toolsCallCmd())
	return cmd
}

func toolsListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the tools",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tREAD-ONLY\tDESCRIPTION")
			for i := range tools.Registry {
				t := &tools.Registry[i]
				fmt.Fprintf(w, "%s\t%t\t%s\n", t.Name, t.ReadOnly, t.Description)
			}
			return w.Flush()
		},
	}
}

func toolsCallCmd() *cobra.Command {
	var args, project string
	cmd := &cobra.Command{
		Use:   "call <name>",
		Short: "Call a tool and print its result",
		Long: `Call a tool with its arguments, a JSON object, and print the result: the compact JSON
that a model gets, capped in size, with a url on each trace, span, session and engine
run, and ingested data marked untrusted. The call runs in this process on the API
router, with no server. Pipe the result to jq to read it.

call opens the database for reads only (the SQLite file in $CONTINUA_HOME, or
DATABASE_URL) and never migrates it, so it works while the server runs and while it
does not. The SQLite file must have the schema of this binary.`,
		Example: `  continua tools call list_traces --args '{"status": "failed"}'
  continua tools call get_trace --project demo --args '{"id": "<trace id>"}'`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, positional []string) error {
			return runToolCall(cmd.Context(), cmd.OutOrStdout(), positional[0], args, project)
		},
	}
	cmd.Flags().StringVar(&args, "args", "{}", "the tool's arguments, a JSON object")
	cmd.Flags().StringVar(&project, "project", middleware.DefaultProjectName, "the name of the project to read")
	return cmd
}

func runToolCall(ctx context.Context, out io.Writer, name, args, projectName string) (err error) {
	if err := applyLogLevel(slog.LevelWarn); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, project, closeStore, err := openProjectReadOnly(ctx, cfg, projectName)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeStore()) }()
	result, err := tools.NewDispatcher(readRouter(st)).Call(ctx, project.ID, name, json.RawMessage(args))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", result)
	return err
}

// readRouter returns the API on a store that openReadOnlyStore opened.
func readRouter(st store.Store) http.Handler {
	var runs *journal.Store
	if db, ok := st.(*sqlite.Store); ok {
		runs = journal.New(db)
	}
	return api.NewInProcessRouter(api.NewReadServer(st, runs), middleware.NewLocalProjectResolver(st))
}

// openProjectReadOnly opens the store that cfg picks with openReadOnlyStore and finds the
// project named name in it. closeStore releases the store.
func openProjectReadOnly(ctx context.Context, cfg *config.Config, name string) (
	st store.Store, project store.Project, closeStore func() error, err error,
) {
	if name, err = store.NormalizeProjectName(name); err != nil {
		return nil, store.Project{}, nil, err
	}
	if st, closeStore, err = openReadOnlyStore(ctx, cfg); err != nil {
		return nil, store.Project{}, nil, err
	}
	project, err = st.GetProjectByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		err = fmt.Errorf("no project is named %q", name)
	}
	if err != nil {
		return nil, store.Project{}, nil, errors.Join(err, closeStore())
	}
	return st, project, closeStore, nil
}
