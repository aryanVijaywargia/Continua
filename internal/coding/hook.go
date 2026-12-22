package coding

import (
	"context"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

const (
	// hookCases is how many of the newest cases setHook reads.
	hookCases = 50
	// hookSessions is in how many sessions a hook has to say the same. A sentence that came only
	// once can be about that one command.
	hookSessions = 2
)

// setHook says what the hook said that blocked the cases of a habit: the newest sentence that came in
// several sessions, because the rule can have changed.
func (db *DB) setHook(ctx context.Context, h *Habit) error {
	if h.Kind != HabitRefused {
		return nil
	}
	var blocked []*run
	for _, r := range h.cases {
		if r.mark == agentlog.HookBlocked {
			blocked = append(blocked, r)
		}
	}
	h.ByHook = len(blocked) == len(h.cases)
	said := map[string]map[*Session]bool{}
	var order []string
	for _, r := range blocked[:min(hookCases, len(blocked))] {
		output, err := db.text(ctx, r.source, agentlog.Output, r.ref.Seq)
		if err != nil {
			return err
		}
		says := hookSays(output.Text)
		if says == "" {
			continue
		}
		if said[says] == nil {
			said[says] = map[*Session]bool{}
			order = append(order, says)
		}
		said[says][r.session] = true
	}
	if i := slices.IndexFunc(order, func(says string) bool { return len(said[says]) >= hookSessions }); i >= 0 {
		h.HookSays = order[i]
	}
	return nil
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
