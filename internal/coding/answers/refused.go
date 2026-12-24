package answers

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/continua-ai/continua/internal/coding"
)

// errorOfHook finds the words with which a shell or an interpreter ends. Claude Code takes the exit code 2 for a no of
// the hook, and Python ends with it too when the file of the hook is gone.
var errorOfHook = regexp.MustCompile(`(?i)^(\S*/)?(ba|da|z)?sh: .*(not found|no such file|permission denied|syntax error|unexpected|unbound variable)` +
	`|: line \d+: .*(not found|no such file|permission denied|syntax error|unexpected|unbound variable)` +
	`|can't open file|traceback \(most recent call last\)|cannot find module |modulenotfounderror|\bsyntaxerror: `)

// refused says what the user, a rule or a hook refused again and again.
func (c *Claim) refused(h *coding.Habit) {
	what := command(h.Name)
	switch {
	case len(h.Programs) > 1:
		c.Says = fmt.Sprintf("A hook blocked commands in %s with the same message. They ran %s.", sessions(h.Sessions), programs(h.Programs))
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
		if errorOfHook.MatchString(h.HookSays) {
			c.Says += " That is an error of the hook itself, and no rule."
			c.Next = "Tell the user that the hook is broken, and ask how to go on. Do not look for a way around it."
			c.Change = "Repair the hook, or switch it off. It blocks commands because it ends with an error of its own, so no line in " + InstructionFile(h.Agent) + " helps."
			return
		}
		// The words of the hook are not the line: they can name a way to skip it. So this is a task, and has no Where.
		before := ""
		if len(h.Programs) <= 1 { // Else the program is not the reason.
			before = " before " + what
		}
		c.Change = "Write one line into " + InstructionFile(h.Agent) + " that says what the hook asks for" + before + ", so that agents do it from the start. Leave out any way to skip the hook."
	default:
		c.Next = "Ask the user before you run it. Do not look for another way to do the same."
	}
}

// programs names them, or only says how many they are.
func programs(names []string) string {
	const most = 5
	if len(names) > most {
		return fmt.Sprintf("%d different programs", len(names))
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
