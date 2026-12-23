package coding

import (
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// measured says by which sessions the change for a finding or a habit is judged. The cases that a page
// shows are not enough for that: the sessions that could have no case, such as those that never ran the
// command or whose text is gone, say nothing about it.
type measured struct {
	// had has the ids of the sessions with the problem, of those that could have it.
	had, could map[string]bool
	// otherwise has those in which the command failed for another reason, or is nil when the problem
	// is no failed command.
	otherwise map[string]bool
}

// failedOtherwise leaves out a check that found something, because that is its work.
func failedOtherwise(runs []*run, key string) map[string]bool {
	return idSet(sessionsOf(runsWith(runs, func(r *run) bool {
		return r.mark == agentlog.Failed && r.verdict != string(shell.Failed) && r.failure() != key
	})))
}

// measure returns nil while the user changed nothing.
func (d *Decision) measure(cases []*run, could map[*Session]bool) *measured {
	if d.State != DecisionApplied {
		return nil
	}
	return &measured{had: idSet(sessionsOf(cases)), could: idSet(could)}
}

func idSet(sessions map[*Session]bool) map[string]bool {
	ids := make(map[string]bool, len(sessions))
	for s := range sessions {
		ids[s.ID] = true
	}
	return ids
}

func inAll(sessions []*Session) map[*Session]bool {
	all := make(map[*Session]bool, len(sessions))
	for _, s := range sessions {
		all[s] = true
	}
	return all
}

func runsWith(runs []*run, pick func(r *run) bool) []*run {
	return slices.DeleteFunc(slices.Clone(runs), func(r *run) bool { return !pick(r) })
}

// readable returns the sessions that still have the text of their commands.
func (g *group) readable() map[*Session]bool {
	sessions := inAll(slices.DeleteFunc(slices.Clone(g.sessions), func(s *Session) bool { return s.StartedAt.Before(g.textSince) }))
	for _, lane := range g.lanes {
		for _, r := range lane {
			if r.text == "" {
				delete(sessions, r.session)
			}
		}
	}
	return sessions
}

// byHand measures work that came back: a request, or a row of commands. What an agent did with the skill
// that the user made for it is what the user wanted. When the user did not say which skill that is,
// nobody knows it of a session with a skill that is new since then.
func (g *group) byHand(f *Finding, runs []*run, commands ...string) *measured {
	if f.Decision.State != DecisionApplied {
		return nil
	}
	if len(commands) > 0 {
		runs = append(slices.Clone(runs), g.rowsOf(commands)...)
	}
	m := f.Decision.measure(runs, g.readable())
	isOld := map[string]bool{}
	for _, use := range g.skills {
		isOld[use.skill] = isOld[use.skill] || f.counts(use.at)
	}
	for _, use := range g.skills {
		switch {
		case f.counts(use.at):
		case use.skill == f.Decision.Skill:
			delete(m.had, use.session.ID)
		case f.Decision.Skill == "" && !isOld[use.skill]:
			delete(m.could, use.session.ID)
		}
	}
	return m
}

// rowsOf returns where these commands ran one after the other, with anything between them, after a refusal
// too, and also in one line. The cases of a finding leave most of that out, because no suggestion may come
// from it, but the agent did the work, also where a command failed.
func (g *group) rowsOf(commands []string) (rows []*run) {
	for _, lane := range g.lanes {
		next := 0
		for _, r := range lane {
			if r.mark == agentlog.Denied || r.mark == agentlog.HookBlocked {
				continue // It never ran.
			}
			for line := r.normalized; line != ""; next++ {
				if next == len(commands) {
					rows, next = append(rows, r), 0
				}
				var ok bool
				if line, ok = after(line, commands[next]); !ok {
					break
				}
			}
			if next == len(commands) {
				rows, next = append(rows, r), 0
			}
		}
	}
	return rows
}

// after returns what follows a command in a line, and false when the line does not have it.
func after(line, command string) (rest string, ok bool) {
	const ends = " \t\n;&|()"
	for from := 0; ; {
		at := strings.Index(line[from:], command)
		if at < 0 {
			return "", false
		}
		start := from + at
		end := start + len(command)
		if (start == 0 || strings.IndexByte(ends, line[start-1]) >= 0) && (end == len(line) || strings.IndexByte(ends, line[end]) >= 0) {
			return line[end:], true
		}
		from = start + 1
	}
}
