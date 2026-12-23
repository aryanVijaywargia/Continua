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
			if block := blockOf(output.Text, r.text); block.says != "" {
				g.hooks[r] = block
			}
		}
	}
	joinRules(g.hooks)
	return nil
}

// joinRules gives all blocks of one rule the name that the oldest of them has. A hook can name a file
// that stands in another form in one command than in the next one, add something at the end that
// changes each time, or get another path, and it is still the same rule.
func joinRules(hooks map[*run]hookBlock) {
	runs := make([]*run, 0, len(hooks))
	for r := range hooks {
		runs = append(runs, r)
	}
	slices.SortFunc(runs, func(a, b *run) int {
		return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.source, b.source), cmp.Compare(a.ref.Seq, b.ref.Seq))
	})
	// With each key, the block that is the oldest one known to be of the same rule.
	rules, oldest := map[string]int{}, make([]int, len(runs))
	root := func(i int) int {
		for oldest[i] != i {
			i = oldest[i]
		}
		return i
	}
	for i, r := range runs {
		oldest[i] = i
		for _, key := range hooks[r].sameAs {
			at, ok := rules[key]
			if !ok {
				rules[key] = i
				continue
			}
			a, b := root(at), root(i)
			oldest[max(a, b)] = min(a, b)
		}
	}
	for i, r := range runs {
		block := hooks[r]
		block.rule = hooks[runs[root(i)]].rule
		hooks[r] = block
	}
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
		h.HookSays, h.ByHook, h.Programs = g.hooks[h.cases[0]].says, true, sortedKeys(times)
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

// lastRefused is the newest line of a habit that has a text.
func (g *group) lastRefused(h *Habit) string {
	i := slices.IndexFunc(h.cases, func(r *run) bool { return r.text != "" })
	if i < 0 {
		return ""
	}
	return oneLine(withoutFolder(h.cases[i].text))
}

var changesFolder = regexp.MustCompile(`^\s*cd\s+(?:"[^"]*"|'[^']*'|(?:\\.|[^\s;&|"'\\])+)\s*(?:&&|;|\n)\s*`)

// withoutFolder leaves out the `cd` with which a line starts. A long folder can hide all the rest.
func withoutFolder(line string) string {
	return line[len(changesFolder.FindString(line)):]
}

// hookBlock is what a hook said when it blocked a command.
type hookBlock struct {
	says string
	// rule is the hook with what it said, and equal for two commands that it names in the same sentence.
	rule string
	// sameAs has what two blocks of one rule can have in common: one of them is enough.
	sameAs []string
}

const (
	// ownWords is how many words a message needs to stand for a rule whichever hook said it. Two
	// hooks can say "not allowed" about different things.
	ownWords = 4
	// maxShown is how many characters of a message a suggestion shows. Two that are equal so far look
	// like one rule to the reader.
	maxShown = 120
)

// saysNothing is what Claude Code writes for a hook that gave no reason.
const saysNothing = "No stderr output"

// blockOf takes what a hook said about a command out of the text that the agent makes of it.
func blockOf(output, command string) hookBlock {
	hook, says := "", strings.TrimSpace(output)
	if _, rest, ok := strings.Cut(says, "hook error: "); ok && strings.HasPrefix(says, "PreToolUse:") { // Claude Code.
		says = rest
		if name, rest, named := strings.Cut(says, "]: "); named && strings.HasPrefix(name, "[") {
			hook, says = name[1:], rest
		}
	} else if _, rest, ok := strings.Cut(says, "blocked by PreToolUse hook: "); ok { // Codex adds the command.
		says, _, _ = strings.Cut(rest, ". Command: ")
	}
	words := strings.Fields(says)
	says = strings.Join(words, " ")
	if says == "" || says == saysNothing {
		return hookBlock{}
	}
	const around = "\"'`.,:;()"
	named := map[string]bool{}
	if args := strings.Fields(command); len(args) > 1 {
		for _, arg := range args[1:] {
			named[strings.Trim(arg, around)] = true
		}
	}
	for i, word := range words {
		if word = strings.Trim(word, around); word != "" && named[word] {
			words[i] = "<argument>"
		}
	}
	masked := strings.Join(words, " ")
	who := hook
	if len(words) >= ownWords {
		who = ""
	}
	return hookBlock{
		says: shorten(says, maxTitle), rule: hook + "\x00" + masked,
		sameAs: []string{who + "\x00" + shorten(masked, maxShown), who + "\x00" + shorten(says, maxShown)},
	}
}
