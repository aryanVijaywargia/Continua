package coding

import (
	"cmp"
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
			// A call that did not run says nothing about its command.
			if r.program != "" && r.mark != agentlog.Denied && r.mark != agentlog.HookBlocked {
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

// chores are programs that agents run between all other work.
var chores = []string{"cd", "chmod", "cp", "echo", "export", "git", "kill", "ln", "mkdir", "mv", "pkill", "rm", "sleep", "touch"}

// replaces reports whether the command can do the work of the one that failed. One that only
// reads, or tidies up, follows every failure.
func (r *run) replaces(failure *run) bool {
	return r.program == failure.program || !r.readsOnly && !slices.Contains(chores, r.program)
}

func (g *group) workedInstead(key string, failed, uses []*run) (Finding, bool) {
	f := g.finding(FindingWorkedInstead, key)
	before, after := f.split(failed)
	if !cameBack(before) {
		return Finding{}, false
	}
	worked := map[string][]*run{}
	inSessions := map[string]map[*Session]bool{}
	for _, failure := range before {
		for _, next := range failure.next[:min(soon, len(failure.next))] {
			if failure.afterBlock || next.afterBlock {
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
	usual, places := g.usual(key, &f)
	best, bestSessions := "", 0
	for _, command := range sortedKeys(worked) {
		sessions := len(inSessions[command])
		more := sessions*places >= moreCommon*usual[command]*failedSessions
		if sessions >= findingSessions && sessions*2 >= failedSessions && more && sessions > bestSessions {
			best, bestSessions = command, sessions
		}
	}
	if best == "" {
		return Finding{}, false
	}
	f.setCases(failed)
	f.WorkedInstead = &WorkedInstead{
		Failed: shown(before), Worked: shown(worked[best]),
		FailedSessions: failedSessions, WorkedSessions: bestSessions, Within: soon,
	}
	f.Change = "Run `" + f.WorkedInstead.Worked + "`, not `" + f.WorkedInstead.Failed + "`."
	f.hint = "The command that worked: " + f.WorkedInstead.Worked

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
	return f, true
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
