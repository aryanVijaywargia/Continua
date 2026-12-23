package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/skilltest"
)

// TestChecks shows that no task passes when nothing is done, or with a wrong answer, and that the right one does.
func TestChecks(t *testing.T) {
	for _, p := range plants() {
		require.Len(t, p.tasks, tests)
		names := map[string]bool{}
		for i := range p.tasks {
			task := &p.tasks[i]
			names[task.name] = true
			folder := t.TempDir()
			assert.False(t, task.check(folder), "%s %s: nothing is done", p.name, task.name)
			for text, want := range map[string]bool{task.right: true, task.wrong: false, "": false} {
				require.NoError(t, os.WriteFile(filepath.Join(folder, task.file), []byte(text), 0o600))
				assert.Equal(t, want, task.check(folder), "%s %s: %q", p.name, task.name, text)
			}
			assert.NotContains(t, task.ask, p.skillName, "a prompt never names the skill")
		}
		assert.Len(t, names, tests)
	}
}

// TestPlants plays all plants with the scripted agent: each gets the word that it was made for.
func TestPlants(t *testing.T) {
	out := t.TempDir()
	require.NoError(t, run(t.Context(), &options{out: out, atOnce: 4, standIn: true}))
	// Results of the scripted agent are never those of a model.
	helper := plants()[0]
	none := func(context.Context, *plant, skilltest.Spec, string, string) (*skilltest.Attempt, error) {
		return nil, assert.AnError
	}
	folder := filepath.Join(out, helper.folder())
	isRight, err := play(t.Context(), &helper, folder, "scripted", 4, none)
	require.NoError(t, err, "all runs are there")
	assert.True(t, isRight)
	_, err = play(t.Context(), &helper, folder, "claude-opus-5-6", 4, none)
	require.ErrorIs(t, err, skilltest.ErrOther)

	// A helper that does nothing must be seen as wrong.
	useless := plants()[0]
	useless.with = 0
	isRight, err = play(t.Context(), &useless, filepath.Join(t.TempDir(), "x"), "scripted", 4, scripted)
	require.NoError(t, err)
	assert.False(t, isRight)
}

// TestOne shows that a run that was stopped has not done its task, also when the right file is there.
func TestOne(t *testing.T) {
	p := plants()[0]
	project := filepath.Join(t.TempDir(), "project")
	require.NoError(t, p.write(t.Context(), project))
	for i, end := range []skilltest.End{skilltest.EndDone, skilltest.EndTime} {
		spec := skilltest.Spec{Task: p.tasks[0].name, With: true, Number: i + 1, Try: 1}
		got, err := p.one(t.Context(), spec, project, t.TempDir(), func(_ context.Context, _ *plant, _ skilltest.Spec, folder, _ string) (*skilltest.Attempt, error) {
			assert.FileExists(t, filepath.Join(folder, ".claude/skills", p.skillName, "SKILL.md"))
			return &skilltest.Attempt{End: end}, os.WriteFile(filepath.Join(folder, p.tasks[0].file), []byte(p.tasks[0].right), 0o600)
		})
		require.NoError(t, err)
		assert.Equal(t, end == skilltest.EndDone, got.Passed)
	}
	err := run(t.Context(), &options{out: filepath.Join(t.TempDir(), "my-evals")})
	require.ErrorContains(t, err, "the agent sees the name")
	for _, p := range plants() {
		assert.NotContains(t, p.text(), p.name, "the agent must not see what a skill was made for")
	}
}
