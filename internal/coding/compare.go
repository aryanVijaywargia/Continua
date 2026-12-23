package coding

import (
	"cmp"
	"math"
	"slices"
)

const (
	// comparedSessions is how many sessions each side needs before two sides are compared, and
	// sameSessions how many it takes to say that nothing big changed.
	comparedSessions = 10
	sameSessions     = 30
	// How seldom chance alone may make such a difference. The problem that a change was for is one
	// question. The other numbers are looked at for each change, so they need more.
	chanceOfOwn, chanceOfOther = 0.05, 0.01
	// A share has to differ by this much, and another number by this part of it, to count.
	leastShare, leastPart = 0.1, 0.2
	// Two shares are the same when their difference is, with a certainty of 95 % on each side, less
	// than widestSame. A few sessions can hide a large one.
	widestSame, certain = 0.2, 1.645
)

// Trend says how a number is after a change, as in the contract.
type Trend string

// The trends. TrendUnknown is for too few sessions, for a difference that chance can explain, and for
// one that comes from more sessions in another project.
const (
	TrendLower   Trend = "lower"
	TrendHigher  Trend = "higher"
	TrendSame    Trend = "same"
	TrendUnknown Trend = "unknown"
)

// Compared is one number of the sessions before a change and of those after it.
type Compared struct {
	// Before and After are parts of the sessions, or the middle one of their numbers.
	Before, After float64
	// SessionsBefore and SessionsAfter are how many have the number.
	SessionsBefore, SessionsAfter int
	Trend                         Trend
}

// counts is in how many of the sessions of one project something was.
type counts struct{ with, all, withAfter, allAfter int }

// values has a number that each session of one project has.
type values struct{ before, after []float64 }

// compareShares compares in how many sessions something was. When there are more projects, the
// difference has to be there within the projects too: else it only shows that the work moved.
func compareShares(projects []counts, chance float64) Compared {
	var sum counts
	for _, p := range projects {
		sum = counts{sum.with + p.with, sum.all + p.all, sum.withAfter + p.withAfter, sum.allAfter + p.allAfter}
	}
	c := Compared{SessionsBefore: sum.all, SessionsAfter: sum.allAfter, Before: shareWith(sum.with, sum.all), After: shareWith(sum.withAfter, sum.allAfter)}
	within, byChance := withinProjects(projects)
	all := c.After - c.Before
	c.Trend = c.trend(within, leastShare, max(byChance, fisher(sum.with, sum.all-sum.with, sum.withAfter, sum.allAfter-sum.withAfter)) < chance, func() bool {
		wide := certain * math.Sqrt(c.Before*(1-c.Before)/float64(sum.all)+c.After*(1-c.After)/float64(sum.allAfter))
		return max(math.Abs(all), math.Abs(within)) < leastShare && math.Abs(all)+wide < widestSame
	})
	return c
}

// compareValues compares a number that each session has, as compareShares does.
func compareValues(projects []values) Compared {
	var sum values
	for _, p := range projects {
		sum.before, sum.after = append(sum.before, p.before...), append(sum.after, p.after...)
	}
	c := Compared{SessionsBefore: len(sum.before), SessionsAfter: len(sum.after), Before: middleOf(sum.before), After: middleOf(sum.after)}
	// How much more it is in each project, as a part of what it was. Those with more sessions count more.
	var within, weights float64
	for _, p := range projects {
		if before := middleOf(p.before); before > 0 && len(p.after) > 0 {
			weight := weightOf(len(p.before), len(p.after))
			within, weights = within+weight*(middleOf(p.after)-before)/before, weights+weight
		}
	}
	if weights > 0 {
		within /= weights
	}
	byChance := max(mannWhitney(projects), mannWhitney([]values{sum}))
	c.Trend = c.trend(within*c.Before, leastPart*c.Before, byChance < chanceOfOther, func() bool {
		return max(math.Abs(c.After-c.Before), math.Abs(within*c.Before)) < leastPart*c.Before
	})
	return c
}

// trend says how the number is. The difference of all sessions and the one within the projects have to
// be large, and in the same direction.
func (c *Compared) trend(within, least float64, isSure bool, isSame func() bool) Trend {
	fewest, all := min(c.SessionsBefore, c.SessionsAfter), c.After-c.Before
	switch {
	case fewest < comparedSessions:
		return TrendUnknown
	case isSure && all < 0 && max(all, within) <= -least:
		return TrendLower
	case isSure && all > 0 && min(all, within) >= least:
		return TrendHigher
	case fewest >= sameSessions && isSame():
		return TrendSame
	default:
		return TrendUnknown
	}
}

func weightOf(before, after int) float64 {
	return float64(before) * float64(after) / float64(before+after)
}

// withinProjects is the difference of the shares within the projects, and how likely chance alone makes
// it: the test of Cochran, Mantel and Haenszel, or that of Fisher for one project.
func withinProjects(projects []counts) (difference, chance float64) {
	var weights, more, spread float64
	compared, one := 0, counts{}
	for _, p := range projects {
		if p.all == 0 || p.allAfter == 0 {
			continue
		}
		compared, one = compared+1, p
		weight := weightOf(p.all, p.allAfter)
		weights += weight
		difference += weight * (shareWith(p.withAfter, p.allAfter) - shareWith(p.with, p.all))
		n, with := float64(p.all+p.allAfter), float64(p.with+p.withAfter)
		more += float64(p.with) - float64(p.all)*with/n
		spread += float64(p.all) * float64(p.allAfter) * with * (n - with) / (n * n * (n - 1))
	}
	switch {
	case compared == 0:
		return 0, 1
	case compared == 1:
		return difference / weights, fisher(one.with, one.all-one.with, one.withAfter, one.allAfter-one.withAfter)
	case spread == 0:
		return difference / weights, 1
	}
	return difference / weights, math.Erfc(max(0, math.Abs(more)-0.5) / math.Sqrt(2*spread))
}

func shareWith(some, all int) float64 {
	if all == 0 {
		return 0
	}
	return float64(some) / float64(all)
}

func middleOf(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(values))
	half := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[half]
	}
	return (sorted[half-1] + sorted[half]) / 2
}

// fisher is the two-sided exact test of Fisher for two groups with and without something.
func fisher(with, without, withAfter, withoutAfter int) float64 {
	before, after, all := with+without, withAfter+withoutAfter, with+withAfter
	// The chance that so many of all are in the first group.
	chance := func(first int) float64 {
		return math.Exp(choose(before, first) + choose(after, all-first) - choose(before+after, all))
	}
	seen, sum := chance(with), 0.0
	for first := max(0, all-after); first <= min(all, before); first++ {
		if p := chance(first); p <= seen*(1+1e-9) {
			sum += p
		}
	}
	return min(1, sum)
}

// choose is the logarithm of how many ways there are to take k of n.
func choose(n, k int) float64 {
	log := func(n int) float64 { value, _ := math.Lgamma(float64(n) + 1); return value }
	return log(n) - log(k) - log(n-k)
}

// mannWhitney is the two-sided rank test of Mann and Whitney, with the normal approximation, which is
// good enough from comparedSessions on. It looks at the order only, so one huge session decides
// nothing. With more projects it is the one of van Elteren, which orders the sessions of each project
// by themselves.
func mannWhitney(projects []values) float64 {
	var more, spread, correction float64
	for _, p := range projects {
		if len(p.before) == 0 || len(p.after) == 0 {
			continue
		}
		far, varies := ranksOf(p.before, p.after)
		weight := 1 / float64(len(p.before)+len(p.after)+1)
		more, spread = more+weight*far, spread+weight*weight*varies
		correction = max(correction, weight/2)
	}
	if spread == 0 {
		return 1
	}
	return math.Erfc(max(0, math.Abs(more)-correction) / math.Sqrt(2*spread))
}

// ranksOf is how much higher the ranks of the numbers after are than by chance, and how much chance
// lets that vary.
func ranksOf(before, after []float64) (more, varies float64) {
	type value struct {
		of    float64
		after bool
	}
	all := make([]value, 0, len(before)+len(after))
	for _, v := range before {
		all = append(all, value{of: v})
	}
	for _, v := range after {
		all = append(all, value{v, true})
	}
	slices.SortFunc(all, func(a, b value) int { return cmp.Compare(a.of, b.of) })
	n, n1, n2 := float64(len(all)), float64(len(before)), float64(len(after))
	var ranks, ties float64
	for start := 0; start < len(all); {
		end := start + 1
		for end < len(all) && all[end].of == all[start].of {
			end++
		}
		same := float64(end - start)
		ties += same*same*same - same
		for _, v := range all[start:end] {
			if v.after {
				ranks += float64(start+end+1) / 2
			}
		}
		start = end
	}
	return ranks - n2*(n+1)/2, n1 * n2 / 12 * (n + 1 - ties/(n*(n-1)))
}
