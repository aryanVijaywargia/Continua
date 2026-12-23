package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/config"
)

const skillModel = "claude-opus-5-6"

func skillsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "Test if a skill of your coding agent helps",
		Long: `Test one of your skills for Claude Code: the same tasks with the skill and without it, several
times, in copies of your project.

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
			t, err := skillTest(cmd, args[0], skillModel)
			if err != nil {
				return err
			}
			if err := t.Check(ctx); ctx.Err() != nil {
				return errors.New("stopped")
			} else if err != nil {
				return err
			}
			fewest, most := t.Suite.Runs()
			fmt.Fprintf(cmd.OutOrStdout(), "The checks work: each right answer passes, each wrong one fails.\n"+
				"The test takes %d to %d runs. Start it in a terminal: continua skills test %s\n", fewest, most, args[0])
			return nil
		},
	}
}

func skillsTestCmd() *cobra.Command {
	var model string
	var atOnce int
	var yes, again bool
	cmd := &cobra.Command{
		Use:   "test NAME",
		Short: "Do the runs of a test and say what they show",
		Long: `Do the runs of a test with your own Claude Code, and say what they show.

Each run works in a copy of your project, behind the sandbox and the permission rules of Claude
Code. It can't change your project, reach the internet or read the rest of your home folder. This is no wall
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
			t.AtOnce = min(max(atOnce, 1), 8)
			return runSkillTest(ctx, cmd, t, args[0], yes, again)
		},
	}
	cmd.Flags().StringVar(&model, "model", skillModel, "the full name of the model")
	cmd.Flags().IntVarP(&atOnce, "jobs", "j", 3, "how many runs at the same time, up to 8")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "start without asking")
	cmd.Flags().BoolVar(&again, "again", false, "start a new test after one that is finished or can't go on")
	return cmd
}

// skillSignals ends the work when the person stops it, so that no copy of the project stays.
func skillSignals(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

func runSkillTest(ctx context.Context, cmd *cobra.Command, t *skillsuite.Test, name string, yes, again bool) (err error) {
	defer func() { err = errors.Join(err, t.Close()) }()
	command := "continua skills test " + name
	if t.Model != skillModel {
		command += " --model " + t.Model
	}
	out, in := cmd.OutOrStdout(), cmd.InOrStdin()
	last, err := t.Prepare(ctx, again)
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
	describe(out, t)
	if !yes {
		if !isTerminal(in) {
			return errors.New("a test asks before it starts, and stdin is not a terminal: --yes starts it without asking")
		}
		fmt.Fprint(out, "\nDo these tasks show what the skill promises, and shall the runs start? [y/N] ")
		isYes, err := answered(ctx, in)
		if ctx.Err() != nil {
			fmt.Fprintln(out, "\nNothing started.")
			return nil
		}
		if err != nil {
			return err
		}
		if !isYes {
			fmt.Fprintln(out, "Nothing started.")
			return nil
		}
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

// describe says what is about to happen, before the person answers.
func describe(out io.Writer, t *skillsuite.Test) {
	s := t.Suite
	fmt.Fprintf(out, "Skill:   %s\nProject: %s\nModel:   %s\nPromise: %s\n", s.Skill, s.Project, t.Model, skillsuite.Plain(s.Promise))
	for i := range s.Tasks {
		fmt.Fprintf(out, "\n%s: %s\n", s.Tasks[i].Name, skillsuite.Plain(s.Tasks[i].Ask))
		for j := range s.Tasks[i].Checks {
			fmt.Fprintf(out, "  - %s\n", skillsuite.Plain(s.Tasks[i].Checks[j].Text()))
		}
	}
	if len(s.Requests) > 0 {
		fmt.Fprintf(out, "\nDoes the agent open the skill for these requests?\n")
		for _, request := range s.Requests {
			fmt.Fprintf(out, "  %-8s %s\n", request.Kind, skillsuite.Plain(request.Ask))
		}
	}
	fewest, most := s.Runs()
	fmt.Fprintf(out, "\nThis takes %d to %d short runs of Claude Code. On a plan they use a part of its limit; with a paid API key\n"+
		"they cost money. Continua can't see which one you have. It stops when Claude Code says that the limit is near,\n"+
		"and goes on later with the same command.\n", fewest, most)
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(out, "So far, only macOS was tried with a real model.")
	}
}

// testName is a name, not a path.
var testName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func dataFolder() (string, error) {
	cfg, err := config.Load()
	if err != nil {
		return "", err
	}
	if cfg.Database.Path == "" {
		return "", errors.New("skills can't be tested while DATABASE_URL is set: the tests are beside the SQLite file")
	}
	return filepath.Dir(cfg.Database.Path), nil
}

func skillTest(cmd *cobra.Command, name, model string) (*skillsuite.Test, error) {
	if !testName.MatchString(name) {
		return nil, fmt.Errorf("%q is not the name of a test: it has small letters, digits and dashes", name)
	}
	data, err := dataFolder()
	if err != nil {
		return nil, err
	}
	if place, err := filepath.EvalSymlinks(data); err == nil { // The lock closes paths, not links to them.
		data = place
	}
	folder := filepath.Join(data, skillsuite.FolderName, name)
	text, err := os.ReadFile(filepath.Join(folder, skillsuite.FileName)) //nolint:gosec // G304: a name in the folder of Continua.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no test %s: %s does not have a %s. Your agent can write one: continua skills guide", name, folder, skillsuite.FileName)
	}
	if err != nil {
		return nil, err
	}
	suite, err := skillsuite.Parse(text)
	if err != nil {
		return nil, err
	}
	if suite.Project, err = filepath.EvalSymlinks(suite.Project); err != nil {
		return nil, fmt.Errorf("the project of the test: %w", err)
	}
	program, err := exec.LookPath("claude")
	if err != nil {
		return nil, errors.New("there is no claude on the PATH; only skills of Claude Code can be tested yet")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return nil, err
	}
	person, err := skilltest.ReadPerson(os.Environ(), home)
	if err != nil {
		return nil, err
	}
	skill, err := suite.Find(person.Config)
	if err != nil {
		return nil, err
	}
	return &skillsuite.Test{
		Suite: suite, Skill: skill, Model: model, Claude: program, Home: home, Person: person, Data: data, Folder: folder,
		Runs: skillsuite.RunsIn(home, folder), Say: func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), line) }, Do: skillsuite.Claude,
	}, nil
}
