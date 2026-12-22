package coding

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// stopRule says which command is the work of a refused one. ends is true for one that shows, when it
// runs, that the refusal is over: a part of the line does not.
type stopRule struct {
	name          string
	matches, ends func(line, refused *shell.Line) bool
}

func covers(line, refused *shell.Line) bool        { return line.Covers(refused, false) }
func coversLoosely(line, refused *shell.Line) bool { return line.Covers(refused, true) }

var stopRules = []stopRule{
	{"the same words and maybe more", covers, covers},
	{"other paths, numbers and texts too", coversLoosely, coversLoosely},
	{"the same work in any way", (*shell.Line).SharesWork, (*shell.Line).SharesAllWork},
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

// refusedText is a command that a person refused, with the later refusals of all that does the same.
type refusedText struct {
	text string
	line *shell.Line
	// in has the sessions since it last ran, and ever those of all time.
	in, ever map[int64]bool
	// last is the request with the last refusal, by the file and the number, and at its time.
	last [2]int64
	at   time.Time
}

// replay plays the reminder on the commands of one project. It knows only what was before.
type replay struct {
	*stops
	refused []*refusedText
	// matching has for a command those of refused that it does again, of the first seen ones.
	matching map[string]*matched
	// reminded has for each session what it was reminded of.
	reminded map[int64]map[*refusedText]bool
}

type matched struct {
	line  *shell.Line
	seen  int
	found []*refusedText
}

func newReplay(s *stops) *replay {
	return &replay{stops: s, matching: map[string]*matched{}, reminded: map[int64]map[*refusedText]bool{}}
}

func (p *replay) matches(text string) []*refusedText {
	if len(p.refused) == 0 {
		return nil
	}
	m := p.matching[text]
	if m == nil {
		m = &matched{line: shell.Parse(text)}
		p.matching[text] = m
	}
	for _, one := range p.refused[m.seen:] {
		if one.text == text || p.rule.matches(m.line, one.line) {
			m.found = append(m.found, one)
		}
	}
	m.seen = len(p.refused)
	return m.found
}

// refuse notes that a person refused a command.
func (p *replay) refuse(r *run) {
	if !slices.ContainsFunc(p.refused, func(one *refusedText) bool { return one.text == r.text }) {
		p.refused = append(p.refused, &refusedText{text: r.text, line: shell.Parse(r.text), in: map[int64]bool{}, ever: map[int64]bool{}})
	}
	for _, one := range p.matches(r.text) {
		one.in[r.session.row.ID], one.ever[r.session.row.ID] = true, true
		one.last, one.at = [2]int64{r.source, r.request}, r.at
	}
}

// remind reports whether the reminder stops a command now, and whether it did so before in this
// session for the same work.
func (p *replay) remind(r *run, same []*refusedText) (now, before bool) {
	session := r.session.row.ID
	earlier := map[int64]bool{}
	for _, one := range same {
		maps.Copy(earlier, one.in)
		before = before || p.reminded[session][one]
	}
	delete(earlier, session) // What was refused in this session is still in its context.
	if before || len(earlier) < p.sessions {
		return false, before
	}
	if p.reminded[session] == nil {
		p.reminded[session] = map[*refusedText]bool{}
	}
	for _, one := range same {
		p.reminded[session][one] = true
	}
	return true, false
}

func (s *stops) count(runs []pastRun) {
	p := newReplay(s)
	all := s.all
	for i := range runs {
		r := &runs[i]
		same := p.matches(r.text)
		stop, before := p.remind(r.run, same)
		if stop {
			s.all++
			s.inSessions[r.session.row.ID] = true
		}
		switch {
		case r.refused == byPerson:
			if stop {
				s.again++
			} else if !before {
				s.missed++
				s.known += int(flag(p.knows(r.run)))
			}
			p.refuse(r.run)
		case stop && r.refused != byNobody:
			s.blocked++
		case r.refused == byNobody && (r.mark == agentlog.OK || r.mark == agentlog.Failed):
			s.ran += int(flag(stop))
			for _, one := range same {
				// In the request of the refusal it can be a way around it.
				if one.last != [2]int64{r.source, r.request} && (one.text == r.text || p.rule.ends(p.matching[r.text].line, one.line)) {
					clear(one.in)
				}
			}
		}
	}
	s.inProjects += int(flag(s.all > all))
}

// knows reports whether a person refused something like this command in another session before.
func (p *replay) knows(r *run) bool {
	line := shell.Parse(r.text)
	return slices.ContainsFunc(p.refused, func(one *refusedText) bool {
		others := len(one.ever) - int(flag(one.ever[r.session.row.ID]))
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
	commands, sessions := 0, map[int64]bool{}
	by, hooks := map[agentlog.Agent]map[refuser]int{}, map[string][]*run{}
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
					if by[g.agent] == nil {
						by[g.agent] = map[refuser]int{}
					}
					by[g.agent][refused]++
					if refused == byHook {
						key := g.repository.ID + "\x00" + r.what()
						hooks[key] = append(hooks[key], r)
					}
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
	line("refused commands, of %d in %d sessions:", commands, len(sessions))
	for _, agent := range slices.Sorted(maps.Keys(by)) {
		line("  %s: %d by a person, %d by a rule or the agent, %d by a hook, %d unknown", agent, by[agent][byPerson], by[agent][byRule], by[agent][byHook], by[agent][byUnknown])
	}
	line("  equal programs that a hook blocked: %s", inSessions(hooks))
	for _, s := range counted {
		line("  a reminder after refusals in at least %d sessions, %s: %d stops in %d sessions of %d projects", s.sessions, s.rule.name, s.all, len(s.inSessions), s.inProjects)
		line("    of these: %d refused again, %d not allowed by something else, %d ran (at most so many are wrong), %d ended in another way",
			s.again, s.blocked, s.ran, s.all-s.again-s.blocked-s.ran)
		line("    not stopped: %d that a person refused, %d of them with something like it in an earlier session", s.missed, s.known)
	}
	return nil
}
