package coding

import (
	"cmp"
	"maps"
	"slices"

	"github.com/continua-ai/continua/internal/agentlog"
)

// failures finds the commands that failed in several sessions: those that were not seen
// again, and those where another command worked soon after.
func (g *group) failures() (findings []Finding) {
	failed, used := map[string][]*run{}, map[string][]*run{}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if key := r.failure(); key != "" {
				failed[key] = append(failed[key], r)
			}
			// A call that did not run says nothing about its command, and neither does one whose end
			// the log does not have.
			if r.program != "" && r.mark != agentlog.Denied && r.mark != agentlog.HookBlocked && r.mark != agentlog.NoResult {
				used[r.what()] = append(used[r.what()], r)
			}
		}
	}
	for _, key := range sortedKeys(failed) {
		runs := failed[key]
		uses := used[runs[0].what()]
		// The advice for a failure that has stopped is of no use, unless the user follows it.
		quiet, isQuiet := g.notSeenAgain(key, runs, uses)
		if instead, ok := g.workedInstead(key, runs, uses); ok && (!isQuiet || instead.Decision.State != DecisionOpen) {
			findings = append(findings, instead)
		} else if isQuiet {
			findings = append(findings, quiet)
		}
	}
	return findings
}

// notSeenAgain gives no advice and no cause.
func (g *group) notSeenAgain(key string, failed, uses []*run) (Finding, bool) {
	last := slices.MaxFunc(failed, func(a, b *run) int { return a.at.Compare(b.at) })
	if len(sessionsOf(failed)) < findingSessions || g.now.Sub(last.at) < quietFor {
		return Finding{}, false
	}
	later := map[*Session]bool{}
	for _, r := range uses {
		if r.at.After(last.at) && r.session != last.session {
			later[r.session] = true
		}
	}
	if len(later) < quietSessions {
		return Finding{}, false
	}
	f := g.finding(FindingNotSeenAgain, key)
	f.setCases(failed)
	f.NotSeenAgain = &NotSeenAgain{Command: failed[0].what(), Failed: len(failed), SessionsSince: len(later)}
	f.OfSessions, f.StillTrue = len(sessionsOf(uses)), NoLonger
	f.hint = "The command that failed before: " + f.NotSeenAgain.Command
	bySession := map[*Session]*SessionUse{}
	for _, r := range uses {
		use := bySession[r.session]
		if use == nil {
			use = &SessionUse{SessionID: r.session.ID, At: r.at}
			bySession[r.session] = use
		}
		if r.at.Before(use.At) {
			use.At = r.at
		}
		use.Failed += int(flag(r.failure() == key))
	}
	for _, use := range bySession {
		f.NotSeenAgain.Sessions = append(f.NotSeenAgain.Sessions, *use)
	}
	slices.SortFunc(f.NotSeenAgain.Sessions, func(a, b SessionUse) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.SessionID, b.SessionID))
	})
	if extra := len(f.NotSeenAgain.Sessions) - maxQuietSessions; extra > 0 {
		f.NotSeenAgain.Sessions = f.NotSeenAgain.Sessions[extra:]
	}
	return f, true
}

// chores are programs that agents run between all other work, or to change files.
var chores = []string{
	"awk", "cat", "cd", "chmod", "cp", "echo", "export", "find", "git", "kill", "ln", "mkdir", "mv", "perl", "pkill",
	"printf", "rm", "sed", "sleep", "tee", "touch",
}

// replaces reports whether the command can do the work of the one that failed. One that only
// reads, or tidies up, follows every failure, so it has to be the same command with other words.
func (r *run) replaces(failure *run) bool {
	return r.what() == failure.what() || !r.readsOnly && !slices.Contains(chores, r.program)
}

func (g *group) workedInstead(key string, failed, uses []*run) (Finding, bool) {
	f := g.finding(FindingWorkedInstead, key)
	before, after := f.split(failed)
	if !cameBack(before) || g.wasRefused(before) {
		return Finding{}, false
	}
	worked := map[string][]*run{}
	inSessions := map[string]map[*Session]bool{}
	for _, failure := range before {
		for _, next := range failure.next[:min(soon, len(failure.next))] {
			if failure.nearBlock || next.nearBlock {
				break
			}
			if !next.worked() || !next.replaces(failure) || next.normalized == "" || next.normalized == failure.normalized || !f.counts(next.at) {
				continue
			}
			if inSessions[next.normalized] == nil {
				inSessions[next.normalized] = map[*Session]bool{}
			}
			inSessions[next.normalized][failure.session] = true
			worked[next.normalized] = append(worked[next.normalized], next)
		}
	}
	failedSessions := len(sessionsOf(before))
	often := func(command string) bool {
		sessions := len(inSessions[command])
		return sessions >= findingSessions && sessions*2 >= failedSessions
	}
	maps.DeleteFunc(worked, func(command string, _ []*run) bool { return !often(command) })
	if len(worked) == 0 {
		return Finding{}, false // What follows looks at all commands.
	}
	usual, places := g.usual(key, &f)
	elsewhere, others := g.elsewhere(sessionsOf(failed), &f)
	best, bestSessions := "", 0
	for _, command := range sortedKeys(worked) {
		sessions := len(inSessions[command])
		more := sessions*places >= moreCommon*usual[command]*failedSessions &&
			sessions*others >= moreCommon*elsewhere[command]*failedSessions
		if more && sessions > bestSessions {
			if slices.ContainsFunc(worked[command], func(r *run) bool { return g.project.mayBeRefused(r.text) }) {
				g.leftOut[key] = true
				continue
			}
			best, bestSessions = command, sessions
		}
	}
	if best == "" {
		return Finding{}, false
	}
	f.setCases(failed)
	f.WorkedInstead = &WorkedInstead{
		Class:  failed[0].class,
		Failed: shown(before), Worked: shown(worked[best]),
		FailedSessions: failedSessions, WorkedSessions: bestSessions, Within: soon,
	}
	f.Change = "Run `" + f.WorkedInstead.Worked + "`, not `" + f.WorkedInstead.Failed + "`."
	f.hint = "The command that worked: " + f.WorkedInstead.Worked
	f.uses, f.OfSessions, f.StillTrue = uses, len(sessionsOf(uses)), g.truth(failed, uses)

	chances := map[*Session]bool{}
	for _, r := range uses {
		if !f.counts(r.at) {
			chances[r.session] = true
		}
	}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if r.normalized == best && !f.counts(r.at) {
				chances[r.session] = true
			}
		}
	}
	g.sinceChange(&f, chances, after)
	if f.Decision.State == DecisionApplied {
		either := slices.Clone(uses)
		for _, lane := range g.lanes {
			either = append(either, runsWith(lane, func(r *run) bool { return r.normalized == best })...)
		}
		f.measured = f.Decision.measure(failed, sessionsOf(either))
		f.measured.otherwise = failedOtherwise(either, key)
	}
	return f, true
}

// wasRefused is that of the project, for any of these commands.
func (g *group) wasRefused(runs []*run) bool {
	return slices.ContainsFunc(runs, func(r *run) bool { return g.project.wasRefused(r.text) })
}

// elsewhere counts, before the change, in how many of the sessions without the failure each
// command worked. When there are none, only usual says how common a command is.
func (g *group) elsewhere(failed map[*Session]bool, f *Finding) (worked map[string]int, others int) {
	worked = map[string]int{}
	seen := map[string]map[*Session]bool{"": {}}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if failed[r.session] || !f.counts(r.at) {
				continue
			}
			seen[""][r.session] = true
			if !r.worked() || r.normalized == "" {
				continue
			}
			if seen[r.normalized] == nil {
				seen[r.normalized] = map[*Session]bool{}
			}
			seen[r.normalized][r.session] = true
		}
	}
	for command, sessions := range seen {
		worked[command] = len(sessions)
	}
	return worked, len(seen[""])
}

// usual counts, before the change, how often each command worked within the next commands of
// any other command, or of the start of a history file. Places that this failure is near do
// not count, nor do those with no command after them.
func (g *group) usual(key string, f *Finding) (worked map[string]int, places int) {
	worked = map[string]int{}
	for _, lane := range g.lanes {
		for i := range lane {
			next := lane[i:min(i+soon, len(lane))]
			around := lane[max(0, i-soon-1):min(i+soon, len(lane))]
			if !f.counts(lane[i].at) || slices.ContainsFunc(around, func(r *run) bool { return r.failure() == key }) {
				continue
			}
			places++
			seen := map[string]bool{}
			for _, r := range next {
				if r.worked() && !seen[r.normalized] {
					seen[r.normalized] = true
					worked[r.normalized]++
				}
			}
		}
	}
	return worked, places
}
