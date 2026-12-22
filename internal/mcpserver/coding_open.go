package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/tools"
)

const (
	summaryLimit = 4096
	// window is how many characters of a text one page has.
	window = 4000
	// A page has this many cases, or steps.
	casesPerPage, stepsPerPage = 10, 30
	// summaryParts is how many requests, problems and cases a summary has.
	summaryParts = 8
)

// opened is the start of what coding_open answers.
type opened struct {
	ID string `json:"id"`
	// NextOffset is there when there is more, for a call with detail full.
	NextOffset *int   `json:"next_offset,omitempty"`
	URL        string `json:"url,omitempty"`
	Trust      string `json:"content_trust"`
}

func (q *question) open(id, path string) opened {
	return opened{ID: id, URL: q.agents + path, Trust: trust}
}

// page says where the next page starts, when there is one.
func (o *opened) page(offset, shown, total int) {
	o.NextOffset = nil
	if next := offset + shown; next < total {
		o.NextOffset = &next
	}
}

type opening struct {
	ID, Detail string
	Offset     int
}

func (o *opening) full() bool { return o.Detail == "full" }

func open(ctx context.Context, q *question, args json.RawMessage) (answer, error) {
	var in opening
	if err := decodeCoding(args, &in); err != nil {
		return nil, err
	}
	if err := oneOf("detail", &in.Detail, "summary", "full"); err != nil {
		return nil, err
	}
	if err := notNegative(in.Offset); err != nil {
		return nil, err
	}
	if !in.full() {
		q.limit, in.Offset = summaryLimit, 0
	}
	kind, id, _ := strings.Cut(in.ID, "_")
	switch kind {
	case "claim":
		return q.openClaim(ctx, &in)
	case "session":
		return q.openSession(ctx, &in, id)
	case "request":
		return q.openRequest(ctx, &in, id)
	case "step":
		return q.openStep(ctx, &in, id)
	default:
		return nil, fmt.Errorf("%w: id must start with claim_, session_, request_ or step_", tools.ErrInvalidArguments)
	}
}

// owns fails with ErrNotFound for a session of another project.
func (q *question) owns(ctx context.Context, session string) (*coding.SessionDetail, error) {
	detail, err := q.db.Session(ctx, session)
	if err != nil {
		return nil, err
	}
	if detail.Session.Repository.ID != q.project.ID {
		return nil, coding.ErrNotFound
	}
	return detail, nil
}

type claimAnswer struct {
	opened
	Claim claim `json:"claim"`
	// SameIDs has the ids of all claims with the same change when same_change has no room for them.
	SameIDs []string   `json:"same_change_ids,omitempty"`
	Cases   []caseSeen `json:"cases"`
	Total   int        `json:"cases_total"`
	// Elsewhere is how many cases of this page are in other projects.
	Elsewhere int `json:"in_other_projects,omitempty"`
	offset    int
	// sameIDs is SameIDs for the case that same_change gets shorter.
	sameIDs []string
}

// maxSameIDs bounds the list of ids, which nothing shortens.
const maxSameIDs = 100

type caseSeen struct {
	// place is its place in all cases.
	place   int
	ID      string `json:"id"`
	At      string `json:"at"`
	Session string `json:"session,omitempty"`
	Command string `json:"command,omitempty"`
	// Said is the sentence of the agent, for a claim about what it said.
	Said        string `json:"said,omitempty"`
	Evidence    string `json:"evidence,omitempty"`
	AfterChange bool   `json:"after_change,omitempty"`
}

func (a *claimAnswer) shorten() bool {
	if len(a.Claim.SameChange) > 1 { // The cases are what the call asked for.
		a.SameIDs = a.sameIDs
		return drop(&a.Claim.SameChange)
	}
	if len(a.Cases) == 0 {
		return cutLongest(&a.Claim.Says, &a.Claim.Next, &a.Claim.Change)
	}
	last := &a.Cases[len(a.Cases)-1]
	if len(a.Cases) == 1 {
		return cutLongest(&last.Session, &last.Command, &last.Said, &last.Evidence, &a.Claim.Says, &a.Claim.Next, &a.Claim.Change)
	}
	// The next page starts with the case that this one has no room for.
	a.Elsewhere = last.place - a.offset - len(a.Cases) + 1
	a.page(a.offset, last.place-a.offset, a.Total)
	return drop(&a.Cases)
}

func (q *question) openClaim(ctx context.Context, in *opening) (answer, error) {
	claims, err := q.claims(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	c, err := answers.Pick(claims, in.ID)
	if err != nil {
		return nil, err
	}
	limit := summaryParts
	if in.full() {
		limit = casesPerPage
	}
	cases, total, err := c.Cases(ctx, q.db, limit, in.Offset)
	if err != nil {
		return nil, err
	}
	result := &claimAnswer{opened: q.open(in.ID, ""), Claim: q.claim(c), Cases: []caseSeen{}, Total: total, offset: in.Offset}
	result.Claim.Change, result.Claim.Where = c.Change, c.Where
	if in.full() {
		for i := range c.SameChange[:min(maxSameIDs, len(c.SameChange))] {
			result.sameIDs = append(result.sameIDs, c.SameChange[i].ID)
		}
		if len(c.SameChange) > maxSameChange {
			result.SameIDs = result.sameIDs
		}
	}
	if c.FindingID != "" {
		result.URL += "/suggestions/" + c.FindingID
	}
	for i := range cases {
		seen := &cases[i]
		if seen.Project != q.project.ID {
			result.Elsewhere++
			continue
		}
		proof := coding.Proof{Step: seen.Step}
		mapped := caseSeen{
			place: in.Offset + i, ID: proofID(&proof), At: moment(seen.At), Session: cut(seen.SessionTitle, 80), Command: cut(seen.Command, 300),
			Evidence: cut(seen.Evidence, 200), AfterChange: seen.AfterChange,
		}
		if seen.Said != "" {
			mapped.Command, mapped.Said = "", mapped.Command
		}
		result.Cases = append(result.Cases, mapped)
	}
	result.page(in.Offset, len(cases), total)
	return result, nil
}

type sessionAnswer struct {
	opened
	Title    string        `json:"title,omitempty"`
	Agent    string        `json:"agent"`
	Models   []string      `json:"models,omitempty"`
	Started  string        `json:"started"`
	Ended    string        `json:"last_activity"`
	Tokens   *tokenCounts  `json:"tokens,omitempty"`
	Requests []requestSeen `json:"requests,omitempty"`
	Problems []stepSeen    `json:"problems,omitempty"`
	// RequestTotal and ProblemTotal count also what is left out.
	RequestTotal int        `json:"requests_total,omitempty"`
	ProblemTotal int        `json:"problems_total,omitempty"`
	Steps        []stepSeen `json:"steps,omitempty"`
	// StepTotal has the steps of the main agent, or of the subagent that is open.
	StepTotal int            `json:"steps_total"`
	Subagents []subagentSeen `json:"subagents,omitempty"`
	// SubagentTotal counts also what is left out.
	SubagentTotal int `json:"subagents_total,omitempty"`
	offset        int
}

type subagentSeen struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Steps int64  `json:"steps"`
}

type requestSeen struct {
	ID     string `json:"id"`
	Prompt string `json:"prompt,omitempty"`
	Steps  int64  `json:"steps"`
}

type stepSeen struct {
	ID string `json:"id"`
	// Request is only there for the first step of a request on a page.
	Request string `json:"request,omitempty"`
	Name    string `json:"name,omitempty"`
	Title   string `json:"title,omitempty"`
	// Mark is how it ended: ok, failed, denied and so on.
	Mark    string `json:"mark,omitempty"`
	Problem string `json:"problem,omitempty"`
	seq     int64
}

func (a *sessionAnswer) shorten() bool {
	if drop(&a.Steps) {
		a.page(a.offset, len(a.Steps), a.StepTotal)
		return true
	}
	return drop(&a.Requests) || drop(&a.Problems) || drop(&a.Subagents)
}

func (q *question) openSession(ctx context.Context, in *opening, id string) (answer, error) {
	id, subagent, _ := strings.Cut(id, "/")
	detail, err := q.owns(ctx, id)
	if err != nil {
		return nil, err
	}
	s := &detail.Session
	result := &sessionAnswer{
		opened: q.open(in.ID, "/sessions/"+id), Title: cut(s.Title, 200), Agent: string(s.Agent), Models: s.Models,
		Started: moment(s.StartedAt), Ended: moment(s.LastActivity),
		Tokens: &tokenCounts{Input: s.Tokens.Input, CacheWrite: s.Tokens.CacheWrite, CacheRead: s.Tokens.CacheRead, Output: s.Tokens.Output},
		offset: in.Offset,
	}
	page, err := q.db.Steps(ctx, &coding.StepQuery{SessionID: id, SubagentID: subagent, After: int64(in.Offset), Limit: stepsPerPage})
	if errors.Is(err, coding.ErrNotFound) && len(detail.Subagents) > 0 && subagent == "" {
		page, err = &coding.StepPage{}, nil // Only the histories of its subagents are there.
	}
	if err != nil {
		return nil, err
	}
	result.StepTotal = int(page.Total)
	if in.full() || subagent != "" {
		result.Steps = stepsSeen(page.Steps)
		result.page(in.Offset, len(page.Steps), result.StepTotal)
		return result, nil
	}
	result.RequestTotal, result.ProblemTotal, result.SubagentTotal = len(detail.Requests), detail.ProblemTotal, len(detail.Subagents)
	for i := range detail.Subagents[:min(summaryParts, len(detail.Subagents))] {
		a := &detail.Subagents[i]
		result.Subagents = append(result.Subagents, subagentSeen{ID: in.ID + "/" + a.ID, Name: cut(a.Name, 60), Steps: a.Steps})
	}
	for i := range detail.Requests[:min(summaryParts, len(detail.Requests))] {
		r := &detail.Requests[i]
		result.Requests = append(result.Requests, requestSeen{ID: "request_" + r.ID, Prompt: cut(r.Prompt, 160), Steps: r.Steps})
	}
	for i := range detail.Problems[:min(summaryParts, len(detail.Problems))] {
		p := &detail.Problems[i]
		result.Problems = append(result.Problems, stepSeen{ID: "step_" + p.Step.ID, Title: cut(p.Title, 160), Problem: string(p.Problem)})
	}
	return result, nil
}

func stepsSeen(steps []coding.Step) []stepSeen {
	seen := make([]stepSeen, len(steps))
	for i := range steps {
		s := &steps[i]
		seen[i] = stepSeen{ID: "step_" + s.Ref.ID, Name: s.Name, Title: cut(s.Title, 120), Mark: string(s.Mark), Problem: string(s.Problem), seq: s.Ref.Seq}
		if s.RequestID != "" && (i == 0 || s.RequestID != steps[i-1].RequestID) {
			seen[i].Request = "request_" + s.RequestID
		}
	}
	return seen
}

type requestAnswer struct {
	opened
	Session    string     `json:"session"`
	Prompt     string     `json:"prompt,omitempty"`
	TextState  string     `json:"text_state"`
	Characters int        `json:"characters"`
	Steps      []stepSeen `json:"steps,omitempty"`
	StepTotal  int        `json:"steps_total"`
	// More opens the steps after these. It goes on with those of the next request.
	More   *moreSteps `json:"more_steps,omitempty"`
	place  string
	offset int
}

// moreSteps has the arguments of the next call.
type moreSteps struct {
	ID     string `json:"id"`
	Detail string `json:"detail"`
	Offset int64  `json:"offset"`
}

// follow says where the steps go on, when the answer does not have all of them.
func (a *requestAnswer) follow() {
	if a.More = nil; len(a.Steps) > 0 && len(a.Steps) < a.StepTotal {
		a.More = &moreSteps{ID: a.place, Detail: "full", Offset: a.Steps[len(a.Steps)-1].seq}
	}
}

func (a *requestAnswer) shorten() bool {
	if len(a.Steps) > 1 {
		a.Steps = a.Steps[:len(a.Steps)-1]
		a.follow()
		return true
	}
	return lessText(&a.Prompt, &a.opened, a.offset, a.Characters)
}

func (q *question) openRequest(ctx context.Context, in *opening, id string) (answer, error) {
	session, subagent, err := q.db.Whose(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := q.owns(ctx, session); err != nil {
		return nil, err
	}
	text, err := q.db.RequestText(ctx, id)
	if err != nil {
		return nil, err
	}
	steps, err := q.db.Steps(ctx, &coding.StepQuery{SessionID: session, SubagentID: subagent, RequestID: id, Limit: stepsPerPage})
	if err != nil {
		return nil, err
	}
	result := &requestAnswer{
		opened: q.open(in.ID, "/sessions/"+session), Session: "session_" + session, TextState: text.State, StepTotal: int(steps.Total),
		place: "session_" + session, offset: in.Offset,
	}
	if subagent != "" {
		result.place += "/" + subagent
	}
	result.Prompt, result.Characters = result.window(text.Text, in)
	if !in.full() {
		result.Steps = stepsSeen(steps.Steps)
		result.follow()
	}
	return result, nil
}

type stepAnswer struct {
	opened
	Session   string  `json:"session"`
	Request   string  `json:"request,omitempty"`
	Name      string  `json:"name"`
	Title     string  `json:"title,omitempty"`
	At        string  `json:"at"`
	Seconds   float64 `json:"seconds,omitempty"`
	Mark      string  `json:"mark,omitempty"`
	Problem   string  `json:"problem,omitempty"`
	Check     string  `json:"check,omitempty"`
	Evidence  string  `json:"evidence,omitempty"`
	TextState string  `json:"text_state"`
	// Text has the input and then the output.
	Text       string `json:"text,omitempty"`
	Characters int    `json:"characters"`
	offset     int
	summary    bool
}

func (a *stepAnswer) shorten() bool {
	if !a.summary {
		return lessText(&a.Text, &a.opened, a.offset, a.Characters)
	}
	size := utf8.RuneCountInString(a.Text)
	a.Text, a.NextOffset = cut(a.Text, max(1, size-size/8)), new(int)
	return size > 100
}

func (q *question) openStep(ctx context.Context, in *opening, id string) (answer, error) {
	step, err := q.db.Step(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := q.owns(ctx, step.Ref.SessionID); err != nil {
		return nil, err
	}
	input, output, err := q.db.StepText(ctx, id)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("/sessions/%s?step=%d", step.Ref.SessionID, step.Ref.Seq)
	if step.Ref.SubagentID != "" {
		url += "&subagent=" + step.Ref.SubagentID
	}
	result := &stepAnswer{
		opened: q.open(in.ID, url), Session: "session_" + step.Ref.SessionID, Name: step.Name, Title: cut(step.Title, 200),
		At: moment(step.StartedAt), Mark: string(step.Mark), Problem: string(step.Problem), TextState: output.State, offset: in.Offset,
	}
	if step.RequestID != "" {
		result.Request = "request_" + step.RequestID
	}
	if step.EndedAt != nil {
		result.Seconds = step.EndedAt.Sub(step.StartedAt).Round(100 * time.Millisecond).Seconds()
	}
	if step.Check != nil {
		result.Check, result.Evidence = strings.TrimSpace(step.Check.Tool+" "+step.Check.Verdict), cut(step.Check.Evidence, 200)
	}
	if input.State != "none" && output.State == "none" {
		result.TextState = input.State
	}
	var text strings.Builder
	if input.Text != "" {
		text.WriteString("INPUT\n" + input.Text + "\n")
	}
	if output.Text != "" {
		text.WriteString("OUTPUT\n" + output.Text)
	}
	result.Text, result.Characters = result.window(text.String(), in)
	if !in.full() && result.NextOffset != nil {
		// The end of an output says more than its start, and the full text starts at 0.
		result.summary, result.NextOffset = true, new(int)
		result.Text = "INPUT\n" + cut(input.Text, window/8) + "\nOUTPUT\n" + lastOf(output.Text, window/4)
	}
	return result, nil
}

func lastOf(text string, most int) string {
	runes := []rune(text)
	if len(runes) <= most {
		return text
	}
	return "…" + string(runes[len(runes)-most+1:])
}

// window returns the part of a text that a page has, and how many characters all of it has. A
// summary has the first ones.
func (o *opened) window(text string, in *opening) (part string, characters int) {
	runes := []rune(text)
	size := window
	if !in.full() {
		size = window / 4
	}
	first := min(in.Offset, len(runes))
	last := min(first+size, len(runes))
	o.page(first, last-first, len(runes))
	return string(runes[first:last]), len(runes)
}

// lessText takes the last part of a window away: in JSON, a character can need six bytes.
func lessText(text *string, o *opened, offset, characters int) bool {
	size := utf8.RuneCountInString(*text)
	if size <= 100 {
		return false
	}
	size -= size / 8
	*text = string([]rune(*text)[:size])
	o.page(offset, size, characters)
	return true
}
