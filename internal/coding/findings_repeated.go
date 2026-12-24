package coding

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
)

const (
	// chainLength is how many different commands in a row are worth a finding, and maxChain
	// how many a longer one shows.
	chainLength = 3
	maxChain    = 8
	// longCommand is from how many characters one command is worth a finding.
	longCommand = 60
	// A request that says less than this, such as "go on", is no work to repeat.
	requestWords = 4
	requestSize  = 20
)

// place is where a chain starts: in the lane, at this command.
type place struct{ lane, at int }

// chain is a row of commands that came back.
type chain struct {
	commands []string
	places   []place
}

// repeated finds the commands and the requests that came back.
func (g *group) repeated() []Finding {
	lanes := g.workLanes()
	findings, inChains := g.repeatedChains(lanes)
	single := map[string][]*run{}
	for _, lane := range lanes {
		for _, r := range lane {
			if utf8.RuneCountInString(r.normalized) >= longCommand && !inChains[r.normalized] {
				single[r.normalized] = append(single[r.normalized], r)
			}
		}
	}
	for _, command := range sortedKeys(single) {
		f := g.finding(FindingRepeated, command)
		before, after := f.split(single[command])
		if !cameBack(before) || !slices.ContainsFunc(before, func(r *run) bool { return !r.nearBlock }) {
			continue // When each run follows a refusal, it can be the way around it.
		}
		f.setCases(single[command])
		f.Repeated = &Repeated{Commands: []string{shown(before)}, Times: len(before)}
		g.sinceChange(&f, g.sessionsAfter(&f), after)
		f.measured = g.byHand(&f, single[command], command)
		f.OfSessions, f.StillTrue = len(g.sessions), g.lately(f.cases)
		findings = append(findings, f)
	}
	findings = append(findings, g.repeatedRequests()...)
	for i := range findings {
		findings[i].times = g.timesOf(&findings[i])
	}
	return findings
}

// oneTime is a request of repeated work, and what the agent ran for it.
type oneTime struct {
	start    *run
	commands []*run
}

// timesOf returns the newest times of the finding, one for each session, without what was refused and what came after
// it: somebody can write a skill from them.
func (g *group) timesOf(f *Finding) (times []oneTime) {
	const mostTimes, mostCommands = 3, 40
	seen := map[*Session]bool{}
	for _, start := range f.cases {
		if len(times) == mostTimes {
			break
		}
		if start.request == 0 || start.nearBlock || seen[start.session] {
			continue
		}
		seen[start.session] = true
		one := oneTime{start: start}
		at, found := slices.BinarySearchFunc(g.lanes, start.source, func(lane []*run, source int64) int { return cmp.Compare(lane[0].source, source) })
		if found {
			for _, r := range g.lanes[at] {
				if r.request != start.request || r.text == "" {
					continue
				}
				if r.nearBlock || r.blocked() || g.project.staysRefused(r.text) || len(one.commands) == mostCommands {
					break // What comes after it can be a way around it.
				}
				one.commands = append(one.commands, r)
			}
		}
		if parts := g.project.withoutWaysAround(one.commands); len(parts) > 0 {
			one.commands = parts[0]
		}
		times = append(times, one)
	}
	return times
}

// workLanes returns the commands that change something, one time for each row of equal ones.
// One that failed is not work, because a draft would tell the agent to run it again; only a
// check can fail. A lane ends at a call that was refused, and at a command that a refusal in
// another session still counts for: a draft must not tell the agent to run it.
func (g *group) workLanes() [][]*run {
	lanes := make([][]*run, 0, len(g.lanes))
	var work []*run
	end := func() {
		lanes = append(lanes, g.project.withoutWaysAround(work)...)
		work = nil
	}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if r.afterBlock {
				end()
				continue
			}
			if r.readsOnly || r.normalized == "" || r.mark == agentlog.Failed && r.tool == "" {
				continue
			}
			if g.project.staysRefused(r.text) {
				end()
				continue
			}
			if len(work) == 0 || work[len(work)-1].normalized != r.normalized {
				work = append(work, r)
			}
		}
		end()
	}
	return lanes
}

// repeatedChains finds the rows of commands. Rows that overlap are one finding.
func (g *group) repeatedChains(lanes [][]*run) (findings []Finding, inChains map[string]bool) {
	chains := map[string]*chain{}
	for l, lane := range lanes {
		for i := 0; i+chainLength <= len(lane); i++ {
			commands := make([]string, 0, chainLength)
			for _, r := range lane[i : i+chainLength] {
				if !slices.Contains(commands, r.normalized) {
					commands = append(commands, r.normalized)
				}
			}
			if len(commands) < chainLength {
				continue
			}
			key := strings.Join(commands, "\x00")
			if chains[key] == nil {
				chains[key] = &chain{commands: commands}
			}
			chains[key].places = append(chains[key].places, place{l, i})
		}
	}

	type candidate struct {
		*chain
		finding  Finding
		sessions int
	}
	var candidates []candidate
	for _, key := range sortedKeys(chains) {
		c := candidate{chain: chains[key], finding: g.finding(FindingRepeated, chains[key].commands...)}
		before, _ := c.finding.split(starts(lanes, c.places))
		if cameBack(before) {
			c.sessions = len(sessionsOf(before))
			candidates = append(candidates, c)
		}
	}
	// A chain that the user has answered, or for which an agent wrote a skill, stays the name of its finding.
	answered := func(c candidate) int {
		_, ok := g.answers.byID[c.finding.ID]
		return int(flag(ok || g.answers.isWorkedOn[c.finding.ID]))
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(answered(b), answered(a)), cmp.Compare(b.sessions, a.sessions), cmp.Compare(len(b.places), len(a.places)))
	})

	inChains = map[string]bool{}
	var taken [][]string
	for i := range candidates {
		c := &candidates[i]
		if slices.ContainsFunc(taken, func(other []string) bool { return overlap(c.commands, other) }) {
			continue
		}
		f := c.finding
		_, after := f.split(starts(lanes, c.places))
		commands, places := grow(lanes, c.chain, &f)
		if !slices.ContainsFunc(places, func(at place) bool {
			return !slices.ContainsFunc(lanes[at.lane][at.at:at.at+len(commands)], func(r *run) bool { return r.nearBlock })
		}) {
			continue
		}
		texts := make([]string, len(commands))
		for n := range commands {
			column := make([]*run, len(places))
			for p, at := range places {
				column[p] = lanes[at.lane][at.at+n]
			}
			texts[n] = shown(column)
			inChains[commands[n]] = true
		}
		taken = append(taken, commands)
		f.setCases(append(starts(lanes, places), after...))
		f.Repeated = &Repeated{Commands: texts, Times: len(places)}
		g.sinceChange(&f, g.sessionsAfter(&f), after)
		if f.measured = g.byHand(&f, starts(lanes, c.places), c.commands...); f.measured != nil {
			for _, command := range c.commands {
				f.Repeated.Row = append(f.Repeated.Row, texts[slices.Index(commands, command)])
			}
		}
		f.OfSessions, f.StillTrue = len(g.sessions), g.lately(f.cases)
		findings = append(findings, f)
	}
	return findings, inChains
}

func starts(lanes [][]*run, places []place) []*run {
	runs := make([]*run, len(places))
	for i, at := range places {
		runs[i] = lanes[at.lane][at.at]
	}
	return runs
}

// overlap reports whether two chains share so many commands that they are one piece of work.
func overlap(a, b []string) bool {
	shared := 0
	for _, command := range a {
		shared += int(flag(slices.Contains(b, command)))
	}
	return shared >= chainLength-1
}

// grow adds commands to both ends of a chain while the longer one came back too. The places
// are those from before the change.
func grow(lanes [][]*run, c *chain, f *Finding) (commands []string, places []place) {
	commands = slices.Clone(c.commands)
	for _, at := range c.places {
		if f.counts(lanes[at.lane][at.at].at) {
			places = append(places, at)
		}
	}
	for _, back := range []bool{false, true} {
		for len(commands) < maxChain {
			longer := map[string][]place{}
			for _, at := range places {
				end := at.at + len(commands)
				if back {
					end = at.at - 1
					at.at--
				}
				if lane := lanes[at.lane]; end >= 0 && end < len(lane) && !slices.Contains(commands, lane[end].normalized) {
					longer[lane[end].normalized] = append(longer[lane[end].normalized], at)
				}
			}
			best := ""
			for _, command := range sortedKeys(longer) {
				if cameBack(starts(lanes, longer[command])) && len(longer[command]) > len(longer[best]) {
					best = command
				}
			}
			if best == "" {
				break
			}
			places = longer[best]
			if back {
				commands = slices.Insert(commands, 0, best)
			} else {
				commands = append(commands, best)
			}
		}
	}
	return commands, places
}

// sessionsAfter returns the sessions that went on after the change.
func (g *group) sessionsAfter(f *Finding) map[*Session]bool {
	sessions := map[*Session]bool{}
	for _, session := range g.sessions {
		if !f.counts(session.LastActivity) {
			sessions[session] = true
		}
	}
	return sessions
}

// repeatedRequests finds what a person typed again and again.
func (g *group) repeatedRequests() (findings []Finding) {
	requests := map[string][]*run{}
	for _, r := range g.requests {
		words := strings.Fields(strings.ToLower(r.text))
		key := strings.TrimRight(strings.Join(words, " "), ".!?")
		if len(words) >= requestWords && utf8.RuneCountInString(key) >= requestSize {
			requests[key] = append(requests[key], r)
		}
	}
	for _, key := range sortedKeys(requests) {
		f := g.finding(FindingRepeated, "request", key)
		before, after := f.split(requests[key])
		if !cameBack(before) {
			continue
		}
		f.setCases(requests[key])
		f.Repeated = &Repeated{Request: shorten(strings.TrimSpace(before[len(before)-1].text), maxPrompt), Times: len(before)}
		g.sinceChange(&f, g.sessionsAfter(&f), after)
		f.measured = g.byHand(&f, requests[key])
		f.OfSessions, f.StillTrue = len(g.sessions), g.lately(f.cases)
		findings = append(findings, f)
	}
	return findings
}
