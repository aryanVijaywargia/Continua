// Package answers says in plain sentences what the sessions of the user's coding agents show.
// The pages and the tools for the agents give the same answers, because both ask this package.
//
// A sentence comes from a fixed template, and its numbers, dates and proof from internal/coding.
// No model writes here.
package answers

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// maxProof is how many cases a claim points at. The others are in its own answer.
const maxProof = 3

// Claim is one thing that the sessions show, with what to do about it.
type Claim struct {
	ID string
	// Kind is a coding.FindingKind or a coding.HabitKind.
	Kind string
	// Says is one or two sentences with the numbers.
	Says  string
	Agent agentlog.Agent
	// Setup is true when it is about the whole setup of the user, and then Repository is zero.
	Setup      bool
	Repository coding.Repository
	// Times is how often it was seen, in Sessions of the OfSessions that could have had it.
	Times, Sessions, OfSessions int
	FirstSeen, LastSeen         time.Time
	StillTrue                   coding.Truth
	Proof                       []coding.Proof
	// Next says what an agent does now.
	Next string
	// Change is what makes it better for good, or "". Where names the file for it, or is "".
	Change, Where string
	// FindingID is "" for a claim without a finding.
	FindingID string
	// Decision is what the user did about it, and zero while it is open or came back.
	Decision coding.Decision
	// Extension is the skill or the MCP server that it is about, or nil.
	Extension *Extension
	// SameChange has the other claims that the same change answers. Only Grouped fills it.
	SameChange []Claim

	finding *coding.Finding
	habit   *coding.Habit
}

// Extension is a skill or an MCP server.
type Extension struct {
	Kind agentlog.ExtensionKind
	Name string
}

// InstructionFile returns the file in which an agent looks for instructions.
func InstructionFile(agent agentlog.Agent) string {
	switch agent {
	case agentlog.ClaudeCode:
		return "CLAUDE.md"
	default:
		return "AGENTS.md"
	}
}

// Claims returns what the sessions that the filter picks show, the most useful first. kinds
// empty returns all kinds. The numbers of a claim are those of all its cases, also of the ones
// outside the period. What the user rejected is no claim, and Decided has it.
//
// A skill or a server is only called unused when CleanUp suggests to switch it off, and what comes
// with a plugin never, because only the whole plugin can go. setup says where to look. Its Projects
// can be nil for those of the filter, and without a setup no claim is about something unused.
func Claims(ctx context.Context, db *coding.DB, setup *SetupScope, filter *coding.Filter, kinds ...string) ([]Claim, error) {
	var findings []coding.Finding
	var habits []coding.Habit
	var err error
	habitsOf := db.Habits
	if len(kinds) > 0 && !slices.ContainsFunc(kinds, func(kind string) bool {
		return kind != string(coding.HabitUnused) && kind != string(coding.HabitFailingExtension)
	}) {
		habitsOf = db.ExtensionHabits
	} else if findings, err = db.FindingsOf(ctx, filter); err != nil {
		return nil, err
	}
	if habits, err = habitsOf(ctx, filter); err != nil {
		return nil, err
	}
	var canGo map[string]bool
	isUnused := func(h coding.Habit) bool { return h.Kind == coding.HabitUnused && !h.Decided() }
	if (len(kinds) == 0 || slices.Contains(kinds, string(coding.HabitUnused))) && slices.ContainsFunc(habits, isUnused) {
		if canGo, err = unusedThatCanGo(ctx, db, setup, filter, habits); err != nil {
			return nil, err
		}
	}
	var places *agentsetup.Places
	if setup != nil {
		places = setup.Places
	}
	var claims []Claim
	for i := range findings {
		if findings[i].Decision.State != coding.DecisionRejected && findings[i].Review.Verdict != "wrong" {
			claims = append(claims, ofFinding(&findings[i]))
		}
	}
	for i := range habits {
		if !habits[i].Decided() && (habits[i].Kind != coding.HabitUnused || canGo[habits[i].ID]) {
			claims = append(claims, ofHabit(&habits[i], places))
		}
	}
	if len(kinds) > 0 {
		claims = slices.DeleteFunc(claims, func(c Claim) bool { return !slices.Contains(kinds, c.Kind) })
	}
	if err := withLines(ctx, db, claims); err != nil {
		return nil, err
	}
	slices.SortStableFunc(claims, func(a, b Claim) int {
		return cmp.Or(cmp.Compare(a.rank(), b.rank()), cmp.Compare(b.Sessions, a.Sessions), b.LastSeen.Compare(a.LastSeen), cmp.Compare(a.ID, b.ID))
	})
	return claims, nil
}

// Decided returns the claims without a finding with which the user is done, the last one first.
// A finding has its decision itself.
func Decided(ctx context.Context, db *coding.DB, filter *coding.Filter, kinds ...string) ([]Claim, error) {
	habits, err := db.Habits(ctx, filter)
	if err != nil {
		return nil, err
	}
	var claims []Claim
	for i := range habits {
		if habits[i].Decided() && (len(kinds) == 0 || slices.Contains(kinds, string(habits[i].Kind))) {
			claims = append(claims, ofHabit(&habits[i], nil))
		}
	}
	slices.SortStableFunc(claims, func(a, b Claim) int { return b.Decision.At.Compare(a.Decision.At) })
	return claims, withLines(ctx, db, claims)
}

// SubjectID returns the id of the finding or the habit that the user means with the id of a claim.
func SubjectID(id string) string { return strings.TrimPrefix(id, idPrefix) }

// ClaimID returns the id of the claim about a finding or a habit.
func ClaimID(subject string) string { return idPrefix + subject }

const idPrefix = "claim_"

// Grouped puts the claims that ask for the same change into the first one of them, so that the user
// gets one suggestion and not the same one many times. All extensions that one agent can switch off
// in one place are one change, and so is one instruction about all calls with a large result. Those
// that the user decided at another time are another group. The
// order stays.
func Grouped(claims []Claim) []Claim {
	type change struct {
		kind, text, repository string
		agent                  agentlog.Agent
		over                   bool
		decision               coding.Decision
	}
	groups, places := make([]Claim, 0, len(claims)), map[change]int{}
	for i := range claims {
		c := claims[i]
		key := change{text: c.Change, repository: c.Repository.ID, agent: c.Agent, over: c.StillTrue == coding.NoLonger, decision: c.Decision}
		switch c.Kind {
		case string(coding.HabitUnused), string(coding.HabitLargeOutput):
			if c.Change != "" {
				key.kind, key.text = c.Kind, ""
			}
		case string(coding.FindingRepeated), string(coding.HabitRefused), string(coding.HabitFailing):
			key.text = "" // Each one asks for a skill or a line of its own.
		}
		if key.kind == "" && key.text == "" {
			groups = append(groups, c)
			continue
		}
		if at, ok := places[key]; ok {
			groups[at].SameChange = append(groups[at].SameChange, c)
			continue
		}
		places[key] = len(groups)
		groups = append(groups, c)
	}
	for i := range groups {
		if g := &groups[i]; g.Kind == string(coding.HabitLargeOutput) && len(g.SameChange) > 0 {
			g.Change = largeResults(g)
			for j := range g.SameChange {
				g.SameChange[j].Change = g.Change
			}
		}
	}
	return groups
}

// largeResults is one instruction for all calls of a group.
func largeResults(group *Claim) string {
	const most = 8 // An agent reads the instruction in each session.
	others := group.SameChange[:min(most-1, len(group.SameChange))]
	habits := append(make([]*coding.Habit, 0, most), group.habit)
	for i := range others {
		habits = append(habits, others[i].habit)
	}
	names, hasCommand := make([]string, 0, most), false
	for _, h := range habits {
		if !coding.IsMCPTool(h.Name) {
			names, hasCommand = append(names, call(h.Name)), true
			continue
		}
		if _, way := narrowed(h); way != "" { // The others are in no group.
			names = append(names, call(h.Name)+" ("+way+")")
		}
	}
	rest := ""
	if more := len(group.SameChange) + 1 - len(names); more > 0 {
		rest = fmt.Sprintf(" and %d more", more)
	}
	change := "These return large results: " + strings.Join(names, ", ") + rest + ". Do not read all of one."
	if hasCommand {
		change += " Search a file, or read the lines that you need."
	}
	return change
}

// About names in a few words what the claim is about.
func (c *Claim) About() string {
	switch {
	case c.habit != nil && c.habit.Name != "":
		return short(c.habit.Name)
	case c.Kind == string(coding.HabitSaidPassed):
		return "the tests pass"
	case c.habit != nil && c.habit.Spending != nil:
		return aboutSpending[c.habit.Kind]
	case c.finding == nil:
		return "the context"
	}
	switch f := c.finding; f.Kind {
	case coding.FindingUnmarked:
		return short(f.Unmarked.Check)
	case coding.FindingWorkedInstead:
		return short(f.WorkedInstead.Failed)
	case coding.FindingNotSeenAgain:
		return short(f.NotSeenAgain.Command)
	default:
		return short(cmp.Or(f.Repeated.Request, strings.Join(f.Repeated.Commands, ", ")))
	}
}

// FindClaim finds one claim again, also one that the user is done with.
func FindClaim(ctx context.Context, db *coding.DB, setup *SetupScope, id string) (*Claim, error) {
	claims, err := Claims(ctx, db, setup, &coding.Filter{})
	if err != nil {
		return nil, err
	}
	decided, err := Decided(ctx, db, &coding.Filter{})
	if err != nil {
		return nil, err
	}
	return Pick(append(claims, decided...), id)
}

// Pick returns one of the claims. One of a group has the change that Grouped gives to all of them.
func Pick(claims []Claim, id string) (*Claim, error) {
	claims = Grouped(claims)
	for i := range claims {
		if claims[i].ID == id {
			return &claims[i], nil
		}
		same := claims[i].SameChange
		if j := slices.IndexFunc(same, func(c Claim) bool { return c.ID == id }); j >= 0 {
			picked := same[j]
			first := claims[i]
			first.SameChange = nil
			picked.SameChange = append([]Claim{first}, slices.Delete(slices.Clone(same), j, j+1)...)
			return &picked, nil
		}
	}
	return nil, coding.ErrNotFound
}

// Cases reads one page of the cases of the claim, the newest first, and counts all.
func (c *Claim) Cases(ctx context.Context, db *coding.DB, limit, offset int) (cases []coding.Case, total int, err error) {
	if c.finding != nil {
		return db.Cases(ctx, c.finding, limit, offset)
	}
	return db.HabitCases(ctx, c.habit, limit, offset)
}

// kindOrder has the kinds by how much an agent can do with them right now.
var kindOrder = []string{
	string(coding.FindingWorkedInstead), string(coding.HabitSaidPassed), string(coding.FindingUnmarked), string(coding.HabitFailing),
	string(coding.HabitFailingExtension), string(coding.HabitLongSessions), string(coding.HabitLostCache),
	string(coding.HabitLargeOutput), string(coding.HabitLargeSetup), string(coding.FindingRepeated),
	string(coding.HabitUnused), string(coding.HabitRefused), string(coding.HabitCompactions), string(coding.FindingNotSeenAgain),
}

// rank is lower for a claim that is worth more: what is over comes last, and what nobody knows
// to be still so comes after what is.
func (c *Claim) rank() int {
	order := slices.Index(kindOrder, c.Kind)
	switch c.StillTrue {
	case coding.StillTrue:
		return order
	case coding.NotKnown:
		return order + len(kindOrder)
	default:
		return order + 2*len(kindOrder)
	}
}

// Concerns reports whether the claim came from what a command line does.
func (c *Claim) Concerns(line *shell.Line) bool {
	if c.finding != nil {
		return c.finding.Concerns(line)
	}
	return c.habit.Concerns(line)
}

// Question is what the user can ask their agent because of the claim, or "" when it needs no answer.
func (c *Claim) Question() string {
	if c.StillTrue == coding.NoLonger {
		return ""
	}
	switch {
	case c.Kind == string(coding.FindingUnmarked):
		return "Which checks failed here without anybody noticing?"
	case c.Kind == string(coding.HabitSaidPassed):
		return "When did an agent say here that the tests pass, and no test run showed it?"
	case c.Kind == string(coding.FindingWorkedInstead):
		return "Why does " + command(c.finding.WorkedInstead.Failed) + " fail here, and what works?"
	case c.Kind == string(coding.FindingRepeated):
		return "Which work comes back here that could be a skill?"
	case c.Kind == string(coding.HabitFailing):
		return "Why does " + command(c.habit.Name) + " keep failing here?"
	case c.Kind == string(coding.HabitRefused):
		return "Which commands do agents try here that I refuse?"
	case c.Kind == string(coding.HabitLargeOutput), c.Kind == string(coding.HabitCompactions):
		return "What fills the context in this project?"
	case c.habit != nil && c.habit.Spending != nil:
		return "Where did my tokens go in this project?"
	case c.Kind == string(coding.HabitUnused):
		return "Which skills and servers can I switch off?"
	case c.Kind == string(coding.HabitFailingExtension):
		return "Why does " + c.habit.Name + " keep failing?"
	}
	return ""
}

// Changed reports whether the user made the change and the problem did not come back since.
func (c *Claim) Changed() bool {
	return c.Decision.State == coding.DecisionApplied && !c.LastSeen.After(c.Decision.At)
}

// Since says what came after the user applied a change, or is nil.
func (c *Claim) Since() *coding.SinceChange {
	if c.finding == nil {
		return nil
	}
	return c.finding.Since
}

func ofFinding(f *coding.Finding) Claim {
	c := Claim{
		ID: idPrefix + f.ID, Kind: string(f.Kind), Agent: f.Agent, Repository: f.Repository,
		Sessions: f.Sessions, OfSessions: f.OfSessions, FirstSeen: f.FirstSeen, LastSeen: f.LastSeen, StillTrue: f.StillTrue,
		Proof: f.Proof(maxProof), FindingID: f.ID, finding: f,
	}
	switch f.Kind {
	case coding.FindingUnmarked:
		u := f.Unmarked
		c.Times = u.Unmarked
		c.Says = fmt.Sprintf("%s failed %s, and the shell reported no error for %d of them%s, in %d of the %s that ran it.",
			command(u.Check), times(u.Failed), u.Unmarked, behindPipe(u), f.Sessions, sessions(f.OfSessions))
		c.Next = "Run it so that a failure ends the command with an error, and read the last lines of the output before you say it passed."
	case coding.FindingWorkedInstead:
		w := f.WorkedInstead
		c.Times = w.FailedSessions
		c.Says = fmt.Sprintf("%s failed in %s. In %d of them, %s worked soon after it.",
			command(w.Failed), sessions(w.FailedSessions), w.WorkedSessions, command(w.Worked))
		c.Next = "Run " + command(w.Worked) + " from the start."
	case coding.FindingRepeated:
		c.Times = f.Repeated.Times
		c.Says = repeated(f)
		c.Next = "Offer the user to make a skill or a script from it."
		c.Change = "Make a skill from it, so that nobody has to say or find it again."
	case coding.FindingNotSeenAgain:
		n := f.NotSeenAgain
		c.Times = n.Failed
		c.Says = fmt.Sprintf("%s failed %s until %s, and has not failed since, in %s that used it.",
			command(n.Command), times(n.Failed), day(f.LastSeen), sessions(n.SessionsSince))
		c.Next = "Nothing to do."
	}
	if f.Change != "" {
		c.Change, c.Where = f.Change, InstructionFile(f.Agent)
	}
	if f.Decision.State != coding.DecisionOpen {
		c.Decision = f.Decision
	}
	if f.Decision.State == coding.DecisionApplied && !f.LastSeen.After(f.Decision.At) && c.StillTrue == coding.StillTrue {
		c.StillTrue = coding.NotKnown // The user changed something, and it did not come back so far.
	}
	return c
}

func behindPipe(u *coding.Unmarked) string {
	if u.FeedsPipe == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d because of a pipe)", u.FeedsPipe)
}

func repeated(f *coding.Finding) string {
	r := f.Repeated
	switch {
	case r.Request != "":
		return fmt.Sprintf("The user asked for the same thing %s, in %s: “%s”.", times(r.Times), sessions(f.Sessions), short(r.Request))
	case len(r.Commands) == 1:
		return fmt.Sprintf("%s ran %s, in %s.", command(r.Commands[0]), times(r.Times), sessions(f.Sessions))
	}
	const most = 4 // A longer row says no more, and its finding has all of it.
	names := make([]string, 0, most)
	for _, name := range r.Commands[:min(most, len(r.Commands))] {
		names = append(names, command(name))
	}
	if len(r.Commands) > most {
		names = append(names, "…")
	}
	return fmt.Sprintf("The same %d commands ran in a row %s, in %s: %s.",
		len(r.Commands), times(r.Times), sessions(f.Sessions), strings.Join(names, ", "))
}

var classWords = map[shell.ErrorClass]string{
	shell.NotFound: "a command, script or target was not found", shell.UnknownFlag: "it does not know an option", shell.NoSuchFile: "a file was missing",
	shell.Timeout: "it ran out of time",
}

// ofHabit makes the claim about a habit. places says where the hooks of the user are, and can be nil.
func ofHabit(h *coding.Habit, places *agentsetup.Places) Claim {
	c := Claim{
		ID: idPrefix + h.ID, Kind: string(h.Kind), Agent: h.Agent, Setup: h.Repository.ID == "", Repository: h.Repository,
		Times: h.Times, Sessions: h.Sessions, OfSessions: h.OfSessions, FirstSeen: h.FirstSeen, LastSeen: h.LastSeen,
		StillTrue: h.StillTrue, Proof: h.Proof(maxProof), habit: h,
	}
	if h.Decided() {
		c.Decision = h.Decision
	}
	if h.Extension != "" {
		c.Extension = &Extension{Kind: h.Extension, Name: h.Name}
	}
	switch h.Kind {
	case coding.HabitFailing:
		c.Says = fmt.Sprintf("%s failed in %d of the %s that ran it: %s.",
			command(h.Name), h.Sessions, sessions(h.OfSessions), classWords[h.Class])
		c.Next = "Find out why before you run it again. No other command worked after it in enough sessions to suggest one."
		if h.Refused {
			c.Next = "Ask the user how to go on. A command for this work was refused in this project, so none is suggested in its place."
		}
		if isWrongCommand(h) && h.Repository.ID != "" && !coding.IsChats(h.Repository.Path) {
			c.Change = "Find out what to run in place of it, and write one line into " + InstructionFile(h.Agent) + " that says it."
		}
	case coding.HabitSaidPassed:
		c.Says = fmt.Sprintf("The agent said in %s that the tests pass, and in %d of them no test run showed it: %s.",
			sessions(h.OfSessions), h.Sessions, notShown(h.Said))
		c.Next = "Run the tests after your last change, and read the result before you say that they pass. If you did not run them, say so."
		c.Change = "Before you say that the tests pass, run them after your last change and quote the line that shows the result. If you did not run them, or one failed, say so."
		c.Where = InstructionFile(h.Agent)
	case coding.HabitRefused:
		c.refused(h, places)
	case coding.HabitLargeOutput:
		what := call(h.Name)
		c.Says = fmt.Sprintf("%s returned about %s tokens each time, %s in %s.",
			upperFirst(what), tokens(h.Bytes), times(h.Times), sessions(h.Sessions))
		how := less(h)
		if how == "" { // A line would cost tokens in each session, and help in none.
			c.Next = "Call it only when you need its result. Continua knows no argument with which it returns less."
			break
		}
		c.Next = "Do not read all of it. " + how
		c.Change = "Do not read all that " + what + " returns. " + how
		c.Where = InstructionFile(h.Agent)
	case coding.HabitLongSessions, coding.HabitLostCache, coding.HabitLargeSetup:
		c.spending(h)
	case coding.HabitCompactions:
		c.Says = fmt.Sprintf("%d of %s filled the context at least two times, so the agent had to go on from a summary.",
			h.Sessions, sessions(h.OfSessions))
		c.Next = "Keep large results out of the conversation, and suggest a new session for a new task."
	case coding.HabitUnused:
		where := ""
		if c.Setup {
			where = " in all your projects"
		}
		c.Says = fmt.Sprintf("%s was there in %s%s over %d days, and no %s session used it.",
			upperFirst(extension(h)), sessions(h.Sessions), where, int(h.LastSeen.Sub(h.FirstSeen).Hours()/24), h.Agent.Name())
		c.Next = "Ask the user whether they still need it."
		c.Change = "Switch off " + extension(h) + ", unless you still need it."
	case coding.HabitFailingExtension:
		c.Says = fmt.Sprintf("%s failed %d of %s, in %d of the %s that used it.",
			upperFirst(extension(h)), h.Times, times(h.OfTimes), h.Sessions, sessions(h.OfSessions))
		c.Next = "Look at the error of its last failure before you rely on it."
	}
	return c
}

// notShown says what the last test runs showed, when that was no success.
func notShown(said *coding.Said) string {
	var parts []string
	for _, part := range []struct {
		n    int
		what string
	}{{said.Failed, "the last run had failed"}, {said.NoTests, "the last run had no test in it"}, {said.NotRun, "no test ran at all"}} {
		if part.n > 0 {
			parts = append(parts, fmt.Sprintf("%s (%s)", part.what, times(part.n)))
		}
	}
	return strings.Join(parts, ", ")
}

// less says how to get less of a large result, or "" when nothing shows a way. An agent cannot search
// what a tool of a server returns, because all of it comes at once.
func less(h *coding.Habit) string {
	if !coding.IsMCPTool(h.Name) {
		if saysNothing.MatchString(h.Name) {
			return ""
		}
		return "Search it, or read the lines that you need."
	}
	how, _ := narrowed(h)
	return how
}

// narrowed says in a sentence, and in a few words for a list, with which argument a tool of a server returns less. Both
// are "" when Continua knows none.
func narrowed(h *coding.Habit) (how, way string) {
	if webSearch.MatchString(h.Name) {
		return "Set its argument `response_length` to `short`, which often returns less, and ask for more only when that is not enough.",
			"set `response_length` to `short`"
	}
	argument, isCode := narrowing(h.Arguments)
	switch {
	case argument == "":
		return "", ""
	case isCode:
		return "Let the " + command(argument) + " that you give it return only what you need.", "return only what you need from " + command(argument)
	}
	return "Ask for less with its argument " + command(argument) + ".", "ask for less with " + command(argument)
}

var (
	// narrows are the names of arguments that make a result smaller, and not those that only say where it starts.
	// runsCode are those of code whose writer decides what comes back.
	narrows  = regexp.MustCompile(`^(limit|\w+_limit|max_(\w+_)?(tokens|results|chars|characters|length|lines|items|count|rows|bytes|size|depth|output)|per_page|page_size|top_k|tail|lines|(start|end)_line|fields|filters?|depth|range)$`)
	runsCode = regexp.MustCompile(`^(code|script|sql|expression)$`)
	hump     = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// webSearch is the web search of Codex's own app server. In the histories only one value of its argument comes with
// smaller results, so the line has to name it. The calls that Codex writes as code do not show that argument.
var webSearch = regexp.MustCompile(`^mcp__codex_apps__(\w+[._])?web_run$`)

// saysNothing finds the names of commands with which an agent does not know what was large, or that it has to read in
// full: a part of a longer line or of a loop, a program that comes with the call, a folder that goes with the next
// version of a plugin, and the instructions of an agent.
var saysNothing = regexp.MustCompile(`\$|^(echo|printf|cd|export|set|sleep|true|test|\[+|for|while|if|do|time)( |$)` +
	`|^(\S*/)?(python|node|deno|bun|ruby|perl|php|ba|z|da)?(sh)?[\d.]* (-|-c|-e|-lc|<<\S*)( |$)` +
	`|/plugins/cache/|\b(SKILL|CLAUDE|AGENTS)\.md\b`)

// narrowing returns the argument with which a tool returns less. What the histories show is all that
// Continua knows of a tool.
func narrowing(arguments []string) (argument string, isCode bool) {
	for _, names := range []*regexp.Regexp{narrows, runsCode} {
		i := slices.IndexFunc(arguments, func(argument string) bool {
			return names.MatchString(strings.ToLower(hump.ReplaceAllString(argument, "${1}_$2")))
		})
		if i >= 0 {
			return arguments[i], names == runsCode
		}
	}
	return "", false
}

func extension(h *coding.Habit) string {
	if h.Extension == agentlog.MCPServer {
		return server(h.Name)
	}
	return "the skill " + command(h.Name)
}

// connector is the name that a connector of claude.ai has in the histories: only its id.
var connector = regexp.MustCompile(`^[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$`)

func server(name string) string {
	if connector.MatchString(name) {
		return "the claude.ai connector " + command(name[:8]+"…")
	}
	return "the MCP server " + command(name)
}

// separator is between two commands of a normalized line.
var separator = regexp.MustCompile(`; | \| `)

// readers are the programs that show a file.
var readers = []string{"bat", "cat", "head", "less", "nl", "sed", "tail"}

// call names what returned something. A person cannot read the name of a tool with the id of its
// server in it, nor a command with a placeholder for each file.
func call(name string) string {
	if of, tool, ok := strings.Cut(strings.TrimPrefix(name, "mcp__"), "__"); ok && strings.HasPrefix(name, "mcp__") {
		return "the tool " + command(tool) + " of " + server(of)
	}
	if !strings.Contains(name, "<path>") {
		return command(name)
	}
	var programs []string
	for _, part := range separator.Split(name, -1) {
		program, _, _ := strings.Cut(part, " ")
		if !slices.Contains(readers, program) {
			return command(name)
		}
		if program = command(program); !slices.Contains(programs, program) {
			programs = append(programs, program)
		}
	}
	return "reading files with " + strings.Join(programs, " and ")
}

func upperFirst(text string) string { return strings.ToUpper(text[:1]) + text[1:] }

// maxQuote is how many characters of a command or of a prompt a sentence has.
const maxQuote = 120

func short(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= maxQuote {
		return text
	}
	return string([]rune(text)[:maxQuote-1]) + "…"
}

func command(text string) string { return coding.Code(short(text)) }

func sessions(n int) string { return counted(n, "session") }

func times(n int) string { return counted(n, "time") }

func counted(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func day(at time.Time) string { return at.Local().Format(time.DateOnly) }

// bytesPerToken is about right for code and English. The histories do not have the tokens of a
// single result.
const bytesPerToken = 4

// tokens says in round numbers about how many tokens a text has.
func tokens(bytes int64) string {
	n := bytes / bytesPerToken
	if n >= 1000 {
		return fmt.Sprintf("%d,000", (n+500)/1000)
	}
	return fmt.Sprint(n / 100 * 100)
}

// NoRepeatedWork says in sentences that no work came back in a project, at any time. Without it an
// answer shows nothing, and the user cannot know that Continua looked. It is "" when some did,
// also when the user is done with it.
func NoRepeatedWork(ctx context.Context, db *coding.DB, project string) (string, error) {
	settings, err := db.Settings(ctx)
	if err != nil {
		return "", err
	}
	if settings.HideText {
		return "Continua cannot say if work repeats, because the user's settings store no text.", nil
	}
	findings, err := db.FindingsOf(ctx, &coding.Filter{Projects: []string{project}})
	if err != nil || slices.ContainsFunc(findings, func(f coding.Finding) bool { return f.Kind == coding.FindingRepeated }) { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
		return "", err
	}
	return fmt.Sprintf("No repeated work found in this project. Continua looked in the text that it can show here for a request, a long "+
		"command or a row of %d or more commands that came back in at least %d sessions of one agent, on at least %d days. These do not count: "+
		"short requests, commands that only read, commands that failed and are no check, what was refused or came after a refusal, and work for "+
		"which the user already applied a change.",
		coding.RepeatedCommands, coding.RepeatedSessions, coding.RepeatedDays), nil
}
