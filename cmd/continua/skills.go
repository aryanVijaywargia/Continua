package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/config"
)

func skillsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "Test if a skill of your coding agent helps",
		Long: `Test one of your skills for Claude Code: the same tasks with the skill and without it, in copies
of your project. The answer is an advice: keep the skill, try to work without it, or not sure yet.

  1. Ask your agent to run "continua skills guide" and to write a test for the skill.
  2. continua skills check NAME   proves that the checks of the test work. It asks no model.
  3. continua skills test NAME    does the runs and says what they show.

The tests are in $CONTINUA_HOME/skill-tests, each in a folder of its own.`,
	}
	cmd.AddCommand(skillsGuideCmd(), skillsCheckCmd(), skillsTestCmd())
	return cmd
}

func skillsGuideCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "guide",
		Short: "Say how to write a test, for your agent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := dataFolder()
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), skillsuite.Guide(data))
			return err
		},
	}
}

func skillsCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check NAME",
		Short: "Prove that the checks of a test work, without a model",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := skillSignals(cmd)
			defer stop()
			t, err := skillTest(cmd, args[0], skillsuite.Model)
			if err != nil {
				return err
			}
			if err := t.Check(ctx); ctx.Err() != nil {
				return errors.New("stopped")
			} else if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "The checks work: each right answer passes, each wrong one fails.")
			if others := t.OnBothSides(); others != "" {
				fmt.Fprintln(cmd.OutOrStdout(), skillsuite.Plain(others))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "The test takes %s. Start it in a terminal: continua skills test %s\n", t.Suite.Runs(false), args[0])
			return nil
		},
	}
}

func skillsTestCmd() *cobra.Command {
	var model string
	var atOnce int
	var yes, again, thorough, details bool
	cmd := &cobra.Command{
		Use:   "test NAME",
		Short: "Do the runs of a test and say what they show",
		Long: `Do the runs of a test with your own Claude Code, and say what they show.

The small test does each task once without the skill. Those that come right rest, and the others go
on with the skill and without it, as long as the skill makes the difference. It stops at the first
clear answer, for 8 tasks usually after 8 to 24 runs. It sees only a large difference. The long test,
with --thorough, does all tasks several times on both sides, 32 to 128 runs for 8 tasks. It sees
smaller differences too, and harm.

Each run works in a copy of your project, behind the sandbox and the permission rules of Claude
Code. It can't change your project, reach the internet or read the rest of your home folder. What it needs to
build and test the project it gets: the packages in node_modules and .venv, the modules in go.sum that Go has loaded, and
the go, node or python that you have in your home folder. This is no wall
against a skill that wants to do harm, so test only skills that you trust. Hooks, MCP servers and
the memory of Claude Code are off in the runs, so a skill that needs them can't be tested. No test
starts while your settings let commands out of the sandbox, such as with excludedCommands.

The runs use a part of the limit of your plan, or cost money with an API key. A test that stops,
by Ctrl-C or at the limit, goes on with the same command. After a finished one, --again starts a
new test. So far, only macOS was tried with a real model.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := skillSignals(cmd)
			defer stop()
			t, err := skillTest(cmd, args[0], model)
			if err != nil {
				return err
			}
			t.AtOnce, t.Thorough = min(max(atOnce, 1), 8), thorough
			return runSkillTest(ctx, cmd, t, args[0], start{yes: yes, again: again, details: details})
		},
	}
	cmd.Flags().StringVar(&model, "model", skillsuite.Model, "the full name of the model")
	cmd.Flags().IntVarP(&atOnce, "jobs", "j", 3, "how many runs at the same time, up to 8")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "start without asking")
	cmd.Flags().BoolVar(&thorough, "thorough", false, "do the long test, which takes many more runs and also sees a small difference")
	cmd.Flags().BoolVar(&details, "details", false, "before the start, show the whole test: what each task asks, and how its result is checked")
	cmd.Flags().BoolVar(&again, "again", false, "start a new test after one that is finished or can't go on")
	return cmd
}

// skillSignals ends the work when the person stops it, so that no copy of the project stays.
func skillSignals(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

// start is what the person said about the start of a test.
type start struct{ yes, again, details bool }

func runSkillTest(ctx context.Context, cmd *cobra.Command, t *skillsuite.Test, name string, how start) (err error) {
	defer func() { err = errors.Join(err, t.Close()) }()
	command := "continua skills test " + name
	if t.Model != skillsuite.Model {
		command += " --model " + t.Model
	}
	if t.Thorough {
		command += " --thorough"
	}
	out, in := cmd.OutOrStdout(), cmd.InOrStdin()
	last, err := t.Prepare(ctx, how.again)
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("stopped; runs from an earlier start are kept")
		}
		if errors.Is(err, skilltest.ErrOver) {
			return fmt.Errorf("%w\nTo start a new one: %s --again", err, command)
		}
		return err
	}
	if last != nil {
		fmt.Fprintf(out, "This test was done on %s. --again does it once more.\n\n%s", last.FinishedAt.Local().Format("2 January 2006"), last.Text())
		return nil
	}
	describe(out, t, how.details)
	if isYes, err := mayStart(ctx, in, out, how.yes); err != nil || !isYes {
		return err
	}
	report, err := t.Play(ctx)
	switch {
	case err == nil:
	case errors.Is(err, skilltest.ErrOver):
		return fmt.Errorf("%w\nTo start a new one: %s --again", err, command)
	case errors.Is(err, skillsuite.ErrChanged):
		return err
	default: // A full disk or a claude that is gone for a moment is no reason to do the runs again.
		fmt.Fprintf(out, "What is done is kept. To go on later: %s\n", command)
		if ctx.Err() != nil {
			return errors.New("stopped")
		}
		return err
	}
	fmt.Fprint(out, "\n", report.Text())
	return nil
}

// mayStart asks the person, unless they said yes already.
func mayStart(ctx context.Context, in io.Reader, out io.Writer, yes bool) (isYes bool, err error) {
	if yes {
		return true, nil
	}
	if !isTerminal(in) {
		return false, errors.New("a test asks before it starts, and stdin is not a terminal: --yes starts it without asking")
	}
	fmt.Fprint(out, "\nShall the runs start? [y/N] ")
	isYes, err = answered(ctx, in)
	switch {
	case ctx.Err() != nil:
		fmt.Fprintln(out, "\nNothing started.")
		return false, nil
	case err == nil && !isYes:
		fmt.Fprintln(out, "Nothing started.")
	}
	return isYes, err
}

// answered waits for a yes, or for Ctrl-C.
func answered(ctx context.Context, in io.Reader) (isYes bool, err error) {
	type line struct {
		text string
		err  error
	}
	read := make(chan line, 1)
	go func() {
		text, err := bufio.NewReader(in).ReadString('\n')
		read <- line{text, err}
	}()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case l := <-read:
		if l.err != nil && !errors.Is(l.err, io.EOF) {
			return false, l.err
		}
		text := strings.ToLower(strings.TrimSpace(l.text))
		return text == "y" || text == "yes", nil
	}
}

// describe says what is about to happen, before the person answers. details is for one who wants to read the test.
func describe(out io.Writer, t *skillsuite.Test, details bool) {
	s := t.Suite
	fmt.Fprintf(out, "Skill:   %s\nProject: %s\nModel:   %s\nPromise: %s\n", s.Skill, s.Project, t.Model, skillsuite.Plain(s.Promise))
	isSmall := !t.Thorough && len(s.Tasks) > 0
	if details {
		describeParts(out, s, isSmall)
	} else {
		if len(s.Tasks) > 0 {
			names := make([]string, len(s.Tasks))
			for i := range s.Tasks {
				names[i] = s.Tasks[i].Name
			}
			fmt.Fprintf(out, "Tasks:   %s\n", strings.Join(names, ", "))
		}
		if len(s.Requests) > 0 && !isSmall {
			fmt.Fprintf(out, "The test asks if the agent opens the skill for %d requests.\n", len(s.Requests))
		}
		fmt.Fprintln(out, "To read the whole test first, add --details.")
	}
	if isSmall {
		fmt.Fprintln(out, "\nThis small test asks if the skill makes tasks right that go wrong without it. It sees only a large difference, and\n"+
			"it does not look for harm in tasks that work without the skill. The long test, with --thorough, does both.")
	}
	fmt.Fprintf(out, "\nEach run starts Claude Code once: %s. On a plan the runs use a part of its limit; with a\n"+
		"paid API key they cost money. Continua can't see which one you have. It stops when Claude Code says that the limit is near,\n"+
		"and goes on later with the same command.\n", s.Runs(t.Thorough))
	fmt.Fprintf(out, "The result will be here, and on the pages of a Continua that uses %s as its data folder.\n", t.Data)
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(out, "So far, only macOS was tried with a real model.")
	}
}

// describeParts shows all that the agent is asked, and how the results are checked.
func describeParts(out io.Writer, s *skillsuite.Suite, isSmall bool) {
	for i := range s.Tasks {
		fmt.Fprintf(out, "\n%s: %s\n", s.Tasks[i].Name, skillsuite.Plain(s.Tasks[i].Ask))
		for j := range s.Tasks[i].Checks {
			fmt.Fprintf(out, "  - %s\n", skillsuite.Plain(s.Tasks[i].Checks[j].Text()))
		}
	}
	switch {
	case isSmall && len(s.Requests) > 0:
		fmt.Fprintf(out, "\nThe %d requests are not a part of this small test, only of the long one with --thorough.\n", len(s.Requests))
	case len(s.Requests) > 0:
		fmt.Fprintf(out, "\nDoes the agent open the skill for these requests?\n")
		for _, request := range s.Requests {
			fmt.Fprintf(out, "  %-8s %s\n", request.Kind, skillsuite.Plain(request.Ask))
		}
	}
}

func dataFolder() (string, error) {
	cfg, err := config.Load()
	if err != nil {
		return "", err
	}
	if cfg.Database.Path == "" {
		return "", errors.New("nothing can be tested while DATABASE_URL is set: the tests are beside the SQLite file")
	}
	return filepath.Dir(cfg.Database.Path), nil
}

func skillTest(cmd *cobra.Command, name, model string) (*skillsuite.Test, error) {
	data, err := dataFolder()
	if err != nil {
		return nil, err
	}
	t, err := skillsuite.Open(data, name)
	if errors.Is(err, skillsuite.ErrNoTest) {
		return nil, fmt.Errorf("%w. Your agent can write one: continua skills guide", err)
	}
	if err != nil {
		return nil, err
	}
	if t.Claude, err = exec.LookPath("claude"); err != nil {
		return nil, errors.New("there is no claude on the PATH; only skills of Claude Code can be tested yet")
	}
	t.Model, t.Do = model, skillsuite.Claude
	t.Say = func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), line) }
	return t, nil
}
