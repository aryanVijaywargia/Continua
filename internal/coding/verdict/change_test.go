package verdict

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestChange(t *testing.T) {
	t.Parallel()
	right, wrong, unclear := ChangeRun{Right: true, Problems: []Shown{Absent}}, ChangeRun{Wrong: true, Problems: []Shown{Absent}}, ChangeRun{Problems: []Shown{Unknown}}
	hit := func(r ChangeRun) ChangeRun { r.Problems = []Shown{Present}; return r }
	pair := func(without, with ChangeRun) ChangePair {
		return ChangePair{Without: []ChangeRun{without}, With: []ChangeRun{with}}
	}
	t.Run("asks for each side once", func(t *testing.T) {
		t.Parallel()
		_, next := Change(make([]ChangePair, 3), true)
		assert.Len(t, next, 6)
		_, next = Change([]ChangePair{pair(right, right), {Without: []ChangeRun{right}}, pair(wrong, right)}, true)
		assert.Equal(t, []Next{{Task: 1, With: true, Number: 1}}, next)
	})
	t.Run("the words", func(t *testing.T) {
		t.Parallel()
		both := pair(hit(right), hit(right))
		gone, not := pair(hit(right), right), pair(right, right)
		came := pair(right, hit(right))
		stopped, never := pair(hit(right), unclear), pair(hit(right), hit(unclear))
		two := func(without, with []Shown) ChangePair {
			return pair(ChangeRun{Problems: without}, ChangeRun{Problems: with})
		}
		other := two([]Shown{Present, Unknown}, []Shown{Unknown, Absent})
		moved := two([]Shown{Unknown, Unknown}, []Shown{Unknown, Present})
		for name, tt := range map[string]struct {
			pairs []ChangePair
			want  ProblemWord
		}{
			"gone in all":          {[]ChangePair{gone, gone, gone, gone}, Gone},
			"gone in three":        {[]ChangePair{gone, gone, gone, not}, Gone},
			"two are too few":      {[]ChangePair{gone, gone, not, not}, Fewer},
			"once is still there":  {[]ChangePair{gone, gone, gone, both}, Fewer},
			"the same":             {[]ChangePair{both, both, not}, NoFewer},
			"more":                 {[]ChangePair{came, not, not}, NoFewer},
			"it did not come up":   {[]ChangePair{not, not, not}, NotSeen},
			"three requests, gone": {[]ChangePair{gone, gone, gone}, Gone},
			"stopped too early":    {[]ChangePair{stopped, stopped, stopped, stopped}, NotSeen},
			"one was stopped":      {[]ChangePair{gone, gone, gone, stopped}, Gone},
			"two that say it":      {[]ChangePair{gone, gone, stopped, stopped}, Fewer},
			"it had no chance":     {[]ChangePair{other, other, other, other}, NotSeen},
			"only with the change": {[]ChangePair{gone, gone, gone, moved}, Fewer},
			"it came up before":    {[]ChangePair{gone, gone, gone, never}, Fewer},
		} {
			v, next := Change(tt.pairs, true)
			assert.Empty(t, next, name)
			assert.Equal(t, tt.want, v.Problem, name)
			v, _ = Change(tt.pairs, false)
			assert.Equal(t, NotAsked, v.Problem, name)
		}
	})
	t.Run("a request that is worse runs again", func(t *testing.T) {
		t.Parallel()
		one := pair(right, wrong)
		others := []ChangePair{pair(right, right), pair(wrong, right), pair(right, unclear)}
		again := func() (*ChangeVerdict, []Next) { return Change(append([]ChangePair{one}, others...), true) }
		v, next := again()
		assert.Equal(t, []Next{{Number: 2}, {With: true, Number: 2}}, next)
		assert.Empty(t, v.Worse)
		assert.Equal(t, 1, v.OnceWorse)
		assert.Equal(t, 1, v.Kept)
		assert.Equal(t, 1, v.Better)
		one.Without, one.With = append(one.Without, right), append(one.With, wrong)
		_, next = again()
		assert.Equal(t, []Next{{Number: 3}, {With: true, Number: 3}}, next)
		one.Without = append(one.Without, right)
		_, next = again()
		assert.Equal(t, []Next{{With: true, Number: 3}}, next, "after a stop")
		one.With = append(one.With, wrong)
		v, next = again()
		assert.Empty(t, next)
		assert.Equal(t, []int{0}, v.Worse)
		assert.Zero(t, v.OnceWorse)
		one.With[1] = right
		v, next = again()
		assert.Empty(t, next, "once it came right, it was chance")
		assert.Empty(t, v.Worse)
		assert.Equal(t, 1, v.OnceWorse)
	})
}

// TestChange_ErrorRates has a change that does nothing. Each request has its own chance that the problem comes up, the same
// on both sides, and all of a grid are tried.
func TestChange_ErrorRates(t *testing.T) {
	t.Parallel()
	steps := []float64{0, 0.1, 0.2, 0.3, 0.4, 0.45, 0.5, 0.6, 0.7, 0.8, 0.9, 1}
	for requests := FewestRequests; requests <= MostRequests; requests++ {
		worst := 0.0
		chances := make([]float64, requests)
		var try func(int)
		try = func(at int) {
			if at < requests {
				for _, chances[at] = range steps {
					try(at + 1)
				}
				return
			}
			gone := 0.0
			for seen := range 1 << (2 * requests) { // One bit for each run.
				p, without, with := 1.0, 0, 0
				for i, chance := range chances {
					for side := range 2 {
						is := seen>>(2*i+side)&1 == 1
						if !is {
							p *= 1 - chance
							continue
						}
						p *= chance
						without += one(side == 0)
						with += one(side == 1)
					}
				}
				if p > 0 && problemOf(without, with) == Gone {
					gone += p
				}
			}
			worst = max(worst, gone)
		}
		try(0)
		assert.LessOrEqual(t, worst, 0.025, "%d requests", requests)
	}
	// Right without and wrong with it, each time.
	assert.LessOrEqual(t, math.Pow(0.25, timesWorse), 1.0/64)
}
