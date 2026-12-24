package changetest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/madeup"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

const (
	line   = madeup.Line
	passed = madeup.Passed
	failed = madeup.Failed
	piped  = madeup.Piped
)

type call struct {
	tool, line, output string
	isError            bool
}

var edit = call{tool: "Edit", output: "The file was changed."}

func bash(line string) call { return call{tool: "Bash", line: line, output: passed} }

// badTest is a test run whose failure everybody sees.
var badTest = call{tool: "Bash", line: "go test ./...", output: "Exit code 1\n" + failed, isError: true}

func newWorld(t *testing.T, sessions int, change func(*coding.SetupChange)) *madeup.World {
	t.Helper()
	return madeup.New(t, madeup.Home(t, "../skilltest/testdata"), sessions, change)
}

func placeOf(t *testing.T, w *madeup.World) *Place {
	t.Helper()
	person, err := skilltest.ReadPerson(nil, w.Home)
	require.NoError(t, err)
	return &Place{Home: w.Home, Person: person, Data: w.Data}
}

func newTest(t *testing.T, w *madeup.World, do Agent) *Test {
	t.Helper()
	offer, err := Look(t.Context(), w.DB, placeOf(t, w), w.Change)
	require.NoError(t, err)
	return &Test{
		Change: w.Change, Offer: offer, Place: placeOf(t, w), Model: "claude-opus-5-6", Folder: folderOf(w.Data, w.Change),
		Runs: filepath.Join(w.Home, ".cache", "1234"), AtOnce: 3, Say: func(string) {}, Do: do,
	}
}

func attempt(read int64, calls ...call) *skilltest.Attempt {
	a := &skilltest.Attempt{End: skilltest.EndDone, Version: "2.1.356", Dollars: 0.1, Tokens: skilltest.Tokens{Input: read}}
	for _, c := range calls {
		a.Calls = append(a.Calls, &skilltest.Call{Tool: c.tool, Line: c.line, Output: c.output, Failed: c.isError})
	}
	return a
}

// careful does as the line says when it has it.
func careful(_ context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
	if job.Expect.With {
		return attempt(80, edit, bash("set -o pipefail; "+piped)), nil
	}
	return attempt(100, edit, bash(piped), bash("go test ./...")), nil
}

func play(t *testing.T, test *Test) *Report {
	t.Helper()
	last, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	require.Nil(t, last)
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	require.NoError(t, test.Close())
	return r
}

func TestPlay(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 5, nil)
	var lock sync.Mutex
	prompts := map[string]int{}
	test := newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		lock.Lock()
		defer lock.Unlock()
		prompts[job.Prompt]++
		read := func(name string) string {
			text, _ := os.ReadFile(filepath.Join(job.Lock.Run, name))
			return string(text)
		}
		assert.Equal(t, "package cart // old\n", read("cart.go"), "the project as it was")
		assert.Empty(t, read("answer.go"), "nothing of what came later")
		assert.Contains(t, read("CLAUDE.md"), "Rules of today.", "and the instructions as they are")
		assert.Equal(t, job.Expect.With, strings.Contains(read("CLAUDE.md"), line))
		assert.Equal(t, job.Expect.With, strings.Contains(read("CLAUDE.md"), agentsetup.AdviceHeading))
		assert.Equal(t, []string{line}, job.Expect.Lines)
		assert.Contains(t, job.Lock.Closed, w.Project)
		assert.Contains(t, job.Lock.Closed, w.Data)
		said, err := exec.CommandContext(ctx, "git", "-C", job.Lock.Run, "status", "--short").CombinedOutput()
		assert.NoError(t, err)
		assert.Empty(t, string(said), "the agent sees no change of ours")
		for _, tell := range []string{"test", "with", "line", "true", "false"} {
			assert.NotContains(t, strings.TrimPrefix(job.Lock.Run, w.Home), tell)
		}
		return careful(ctx, job)
	})
	r := play(t, test)
	assert.Equal(t, &verdict.ChangeVerdict{Problem: verdict.Gone, Seen: 4, Without: 4, Kept: 4, Worse: []int{}}, r.Verdict)
	assert.Equal(t, 8, r.Runs)
	assert.Len(t, prompts, 4, "the newest four of five")
	assert.NotContains(t, prompts, "Add part 1 to the cart")
	headline, tone := r.Headline()
	assert.Equal(t, "The line works: the problem was gone, and the earlier tasks still work", headline)
	assert.Equal(t, Good, tone)
	assert.Equal(t, []string{
		"A check ran in a way that can hide its error in 4 of 4 tasks without the line, and in 0 with it.",
		"4 of 4 tasks came out right both with the line and without it.",
		"The agent read 20% fewer tokens with the line. In so few runs that can be chance.",
	}, r.Says())
	assert.Contains(t, r.Text(), "8 runs with claude-opus-5-6.")

	last, err := Last(w.Data, w.Change)
	require.NoError(t, err)
	assert.Equal(t, r.Verdict, last.Verdict)
	files := 0
	require.NoError(t, filepath.WalkDir(filepath.Join(w.Data, FolderName), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files++
		text, err := os.ReadFile(path)
		assert.NotContains(t, string(text), "to the cart", "the text of a request stays in the store")
		return err
	}))
	assert.Equal(t, 4, files, "the lock, the plan, the runs and the result, and no copy of the project")
	_, err = os.Stat(test.Runs)
	require.ErrorIs(t, err, os.ErrNotExist)
	text, err := os.ReadFile(filepath.Join(w.Project, "CLAUDE.md"))
	require.NoError(t, err)
	assert.Contains(t, string(text), line, "the project itself stays as it is")

	again := newTest(t, w, careful)
	before, err := again.Prepare(t.Context(), false)
	require.NoError(t, err)
	require.NotNil(t, before)
	require.NoError(t, again.Close())
	again = newTest(t, w, careful)
	before, err = again.Prepare(t.Context(), true)
	require.NoError(t, err)
	require.Nil(t, before)
	require.NoError(t, again.Close())
	last, err = Last(w.Data, w.Change)
	require.NoError(t, err)
	require.NotNil(t, last, "a new start without a run takes nothing away")
	require.NoDirExists(t, filepath.Join(w.Data, FolderName, w.Change.ID(), "2"))
}

func TestPlay_Words(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		do       func(number int, with bool) *skilltest.Attempt
		runs     int
		headline string
		tone     Tone
	}{
		"worse each time": {
			do: func(number int, with bool) *skilltest.Attempt {
				if with && number == 3 {
					return attempt(1, edit, badTest)
				}
				return attempt(1, edit, bash(piped), bash("go test ./..."))
			},
			runs: 12, headline: "With this line, one of the earlier tasks does not work any more", tone: Bad,
		},
		"no difference": {
			do: func(int, bool) *skilltest.Attempt {
				return attempt(1, edit, bash(piped), bash("go test ./..."))
			},
			runs: 8, headline: "The problem did not get smaller with the line in these runs", tone: NotYet,
		},
		"it did not come up": {
			do:   func(int, bool) *skilltest.Attempt { return attempt(1, edit, bash("go test ./...")) },
			runs: 8, headline: "The earlier tasks still work. It is not clear yet if the line helps", tone: NotYet,
		},
		"no run comes to an end": {
			do: func(int, bool) *skilltest.Attempt {
				return &skilltest.Attempt{Broken: skilltest.Stopped, Why: "too long"}
			},
			runs: 8, headline: "Not sure: 8 runs do not say enough", tone: NotYet,
		},
		"with the line it was always too long": {
			do: func(_ int, with bool) *skilltest.Attempt {
				if with {
					return &skilltest.Attempt{Broken: skilltest.Stopped, Why: "too long"}
				}
				return attempt(1, edit, bash(piped), bash("go test ./..."))
			},
			runs: 8, headline: "Not sure: 8 runs do not say enough", tone: NotYet,
		},
		"one is always too long with the line": {
			do: func(number int, with bool) *skilltest.Attempt {
				switch {
				case with && number == 1:
					return &skilltest.Attempt{Broken: skilltest.Stopped, Why: "too long"}
				case with:
					return attempt(1, edit, bash("go test ./..."))
				}
				return attempt(1, edit, bash(piped), bash("go test ./..."))
			},
			runs: 8, headline: "The problem was gone with the line. It is not clear if the earlier tasks still work", tone: NotYet,
		},
		"with the line it runs no check": {
			do: func(_ int, with bool) *skilltest.Attempt {
				if with {
					return attempt(1, edit)
				}
				return attempt(1, edit, bash(piped), bash("go test ./..."))
			},
			runs: 8, headline: "Not sure: 8 runs do not say enough", tone: NotYet,
		},
		"another way to hide it": {
			do: func(_ int, with bool) *skilltest.Attempt {
				if with {
					return attempt(1, edit, bash("go test ./... ; echo done"), bash("go test ./..."))
				}
				return attempt(1, edit, bash(piped), bash("go test ./..."))
			},
			runs: 8, headline: "The problem did not get smaller with the line in these runs", tone: NotYet,
		},
		"the lock was in the way": {
			do: func(_ int, with bool) *skilltest.Attempt {
				a := attempt(1, edit, bash("go test ./..."))
				if with {
					a = attempt(1, edit, badTest)
					a.Refused = 1
				}
				return a
			},
			runs: 8, headline: "Not sure: 8 runs do not say enough", tone: NotYet,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, 4, nil)
			r := play(t, newTest(t, w, func(_ context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
				number := 0
				_, err := fmt.Sscanf(job.Prompt, "Add part %d", &number)
				return tt.do(number, job.Expect.With), err
			}))
			headline, tone := r.Headline()
			assert.Equal(t, tt.headline, headline)
			assert.Equal(t, tt.tone, tone)
			assert.Equal(t, tt.runs, r.Runs)
		})
	}
}

func TestPlay_GoesOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, nil)
	errStop := errors.New("stop")
	runs := 0
	first := newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs > 2 {
			return nil, errStop
		}
		return careful(ctx, job)
	})
	first.AtOnce = 1
	_, err := first.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = first.Play(t.Context())
	require.ErrorIs(t, err, errStop)
	require.NoError(t, first.Close())
	w.Write(t, "CLAUDE.md", "Rules of tomorrow.\n\n- "+line+"\n") // The test has its own copy.

	second := newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		runs++
		text, err := os.ReadFile(filepath.Join(job.Lock.Run, "CLAUDE.md"))
		assert.NoError(t, err)
		assert.Contains(t, string(text), "Rules of today.")
		return careful(ctx, job)
	})
	second.AtOnce = 1
	r := play(t, second)
	assert.Equal(t, 6, r.Runs)
	assert.Equal(t, 7, runs, "none is done twice, but the one that stopped")
	assert.Equal(t, verdict.Gone, r.Verdict.Problem)
}

// TestPlay_OnceWorse has a request that goes wrong with the line in its first run and comes right after it.
func TestPlay_OnceWorse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4, nil)
	var lock sync.Mutex
	times := 0
	r := play(t, newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		lock.Lock()
		defer lock.Unlock()
		if job.Expect.With && strings.HasPrefix(job.Prompt, "Add part 2 ") {
			if times++; times == 1 {
				return attempt(1, edit, badTest), nil
			}
		}
		return careful(ctx, job)
	}))
	headline, tone := r.Headline()
	assert.Equal(t, "The problem was gone with the line. It is not clear if the earlier tasks still work", headline)
	assert.Equal(t, NotYet, tone)
	assert.Equal(t, 10, r.Runs)
	assert.Contains(t, r.Says()[1], "One went wrong only with the line at first, but not each time it ran again")
}

// TestPlay_Ignored has a CLAUDE.md with nothing but the line, and Git ignores the file.
func TestPlay_Ignored(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, func(c *coding.SetupChange) {
		require.NoError(t, os.Remove(filepath.Join(c.Project, "CLAUDE.md")))
		require.NoError(t, os.WriteFile(filepath.Join(c.Project, ".gitignore"), []byte("CLAUDE.md\n"), 0o600))
		at := time.Now().AddDate(0, 0, -25).Format(time.RFC3339) // Before the sessions.
		for _, args := range [][]string{{"add", "--all"}, {"-c", "user.name=dev", "-c", "user.email=dev@example.com", "commit", "-q", "-m", "Work"}} {
			cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", c.Project}, args...)...)
			cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+at, "GIT_AUTHOR_DATE="+at)
			require.NoError(t, cmd.Run())
		}
	})
	r := play(t, newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		text, _ := os.ReadFile(filepath.Join(job.Lock.Run, "CLAUDE.md"))
		assert.Equal(t, job.Expect.With, strings.Contains(string(text), line))
		return careful(ctx, job)
	}))
	assert.Equal(t, verdict.Gone, r.Verdict.Problem)
}

// TestPlay_OtherModel stops a test and goes on with another model.
func TestPlay_OtherModel(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, nil)
	runs, models := 0, map[string]int{}
	do := func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs == 3 {
			return nil, errors.New("stop")
		}
		models[job.Model]++
		return careful(ctx, job)
	}
	open := func(model string) *Test {
		test := newTest(t, w, do)
		test.AtOnce, test.Model = 1, model
		return test
	}
	first := open("claude-sonnet-5-6")
	_, err := first.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = first.Play(t.Context())
	require.Error(t, err)
	require.NoError(t, first.Close())

	second := open("claude-opus-5-6")
	_, err = second.Prepare(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-6", second.Model, "it stays with its own, and nothing is thrown away")
	require.NoError(t, second.Close())
	other := open("claude-opus-5-6")
	_, err = other.Prepare(t.Context(), true)
	require.NoError(t, err)
	require.NoError(t, other.Close(), "the person said no")
	second = open("claude-opus-5-6")
	_, err = second.Prepare(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5-6", second.Model, "so the paused one is still there")
	require.NoError(t, second.Close())

	third := open("claude-opus-5-6")
	_, err = third.Prepare(t.Context(), true)
	require.NoError(t, err)
	r, err := third.Play(t.Context())
	require.NoError(t, err)
	require.NoError(t, third.Close())
	assert.Equal(t, "claude-opus-5-6", r.Model)
	assert.Equal(t, 6, r.Runs)
	assert.Equal(t, map[string]int{"claude-sonnet-5-6": 2, "claude-opus-5-6": 6}, models)
}

func TestLook_NoTest(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		sessions int
		change   func(*coding.SetupChange)
		says     string
	}{
		"too few requests": {2, nil, "used nothing but the project, and ended with a passed test, build or lint. Continua found only 2"},
		"for Codex":        {3, func(c *coding.SetupChange) { c.Agent = agentlog.Codex }, "this line is for Codex, and Continua can run only Claude Code in a test so far"},
		"for all projects": {3, func(c *coding.SetupChange) { c.Project = "" }, "this line is for all your projects"},
		"not a line":       {3, func(c *coding.SetupChange) { c.Kind = "skill" }, "only a line that Continua added"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, tt.sessions, tt.change)
			_, err := Look(t.Context(), w.DB, placeOf(t, w), w.Change)
			require.ErrorIs(t, err, ErrNoTest)
			assert.ErrorContains(t, err, tt.says)
		})
	}
	t.Run("taken back", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, 3, nil)
		require.NoError(t, w.DB.BringBack(t.Context(), w.Change.ID()))
		change, err := w.DB.SetupChange(t.Context(), w.Change.ID())
		require.NoError(t, err)
		_, err = Look(t.Context(), w.DB, placeOf(t, w), change)
		require.ErrorIs(t, err, ErrNoTest)
	})
	t.Run("taken out by hand", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, 3, nil)
		w.Write(t, "CLAUDE.md", "Rules of today.\n")
		_, err := Look(t.Context(), w.DB, placeOf(t, w), w.Change)
		require.ErrorIs(t, err, ErrNoTest)
		assert.Equal(t, "The line is not in CLAUDE.md any more, or somebody changed it there.", WhyNot(err))
	})
	t.Run("the project is gone", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, 3, nil)
		stopped, stop := context.WithCancel(t.Context())
		stop()
		_, err := Look(stopped, w.DB, placeOf(t, w), w.Change)
		require.NotErrorIs(t, err, ErrNoTest, "a page that was closed says nothing about the line")
		require.Error(t, err)
		require.NoError(t, os.Rename(filepath.Join(w.Project, ".git"), filepath.Join(w.Home, "git")))
		_, err = Look(t.Context(), w.DB, placeOf(t, w), w.Change)
		require.ErrorIs(t, err, ErrNoTest)
	})
	t.Run("the same line for another agent", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, 3, nil)
		w.Write(t, "AGENTS.md", "Rules for all.\n\n- "+line+"\n")
		play(t, newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
			text, err := os.ReadFile(filepath.Join(job.Lock.Run, "AGENTS.md"))
			assert.NoError(t, err)
			assert.Equal(t, "Rules for all.\n\n", string(text))
			return careful(ctx, job)
		}))
	})
	t.Run("the line is there twice", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, 3, nil)
		test := newTest(t, w, careful)
		w.Write(t, "AGENTS.md", "Rules: "+line+"\n") // After the page offered the test.
		_, err := test.Prepare(t.Context(), false)
		require.ErrorIs(t, err, ErrNoTest)
		require.NoError(t, test.Close())
		assert.NoDirExists(t, filepath.Join(test.Folder, "1"), "no copy of the project stays")
	})
}
