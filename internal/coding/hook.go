package coding

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

// hookSessions is in how many sessions a hook has to say the same about a program before a claim
// about the program has it. A sentence that came only once can be about that one command.
const hookSessions = 2

// readHooks reads what the hooks said that blocked the commands of a group.
func (db *DB) readHooks(ctx context.Context, g *group) error {
	g.hooks = map[*run]string{}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if r.program == "" || r.mark != agentlog.HookBlocked {
				continue
			}
			output, err := db.text(ctx, r.source, agentlog.Output, r.ref.Seq)
			if err != nil {
				return err
			}
			if says := hookSays(output.Text); says != "" {
				g.hooks[r] = says
			}
		}
	}
	return nil
}

// hookRules finds what a hook says again and again, about whatever programs. The hook has one rule
// there, so it is one habit.
func (g *group) hookRules(tried map[string][]*run) (habits []Habit, explained map[*run]bool) {
	explained = map[*run]bool{}
	bySentence := map[string][]*run{}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if says := g.hooks[r]; says != "" {
				bySentence[says] = append(bySentence[says], r)
			}
		}
	}
	for _, says := range sortedKeys(bySentence) {
		cases := bySentence[says]
		if !cameBack(cases) {
			continue
		}
		times := map[string]int{}
		for _, r := range cases {
			explained[r] = true
			times[r.what()]++
		}
		h := g.habit(HabitRefused, "hook\x00"+says, cases)
		h.HookSays, h.ByHook = says, true
		h.Programs = sortedKeys(times)
		slices.SortStableFunc(h.Programs, func(a, b string) int { return cmp.Compare(times[b], times[a]) })
		var uses []*run
		for _, program := range h.Programs {
			uses = append(uses, tried[program]...)
		}
		h.Name, h.OfTimes, h.OfSessions = strings.Join(h.Programs, ", "), len(uses), len(sessionsOf(uses))
		h.Last = g.lastRefused(&h)
		h.StillTrue = g.lately(cases) // That the program runs says nothing about what the hook looks for.
		habits = append(habits, h)
	}
	return habits, explained
}

// setHook says for a habit about a program if only a hook refused it, and the newest sentence that
// came in several sessions.
func (g *group) setHook(h *Habit) {
	h.ByHook = !slices.ContainsFunc(h.cases, func(r *run) bool { return r.mark != agentlog.HookBlocked })
	said := map[string]map[*Session]bool{}
	for _, r := range h.cases {
		says := g.hooks[r]
		if said[says] == nil {
			said[says] = map[*Session]bool{}
		}
		said[says][r.session] = true
	}
	if i := slices.IndexFunc(h.cases, func(r *run) bool { return g.hooks[r] != "" && len(said[g.hooks[r]]) >= hookSessions }); i >= 0 {
		h.HookSays = g.hooks[h.cases[i]]
	}
}

// lastRefused is the newest line of a habit that has a text.
func (g *group) lastRefused(h *Habit) string {
	i := slices.IndexFunc(h.cases, func(r *run) bool { return r.text != "" })
	if i < 0 {
		return ""
	}
	return oneLine(g.project.parse(h.cases[i].text).FromMain())
}

// hookSays takes the first line of what a hook said out of the text that the agent makes of it.
func hookSays(output string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	if _, says, ok := strings.Cut(line, "hook error: "); ok && strings.HasPrefix(line, "PreToolUse:") { // Claude Code.
		if _, rest, named := strings.Cut(says, "]: "); named && strings.HasPrefix(says, "[") {
			says = rest
		}
		return oneLine(says)
	}
	if _, says, ok := strings.Cut(line, "blocked by PreToolUse hook: "); ok { // Codex adds the command.
		says, _, _ = strings.Cut(says, ". Command: ")
		return oneLine(says)
	}
	return oneLine(line)
}
