package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
	"github.com/aryanvijaywargia/continua/internal/engine/shim"
)

const (
	// undoPoll is the time between two looks at the plan.
	undoPoll = 200 * time.Millisecond
	// undoMatchWait is how long the server can take to see an MCP server that this command
	// started as one that can run the compensation.
	undoMatchWait = 5 * time.Second
)

func engineUndoCmd() *cobra.Command {
	var run, project, name, address string
	var headers []string
	var yes bool
	cmd := &cobra.Command{
		Use:   "undo --run RUN [--yes] [--name NAME (-- COMMAND [ARG...] | --url URL)]",
		Short: "Run the undo of a run that waits for an MCP server",
		Long: `Run the compensations that wait in the undo of a run:

  continua engine undo --run 0193f6c2-7d1e-7c4a-9f0e-3b5d1a2c4e6f

Start the undo in the console first. Each compensation is a call of an MCP server that the run
used. An agent that still runs with that server makes these calls by itself. Without one, this
command starts the server as the run had it, in the same directory and with your environment,
makes the calls, and ends the server. It shows each command first and asks. It ends when the
undo ends, or when an item needs you.

Continua stores [HIDDEN] in place of what can be a secret in a command, and only the host of a
URL. A server of "continua mcp add" is found by its name. For any other one, give the exact
command or URL of the run:

  continua engine undo --run RUN --name github -- npx -y github-mcp --token "$TOKEN"
  continua engine undo --run RUN --name docs --url https://mcp.example.com/mcp --header 'Authorization: Bearer ${DOCS_TOKEN}'

Continua compares it with the one of the run, and gives no call to another one.

` + engineEnvironment + `
  CONTINUA_PROJECT     Project of the run, without --project (default: the project "default")`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, argv []string) error {
			id, err := uuid.Parse(run)
			if err != nil {
				return fmt.Errorf("--run needs the id of a run: %w", err)
			}
			u := &undoRun{
				id: id, yes: yes, in: bufio.NewReader(cmd.InOrStdin()), out: cmd.OutOrStdout(),
				started: map[string]*shim.Compensator{}, states: map[int64]contract.UndoItemState{},
			}
			if u.server, err = continuaServer(); err != nil {
				return err
			}
			if project != "" {
				u.server.Project = project
			}
			if name != "" || address != "" || len(argv) > 0 {
				if u.given, err = wrapConfig(name, address, headers, argv); err != nil {
					return err
				}
			}
			signalled, killed, stop := twoSignals(cmd.Context())
			defer stop()
			return u.run(signalled, killed)
		},
	}
	flags := cmd.Flags()
	flags.SetInterspersed(false)
	flags.StringVar(&run, "run", "", "the run to undo (required)")
	flags.StringVar(&project, "project", "", "project of the run (default: CONTINUA_PROJECT)")
	flags.BoolVarP(&yes, "yes", "y", false, "start the recorded commands without asking")
	flags.StringVar(&name, "name", "", "name of the MCP server that you give the command or the URL of")
	flags.StringVar(&address, "url", "", "URL of that MCP server")
	flags.StringArrayVar(&headers, "header", nil, "header `'NAME: VALUE'` for the --url server, as for continua mcp wrap (repeatable)")
	_ = cmd.MarkFlagRequired("run")
	return cmd
}

// undoRun is one run of the command.
type undoRun struct {
	server shim.Continua
	id     uuid.UUID
	// given is the MCP server that the user gave, or nil.
	given *shim.Config
	yes   bool
	in    *bufio.Reader
	out   io.Writer
	// page is the address of the run in the console.
	page string
	// started has the MCP servers that this command started, by the executor of the run that had
	// the same one.
	started map[string]*shim.Compensator
	// states has what the command printed of each item.
	states map[int64]contract.UndoItemState
}

func (u *undoRun) run(signalled, killed context.Context) error {
	var run contract.Run
	if err := u.server.Do(signalled, http.MethodGet, "/v1/runs/"+u.id.String()+"?include_values=false", nil, &run); err != nil {
		if u.server.Project == "" {
			return fmt.Errorf("%w (for a run of another project than \"default\", give --project)", err)
		}
		return err
	}
	u.page = strings.TrimRight(u.server.Endpoint, "/") + "/engine/runs?" +
		url.Values{"project_id": {run.ProjectId.String()}, "run": {u.id.String()}}.Encode()
	defer func() {
		if signalled.Err() != nil && killed.Err() == nil && len(u.started) > 0 {
			fmt.Fprintln(u.out, "Waiting for the call in flight. Ctrl-C again ends it.")
		}
		for _, server := range u.started {
			server.Close(killed)
		}
	}()
	plan, err := u.plan(signalled)
	if err != nil {
		return err
	}
	if len(plan.Items) == 0 {
		return fmt.Errorf("nobody asked to undo a step of this run. Choose the steps in the console first: %s", u.page)
	}
	if u.given != nil && !slices.ContainsFunc(plan.Items, func(i contract.UndoPlanItem) bool { return undoServer(&i) == u.given.Server }) {
		return fmt.Errorf("no step of this undo needs the MCP server %q", u.given.Server)
	}
	for {
		u.report(plan)
		next, err := u.next(plan)
		if err != nil || next == nil {
			return err
		}
		if next.State == contract.UndoItemStateQueued && !live(next) {
			if err := u.start(signalled, next); err != nil {
				return err
			}
		}
		if plan, err = u.await(signalled, next); err != nil {
			return err
		}
	}
}

func (u *undoRun) plan(ctx context.Context) (*contract.UndoPlan, error) {
	var plan contract.UndoPlan
	if err := u.server.Do(ctx, http.MethodGet, "/v1/runs/"+u.id.String()+"/undo", nil, &plan); err != nil {
		if ctx.Err() != nil {
			return nil, errInterrupted
		}
		return nil, err
	}
	return &plan, nil
}

var errInterrupted = errors.New("interrupted. Run the same command again to go on")

// next returns the first item of the plan that is not done, or nil when there is none. An item that
// waits for the user is an error.
func (u *undoRun) next(plan *contract.UndoPlan) (*contract.UndoPlanItem, error) {
	for i := range plan.Items {
		item := &plan.Items[i]
		switch {
		case item.BlocksPlan != nil && *item.BlocksPlan:
			return nil, u.needsUser(item)
		case item.State == contract.UndoItemStateQueued || item.State == contract.UndoItemStateRunning:
			return item, nil
		}
	}
	fmt.Fprintln(u.out, "The undo has ended.")
	return nil, nil
}

func (u *undoRun) needsUser(item *contract.UndoPlanItem) error {
	what := map[contract.UndoItemState]string{
		contract.UndoItemStateFailed:  "the undo failed. Retry it, undo the step yourself, or skip it",
		contract.UndoItemStateManual:  "you have to undo it yourself, and say so",
		contract.UndoItemStateInDoubt: "nobody knows whether the call ran. Check it, and decide",
	}[item.State]
	if what == "" {
		what = "it needs your decision"
	}
	if item.Instruction != nil {
		what += ": " + *item.Instruction
	}
	if item.Reason != nil && item.State != contract.UndoItemStateManual {
		what += " (" + *item.Reason + ")"
	}
	return fmt.Errorf("the undo stopped at step %d, %s: %s.\nGo on in the console: %s",
		item.Seq, stepName(item), strings.TrimSuffix(what, "."), u.page)
}

// report prints the items whose state changed.
func (u *undoRun) report(plan *contract.UndoPlan) {
	for i := range plan.Items {
		item := &plan.Items[i]
		if u.states[item.Seq] == item.State {
			continue
		}
		u.states[item.Seq] = item.State
		fmt.Fprintf(u.out, "step %d %s: %s\n", item.Seq, stepName(item), strings.ReplaceAll(string(item.State), "_", " "))
	}
}

func stepName(item *contract.UndoPlanItem) string {
	name := "a step"
	switch {
	case item.StepName != nil:
		name = *item.StepName
	case item.Tool != nil && item.Server != nil:
		name = *item.Server + "/" + *item.Tool
	}
	return name
}

// undoServer is the MCP server of the compensation of the item, or "".
func undoServer(item *contract.UndoPlanItem) string {
	if item.UndoSpec == nil || item.UndoSpec.Server == nil {
		return ""
	}
	return *item.UndoSpec.Server
}

func live(item *contract.UndoPlanItem) bool {
	return item.ExecutorLive != nil && *item.ExecutorLive
}

// await waits until the item changes, and returns the plan then.
func (u *undoRun) await(ctx context.Context, item *contract.UndoPlanItem) (*contract.UndoPlan, error) {
	matched := time.Now()
	for {
		select {
		case <-ctx.Done():
			return nil, errInterrupted
		case <-time.After(undoPoll):
		}
		plan, err := u.plan(ctx)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(plan.Items, func(now contract.UndoPlanItem) bool { return now.Seq == item.Seq })
		if i < 0 {
			return plan, nil
		}
		now := &plan.Items[i]
		if now.State != item.State {
			return plan, nil
		}
		if now.State != contract.UndoItemStateQueued {
			continue
		}
		var server *shim.Compensator
		if now.UpstreamExecutorId != nil {
			server = u.started[*now.UpstreamExecutorId]
		}
		if server != nil {
			select {
			case <-server.Ended():
				return nil, fmt.Errorf("the MCP server %s ended. Run the same command again to go on", undoServer(item))
			default:
			}
		}
		if live(now) {
			matched = time.Now()
			continue
		}
		if server == nil {
			return plan, nil // the agent that had the MCP server ended, or start says why
		}
		if time.Since(matched) > undoMatchWait {
			return nil, fmt.Errorf("continua does not take the MCP server %s for the one that the run used: "+
				"its command, URL or directory differs. Give the exact one of the run with --name %s",
				undoServer(item), shim.ShellWord(undoServer(item)))
		}
	}
}

// start starts the MCP server for the compensation of the item, as the run had it.
func (u *undoRun) start(ctx context.Context, item *contract.UndoPlanItem) error {
	server := undoServer(item)
	if item.UpstreamExecutorId == nil {
		return fmt.Errorf("continua does not know which MCP server %s the run used for step %d, or it used several. "+
			"Undo the step yourself, and mark it as done in the console: %s", server, item.Seq, u.page)
	}
	if u.started[*item.UpstreamExecutorId] != nil {
		return nil
	}
	var of contract.Executor
	if err := u.server.Do(ctx, http.MethodGet, "/v1/executors/"+url.PathEscape(*item.UpstreamExecutorId), nil, &of); err != nil {
		return err
	}
	if of.Kind == contract.ExecutorKindSdk {
		return fmt.Errorf("step %d is of the program that made the run, so only that program can undo it. "+
			"Undo the step yourself, and mark it as done in the console: %s", item.Seq, u.page)
	}
	cfg, err := u.config(ctx, server, &of)
	if err != nil {
		return err
	}
	fmt.Fprintf(u.out, "Starting the MCP server %s.\n", server)
	started, err := shim.StartCompensator(ctx, cfg, of.Cwd, version)
	if err != nil {
		return err
	}
	u.started[*item.UpstreamExecutorId] = started
	return nil
}

// config returns how to start the MCP server that the run used: the one that the user gave, one of
// `continua mcp add`, or the recorded command, when nothing in it is hidden and the user agrees.
func (u *undoRun) config(ctx context.Context, server string, of *contract.Executor) (*shim.Config, error) {
	if u.given != nil && u.given.Server == server {
		cfg := *u.given
		cfg.Continua, cfg.RunID = u.server, nil
		return &cfg, nil
	}
	cfg := &shim.Config{Server: server, Header: http.Header{}, Continua: u.server, Stderr: os.Stderr}
	if of.UpstreamUrl != nil {
		found, err := u.registered(cfg, *of.UpstreamUrl)
		if found || err != nil {
			return cfg, err
		}
		return nil, fmt.Errorf("continua stores only the host of the MCP server %s, %s. Give its exact URL:\n"+
			"  %s --name %s --url URL", server, *of.UpstreamUrl, u.command(), shim.ShellWord(server))
	}
	if of.UpstreamArgv == nil {
		return nil, fmt.Errorf("continua has no command of the MCP server %s", server)
	}
	words := make([]string, len(*of.UpstreamArgv))
	hidden := false
	for i, word := range *of.UpstreamArgv {
		words[i] = shim.ShellWord(word)
		hidden = hidden || strings.Contains(word, shim.Hidden)
	}
	command := strings.Join(words, " ")
	if hidden {
		return nil, fmt.Errorf("continua does not store all of the command of the MCP server %s. Give the command of the run, "+
			"with the values in place of %s:\n  %s --name %s -- %s",
			server, shim.Hidden, u.command(), shim.ShellWord(server), command)
	}
	fmt.Fprintf(u.out, "The run used this MCP server %s, in %s:\n  %s\n", server, of.Cwd, command)
	if !u.yes {
		fmt.Fprint(u.out, "Start it with your environment? [y/N] ")
		answered := make(chan string, 1)
		go func() { // it outlives a Ctrl-C, and the command ends then
			answer, _ := u.in.ReadString('\n')
			answered <- strings.ToLower(strings.TrimSpace(answer))
		}()
		var answer string
		select {
		case answer = <-answered:
		case <-ctx.Done():
			fmt.Fprintln(u.out)
			return nil, errInterrupted
		}
		if answer != "y" && answer != "yes" {
			return nil, errors.New("the MCP server was not started. Answer y, or give --yes")
		}
	}
	cfg.Argv = *of.UpstreamArgv
	return cfg, nil
}

// command is this command for the same run.
func (u *undoRun) command() string {
	command := "continua engine undo --run " + u.id.String()
	if u.server.Project != "" {
		command += " --project " + shim.ShellWord(u.server.Project)
	}
	return command
}

// registered sets the URL and the headers of the server of `continua mcp add` with this name and
// host, if there is one.
func (*undoRun) registered(cfg *shim.Config, host string) (found bool, err error) {
	registry, _, err := mcpServers()
	if err != nil {
		return false, nil // the server keeps its data somewhere else
	}
	server, found, err := registry.Get(cfg.Server)
	if err != nil || !found {
		return false, err
	}
	address, header, err := server.Resolve(os.LookupEnv)
	if err != nil {
		return false, fmt.Errorf("the MCP server %s: %w", cfg.Server, err)
	}
	if u, err := url.Parse(address); err != nil || u.Scheme+"://"+u.Host != host {
		return false, nil
	}
	cfg.URL, cfg.Header = address, header
	return true, nil
}
