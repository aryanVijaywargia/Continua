package skillsuite

import (
	"context"
	"encoding/json"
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
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return readyIn(t, home, isPersonal, change)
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
		Folder: filepath.Join(data, FolderName, "notes"), Runs: filepath.Join(home, ".cache", "1234"), AtOnce: 3, Say: func(string) {},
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
			r, err := test.Play(t.Context())
			require.NoError(t, err)
			assert.Equal(t, verdict.Helps, r.Verdict.Word)
			assert.Equal(t, verdict.Helps, r.Verdict.First)
			assert.Equal(t, 64, r.Runs, "two rounds")
			assert.Equal(t, TaskCount{Name: "note-0", Runs: 2, Without: 0, With: 2, Opened: 2}, r.Verdict.Tasks[0])
			assert.Equal(t, verdict.SamePrice, r.Verdict.Cost.Price)
			for _, want := range []string{"The skill helps with these tasks.", "New runs showed the same again.", "64 runs with Claude Code 2.1.356"} {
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
			test.Folder = root
			last, err = test.Prepare(t.Context(), false)
			require.NoError(t, err)
			require.NotNil(t, last)
			assert.Equal(t, r.Text(), last.Text(), "the report is the same from the file")
			test.Folder = root
			last, err = test.Prepare(t.Context(), true)
			require.NoError(t, err)
			assert.Nil(t, last)
			assert.NotEqual(t, finished, test.Folder)
			require.NoError(t, test.Forget())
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
	require.NoError(t, test.Forget())
	assert.DirExists(t, test.Folder, "it has results")

	// The person works on. The test keeps the project as it was.
	write(t, test.Suite.Project, "README.md", "Another shop.\n")
	test.Folder = root
	_, err = test.Prepare(t.Context(), false)
	require.NoError(t, err)
	text, err := os.ReadFile(filepath.Join(test.project, "README.md"))
	require.NoError(t, err)
	assert.Equal(t, "A shop.\n", string(text))
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 64, r.Runs)
	assert.Equal(t, 65, runs, "no run is done twice")
}

func TestPlay_SkillChanges(t *testing.T) {
	t.Parallel()
	test := ready(t, true, nil)
	test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		write(t, test.Home, ".claude/skills/release-notes/more.md", "more")
		return writer(ctx, job)
	}
	test.AtOnce = 1
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = test.Play(t.Context())
	assert.ErrorContains(t, err, "the skill was changed")
	assert.NoFileExists(t, filepath.Join(test.Folder, resultName))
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
	test.Suite.Skill = "other"
	_, err = test.Suite.Find(config)
	assert.ErrorContains(t, err, "there is no skill other")
}

func TestWords(t *testing.T) {
	for _, word := range []verdict.Word{verdict.Helps, verdict.Hurts, verdict.NotNeeded, verdict.CantTell, verdict.NotTested} {
		assert.NotEmpty(t, words[word], word)
	}
	for _, reason := range []verdict.Reason{
		verdict.Broken, verdict.NeverOpened, verdict.RarelyOpened, verdict.TooEasy, verdict.TooHard, verdict.OneTask, verdict.NoGap, verdict.NotAgain, verdict.Unclear,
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
