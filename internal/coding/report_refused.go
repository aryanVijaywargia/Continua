package coding

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// stopRule says which command is the work of a refused one.
type stopRule struct {
	name    string
	matches func(line, refused *shell.Line) bool
}

var stopRules = []stopRule{
	{"the same words and maybe more", func(line, refused *shell.Line) bool { return line.Covers(refused, false) }},
	{"other paths, numbers and texts too", func(line, refused *shell.Line) bool { return line.Covers(refused, true) }},
	{"the same work in any way", (*shell.Line).SharesWork},
}

// refuser is who did not allow a command.
type refuser int

const (
	byNobody refuser = iota
	byPerson
	byRule // Also the agent itself, and a run without a person.
	byHook
	byUnknown // The text that says it is no longer stored.
)

// rejections are how the output of a call starts that a person refused.
var rejections = []string{
	"The user doesn't want to", "User rejected", "The user rejected", "exec command rejected by user", "rejected by user",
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
	case slices.ContainsFunc(rejections, func(start string) bool { return strings.HasPrefix(output.Text, start) }):
		return byPerson, nil
	default:
		return byRule, nil
	}
}

// pastRun is a command in the order of time, and who refused it.
type pastRun struct {
	*run
	refused refuser
}

// stops counts what a reminder before each command would have done in the past.
type stops struct {
	rule stopRule
	// sessions is in how many sessions a person has to refuse a command first.
	sessions int

	inSessions map[int64]bool
	inProjects int
	// all is how often it stops a command, at most once in a session for the same work. Of these,
	// again is how often the person refused it once more, blocked how often something else did, and
	// ran how often the command ran. That is the most that can be wrong: nobody knows if the person
	// was asked.
	all, again, blocked, ran int
	// missed is how often a person refused a command without a stop, and known how often something
	// like it was refused in an earlier session.
	missed, known int
}

// refusedText is a command that a person refused, with the refusals of all that does the same.
type refusedText struct {
	line *shell.Line
	// in has the sessions since it last ran without a refusal, and ever those of all time.
	in, ever map[int64]bool
}

func (s *stops) count(runs []pastRun) {
	var refused []*refusedText
	known := map[string]bool{}
	for i := range runs {
		if r := &runs[i]; r.refused == byPerson && !known[r.text] {
			known[r.text] = true
			refused = append(refused, &refusedText{line: shell.Parse(r.text), in: map[int64]bool{}, ever: map[int64]bool{}})
		}
	}
	if len(refused) == 0 {
		return
	}
	matching := map[string][]*refusedText{}
	matches := func(text string) []*refusedText {
		found, ok := matching[text]
		if !ok {
			line := shell.Parse(text)
			for _, one := range refused {
				if s.rule.matches(line, one.line) {
					found = append(found, one)
				}
			}
			matching[text] = found
		}
		return found
	}
	before := s.all
	stopped := map[int64]map[*refusedText]bool{}
	for i := range runs {
		r, session := &runs[i], runs[i].session.row.ID
		same := matches(r.text)
		in, reminded := map[int64]bool{}, false
		for _, one := range same {
			maps.Copy(in, one.in)
			reminded = reminded || stopped[session][one]
		}
		stops := len(in) >= s.sessions && !reminded
		if stops {
			s.all++
			s.inSessions[session] = true
			if stopped[session] == nil {
				stopped[session] = map[*refusedText]bool{}
			}
			for _, one := range same {
				stopped[session][one] = true
			}
		}
		ran := r.refused == byNobody && (r.mark == agentlog.OK || r.mark == agentlog.Failed)
		switch {
		case r.refused == byPerson:
			if stops {
				s.again++
			} else if !reminded {
				s.missed++
				s.known += int(flag(knownFrom(refused, r)))
			}
			for _, one := range same { // It is one of these itself.
				one.in[session], one.ever[session] = true, true
			}
		case stops && r.refused != byNobody:
			s.blocked++
		case ran:
			s.ran += int(flag(stops))
			if !r.nearBlock { // Soon after a refusal it can be a way around it.
				for _, one := range same {
					clear(one.in)
				}
			}
		}
	}
	s.inProjects += int(flag(s.all > before))
}

// knownFrom reports whether a person refused something like this command in another session before.
func knownFrom(refused []*refusedText, r *pastRun) bool {
	line := shell.Parse(r.text)
	return slices.ContainsFunc(refused, func(one *refusedText) bool {
		others := len(one.ever)
		if one.ever[r.session.row.ID] {
			others--
		}
		return others > 0 && (line.SharesWork(one.line) || line.Resembles(one.line))
	})
}

// reportRefused says what a reminder before a command that the user refused in the past would have
// done, with each rule for what is the same command. It has only numbers.
func (db *DB) reportRefused(ctx context.Context, groups []*group, line func(format string, args ...any)) error {
	var projects []*project
	for _, g := range groups {
		if !slices.Contains(projects, g.project) {
			projects = append(projects, g.project)
		}
	}
	counted := make([]*stops, 0, 2*len(stopRules))
	for _, sessions := range []int{1, 2} {
		for _, rule := range stopRules {
			counted = append(counted, &stops{rule: rule, sessions: sessions, inSessions: map[int64]bool{}})
		}
	}
	commands, by, sessions := 0, map[refuser]int{}, map[int64]bool{}
	for _, p := range projects {
		var runs []pastRun
		for _, g := range p.groups {
			for _, lane := range g.lanes {
				for _, r := range lane {
					if r.text == "" {
						continue
					}
					refused, err := db.refusedBy(ctx, r)
					if err != nil {
						return err
					}
					by[refused]++
					sessions[r.session.row.ID] = true
					runs = append(runs, pastRun{r, refused})
				}
			}
		}
		commands += len(runs)
		slices.SortStableFunc(runs, func(a, b pastRun) int { return a.at.Compare(b.at) })
		for _, s := range counted {
			s.count(runs)
		}
	}
	line("refused commands: %d of %d in %d sessions by a person, %d by a rule or the agent, %d by a hook, %d unknown",
		by[byPerson], commands, len(sessions), by[byRule], by[byHook], by[byUnknown])
	for _, s := range counted {
		line("  a reminder after refusals in at least %d sessions, %s: %d stops in %d sessions of %d projects", s.sessions, s.rule.name, s.all, len(s.inSessions), s.inProjects)
		line("    of these: %d refused again, %d not allowed by something else, %d ran (at most so many are wrong), %d ended in another way",
			s.again, s.blocked, s.ran, s.all-s.again-s.blocked-s.ran)
		line("    not stopped: %d that a person refused, %d of them with something like it in an earlier session", s.missed, s.known)
	}
	return nil
}
