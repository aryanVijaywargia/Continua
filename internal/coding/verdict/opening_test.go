package verdict

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// check makes requests of a kind of which so many opened the skill, each with this number of runs.
func check(kind RequestKind, requests, runs, opened int) []Request {
	all := make([]Request, requests)
	for i := range all {
		all[i] = Request{Kind: kind, Opened: make([]bool, runs)}
	}
	for i := range opened {
		all[i%requests].Opened[i/requests] = true
	}
	return all
}

func TestOpenings(t *testing.T) {
	for _, test := range []struct {
		name                 string
		runs                 int
		named, unnamed, near int
		lost                 int
		want                 Reach
		isBroad              bool
	}{
		{"each time", 1, 6, 6, 0, 0, Opens, false},
		{"nearly each time", 1, 6, 4, 1, 0, Opens, false},
		{"not clear yet", 1, 6, 3, 0, 0, OneMoreRun, false},
		{"nearly never", 1, 3, 0, 0, 0, Rarely, false},
		{"for everything", 1, 6, 6, 2, 0, Opens, true},
		{"many broken runs", 1, 6, 6, 8, 4, NoReach, false},
		{"a few broken runs", 1, 6, 6, 0, 2, Opens, false},
		{"each time, two runs", 2, 11, 9, 2, 0, Opens, false},
		{"sometimes", 2, 9, 6, 3, 0, Sometimes, true},
		{"only with its words", 2, 11, 2, 0, 0, OnlyNamed, false},
		{"rarely, two runs", 2, 5, 3, 0, 0, Rarely, false},
		{"only with its words, not clear yet", 1, 6, 0, 0, 0, OneMoreRun, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			all := append(check(Named, 6, test.runs, test.named), check(Unnamed, 6, test.runs, test.unnamed)...)
			all = append(all, check(Near, 8, test.runs, test.near)...)
			all = append(all, check(Far, 4, 1, 0)...)
			got, err := Openings(all, test.lost)
			require.NoError(t, err)
			assert.Equal(t, test.want, got.Reach)
			assert.Equal(t, test.isBroad, got.TooBroad)
			assert.Equal(t, Count{test.named, 6 * test.runs}, got.Named)
			assert.Equal(t, Count{0, 4}, got.Far)
		})
	}
	for name, all := range map[string][]Request{
		"too few":        append(needing(1, 12, 0)[1:], check(Near, 8, 1, 0)...),
		"one kind":       append(check(Named, 12, 1, 12), check(Near, 8, 1, 0)...),
		"no near ones":   needing(1, 12, 0),
		"no runs":        append(append(check(Named, 6, 0, 0), check(Unnamed, 6, 0, 0)...), check(Near, 8, 0, 0)...),
		"different runs": append(needing(2, 12, 0), check(Near, 8, 1, 0)...),
		"no kind":        append(needing(1, 12, 0), check("other", 8, 1, 0)...),
	} {
		_, err := Openings(all, 0)
		require.ErrorIs(t, err, ErrTest, name)
	}
}

// needing makes the 12 requests that need the skill, of which so many opened it in the first and the second run.
func needing(runs, first, second int) []Request {
	all := append(check(Named, 6, runs, 0), check(Unnamed, 6, runs, 0)...)
	for i := range all {
		place := i*2%12 + i/6 // Both kinds in turn.
		all[i].Opened = []bool{place < first, place < second}[:runs]
	}
	return all
}

func TestOpenings_Kinds(t *testing.T) {
	look := func(named, unnamed, near, far []Request) *Opening {
		got, err := Openings(append(append(append(named, unnamed...), near...), far...), 0)
		require.NoError(t, err)
		return got
	}
	got := look(check(Named, 8, 2, 16), check(Unnamed, 16, 2, 0), check(Near, 8, 2, 0), check(Far, 4, 1, 0))
	assert.Equal(t, OnlyNamed, got.Reach, "though it opens in a third of all runs")
	got = look(check(Named, 6, 1, 6), check(Unnamed, 18, 1, 0), check(Near, 8, 1, 0), nil)
	assert.Equal(t, OneMoreRun, got.Reach)
	got = look(check(Named, 6, 1, 6), check(Unnamed, 6, 1, 6), check(Near, 8, 1, 1), check(Far, 4, 1, 2))
	assert.True(t, got.TooBroad, "it opens for anything")
	got = look(check(Named, 6, 1, 6), check(Unnamed, 6, 1, 6), check(Near, 8, 1, 1), check(Far, 4, 1, 1))
	assert.False(t, got.TooBroad)
}

// How often the check gives a wrong answer for a skill whose true share is known, when all runs are independent.
func TestOpenings_ErrorRates(t *testing.T) {
	often := func(n, k int, share float64) float64 {
		choose := 1.0
		for i := range k {
			choose *= float64(n-i) / float64(i+1)
		}
		return choose * math.Pow(share, float64(k)) * math.Pow(1-share, float64(n-k))
	}
	answers := func(share float64) map[Reach]float64 {
		sum := map[Reach]float64{}
		for first := range 13 {
			one, err := Openings(append(needing(1, first, 0), check(Near, 8, 1, 0)...), 0)
			require.NoError(t, err)
			if one.Reach != OneMoreRun {
				sum[one.Reach] += often(12, first, share)
				continue
			}
			for second := range 13 {
				two, err := Openings(append(needing(2, first, second), check(Near, 8, 2, 0)...), 0)
				require.NoError(t, err)
				sum[two.Reach] += often(12, first, share) * often(12, second, share)
			}
		}
		return sum
	}
	assert.Greater(t, answers(0.9)[Opens], 0.95)
	assert.Less(t, answers(0.5)[Opens], 0.03)
	assert.Less(t, answers(0.6)[Rarely], 0.03)
	assert.Greater(t, answers(0.1)[Rarely], 0.98)
	for share, sum := range map[float64]float64{0.5: answers(0.5)[Rarely], 0.7: answers(0.7)[Opens]} {
		assert.Less(t, sum, 0.35, share)
		t.Logf("a share of %.1f gets the wrong answer in %.3f", share, sum)
	}

	broad := func(runs int, share float64) (sum float64) {
		for opened := range 8*runs + 1 {
			o, err := Openings(append(needing(runs, 12, 12), check(Near, 8, runs, opened)...), 0)
			require.NoError(t, err)
			if o.TooBroad {
				sum += often(8*runs, opened, share)
			}
		}
		return sum
	}
	for runs := 1; runs <= 2; runs++ {
		assert.Less(t, broad(runs, 0.05), 0.06)
		assert.Greater(t, broad(runs, 0.4), 0.85)
	}
}
