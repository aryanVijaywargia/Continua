package verdict

import (
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// passes makes a test from the number of passes of each task. All runs with the skill opened it.
func passes(runs int, without, with []int) *Test {
	test := &Test{}
	for i := range with {
		var task Task
		for j := range runs {
			task.Without = append(task.Without, Run{Passed: j < without[i]})
			task.With = append(task.With, Run{Passed: j < with[i], Opened: true})
		}
		test.Tasks = append(test.Tasks, task)
	}
	return test
}

func times(n, value int) []int {
	all := make([]int, n)
	for i := range all {
		all[i] = value
	}
	return all
}

// The numbers were worked out by hand and by another program, before this one.
func TestVectors(t *testing.T) {
	for _, vector := range []struct {
		runs          int
		without, with []int
		chance        float64
		low, high     float64
		word          Word
	}{
		{2, []int{0, 0, 1, 0, 2, 0, 1, 0}, []int{2, 1, 2, 1, 2, 2, 2, 1}, 0.000868, 0.276, 0.735, Helps},
		{2, times(6, 0), times(6, 2), 0.000021, 0.740, 1.000, Helps},
		{2, times(4, 0), times(4, 2), 0.000772, 0.643, 1.000, Helps},
		{4, []int{3, 0, 4, 2, 1, 4}, []int{4, 4, 4, 3, 1, 4}, 0.027223, 0.034, 0.438, CantTell},
		{2, times(6, 2), times(6, 2), 1, -0.184, 0.184, GoOn},
	} {
		v, err := First(passes(vector.runs, vector.without, vector.with))
		require.NoError(t, err)
		assert.InDelta(t, vector.chance, v.ByChanceHelps, 0.000001)
		assert.InDelta(t, vector.low, v.Low, 0.001)
		assert.InDelta(t, vector.high, v.High, 0.001)
		assert.Equal(t, vector.word, v.Word)
		// The other way round it is the same with the opposite word.
		other, err := First(passes(vector.runs, vector.with, vector.without))
		require.NoError(t, err)
		assert.InDelta(t, vector.chance, other.ByChanceHurts, 0.000001)
	}
}

func TestFirst_Words(t *testing.T) {
	closed := func(test *Test, open int) *Test {
		for i := range test.Tasks {
			for j := range test.Tasks[i].With {
				test.Tasks[i].With[j].Opened = i < open
			}
		}
		return test
	}
	lost := func(test *Test, without, with int) *Test {
		test.LostWithout, test.LostWith = without, with
		return test
	}
	for name, tt := range map[string]struct {
		test    *Test
		word    Word
		reasons []Reason
	}{
		"harm":                           {passes(2, times(6, 2), times(6, 0)), Hurts, nil},
		"one run says nothing":           {passes(1, times(8, 0), times(8, 1)), GoOn, nil},
		"both always pass":               {passes(4, times(8, 4), times(8, 4)), NotNeeded, nil},
		"both pass, hardly opened":       {closed(passes(4, times(8, 4), times(8, 4)), 2), CantTell, []Reason{RarelyOpened, TooEasy}},
		"both pass, too few tasks":       {passes(4, times(4, 4), times(4, 4)), CantTell, []Reason{TooEasy}},
		"never opened":                   {closed(passes(2, times(8, 1), times(8, 1)), 0), NotTested, []Reason{NeverOpened}},
		"both fail":                      {passes(2, times(8, 0), times(8, 0)), CantTell, []Reason{NoGap, TooHard}},
		"both fail, all runs":            {passes(4, times(12, 0), times(12, 0)), CantTell, []Reason{TooHard}},
		"the same after two runs":        {passes(2, times(8, 1), times(8, 1)), CantTell, []Reason{NoGap}},
		"easy, so go on":                 {passes(2, times(8, 2), times(8, 2)), GoOn, nil},
		"never opened, but more passed":  {closed(passes(2, times(8, 0), times(8, 2)), 0), NotTested, []Reason{NeverOpened}},
		"a single task goes this way":    {passes(4, append([]int{0}, times(8, 1)...), append([]int{4}, times(8, 2)...)), CantTell, []Reason{OneTask}},
		"one task is no proof":           {passes(4, []int{0, 4, 4, 4}, []int{4, 4, 4, 4}), CantTell, []Reason{Unclear}},
		"many lost runs":                 {lost(passes(2, times(8, 0), times(8, 2)), 2, 2), CantTell, []Reason{Broken}},
		"more lost on one side":          {lost(passes(4, times(8, 0), times(8, 4)), 5, 0), CantTell, []Reason{Broken}},
		"a few lost runs change nothing": {lost(passes(2, times(8, 0), times(8, 2)), 1, 1), Helps, nil},
	} {
		v, err := First(tt.test)
		require.NoError(t, err, name)
		assert.Equal(t, tt.word, v.Word, name)
		assert.Equal(t, tt.reasons, v.Reasons, name)
	}
}

func TestFirst_Tasks(t *testing.T) {
	v, err := First(passes(4, []int{0, 1, 4, 2}, []int{4, 3, 2, 2}))
	require.NoError(t, err)
	assert.Equal(t, 0, v.Strongest)
	assert.InDelta(t, 4.0/6, v.Share, 0.001)
	assert.Equal(t, []int{2}, v.Worse)
}

func TestConfirm(t *testing.T) {
	word := func(test *Test, first Word, try int) *Verdict {
		v, err := Confirm(test, first, try)
		require.NoError(t, err)
		return v
	}
	assert.Equal(t, Helps, word(passes(2, times(6, 0), times(6, 2)), Helps, 1).Word)
	assert.Equal(t, GoOn, word(passes(3, times(6, 0), times(6, 3)), Helps, 1).Word, "it looks only after 2 and 4")
	assert.Equal(t, GoOn, word(passes(2, times(6, 0), times(6, 2)), Hurts, 1).Word)
	not := word(passes(4, times(6, 0), times(6, 4)), Hurts, 1)
	assert.Equal(t, CantTell, not.Word, "the other direction does not confirm it")
	assert.Contains(t, not.Reasons, NotAgain)

	// The same runs are enough at the first try, and not at the third.
	narrow := passes(4, []int{1, 1, 2, 2, 1, 2}, []int{3, 3, 4, 3, 2, 3})
	require.Greater(t, word(narrow, Helps, 1).ByChanceHelps, confirmLevel/4)
	assert.Equal(t, Helps, word(narrow, Helps, 1).Word)
	assert.Equal(t, CantTell, word(narrow, Helps, 3).Word)

	_, err := Confirm(narrow, CantTell, 1)
	require.ErrorIs(t, err, ErrTest)
}

func TestFirst_WrongTests(t *testing.T) {
	uneven := passes(2, times(6, 1), times(6, 1))
	uneven.Tasks[3].With = uneven.Tasks[3].With[:1]
	for _, test := range []*Test{{}, passes(2, times(3, 0), times(3, 2)), passes(5, times(6, 0), times(6, 5)), passes(0, times(6, 0), times(6, 0)), uneven} {
		_, err := First(test)
		assert.ErrorIs(t, err, ErrTest)
	}
}

// TestRule_ErrorRates runs whole made-up tests with a known truth. The wanted shares are from another
// program that ran each 20,000 times. When a change of the rule moves them, the pages say something else
// than they promise.
func TestRule_ErrorRates(t *testing.T) {
	t.Parallel()
	const tests = 6_000
	random := rand.New(rand.NewPCG(7, 7)) //nolint:gosec // G404: made-up runs.
	round := func(tasks int, truth func(task int) (without, with float64)) func(runs int) *Test {
		full := &Test{Tasks: make([]Task, tasks)}
		for i := range full.Tasks {
			without, with := truth(i)
			for range lastLook {
				full.Tasks[i].Without = append(full.Tasks[i].Without, Run{Passed: random.Float64() < without})
				full.Tasks[i].With = append(full.Tasks[i].With, Run{Passed: random.Float64() < with, Opened: true})
			}
		}
		return func(runs int) *Test {
			part := &Test{Tasks: make([]Task, tasks)}
			for i := range full.Tasks {
				part.Tasks[i] = Task{Without: full.Tasks[i].Without[:runs], With: full.Tasks[i].With[:runs]}
			}
			return part
		}
	}
	play := func(at func(runs int) *Test, look func(*Test) (*Verdict, error)) Word {
		for runs := firstLook; ; runs++ {
			v, err := look(at(runs))
			require.NoError(t, err)
			if v.Word != GoOn {
				return v.Word
			}
		}
	}
	fixed := func(without, with float64) func() func(int) (float64, float64) {
		return func() func(int) (float64, float64) {
			return func(int) (float64, float64) { return without, with }
		}
	}
	// up has a different start for each task, and the same gain.
	up := func(gain float64) func() func(int) (float64, float64) {
		return func() func(int) (float64, float64) {
			return func(int) (float64, float64) {
				without := 0.05 + random.Float64()*(0.9-gain)
				return without, without + gain
			}
		}
	}
	for _, tt := range []struct {
		name  string
		tasks int
		truth func() func(int) (float64, float64)
		// The shares of first results in percent, and the share that is confirmed after that.
		helps, hurts, notNeeded, confirmed float64
	}{
		{"useless, half of the runs pass", 8, fixed(0.5, 0.5), 1.0, 1.1, 14, 0},
		{"useless, tasks of all kinds", 8, up(0), 0.9, 0.8, 11, 0},
		{"useless, nearly all pass", 8, fixed(0.97, 0.97), 0, 0, 48, 0},
		{"useless, nearly all pass, 12 tasks", 12, fixed(0.97, 0.97), 0, 0, 79, 0},
		{"a large gain", 8, up(0.5), 97, 0, 0, 96},
		{"a very large gain", 6, fixed(0.1, 0.8), 100, 0, 0, 100},
	} {
		words, confirmed := map[Word]int{}, 0
		for range tests {
			truth := tt.truth()
			rates := make([][2]float64, tt.tasks)
			for i := range rates {
				rates[i][0], rates[i][1] = truth(i)
			}
			same := func(i int) (float64, float64) { return rates[i][0], rates[i][1] }
			word := play(round(tt.tasks, same), First)
			words[word]++
			if word == Helps {
				confirmed += one(play(round(tt.tasks, same), func(test *Test) (*Verdict, error) { return Confirm(test, Helps, 1) }) == Helps)
			}
		}
		percent := func(n int) float64 { return 100 * float64(n) / tests }
		got := []float64{percent(words[Helps]), percent(words[Hurts]), percent(words[NotNeeded]), percent(confirmed)}
		t.Log(tt.name, got)
		for i, want := range []float64{tt.helps, tt.hurts, tt.notNeeded, tt.confirmed} {
			allowed := 2.5
			if want < 2 {
				allowed = 0.6 // A wrong word is the worst that can happen.
			}
			assert.InDelta(t, want, got[i], allowed, "%s, number %d", tt.name, i+1)
		}
	}
}

// costTest has the costs of runs of eight tasks. Without the skill a run takes one step more in about half of the runs,
// as with real agents, and the whole cost has the start of the run too.
func costTest(random *rand.Rand, runs int, more float64) *Test {
	test := passes(runs, times(8, runs), times(8, runs))
	run := func(more float64) Run {
		work := 1.9 + 0.6*float64(random.IntN(2)) + 0.1*random.Float64() + more
		return Run{Passed: true, Opened: true, Cost: work, Whole: 5 + work}
	}
	for i := range test.Tasks {
		for j := range runs {
			test.Tasks[i].Without[j], test.Tasks[i].With[j] = run(0), run(more)
		}
	}
	return test
}

func TestCostOf(t *testing.T) {
	test := costTest(rand.New(rand.NewPCG(3, 3)), 4, 11) //nolint:gosec // G404: made-up runs.
	cost := CostOf(test)
	require.NotNil(t, cost)
	assert.Equal(t, Dearer, cost.Price)
	assert.InDelta(t, 11, cost.More, 0.4)
	assert.InDelta(t, 7.2, cost.Without, 0.2)
	assert.InDelta(t, cost.More/cost.Without, cost.Share, 1e-9)
	assert.Less(t, cost.Low, cost.More)
	assert.Greater(t, cost.High, cost.More)
	assert.Equal(t, cost, CostOf(test), "the same answer each time")

	for i := range test.Tasks {
		test.Tasks[i].With, test.Tasks[i].Without = test.Tasks[i].Without, test.Tasks[i].With
	}
	assert.Equal(t, Cheaper, CostOf(test).Price)

	test.Tasks[2].With[1].Cost = 0
	assert.Nil(t, CostOf(test), "a run without a price")
}

// TestCostOf_Words counts the words for skills whose cost is known.
func TestCostOf_Words(t *testing.T) {
	const tests = 60
	for _, tt := range []struct {
		name  string
		runs  int
		more  float64
		most  map[Price]int
		least map[Price]int
	}{
		{"no difference", 4, 0, map[Price]int{Dearer: 0, Cheaper: 0}, map[Price]int{SamePrice: 50}},
		{"one step more now and then", 4, 0.3, map[Price]int{Dearer: 0, Cheaper: 0}, nil},
		{"just not enough to matter", 2, 0.7, map[Price]int{Dearer: 4, Cheaper: 0}, nil},
		{"much dearer", 2, 3, nil, map[Price]int{Dearer: tests}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			random := rand.New(rand.NewPCG(7, 7)) //nolint:gosec // G404: made-up runs.
			got := map[Price]int{}
			for range tests {
				got[CostOf(costTest(random, tt.runs, tt.more)).Price]++
			}
			t.Log(got)
			for price, most := range tt.most {
				assert.LessOrEqual(t, got[price], most, price)
			}
			for price, least := range tt.least {
				assert.GreaterOrEqual(t, got[price], least, price)
			}
		})
	}
}
