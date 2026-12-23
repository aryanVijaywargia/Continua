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
	for _, reason := range v.Reasons {
		says = append(says, reasons[reason])
	}
	if others == 0 || v.has(verdict.Broken) {
		return says
	}
	switch {
	case v.Word == verdict.NotTested: // Its own runs say nothing about it.
		return says
	case c.Rescued == 0:
		says = append(says, fmt.Sprintf("%s went wrong without it, and with it %s.", tasksOf(others, n), pick(others, "again", "all of them again")))
		if 2*others > n && v.Word == verdict.NotNeeded {
			says = append(says, "Look at why they go wrong. If they need something that the runs do not have, the tasks are at fault and not the skill.")
		}
	case c.Held == 0:
		says = append(says, fmt.Sprintf("%s went wrong without it. With it, %d came right at the first try, and none each time.", tasksOf(others, n), c.Rescued))
	default:
		says = append(says, fmt.Sprintf("%s went wrong without it. With it, %d came right, each time that it was tried.", tasksOf(others, n), c.Held))
	}
	if c.Broke > 0 {
		says = append(says, fmt.Sprintf("%s that worked without it went wrong with it.", tasksOf(c.Broke, n)))
	}
	return says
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
	if v.Small == nil {
		return nil
	}
	const long = "the long test, with --thorough, also finds a smaller difference"
	switch v.Advice() {
	case Keep:
		says := "How sure is this? Of 40 skills that change nothing, at most 1 gets this answer."
		if v.Small.Right > 0 {
			return []string{says, "The tasks that work without it were tried only once with it, so harm that it does now and then does not show."}
		}
		return []string{says}
	case Drop:
		return []string{
			"How sure is this? A test with few runs sees only a large difference. Of 10 skills with a middle one, such as 90% right and not 60%, about 1 gets this answer too.",
			"Before you delete a skill that you like: " + long + ".",
			"The test looks only for help. It would not see that the skill does harm in tasks that work without it.",
		}
	}
	return []string{"A test with few runs sees only a large difference. If you want to know more, " + long + "."}
}
