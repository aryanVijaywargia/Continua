package skillsuite

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

// TestList follows one test through all its states.
func TestList(t *testing.T) {
	t.Parallel()
	test := ready(t, true, nil)
	test.AtOnce = 1
	root := test.Folder
	know := func() *Known {
		t.Helper()
		tests, err := List(test.Data, test.Person.Config)
		require.NoError(t, err)
		require.Len(t, tests, 1)
		return &tests[0]
	}
	tests, err := List(test.Data, test.Person.Config)
	require.NoError(t, err)
	assert.Empty(t, tests)
	require.NoError(t, Save(test.Data, "notes", test.Suite))
	assert.Equal(t, Ready, know().State)

	play := func(isAgain bool, do Agent) (*Report, error) {
		test.Folder, test.Do = root, do
		_, err := test.Prepare(t.Context(), isAgain)
		require.NoError(t, err)
		r, err := test.Play(t.Context())
		require.NoError(t, test.Close())
		return r, err
	}
	runs := 0
	breaks := func(broken skilltest.Broken) Agent {
		return func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
			a, err := writer(ctx, job)
			if runs++; runs > 5 {
				a.Broken = broken
			}
			return a, err
		}
	}
	_, err = play(false, breaks(skilltest.Failed))
	require.ErrorIs(t, err, skilltest.ErrPaused)
	assert.Equal(t, []any{Started, 5}, []any{know().State, know().Done})
	_, err = play(false, breaks(skilltest.Stopped))
	require.ErrorIs(t, err, skilltest.ErrOver)
	assert.Equal(t, Over, know().State)
	assert.Contains(t, know().Why, "broke 3 times")

	r, err := play(true, writer)
	require.NoError(t, err)
	k := know()
	assert.Equal(t, Finished, k.State)
	require.Len(t, k.Results, 1)
	assert.Equal(t, r.Text(), k.Results[0].Text())
	assert.Equal(t, verdict.Helps, k.Results[0].Verdict.Word)
	assert.NotEmpty(t, k.Results[0].Verdict.CostText())

	// A second result of the same model takes the place of the first, and one of another model does not.
	_, err = play(true, writer)
	require.NoError(t, err)
	assert.Len(t, know().Results, 1)
	test.Model = "claude-haiku-4-5"
	_, err = play(false, writer)
	require.NoError(t, err)
	k = know()
	require.Len(t, k.Results, 2)
	assert.Equal(t, "claude-haiku-4-5", k.Results[0].Model)

	assert.Equal(t, "continua skills test notes --model claude-haiku-4-5 --thorough --again", k.Command())

	// Runs that can go on count more than a newer result, and the command names their model.
	runs = 0
	_, err = play(true, breaks(skilltest.Failed))
	require.ErrorIs(t, err, skilltest.ErrPaused)
	test.Model = Model
	_, err = play(true, writer)
	require.NoError(t, err)
	k = know()
	assert.Equal(t, []any{Started, 5, "continua skills test notes --model claude-haiku-4-5 --thorough"}, []any{k.State, k.Done, k.Command()})
	assert.Equal(t, "continua skills test notes --model claude-opus-5-6 --thorough --again", k.Again(&k.Results[0]))

	// After a change, the command starts anew. So nothing is started, and all results are old.
	promise := test.Suite.Promise
	test.Suite.Promise = "Another promise."
	require.NoError(t, Save(test.Data, "notes", test.Suite))
	k = know()
	assert.Equal(t, []any{Changed, true, false, "continua skills test notes"}, []any{k.State, k.Results[0].TestChanged, k.Results[0].SkillChanged, k.Command()})
	r, err = play(false, writer)
	require.NoError(t, err)
	assert.Equal(t, Finished, know().State)
	// The last result of the test as it is now counts, also when another version had one later.
	test.Suite.Promise = promise
	require.NoError(t, Save(test.Data, "notes", test.Suite))
	k = know()
	assert.Equal(t, Started, k.State)
	for i := range k.Results {
		assert.False(t, k.Results[i].TestChanged)
		assert.NotEqual(t, r.FinishedAt.UnixNano(), k.Results[i].FinishedAt.UnixNano())
	}

	write(t, test.Skill.Folder, "SKILL.md", skillText+"More.\n")
	k = know()
	assert.Equal(t, Changed, k.State)
	assert.True(t, k.Results[0].SkillChanged)
	require.NoError(t, os.RemoveAll(test.Skill.Folder))
	k = know()
	assert.Equal(t, Invalid, k.State)
	assert.Contains(t, k.Why, "there is no skill release-notes")
	assert.Len(t, k.Results, 2)
	write(t, root, FileName, "{")
	k = know()
	assert.Equal(t, Invalid, k.State)
	assert.Nil(t, k.Suite)
	assert.Equal(t, []any{"release-notes", 2}, []any{k.SkillName, len(k.Results)}, "the results say which skill it is")
	assert.ErrorContains(t, Save(test.Data, "notes", test.Suite), "nobody can read")
}

func TestList_Checked(t *testing.T) {
	t.Parallel()
	test := ready(t, true, func(s *Suite) { s.Tasks[0].Wrong = s.Tasks[0].Right })
	know := func() *Known {
		t.Helper()
		tests, err := List(test.Data, test.Person.Config)
		require.NoError(t, err)
		require.Len(t, tests, 1)
		return &tests[0]
	}
	require.NoError(t, Save(test.Data, "notes", test.Suite))
	assert.Equal(t, Ready, know().State, "nobody checked it yet")
	require.ErrorIs(t, test.Check(t.Context()), ErrSuite)
	assert.Equal(t, Invalid, know().State)
	assert.Contains(t, know().Why, "note-0: the wrong answer passes")
	test.Suite.Tasks[0].Wrong = map[string]*string{"notes/0.md": ptr("- no\n")}
	require.NoError(t, Save(test.Data, "notes", test.Suite))
	assert.Equal(t, Ready, know().State, "that was another test")
	require.NoError(t, test.Check(t.Context()))
	assert.NoFileExists(t, filepath.Join(test.Folder, checkedName))

	// The project can change after a result too. The command only checks, so it is right also when the fault is gone.
	test.Do = writer
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = test.Play(t.Context())
	require.NoError(t, err)
	require.NoError(t, test.Close())
	assert.Equal(t, Finished, know().State)
	root := filepath.Dir(test.Folder)
	require.ErrorIs(t, noteCheck(t.Context(), root, test.Suite, test.Skill, ErrSuite), ErrSuite)
	k := know()
	assert.Equal(t, []any{Invalid, "continua skills check notes", 1}, []any{k.State, k.Command(), len(k.Results)})
	assert.Regexp(t, `^the check on \d+ \w+ \d{4} found: `, k.Why)
	require.NoError(t, noteCheck(t.Context(), root, test.Suite, test.Skill, nil))
	assert.Equal(t, Finished, know().State)
	result := filepath.Join(test.Folder, resultName)
	require.NoError(t, os.WriteFile(result, []byte("null"), 0o600))
	assert.Equal(t, Over, know().State)
	require.NoError(t, os.Remove(result))
	require.NoError(t, os.Mkdir(result, 0o700))
	k = know()
	assert.Equal(t, []any{Invalid, "release-notes"}, []any{k.State, k.SkillName})
}

func TestAboutOf(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	write(t, folder, FileName, `{"tasks": [{"skill": "no"}], "skill": "notes", "project": "/home/dev/shop",}`)
	skill, project := aboutOf(folder)
	assert.Equal(t, []string{"notes", "/home/dev/shop"}, []string{skill, project})
	write(t, folder, FileName, `["skill"]`)
	skill, _ = aboutOf(folder)
	assert.Empty(t, skill)
}

// TestList_Kinds has an opening check after a verdict of the same model.
func TestList_Kinds(t *testing.T) {
	t.Parallel()
	k := &Known{}
	at := func(hours int) time.Time { return time.Date(2026, 1, 1, hours, 0, 0, 0, time.UTC) }
	k.keep([]Report{
		{Model: "a", FinishedAt: at(4), Opening: &Opening{}},
		{Model: "a", FinishedAt: at(3), Verdict: &Verdict{Word: verdict.NotTested}},
		{Model: "a", FinishedAt: at(2), Verdict: &Verdict{Word: verdict.Helps}},
		{Model: "a", FinishedAt: at(1), Verdict: &Verdict{Word: verdict.Hurts}},
	})
	require.Len(t, k.Results, 2)
	assert.Equal(t, verdict.Helps, k.Results[1].Verdict.Word)
}

func TestMark(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	write(t, folder, "SKILL.md", "a")
	first, err := markOf(folder)
	require.NoError(t, err)
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(folder, "more")))
	second, err := markOf(folder)
	require.NoError(t, err, "a link to a folder has no text")
	assert.NotEqual(t, first, second)
}

func TestSave(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s := notes("/home/dev/shop")
	require.NoError(t, Save(data, "notes", s))
	s.Promise = "Another."
	require.NoError(t, Save(data, "notes", s), "the same test can be repaired")
	text, err := os.ReadFile(filepath.Join(data, FolderName, "notes", FileName))
	require.NoError(t, err)
	is, err := Parse(text)
	require.NoError(t, err)
	assert.Equal(t, s, is)
	s.Project += "/"
	require.NoError(t, Save(data, "notes", s), "it is the same project")
	s.Skill = "other"
	require.ErrorContains(t, Save(data, "notes", s), "another test has the name")
	require.ErrorContains(t, Save(data, "../notes", s), "not the name of a test")

	other := t.TempDir()
	require.NoError(t, os.Symlink(other, filepath.Join(data, FolderName, "link")))
	require.ErrorContains(t, Save(data, "link", s), "is a link")
	write(t, other, "mine", "mine")
	file := filepath.Join(data, FolderName, "notes", checkedName)
	require.NoError(t, os.Symlink(filepath.Join(other, "mine"), file))
	require.NoError(t, replaceFile(filepath.Dir(file), checkedName, []byte("new")))
	text, err = os.ReadFile(filepath.Join(other, "mine"))
	require.NoError(t, err)
	assert.Equal(t, "mine", string(text))
	left, err := filepath.Glob(filepath.Join(filepath.Dir(file), "*.half"))
	require.NoError(t, err)
	assert.Empty(t, left)
}
