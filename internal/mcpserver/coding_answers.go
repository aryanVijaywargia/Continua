package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/tools"
)

// claim is an answers.Claim in a tool's answer.
type claim struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Says      string `json:"says"`
	Next      string `json:"next"`
	Change    string `json:"change,omitempty"`
	Where     string `json:"where,omitempty"`
	StillTrue string `json:"still_true"`
	// New is true in a check-up when the last one did not say it.
	New        bool   `json:"new,omitempty"`
	Sessions   int    `json:"sessions"`
	OfSessions int    `json:"of_sessions"`
	LastSeen   string `json:"last_seen"`
	// LastError is the line that shows the newest failure. Only the answers about one thing have it.
	LastError string   `json:"last_error,omitempty"`
	Scope     string   `json:"scope,omitempty"`
	Proof     []string `json:"proof"`
	// SameChange has the other claims that the same change answers, and SameChangeTotal counts all.
	SameChange      []sameChange `json:"same_change,omitempty"`
	SameChangeTotal int          `json:"same_change_total,omitempty"`
	// AppliedOn is when the user made the change, for a problem that has one.
	AppliedOn string `json:"applied_on,omitempty"`
	// Since is only there after the user applied the change.
	Since *sinceChange `json:"since_change,omitempty"`
}

type sameChange struct {
	ID    string `json:"id"`
	About string `json:"about"`
}

type sinceChange struct {
	Sessions int `json:"sessions"`
	Again    int `json:"again"`
}

// claim leaves out what belongs to another project: a claim about the whole setup has cases there.
func (q *question) claim(c *answers.Claim) claim {
	mapped := claim{
		ID: c.ID, Kind: c.Kind, Says: c.Says, Next: c.Next, StillTrue: string(c.StillTrue),
		Sessions: c.Sessions, OfSessions: c.OfSessions, LastSeen: date(c.LastSeen), Proof: []string{},
	}
	if c.Setup {
		mapped.Scope = "setup"
	}
	if c.Decision.State == coding.DecisionApplied {
		mapped.AppliedOn = date(c.Decision.At)
	}
	for _, proof := range c.Proof {
		if proof.Project == q.project.ID {
			mapped.Proof = append(mapped.Proof, proofID(&proof))
		}
	}
	mapped.SameChangeTotal = len(c.SameChange)
	for i := range c.SameChange[:min(maxSameChange, len(c.SameChange))] {
		mapped.SameChange = append(mapped.SameChange, sameChange{c.SameChange[i].ID, aboutOf(&c.SameChange[i])})
	}
	return mapped
}

// failingKinds have cases with an error to show.
var failingKinds = []string{
	string(coding.FindingWorkedInstead), string(coding.FindingUnmarked), string(coding.HabitFailing), string(coding.HabitFailingExtension),
	string(coding.FindingNotSeenAgain),
}

// withError is claim with the error of its newest case, so that nobody has to open the case for it.
func (q *question) withError(ctx context.Context, c *answers.Claim) (claim, error) {
	mapped := q.claim(c)
	if !slices.Contains(failingKinds, c.Kind) {
		return mapped, nil
	}
	cases, _, err := c.Cases(ctx, q.db, 1, 0)
	if err != nil {
		return claim{}, err
	}
	if len(cases) > 0 && cases[0].Project == q.project.ID {
		mapped.LastError = cut(cases[0].Evidence, 200)
	}
	return mapped, nil
}

// maxSameChange is how many names of a group an agent gets.
const maxSameChange = 20

func aboutOf(c *answers.Claim) string {
	if c.Extension != nil && c.Extension.Kind == agentlog.MCPServer {
		return "MCP server " + c.About()
	}
	return c.About()
}

// shortenSame makes the longest list of names in the claims shorter.
func shortenSame(claims []claim) bool {
	const enough = 3
	longest := 0
	for i := range claims {
		if len(claims[i].SameChange) > len(claims[longest].SameChange) {
			longest = i
		}
	}
	return len(claims) > 0 && len(claims[longest].SameChange) > enough && drop(&claims[longest].SameChange)
}

func proofID(proof *coding.Proof) string {
	if proof.Step.ID == "" {
		return "session_" + proof.Step.SessionID
	}
	return "step_" + proof.Step.ID
}

// claims returns the claims about the project, and those about the whole setup that show in it.
func (q *question) claims(ctx context.Context, from time.Time, kinds ...string) ([]answers.Claim, error) {
	return answers.Claims(ctx, q.db, q.setup, &coding.Filter{Projects: []string{q.project.ID}, From: from}, kinds...)
}

// changed is true for a problem that needs nothing more from the user.
func changed(c answers.Claim) bool { return c.Changed() } //nolint:gocritic // hugeParam: slices.DeleteFunc takes it by value.

func date(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.Local().Format(time.DateOnly)
}

type commandAnswer struct {
	// Known is false when nothing says how the command went before.
	Known  bool    `json:"known"`
	Says   string  `json:"says"`
	Next   string  `json:"next,omitempty"`
	Claims []claim `json:"claims,omitempty"`
	// LastError is the line that shows why it failed the last time, in the step LastFailed.
	LastError  string `json:"last_error,omitempty"`
	LastFailed string `json:"last_failed,omitempty"`
	// Refused is the last refusal of this work, or of a similar one.
	Refused *refusedBefore `json:"refused,omitempty"`
	More    bool           `json:"more,omitempty"`
	Trust   string         `json:"content_trust,omitempty"`
}

type refusedBefore struct {
	Command string `json:"command,omitempty"`
	Times   int    `json:"times"`
	Last    string `json:"last"`
	Proof   string `json:"proof"`
}

func (a *commandAnswer) shorten() bool {
	a.More = true
	if len(a.Claims) > 1 {
		return drop(&a.Claims)
	}
	if utf8.RuneCountInString(a.LastError) > 80 {
		a.LastError = cut(a.LastError, 80)
		return true
	}
	texts := []*string{&a.LastError}
	if len(a.Claims) == 1 {
		c := &a.Claims[0]
		if len(c.Proof) > 1 {
			return drop(&c.Proof)
		}
		texts = append(texts, &c.Says, &c.Next, &c.LastError)
	}
	if a.Refused != nil {
		texts = append(texts, &a.Refused.Command)
	}
	if cutLongest(texts...) {
		return true
	}
	// What is left can still be long in bytes. The ids show the rest.
	for _, text := range texts[1:] {
		if len(a.Claims) == 1 && (text == &a.Claims[0].Says || text == &a.Claims[0].Next) {
			continue
		}
		if *text != "" {
			*text = ""
			return true
		}
	}
	if a.LastError != "" {
		a.LastError = ""
		return true
	}
	return false
}

// cutLongest takes a part of the longest text away, and reports false when all are short.
func cutLongest(texts ...*string) bool {
	longest := slices.MaxFunc(texts, func(a, b *string) int { return cmp.Compare(len(*a), len(*b)) })
	size := utf8.RuneCountInString(*longest)
	if size <= 40 {
		return false
	}
	*longest = cut(*longest, size*3/4)
	return true
}

func cut(text string, most int) string {
	if utf8.RuneCountInString(text) <= most {
		return text
	}
	return string([]rune(text)[:most-1]) + "…"
}

// maxCommandClaims is how many claims about one command an agent gets.
const maxCommandClaims = 3

// otherWays are the claims that say how else to do something, which is no advice after a refusal.
var otherWays = []string{string(coding.FindingWorkedInstead), string(coding.HabitLargeOutput)}

func checkCommand(ctx context.Context, q *question, args json.RawMessage) (answer, error) {
	var in struct {
		Command string `json:"command"`
	}
	if err := decodeCoding(args, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Command) == "" {
		return nil, fmt.Errorf("%w: command is missing", tools.ErrInvalidArguments)
	}
	line := coding.ParseCommand(in.Command)
	if line.Main() == nil {
		return nil, fmt.Errorf("%w: command must be a complete shell command line", tools.ErrInvalidArguments)
	}
	var claims []answers.Claim
	var history *coding.CommandHistory
	var refused *coding.Refused
	var reads errgroup.Group
	reads.Go(func() (err error) {
		claims, err = q.claims(ctx, time.Time{})
		return err
	})
	reads.Go(func() (err error) {
		history, err = q.db.History(ctx, q.project.ID, line)
		return err
	})
	reads.Go(func() (err error) {
		// A line keeps what it compares, so this one is not that of the others.
		refused, err = q.db.WasRefused(ctx, q.project.ID, coding.ParseCommand(in.Command))
		return err
	})
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	// Without a run that came at another time, it can be a way around a refusal.
	ask := refused != nil && refused.Same || history != nil && history.AfterRefusal > 0 && history.AfterRefusal+history.Refused+history.NotPermitted == history.Times
	result := &commandAnswer{}
	for i := range claims {
		if !claims[i].Concerns(line) || ask && slices.Contains(otherWays, claims[i].Kind) {
			continue
		}
		if len(result.Claims) == maxCommandClaims {
			result.More = true
			continue
		}
		mapped, err := q.withError(ctx, &claims[i])
		if err != nil {
			return nil, err
		}
		if ask && claims[i].Kind == string(coding.HabitRefused) {
			mapped.Next = askFirst // Its own advice can be about other runs of the program.
		}
		result.Claims = append(result.Claims, mapped)
	}
	result.Known = history != nil || len(result.Claims) > 0 || refused != nil
	if !result.Known {
		result.Says = "No past session of this project shows how this command goes."
		return result, nil
	}
	result.Trust = trust
	switch {
	case history != nil:
		result.Says = saysHistory(history)
		if history.LastFailed != nil {
			result.LastFailed, result.LastError = proofID(history.LastFailed), history.LastError
			if len(result.Claims) > 0 && result.Claims[0].LastError == result.LastError {
				result.Claims[0].LastError = ""
			}
		}
	case len(result.Claims) > 0:
		result.Says = "The claims are about the same kind of command."
	}
	if refused != nil && !refused.Same && history != nil && history.Times > history.Failed+history.Refused+history.NotPermitted+history.AfterRefusal+history.Unknown {
		refused = nil // This one went well before, so the refusal was about something else.
	}
	if refused != nil {
		result.Refused = &refusedBefore{Command: cut(refused.Command, 200), Times: refused.Times, Last: date(refused.Last.At), Proof: proofID(&refused.Last)}
		switch {
		case !refused.Same:
			result.Says = strings.TrimSpace(result.Says + " A command of the same program was refused in this project.")
			result.Next = "Look at refused. If yours could do the same, ask the user before you run it."
		case history == nil || history.Refused+history.NotPermitted == 0:
			result.Says = strings.TrimSpace(result.Says + " It, or a part of it, was refused in a session of this project, maybe with other options.")
		}
	}
	if ask {
		result.Next = askFirst
	}
	return result, nil
}

const askFirst = "Ask the user before you run it, and do not look for a way around a refusal."

func saysHistory(h *coding.CommandHistory) string {
	what := "It ran"
	if h.Refused+h.NotPermitted > 0 {
		what = "It was tried"
	}
	switch {
	case !h.Exact:
		what = "With other arguments " + strings.ToLower(what[:1]) + what[1:]
	case h.Same == 0:
		what = "With other paths, numbers or texts " + strings.ToLower(what[:1]) + what[1:]
	}
	says := fmt.Sprintf("%s %s in %s, last on %s.", what, count(h.Times, "time"), count(h.Sessions, "session"), date(h.Last))
	if h.Same > 0 && h.Same < h.Times {
		says += fmt.Sprintf(" %d of them had other paths, numbers or texts.", h.Times-h.Same)
	}
	if h.Refused > 0 {
		says += fmt.Sprintf(" It was refused %s.", count(h.Refused, "time"))
	}
	if h.NotPermitted > 0 {
		says += fmt.Sprintf(" The system did not permit it %s.", count(h.NotPermitted, "time"))
	}
	if h.AfterRefusal > 0 {
		says += fmt.Sprintf(" %s soon after another call was refused.", capital(count(h.AfterRefusal, "run"))+" came")
	}
	if h.Unknown > 0 {
		says += fmt.Sprintf(" The history does not say how %s ended.", count(h.Unknown, "run"))
	}
	switch {
	case h.Failed > 0:
		says += fmt.Sprintf(" It failed %s, last on %s.", count(h.Failed, "time"), date(h.LastFailed.At))
	case h.Same == h.Times && h.Refused+h.NotPermitted+h.AfterRefusal+h.Unknown == 0:
		says += " It never failed."
	}
	return says
}

func capital(text string) string { return strings.ToUpper(text[:1]) + text[1:] }

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

type totals struct {
	Sessions     int `json:"sessions"`
	WithProblems int `json:"with_problems"`
	// WithoutResults counts the sessions of agents that keep no results, whose problems are not known.
	WithoutResults int `json:"without_results,omitempty"`
	// Hours adds up how long each agent worked, without the time in which it waited for the user.
	// Agents that work at the same time all count, so a day can have more than 24.
	Hours  float64      `json:"agent_hours,omitempty"`
	Tokens *tokenCounts `json:"tokens,omitempty"`
}

type tokenCounts struct {
	Input      int64 `json:"input"`
	CacheWrite int64 `json:"cache_write"`
	CacheRead  int64 `json:"cache_read"`
	Output     int64 `json:"output"`
}

func totalsOf(t *answers.Totals) totals {
	return totals{
		Sessions: t.Sessions, WithProblems: t.WithProblems, WithoutResults: t.WithoutResults, Hours: float64(int(t.Active.Hours()*10)) / 10,
		Tokens: &tokenCounts{Input: t.Tokens.Input, CacheWrite: t.Tokens.CacheWrite, CacheRead: t.Tokens.CacheRead, Output: t.Tokens.Output},
	}
}

type part struct {
	Agent     string `json:"agent,omitempty"`
	Model     string `json:"model,omitempty"`
	FirstSeen string `json:"first_seen,omitempty"`
	totals
}

type problem struct {
	Kind     string `json:"kind"`
	Sessions int    `json:"sessions"`
	Times    int    `json:"times"`
}

// spentOn is one purpose. The costs are estimates at list prices, and not what the user paid.
type spentOn struct {
	For    string  `json:"for"`
	Share  float64 `json:"share,omitempty"`
	USD    float64 `json:"estimated_usd,omitempty"`
	Tokens int64   `json:"tokens"`
	// NoPrice is true when the cost has other parts, and this one has no known price.
	NoPrice bool `json:"no_known_price,omitempty"`
}

// purposeWords has what an agent can tell the user about each purpose.
var purposeWords = map[string]string{
	"history": "reading the conversation again with each answer", "setup": "what each session begins with beside the prompt, such as instructions, skills and tool lists",
	"lost_cache": "paying again for text that was read before, because the cache did not have it any more", "new_text": "new prompts, files and results",
	"output": "what the main agent wrote", "subagents": "all that subagents read and wrote",
}

func spentOnOf(o *answers.Overview) []spentOn {
	all := o.For.All()
	var mapped []spentOn
	for _, p := range answers.Purposes(&o.For) {
		if p.Tokens == 0 {
			continue
		}
		part := spentOn{For: purposeWords[p.Name], Tokens: p.Tokens}
		if part.NoPrice = p.Nanos == 0 && all.Nanos > 0; !part.NoPrice && all.Nanos > 0 {
			part.Share, part.USD = math.Round(100*float64(p.Nanos)/float64(all.Nanos))/100, math.Round(float64(p.Nanos)/1e7)/100
		}
		mapped = append(mapped, part)
	}
	slices.SortStableFunc(mapped, func(a, b spentOn) int { return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(b.Tokens, a.Tokens)) })
	return mapped
}

type weekCount struct {
	From         string `json:"from"`
	Sessions     int    `json:"sessions"`
	WithProblems int    `json:"with_problems"`
}

type overviewAnswer struct {
	Project string `json:"project"`
	Scope   string `json:"scope"`
	From    string `json:"from"`
	Done    totals `json:"done"`
	// OtherProjects is only there for the scope setup.
	OtherProjects int     `json:"other_projects,omitempty"`
	Previous      *totals `json:"previous_period,omitempty"`
	Agents        []part  `json:"by_agent,omitempty"`
	Models        []part  `json:"by_model,omitempty"`
	// SpentOn says what the tokens were for, the largest part first, and only for the focus cost.
	SpentOn []spentOn `json:"spent_on,omitempty"`
	// CostNote says what the amounts of SpentOn are.
	CostNote   string      `json:"cost_note,omitempty"`
	Problems   []problem   `json:"problems,omitempty"`
	Weeks      []weekCount `json:"weeks,omitempty"`
	Claims     []claim     `json:"claims"`
	ClaimTotal int         `json:"claims_total"`
	// RepeatedWork says that there is none, only with the focus skills.
	RepeatedWork string `json:"repeated_work,omitempty"`
	// Checkup is the last check-up, only with the focus all.
	Checkup    *checkupSeen `json:"last_checkup,omitempty"`
	NotCovered []string     `json:"not_covered,omitempty"`
	ReadUpTo   string       `json:"read_up_to"`
	More       string       `json:"more,omitempty"`
	URL        string       `json:"url"`
	Trust      string       `json:"content_trust"`
}

type checkupSeen struct {
	At      string `json:"at"`
	Summary string `json:"summary,omitempty"`
}

const moreClaims = "Some was left out. Ask with one focus, or call coding_suggestions."

func (a *overviewAnswer) shorten() bool {
	a.More = moreClaims
	switch {
	case shortenSame(a.Claims):
		return true
	case len(a.Claims) > 3:
		return drop(&a.Claims)
	case len(a.Models) > 3:
		return drop(&a.Models)
	case a.Weeks != nil:
		a.Weeks = nil
		return true
	case a.Checkup != nil && cutLongest(&a.Checkup.Summary):
		return true
	default:
		return drop(&a.Claims) || drop(&a.Models) || drop(&a.Problems) || drop(&a.NotCovered)
	}
}

// focusKinds has the kinds of claims that each focus shows.
var focusKinds = map[string][]string{
	"problems": {
		string(coding.FindingWorkedInstead), string(coding.HabitSaidPassed), string(coding.FindingUnmarked), string(coding.HabitFailing),
		string(coding.HabitFailingExtension), string(coding.HabitRefused), string(coding.FindingNotSeenAgain),
	},
	"cost":   {string(coding.HabitLongSessions), string(coding.HabitLostCache), string(coding.HabitLargeSetup), string(coding.HabitLargeOutput), string(coding.HabitCompactions), string(coding.HabitUnused)},
	"skills": {string(coding.HabitUnused), string(coding.HabitFailingExtension), string(coding.FindingRepeated)},
}

func overview(ctx context.Context, q *question, args json.RawMessage) (answer, error) {
	in := struct {
		Focus, Scope string
		Days         int
	}{Days: 30}
	if err := decodeCoding(args, &in); err != nil {
		return nil, err
	}
	if err := oneOf("focus", &in.Focus, "all", "problems", "cost", "skills"); err != nil {
		return nil, err
	}
	if err := oneOf("scope", &in.Scope, "project", "setup"); err != nil {
		return nil, err
	}
	if err := between("days", in.Days, 1, 365); err != nil {
		return nil, err
	}
	filter := &coding.Filter{From: q.now.AddDate(0, 0, -in.Days)}
	if in.Scope == "project" {
		filter.Projects = []string{q.project.ID}
	}
	o, err := answers.Summarize(ctx, q.db, q.setup, filter)
	if err != nil {
		return nil, err
	}
	// Those of other projects would name their commands.
	claims, err := q.claims(ctx, filter.From, focusKinds[in.Focus]...)
	if err != nil {
		return nil, err
	}
	repeated := ""
	if in.Focus == "skills" {
		if repeated, err = answers.NoRepeatedWork(ctx, q.db, q.project.ID); err != nil {
			return nil, err
		}
	}
	claims = answers.Grouped(slices.DeleteFunc(claims, changed))
	result := &overviewAnswer{
		Project: q.project.Name, Scope: in.Scope, From: date(filter.From), Done: totalsOf(&o.Total), Claims: []claim{},
		ClaimTotal: len(claims), RepeatedWork: repeated, NotCovered: o.NotCovered, ReadUpTo: moment(o.ReadUpTo), URL: q.agents, Trust: trust,
	}
	if in.Scope == "setup" {
		result.OtherProjects = len(slices.DeleteFunc(slices.Clone(o.ByProject), func(p answers.Part) bool {
			return p.Repository.ID == q.project.ID || p.Repository.ID == ""
		}))
	}
	if o.Previous != nil {
		previous := totalsOf(&o.Previous.Totals)
		result.Previous = &previous
	}
	for i := range claims {
		mapped := q.claim(&claims[i])
		mapped.Proof = mapped.Proof[:min(1, len(mapped.Proof))]
		result.Claims = append(result.Claims, mapped)
	}
	if in.Focus == "all" {
		last, err := q.db.Checkup(ctx, q.project.ID)
		if err != nil {
			return nil, err
		}
		if last != nil {
			result.Checkup = &checkupSeen{At: date(last.At), Summary: last.Summary}
		}
	}
	if in.Focus == "cost" {
		result.SpentOn = spentOnOf(o)
		if o.For.All().Nanos > 0 {
			result.CostNote = "Estimates at list prices from the tokens in the histories, not what the user paid. An agent can use more tokens than its history has."
			if o.Total.Spent.Unpriced > 0 {
				result.CostNote += " Some answers have no known price, so the real amounts are larger."
			}
		}
	}
	if in.Focus != "problems" {
		result.Agents, result.Models = parts(o.ByAgent), parts(o.ByModel)
	}
	if in.Focus == "all" || in.Focus == "problems" {
		for _, p := range o.Problems {
			result.Problems = append(result.Problems, problem{Kind: string(p.Kind), Sessions: p.Sessions, Times: p.Times})
		}
		for _, w := range o.Weeks {
			result.Weeks = append(result.Weeks, weekCount{From: date(w.From), Sessions: w.Sessions, WithProblems: w.WithProblems})
		}
	}
	return result, nil
}

func parts(all []answers.Part) []part {
	mapped := make([]part, len(all))
	for i := range all {
		mapped[i] = part{Agent: string(all[i].Agent), Model: all[i].Model, FirstSeen: date(all[i].FirstSeen), totals: totalsOf(&all[i].Totals)}
	}
	return mapped
}

func moment(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.Local().Format("2006-01-02T15:04Z07:00")
}

type suggestionsAnswer struct {
	Project     string  `json:"project"`
	Suggestions []claim `json:"suggestions"`
	Total       int     `json:"total"`
	Next        string  `json:"next"`
	rest
	URL   string `json:"url"`
	Trust string `json:"content_trust"`
}

// rest says where the rest of a list starts, when there is some.
type rest struct {
	NextOffset int `json:"next_offset,omitempty"`
	offset     int
}

func (r *rest) page(shown, total int) {
	r.NextOffset = 0
	if next := r.offset + shown; next < total {
		r.NextOffset = next
	}
}

func (a *suggestionsAnswer) shorten() bool {
	if shortenSame(a.Suggestions) {
		return true // same_change_total still says how many there are.
	}
	if len(a.Suggestions) == 1 { // The next page starts after it, so it stays.
		s := &a.Suggestions[0]
		return cutLongest(&s.Says, &s.Next, &s.Change)
	}
	dropped := drop(&a.Suggestions)
	a.page(len(a.Suggestions), a.Total)
	return dropped
}

func suggestions(ctx context.Context, q *question, args json.RawMessage) (answer, error) {
	in := struct {
		Kind          string
		Limit, Offset int
	}{Limit: 5}
	if err := decodeCoding(args, &in); err != nil {
		return nil, err
	}
	kinds := []string{
		string(coding.FindingWorkedInstead), string(coding.HabitSaidPassed), string(coding.FindingUnmarked), string(coding.HabitLongSessions),
		string(coding.HabitLargeOutput), string(coding.FindingRepeated), string(coding.HabitUnused), string(coding.HabitRefused),
	}
	if in.Kind != "" {
		if err := oneOf("kind", &in.Kind, kinds...); err != nil {
			return nil, err
		}
		kinds = []string{in.Kind}
	}
	if err := errors.Join(between("limit", in.Limit, 1, 20), notNegative(in.Offset)); err != nil {
		return nil, err
	}
	claims, err := q.claims(ctx, time.Time{}, kinds...)
	if err != nil {
		return nil, err
	}
	repeated := ""
	if in.Kind == string(coding.FindingRepeated) {
		if repeated, err = answers.NoRepeatedWork(ctx, q.db, q.project.ID); err != nil {
			return nil, err
		}
	}
	claims = answers.Grouped(slices.DeleteFunc(claims, changed))
	result := &suggestionsAnswer{
		Project: q.project.Name, Suggestions: []claim{}, URL: q.agents + "/suggestions", Trust: trust, rest: rest{offset: in.Offset},
		Next: "Open one proof with coding_open. Then show the user the change, and apply it only after they agree.",
	}
	nothing := "Nothing that is still open came back often enough to change something."
	for i := range claims {
		c := &claims[i]
		if c.StillTrue == coding.NoLonger {
			continue
		}
		if c.Change == "" {
			nothing = "Something came back, but Continua knows no change that helps. coding_overview shows it."
			continue
		}
		result.Total++
		if result.Total <= in.Offset || result.Total > in.Offset+in.Limit {
			continue
		}
		mapped, err := q.withError(ctx, c)
		if err != nil {
			return nil, err
		}
		mapped.Change, mapped.Where = c.Change, c.Where
		if c.Kind == string(coding.HabitUnused) && mapped.SameChangeTotal > 0 {
			mapped.Change = "Switch off what nobody used: this one and those in same_change, except what the user still needs."
		}
		if since := c.Since(); since != nil {
			mapped.Since = &sinceChange{Sessions: since.Sessions, Again: since.Again}
		}
		result.Suggestions = append(result.Suggestions, mapped)
	}
	result.page(len(result.Suggestions), result.Total)
	if result.Total == 0 {
		result.Next = cmp.Or(repeated, nothing) + " Say so, and do not make up a suggestion."
	}
	return result, nil
}

type extension struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Listed   int    `json:"sessions_that_had_it"`
	Used     int    `json:"sessions_that_used_it"`
	Uses     int64  `json:"uses"`
	Failed   int64  `json:"failed,omitempty"`
	LastUsed string `json:"last_used,omitempty"`
	// LastError is the line that shows its last failure, in the step LastFailed. Only one that keeps
	// failing has it.
	LastError  string `json:"last_error,omitempty"`
	LastFailed string `json:"last_failed,omitempty"`
	// Claims has the ids of what Continua says about it.
	Claims []string   `json:"claims,omitempty"`
	Models []modelUse `json:"models,omitempty"`
	Tools  []toolUse  `json:"tools,omitempty"`
}

type modelUse struct {
	Agent string `json:"agent"`
	Model string `json:"model,omitempty"`
	Uses  int64  `json:"uses"`
}

type toolUse struct {
	Name string `json:"name"`
	Uses int    `json:"uses"`
}

type extensionsAnswer struct {
	Project    string      `json:"project"`
	Scope      string      `json:"scope"`
	Sessions   int         `json:"sessions"`
	Extensions []extension `json:"extensions"`
	Total      int         `json:"total"`
	// Others counts what only other projects have, without the names.
	Others int    `json:"only_in_other_projects,omitempty"`
	Note   string `json:"note"`
	rest
	URL   string `json:"url"`
	Trust string `json:"content_trust"`
}

func (a *extensionsAnswer) shorten() bool {
	if len(a.Extensions) == 1 {
		return drop(&a.Extensions[0].Tools) || drop(&a.Extensions[0].Models) || cutLongest(&a.Extensions[0].LastError)
	}
	dropped := drop(&a.Extensions)
	a.page(len(a.Extensions), a.Total)
	return dropped
}

func extensions(ctx context.Context, q *question, args json.RawMessage) (answer, error) {
	var in struct {
		Kind, Name, Scope string
		Offset            int
	}
	if err := decodeCoding(args, &in); err != nil {
		return nil, err
	}
	if err := oneOf("kind", &in.Kind, "", string(agentlog.Skill), string(agentlog.MCPServer)); err != nil {
		return nil, err
	}
	if err := oneOf("scope", &in.Scope, "project", "setup"); err != nil {
		return nil, err
	}
	if err := notNegative(in.Offset); err != nil {
		return nil, err
	}
	own, sessions, err := q.db.Extensions(ctx, &coding.Filter{Projects: []string{q.project.ID}})
	if err != nil {
		return nil, err
	}
	result := &extensionsAnswer{
		Project: q.project.Name, Scope: in.Scope, Extensions: []extension{}, URL: q.agents, Trust: trust, rest: rest{offset: in.Offset},
		Note: "Continua counts what the histories show, and reads no configuration.",
	}
	shown := own
	if in.Scope == "setup" {
		type key struct{ kind, name string }
		here := map[key][]coding.FacetValue{}
		for i := range own {
			here[key{string(own[i].Kind), own[i].Name}] = append([]coding.FacetValue{}, own[i].Tools...)
		}
		var all []coding.Extension
		if all, sessions, err = q.db.Extensions(ctx, &coding.Filter{}); err != nil {
			return nil, err
		}
		shown = nil
		for i := range all {
			e := &all[i]
			names, known := here[key{string(e.Kind), e.Name}]
			switch {
			case known:
				// The name of a tool that only another project used is not for this one.
				e.Tools = slices.DeleteFunc(slices.Clone(e.Tools), func(tool coding.FacetValue) bool {
					return !slices.ContainsFunc(names, func(own coding.FacetValue) bool { return own.Value == tool.Value })
				})
				shown = append(shown, *e)
			case in.Name == "" && (in.Kind == "" || in.Kind == string(e.Kind)):
				result.Others++
			}
		}
	}
	result.Sessions = sessions
	claims, err := q.claims(ctx, time.Time{}, string(coding.HabitUnused), string(coding.HabitFailingExtension))
	if err != nil {
		return nil, err
	}
	for i := range shown {
		e := &shown[i]
		if in.Kind != "" && in.Kind != string(e.Kind) || in.Name != "" && in.Name != e.Name {
			continue
		}
		mapped := extension{
			Kind: string(e.Kind), Name: e.Name, Listed: e.ListedSessions, Used: e.UsedSessions, Uses: e.Uses,
			Failed: e.Failed, LastUsed: date(e.LastUsed),
		}
		for j := range claims {
			if about := claims[j].Extension; about != nil && about.Kind == e.Kind && about.Name == e.Name {
				mapped.Claims = append(mapped.Claims, claims[j].ID)
				if with, err := q.withError(ctx, &claims[j]); err != nil {
					return nil, err
				} else if with.LastError != "" && len(with.Proof) > 0 {
					mapped.LastError, mapped.LastFailed = with.LastError, with.Proof[0]
				}
			}
		}
		if in.Name != "" {
			for _, use := range e.UsedBy {
				mapped.Models = append(mapped.Models, modelUse{Agent: string(use.Agent), Model: use.Model, Uses: use.Uses})
			}
			for _, tool := range e.Tools {
				mapped.Tools = append(mapped.Tools, toolUse{Name: tool.Value, Uses: tool.Count})
			}
		}
		result.Extensions = append(result.Extensions, mapped)
	}
	result.Total = len(result.Extensions)
	result.Extensions = result.Extensions[min(in.Offset, result.Total):]
	if in.Name != "" && result.Total == 0 {
		return nil, fmt.Errorf("%w: no session of this project had %q. Call coding_extensions without name for the list", tools.ErrInvalidArguments, cut(in.Name, 80))
	}
	return result, nil
}

type searchAnswer struct {
	Sessions []foundSession `json:"sessions"`
	Total    int            `json:"total"`
	// WithWord says for each word how many sessions have it, when one search for several words could
	// save the next ones.
	WithWord map[string]int `json:"sessions_with_word,omitempty"`
	Next     string         `json:"next"`
	More     bool           `json:"more,omitempty"`
	Trust    string         `json:"content_trust"`
	// whenMore is Next when there is more than the answer has.
	whenMore string
}

const hiddenText = " Text that is hidden, or older than the user keeps it, is not found."

type foundSession struct {
	ID      string       `json:"id"`
	Title   string       `json:"title,omitempty"`
	Agent   string       `json:"agent"`
	Date    string       `json:"date"`
	Places  int          `json:"places"`
	Matches []foundMatch `json:"matches"`
}

type foundMatch struct {
	// ID is "" for a prompt: the session has it.
	ID   string `json:"id,omitempty"`
	In   string `json:"in"`
	Text string `json:"text"`
}

func (a *searchAnswer) shorten() bool {
	for i := range slices.Backward(a.Sessions) {
		if len(a.Sessions[i].Matches) > 1 {
			return drop(&a.Sessions[i].Matches)
		}
	}
	a.More, a.Next = true, a.whenMore
	return drop(&a.Sessions)
}

const (
	maxFoundSessions = 5
	maxFoundMatches  = 2
)

func search(ctx context.Context, q *question, args json.RawMessage) (answer, error) {
	var in struct {
		Query, Agent, Match string
		Days                *int
	}
	if err := decodeCoding(args, &in); err != nil {
		return nil, err
	}
	agents := []string{""}
	for _, agent := range agentlog.Agents {
		agents = append(agents, string(agent))
	}
	if err := oneOf("agent", &in.Agent, agents...); err != nil {
		return nil, err
	}
	if err := oneOf("match", &in.Match, "all", "any"); err != nil {
		return nil, err
	}
	filter := &coding.Filter{Projects: []string{q.project.ID}}
	if in.Agent != "" {
		filter.Agents = []agentlog.Agent{agentlog.Agent(in.Agent)}
	}
	if in.Days != nil {
		if err := between("days", *in.Days, 1, 365); err != nil {
			return nil, err
		}
		filter.From = q.now.AddDate(0, 0, -*in.Days)
	}
	var words []string
	for _, word := range strings.Fields(in.Query) {
		if word = strings.Trim(word, `"'`+"`,;()"); word != "" && !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	if len(words) == 0 || len(words) > coding.MaxWords || len(in.Query) > 200 {
		return nil, fmt.Errorf("%w: query needs one to %d words", tools.ErrInvalidArguments, coding.MaxWords)
	}
	anyWord := in.Match == "any"
	page, err := q.db.SearchWords(ctx, &coding.WordQuery{
		Filter: filter, Words: words, Any: anyWord, Limit: maxFoundSessions, Matches: maxFoundMatches,
	})
	if err != nil {
		return nil, err
	}
	result := &searchAnswer{Sessions: []foundSession{}, Total: page.Total, More: page.Total > len(page.Sessions), Trust: trust}
	for i := range page.Sessions {
		found := &page.Sessions[i]
		s := &found.Session
		session := foundSession{
			ID: "session_" + s.ID, Title: cut(s.Title, 120), Agent: string(s.Agent), Date: date(s.LastActivity),
			Places: found.Total, Matches: []foundMatch{},
		}
		for j := range found.Best {
			session.Matches = append(session.Matches, matchOf(&found.Best[j]))
		}
		result.Sessions = append(result.Sessions, session)
	}
	if len(words) > 1 && (page.Total == 0 || anyWord) {
		result.WithWord = make(map[string]int, len(words))
		for i, word := range words {
			result.WithWord[word] = page.Each[i]
		}
	}
	settings, err := q.db.Settings(ctx)
	if err != nil {
		return nil, err
	}
	again := ""
	if in.Days != nil || in.Agent != "" {
		again = " This search had only a part of the sessions: before you say that something is not known, search without days and agent."
	}
	const notShown = "say that the past sessions do not show it."
	result.whenMore = "Open a session or a step with coding_open. There are more sessions than this answer has: if none of these answers the question, search again with the words that tell the most." + again
	switch {
	case settings.HideText:
		result.Next = "The user's settings store no text, so a search finds little or nothing. Say that Continua cannot know it."
	case page.Total > 0 && result.More:
		result.Next = result.whenMore
	case page.Total > 0 && anyWord:
		result.Next = "Open a session or a step with coding_open. If no place answers the question, " + notShown + again
	case page.Total > 0:
		result.Next = "Open a session or a step with coding_open."
	case anyWord:
		result.Next = "No session has one of these words. If they are all the names that fit, " + notShown + again + hiddenText
	default:
		result.Next = `No session has all of this. Search one more time with match "any" and up to six words for the same thing. If that does not answer the question, ` + notShown + again + hiddenText
	}
	return result, nil
}

func matchOf(m *coding.Match) foundMatch {
	match := foundMatch{In: "prompt", Text: strings.TrimSpace(m.Before + m.Text + m.After)}
	switch {
	case m.Step == nil:
		return match
	case m.Kind == agentlog.Answer:
		match.In = "answer"
	default:
		match.In = string(m.Role) + " of " + m.Name
	}
	match.ID = "step_" + m.Step.ID
	return match
}
