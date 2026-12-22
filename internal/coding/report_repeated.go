package coding

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// reportedProjects is how many projects the report has numbers of.
const reportedProjects = 8

// reportRepeated says for the projects with the most sessions how much work came back, and at which
// rule the search for it ends. It has only numbers.
func reportRepeated(groups []*group, line func(format string, args ...any)) {
	groups = slices.Clone(groups)
	slices.SortStableFunc(groups, func(a, b *group) int { return cmp.Compare(len(b.sessions), len(a.sessions)) })
	for i, g := range groups[:min(reportedProjects, len(groups))] {
		line("repeated work, project %d (%s): %d sessions, %d findings", i+1, g.agent, len(g.sessions), len(g.repeated()))
		g.reportRequests(line)
		g.reportCommands(line)
	}
}

// inSessions counts the values that are in at least two and in at least three sessions, and those
// that came back as a finding needs it.
func inSessions(all map[string][]*run) string {
	two, three, back := 0, 0, 0
	for _, runs := range all {
		n := len(sessionsOf(runs))
		two, three, back = two+int(flag(n >= 2)), three+int(flag(n >= findingSessions)), back+int(flag(cameBack(runs)))
	}
	return fmt.Sprintf("%d in 2 sessions, %d in 3, %d of them on 2 days", two, three, back)
}

func (g *group) reportRequests(line func(string, ...any)) {
	same, alike := map[string][]*run{}, map[string][]*run{}
	short, slash := 0, 0
	for _, r := range g.requests {
		text := strings.TrimSpace(r.text)
		if strings.HasPrefix(text, "/") || strings.HasPrefix(text, "<command") {
			slash++
		}
		if len(strings.Fields(text)) < requestWords || utf8.RuneCountInString(text) < requestSize {
			short++
			continue
		}
		key := strings.TrimRight(strings.Join(strings.Fields(strings.ToLower(text)), " "), ".!?")
		same[key] = append(same[key], r)
	}
	largest := 0
	for i, runs := range similar(g.requests) {
		alike[fmt.Sprint(i)] = runs
		largest = max(largest, len(sessionsOf(runs)))
	}
	line("  requests: %d typed, %d too short, %d commands of the agent", len(g.requests), short, slash)
	line("  the same words: %s", inSessions(same))
	line("  similar words: %s, the largest in %d sessions", inSessions(alike), largest)
	hour, halfDay := 0, 0
	for _, runs := range alike {
		if len(sessionsOf(runs)) < findingSessions || cameBack(runs) {
			continue
		}
		first := slices.MinFunc(runs, func(a, b *run) int { return a.at.Compare(b.at) })
		last := slices.MaxFunc(runs, func(a, b *run) int { return a.at.Compare(b.at) })
		hour += int(flag(last.at.Sub(first.at) <= time.Hour))
		halfDay += int(flag(last.at.Sub(first.at) >= 6*time.Hour))
	}
	line("  similar words in 3 sessions of one day: %d within an hour, %d over 6 hours or more", hour, halfDay)
}

func (g *group) reportCommands(line func(string, ...any)) {
	all, reads, failed, after, refused, everyday := 0, 0, 0, 0, 0, 0
	free := make([][]*run, 0, len(g.lanes)) // What changes something, without the rules about refusals.
	var harmless [][]*run                   // Only checks, commits and `git add`, also after a refusal of something else.
	for _, lane := range g.lanes {
		var work, safe []*run
		for _, r := range lane {
			all++
			switch {
			case r.readsOnly || r.normalized == "":
				reads++
				continue
			case r.mark == agentlog.Failed && r.tool == "":
				failed++
				continue
			}
			stopped := r.mark == agentlog.Denied || r.mark == agentlog.HookBlocked // It never ran.
			if !stopped && len(shell.Parse(r.text).Kinds(false)) > 0 && !g.project.staysRefused(r.text) {
				everyday += int(flag(r.afterBlock))
				if len(safe) == 0 || safe[len(safe)-1].what() != r.what() {
					safe = append(safe, r)
				}
			} else {
				harmless, safe = append(harmless, safe), nil
			}
			switch {
			case r.afterBlock:
				after++
			case g.project.staysRefused(r.text):
				refused++
			}
			if len(work) == 0 || work[len(work)-1].normalized != r.normalized {
				work = append(work, r)
			}
		}
		free, harmless = append(free, work), append(harmless, safe)
	}
	line("  commands: %d, %d only read, %d failed, %d after a refusal (%d of them ran and are only a check, a commit or git add, some with a build), %d of a kind that was refused",
		all, reads, failed, after, everyday, refused)
	for _, of := range []struct {
		name  string
		lanes [][]*run
	}{{"with the rules about refusals", g.workLanes()}, {"without them", free}, {"only checks, commits and git add", harmless}} {
		line("  3 equal commands in a row, %s: %s", of.name, inSessions(rowsOf(of.lanes, func(r *run) string { return r.normalized })))
		line("  3 equal programs in a row, %s: %s", of.name, inSessions(rowsOf(of.lanes, (*run).what)))
		line("  3 equal programs in one request, %s: %s", of.name, inSessions(stepsOf(of.lanes)))
	}
}

// rowsOf returns where each row of three different commands starts.
func rowsOf(lanes [][]*run, name func(*run) string) map[string][]*run {
	rows := map[string][]*run{}
	for _, lane := range lanes {
		for i := 0; i+chainLength <= len(lane); i++ {
			a, b, c := name(lane[i]), name(lane[i+1]), name(lane[i+2])
			if a != b && b != c && a != c {
				key := strings.Join([]string{a, b, c}, "\x00")
				rows[key] = append(rows[key], lane[i])
			}
		}
	}
	return rows
}

// stepsOf returns each three programs that ran in this order in one request, with others between
// them. Those that only move files around do not count.
func stepsOf(lanes [][]*run) map[string][]*run {
	const most = 12 // Of a request with more, the first ones are enough.
	steps := map[string][]*run{}
	for _, lane := range lanes {
		for start := 0; start < len(lane); {
			end := start
			var names []string
			for ; end < len(lane) && lane[end].request == lane[start].request; end++ {
				r := lane[end]
				name := r.what()
				if name != "" && len(names) < most && (r.program == "git" || !slices.Contains(chores, r.program)) && !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
			for a := range names {
				for b := a + 1; b < len(names); b++ {
					for c := b + 1; c < len(names); c++ {
						key := strings.Join([]string{names[a], names[b], names[c]}, "\x00")
						steps[key] = append(steps[key], lane[start])
					}
				}
			}
			start = end
		}
	}
	return steps
}
