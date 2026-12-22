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
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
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
	// FindingID is "" for a claim that the user cannot decide about.
	FindingID string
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
	case "gemini_cli":
		return "GEMINI.md"
	default:
		return "AGENTS.md"
	}
}

// Claims returns what the sessions that the filter picks show, the most useful first. kinds
// empty returns all kinds. The numbers of a claim are those of all its cases, also of the ones
// outside the period. A finding that the user rejected is no claim.
func Claims(ctx context.Context, db *coding.DB, filter *coding.Filter, kinds ...string) ([]Claim, error) {
	findings, err := db.FindingsOf(ctx, filter)
	if err != nil {
		return nil, err
	}
	habits, err := db.Habits(ctx, filter)
	if err != nil {
		return nil, err
	}
	var claims []Claim
	for i := range findings {
		if findings[i].Decision.State != coding.DecisionRejected && findings[i].Review.Verdict != "wrong" {
			claims = append(claims, ofFinding(&findings[i]))
		}
	}
	for i := range habits {
		claims = append(claims, ofHabit(&habits[i]))
	}
	if len(kinds) > 0 {
		claims = slices.DeleteFunc(claims, func(c Claim) bool { return !slices.Contains(kinds, c.Kind) })
	}
	slices.SortStableFunc(claims, func(a, b Claim) int {
		return cmp.Or(cmp.Compare(a.rank(), b.rank()), cmp.Compare(b.Sessions, a.Sessions), b.LastSeen.Compare(a.LastSeen), cmp.Compare(a.ID, b.ID))
	})
	return claims, nil
}

// Grouped puts the claims that ask for the same change into the first one of them, so that the user
// gets one suggestion and not the same one many times. All extensions that one agent can switch off
// in one place are one change. The order stays.
func Grouped(claims []Claim) []Claim {
	type change struct {
		kind, text, repository string
		agent                  agentlog.Agent
		over                   bool
	}
	groups, places := make([]Claim, 0, len(claims)), map[change]int{}
	for i := range claims {
		c := claims[i]
		key := change{text: c.Change, repository: c.Repository.ID, agent: c.Agent, over: c.StillTrue == coding.NoLonger}
		switch c.Kind {
		case string(coding.HabitUnused):
			key.kind, key.text = c.Kind, ""
		case string(coding.FindingRepeated):
			key.text = "" // Each one asks for a skill of its own.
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
	return groups
}

// About names in a few words what the claim is about.
func (c *Claim) About() string {
	switch {
	case c.habit != nil && c.habit.Name != "":
		return short(c.habit.Name)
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

// FindClaim finds one claim again.
func FindClaim(ctx context.Context, db *coding.DB, id string) (*Claim, error) {
	claims, err := Claims(ctx, db, &coding.Filter{})
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(claims, func(c Claim) bool { return c.ID == id })
	if i < 0 {
		return nil, coding.ErrNotFound
	}
	return &claims[i], nil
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
	string(coding.FindingWorkedInstead), string(coding.FindingUnmarked), string(coding.HabitFailing),
	string(coding.HabitFailingExtension), string(coding.HabitLargeOutput), string(coding.FindingRepeated),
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

func ofFinding(f *coding.Finding) Claim {
	c := Claim{
		ID: "claim_" + f.ID, Kind: string(f.Kind), Agent: f.Agent, Repository: f.Repository,
		Sessions: f.Sessions, OfSessions: f.OfSessions, FirstSeen: f.FirstSeen, LastSeen: f.LastSeen, StillTrue: f.StillTrue,
		Proof: f.Proof(maxProof), FindingID: f.ID, finding: f,
	}
	switch f.Kind {
	case coding.FindingUnmarked:
		u := f.Unmarked
		c.Times = u.Unmarked
		c.Says = fmt.Sprintf("%s failed %s, and the shell reported no error for %d of them%s.",
			command(u.Check), times(u.Failed), u.Unmarked, behindPipe(u))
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

func ofHabit(h *coding.Habit) Claim {
	c := Claim{
		ID: "claim_" + h.ID, Kind: string(h.Kind), Agent: h.Agent, Setup: h.Repository.ID == "", Repository: h.Repository,
		Times: h.Times, Sessions: h.Sessions, OfSessions: h.OfSessions, FirstSeen: h.FirstSeen, LastSeen: h.LastSeen,
		StillTrue: h.StillTrue, Proof: h.Proof(maxProof), habit: h,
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
	case coding.HabitRefused:
		c.Says = fmt.Sprintf("%s was refused in %d of the %s that tried it, by the user, a rule or a hook.",
			command(h.Name), h.Sessions, sessions(h.OfSessions))
		c.Next = "Ask the user before you run it. Do not look for another way to do the same."
	case coding.HabitLargeOutput:
		c.Says = fmt.Sprintf("%s returned about %s tokens each time, %s in %s.",
			command(h.Name), tokens(h.Bytes), times(h.Times), sessions(h.Sessions))
		c.Next = "Do not read all of it. Search it, or read the lines that you need."
		c.Change = "Do not read all that " + command(h.Name) + " returns. Search it, or read the lines that you need."
		c.Where = InstructionFile(h.Agent)
	case coding.HabitCompactions:
		c.Says = fmt.Sprintf("%d of %s filled the context at least two times, so the agent had to go on from a summary.",
			h.Sessions, sessions(h.OfSessions))
		c.Next = "Keep large results out of the conversation, and suggest a new session for a new task."
	case coding.HabitUnused:
		c.Says = fmt.Sprintf("%s was there in %s over %d days, and no session used it.",
			extension(h), sessions(h.Sessions), int(h.LastSeen.Sub(h.FirstSeen).Hours()/24))
		c.Next = "Ask the user whether they still need it."
		c.Change = "Switch off " + strings.ToLower(extension(h)[:1]) + extension(h)[1:] + ", unless you still need it."
	case coding.HabitFailingExtension:
		c.Says = fmt.Sprintf("%s failed %d of %s, in %d of the %s that used it.",
			extension(h), h.Times, times(h.OfTimes), h.Sessions, sessions(h.OfSessions))
		c.Next = "Look at the error of its last failure before you rely on it."
	}
	return c
}

func extension(h *coding.Habit) string {
	if h.Extension == agentlog.MCPServer {
		return "The MCP server " + command(h.Name)
	}
	return "The skill " + command(h.Name)
}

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
