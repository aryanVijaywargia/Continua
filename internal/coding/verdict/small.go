package verdict

import (
	"errors"
	"fmt"
	"slices"
)

// The rule of the small test. It asks one thing with few runs: does the skill make tasks right that go wrong without it?
//
// Each task runs once without the skill, and those that are right rest. The others run with the skill, then without it, with
// it, and so on, and only a task goes on in which the skill made the difference each time. The answer is Helps as soon as
// enough tasks are left. A skill that changes nothing keeps a task through the first two changes with a chance of at most 1
// in 4, whatever the task is, and through each further one with less. So the chance of a wrong Helps is known for all
// skills without an effect, and keepAt keeps it at 2.5% or less. TestSmall_Exact computes it.
//
// It favours neither side in the dark: a middle effect can end in NotNeeded, and harm in tasks that work without the skill
// is not looked for, because the advice would be the same. TestSmall_ErrorRates has the numbers.

// keepAt is how many tasks have to be left after each step until the answer is Helps, for tests of 6 to 12 tasks.
var keepAt = map[int][]int{
	6:  {5, 4, 3, 2, 2},
	7:  {5, 4, 3, 3, 2},
	8:  {6, 5, 3, 3, 2},
	9:  {6, 5, 4, 3, 2},
	10: {7, 5, 4, 3, 2},
	11: {7, 5, 4, 3, 3},
	12: {7, 6, 4, 3, 3},
}

const (
	// recheckFrom is from how many tasks on a single one that came right with the skill is worth a second look.
	recheckFrom = 8
	// lostOfSmall is how many runs can break in a small test.
	lostOfSmall = 2
	// brokenByIt is in how many tasks a skill that helps in others can do harm. More are too many when they are
	// half as many as those in which it helps.
	brokenByIt = 1
)

// SmallCount says what a small test saw, in tasks.
type SmallCount struct {
	// Right were done right without the skill, at the first try.
	Right int `json:"right"`
	// Rescued went wrong without the skill and came right with it, at the first try of each side.
	Rescued int `json:"rescued"`
	// Unopened came right with the skill at the first try too, but the agent had not opened it, so it says nothing for it.
	Unopened int `json:"unopened,omitempty"`
	// Held are those of Rescued in which the skill made the difference each time that it was tried.
	Held int `json:"held"`
	// Broke are those of Right that went wrong with the skill. Only a skill that is about to get Helps is tried there.
	Broke int `json:"broke"`
}

// Next is a run that the rule of the small test needs: the one with this number, from 1, of a task on one side.
type Next struct {
	Task   int
	With   bool
	Number int
}

// SmallRuns is how few and how many runs a small test takes, and how many at least 7 of 10 tests do not go above. Runs
// that break and are done again are not in it.
func SmallRuns(tasks int) (fewest, usual, most int) {
	at := keepAt[tasks]
	if at == nil {
		return 0, 0, 0
	}
	most = 2 * tasks
	for _, enough := range at[:len(at)-1] { // One task less than enough goes on, when a later step can still be enough.
		if enough > at[len(at)-1] {
			most += enough - 1
		}
	}
	return tasks, 3 * tasks, most
}

// Small looks at the runs of a small test. With GoOn it says which ones have to come next. The tasks can have different
// numbers of runs, in the order in which they ran.
func Small(test *Test) (*Verdict, []Next, error) {
	enough := keepAt[len(test.Tasks)]
	if enough == nil {
		return nil, nil, fmt.Errorf("%w: a small test needs 6 to 12 tasks", ErrTest)
	}
	s := &small{test: test, v: &Verdict{Word: GoOn, Small: &SmallCount{}}}
	if test.LostWithout+test.LostWith > lostOfSmall {
		s.v.end(NotTested, Broken) // It has no count that is worth a look.
		return s.v, nil, nil
	}
	next, err := s.walk(enough)
	if err != nil {
		return nil, nil, err
	}
	return s.v, next, nil
}

type small struct {
	test *Test
	v    *Verdict
	// tried and opened count the first tries with the skill, and in how many of them the agent opened it.
	tried, opened int
}

func (s *small) walk(enough []int) ([]Next, error) {
	all := make([]int, len(s.test.Tasks))
	for i := range all {
		all[i] = i
	}
	right, next := s.passed(all, false, 1)
	if next != nil {
		return next, nil
	}
	count := s.v.Small
	count.Right = len(right)
	s.v.PassedWithout = float64(len(right)) / float64(len(all))
	left := without(all, right)
	if len(left) == 0 {
		s.v.end(NotNeeded, TooEasy)
		return nil, nil
	}
	for step := 1; step <= len(enough); step++ {
		with := step%2 == 1
		passed, next := s.passed(left, with, step/2+1)
		if next != nil {
			return next, nil
		}
		if with {
			left = passed
		} else {
			left = without(left, passed)
		}
		count.Held = len(left)
		if step == 1 {
			count.Rescued = len(left)
			s.look(without(all, right))
		}
		switch {
		case s.opened == 0:
			s.v.end(NotTested, NeverOpened)
		case len(left) >= enough[step-1]:
			return s.others(right), nil
		case len(left) == 0 && (step == 1 || step == 2 && count.Rescued == 1 && len(all) >= recheckFrom) && 2*s.opened >= s.tried:
			if s.v.PassedWithout < hard { // The tasks can be wrong, and not the skill.
				s.v.end(CantTell, TooHard)
			} else {
				s.v.Word = NotNeeded
			}
		case step == 1 && len(left) == 1 && len(all) >= recheckFrom: // One more run can show that it was chance.
			continue
		case len(left) < enough[len(enough)-1]:
			s.v.end(CantTell, s.why(len(left)))
		default:
			continue
		}
		return nil, nil
	}
	return nil, errors.Join(ErrTest, errors.New("the rule has no word after its last step"))
}

// look counts the openings at the first try with the skill.
func (s *small) look(tried []int) {
	s.tried = len(tried)
	for _, i := range tried {
		run := s.test.Tasks[i].With[0]
		s.opened += one(run.Opened)
		s.v.Small.Unopened += one(run.Passed && !run.Opened)
	}
}

func (s *small) why(left int) Reason {
	switch {
	case 2*s.opened < s.tried:
		return RarelyOpened
	case left == 1:
		return OneTask
	}
	return Unclear
}

// others tries the skill once in the tasks that were right without it, so that one which breaks as much as it repairs
// does not get Helps.
func (s *small) others(right []int) []Next {
	passed, next := s.passed(right, true, 1)
	if next != nil {
		return next
	}
	count := s.v.Small
	if count.Broke = len(right) - len(passed); count.Broke > brokenByIt && 2*count.Broke >= count.Held {
		s.v.end(CantTell, Breaks)
		return nil
	}
	s.v.Word = Helps
	return nil
}

// passed are those of the tasks that came right in their run with this number, or the runs that are missing. A task that
// came right while the agent did not open the skill says nothing for it, except where it was right before.
func (s *small) passed(tasks []int, with bool, number int) (passed []int, next []Next) {
	for _, i := range tasks {
		task := &s.test.Tasks[i]
		runs := task.Without
		if with {
			runs = task.With
		}
		switch {
		case len(runs) < number:
			next = append(next, Next{Task: i, With: with, Number: number})
		case runs[number-1].Passed && (!with || runs[number-1].Opened || task.Without[0].Passed):
			passed = append(passed, i)
		}
	}
	return passed, next
}

func without(all, some []int) (rest []int) {
	for _, i := range all {
		if !slices.Contains(some, i) {
			rest = append(rest, i)
		}
	}
	return rest
}
