// Package verdict says what the runs of a skill test show. It compares runs of the same tasks with the
// skill and without it, and knows nothing of files, agents or the database.
//
// There are two rules, and both are fixed before the first run. The one of the small test is in small.go. The one of the
// thorough test looks at the results after 2, 3 and 4 runs of each task on each side, and stops at a clear one. Looking
// several times makes chance finds more likely, so the limit for each look is stricter than usual, and a first result has
// to come again in new runs until it is confirmed. TestRule_ErrorRates checks how often the rule is wrong on made-up tests
// with a known truth.
package verdict

import (
	"errors"
	"math"
)

// Word is what a test says about one skill, one model and one promise.
type Word string

// The words. A skill that costs more never hurts for that reason: Cost has its own line.
const (
	Helps     Word = "helps"
	Hurts     Word = "hurts"
	NotNeeded Word = "not_needed"
	CantTell  Word = "cant_tell"
	NotTested Word = "not_tested"
	// GoOn is no answer yet: the next run of each task decides.
	GoOn Word = "go_on"
)

// Reason says why a word is not a clearer one.
type Reason string

// The reasons.
const (
	// Broken is for a test that lost many runs, or many more on one side.
	Broken Reason = "broken"
	// NeverOpened is for a skill that no agent opened, and RarelyOpened for one that few did.
	NeverOpened  Reason = "never_opened"
	RarelyOpened Reason = "rarely_opened"
	// TooEasy is for tasks that work without the skill, and TooHard for those that work on neither side.
	TooEasy Reason = "too_easy"
	TooHard Reason = "too_hard"
	// OneTask is for a difference that is from a single task.
	OneTask Reason = "one_task"
	// NoGap is for sides that are so close after the first look that more runs would not help.
	NoGap Reason = "no_gap"
	// NotAgain is for a first result that did not come again in new runs.
	NotAgain Reason = "not_again"
	// Breaks is for a skill that helps in some tasks and does harm in others.
	Breaks Reason = "breaks"
	// Unclear is for a difference that chance can explain.
	Unclear Reason = "unclear"
)

const (
	firstLook, lastLook = 2, 4
	// firstLevel is how likely chance alone may make a difference like the one of a first result, at each
	// look, and confirmLevel the same for the first try to confirm it.
	firstLevel, confirmLevel = 0.01, 0.025
	rounding                 = 1e-9
	// leastTasks is how many tasks a test needs. With fewer, a result says more about the tasks than about the skill.
	leastTasks = 4
	// needed is the smallest gain for which a skill is worth its place, and quiet the 1.645 of a range that
	// has the true gain in 9 of 10 tests.
	needed, quiet = 0.10, 1.645
	// easy is from which share of passes without the skill there is no room for a gain.
	easy = 0.9
	// hard is below which share of passes on both sides the tasks say nothing about the skill.
	hard = 0.5
	// openedRuns is in how many runs of a task the skill has to be opened, and openedTasks in how many tasks,
	// until a test can say that it is not needed.
	openedRuns, openedTasks = 2, 3
	// mostLost is which share of the runs can be lost, and lostGap how many more on one side.
	mostLost, lostGap = 0.1, 5
)

// Run is one try of an agent at a task.
type Run struct {
	Passed bool
	// Opened is true when the agent opened the skill. All runs count, also those that did not.
	Opened bool
	// Cost is what the run cost, in any unit and without what depends on the runs before it, or 0 when it is not
	// known. Whole is all that it cost.
	Cost, Whole float64
}

// Task has the runs of one task, in the order in which they ran.
type Task struct {
	Without, With []Run
}

// Test is all that a verdict is made from.
type Test struct {
	Tasks []Task
	// LostWithout and LostWith count the runs that broke for a reason that is not the agent's.
	LostWithout, LostWith int
}

// Verdict is the answer to a test, or GoOn.
type Verdict struct {
	Word Word
	// Runs is how many runs of each task and side it is made from.
	Runs    int
	Reasons []Reason
	// PassedWithout and PassedWith are shares of all runs.
	PassedWithout, PassedWith float64
	// Low and High are the range of the gain. A first result shows it too large, so the page shows a range
	// only for a confirmed one, or for CantTell and NotNeeded.
	Low, High float64
	// ByChanceHelps is how likely a skill that changes nothing looks at least this helpful, and
	// ByChanceHurts the same for harmful.
	ByChanceHelps, ByChanceHurts float64
	// Strongest is the task with the largest part of the gain or the loss, and Share its part of all tasks
	// that go the same way.
	Strongest int
	Share     float64
	// Worse has the tasks with fewer passes with the skill.
	Worse []int
	// Small is there for a small test, which has no more than it, PassedWithout, Word and Reasons.
	Small *SmallCount
}

// ErrTest is for a test that has no verdict at all, because it was not made as the rule wants it.
var ErrTest = errors.New("no verdict")

// First looks at the first round of a test, after each run of all tasks on both sides.
func First(test *Test) (*Verdict, error) {
	v, c, err := look(test)
	if err != nil || v.Word != GoOn {
		return v, err
	}
	switch runs := v.Runs; {
	case runs < firstLook:
	case c.opened == 0: // A gain without the skill is chance, however large it is.
		v.end(NotTested, NeverOpened)
	case v.ByChanceHelps <= firstLevel+rounding && c.twoTasks(1):
		v.Word = Helps
	case v.ByChanceHurts <= firstLevel+rounding && c.twoTasks(-1):
		v.Word = Hurts
	case runs == firstLook && math.Abs(v.PassedWith-v.PassedWithout) < needed-rounding && v.PassedWithout < easy-rounding:
		v.end(CantTell, NoGap)
		c.reasons(v)
	case runs == lastLook:
		c.last(v)
	}
	return v, nil
}

// Confirm looks at new runs after a first result, which is Helps or Hurts. try is 1 for the first time. It
// answers with the same word, or with CantTell.
func Confirm(test *Test, first Word, try int) (*Verdict, error) {
	if first != Helps && first != Hurts || try < 1 {
		return nil, errors.Join(ErrTest, errors.New("only a first result can be confirmed"))
	}
	v, c, err := look(test)
	if err != nil || v.Word != GoOn {
		return v, err
	}
	if v.Runs%firstLook != 0 { // This round has only two looks.
		return v, nil
	}
	chance, sign := v.ByChanceHelps, 1
	if first == Hurts {
		chance, sign = v.ByChanceHurts, -1
	}
	switch {
	case c.opened == 0:
		v.end(NotTested, NeverOpened)
	// Each new try is another chance to be lucky, so it has to show more.
	case chance <= confirmLevel/math.Pow(2, float64(try-1))+rounding && c.twoTasks(sign):
		v.Word = first
	case v.Runs == lastLook:
		v.end(CantTell, NotAgain)
		c.reasons(v)
	}
	return v, nil
}

func (v *Verdict) end(word Word, reasons ...Reason) {
	v.Word, v.Reasons = word, append(v.Reasons, reasons...)
}

// counts has the passes of each task.
type counts struct {
	without, with []int
	runs          int
	// opened counts the runs that opened the skill, and openTasks the tasks in which enough did.
	opened, openTasks int
}

// look counts, and answers with GoOn when nothing is wrong with the test itself.
func look(test *Test) (*Verdict, *counts, error) {
	if len(test.Tasks) < leastTasks {
		return nil, nil, errors.Join(ErrTest, errors.New("a test needs at least 4 tasks"))
	}
	c := &counts{runs: len(test.Tasks[0].With)}
	if c.runs < 1 || c.runs > lastLook {
		return nil, nil, errors.Join(ErrTest, errors.New("a round has 1 to 4 runs of each task on each side"))
	}
	allWithout, allWith := 0, 0
	for i := range test.Tasks {
		task := &test.Tasks[i]
		if len(task.With) != c.runs || len(task.Without) != c.runs {
			return nil, nil, errors.Join(ErrTest, errors.New("all tasks need the same number of runs on both sides"))
		}
		without, with, opened := 0, 0, 0
		for j := range c.runs {
			without += one(task.Without[j].Passed)
			with += one(task.With[j].Passed)
			opened += one(task.With[j].Opened)
		}
		c.without, c.with = append(c.without, without), append(c.with, with)
		allWithout, allWith = allWithout+without, allWith+with
		c.opened += opened
		c.openTasks += one(opened >= openedRuns)
	}
	n := c.runs * len(test.Tasks)
	v := &Verdict{Word: GoOn, Runs: c.runs, PassedWithout: float64(allWithout) / float64(n), PassedWith: float64(allWith) / float64(n)}
	v.Low, v.High = gainRange(allWithout, allWith, n)
	v.ByChanceHelps, v.ByChanceHurts = c.byChance()
	c.strongest(v)
	lost := test.LostWithout + test.LostWith
	isMuch := c.runs >= firstLook && float64(lost) > mostLost*float64(2*n+lost) // Two early ones say little.
	if gap := test.LostWithout - test.LostWith; isMuch || gap >= lostGap || gap <= -lostGap {
		v.end(CantTell, Broken)
	}
	return v, c, nil
}

func one(is bool) int {
	if is {
		return 1
	}
	return 0
}

// byChance is an exact test. When the skill changes nothing, each pass of a task was as likely on one side
// as on the other, so it counts all ways to share the passes of each task between its two sides.
func (c *counts) byChance() (helps, hurts float64) {
	ways, passed := []float64{1}, 0
	for i := range c.with {
		all := c.with[i] + c.without[i]
		passed += c.with[i]
		next := make([]float64, len(ways)+c.runs)
		for with := range c.runs + 1 {
			chance := choose(all, with) * choose(2*c.runs-all, c.runs-with) / choose(2*c.runs, c.runs)
			for sum, before := range ways {
				next[sum+with] += before * chance
			}
		}
		ways = next
	}
	for sum, chance := range ways {
		if sum >= passed {
			helps += chance
		}
		if sum <= passed {
			hurts += chance
		}
	}
	return math.Min(helps, 1), math.Min(hurts, 1)
}

func choose(n, k int) float64 {
	if k < 0 || k > n {
		return 0
	}
	ways := 1.0
	for i := 1; i <= k; i++ {
		ways = ways * float64(n-k+i) / float64(i)
	}
	return ways
}

// twoTasks is true when at least two tasks show a clear difference in this direction. One task can be
// special, or have a mistake.
func (c *counts) twoTasks(sign int) bool {
	shown := 0
	for i := range c.with {
		shown += one(2*sign*(c.with[i]-c.without[i]) >= c.runs)
	}
	return shown >= 2
}

// last says what it can after all runs without a clear difference.
func (c *counts) last(v *Verdict) {
	isEnough := c.openTasks >= openedTasks
	switch {
	case c.opened == 0:
		v.end(NotTested, NeverOpened)
	case v.High < needed && v.PassedWithout >= hard && isEnough:
		v.Word = NotNeeded
	default:
		v.end(CantTell)
		c.reasons(v)
		if len(v.Reasons) == 0 {
			v.Reasons = []Reason{Unclear}
		}
	}
}

// reasons adds what stands in the way of a clearer word.
func (c *counts) reasons(v *Verdict) {
	switch {
	case c.opened == 0:
		v.Reasons = append(v.Reasons, NeverOpened)
	case c.openTasks < openedTasks:
		v.Reasons = append(v.Reasons, RarelyOpened)
	}
	switch {
	case v.PassedWithout >= easy-rounding:
		v.Reasons = append(v.Reasons, TooEasy)
	case v.PassedWithout < hard && v.PassedWith < hard:
		v.Reasons = append(v.Reasons, TooHard)
	}
	if v.ByChanceHelps <= firstLevel+rounding || v.ByChanceHurts <= firstLevel+rounding {
		v.Reasons = append(v.Reasons, OneTask)
	}
}

// strongest finds the task that says the most, and those that go against a gain.
func (c *counts) strongest(v *Verdict) {
	sign := 1
	if v.PassedWith < v.PassedWithout {
		sign = -1
	}
	most, all := 0, 0
	for i := range c.with {
		gain := c.with[i] - c.without[i]
		if gain < 0 {
			v.Worse = append(v.Worse, i)
		}
		if gain *= sign; gain > 0 {
			all += gain
			if gain > most {
				most, v.Strongest = gain, i
			}
		}
	}
	if all > 0 {
		v.Share = float64(most) / float64(all)
	}
}

// gainRange is the range of a difference of two shares by Newcombe, from the ranges of both by Wilson.
func gainRange(without, with, n int) (low, high float64) {
	pWithout, lWithout, uWithout := share(without, n)
	pWith, lWith, uWith := share(with, n)
	gain := pWith - pWithout
	return gain - math.Hypot(pWith-lWith, uWithout-pWithout), gain + math.Hypot(uWith-pWith, pWithout-lWithout)
}

func share(passed, n int) (p, low, high float64) {
	x, all := float64(passed), float64(n)
	middle, half := x+quiet*quiet/2, quiet*math.Sqrt(x*(all-x)/all+quiet*quiet/4)
	return x / all, (middle - half) / (all + quiet*quiet), (middle + half) / (all + quiet*quiet)
}
