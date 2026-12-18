package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"golang.org/x/net/http/httpguts"

	"github.com/continua-ai/continua/internal/engine/shim"
)

// mcpCmd is the parent of the MCP commands: serve is the MCP server for the traces (#619),
// and wrap records the calls of an agent to its own MCP servers. It has no Run, so help
// lists it while a subcommand is not hidden.
func mcpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Connect coding agents to Continua over MCP",
	}
	cmd.AddCommand(mcpServeCmd(), mcpWrapCmd())
	return cmd
}

func mcpWrapCmd() *cobra.Command {
	var name, address string
	var headers []string
	var failOpen bool
	var beginWait time.Duration
	cmd := &cobra.Command{
		Use:   "wrap --name NAME (-- COMMAND [ARG...] | --url URL)",
		Short: "Run an MCP server and record each tool call",
		Long: `Run an MCP server for an agent, and record each tool call in Continua before it runs.
Put this command in the MCP configuration of the agent, in place of the server:

  continua mcp wrap --name files -- npx -y @modelcontextprotocol/server-filesystem .
  continua mcp wrap --name docs --url https://mcp.example.com/mcp --header 'Authorization: Bearer ${DOCS_TOKEN}'

Every message passes through as it is. The server runs with the environment of the agent.
Continua stores no value of the environment or of a header. Of the command it stores the
program, the names of the flags and plain words, and [HIDDEN] in place of the rest.

Without a running Continua server, a tool call fails and does not run. With --fail-open
it runs, and Continua does not have it. This is only for a server that is not there: a
call that Continua refuses, or does not answer, still fails.

Environment:
  CONTINUA_ENDPOINT    URL of the Continua server (default http://localhost:8080)
  CONTINUA_PROJECT     Project of the runs (default: the project "default")
  CONTINUA_AUTH_TOKEN  Token of a Continua server that needs one
  CONTINUA_RUN_ID      Run of the calls; "continua run" sets it

Without CONTINUA_RUN_ID the calls join the run of a "continua run" that started the agent.
Without one, each start of this command is a new run, and so is the first call after 10
minutes without a call. The trace context of a call can name another run.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, argv []string) error {
			cfg, err := wrapConfig(name, address, headers, argv)
			if err != nil {
				return err
			}
			cfg.FailOpen, cfg.BeginWait = failOpen, beginWait
			// Without a handler for SIGPIPE, the first write after the death of the agent
			// would end the shim before it recorded the results of the calls in flight.
			signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
			signalled, killed, stop := twoSignals(cmd.Context())
			defer stop()
			code, err := shim.Run(signalled, killed, cfg)
			if err == nil && code != 0 {
				err = exitError(code)
			}
			return err
		},
	}
	flags := cmd.Flags()
	// The flags after the command of the server are for the server, also without a "--".
	flags.SetInterspersed(false)
	flags.StringVar(&name, "name", "", "name of the MCP server in Continua (required)")
	flags.StringVar(&address, "url", "", "URL of a Streamable HTTP server, in place of a command")
	flags.StringArrayVar(&headers, "header", nil,
		"header `'NAME: VALUE'` for the --url server; ${VAR} is the value of an environment variable (repeatable)")
	flags.BoolVar(&failOpen, "fail-open", false, "run tool calls while no Continua server is there to record them")
	flags.DurationVar(&beginWait, "begin-wait", 0, "how long a tool call waits for Continua")
	_ = flags.MarkHidden("begin-wait") // for the tests
	return cmd
}

// twoSignals returns a context that ends at the first signal to end, and one that ends at
// the second.
func twoSignals(ctx context.Context) (first, second context.Context, stop func()) {
	ending := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) { // nohup ignores it
		ending = append(ending, syscall.SIGHUP)
	}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, ending...)
	first, endFirst := context.WithCancel(ctx)
	second, endSecond := context.WithCancel(ctx)
	go func() {
		for _, end := range []func(){endFirst, endSecond} {
			select {
			case <-signals:
				end()
			case <-second.Done():
			}
		}
	}()
	return first, second, func() {
		signal.Stop(signals)
		endFirst()
		endSecond()
	}
}

// wrapConfig reads the arguments and the environment of `continua mcp wrap`.
func wrapConfig(name, address string, headers, argv []string) (*shim.Config, error) {
	switch {
	case strings.TrimSpace(name) == "":
		return nil, errors.New("--name is required: the name of the MCP server in Continua")
	case address == "" && len(argv) == 0:
		return nil, errors.New("give the command of the MCP server after --, or its --url")
	case address != "" && len(argv) > 0:
		return nil, errors.New("give the command of the MCP server or its --url, not both")
	case address == "" && len(headers) > 0:
		return nil, errors.New("--header goes with --url")
	}
	cfg := &shim.Config{
		Server: name, Argv: argv, URL: address, Header: http.Header{},
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
	}
	var err error
	if cfg.Continua, err = continuaServer(); err != nil {
		return nil, err
	}
	if address != "" && !isHTTP(address) {
		return nil, errors.New("--url is not an http:// or https:// URL")
	}
	for _, header := range headers {
		key, value, found := strings.Cut(header, ":")
		if key = strings.TrimSpace(key); !found || key == "" {
			return nil, errors.New("--header has the form 'NAME: VALUE'")
		}
		var missing string
		value = os.Expand(value, func(variable string) string {
			text, set := os.LookupEnv(variable)
			if !set {
				missing = variable
			}
			return text
		})
		if missing != "" {
			return nil, fmt.Errorf("--header %s: the environment variable %s is not set", key, missing)
		}
		value = strings.TrimSpace(value)
		if !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(value) {
			return nil, fmt.Errorf("--header %q: HTTP does not allow this name, or a character of the value", key)
		}
		cfg.Header.Add(key, value)
	}
	if id := os.Getenv(shim.RunIDVariable); id != "" {
		run, err := uuid.Parse(id)
		if err != nil {
			return nil, fmt.Errorf("%s is not the id of a run: %w", shim.RunIDVariable, err)
		}
		cfg.RunID = &run
	}
	return cfg, nil
}

// continuaServer reads the settings of the server from the environment.
func continuaServer() (shim.Continua, error) {
	to := shim.Continua{
		Endpoint: os.Getenv("CONTINUA_ENDPOINT"), Project: os.Getenv("CONTINUA_PROJECT"), AuthToken: os.Getenv("CONTINUA_AUTH_TOKEN"),
	}
	if to.Endpoint == "" {
		to.Endpoint = "http://localhost:8080"
	}
	if !isHTTP(to.Endpoint) {
		return shim.Continua{}, errors.New("CONTINUA_ENDPOINT is not an http:// or https:// URL")
	}
	for _, setting := range [][2]string{{"CONTINUA_AUTH_TOKEN", to.AuthToken}, {"CONTINUA_PROJECT", to.Project}} {
		if !httpguts.ValidHeaderFieldValue(setting[1]) {
			return shim.Continua{}, fmt.Errorf("%s has a character that an HTTP header does not allow", setting[0])
		}
	}
	return to, nil
}

func isHTTP(address string) bool {
	u, err := url.Parse(address)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// exitError ends the process with this code and without a message.
type exitError int

func (e exitError) Error() string {
	return fmt.Sprintf("exit status %d", int(e))
}
