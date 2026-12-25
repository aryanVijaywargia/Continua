package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/changetest"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
	"github.com/continua-ai/continua/internal/config"
)

func changesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "changes",
		Short: "Test a line that Continua added to your CLAUDE.md",
	}
	cmd.AddCommand(changesTestCmd())
	return cmd
}

func changesTestCmd() *cobra.Command {
	var model string
	var atOnce int
	var yes, again bool
	var skip []string
	cmd := &cobra.Command{
		Use:   "test ID",
		Short: "Do some earlier tasks again with the line and without it",
		Long: `Do some earlier tasks of the same project again, with the line that Continua added to CLAUDE.md and
without it. The page "Done" of the suggestions has the command for each line.

The test asks two things: did the problem that the line is for get smaller, and do the tasks still
work? A problem that comes up in few sessions will not show in so few runs, and then the test says so
before it starts.

It takes 3 or 4 tasks. The first choice are your own requests that changed files and ended with a
passed test, build or lint, and that need only the files of the project. When there are too few of
them, it takes small commits that changed code: Claude Code gets the text of the commit and makes the
change anew.

Before it asks you, Continua tries the check of each task in a copy as closed as that of the runs. This
asks no model. A task whose check can't pass there, for example because it needs the network or a port,
is left out, and the next commit takes its place. You see the tasks first, and --skip leaves one out.

Each task runs once with the line and once without it, so 8 runs for 4 tasks. A task that works without
the line and not with it runs again on both sides, up to 3 times. So 24 runs are the most, not counting
a run that Claude Code broke off and that is done again.

Each run starts from your project as it was before the task, with the instructions, skills and
settings of today. It works in a copy, behind the sandbox and the permission rules of Claude Code: it
can't change your project, reach the internet or read the rest of your home folder. Hooks, MCP servers
and the memory of Claude Code are off, so a line about them can't be tested, and neither can one for
another agent or for all projects.

The runs use a part of the limit of your plan, or cost money with an API key. A test that stops, by
Ctrl-C or at the limit, goes on with the same command. After a finished one, the command shows its
result, and --again starts a new test.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := skillSignals(cmd)
			defer stop()
			t, last, err := changeTest(ctx, cmd, args[0], skip)
			if last != nil && !again { // Its tasks can be gone meanwhile.
				showLast(cmd.OutOrStdout(), last)
				return nil
			}
			if err != nil {
				return err
			}
			t.Model, t.AtOnce = model, min(max(atOnce, 1), 8)
			return runChangeTest(ctx, cmd, t, yes, again)
		},
	}
	cmd.Flags().StringVar(&model, "model", skillsuite.Model, "the full name of the model; a test that goes on keeps its own")
	cmd.Flags().IntVarP(&atOnce, "jobs", "j", 3, "how many runs at the same time, up to 8")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "start without asking")
	cmd.Flags().StringSliceVar(&skip, "skip", nil, "leave out a task, by the id that the list before the start has for it")
	cmd.Flags().BoolVar(&again, "again", false, "start a new test after one that is finished or can't go on, or with another --model")
	return cmd
}

// changeTest finds the line and the tasks. It closes the file of the sessions again, because the runs take a while.
// When no test is possible any more, last is what the one before came to.
func changeTest(ctx context.Context, cmd *cobra.Command, id string, skip []string) (_ *changetest.Test, last *changetest.Report, err error) {
	data, err := dataFolder()
	if err != nil {
		return nil, nil, err
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	db, err := coding.OpenReadOnly(ctx, cfg.Database.CodingFile())
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, coding.ErrNoConsent):
		return nil, nil, errors.New("Continua has no sessions of your coding agents. Start it, and let it read them on the page of the coding agents") //nolint:staticcheck // ST1005: a name.
	case err != nil:
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	change, err := db.SetupChange(ctx, id)
	if errors.Is(err, coding.ErrNotFound) {
		return nil, nil, fmt.Errorf("there is no change %s. The page \"Done\" of the suggestions has the command for each line", id)
	}
	if err != nil {
		return nil, nil, err
	}
	place := changetest.PlaceOf(data)
	offer, err := changetest.Look(ctx, db, place, change, skip...)
	if errors.Is(err, changetest.ErrNoTest) {
		last, lastErr := changetest.Last(data, change)
		return nil, last, errors.Join(err, lastErr)
	}
	if err != nil {
		return nil, nil, err
	}
	t := changetest.Open(place, change, offer)
	if t.Claude, err = exec.LookPath("claude"); err != nil {
		return nil, nil, errors.New("there is no claude on the PATH, and the runs need it")
	}
	t.Do, t.Try, t.Works = skillsuite.Claude, skilltest.Try, skilltest.Works
	t.Say = func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), line) }
	return t, nil, nil
}

func runChangeTest(ctx context.Context, cmd *cobra.Command, t *changetest.Test, yes, again bool) (err error) {
	defer func() { err = errors.Join(err, t.Close()) }()
	command := changetest.Command(t.Change)
	if t.Model != skillsuite.Model {
		command += " --model " + t.Model
	}
	out := cmd.OutOrStdout()
	if !yes && !isTerminal(cmd.InOrStdin()) {
		t.Try = nil // Nobody can say yes, so this only shows the tasks.
	}
	last, err := t.Prepare(ctx, again)
	switch {
	case ctx.Err() != nil:
		return errors.New("stopped; runs from an earlier start are kept")
	case errors.Is(err, skilltest.ErrOver):
		return fmt.Errorf("%w\nTo start a new one: %s --again", err, command)
	case err != nil:
		return err
	case last != nil:
		showLast(out, last)
		return nil
	}
	describeChange(out, t)
	if isYes, err := mayStart(ctx, cmd.InOrStdin(), out, yes); err != nil || !isYes {
		return err
	}
	report, err := t.Play(ctx)
	switch {
	case errors.Is(err, skilltest.ErrOver):
		return fmt.Errorf("%w\nTo start a new one: %s --again", err, command)
	case err != nil:
		fmt.Fprintf(out, "What is done is kept. To go on later: %s\n", command)
		if ctx.Err() != nil {
			return errors.New("stopped")
		}
		return err
	}
	fmt.Fprint(out, "\n", report.Text())
	return nil
}

func showLast(out io.Writer, last *changetest.Report) {
	fmt.Fprintf(out, "This test was done on %s. --again does it once more.\n\n%s", last.FinishedAt.Local().Format("2 January 2006"), last.Text())
}

// describeChange says what is about to happen, before the person answers.
func describeChange(out io.Writer, t *changetest.Test) {
	fmt.Fprintf(out, "Line:    %s\nFile:    %s\nModel:   %s\n\nThese earlier tasks are done again. --skip ID leaves one out, --skip ID,ID more:\n", skillsuite.Plain(t.Change.Name), t.Change.Edit.File, t.Model)
	for i := range t.Requests {
		one, sort := &t.Requests[i], "request"
		if one.Change != "" {
			sort = "commit"
		}
		fmt.Fprintf(out, "  %-8s  %-7s  %-11s  %s\n", one.ID(), sort, one.At.Local().Format("2 Jan 2006"), skillsuite.Plain(one.Title()))
	}
	usual, most := verdict.ChangeRuns(len(t.Requests))
	// Each line is a whole sentence, so that none looks cut off.
	fmt.Fprintf(out, `
That is %d runs: every task with the line and without it. Each run starts Claude Code once.
If a task goes wrong only with the line, it runs again to be sure. So %d runs are the most.
On a plan, the runs use a part of its limit. With a paid API key they cost money. Continua can't see which one you have.
Continua stops when Claude Code says that the limit is near. The same command goes on later.
`, usual, most)
	if text := t.LeftOutText(); text != "" {
		fmt.Fprintln(out, "\n"+text)
	}
	if t.Unseen != "" {
		fmt.Fprintln(out, "\n"+t.Unseen)
	}
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(out, "So far, only macOS was tried with a real model.")
	}
}
