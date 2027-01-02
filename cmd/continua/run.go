package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/aryanvijaywargia/continua/internal/engine/shim"
)

// The exit codes of a command that did not start, as a shell gives them.
const (
	exitNotExecutable = 126
	exitNotFound      = 127
)

func runCmd() *cobra.Command {
	var name, fork string
	var through int64
	cmd := &cobra.Command{
		Use:   "run [--name NAME | --fork RUN [--through N]] -- COMMAND [ARG...]",
		Short: "Run an agent and record its tool calls as one run",
		Long: `Run a command, such as an agent, as one run in Continua:

  continua run -- claude
  continua run --name nightly -- python agent.py

The MCP servers that the agent starts with "continua mcp wrap" record their tool calls in
this run. They find it by CONTINUA_RUN_ID, which this command sets, or by the processes that
started them, when the agent does not pass its environment to them.

The command keeps the terminal, its input and output, its signals and its exit code. The run
is completed when the command exits with 0, cancelled when a signal such as Ctrl-C ends it,
and failed otherwise. A "continua run" in the command starts a run of its own.

Continua stores the program, the names of the flags and plain words of the command, and
[HIDDEN] in place of the rest. Without a running Continua server the command still runs, and
this command says that the run is not recorded.

With --fork, the command runs on a fork of the run RUN: a new run whose calls get the
recorded results of RUN through step N (all of them without --through), and then run live.
A write that differs from the recording waits for a decision in Continua. RUN can also be a
fork that the console armed, with the command that the console shows. Without a running
Continua server, or with no such run, the command does not start.

  continua run --fork 0193f6c2-7d1e-7c4a-9f0e-3b5d1a2c4e6f --through 12 -- claude

Environment:
  CONTINUA_ENDPOINT    URL of the Continua server (default http://localhost:8080)
  CONTINUA_PROJECT     Project of the run (default: the project "default")
  CONTINUA_AUTH_TOKEN  Token of a Continua server that needs one`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, argv []string) error {
			server, err := continuaServer()
			if err != nil {
				return err
			}
			cfg := &shim.LaunchConfig{
				Name: name, Argv: argv, Continua: server, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
			}
			if cfg.Fork, cfg.Through, err = forkFlags(cmd, fork, through); err != nil {
				return err
			}
			code, err := shim.Launch(cfg)
			switch {
			case errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
				code = exitNotFound
			case errors.Is(err, fs.ErrPermission):
				code = exitNotExecutable
			case err != nil:
				return err
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "continua run: %v\n", err)
			}
			if code != 0 {
				return exitError(code)
			}
			return nil
		},
	}
	// The flags after the command are for the command, also without a "--".
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVar(&name, "name", "", "name of the run in Continua (default: the name of the program)")
	cmd.Flags().StringVar(&fork, "fork", "", "run the command on a fork of this run")
	cmd.Flags().Int64Var(&through, "through", 0, "with --fork, the last step to replay (default: all of them)")
	cmd.MarkFlagsMutuallyExclusive("name", "fork")
	return cmd
}

// forkFlags returns the run to fork and the last step to replay, or nil without --fork.
func forkFlags(cmd *cobra.Command, fork string, through int64) (*uuid.UUID, *int64, error) {
	if fork == "" {
		if cmd.Flags().Changed("through") {
			return nil, nil, errors.New("--through needs --fork")
		}
		return nil, nil, nil
	}
	id, err := uuid.Parse(fork)
	if err != nil {
		return nil, nil, fmt.Errorf("--fork needs the id of a run: %w", err)
	}
	if !cmd.Flags().Changed("through") {
		return &id, nil, nil
	}
	if through < 0 {
		return nil, nil, errors.New("--through cannot be negative")
	}
	return &id, &through, nil
}
