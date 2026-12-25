package skillsuite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

const skillText = "---\nname: release-notes\ndescription: Write release notes.\n---\nEach line of the notes starts with the word Changed and a colon.\n"

// ready is a test in a home folder of its own, with the skill in the project or in the folder of the person.
func ready(t *testing.T, isPersonal bool, change func(*Suite)) *Test {
	t.Helper()
	return readyIn(t, newHome(t), isPersonal, change)
}

// newHome is a home folder that is not in /tmp, which the lock closes.
func newHome(t *testing.T) string {
	t.Helper()
	here, err := filepath.Abs("../skilltest/testdata")
	require.NoError(t, err)
	home, err := os.MkdirTemp(here, "home")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	return home
}

func readyIn(t *testing.T, home string, isPersonal bool, change func(*Suite)) *Test {
	t.Helper()
	project := filepath.Join(home, "shop")
	write(t, project, "README.md", "A shop.\n")
	place := project
	if isPersonal {
		place = home
	}
	write(t, place, ".claude/skills/release-notes/SKILL.md", skillText)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=dev", "-c", "user.email=dev@example.com", "commit", "-q", "-m", "Start"}} {
		said, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", project}, args...)...).CombinedOutput()
		require.NoError(t, err, string(said))
	}
	person, err := skilltest.ReadPerson(nil, home)
	require.NoError(t, err)
	s := notes(project)
	if change != nil {
		change(s)
	}
	skill, err := s.Find(person.Config)
	require.NoError(t, err)
	assert.Equal(t, isPersonal, skill.IsPersonal)
	data := filepath.Join(home, ".continua")
	return &Test{
		Suite: s, Skill: skill, Model: "claude-opus-5-6", Home: home, Person: person, Data: data,
		Folder: filepath.Join(data, FolderName, "notes"), Runs: filepath.Join(home, ".cache", "1234"), AtOnce: 3, Thorough: true, Say: func(string) {},
	}
}

// writer is an agent that writes the good form when it has the skill, and another one without it.
func writer(_ context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
	text := "- search box\n"
	if job.Expect.With {
		text = "Changed: the search box\n"
	}
	words := strings.Fields(job.Prompt)
	name := filepath.Join(job.Lock.Run, strings.TrimSuffix(words[len(words)-1], "."))
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return nil, err
	}
	return &skilltest.Attempt{End: skilltest.EndDone, Opened: job.Expect.With, Version: "2.1.356", Work: 0.02, Dollars: 0.07, Answer: "Done."},
		os.WriteFile(name, []byte(text), 0o600)
}

func TestPlay(t *testing.T) {
	t.Parallel()
	for name, isPersonal := range map[string]bool{"of the project": false, "of the person": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test := ready(t, isPersonal, nil)
			var lock sync.Mutex
			test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
				lock.Lock()
				defer lock.Unlock()
				_, err := os.Stat(filepath.Join(job.Lock.Run, ".claude/skills/release-notes/SKILL.md"))
				assert.Equal(t, !isPersonal && job.Expect.With, err == nil, "the skill in the copy")
				assert.Equal(t, isPersonal && !job.Expect.With, job.Lock.Off == "release-notes")
				assert.Equal(t, []string{"Each line of the notes starts with the word Changed and a colon."}, job.Expect.Lines)
				assert.Contains(t, job.Lock.Closed, test.Suite.Project)
				assert.Contains(t, job.Lock.Closed, test.Data)
				for _, tell := range []string{"skill", "test", "note", "with"} {
					assert.NotContains(t, strings.TrimPrefix(job.Lock.Run, test.Home), tell, "the agent sees the path")
				}
				return writer(ctx, job)
			}
			root := test.Folder
			last, err := test.Prepare(t.Context(), false)
			require.NoError(t, err)
			require.Nil(t, last)
			said := []string{}
			test.Say = func(line string) { said = append(said, line) }
			var once sync.Once
			do := test.Do
			test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
				once.Do(func() { write(t, test.Suite.Project, ".other/lock.json", "{}") })
				return do(ctx, job)
			}
			r, err := test.Play(t.Context())
			require.NoError(t, err)
			require.Len(t, said, 6)
			assert.Contains(t, said[0], "First round: 1 of 32 runs are done, after ")
			assert.Contains(t, said[1], "32 of 32 runs are done, after ")
			assert.Contains(t, said[2], "The first round has a clear result.")
			assert.Contains(t, said[3], "Second round: 1 of 32 ")
			assert.Contains(t, said[5], "This changed in your project while the test ran: .other/lock.json. The runs work in copies")
			assert.Equal(t, verdict.Helps, r.Verdict.Word)
			assert.Equal(t, verdict.Helps, r.Verdict.First)
			assert.Equal(t, 64, r.Runs, "two rounds")
			assert.Equal(t, TaskCount{Name: "note-0", RunsWithout: 2, Runs: 2, Without: 0, With: 2, Opened: 2}, r.Verdict.Tasks[0])
			assert.Equal(t, verdict.SamePrice, r.Verdict.Cost.Price)
			for _, want := range []string{"The skill helps with these tasks.", "It did better in 8 of 8 tasks.", "New runs showed the same again.", "costs about as much", "64 runs with Claude Code 2.1.356"} {
				assert.Contains(t, r.Text(), want)
			}

			assert.NoDirExists(t, test.Runs, "no copy stays")
			assert.NoDirExists(t, test.project)
			stays, err := filepath.Glob(filepath.Join(test.Folder, "runs", "*.json"))
			require.NoError(t, err)
			assert.Len(t, stays, 64)
			text, err := os.ReadFile(stays[0])
			require.NoError(t, err)
			one := &kept{}
			require.NoError(t, json.Unmarshal(text, one))
			assert.Len(t, one.Changed, 1)
			assert.Equal(t, one.With, one.Failed == "")

			finished := test.Folder
			require.NoError(t, test.Close())
			test.Folder = root
			last, err = test.Prepare(t.Context(), false)
			require.NoError(t, err)
			require.NotNil(t, last)
			assert.Equal(t, r.Text(), last.Text(), "the report is the same from the file")
			require.NoError(t, test.Close())
			test.Folder = root
			last, err = test.Prepare(t.Context(), true)
			require.NoError(t, err)
			assert.Nil(t, last)
			assert.NotEqual(t, finished, test.Folder)
			require.NoError(t, test.Close())
			assert.NoDirExists(t, test.Folder)
			assert.DirExists(t, finished)
		})
	}
}

func TestPlay_GoesOn(t *testing.T) {
	t.Parallel()
	test := ready(t, false, nil)
	root := test.Folder
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	runs := 0
	test.AtOnce = 1
	test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs == 10 {
			stop()
			return nil, ctx.Err()
		}
		return writer(ctx, job)
	}
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = test.Play(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, test.Close())
	assert.DirExists(t, test.Folder, "it has results")

	// The person works on, looks at the test, and tries --again. It keeps the project as it was, and no run is lost.
	write(t, test.Suite.Project, "README.md", "Another shop.\n")
	write(t, test.Runs, "left/by/a/crash", "x")
	folder := test.Folder
	test.Folder = root
	require.NoError(t, test.Check(t.Context()))
	said := []string{}
	test.Say = func(line string) { said = append(said, line) }
	_, err = test.Prepare(t.Context(), true)
	require.NoError(t, err)
	assert.Equal(t, folder, test.Folder)
	assert.Equal(t, []string{
		"This goes on with the test from before: 9 runs are done, with the project as it was then.",
		"Getting the packages that the project needs. This can take a minute.",
	}, said)
	assert.NoFileExists(t, filepath.Join(test.Runs, "left/by/a/crash"))
	second := *test
	second.Folder = root
	_, err = second.Prepare(t.Context(), false)
	require.ErrorIs(t, err, skilltest.ErrBusy)
	require.ErrorIs(t, forgetAll(test.Data), skilltest.ErrBusy)
	assert.DirExists(t, test.Runs)
	require.NoError(t, test.Check(t.Context()), "a check is no danger for a test that runs")
	text, err := os.ReadFile(filepath.Join(test.project, "README.md"))
	require.NoError(t, err)
	assert.Equal(t, "A shop.\n", string(text))
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 64, r.Runs)
	assert.Equal(t, 65, runs, "no run is done twice")
	require.NoError(t, test.Close())
	require.NoError(t, forgetAll(test.Data))
	assert.NoDirExists(t, folder)
}

func TestPlay_SkillChanges(t *testing.T) {
	t.Parallel()
	for name, isPersonal := range map[string]bool{"of the project": false, "of the person": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test, runs := ready(t, isPersonal, nil), 0
			place := test.Skill.Folder
			test.AtOnce = 1
			test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
				if runs++; runs == 3 {
					write(t, place, "more.md", "more")
				}
				write(t, place, ".DS_Store", strings.Repeat("x", runs)) // Finder does this.
				return writer(ctx, job)
			}
			root := test.Folder
			_, err := test.Prepare(t.Context(), false)
			require.NoError(t, err)
			_, err = test.Play(t.Context())
			if !isPersonal {
				assert.NoError(t, err, "the runs have the skill from the copy")
				return
			}
			require.ErrorIs(t, err, ErrChanged)
			assert.Equal(t, 3, runs, "no run is done in vain")
			require.NoError(t, test.Close())
			require.NoError(t, os.Remove(filepath.Join(place, "more.md")))
			write(t, place, ".SKILL.md.swp", "an editor has it open")
			old := test.Folder
			test.Folder = root
			runs = 3
			_, err = test.Prepare(t.Context(), false)
			require.NoError(t, err)
			assert.Equal(t, old, test.Folder)
			r, err := test.Play(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []int{64, 65}, []int{r.Runs, runs}, "the one that saw the change is done again")
		})
	}
}

// TestPlay_Again starts anew after a test that can't go on.
func TestPlay_Again(t *testing.T) {
	t.Parallel()
	test, isBroken := ready(t, false, nil), true
	root, saw := test.Folder, skilltest.Broken("")
	test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		a, err := writer(ctx, job)
		if isBroken {
			a.Broken, a.Why, a.Answer = saw, "the sandbox is not there", "the-secret"
		}
		return a, err
	}
	prepare := func(isAgain bool) error {
		test.Folder = root
		_, err := test.Prepare(t.Context(), isAgain)
		if err == nil {
			_, err = test.Play(t.Context())
		}
		require.NoError(t, test.Close())
		return err
	}
	saw = skilltest.Stopped
	err := prepare(false)
	require.ErrorIs(t, err, skilltest.ErrOver)
	assert.ErrorContains(t, err, "stopped the sandbox is not there")
	assert.ErrorContains(t, err, "broke 3 times")
	again := prepare(false)
	require.ErrorIs(t, again, skilltest.ErrOver)
	assert.Equal(t, err.Error(), again.Error(), "it says the same reason")
	saw = skilltest.SawSecret
	require.ErrorIs(t, prepare(true), skilltest.ErrLock)
	require.ErrorIs(t, prepare(false), skilltest.ErrOver)
	stays, err := filepath.Glob(filepath.Join(test.Folder, "runs", "*"))
	require.NoError(t, err)
	assert.Empty(t, stays, "nothing of a run that saw a secret is kept")
	isBroken = false
	require.NoError(t, prepare(true))
	last := test.Folder
	test.Folder = root
	r, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	require.NotNil(t, r, "the last one counts")
	assert.Equal(t, last, test.Folder)
}

// TestPlay_Fair has an agent that does each task on both sides, but breaks once, runs out of time once, and leaves a
// closed folder and a secret behind.
func TestPlay_Fair(t *testing.T) {
	t.Parallel()
	test := ready(t, false, nil)
	person, err := skilltest.ReadPerson([]string{"SHOP_TOKEN=correct&horse<battery>staple"}, test.Home)
	require.NoError(t, err)
	test.Person, test.AtOnce = person, 1
	hasBroken, wasLate := false, false
	test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		with := job.Expect.With
		job.Expect.With = true
		a, err := writer(ctx, job)
		a.Opened, a.Answer = with, "correct&horse<battery>staple"
		closed := filepath.Join(job.Lock.Run, "node_modules")
		require.NoError(t, os.MkdirAll(filepath.Join(closed, "x"), 0o700))
		require.NoError(t, os.Chmod(closed, 0o500)) //nolint:gosec // G302: this is the point.
		switch {
		case !strings.Contains(job.Prompt, "version 3") || !with:
		case !hasBroken:
			hasBroken, a.Broken = true, skilltest.Stopped
		case !wasLate:
			wasLate, a.End = true, skilltest.EndTime
		}
		return a, err
	}
	_, err = test.Prepare(t.Context(), false)
	require.NoError(t, err)
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	assert.InDelta(t, 1, r.Verdict.PassedWithout, 0, "the files of the skill are no change of the run")
	assert.Equal(t, verdict.NotNeeded, r.Verdict.Word)
	assert.Equal(t, TaskCount{Name: "note-3", RunsWithout: 4, Runs: 4, Without: 4, With: 3, Opened: 4}, r.Verdict.Tasks[3])
	assert.Equal(t, []int{65, 1}, []int{r.Runs, r.Broken})
	assert.InDelta(t, 65*0.07, r.Dollars, 0.001)
	assert.NoDirExists(t, test.Runs)
	stays, err := filepath.Glob(filepath.Join(test.Folder, "runs", "*.json"))
	require.NoError(t, err)
	assert.Len(t, stays, 65)
	for _, name := range stays {
		text, err := os.ReadFile(name)
		require.NoError(t, err)
		require.NotContains(t, string(text), "staple")
	}
}

// TestPlay_Link has a skill that is a link into a folder which the lock closes. Claude Code reads its text itself, but
// no run can read more files there.
func TestPlay_Link(t *testing.T) {
	t.Parallel()
	test := ready(t, true, nil)
	place, target := filepath.Join(test.Home, ".claude/skills/release-notes"), filepath.Join(test.Home, ".agents/skills/release-notes")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
	require.NoError(t, os.Rename(place, target))
	require.NoError(t, os.Symlink(target, place))
	var err error
	test.Skill, err = test.Suite.Find(test.Person.Config)
	require.NoError(t, err)
	runs := 0
	test.AtOnce = 1
	test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		assert.Equal(t, !job.Expect.With, slices.Contains(job.Lock.Closed, target))
		if runs++; runs == 5 { // Now the link leads to a copy with the same text.
			other := filepath.Join(test.Home, "other")
			write(t, other, "SKILL.md", skillText)
			require.NoError(t, os.Remove(place))
			require.NoError(t, os.Symlink(other, place))
		}
		return writer(ctx, job)
	}
	_, err = test.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = test.Play(t.Context())
	require.ErrorIs(t, err, ErrChanged)
	assert.Equal(t, 5, runs)
	require.NoError(t, test.Close())

	write(t, target, "more.md", "More about it.\n")
	require.ErrorContains(t, test.Check(t.Context()), "such as more.md")
	test.Skill.Folder = test.Home
	require.ErrorContains(t, test.Check(t.Context()), "which has "+test.Home+" in it")
}

// TestPrepare_Known has a package with an example of the skill. A run that shows that line did not see the skill.
func TestPrepare_Known(t *testing.T) {
	t.Parallel()
	const example = "import { notes } from '@shop/notes-with-a-long-name'"
	test := ready(t, false, nil)
	place := filepath.Join(test.Suite.Project, ".claude/skills/release-notes/SKILL.md")
	require.NoError(t, os.WriteFile(place, []byte(skillText+"\n```js\n"+example+"\n```\n"), 0o600))
	write(t, test.Suite.Project, ".gitignore", "node_modules/\n")
	write(t, test.Suite.Project, "node_modules/other/index.js", example+"\n")
	var err error
	test.Skill, err = test.Suite.Find(test.Person.Config)
	require.NoError(t, err)
	require.Contains(t, skilltest.LinesOf(test.Skill.Text), example)
	_, err = test.Prepare(t.Context(), false)
	require.NoError(t, err)
	assert.NotEmpty(t, test.lines)
	assert.NotContains(t, test.lines, example)
	require.NoError(t, test.Close())
}

// TestPlay_Sums has a go.work.sum in Git that lacks lines. The runs get them, and that is no change of a run.
func TestPlay_Sums(t *testing.T) {
	t.Parallel()
	home := newHome(t)
	project := filepath.Join(home, "shop")
	const old = "corp.example/old v1.0.0 h1:old=\n"
	for name, text := range map[string]string{
		"go.mod": "module shop\n\ngo 1.24\n", "shop.go": "package shop\n", "go.work": "go 1.24\n\nuse (\n\t.\n\t./docks\n)\n", "go.work.sum": old,
		"docks/go.mod":   "module docks\n\ngo 1.24\n\nrequire github.com/pmezard/go-difflib v1.0.1-0.20181226105442-5d4384ee4fb2\n",
		"docks/docks.go": "package docks\n\nimport _ \"github.com/pmezard/go-difflib/difflib\"\n",
	} {
		write(t, project, name, text)
	}
	test := readyIn(t, home, false, nil)
	test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		text, err := os.ReadFile(filepath.Join(job.Lock.Run, "go.work.sum"))
		if err == nil && !strings.Contains(string(text), old+"github.com/pmezard/go-difflib v1.0.1-") {
			err = errors.New("the runs lack the lines: " + string(text))
		}
		if err != nil {
			return nil, err
		}
		return writer(ctx, job)
	}
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = test.Play(t.Context())
	require.NoError(t, err)
	stays, err := filepath.Glob(filepath.Join(test.Folder, "runs", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, stays)
	for _, name := range stays {
		text, err := os.ReadFile(name)
		require.NoError(t, err)
		one := &kept{}
		require.NoError(t, json.Unmarshal(text, one))
		assert.Len(t, one.Changed, 1)
		assert.NotContains(t, one.Changed, "go.work.sum")
	}
	require.NoError(t, test.Close())
	text, err := os.ReadFile(filepath.Join(project, "go.work.sum"))
	require.NoError(t, err)
	assert.Equal(t, old, string(text), "the file of the person changed")
}

func TestPrepare_Refuses(t *testing.T) {
	t.Parallel()
	for want, change := range map[string]func(*Test){
		"not the full name of a model": func(test *Test) { test.Model = "sonnet" },
		"has the data folder of Continua in it": func(test *Test) {
			test.Data = filepath.Join(test.Suite.Project, ".continua")
		},
		"has your home folder in it": func(test *Test) { test.Suite.Project = test.Home },
		"has the text of the skill too": func(test *Test) {
			write(t, test.Suite.Project, "docs/notes.md", test.Skill.Text)
		},
		"lets commands out": func(test *Test) {
			write(t, test.Suite.Project, ".claude/settings.json", `{"sandbox":{"excludedCommands":["docker"]}}`)
		},
	} {
		test := ready(t, true, nil)
		write(t, test.Home, ".claude/skills/release-notes/SKILL.md", skillText+"A second line of the skill that is long enough to be known.\n")
		skill, err := test.Suite.Find(test.Person.Config)
		require.NoError(t, err)
		test.Skill = skill
		change(test)
		_, err = test.Prepare(t.Context(), false)
		require.ErrorContains(t, err, want, want)
		require.NoError(t, test.Close())
		assert.NoDirExists(t, test.Runs, want)
	}

	test := ready(t, false, nil)
	place := filepath.Join(test.Suite.Project, ".claude/skills/release-notes")
	outside := filepath.Join(test.Home, "elsewhere")
	require.NoError(t, os.Rename(place, outside))
	require.NoError(t, os.Symlink(outside, place))
	require.NoError(t, exec.CommandContext(t.Context(), "git", "-C", test.Suite.Project, "add", "-A").Run())
	_, err := test.Prepare(t.Context(), false)
	require.ErrorContains(t, err, "does not have the skill")

	test = ready(t, false, nil)
	require.NoError(t, os.RemoveAll(filepath.Join(test.Suite.Project, ".git")))
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", test.Suite.Project).Run())
	require.NoError(t, Save(test.Data, "notes", test.Suite))
	require.ErrorContains(t, test.Check(t.Context()), "at least one commit")
}

// TestPlay_IgnoredAbove has a project in a folder of a repository, whose rules are above it. What they leave out is no
// change of a run.
func TestPlay_IgnoredAbove(t *testing.T) {
	t.Parallel()
	test := ready(t, true, func(s *Suite) {
		for i := range s.Tasks {
			s.Tasks[i].Checks = append(s.Tasks[i].Checks, Check{Only: []string{"notes/"}})
		}
	})
	repository := test.Suite.Project
	write(t, repository, ".gitignore", "/apps/web/dist\n")
	test.Suite.Project = filepath.Join(repository, "apps", "web")
	write(t, test.Suite.Project, "README.md", "The web app.\n")
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(test.Suite.Project, "dist"))) // The copies do not have it.
	require.NoError(t, exec.CommandContext(t.Context(), "git", "-C", repository, "add", "-A").Run())
	test.AtOnce = 1
	test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		write(t, job.Lock.Run, "dist/app.js", "made")
		write(t, repository, ".gitignore", "") // The person works on.
		return writer(ctx, job)
	}
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	assert.Equal(t, verdict.Helps, r.Verdict.Word)
}

// TestPlay_NotDone has runs that Claude Code could not do at first. They are no reason to keep an old copy of the project.
func TestPlay_NotDone(t *testing.T) {
	t.Parallel()
	test := ready(t, false, nil)
	root, saw := test.Folder, skilltest.Failed
	test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if saw != "" {
			return &skilltest.Attempt{Broken: saw}, nil
		}
		return writer(ctx, job)
	}
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = test.Play(t.Context())
	require.ErrorIs(t, err, skilltest.ErrPaused)
	write(t, test.Suite.Project, "README.md", "Another shop.\n")
	require.NoError(t, test.Close())
	for _, saw = range []skilltest.Broken{skilltest.NoResult, skilltest.NoResult, ""} { // No sign-in, too little memory, all well.
		test.Folder = root
		_, err = test.Prepare(t.Context(), false)
		require.NoError(t, err)
		text, err := os.ReadFile(filepath.Join(test.project, "README.md"))
		require.NoError(t, err)
		assert.Equal(t, "Another shop.\n", string(text))
		_, err = test.Play(t.Context())
		if saw == "" {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, skilltest.ErrPaused)
		}
		require.NoError(t, test.Close())
	}
}

func TestPlay_Requests(t *testing.T) {
	t.Parallel()
	test := ready(t, false, func(s *Suite) { s.Tasks, s.Requests = nil, requests() })
	test.Do = func(_ context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		assert.True(t, job.Expect.With)
		assert.Positive(t, job.OnlyOpening)
		return &skilltest.Attempt{End: skilltest.EndLooked, Opened: strings.HasPrefix(job.Prompt, "named")}, nil
	}
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	assert.Nil(t, r.Verdict)
	assert.Equal(t, verdict.OnlyNamed, r.Opening.Reach)
	assert.Len(t, r.Opening.Requests, 22)
	assert.Contains(t, r.Text(), "only when the request has the words of its description")
}

func TestFind(t *testing.T) {
	test := ready(t, false, nil)
	config := filepath.Join(test.Home, ".claude")
	write(t, config, "skills/release-notes/SKILL.md", skillText)
	_, err := test.Suite.Find(config)
	assert.ErrorContains(t, err, "nobody could say which one")
	write(t, test.Suite.Project, ".claude/skills/mine/SKILL.md", "---\nname: mine\ndisable-model-invocation: true\n---\nText\n")
	test.Suite.Skill = "mine"
	_, err = test.Suite.Find(config)
	assert.ErrorContains(t, err, "only you can start")
	test.Suite.Skill = "other"
	_, err = test.Suite.Find(config)
	assert.ErrorContains(t, err, "there is no skill other")
}

func TestWords(t *testing.T) {
	for _, word := range []verdict.Word{verdict.Helps, verdict.Hurts, verdict.NotNeeded, verdict.CantTell, verdict.NotTested} {
		assert.NotEmpty(t, words[word], word)
	}
	for _, reason := range []verdict.Reason{
		verdict.Broken, verdict.NeverOpened, verdict.RarelyOpened, verdict.TooEasy, verdict.TooHard, verdict.OneTask, verdict.NoGap, verdict.NotAgain, verdict.Breaks, verdict.Unclear,
	} {
		assert.NotEmpty(t, reasons[reason], reason)
	}
	for _, reach := range []verdict.Reach{verdict.Opens, verdict.Sometimes, verdict.Rarely, verdict.OnlyNamed, verdict.NoReach} {
		assert.NotEmpty(t, reaches[reach], reach)
	}
	said := make([]string, 0, 4)
	for _, price := range []verdict.Price{verdict.Dearer, verdict.Cheaper, verdict.SamePrice, verdict.UnclearPrice} {
		said = append(said, costText(&verdict.Cost{Price: price, Share: -0.2}))
	}
	slices.Sort(said)
	assert.Len(t, slices.Compact(said), 4)
}
