package coding

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

const (
	// largeOutput is from how many bytes a result is large. It stays in the context of the
	// agent, which reads it again with each later answer.
	largeOutput = 20_000
	// A session with this many compactions filled its context again and again.
	manyCompactions = 2
	// An extension is unused when so many sessions, over so long, had it and none used it.
	unusedSessions = 20
	unusedFor      = 30 * 24 * time.Hour
	// Calls of an extension fail when there are this many, in this many sessions, and when they
	// are at least one in failingShare.
	failingCalls    = 3
	failingSessions = 2
	failingShare    = 4
	// Something can still be so when it came back in the last lateSessions sessions, and it is
	// over when the last quietUses sessions that could have had it did not.
	lateSessions = 5
	quietUses    = 3
)

// Truth says whether something that came back in the past is still so, as in the contract.
type Truth string

// The answers. NotKnown is the honest one when the sessions of late do not say it.
const (
	StillTrue Truth = "yes"
	NoLonger  Truth = "no"
	NotKnown  Truth = "unknown"
)

// HabitKind is a kind of Habit, as in the contract.
type HabitKind string

// The kinds.
const (
	HabitFailing          HabitKind = "failing_command"
	HabitRefused          HabitKind = "refused_command"
	HabitLargeOutput      HabitKind = "large_output"
	HabitCompactions      HabitKind = "repeated_compactions"
	HabitUnused           HabitKind = "unused_extension"
	HabitFailingExtension HabitKind = "failing_extension"
	HabitSaidPassed       HabitKind = "said_passed"
	HabitLongSessions     HabitKind = "long_sessions"
	HabitLostCache        HabitKind = "lost_cache"
	HabitLargeSetup       HabitKind = "large_setup"
)

// Habit is something that came back and for which the histories have no better way, unlike a
// Finding.
type Habit struct {
	ID    string
	Kind  HabitKind
	Agent agentlog.Agent
	// Repository is zero when the habit is one of the whole setup of the user.
	Repository Repository
	// Name is the command, the call or the extension. It is "" for a habit of whole sessions.
	Name string
	// Extension is "" for a habit without one.
	Extension agentlog.ExtensionKind
	// Last is the newest line that was refused, for HabitRefused, or "" when its text is gone.
	Last string
	// HookSays is what a hook said in at least two of the sessions of HabitRefused, or "". ByHook is
	// true when nothing but a hook refused the command.
	HookSays string
	ByHook   bool
	// HookCommand is what started the hook that blocked the newest command, or "" when nothing says it.
	HookCommand string
	// Programs has what a hook blocked with one sentence, the most often blocked first. It is nil for
	// a habit about one program or one line.
	Programs []string
	// AlsoDenied is true when the user or a rule refused one of the commands that a hook blocked.
	AlsoDenied bool
	// Class is why a command failed.
	Class shell.ErrorClass
	// Refused is true for a failing command when the same work, or what worked instead, was
	// refused in the project.
	Refused bool
	// Times is how often it came back, of so many times that it could have.
	Times, OfTimes int
	// Sessions is in how many it came back, of so many that could have had it.
	Sessions, OfSessions int
	// Bytes is the size of a large result, on average.
	Bytes int64
	// Arguments has those that agents gave to the MCP tool of a large result, the most frequent first.
	Arguments           []string
	FirstSeen, LastSeen time.Time
	StillTrue           Truth
	// Said is only there for HabitSaidPassed.
	Said *Said
	// Spending is only there for HabitLongSessions, HabitLostCache and HabitLargeSetup.
	Spending *SpendingOf
	// Decision has no state while the user did not decide.
	Decision Decision

	// cases has the newest first, and among are the sessions in which a large result could have come up.
	cases      []*run
	among      []*Session
	answeredAs storedAs
	// rare is true for one that is none any more: since the user changed something, it comes back in
	// too few of the sessions.
	rare     bool
	measured *measured
	// lastThere is when a session of the project used or listed a failing extension the last time.
	lastThere time.Time
}

// keep reports whether it is a habit, or was one until the user changed something.
func (h *Habit) keep(isHabit bool) bool {
	h.rare = !isHabit
	return isHabit || h.Decision.State == DecisionApplied
}

// Decided reports whether the user is done with it: it is of no use to them, or they changed
// something and it did not come back since.
func (h *Habit) Decided() bool {
	if h.Kind == HabitFailingExtension && h.Decision.State == DecisionApplied { // A session keeps the servers that it began with.
		return !slices.ContainsFunc(h.cases, func(r *run) bool { return r.session.StartedAt.After(h.Decision.At) })
	}
	return h.Decision.State == DecisionRejected || h.Decision.State == DecisionApplied && !h.LastSeen.After(h.Decision.At)
}

// IsOnlyIn reports whether no case was in another folder of the project, such as a second copy of a repository.
func (h *Habit) IsOnlyIn(folder string) bool {
	return !slices.ContainsFunc(h.cases, func(r *run) bool { return r.session.Copy != nil && r.session.Copy.Path != folder })
}

// Habits returns the habits with a case that the filter picks, the last seen first. The
// numbers are those of all cases, as with FindingsOf.
func (db *DB) Habits(ctx context.Context, filter *Filter) ([]Habit, error) {
	found, err := db.findAll(ctx)
	return slices.DeleteFunc(slices.Clone(found.habits), func(h Habit) bool { return !filter.picksOne(h.cases) }), err
}

// ExtensionHabits returns those of Habits that are about skills and MCP servers. It does not read the
// commands, so it takes much less time.
func (db *DB) ExtensionHabits(ctx context.Context, filter *Filter) ([]Habit, error) {
	said, _, err := db.answers(ctx)
	if err != nil {
		return nil, err
	}
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	habits, err := db.extensionHabits(ctx, all, said)
	return slices.DeleteFunc(habits, func(h Habit) bool { return h.rare || !filter.picksOne(h.cases) }), err
}

// HabitCases reads one page of the cases of a habit, the newest first, and counts all.
func (db *DB) HabitCases(ctx context.Context, h *Habit, limit, offset int) (cases []Case, total int, err error) {
	return db.casesOf(ctx, h.cases, limit, offset)
}

// Proof is where to see a case. The ID of its Step is "" when the whole session is the case.
type Proof struct {
	Step StepRef
	At   time.Time
	// Project is the id of its Repository, because a habit of the whole setup has cases in many.
	Project string
}

// Proof returns the newest case of each of the last sessions.
func (f *Finding) Proof(limit int) []Proof { return proofOf(f.cases, limit) }

// Proof returns the newest case of each of the last sessions.
func (h *Habit) Proof(limit int) []Proof { return proofOf(h.cases, limit) }

// SeenIn reports whether a case is from one of these projects.
func (h *Habit) SeenIn(projects ...string) bool {
	return slices.ContainsFunc(h.cases, func(r *run) bool { return slices.Contains(projects, r.session.Repository.ID) })
}

func proofOf(cases []*run, limit int) (proof []Proof) {
	seen := map[*Session]bool{}
	for _, r := range cases {
		if len(proof) < limit && !seen[r.session] {
			seen[r.session] = true
			proof = append(proof, Proof{Step: r.ref, At: r.at, Project: r.session.Repository.ID})
		}
	}
	return proof
}

func (h *Habit) setCases(cases []*run) {
	h.cases = slices.Clone(cases)
	slices.SortStableFunc(h.cases, func(a, b *run) int { return b.at.Compare(a.at) })
	h.Times, h.Sessions = len(cases), len(sessionsOf(cases))
	h.FirstSeen, h.LastSeen = h.cases[len(cases)-1].at, h.cases[0].at
}

// setAnswer sets the id and what the user said about it.
func (h *Habit) setAnswer(all *answers, repository string, key ...string) {
	id, answeredAs, said := all.find(repository, append([]string{string(h.Agent), string(h.Kind)}, key...)...)
	h.ID, h.answeredAs, h.Decision = id, answeredAs, said.decision
}

func (g *group) habit(kind HabitKind, key string, cases []*run) Habit {
	h := Habit{Kind: kind, Agent: g.agent, Repository: g.repository, OfSessions: len(g.sessions)}
	h.setAnswer(g.answers, g.repository.ID, key)
	h.setCases(cases)
	return h
}

// since counts the sessions that started after a time.
func since(sessions []*Session, at time.Time) (count int) {
	for _, s := range sessions {
		count += int(flag(s.StartedAt.After(at)))
	}
	return count
}

// lately says whether something came back in the last sessions. That it did not is no proof
// that it is over: nothing says that these sessions could have had it.
func (g *group) lately(cases []*run) Truth { return lately(g.sessions, cases) }

func lately(sessions []*Session, cases []*run) Truth {
	last := slices.MaxFunc(cases, func(a, b *run) int { return a.at.Compare(b.at) })
	if since(sessions, last.at) < lateSessions {
		return StillTrue
	}
	return NotKnown
}

// truth compares the cases with all runs that could have been one.
func (g *group) truth(cases, uses []*run) Truth { return truth(g.sessions, cases, uses) }

func truth(sessions []*Session, cases, uses []*run) Truth {
	bad, last := sessionsOf(cases), map[*Session]time.Time{}
	for _, r := range uses {
		if r.at.After(last[r.session]) {
			last[r.session] = r.at
		}
	}
	using := make([]*Session, 0, len(last))
	for s := range last {
		using = append(using, s)
	}
	slices.SortFunc(using, func(a, b *Session) int { return cmp.Or(last[b].Compare(last[a]), cmp.Compare(a.ID, b.ID)) })
	switch {
	case len(using) == 0:
		return NotKnown
	case bad[using[0]]:
		return lately(sessions, cases)
	case len(using) >= quietUses && !slices.ContainsFunc(using[:quietUses], func(s *Session) bool { return bad[s] }):
		return NoLonger
	default:
		return NotKnown
	}
}

// addOutputs gives the groups their calls with a large result. One whose text is hidden or deleted has no
// name, so it cannot come back.
func (all *rows) addOutputs(sessions map[int64]*Session, groups map[int64]*group) {
	for i := range all.outputs {
		row := &all.outputs[i]
		g := groups[row.Session]
		if g == nil {
			continue
		}
		key, text := deref(row.Normalized), deref(row.Command)
		switch {
		case IsMCPTool(row.Name):
			key, text = row.Name, row.Name
		case row.Command == nil && row.Title != nil:
			text = row.Name + " " + *row.Title
			key = text
		case row.Command != nil:
			key = workOf(shell.Parse(text))
		}
		if key == "" {
			continue
		}
		session := sessions[row.Session]
		if g.outputs == nil {
			g.outputs, g.arguments = map[string][]*run{}, all.arguments
		}
		g.outputs[key] = append(g.outputs[key], &run{
			session: session, source: row.Source, request: row.Request, at: timeOf(row.StartedAt), bytes: row.OriginalBytes,
			ref:  StepRef{ID: publicID(row.Source, row.Seq), SessionID: session.ID, SubagentID: row.SubagentID, Seq: row.Seq},
			text: text, normalized: key,
		})
	}
}

// IsMCPTool reports whether the name is that of a tool of an MCP server.
func IsMCPTool(name string) bool { return strings.HasPrefix(name, "mcp__") }

// habits finds what came back in one project with one agent. failures has the findings about
// commands that failed, which say more than a habit.
func (g *group) habits(failures []Finding) []Habit {
	habits := g.failingCommands(failures)
	habits = append(habits, g.refusedCommands()...)
	habits = append(habits, g.saidWrongly()...)
	habits = append(habits, g.spendingHabits()...)
	for _, key := range sortedKeys(g.outputs) {
		cases := g.outputs[key]
		if !cameBack(cases) || g.wasRefused(cases) { // Another way to read it is no advice then.
			continue
		}
		h := g.habit(HabitLargeOutput, key, cases)
		h.Name, h.StillTrue, h.Arguments = shown(cases), g.lately(cases), g.arguments[key]
		readable := g.readable()
		h.among = slices.DeleteFunc(slices.Clone(g.sessions), func(s *Session) bool { return !readable[s] })
		h.measured = h.Decision.measure(cases, readable)
		for _, r := range cases {
			h.Bytes += r.bytes / int64(len(cases))
		}
		habits = append(habits, h)
	}
	var full []*run
	for _, s := range g.sessions {
		if at, ok := g.compacted[s]; ok {
			full = append(full, &run{session: s, at: at, ref: StepRef{SessionID: s.ID}})
		}
	}
	if len(full) >= findingSessions {
		h := g.habit(HabitCompactions, "", full)
		h.StillTrue = g.lately(full)
		h.measured = h.Decision.measure(full, inAll(g.sessions))
		habits = append(habits, h)
	}
	return habits
}

// failingCommands finds the commands that fail in many of the sessions that use them. One that
// only looks around fails all the time, and that is no problem.
func (g *group) failingCommands(failures []Finding) (habits []Habit) {
	explained := map[*run]bool{}
	for i := range failures {
		for _, r := range failures[i].cases {
			explained[r] = true
		}
	}
	failed, open, used := map[string][]*run{}, map[string][]*run{}, map[string][]*run{}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if r.program == "" || r.readsOnly || slices.Contains(chores, r.program) || r.mark != agentlog.OK && r.mark != agentlog.Failed {
				continue
			}
			used[r.what()] = append(used[r.what()], r)
			if key := r.failure(); key != "" && r.class != shell.NoMatch {
				failed[key] = append(failed[key], r)
				if !explained[r] {
					open[key] = append(open[key], r)
				}
			}
		}
	}
	for _, key := range sortedKeys(failed) {
		cases, uses := open[key], used[failed[key][0].what()]
		isHabit := cameBack(cases) && len(sessionsOf(cases))*failingShare >= len(sessionsOf(uses))
		if !isHabit {
			cases = failed[key] // A finding can explain them since the user changed something.
		}
		h := g.habit(HabitFailing, key, cases)
		h.Name, h.Class = cases[0].what(), cases[0].class
		h.OfTimes, h.OfSessions = len(uses), len(sessionsOf(uses))
		h.StillTrue, h.Refused = g.truth(cases, uses), g.leftOut[key] || g.wasRefused(cases)
		if h.measured = h.Decision.measure(failed[key], sessionsOf(uses)); h.measured != nil {
			h.measured.otherwise = failedOtherwise(uses, key)
		}
		if h.keep(isHabit) {
			habits = append(habits, h)
		}
	}
	return habits
}

// mostlyAllowed reports whether these commands ran more often than they were refused, in the time that
// the newest refusals need to be a habit. Then something else than the program is the reason. Older
// runs do not count, because the user can have begun to refuse all of it.
func mostlyAllowed(tried, refused []*run) bool {
	newest := slices.Clone(refused)
	slices.SortStableFunc(newest, func(a, b *run) int { return b.at.Compare(a.at) })
	count, days, sessions := 0, map[string]bool{}, map[*Session]bool{}
	for count < len(newest) && (len(days) < findingDays || len(sessions) < findingSessions) {
		r := newest[count]
		days[r.at.Local().Format(time.DateOnly)], sessions[r.session] = true, true
		count++
	}
	first, ran := newest[count-1].at, 0
	for _, r := range tried {
		if (r.mark == agentlog.OK || r.mark == agentlog.Failed) && r.at.After(first) {
			ran++
		}
	}
	return ran > count
}

// refusedCommands finds the commands that the user, a rule or a hook refused again and again: what a
// hook says, for the rest each program, and the lines of a program that mostly runs.
func (g *group) refusedCommands() (habits []Habit) {
	refused, tried := map[string]bool{}, map[string][]*run{}
	for _, lane := range g.lanes {
		for _, r := range lane {
			if r.program == "" {
				continue
			}
			tried[r.what()] = append(tried[r.what()], r)
			if r.mark == agentlog.Denied || r.mark == agentlog.HookBlocked {
				refused[r.what()] = true
			}
		}
	}
	habits, explained := g.hookRules(tried)
	for _, what := range sortedKeys(refused) {
		uses := tried[what]
		cases := slices.DeleteFunc(slices.Clone(uses), func(r *run) bool {
			return explained[r] || r.mark != agentlog.Denied && r.mark != agentlog.HookBlocked
		})
		if !cameBack(cases) {
			continue
		}
		program := g.refusedHabit(what, g.does(cases), cases, uses)
		isHabit := !mostlyAllowed(uses, cases)
		if program.keep(isHabit) {
			habits = append(habits, program)
		}
		refusedOnes, all := byLine(cases), byLine(uses)
		for _, line := range sortedKeys(refusedOnes) {
			// A script of several lines has no name to show.
			if line == "" || strings.Contains(line, "\n") || !cameBack(refusedOnes[line]) {
				continue
			}
			h := g.refusedHabit("line\x00"+line, oneLine(line), refusedOnes[line], all[line])
			if h.keep(!isHabit && !program.answers(&h) && !mostlyAllowed(all[line], refusedOnes[line])) {
				habits = append(habits, h)
			}
		}
	}
	return habits
}

// refusedHabit is the one about the refused ones of these uses of a program or of a line.
func (g *group) refusedHabit(key, name string, cases, uses []*run) Habit {
	h := g.habit(HabitRefused, key, cases)
	h.Name, h.OfTimes, h.OfSessions = name, len(uses), len(sessionsOf(uses))
	h.Last = g.lastRefused(&h)
	h.StillTrue = g.truth(cases, uses)
	g.setHook(&h)
	h.measured = h.Decision.measure(cases, sessionsOf(uses))
	return h
}

// answers reports whether what the user said about a refused program is also about a line of it: it
// was refused before, and after a change not again.
func (h *Habit) answers(line *Habit) bool {
	switch h.Decision.State {
	case DecisionRejected:
		return !line.FirstSeen.After(h.Decision.At)
	case DecisionApplied:
		return !line.LastSeen.After(h.Decision.At)
	default:
		return false
	}
}

func byLine(runs []*run) map[string][]*run {
	lines := map[string][]*run{}
	for _, r := range runs {
		line := lineOf(r.text)
		lines[line] = append(lines[line], r)
	}
	return lines
}

// does is what() of these commands, with more words when all of them had the same ones.
func (g *group) does(cases []*run) string {
	name := shell.Parse(cases[0].text).Does()
	for _, r := range cases {
		if r.text == "" || shell.Parse(r.text).Does() != name {
			return cases[0].what()
		}
	}
	return name
}

// extensionOf is a skill or an MCP server that one agent has.
type extensionOf struct {
	agent agentlog.Agent
	extensionKey
}

// extensionHabits finds the skills and the MCP servers that nobody uses, or that fail.
func (db *DB) extensionHabits(ctx context.Context, all []Session, said *answers) ([]Habit, error) {
	byRow := make(map[int64]*Session, len(all))
	byAgent := map[agentlog.Agent][]*Session{}
	for i := range all {
		s := &all[i]
		byRow[s.row.ID] = s
		byAgent[s.Agent] = append(byAgent[s.Agent], s)
	}
	listed, err := db.q.ListListed(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the listed extensions: %w", err)
	}
	used, failing, err := db.extensionUses(ctx, byRow, serversOf(all, listed), pluginSkillsOf(byRow, listed), said)
	if err != nil {
		return nil, err
	}
	unused, wasListed := map[extensionOf][]*run{}, map[*Habit]bool{}
	listing := map[agentlog.Agent]map[*Session][]agentlog.ExtensionKind{} // The kinds that a session lists.
	for _, row := range listed {
		s := byRow[row.Session]
		if s == nil {
			continue // It is newer than the list of sessions.
		}
		key := extensionOf{s.Agent, extensionKey{agentlog.ExtensionKind(row.Kind), row.Name}}
		if listing[s.Agent] == nil {
			listing[s.Agent] = map[*Session][]agentlog.ExtensionKind{}
		}
		if !slices.Contains(listing[s.Agent][s], key.kind) {
			listing[s.Agent][s] = append(listing[s.Agent][s], key.kind)
		}
		for i := range failing {
			if h := &failing[i]; h.Agent == key.agent && h.Extension == key.kind && h.Name == key.name && h.Repository.ID == s.Repository.ID {
				wasListed[h] = true
				h.lastThere = later(h.lastThere, s.StartedAt)
			}
		}
		if !used[key] {
			unused[key] = append(unused[key], &run{session: s, at: s.StartedAt, ref: StepRef{SessionID: s.ID}})
		}
	}
	for i := range failing {
		// Without it in the last sessions nothing can fail, and nobody can repair it.
		if h := &failing[i]; wasListed[h] && !isStillListed(listing[h.Agent], h, h.lastThere) {
			h.StillTrue = NoLonger
		}
	}
	habits := failing
	for key, cases := range unused {
		if key.isBuiltIn() {
			continue
		}
		h := Habit{Kind: HabitUnused, Agent: key.agent, Name: key.name, Extension: key.kind, Repository: cases[0].session.Repository}
		h.setCases(cases)
		if h.Sessions < unusedSessions || h.LastSeen.Sub(h.FirstSeen) < unusedFor {
			continue
		}
		if slices.ContainsFunc(cases, func(r *run) bool { return r.session.Repository.ID != h.Repository.ID }) {
			h.Repository = Repository{}
		}
		// Without the project, because the next session with it can be in another one.
		h.setAnswer(said, "setup", string(key.kind), key.name)
		if h.Decision.State != DecisionApplied && !isStillListed(listing[key.agent], &h, h.LastSeen) {
			continue
		}
		h.OfSessions, h.StillTrue = h.Sessions, lately(byAgent[key.agent], cases)
		habits = append(habits, h)
	}
	return habits, nil
}

// isStillListed reports whether one of the last sessions that could list it still had it. Those of a
// project that never had it say nothing. A session that lists only skills has no server: when the last
// server is gone, no session lists one. For a failing server it says nothing, because not every version of
// an agent lists servers. last is when a session of these had it the last time.
func isStillListed(listing map[*Session][]agentlog.ExtensionKind, h *Habit, last time.Time) bool {
	where := map[string]bool{}
	for _, r := range h.cases {
		where[r.session.Repository.ID] = true
	}
	newer := 0
	for s, kinds := range listing {
		could := h.Extension == agentlog.MCPServer && h.Kind == HabitUnused || slices.Contains(kinds, h.Extension)
		newer += int(flag(could && where[s.Repository.ID] && s.StartedAt.After(last)))
	}
	return newer < quietUses
}

// extensionUses says which extensions each agent used, and which of them fail in a project.
func (db *DB) extensionUses(
	ctx context.Context, sessions map[int64]*Session, servers listedServers, skills skillsOfPlugins, said *answers,
) (used map[extensionOf]bool, failing []Habit, err error) {
	uses, err := db.q.ListExtensionUses(ctx, codingsqlite.ListExtensionUsesParams{Since: math.MinInt64, Before: math.MaxInt64})
	if err != nil {
		return nil, nil, fmt.Errorf("read the uses of extensions: %w", err)
	}
	all, err := db.q.ListUsedExtensions(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the names of used extensions: %w", err)
	}
	invoked, err := db.q.ListInvokedSkills(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the skills in use: %w", err)
	}
	failed, err := db.q.ListFailedExtensionCalls(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the failed calls of extensions: %w", err)
	}
	read, err := db.readServers(ctx, servers)
	if err != nil {
		return nil, nil, err
	}

	type place struct {
		extensionOf
		repository string
	}
	placeOf := func(s *Session, key extensionKey) place { return place{extensionOf{s.Agent, key}, s.Repository.ID} }
	used = map[extensionOf]bool{}
	calls, times, cases := map[place][]*run{}, map[place]int{}, map[place][]*run{}
	for i := range uses {
		s := sessions[uses[i].Session]
		if s == nil {
			continue
		}
		key, _ := servers.usedExtension(s.Agent, uses[i].Name, uses[i].Skill)
		at := placeOf(s, key)
		times[at] += int(uses[i].Uses)
		calls[at] = append(calls[at], &run{session: s, at: timeOf(uses[i].LastAt)})
	}
	use := func(agent agentlog.Agent, key extensionKey) {
		used[extensionOf{agent, key}] = true
		// Nobody should remove the skill of a plugin because the history has only a part of its name.
		for _, name := range skills[extensionOf{agent, key}] {
			used[extensionOf{agent, extensionKey{agentlog.Skill, name}}] = true
		}
	}
	for _, server := range read {
		used[extensionOf{agentlog.ClaudeCode, extensionKey{agentlog.MCPServer, server}}] = true
	}
	for _, row := range all {
		if s := sessions[row.Session]; s != nil {
			key, _ := servers.usedExtension(s.Agent, row.Name, row.Skill)
			use(s.Agent, key)
			if key.kind == agentlog.MCPServer && s.Agent == agentlog.Codex {
				for _, server := range servers.maybeUsed(row.Name) {
					used[extensionOf{s.Agent, extensionKey{agentlog.MCPServer, server}}] = true
				}
			}
		}
	}
	for _, row := range invoked {
		if s := sessions[row.Session]; s != nil {
			use(s.Agent, extensionKey{agentlog.Skill, row.Name})
		}
	}
	for i := range failed {
		row := &failed[i]
		s := sessions[row.Session]
		if s == nil {
			continue
		}
		key, _ := servers.usedExtension(s.Agent, row.Name, row.Skill)
		at := placeOf(s, key)
		cases[at] = append(cases[at], &run{
			session: s, source: row.Source, request: row.Request, at: timeOf(row.StartedAt), mark: agentlog.Failed,
			ref:  StepRef{ID: publicID(row.Source, row.Seq), SessionID: s.ID, SubagentID: row.SubagentID, Seq: row.Seq},
			text: row.Name, extension: key.name,
		})
	}
	for at, runs := range cases {
		h := Habit{
			Kind: HabitFailingExtension, Agent: at.agent, Repository: runs[0].session.Repository, Name: at.name, Extension: at.kind,
		}
		// A temporary folder can be joined with a project, and what fails only there is nothing to repair.
		if !slices.ContainsFunc(runs, func(r *run) bool { return !r.session.inTemporary }) {
			h.Repository.Temporary = true
		}
		h.setAnswer(said, at.repository, string(at.kind), at.name)
		h.setCases(runs)
		h.OfTimes, h.OfSessions = times[at], len(sessionsOf(calls[at]))
		if at.repository == "" || !h.keep(h.Times >= failingCalls && h.Sessions >= failingSessions && h.Times*failingShare >= h.OfTimes) {
			continue
		}
		h.StillTrue = truth(sessionsIn(sessions, at.agent, at.repository), runs, calls[at])
		h.measured = h.Decision.measure(runs, sessionsOf(calls[at]))
		for _, r := range calls[at] {
			h.lastThere = later(h.lastThere, r.at)
		}
		failing = append(failing, h)
	}
	return used, failing, nil
}

func sessionsIn(all map[int64]*Session, agent agentlog.Agent, repository string) (sessions []*Session) {
	for _, s := range all {
		if s.Agent == agent && s.Repository.ID == repository {
			sessions = append(sessions, s)
		}
	}
	return sessions
}
