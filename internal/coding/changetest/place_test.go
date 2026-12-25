package changetest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/madeup"
	"github.com/continua-ai/continua/internal/coding/skilltest"
)

// TestPlay_DataInProject has the data of Continua in a folder of the project that Git ignores. Nothing of it is in a copy.
func TestPlay_DataInProject(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4, nil)
	w.Write(t, ".gitignore", ".claude/continua/\n")
	w.Write(t, ".claude/skills/ropes/SKILL.md", "Tie it.\n")
	w.Commit(t, 0, "Work")
	w.MoveData(t, ".claude/continua/data")
	require.NoError(t, os.Symlink("../../continua/data", filepath.Join(w.Project, ".claude/skills/ropes/data")))
	test := newTest(t, w, careful)
	test.Try = (&checks{}).try
	last, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	require.Nil(t, last)
	job, done, err := test.job(t.Context(), &test.Requests[0], true)
	require.NoError(t, err)
	assert.False(t, skilltest.IsClosedForAgents(job.Lock.Run))
	assert.Contains(t, job.Lock.Closed, w.Data)
	for _, folder := range []string{job.Lock.Run, test.base(&test.Requests[0], false)} {
		names := []string{}
		require.NoError(t, filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() && entry.Name() == ".git" {
				return fs.SkipDir
			}
			if name, _ := filepath.Rel(folder, path); err == nil && !entry.IsDir() {
				names = append(names, name)
			}
			return err
		}))
		assert.ElementsMatch(t, []string{".claude/skills/ropes/SKILL.md", "CLAUDE.md", "cart.go", "cart_test.go", "go.mod"}, names)
	}
	done()
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 8, r.Runs)
	require.NoError(t, test.Close())
}

// TestPrepare_DataInCopy has data in an old commit, and nobody saw it before. No run starts with it.
func TestPrepare_DataInCopy(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, nil)
	w.Write(t, "data/coding.txt", "private")
	for i := range 4 {
		w.Write(t, "cart.go", fmt.Sprintf("package shop\n\n// Sum%d is new.\nfunc Sum%d() int { return 1 }\n", i, i))
		w.Commit(t, 0, fmt.Sprintf("Add sum %d to the cart", i))
	}
	test := newTest(t, w, careful)
	test.Requests, test.Try = test.spare, (&checks{}).try
	test.Data, test.apart = filepath.Join(w.Project, "data"), map[string]error{w.Project: nil}
	_, err := test.Prepare(t.Context(), false)
	require.ErrorIs(t, err, ErrNoTest)
	require.ErrorContains(t, err, "a copy of the project has the folder data, where the data of Continua is")
	require.NoError(t, test.Close())
}

// TestCanTest_Place has all that the command would refuse, and the page says it before.
func TestCanTest_Place(t *testing.T) {
	t.Parallel()
	const inProject = "the copies of the project could get data of Continua"
	for name, one := range map[string]struct {
		change func(t *testing.T, w *madeup.World)
		want   string
	}{
		"data that Git ignores": {change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			w.Write(t, ".gitignore", "data\n")
			w.MoveData(t, "data")
		}},
		"data that Git does not ignore": {want: inProject, change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			w.MoveData(t, ".claude/continua")
		}},
		"data that is the project": {want: inProject, change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			w.Data = w.Project
		}},
		"settings that open the lock": {want: "permissions.additionalDirectories in ", change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			w.Write(t, ".claude/settings.json", `{"permissions": {"additionalDirectories": ["/"]}}`)
		}},
		"settings of the person that open the lock": {want: "sandbox.excludedCommands in ", change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			name := filepath.Join(w.Home, ".claude/settings.json")
			require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
			require.NoError(t, os.WriteFile(name, []byte(`{"sandbox": {"excludedCommands": ["make"]}}`), 0o600))
		}},
		"a project with the home folder in it": {want: "the project ", change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			w.Home = filepath.Join(w.Project, "home")
			require.NoError(t, os.MkdirAll(w.Home, 0o700))
		}},
		"instructions that are no text": {want: "AGENTS.md", change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			w.Write(t, "AGENTS.md", "caf\xe9\n")
		}},
		"instructions that are a folder": {want: "AGENTS.md", change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			w.Write(t, "AGENTS.md/a.md", "a\n")
		}},
		"the line in two files": {want: "the line is in CLAUDE.local.md one more time", change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			w.Write(t, "CLAUDE.local.md", "Always. "+line+"\n")
		}},
		"the line in the file of another agent": {change: func(t *testing.T, w *madeup.World) {
			t.Helper()
			w.Write(t, "AGENTS.md", "- "+line+"\n")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, 3, nil)
			one.change(t, w)
			err := CanTest(t.Context(), w.DB, placeOf(t, w), w.Change)
			if one.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrNoTest)
			assert.Contains(t, strings.ToLower(WhyNot(err)[:1])+WhyNot(err)[1:], one.want)
			text, readErr := os.ReadFile(filepath.Join(w.Project, "CLAUDE.md"))
			require.NoError(t, readErr)
			assert.Contains(t, string(text), line, "the look changes nothing")
		})
	}
}

// TestPlaceOf_BadSettings is not parallel, because it changes the home folder.
func TestPlaceOf_BadSettings(t *testing.T) {
	w := newWorld(t, 3, nil)
	t.Setenv("HOME", w.Home)
	require.NoError(t, CanTest(t.Context(), w.DB, PlaceOf(w.Data), w.Change))
	name := filepath.Join(w.Home, ".claude/settings.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
	require.NoError(t, os.WriteFile(name, []byte("{"), 0o600))
	require.ErrorIs(t, CanTest(t.Context(), w.DB, PlaceOf(w.Data), w.Change), ErrNoTest)
}

// TestPlace_Paused has a test that stopped in the middle. What came into the project since then does not hold it up.
func TestPlace_Paused(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, nil)
	runs := 0
	test := newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs > 2 {
			return nil, errors.New("the plan is used up")
		}
		return careful(ctx, job)
	})
	test.AtOnce = 1
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = test.Play(t.Context())
	require.Error(t, err)
	require.NoError(t, test.Close())
	w.Write(t, "CLAUDE.local.md", "Always. "+line+"\n")
	require.NoError(t, CanTest(t.Context(), w.DB, placeOf(t, w), w.Change))
	r := play(t, newTest(t, w, careful))
	assert.Equal(t, 6, r.Runs)
	require.ErrorIs(t, CanTest(t.Context(), w.DB, placeOf(t, w), w.Change), ErrNoTest, "a new one can't start")
}
