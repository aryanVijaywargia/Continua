package coding

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

// refuser is who did not allow a command.
type refuser int

const (
	byNobody refuser = iota
	byPerson
	byRule // Also the agent itself, and a run without a person.
	byHook
	byUnknown // The text that says it is no longer stored.
)

// personRefused reports whether the output of a call that was not allowed says that a person refused
// it. The other ones are of a rule, of a run without a person, and of a call that a person stopped
// while it ran.
func personRefused(output string) bool {
	line, _, _ := strings.Cut(output, "\n")
	switch {
	case strings.Contains(line, "this call was stopped while running"):
		return false
	case strings.Contains(line, "The tool use was rejected"), strings.HasPrefix(line, "The user doesn't want to proceed"), // Claude Code, also in a subagent.
		strings.HasPrefix(line, "User rejected"), strings.HasPrefix(line, "The user rejected"):
		return true
	default: // Codex says it alone, and inside the error of the call.
		return strings.Contains(line, "rejected by user")
	}
}

func (db *DB) refusedBy(ctx context.Context, r *run) (refuser, error) {
	switch r.mark {
	case agentlog.HookBlocked:
		return byHook, nil
	case agentlog.Denied:
	default:
		return byNobody, nil
	}
	output, err := db.text(ctx, r.source, agentlog.Output, r.ref.Seq)
	switch {
	case err != nil:
		return byNobody, err
	case output.Text == "":
		return byUnknown, nil
	case personRefused(output.Text):
		return byPerson, nil
	default:
		return byRule, nil
	}
}

// reportRefused says who refused commands, and how many programs a hook blocked again and again. It
// has only numbers.
func (db *DB) reportRefused(ctx context.Context, groups []*group, line func(format string, args ...any)) error {
	commands, sessions := 0, map[*Session]bool{}
	by, hooks := map[agentlog.Agent]map[refuser]int{}, map[string][]*run{}
	for _, g := range groups {
		for _, lane := range g.lanes {
			for _, r := range lane {
				if r.text == "" {
					continue
				}
				refused, err := db.refusedBy(ctx, r)
				if err != nil {
					return err
				}
				if by[g.agent] == nil {
					by[g.agent] = map[refuser]int{}
				}
				by[g.agent][refused]++
				if refused == byHook {
					key := g.repository.ID + "\x00" + r.what()
					hooks[key] = append(hooks[key], r)
				}
				commands++
				sessions[r.session] = true
			}
		}
	}
	line("refused commands, of %d in %d sessions:", commands, len(sessions))
	for _, agent := range slices.Sorted(maps.Keys(by)) {
		line("  %s: %d by a person, %d by a rule or the agent, %d by a hook, %d unknown", agent, by[agent][byPerson], by[agent][byRule], by[agent][byHook], by[agent][byUnknown])
	}
	line("  equal programs that a hook blocked: %s", inSessions(hooks))
	return nil
}
