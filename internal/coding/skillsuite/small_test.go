package skillsuite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

// easyFor is a writer that knows the form in some tasks without the skill too.
func easyFor(files ...string) Agent {
	return func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		with := job.Expect.With
		for _, file := range files {
			job.Expect.With = job.Expect.With || strings.Contains(job.Prompt, file)
		}
		a, err := writer(ctx, job)
		if a != nil {
			a.Opened = with
		}
		return a, err
	}
}

// TestPlay_Small does a small test, then the long one of the same skill.
func TestPlay_Small(t *testing.T) {
	t.Parallel()
	test := ready(t, false, func(s *Suite) { s.Requests = requests() })
	root := test.Folder
	require.NoError(t, Save(test.Data, "notes", test.Suite))
	know := func() *Known {
		t.Helper()
		tests, err := List(test.Data, test.Person.Config)
		require.NoError(t, err)
		require.Len(t, tests, 1)
		return &tests[0]
	}
	k := know()
	assert.Equal(t, []any{Ready, "continua skills test notes", Runs{Fewest: 8, Usual: 24, Most: 29}}, []any{k.State, k.Command(), k.Runs()})
	play := func(thorough bool, do Agent) *Report {
		t.Helper()
		test.Folder, test.Thorough, test.Do = root, thorough, do
		last, err := test.Prepare(t.Context(), false)
		require.NoError(t, err)
		require.Nil(t, last)
		r, err := test.Play(t.Context())
		require.NoError(t, err)
		require.NoError(t, test.Close())
		return r
	}
	said := []string{}
	test.Say = func(line string) { said = append(said, line) }
	r := play(false, easyFor("0.md", "1.md", "2.md"))
	assert.Nil(t, r.Opening, "it leaves the requests out")
	assert.Equal(t, verdict.Helps, r.Verdict.Word)
	assert.Equal(t, verdict.SmallCount{Right: 3, Rescued: 5, Held: 5}, *r.Verdict.Small)
	assert.Equal(t, 8+5+5+3, r.Runs)
	assert.Equal(t, TaskCount{Name: "note-0", RunsWithout: 1, Without: 1, Runs: 1, With: 1, Opened: 1}, r.Verdict.Tasks[0])
	assert.Equal(t, TaskCount{Name: "note-7", RunsWithout: 2, Runs: 1, With: 1, Opened: 1}, r.Verdict.Tasks[7])
	text := strings.Join(said, "\n")
	assert.Contains(t, text, "Small test: 1 of 8 runs are done, after ")
	assert.Contains(t, text, "5 of 8 tasks went wrong without the skill. Now the same ones with it.")
	assert.Contains(t, text, "The skill made the difference in 5 tasks. Now the 3 that were right without it, to see that it breaks nothing there.")
	assert.NotContains(t, text, "no clear answer")
	for _, want := range []string{
		"Keep it.\nThe skill helps with these tasks.\n", "5 of 8 tasks went wrong without it. With it, 5 came right, each time that it was tried.",
		"note-7               0 of 2 / 1 of 1", "in at most 1 of 40 tests", "tried only once with it", "21 runs with Claude Code",
	} {
		assert.Contains(t, r.Text(), want)
	}
	assert.NotContains(t, r.Text(), "%", "the runs say nothing about the size")
	k = know()
	assert.Equal(t, []any{Finished, "continua skills test notes --again"}, []any{k.State, k.Command()})
	require.Len(t, k.Results, 1)
	assert.Equal(t, r.Text(), k.Results[0].Text())
	assert.Equal(t, "continua skills test notes --model claude-opus-5-6 --again", k.Again(&k.Results[0]))
	assert.Equal(t, "continua skills test notes --model claude-opus-5-6 --thorough", k.LongTest(&k.Results[0].Report))

	// The long test is another one, and its result does not take the place of that of the small one.
	runs := 0
	test.Folder, test.Thorough = root, true
	test.AtOnce, test.Do = 1, func(context.Context, *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs > 2 {
			return nil, skilltest.ErrPaused
		}
		return &skilltest.Attempt{End: skilltest.EndLooked}, nil
	}
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = test.Play(t.Context())
	require.ErrorIs(t, err, skilltest.ErrPaused)
	require.NoError(t, test.Close())
	k = know()
	assert.Equal(t, []any{Started, 2, "continua skills test notes --thorough", Runs{Fewest: 54, Most: 170}}, []any{k.State, k.Done, k.Command(), k.Runs()})
	test.AtOnce = 3
	r = play(true, writer)
	assert.Nil(t, r.Verdict.Small)
	assert.NotNil(t, r.Opening)
	assert.Contains(t, r.Text(), "Keep it.\nThe skill helps with these tasks.\nIt did better in 8 of 8 tasks.")
	k = know()
	require.Len(t, k.Results, 2)
	assert.Equal(t, []bool{false, true}, []bool{k.Results[0].IsSmall(), k.Results[1].IsSmall()})
	assert.Equal(t, "continua skills test notes --model claude-opus-5-6 --thorough --again", k.Again(&k.Results[0]))
	assert.Empty(t, k.LongTest(&k.Results[1].Report), "the long test is done")
}

// TestPlay_SameCheck has a task that nobody can do right, and an agent that reads another skill too.
func TestPlay_SameCheck(t *testing.T) {
	t.Parallel()
	test := ready(t, false, nil)
	test.Thorough = false
	easy := easyFor("0.md", "1.md", "2.md", "3.md", "4.md", "5.md", "6.md")
	test.Do = func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		is := strings.Contains(job.Prompt, "7.md")
		job.Expect.With = job.Expect.With && !is
		a, err := easy(ctx, job)
		if a != nil && is {
			a.Others = []string{"style"}
		}
		return a, err
	}
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	require.NoError(t, test.Close())
	last := &r.Verdict.Tasks[7]
	assert.Equal(t, test.Suite.Tasks[7].Checks[0].Text(), last.SameCheck)
	assert.Contains(t, r.Text(), "1 of 8 tasks went wrong in each run at the same check, with the skill and without it: note-7 ("+last.SameCheck+")")
	assert.Contains(t, r.Text(), "style in 1 of 8 runs without this one and 1 of 1 run with it")
}

// TestEnd_Older reads a report from before the small test.
func TestEnd_Older(t *testing.T) {
	t.Parallel()
	test := &Test{Folder: t.TempDir()}
	old := `{"model":"claude-opus-5-6","verdict":{"word":"helps","tasks":[{"name":"a","runs":4,"without":1,"with":4,"opened":4}]}}`
	require.NoError(t, os.WriteFile(filepath.Join(test.Folder, resultName), []byte(old), 0o600))
	r, _, err := test.end()
	require.NoError(t, err)
	assert.Equal(t, TaskCount{Name: "a", RunsWithout: 4, Runs: 4, Without: 1, With: 4, Opened: 4}, r.Verdict.Tasks[0])
	assert.False(t, r.IsSmall())
	k := &Known{Name: "notes"}
	assert.Empty(t, k.LongTest(r))
	r.Verdict.Word = verdict.NotTested
	assert.Equal(t, "continua skills test notes --model claude-opus-5-6 --thorough --again", k.Again(&Result{Report: *r}), "it stays a long test")
	r.Versions = []string{"2.1.356", "2.1.357"}
	assert.Contains(t, r.Notes()[1], "changed its version during the test")
}

func TestStepText(t *testing.T) {
	t.Parallel()
	step := func(with bool, number int) []verdict.Next { return []verdict.Next{{With: with, Number: number}} }
	assert.Empty(t, stepText(&verdict.SmallCount{}, 8, step(false, 1)))
	assert.Equal(t, "1 of 8 tasks went wrong without the skill. Now the same one with it.", stepText(&verdict.SmallCount{Right: 7}, 8, step(true, 1)))
	assert.Equal(t, "So far the skill made the difference in 4 tasks. Now the same ones again without it, because it can be luck.",
		stepText(&verdict.SmallCount{Right: 4, Rescued: 4, Held: 4}, 8, step(false, 2)))
	assert.Equal(t, "So far the skill made the difference in 1 task. Now the same one again with it, because it can be luck.",
		stepText(&verdict.SmallCount{Right: 4, Rescued: 4, Held: 1}, 8, step(true, 2)))
	assert.Contains(t, stepText(&verdict.SmallCount{Right: 1, Rescued: 6, Held: 6}, 8, step(true, 1)), "Now the one that was right without it")
}

func TestReport_Warning(t *testing.T) {
	t.Parallel()
	r := &Report{Refused: 7, Verdict: &Verdict{Word: verdict.Helps, Tasks: make([]TaskCount, 8)}}
	assert.Empty(t, r.Warning())
	assert.Contains(t, r.Notes()[1], "this test is not fair to it", "a report from before it was looked at")
	r.LockMatters = ptr(false)
	assert.Empty(t, r.Warning())
	assert.Equal(t, "The lock refused 7 calls of the agent. The answer does not depend on that.", r.Notes()[1])
	r.LockMatters = ptr(true)
	assert.Contains(t, r.Warning(), "this answer can be wrong")
	assert.Contains(t, r.Text(), r.Warning())
	assert.Equal(t, "The lock refused 7 calls of the agent.", r.Notes()[1])
}

func TestSmallSays(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		word    verdict.Word
		reasons []verdict.Reason
		count   verdict.SmallCount
		advice  Advice
		says    []string
		limit   string
	}{
		"all right": {
			verdict.NotNeeded, []verdict.Reason{verdict.TooEasy}, verdict.SmallCount{Right: 8}, Drop,
			[]string{"The skill is not needed for these tasks.", "All 8 tasks were right without it at the first try.", "Are they like your real work? If that is harder, this says nothing about it."},
			"with --thorough",
		},
		"one stays wrong": {
			verdict.NotNeeded, nil, verdict.SmallCount{Right: 7}, Drop,
			[]string{"The agent does these tasks as well without the skill.", "1 of 8 tasks went wrong without it, and with it again."},
			"in about 1 of 10 tests",
		},
		"most stay wrong": {
			verdict.CantTell, []verdict.Reason{verdict.TooHard}, verdict.SmallCount{Right: 2}, NotSure,
			[]string{
				"This test can't tell if the skill helps.",
				"Most tasks went wrong with it and without it. Look at why. If they need something that the runs do not have, or a check is wrong, the tasks are at fault and not the skill.",
				"6 of 8 tasks went wrong without it, and with it all of them again.",
			},
			"Repair the tasks first",
		},
		"two without an opening": {
			verdict.NotNeeded, nil, verdict.SmallCount{Right: 4, Unopened: 2}, Drop,
			[]string{
				"The agent does these tasks as well without the skill.", "4 of 8 tasks went wrong without it.",
				"2 came right in a run with it in which the agent did not open it, so that says nothing for it.",
			},
			"would not see that the skill does harm",
		},
		"by chance": {
			verdict.CantTell, []verdict.Reason{verdict.Unclear}, verdict.SmallCount{Right: 3, Rescued: 3}, NotSure,
			[]string{"This test can't tell if the skill helps.", "Chance can explain the difference.", "5 of 8 tasks went wrong without it. With it, 3 came right at the first try, but further runs did not confirm it."},
			"sees only a large difference",
		},
		"never opened": {
			verdict.NotTested, []verdict.Reason{verdict.NeverOpened}, verdict.SmallCount{Right: 3}, NotSure,
			[]string{"The skill was not tested.", "The agent never opened it. Its description may not say when to use it."},
			"Repair the description of the skill first",
		},
		"breaks": {
			verdict.CantTell, []verdict.Reason{verdict.Breaks}, verdict.SmallCount{Right: 5, Rescued: 3, Held: 3, Broke: 2}, NotSure,
			[]string{
				"This test can't tell if the skill helps.", "It makes some tasks right, and others that work without it go wrong with it.",
				"3 of 8 tasks went wrong without it. With it, 3 came right, each time that it was tried.", "2 of 8 tasks that worked without it went wrong with it.",
			}, "",
		},
		"broken": {
			verdict.NotTested, []verdict.Reason{verdict.Broken}, verdict.SmallCount{}, NotSure,
			[]string{"The skill was not tested.", "Too many runs broke, or many more on one side."}, "",
		},
	} {
		v := &Verdict{Word: tt.word, Reasons: tt.reasons, Small: &tt.count, Tasks: make([]TaskCount, 8)}
		assert.Equal(t, tt.says, v.Says(), name)
		assert.Equal(t, tt.advice, v.Advice(), name)
		assert.Contains(t, strings.Join(v.Limits(), "\n"), tt.limit, name)
		wantsMore := strings.Contains(strings.Join(v.Limits(), ""), "--thorough")
		assert.Equal(t, wantsMore || v.Advice() == Keep, v.wantsMore(), name)
		text, err := json.Marshal(v)
		require.NoError(t, err)
		again := &Verdict{}
		require.NoError(t, json.Unmarshal(text, again))
		assert.Equal(t, v.Says(), again.Says(), name)
	}
	assert.Empty(t, (&Verdict{Word: verdict.Helps}).Limits(), "a long test")
}

// TestReport_SameCheckAndOthers has a task that goes wrong at one check on both sides, and one that does not.
func TestReport_SameCheckAndOthers(t *testing.T) {
	s := &Suite{}
	for _, name := range []string{"both", "other-check", "helped", "one-side", "late"} {
		s.Tasks = append(s.Tasks, Task{Name: name, Checks: []Check{{Has: "a"}, {File: "b.md", Matches: "b" + strings.Repeat("c", 200)}}})
	}
	run := func(task string, with bool, check int, others ...string) skilltest.Result {
		return skilltest.Result{Spec: skilltest.Spec{Task: task, With: with}, Passed: check == 0, FailedCheck: check, Others: others}
	}
	broken := run("both", true, 1, "never")
	broken.Broken = skilltest.Failed
	late := run("late", true, 0)
	late.Passed = false // It did not come to its end.
	results := []skilltest.Result{
		run("both", false, 2, "style", "go"), run("both", true, 2, "style"), broken,
		run("other-check", false, 1, "style"), run("other-check", true, 2),
		run("helped", false, 1), run("helped", true, 0),
		run("one-side", false, 1),
		run("late", false, 1), late,
	}
	r := &Report{Verdict: &Verdict{Word: verdict.CantTell, Tasks: s.countTasks(results), Small: &verdict.SmallCount{}}}
	assert.Empty(t, r.othersText(), "an old report")
	r.countOthers(nil)
	assert.Equal(t, "Continua did not see the agent open another skill in these runs.", r.othersText())
	r.countOthers(results)
	assert.Equal(t, "The agent also opened other skills: style in 2 of 5 runs without this one and 1 of 4 runs with it, go in 1 of 5 runs without this one. What it did right can come from there.", r.othersText())
	assert.Contains(t, r.Notes(), r.othersText())

	for _, task := range r.Verdict.Tasks {
		assert.Equal(t, task.Name == "both", task.SameCheck != "", task.Name)
	}
	assert.Contains(t, r.Warning(), "1 of 5 tasks went wrong in each run at the same check, with the skill and without it: both (b.md matches bccc")
	assert.Contains(t, r.Warning(), "c…). Look at this check: it can refuse good answers, or the agent needs the skill there and did not open it.")
	r.Verdict.Tasks[0].Opened = 1
	assert.Contains(t, r.Warning(), "good answers, or the skill does not say this clearly.")
	r.Verdict.First = verdict.Helps
	assert.Contains(t, r.Warning(), "went wrong in each run of the second round at the same check")
	r.LockMatters = ptr(true)
	assert.Contains(t, r.Warning(), "can be wrong. 1 of 5 tasks")
}
