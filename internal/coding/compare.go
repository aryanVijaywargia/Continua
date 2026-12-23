package coding

import (
	"cmp"
	"math"
	"slices"
	"time"
)

const (
	// comparedSessions is how many sessions each side needs before two sides are compared, and
	// sameSessions how many it takes to say that nothing big changed.
	comparedSessions = 10
	sameSessions     = 30
	// A share has to differ by this much, and another number by this part of it, to count.
	leastShare, leastPart = 0.1, 0.2
	// Two shares are the same when their difference is, with a certainty of 95 % on each side, less
	// than widestSame. A few sessions can hide a large one.
	widestSame, certain = 0.2, 1.645
	// nearestSessions is how many sessions of each side count at most, or all of nearestDays when they are
	// more: the sessions of a day are often the same work.
	nearestSessions, nearestDays = 60, 10
)

// strictness is how seldom chance alone may make such a difference, and such a jump at the change when a
// steady growth is taken out. A jump is harder to see than a difference.
type strictness struct{ chance, jump float64 }

// The problem that a change was for is one question. With 30 sessions on each side, ofOwn finds 5 of 6
// problems that are gone, and says of 1 in 10 that only faded that they are. The other numbers are looked
// at for each change, so they need more.
var (
	ofOwn   = strictness{chance: 0.05, jump: 0.2}
	ofOther = strictness{chance: 0.01, jump: 0.02}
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
	// Gradual is true for a difference that can come from something that grew or shrank all the time, also
	// without the change. Its Trend is TrendUnknown.
	Gradual bool

	// first and last are when the first and the last of these sessions began.
	first, last time.Time
	// isFull is true when no later session can count.
	isFull bool
}

// sample is the value of one session. project is a number for its project.
type sample struct {
	project int
	at      time.Time
	value   float64
	after   bool
	// skipped is how many sessions before it are on neither side.
	skipped int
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
	c.Trend = c.trend(within*c.Before, leastPart*c.Before, byChance < ofOther.chance, func() bool {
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

// leaveOutGradual takes back a trend that is not there any more without what changes little by little. Most
// numbers of a setup grow over the months, and then any day looks as if it had made them larger.
func (c *Compared) leaveOutGradual(samples []sample, chance float64) {
	if c.Trend != TrendLower && c.Trend != TrendHigher {
		return
	}
	jump, byChance := jumpIn(samples)
	if byChance >= chance || jump > 0 != (c.Trend == TrendHigher) {
		c.Trend, c.Gradual = TrendUnknown, true
	}
}

func (c *Compared) setEnds(samples []sample) {
	days := map[string]bool{}
	for _, s := range samples {
		if s.after {
			days[s.at.Local().Format(time.DateOnly)] = true
		}
		if c.first.IsZero() || s.at.Before(c.first) {
			c.first = s.at
		}
		if s.at.After(c.last) {
			c.last = s.at
		}
	}
	c.isFull = c.SessionsAfter >= nearestSessions && len(days) >= nearestDays
}

// jumpIn returns how much higher the values are from one session to the next at the change, when a steady
// growth is taken out, and how likely chance alone makes such a jump. It is a linear regression in which each
// project has a level of its own. The sessions of one day are often the same work, so they count as one
// case of chance (cluster-robust errors). What grew while the change went on is not a jump, so the sessions on
// neither side have a place in the order too.
func jumpIn(samples []sample) (jump, chance float64) {
	n := len(samples)
	order, side, value := make([]float64, n), make([]float64, n), make([]float64, n)
	projects := map[int]bool{}
	for i, s := range samples {
		order[i], side[i], value[i] = float64(i+s.skipped), float64(flag(s.after)), s.value
		projects[s.project] = true
	}
	for _, column := range [][]float64{order, side, value} {
		sums, all := map[int]float64{}, map[int]float64{}
		for i, s := range samples {
			sums[s.project], all[s.project] = sums[s.project]+column[i], all[s.project]+1
		}
		for i, s := range samples {
			column[i] -= sums[s.project] / all[s.project]
		}
	}
	without(side, order)
	without(value, order)
	spread := product(side, side)
	free := n - len(projects) - 2
	if spread < 1e-9 || free < 1 {
		return 0, 1
	}
	jump = product(side, value) / spread
	days := map[string]float64{}
	for i, s := range samples {
		days[s.at.Local().Format(time.DateOnly)] += side[i] * (value[i] - jump*side[i])
	}
	if len(days) < 2 {
		return jump, 1
	}
	var varies float64
	for _, sum := range days {
		varies += sum * sum
	}
	varies *= float64(len(days)) / float64(len(days)-1) * float64(n-1) / float64(free) / (spread * spread)
	if varies < 1e-18 {
		return jump, float64(flag(math.Abs(jump) < 1e-9))
	}
	return jump, student(jump/math.Sqrt(varies), len(days)-1)
}

// student is the two-sided chance of such a value in the t distribution of Student. A few days say much
// less than many. For whole degrees of freedom it is a finite sum (Abramowitz and Stegun, 26.7.3 and 26.7.4).
func student(t float64, degrees int) float64 {
	angle := math.Atan(math.Abs(t) / math.Sqrt(float64(degrees)))
	cos, part, sum := math.Cos(angle), 1.0, 0.0
	first := degrees % 2 // The powers of the cosine are odd for odd degrees, and even for the others.
	if first == 1 {
		part = cos
	}
	for power := first; power <= degrees-2; power += 2 {
		sum += part
		part *= cos * cos * float64(power+1) / float64(power+2)
	}
	inside := math.Sin(angle) * sum
	if first == 1 {
		inside = (angle + inside) * 2 / math.Pi
	}
	return max(0, 1-inside)
}

// without takes out of the values what goes along with the others.
func without(values, others []float64) {
	spread := product(others, others)
	if spread == 0 {
		return
	}
	part := product(values, others) / spread
	for i := range values {
		values[i] -= part * others[i]
	}
}

func product(a, b []float64) (sum float64) {
	for i := range a {
		sum += a[i] * b[i]
	}
	return sum
}

// ranked puts the rank within its project in the place of each value, so that one huge session decides
// nothing.
func ranked(samples []sample) []sample {
	ranks, inOrder := slices.Clone(samples), map[int][]float64{}
	for _, s := range samples {
		inOrder[s.project] = append(inOrder[s.project], s.value)
	}
	for _, values := range inOrder {
		slices.Sort(values)
	}
	for i, s := range samples {
		values := inOrder[s.project]
		less, _ := slices.BinarySearch(values, s.value)
		upTo, _ := slices.BinarySearch(values, math.Nextafter(s.value, math.Inf(1)))
		ranks[i].value = float64(less - (len(values) - upTo)) // How many are lower, less how many are higher.
	}
	return ranks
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
