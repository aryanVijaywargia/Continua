package coding

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
)

// hookSessions is in how many sessions a hook has to say the same about a program before a claim
// about the program has it. A sentence that came only once can be about that one command.
const hookSessions = 2

// readHooks reads what the hooks said that blocked the commands of a group.
func (db *DB) readHooks(ctx context.Context, g *group) error {
	g.hooks = map[*run]hookBlock{}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if r.program == "" || r.mark != agentlog.HookBlocked {
				continue
			}
			output, err := db.text(ctx, r.source, agentlog.Output, r.ref.Seq)
			if err != nil {
				return err
			}
			if block := blockOf(output.Text); block.says != "" {
				g.hooks[r] = block
			}
		}
	}
	return nil
}

// hookRules finds what a hook says again and again, about whatever programs. The hook has one rule
// there, so it is one habit.
func (g *group) hookRules(tried map[string][]*run) (habits []Habit, explained map[*run]bool) {
	explained = map[*run]bool{}
	byRule := map[string][]*run{}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if block, ok := g.hooks[r]; ok {
				byRule[block.rule] = append(byRule[block.rule], r)
			}
		}
	}
	for _, rule := range sortedKeys(byRule) {
		cases := byRule[rule]
		if !cameBack(cases) {
			continue
		}
		times, texts := map[string]int{}, map[string]bool{}
		for _, r := range cases {
			explained[r], texts[r.text] = true, true
			times[r.what()]++
		}
		h := g.habit(HabitRefused, "hook\x00"+rule, cases)
		h.HookSays, h.HookCommand, h.ByHook, h.Programs = g.hooks[h.cases[0]].says, g.hooks[h.cases[0]].command, true, sortedKeys(times)
		slices.SortStableFunc(h.Programs, func(a, b string) int { return cmp.Compare(times[b], times[a]) })
		var uses, same []*run
		for _, program := range h.Programs {
			uses = append(uses, tried[program]...)
		}
		for _, r := range uses {
			if texts[r.text] {
				same = append(same, r)
			}
		}
		h.Name, h.OfTimes, h.OfSessions = strings.Join(h.Programs, ", "), len(uses), len(sessionsOf(uses))
		h.Last = g.lastRefused(&h)
		h.AlsoDenied = slices.ContainsFunc(same, func(r *run) bool { return r.mark == agentlog.Denied })
		h.StillTrue = g.lately(cases) // That the program runs says nothing about what the hook looks for.
		if g.ruleEnded(rule, h.LastSeen, same) {
			h.StillTrue = NoLonger
		}
		h.measured = h.Decision.measure(cases, sessionsOf(uses))
		habits = append(habits, h)
	}
	return habits, explained
}

// ruleEnded reports whether the same commands ran later in several sessions, or the hook said
// something else about them.
func (g *group) ruleEnded(rule string, last time.Time, same []*run) bool {
	var later []*run
	for _, r := range same {
		if r.at.After(last) && (r.mark == agentlog.OK || r.mark == agentlog.Failed || r.mark == agentlog.HookBlocked && g.hooks[r].rule != rule) {
			later = append(later, r)
		}
	}
	return len(sessionsOf(later)) >= quietUses
}

// setHook says for a habit about a program if only a hook refused it, and the newest sentence that
// came in several sessions.
func (g *group) setHook(h *Habit) {
	h.ByHook = !slices.ContainsFunc(h.cases, func(r *run) bool { return r.mark != agentlog.HookBlocked })
	h.HookCommand = g.hooks[h.cases[0]].command
	said := map[string]map[*Session]bool{}
	for _, r := range h.cases {
		rule := g.hooks[r].rule
		if said[rule] == nil {
			said[rule] = map[*Session]bool{}
		}
		said[rule][r.session] = true
	}
	if i := slices.IndexFunc(h.cases, func(r *run) bool { return g.hooks[r].says != "" && len(said[g.hooks[r].rule]) >= hookSessions }); i >= 0 {
		h.HookSays = g.hooks[h.cases[i]].says
	}
}

// CaseText is a command of a habit, and what came back, as far as it is stored: for a blocked one the words of the hook.
type CaseText struct{ Command, Says string }

// CasesWithText returns some cases of a habit, the newest first, and each message once.
func (db *DB) CasesWithText(ctx context.Context, h *Habit, limit int) (cases []CaseText, err error) {
	const longest = 1500
	seen := map[string]bool{}
	for _, r := range h.cases {
		if len(cases) == limit {
			break
		}
		output, err := db.text(ctx, r.source, agentlog.Output, r.ref.Seq)
		if err != nil {
			return nil, err
		}
		if output.Text == "" || seen[output.Text] {
			continue
		}
		seen[output.Text] = true
		cases = append(cases, CaseText{Command: shorten(lineOf(r.text), longest), Says: shorten(output.Text, longest)})
	}
	return cases, nil
}

// lastRefused is the newest line of a habit that has a text.
func (g *group) lastRefused(h *Habit) string {
	i := slices.IndexFunc(h.cases, func(r *run) bool { return r.text != "" })
	if i < 0 {
		return ""
	}
	return oneLine(lineOf(h.cases[i].text))
}

var beforeWork = regexp.MustCompile(`^\s*(?:(?:#[^\n]*\n|cd\s+(?:"[^"]*"|'[^']*'|(?:\\.|[^\s;&|"'\\])+)\s*(?:&&|;|\n))\s*)*`)

// lineOf leaves out the `cd` and the comments with which a command starts. A long folder can hide all
// the rest.
func lineOf(command string) string {
	command = strings.ReplaceAll(command, "\\\n", " ")
	return strings.TrimSpace(command[len(beforeWork.FindString(command)):])
}

// hookBlock is what a hook said when it blocked a command.
type hookBlock struct {
	says string
	// command starts the hook, or is "" when the agent does not name it.
	command string
	// rule is equal for two messages that differ only in a file, a time or their end. No other block
	// counts for it, so that the id of a habit stays when blocks come or go.
	rule string
}

// maxRule is how many characters of a message tell its rule. That is less than a suggestion shows, so
// that two suggestions do not look equal.
const maxRule = 100

// saysNothing is what Claude Code writes for a hook that gave no reason.
const saysNothing = "No stderr output"

// blockOf takes what a hook said about a command out of the text that the agent makes of it.
func blockOf(output string) hookBlock {
	says, command := strings.TrimSpace(output), ""
	if _, rest, ok := strings.Cut(says, "hook error: "); ok && strings.HasPrefix(says, "PreToolUse:") { // Claude Code.
		says = rest
		if name, rest, named := strings.Cut(says, "]: "); named && strings.HasPrefix(name, "[") {
			command, says = name[1:], rest
			if command == "command hook" { // Newer versions tell only the kind.
				command = ""
			}
		}
	} else if _, rest, ok := strings.Cut(says, "blocked by PreToolUse hook: "); ok { // Codex adds the command.
		says, _, _ = strings.Cut(rest, ". Command: ")
	}
	says = strings.Join(strings.Fields(says), " ")
	if says == "" || says == saysNothing {
		return hookBlock{}
	}
	return hookBlock{says: shorten(says, maxTitle), command: command, rule: shorten(changing.ReplaceAllString(says, "$1<…>"), maxRule)}
}

// HookWords returns the parts of HookSays between which stood a file, a time or a long number. The end of a long message is
// not in it.
func (h *Habit) HookWords() []string {
	says := h.HookSays
	if cut, ok := strings.CutSuffix(says, "…"); ok {
		says = cut[:max(0, strings.LastIndexByte(cut, ' '))]
	}
	return strings.Split(changing.ReplaceAllString(says, "$1\x00"), "\x00")
}

// changing is a file with its whole path, a time or a long number. A short number can be the name of
// a rule, and a word with a slash that of a program.
var changing = regexp.MustCompile(`(^|[\s"'` + "`" + `(=:>])(?:~?/[^\s"'` + "`" + `),;:]+|\d+(?:[:.-]\d+){2,}\S*|\d+:\d\d|\d{4,})`)
