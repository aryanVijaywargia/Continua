package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/journal"
	"github.com/continua-ai/continua/internal/mcpgw"
)

// The engine v2 prototype's commands (#579): `continua mcp wrap` and `continua run`.

func mcpCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "mcp", Short: "MCP gateway (engine v2 prototype)"}
	cmd.AddCommand(mcpWrapCmd())
	return cmd
}

func mcpWrapCmd() *cobra.Command {
	cfg := mcpgw.Config{}
	var server string
	cmd := &cobra.Command{
		Use:   "wrap --name S -- <command> [args...]",
		Short: "Run an MCP stdio server behind the Continua journal",
		Long: `Run the MCP server <command> as a child and proxy its stdio, journaling each
tools/call through the continua server. The run is --run-id, else CONTINUA_RUN_ID, else one
new run for this process. The shim fails closed when continua is not running.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cfg.Name == "" {
				return errors.New("--name is required")
			}
			cfg.Command = args
			if cfg.RunID == "" {
				cfg.RunID = os.Getenv("CONTINUA_RUN_ID")
			}
			cfg.Journal = &journal.Client{BaseURL: journalURL(server), HTTP: &http.Client{}}
			cfg.Crash = os.Getenv("CONTINUA_SHIM_CRASH")
			cfg.Stdin, cfg.Stdout, cfg.Stderr = os.Stdin, os.Stdout, os.Stderr
			return mcpgw.Run(cmd.Context(), cfg)
		},
	}
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVar(&cfg.Name, "name", "", "server name in call keys and policy")
	cmd.Flags().StringVar(&server, "server", "", "continua URL (default CONTINUA_URL, else http://127.0.0.1:$PORT or :8080)")
	cmd.Flags().StringVar(&cfg.RunID, "run-id", "", "run to journal into")
	cmd.Flags().DurationVar(&cfg.HoldFor, "hold-for", 50*time.Second, "how long a call waits on a gate before it asks the agent to repeat it")
	cmd.Flags().DurationVar(&cfg.ProgressEvery, "progress-every", 20*time.Second, "progress notification interval while a call waits")
	cmd.Flags().DurationVar(&cfg.ServerRetry, "server-retry", 10*time.Second, "how long a call waits for continua before failing closed")
	cmd.Flags().StringVar(&cfg.ProbePath, "probe", "", "append one JSON line per observation to this file (client matrix)")
	return cmd
}

func runCmd() *cobra.Command {
	var name, replay, server string
	cmd := &cobra.Command{
		Use:   "run [--name N] [--replay R] -- <command> [args...]",
		Short: "Run an agent command in a new Continua run (engine v2 prototype)",
		Long: `Create a run, or with --replay a replay run of R, and run <command> with
CONTINUA_RUN_ID set to it. Shims that inherit the environment journal into that run.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := &journal.Client{BaseURL: journalURL(server), HTTP: &http.Client{}}
			req := journal.CreateRunRequest{Name: name}
			if replay != "" {
				req.Mode, req.SourceRunID = "replay", replay
			}
			run, err := client.CreateRun(cmd.Context(), req)
			if err != nil {
				return fmt.Errorf("create the run: %w", err)
			}
			fmt.Fprintf(os.Stderr, "continua: run %s\n", run.ID)
			child := exec.CommandContext(cmd.Context(), args[0], args[1:]...)
			child.Env = append(os.Environ(), "CONTINUA_RUN_ID="+run.ID)
			child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
			return child.Run()
		},
	}
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVar(&name, "name", "run", "run name")
	cmd.Flags().StringVar(&replay, "replay", "", "replay this run: recorded results return, writes never go upstream without a decision")
	cmd.Flags().StringVar(&server, "server", "", "continua URL")
	return cmd
}

func journalURL(flag string) string {
	if flag != "" {
		return flag
	}
	if u := os.Getenv("CONTINUA_URL"); u != "" {
		return u
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	return "http://127.0.0.1:" + port
}
