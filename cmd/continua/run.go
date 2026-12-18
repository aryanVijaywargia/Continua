package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/engine/shim"
)

// The exit codes of a command that did not start, as a shell gives them.
const (
	exitNotExecutable = 126
	exitNotFound      = 127
)

func runCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "run [--name NAME] -- COMMAND [ARG...]",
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

Environment:
  CONTINUA_ENDPOINT    URL of the Continua server (default http://localhost:8080)
  CONTINUA_PROJECT     Project of the run (default: the project "default")
  CONTINUA_AUTH_TOKEN  Token of a Continua server that needs one`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, argv []string) error {
			server, err := continuaServer()
			if err != nil {
				return err
			}
			code, err := shim.Launch(&shim.LaunchConfig{
				Name: name, Argv: argv, Continua: server, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
			})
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
	return cmd
}
