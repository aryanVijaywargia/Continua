package skillsuite

import (
	"fmt"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

// smallSays has the answer of a small test in tasks. It has no size in percent: the test goes on only with the tasks in
// which the skill looks good, so a share of its runs would be too high.
func (v *Verdict) smallSays() []string {
	c, n := v.Small, len(v.Tasks)
	others := n - c.Right
	if v.Word == verdict.NotNeeded && others == 0 {
		return []string{
			"The skill is not needed for these tasks.", fmt.Sprintf("All %d tasks were right without it at the first try.", n),
			"Are they like your real work? If that is harder, this says nothing about it.",
		}
	}
	says := []string{words[v.Word]}
	if v.has(verdict.TooHard) { // The usual words are about the runs, and the counts below say the same in tasks.
		says = append(says, "Most tasks went wrong with it and without it. Look at why. If they need something that the runs do not have, or a check is wrong, the tasks are at fault and not the skill.")
	} else {
		for _, reason := range v.Reasons {
			says = append(says, reasons[reason])
		}
	}
	if v.Word == verdict.NotTested { // Its own runs say nothing about it.
		return says
	}
	went := fmt.Sprintf("%s went wrong without it", tasksOf(others, n))
	again := others - c.Rescued - c.Unopened
	switch {
	case again == others:
		says = append(says, fmt.Sprintf("%s, and with it %s.", went, pick(others, "again", "all of them again")))
	case c.Rescued == 0:
		says = append(says, went+".")
	case c.Held == 0:
		says = append(says, fmt.Sprintf("%s. With it, %d came right at the first try, but further runs did not confirm it.", went, c.Rescued))
	case c.Held < c.Rescued:
		says = append(says, fmt.Sprintf("%s. With it, %d came right at the first try, and further runs confirmed that for %d.", went, c.Rescued, c.Held))
	default:
		says = append(says, fmt.Sprintf("%s. With it, %d came right, each time that it was tried.", went, c.Held))
	}
	if c.Unopened > 0 {
		says = append(says, fmt.Sprintf("%d came right in a run with it in which the agent did not open it, so that says nothing for it.", c.Unopened))
	}
	if c.Broke > 0 {
		says = append(says, fmt.Sprintf("%s that worked without it went wrong with it.", tasksOf(c.Broke, n)))
	}
	return says
}

// wantsMore is true after a small test when the long one can say more.
func (v *Verdict) wantsMore() bool {
	return v.Small != nil && !v.has(verdict.Broken) && !v.has(verdict.NeverOpened) && !v.has(verdict.RarelyOpened) && !v.has(verdict.TooHard)
}

func (v *Verdict) has(reason verdict.Reason) bool {
	for _, is := range v.Reasons {
		if is == reason {
			return true
		}
	}
	return false
}

func tasksOf(some, all int) string { return fmt.Sprintf("%d of %d tasks", some, all) }

func pick(n int, one, more string) string {
	if n == 1 {
		return one
	}
	return more
}

// Limits says how sure the answer of a small test is, and what the test does not look for. The numbers are from
// TestSmall_Exact and TestSmall_ErrorRates.
func (v *Verdict) Limits() []string {
	const long = "the long test, with --thorough, also finds a smaller difference"
	switch {
	case v.Small == nil, v.has(verdict.Broken):
		return nil
	case v.has(verdict.NeverOpened), v.has(verdict.RarelyOpened):
		return []string{"Repair the description of the skill first, and then test it again. More runs would not help."}
	case v.has(verdict.TooHard):
		return []string{"Repair the tasks first, and then test it again. More runs would not help."}
	case v.Word == verdict.Helps:
		says := []string{"Could this be luck? Hardly: a skill that does nothing gets this answer in at most 1 of 40 tests."}
		if v.Small.Right > 0 {
			says = append(says, "The tasks that work without it were tried only once with it, so harm that it does now and then does not show.")
		}
		return says
	case v.Word == verdict.NotNeeded:
		return []string{
			"How sure is this? A test with few runs sees only a large difference. A skill that brings 60% right to 90% gets this answer in about 1 of 10 tests, and one that brings 80% to 98% in up to half of them.",
			"Before you delete a skill that you like: " + long + ".",
			"The test looks only for help. It would not see that the skill does harm in tasks that work without it.",
		}
	}
	return []string{"A test with few runs sees only a large difference. If you want to know more, " + long + "."}
}
