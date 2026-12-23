package skilltest

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

func TestPlaySmall(t *testing.T) {
	t.Parallel()
	tasks := []string{"a", "b", "c", "d", "e", "f"}
	// The skill makes a, b, c and d right. The other two are right without it.
	do := func(_ context.Context, spec Spec) (*Result, error) {
		return &Result{Passed: spec.With || spec.Task > "d", Opened: spec.With}, nil
	}
	plan := func() *Plan {
		return &Plan{Tasks: tasks, Seed: 1, AtOnce: 3, Log: filepath.Join(t.TempDir(), "log.jsonl")}
	}
	t.Run("asks only for the runs that say something", func(t *testing.T) {
		t.Parallel()
		p, notes := plan(), map[int]int{}
		p.Note = func(done, of int) { notes[of] = done }
		got, err := p.PlaySmall(t.Context(), do)
		require.NoError(t, err)
		assert.Equal(t, verdict.Helps, got.Word)
		assert.Equal(t, verdict.SmallCount{Right: 2, Rescued: 4, Held: 4}, *got.Small)
		assert.Len(t, got.Results, 16)
		assert.Equal(t, map[int]int{6: 6, 10: 10, 14: 14, 16: 16}, notes, "each step to its end")
	})
	t.Run("goes on after a stop in the middle of a step", func(t *testing.T) {
		t.Parallel()
		for stop := 1; stop < 16; stop++ {
			p, runs, done := plan(), 0, map[Spec]bool{}
			p.AtOnce = 1
			errStop := errors.New("stop")
			play := func() (*Played, error) {
				return p.PlaySmall(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
					if runs++; runs == stop {
						return nil, errStop
					}
					assert.False(t, done[spec], "never the same run again: %v", spec)
					done[spec] = true
					return do(ctx, spec)
				})
			}
			_, err := play()
			require.ErrorIs(t, err, errStop)
			got, err := play()
			require.NoError(t, err)
			assert.Equal(t, verdict.Helps, got.Word)
			assert.Len(t, done, 16)
		}
	})
	t.Run("a run that breaks is done again", func(t *testing.T) {
		t.Parallel()
		for broken, want := range map[int]verdict.Word{2: verdict.Helps, 3: verdict.NotTested} {
			p := plan()
			got, err := p.PlaySmall(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
				if spec.Number == 1 && spec.Try == 1 && !spec.With && spec.Task <= string(rune('a'+broken-1)) {
					return &Result{Broken: Stopped}, nil
				}
				return do(ctx, spec)
			})
			require.NoError(t, err)
			assert.Equal(t, want, got.Word, "%d broken", broken)
		}
	})
}

// TestLockMatters has tests in which the lock refuses calls, and asks if the answer can hang on them.
func TestLockMatters(t *testing.T) {
	t.Parallel()
	tasks := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	for name, tt := range map[string]struct {
		do       func(Spec) (passed, refused bool)
		word     verdict.Word
		want     bool
		thorough bool
	}{
		"no call is refused":               {do: func(s Spec) (bool, bool) { return s.With, false }, word: verdict.Helps},
		"only runs that came right":        {do: func(s Spec) (bool, bool) { return s.With, s.With }, word: verdict.Helps},
		"one of many tasks":                {do: func(s Spec) (bool, bool) { return s.With && s.Task != "h", !s.With && s.Task == "a" }, word: verdict.Helps},
		"the first runs of all tasks":      {do: func(s Spec) (bool, bool) { return s.With, !s.With && s.Number == 1 }, word: verdict.Helps, want: true},
		"too hard on the side that set it": {do: func(s Spec) (bool, bool) { return false, !s.With }, word: verdict.CantTell, want: true},
		"no help, wrong with it":           {do: func(s Spec) (bool, bool) { return s.Task < "e", s.With }, word: verdict.NotNeeded, want: true},
		"no help, all right without it":    {do: func(s Spec) (bool, bool) { return true, true }, word: verdict.NotNeeded},
		"one of two runs of each task, thorough": {
			do: func(s Spec) (bool, bool) { return s.With && s.Number == 1, !s.With && s.Number == 1 }, word: verdict.Helps, want: true, thorough: true,
		},
		"runs that came right, thorough": {do: func(s Spec) (bool, bool) { return s.With, s.With }, word: verdict.Helps, thorough: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &Plan{Tasks: tasks, Seed: 1, AtOnce: 3, Log: filepath.Join(t.TempDir(), "log.jsonl"), Look: verdict.First}
			play := p.PlaySmall
			if tt.thorough {
				play = p.Play
			}
			got, err := play(t.Context(), func(_ context.Context, spec Spec) (*Result, error) {
				passed, refused := tt.do(spec)
				r := &Result{Passed: passed, Opened: spec.With}
				if refused {
					r.Refused = 2
				}
				return r, nil
			})
			require.NoError(t, err)
			assert.Equal(t, tt.word, got.Word)
			assert.Equal(t, tt.want, got.LockMatters)
			for _, r := range got.Results {
				passed, _ := tt.do(r.Spec)
				assert.Equal(t, passed, r.Passed, "the results stay as they are")
			}
		})
	}
}
