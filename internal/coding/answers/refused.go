package answers

import (
	"fmt"
	"strings"

	"github.com/continua-ai/continua/internal/coding"
)

// refused says what the user, a rule or a hook refused again and again.
func (c *Claim) refused(h *coding.Habit) {
	what := command(h.Name)
	switch {
	case len(h.Programs) > 1:
		what = programs(h.Programs)
		c.Says = fmt.Sprintf("A hook blocked commands in %s with the same message. They ran %s.", sessions(h.Sessions), what)
	case h.ByHook:
		c.Says = fmt.Sprintf("A hook blocked %s in %d of the %s that tried it.", what, h.Sessions, sessions(h.OfSessions))
	default:
		c.Says = fmt.Sprintf("%s was refused in %d of the %s that tried it, by the user, a rule or a hook.", what, h.Sessions, sessions(h.OfSessions))
	}
	if h.Last != "" && h.Last != h.Name {
		c.Says += " The last one was " + command(h.Last) + "."
	}
	switch {
	case h.HookSays == "":
	case h.Programs != nil:
		c.Says += " The hook said " + command(h.HookSays) + "."
	default:
		c.Says += " In several sessions the hook said " + command(h.HookSays) + "."
	}
	switch {
	case h.ByHook:
		c.Next = "Read in a case what the hook asks for, and do that. If it does not say it, ask the user. Do not look for a way around the hook."
		if h.AlsoDenied {
			c.Next = "Ask the user before you run it: the same command was also refused by the user or a rule. Do not look for a way around the hook."
		}
		// The words of the hook are not the line: they can name a way to skip it, or be an error of the hook.
		c.Change = "Say in one line what the hook asks for before " + what + ", in your own words, so that agents do it from the start. Leave out any way to skip the hook. If the hook itself is broken, repair it instead."
		c.Where = InstructionFile(h.Agent)
	case h.MostlyAllowed:
		c.Next = "Ask the user before you do what a refused run did. Look at the cases for it, because most runs of the program were allowed. Do not look for another way to do the same."
	default:
		c.Next = "Ask the user before you run it. Do not look for another way to do the same."
	}
}

// programs names the first of them.
func programs(names []string) string {
	const most = 5
	if len(names) > most {
		return fmt.Sprintf("%s and %d more", commands(names[:most]), len(names)-most)
	}
	return commands(names[:len(names)-1]) + " and " + command(names[len(names)-1])
}

func commands(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = command(name)
	}
	return strings.Join(quoted, ", ")
}
