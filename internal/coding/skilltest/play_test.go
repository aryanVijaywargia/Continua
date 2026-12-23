package skilltest

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

func TestPlay(t *testing.T) {
	tasks := []string{"a", "b", "c", "d", "e", "f"}
	plan := func() *Plan {
		return &Plan{Tasks: tasks, Seed: 1, AtOnce: 3, Log: filepath.Join(t.TempDir(), "log.jsonl"), Look: verdict.First}
	}
	// A skill without which nothing works.
	helper := func(_ context.Context, spec Spec) (*Result, error) {
		cost := 1.0
		if spec.With {
			cost = 1.5
		}
		return &Result{Passed: spec.With, Opened: spec.With, Work: cost, Dollars: 5 + cost}, nil
	}
	got, err := plan().Play(t.Context(), helper)
	require.NoError(t, err)
	assert.Equal(t, verdict.Helps, got.Word)
	assert.Len(t, got.Results, 24, "it stops at the first look")
	assert.InDelta(t, 0.5, got.Cost.More, 0.001)
	assert.InDelta(t, 6, got.Cost.Without, 0.001, "the whole cost")

	t.Run("both sides and all tasks are mixed", func(t *testing.T) {
		p := plan()
		p.AtOnce = 1
		got, err := p.Play(t.Context(), helper)
		require.NoError(t, err)
		changes, first := 0, map[string]bool{}
		for i, r := range got.Results[:12] {
			if _, isThere := first[r.Task]; !isThere {
				first[r.Task] = r.With
			}
			if i > 0 && r.Task != got.Results[i-1].Task {
				changes++
			}
		}
		assert.Greater(t, changes, 6, "not one task after the other")
		assert.Contains(t, slices.Collect(maps.Values(first)), true)
		assert.Contains(t, slices.Collect(maps.Values(first)), false)
	})
	t.Run("it says how far it is", func(t *testing.T) {
		p, notes, broke := plan(), [][2]int{}, false
		p.Note = func(done, of int) { notes = append(notes, [2]int{done, of}) }
		p.Look = func(test *verdict.Test) (*verdict.Verdict, error) {
			if len(test.Tasks[0].With) < 3 {
				return &verdict.Verdict{Word: verdict.GoOn}, nil
			}
			return &verdict.Verdict{Word: verdict.CantTell}, nil
		}
		p.AtOnce = 1
		_, err := p.Play(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
			if !broke {
				broke = true
				return &Result{Broken: Stopped}, nil
			}
			return helper(ctx, spec)
		})
		require.NoError(t, err)
		require.Len(t, notes, 36, "not for the one that broke")
		assert.Equal(t, []int{2, 2, 4, 4}, func() (next []int) {
			for number := range 4 {
				next = append(next, (&Plan{Looks: []int{2, 4}}).next(number+1))
			}
			return next
		}(), "a round that has to confirm the first one")
		assert.Equal(t, [][2]int{{1, 24}, {13, 24}, {24, 24}, {25, 36}, {36, 36}}, [][2]int{notes[0], notes[12], notes[23], notes[24], notes[35]})
	})
	t.Run("two at the same time", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("no lock there")
		}
		p := plan()
		p.AtOnce = 1
		n := 0
		_, err := p.Play(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
			if n++; n == 1 {
				_, err := p.Play(ctx, helper)
				require.ErrorIs(t, err, ErrBusy)
			}
			return helper(ctx, spec)
		})
		require.NoError(t, err)
	})
	t.Run("goes on after a stop", func(t *testing.T) {
		p := plan()
		var lock sync.Mutex
		done, isOut := map[Spec]bool{}, true
		do := func(ctx context.Context, spec Spec) (*Result, error) {
			lock.Lock()
			defer lock.Unlock()
			if isOut && len(done) >= 10 {
				return &Result{Broken: Failed, Why: "You've hit your limit"}, nil
			}
			assert.False(t, done[spec], "never the same run again: %v", spec)
			done[spec] = true
			return helper(ctx, spec)
		}
		_, err := p.Play(t.Context(), do)
		require.ErrorIs(t, err, ErrPaused)
		require.ErrorContains(t, err, "hit your limit")
		isOut = false
		got, err := p.Play(t.Context(), do)
		require.NoError(t, err)
		assert.Equal(t, verdict.Helps, got.Word)
		assert.Len(t, done, 24)
	})
	t.Run("waits at the first word about a limit", func(t *testing.T) {
		p := plan()
		p.AtOnce = 1
		n := 0
		_, err := p.Play(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
			r, err := helper(ctx, spec)
			if n++; n == 5 {
				r.Limit = "the seven day limit is nearly used up"
			}
			return r, err
		})
		require.ErrorIs(t, err, ErrPaused)
		require.ErrorContains(t, err, "seven day limit")
		assert.Equal(t, 5, n)
		n = 0
		_, err = p.Play(t.Context(), func(context.Context, Spec) (*Result, error) {
			n++
			return &Result{Broken: Failed, Why: "You've hit your limit", Limit: "You've hit your limit"}, nil
		})
		require.ErrorIs(t, err, ErrPaused)
		assert.Equal(t, 1, n, "not three times")
		got, err := p.Play(t.Context(), helper)
		require.NoError(t, err)
		assert.Equal(t, verdict.Helps, got.Word)
	})
	t.Run("a broken run comes again", func(t *testing.T) {
		got, err := plan().Play(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
			if spec.Task == "b" && spec.With && spec.Number == 1 && spec.Try == 1 {
				return &Result{Broken: OtherModel, Passed: false}, nil
			}
			return helper(ctx, spec)
		})
		require.NoError(t, err)
		assert.Equal(t, verdict.Helps, got.Word)
		assert.Len(t, got.Results, 25)
	})
	t.Run("many broken runs are no verdict", func(t *testing.T) {
		got, err := plan().Play(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
			if !spec.With && spec.Try == 1 {
				return &Result{Broken: Leaked}, nil
			}
			return helper(ctx, spec)
		})
		require.NoError(t, err)
		assert.Contains(t, got.Reasons, verdict.Broken)
		_, err = plan().Play(t.Context(), func(context.Context, Spec) (*Result, error) { return &Result{Broken: Leaked}, nil })
		require.ErrorContains(t, err, "broke 3 times")
	})
	t.Run("errors on one side are lost runs", func(t *testing.T) {
		got, err := plan().Play(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
			if spec.With && spec.Try == 1 {
				return &Result{Broken: Stopped, Why: "Prompt is too long"}, nil
			}
			return helper(ctx, spec)
		})
		require.NoError(t, err)
		assert.Contains(t, got.Reasons, verdict.Broken)
	})
	t.Run("a Claude Code that stops in the middle for a while", func(t *testing.T) {
		p, n := plan(), 0
		p.AtOnce = 1
		outage := func(ctx context.Context, spec Spec) (*Result, error) {
			if n++; n > 5 {
				return &Result{Broken: NoResult}, nil
			}
			return helper(ctx, spec)
		}
		for range 3 {
			_, err := p.Play(t.Context(), outage)
			require.ErrorIs(t, err, ErrPaused)
		}
		got, err := p.Play(t.Context(), helper)
		require.NoError(t, err)
		assert.Equal(t, verdict.Helps, got.Word, "it says nothing about the skill")
	})
	t.Run("a task that it never brings to its end", func(t *testing.T) {
		p := plan()
		p.AtOnce = 1
		starts := 0
		for ; starts < 9; starts++ {
			_, err := p.Play(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
				if spec.Task == "b" && spec.With {
					return &Result{Broken: NoResult}, nil
				}
				return helper(ctx, spec)
			})
			if errors.Is(err, ErrOver) {
				break
			}
			require.ErrorIs(t, err, ErrPaused)
		}
		assert.LessOrEqual(t, starts, 4)
	})
	t.Run("an open lock stops all", func(t *testing.T) {
		p := plan()
		p.AtOnce = 1
		n := 0
		_, err := p.Play(t.Context(), func(context.Context, Spec) (*Result, error) {
			n++
			return &Result{Broken: SawSecret}, nil
		})
		require.ErrorIs(t, err, ErrLock)
		assert.Equal(t, 1, n)
		_, err = p.Play(t.Context(), helper)
		require.ErrorIs(t, err, ErrLock, "not by starting it again")
	})
	t.Run("only the same test goes on", func(t *testing.T) {
		p := plan()
		p.About = []string{"claude-opus-5-6"}
		_, err := p.Play(t.Context(), helper)
		require.NoError(t, err)
		none := func(context.Context, Spec) (*Result, error) {
			t.Error("all runs are there")
			return nil, assert.AnError
		}
		_, err = p.Play(t.Context(), none)
		require.NoError(t, err)
		p.About = []string{"claude-haiku-5-5"}
		_, err = p.Play(t.Context(), none)
		require.ErrorIs(t, err, ErrOther)
	})
	t.Run("a half line is done again", func(t *testing.T) {
		p := plan()
		_, err := p.Play(t.Context(), helper)
		require.NoError(t, err)
		data, err := os.ReadFile(p.Log)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p.Log, data[:len(data)-20], 0o600))
		n := 0
		p.AtOnce = 1
		got, err := p.Play(t.Context(), func(ctx context.Context, spec Spec) (*Result, error) {
			n++
			return helper(ctx, spec)
		})
		require.NoError(t, err)
		assert.Equal(t, verdict.Helps, got.Word)
		assert.Equal(t, 1, n)
	})
}

func TestPlan_Openings(t *testing.T) {
	kinds, tasks := map[string]verdict.RequestKind{}, make([]string, 0, 24)
	for i := range 24 {
		name := string(rune('a' + i))
		tasks = append(tasks, name)
		switch {
		case i < 6:
			kinds[name] = verdict.Named
		case i < 12:
			kinds[name] = verdict.Unnamed
		case i < 20:
			kinds[name] = verdict.Near
		default:
			kinds[name] = verdict.Far
		}
	}
	look := func(opened func(Spec) *Result) *Opened {
		p, last := &Plan{Tasks: tasks, AtOnce: 3, Log: filepath.Join(t.TempDir(), "log.jsonl")}, [2]int{}
		p.Note = func(done, of int) { last = [2]int{done, of} }
		got, err := p.Openings(t.Context(), kinds, func(_ context.Context, spec Spec) (*Result, error) {
			assert.True(t, spec.With)
			return opened(spec), nil
		})
		require.NoError(t, err)
		if got.Reach != verdict.NoReach {
			assert.Equal(t, [2]int{len(got.Results), len(got.Results)}, last)
		}
		return got
	}
	got := look(func(spec Spec) *Result { return &Result{Opened: spec.Task <= "l"} })
	assert.Equal(t, verdict.Opens, got.Reach)
	assert.Len(t, got.Results, 24)
	got = look(func(spec Spec) *Result { return &Result{Opened: kinds[spec.Task] == verdict.Named} })
	assert.Equal(t, verdict.OnlyNamed, got.Reach)
	assert.Len(t, got.Results, 44, "not those that have nothing to do with it")
	got = look(func(spec Spec) *Result {
		if spec.Try == 1 && kinds[spec.Task] == verdict.Near {
			return &Result{Broken: NotListed}
		}
		return &Result{}
	})
	assert.Equal(t, verdict.NoReach, got.Reach, "too many runs broke")

	never := func(context.Context, Spec) (*Result, error) {
		t.Error("a run for nothing")
		return nil, assert.AnError
	}
	none := &Plan{Tasks: tasks[1:], Log: filepath.Join(t.TempDir(), "log.jsonl")}
	_, err := none.Openings(t.Context(), kinds, never)
	require.ErrorIs(t, err, verdict.ErrTest, "five requests of a kind are too few")

	// At a limit it waits, and goes on in the second round too.
	p := &Plan{Tasks: tasks, AtOnce: 1, Log: filepath.Join(t.TempDir(), "log.jsonl"), Look: verdict.First}
	n, done := 0, 0
	do := func(_ context.Context, spec Spec) (*Result, error) {
		if n++; n%10 == 0 {
			return &Result{Broken: Failed, Limit: "full"}, nil
		}
		done++
		return &Result{Opened: kinds[spec.Task] == verdict.Named}, nil
	}
	var last *Opened
	for range 5 {
		if last, err = p.Openings(t.Context(), kinds, do); err == nil {
			break
		}
		require.ErrorIs(t, err, ErrPaused)
	}
	require.NoError(t, err)
	assert.Equal(t, verdict.OnlyNamed, last.Reach)
	assert.Equal(t, 44, done)
	_, err = p.Play(t.Context(), never)
	require.ErrorIs(t, err, ErrOther, "its results say nothing about the work")
}
