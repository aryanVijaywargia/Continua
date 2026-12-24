package answers

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/continua-ai/continua/internal/coding"
)

// errorOfHook finds the message of a shell or an interpreter that could not run the hook. Several of them end with
// the exit code 2, which is the no of a hook. The message starts with it: a hook that runs a check can say the error
// of that check further on.
var errorOfHook = regexp.MustCompile(`^(` +
	`(\S*/)?(ba|da|z)?sh: .*(not found|[Nn]o such file|[Pp]ermission denied|syntax error|Syntax error|unbound variable|parameter not set)` +
	`|\S+: line \d+: .*(command not found|No such file or directory|Permission denied|syntax error|unbound variable|unexpected end of file)` +
	`|\S+\.sh: \d+: .*(not found|Syntax error|parameter not set)` +
	`|\S*[Pp]ython[\d.]*: can't open file ` +
	`|usage: .*: error: ` +
	`|panic: )`)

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
		c.Says += " The hook said " + coding.Code(h.HookSays) + "."
	default:
		c.Says += " In several sessions the hook said " + coding.Code(h.HookSays) + "."
	}
	switch {
	case h.ByHook:
		c.Next = "Read in a case what the hook asks for, and do that. If it does not say it, ask the user. Do not look for a way around the hook."
		if h.AlsoDenied {
			c.Next = "Ask the user before you run it: the same command was also refused by the user or a rule. Do not look for a way around the hook."
		}
		if hookChangedSince(h) { // A task or a line could be about what the hook does no more.
			c.Says += " The hook was changed after that, so this may be over."
			return
		}
		if errorOfHook.MatchString(h.HookSays) {
			c.Says += " That looks like an error of the hook itself, and not like a rule."
			c.Next = "Tell the user that the hook looks broken, and ask how to go on. Do not look for a way around it."
			c.Change = "Repair the hook. It seems to block commands because it ends with an error of its own, so no line in " + InstructionFile(h.Agent) + " helps."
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

// wordOfCommand finds one word of a command, of which parts can be in quotes.
var wordOfCommand = regexp.MustCompile(`(?:"[^"]*"|'[^']*'|[^\s"'])+`)

// hookChangedSince reports whether a file that the command of the hook names is newer than the last time that the hook
// blocked something. Git also writes files anew. Then the suggestion only waits for the next time.
func hookChangedSince(h *coding.Habit) bool {
	inProject := strings.NewReplacer(`"`, "", `'`, "", "$CLAUDE_PROJECT_DIR", h.Repository.Path, "${CLAUDE_PROJECT_DIR}", h.Repository.Path)
	for _, word := range wordOfCommand.FindAllString(h.HookCommand, -1) {
		word = inProject.Replace(word)
		if rest, ok := strings.CutPrefix(word, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				continue
			}
			word = filepath.Join(home, rest)
		}
		if !filepath.IsAbs(word) {
			if h.Repository.Path == "" {
				continue
			}
			word = filepath.Join(h.Repository.Path, word)
		}
		if interpreter.MatchString(filepath.Base(word)) {
			continue
		}
		if info, err := os.Stat(word); err == nil && info.Mode().IsRegular() && info.ModTime().After(h.LastSeen) {
			return true
		}
	}
	return false
}

// interpreter is a program that an update of the computer can change, and not the hook.
var interpreter = regexp.MustCompile(`^(env|(ba|da|z)?sh|python[\d.]*|node|deno|bun|npx|uv|uvx|ruby|perl|php)$`)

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
