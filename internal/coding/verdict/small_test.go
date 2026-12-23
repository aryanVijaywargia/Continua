package verdict

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// playSmall does the runs that the rule asks for. do says if a run comes right, and if the agent opened the skill.
func playSmall(t *testing.T, tasks int, do func(Next) Run) (v *Verdict, runs int) {
	t.Helper()
	test := &Test{Tasks: make([]Task, tasks)}
	for {
		v, next, err := Small(test)
		require.NoError(t, err)
		if v.Word != GoOn {
			require.Empty(t, next)
			return v, runs
		}
		require.NotEmpty(t, next)
		for _, n := range next {
			side := &test.Tasks[n.Task].Without
			if n.With {
				side = &test.Tasks[n.Task].With
			}
			*side = append(*side, do(n))
			require.Len(t, *side, n.Number, "the next one of this side")
			runs++
		}
	}
}

func TestSmall(t *testing.T) {
	t.Parallel()
	const never, always = "ffff", "pppp"
	opened := func(Next) bool { return true }
	for name, tt := range map[string]struct {
		// Each task has the runs without the skill and with it, p for one that comes right.
		tasks  [][2]string
		opened func(Next) bool
		word   Word
		why    []Reason
		count  SmallCount
		runs   int
	}{
		"helps in all": {fill(8, [2]string{never, always}), opened, Helps, nil, SmallCount{Rescued: 8, Held: 8}, 16},
		"helps in half": {
			append(fill(4, [2]string{never, always}), fill(4, [2]string{always, always})...),
			opened, Helps, nil, SmallCount{Right: 4, Rescued: 4, Held: 4}, 8 + 4 + 4 + 4 + 4,
		},
		"helps in two": {
			append(fill(2, [2]string{never, always}), fill(6, [2]string{always, always})...),
			opened, Helps, nil, SmallCount{Right: 6, Rescued: 2, Held: 2}, 8 + 5*2 + 6,
		},
		"helps in two and breaks two": {
			append(append(fill(2, [2]string{never, always}), fill(2, [2]string{always, never})...), fill(4, [2]string{always, always})...),
			opened, CantTell, []Reason{Breaks}, SmallCount{Right: 6, Rescued: 2, Held: 2, Broke: 2}, 24,
		},
		"helps in six and breaks one": {
			append(fill(7, [2]string{never, always}), [2]string{always, never}),
			opened, Helps, nil, SmallCount{Right: 1, Rescued: 7, Held: 7, Broke: 1}, 16,
		},
		"all are right without it": {fill(8, [2]string{always, never}), opened, NotNeeded, []Reason{TooEasy}, SmallCount{Right: 8}, 8},
		"makes nothing right": {
			append(fill(3, [2]string{never, never}), fill(5, [2]string{always, never})...),
			opened, NotNeeded, nil, SmallCount{Right: 5}, 11,
		},
		"all go wrong on both sides": {
			fill(8, [2]string{never, never}), opened, CantTell, []Reason{TooHard}, SmallCount{}, 16,
		},
		"most go wrong on both sides, one by chance not": {
			append(append(fill(4, [2]string{never, never}), [2]string{"fppp", always}), fill(3, [2]string{always, always})...),
			opened, CantTell, []Reason{TooHard}, SmallCount{Right: 3, Rescued: 1}, 14,
		},
		"some come right without an opening": {
			append(append(fill(2, [2]string{never, never}), fill(2, [2]string{never, always})...), fill(4, [2]string{always, always})...),
			func(n Next) bool { return n.Task < 2 }, NotNeeded, nil, SmallCount{Right: 4, Unopened: 2}, 12,
		},
		"one came right by chance": {
			append(append(fill(2, [2]string{never, never}), [2]string{"fppp", always}), fill(5, [2]string{always, always})...),
			opened, NotNeeded, nil, SmallCount{Right: 5, Rescued: 1}, 12,
		},
		"helps in one": {
			append(fill(1, [2]string{never, always}), fill(7, [2]string{always, always})...),
			opened, CantTell, []Reason{OneTask}, SmallCount{Right: 7, Rescued: 1, Held: 1}, 10,
		},
		"helps in one of six": {
			append(fill(1, [2]string{never, always}), fill(5, [2]string{always, always})...),
			opened, CantTell, []Reason{OneTask}, SmallCount{Right: 5, Rescued: 1, Held: 1}, 7,
		},
		"helps only the first time": {fill(8, [2]string{never, "pfff"}), opened, Helps, nil, SmallCount{Rescued: 8, Held: 8}, 16},
		"helps four, then not again": {
			append(fill(4, [2]string{never, "pfff"}), fill(4, [2]string{always, always})...),
			opened, CantTell, []Reason{Unclear}, SmallCount{Right: 4, Rescued: 4}, 20,
		},
		"the agent never opens it": {
			fill(8, [2]string{never, always}), func(Next) bool { return false },
			NotTested, []Reason{NeverOpened}, SmallCount{Unopened: 8}, 16,
		},
		"the agent opens it in one task": {
			fill(8, [2]string{never, never}), func(n Next) bool { return n.Task == 0 },
			CantTell, []Reason{RarelyOpened}, SmallCount{}, 16,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v, runs := playSmall(t, len(tt.tasks), func(n Next) Run {
				side := tt.tasks[n.Task][0]
				if n.With {
					side = tt.tasks[n.Task][1]
				}
				return Run{Passed: side[n.Number-1] == 'p', Opened: n.With && tt.opened(n)}
			})
			assert.Equal(t, tt.word, v.Word)
			assert.Equal(t, tt.why, v.Reasons)
			assert.Equal(t, tt.count, *v.Small)
			assert.Equal(t, tt.runs, runs)
			assert.InDelta(t, float64(tt.count.Right)/float64(len(tt.tasks)), v.PassedWithout, 1e-9)
		})
	}
}

func fill(n int, one [2]string) (all [][2]string) {
	for range n {
		all = append(all, one)
	}
	return all
}

func TestSmall_Refuses(t *testing.T) {
	t.Parallel()
	_, _, err := Small(&Test{Tasks: make([]Task, 5)})
	require.ErrorIs(t, err, ErrTest)
	v, next, err := Small(&Test{Tasks: make([]Task, 8), LostWithout: 1, LostWith: 2})
	require.NoError(t, err)
	assert.Empty(t, next)
	assert.Equal(t, NotTested, v.Word)
	assert.Equal(t, []Reason{Broken}, v.Reasons)
}

// byChance is how likely a skill that changes nothing gets Helps, computed and not drawn. Some tasks come right with one
// chance, and the others with another one.
func byChance(enough []int, some, others int, p, q float64) (helps float64) {
	type left [2]int
	states := map[left]float64{{some, others}: 1}
	stay := func(from, to int, chance float64) float64 {
		return choose(from, to) * math.Pow(chance, float64(to)) * math.Pow(1-chance, float64(from-to))
	}
	for step := 0; step <= len(enough); step++ {
		goesOn, otherGoesOn := p, q
		if step%2 == 0 { // Without the skill, and the task has to go wrong.
			goesOn, otherGoesOn = 1-p, 1-q
		}
		next := map[left]float64{}
		for at, chance := range states {
			for i := range at[0] + 1 {
				for j := range at[1] + 1 {
					next[left{i, j}] += chance * stay(at[0], i, goesOn) * stay(at[1], j, otherGoesOn)
				}
			}
		}
		for at, chance := range next {
			if step > 0 && at[0]+at[1] >= enough[step-1] {
				helps += chance
				delete(next, at)
			}
		}
		states = next
	}
	return helps
}

// TestSmall_Exact computes the chance of a wrong Helps for useless skills of all kinds.
func TestSmall_Exact(t *testing.T) {
	t.Parallel()
	for tasks, enough := range keepAt {
		worst := 0.0
		for p := 0.02; p < 1; p += 0.04 {
			for q := p; q < 1; q += 0.04 {
				for _, some := range []int{1, tasks / 3, tasks / 2, 2 * tasks / 3} {
					worst = max(worst, byChance(enough, some, tasks-some, p, q), byChance(enough, some, tasks-some, q, p))
				}
			}
		}
		t.Logf("%d tasks: %.2f%%", tasks, 100*worst)
		assert.LessOrEqual(t, worst, 0.0255, "%d tasks", tasks)
	}
}

// TestSmall_ErrorRates plays made-up tests with a known truth. The words that the person reads about the small test are from here.
func TestSmall_ErrorRates(t *testing.T) {
	t.Parallel()
	const tests = 4000
	random := rand.New(rand.NewPCG(5, 5)) //nolint:gosec // G404: made-up runs.
	fixed := func(without, with float64) func(int) (float64, float64) {
		return func(int) (float64, float64) { return without, with }
	}
	for _, tt := range []struct {
		name  string
		tasks int
		truth func(task int) (without, with float64)
		// The shares of the words in percent, at least and at most.
		helps, notNeeded [2]float64
		// runs is the mean at most.
		runs float64
	}{
		{"useless, nearly all pass", 8, fixed(0.95, 0.95), [2]float64{0, 1}, [2]float64{85, 100}, 10},
		{"useless, half pass", 8, fixed(0.5, 0.5), [2]float64{0, 2.5}, [2]float64{15, 35}, 16},
		{"useless, half pass", 6, fixed(0.5, 0.5), [2]float64{0, 3}, [2]float64{10, 30}, 12},
		{"a very large gain", 8, fixed(0.1, 0.9), [2]float64{95, 100}, [2]float64{0, 1}, 19},
		{"a very large gain", 6, fixed(0.1, 0.9), [2]float64{93, 100}, [2]float64{0, 1}, 15},
		{"a large gain in half of the tasks", 8, func(i int) (float64, float64) {
			if i%2 == 0 {
				return 0.05, 0.95
			}
			return 0.95, 0.95
		}, [2]float64{85, 100}, [2]float64{0, 1}, 25},
		{"a large gain in half of the tasks", 6, func(i int) (float64, float64) {
			if i%2 == 0 {
				return 0.05, 0.95
			}
			return 0.95, 0.95
		}, [2]float64{80, 100}, [2]float64{0, 1}, 19},
		{"a middle gain", 6, fixed(0.6, 0.9), [2]float64{0, 100}, [2]float64{0, 12}, 16},
		{"a middle gain", 8, fixed(0.6, 0.9), [2]float64{0, 100}, [2]float64{0, 12}, 18},
		{"a middle gain", 12, fixed(0.6, 0.9), [2]float64{0, 100}, [2]float64{0, 12}, 26},
		{"a gain that is hard to see", 8, fixed(0.8, 0.98), [2]float64{0, 100}, [2]float64{0, 50}, 14},
		{"a gain that is hard to see", 12, fixed(0.8, 0.98), [2]float64{0, 100}, [2]float64{0, 50}, 20},
		{"harm", 8, fixed(0.9, 0.5), [2]float64{0, 0.5}, [2]float64{75, 100}, 12},
	} {
		words, all, above := map[Word]int{}, 0, 0
		_, usual, most := SmallRuns(tt.tasks)
		for range tests {
			v, runs := playSmall(t, tt.tasks, func(n Next) Run {
				without, with := tt.truth(n.Task)
				if n.With {
					return Run{Passed: random.Float64() < with, Opened: true}
				}
				return Run{Passed: random.Float64() < without}
			})
			words[v.Word]++
			all += runs
			above += one(runs > usual)
			require.LessOrEqual(t, runs, most)
		}
		percent := func(n int) float64 { return 100 * float64(n) / tests }
		helps, notNeeded, runs := percent(words[Helps]), percent(words[NotNeeded]), float64(all)/tests
		t.Logf("%s, %d tasks: helps %.1f, not needed %.1f, %.1f runs, above the usual %.1f", tt.name, tt.tasks, helps, notNeeded, runs, percent(above))
		assert.True(t, tt.helps[0] <= helps && helps <= tt.helps[1], "%s: helps %.1f", tt.name, helps)
		assert.True(t, tt.notNeeded[0] <= notNeeded && notNeeded <= tt.notNeeded[1], "%s: not needed %.1f", tt.name, notNeeded)
		assert.LessOrEqual(t, runs, tt.runs, tt.name)
		assert.LessOrEqual(t, percent(above), 30.0, tt.name)
	}
}

// TestSmallRuns has the most runs that a test can take, and that it can take them.
func TestSmallRuns(t *testing.T) {
	t.Parallel()
	fewest, usual, most := SmallRuns(8)
	assert.Equal(t, []int{8, 24, 29}, []int{fewest, usual, most})
	for tasks, enough := range keepAt {
		_, _, most := SmallRuns(tasks)
		// One task less than enough is left after each step, as long as a later step can still be enough.
		left := append(make([]int, 0, 1+len(enough)), tasks)
		for _, at := range enough {
			left = append(left, max(at-1, enough[len(enough)-1]))
		}
		_, runs := playSmall(t, tasks, func(n Next) Run {
			step := 2*n.Number - 1
			if !n.With {
				step--
			}
			return Run{Passed: (n.Task < left[step]) == n.With, Opened: true}
		})
		assert.Equal(t, most, runs, "%d tasks", tasks)
	}
}
