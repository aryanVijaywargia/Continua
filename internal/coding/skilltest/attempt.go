package skilltest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/price"
)

// Expect is what must be true in a run for its result to count.
type Expect struct {
	// Skill is "" in the test of a change that is no skill.
	Skill string
	// With is true on the side that has the skill or the change.
	With bool
	// Model is the one that was asked for. A program between Claude Code and the maker can give another one.
	Model string
	// Lines are lines that only the skill or the change has. When one comes up on the side without it, the run saw it
	// all the same.
	Lines []string
}

// End is how a run ended.
type End string

// The ways a run ends. All of them are results: a task that takes too long is not done.
const (
	EndDone    End = "done"
	EndTurns   End = "turns"
	EndDollars End = "dollars"
	EndTime    End = "time"
	// EndLooked is for a run that was only to show whether the agent opens the skill, and did.
	EndLooked End = "looked"
)

// Broken is why a run says nothing about the skill. It is run again, and never counted as a failure.
type Broken string

// The reasons.
const (
	// NoResult: the output stops in the middle.
	NoResult Broken = "no_result"
	// Failed: Claude Code can't work now, such as at a limit of the plan or without a sign-in. This is the same for
	// both sides, so it is no lost run.
	Failed Broken = "failed"
	// Stopped: the run ended with another error. When one side has more of them, that says something.
	Stopped Broken = "stopped"
	// NotLocked: it ran in another permission mode, with an MCP server or without the sandbox.
	NotLocked Broken = "not_locked"
	// Refused: Claude Code let none of the commands of the agent run, though they are in the sandbox. So the
	// lock was in the way of the task, not the skill.
	Refused Broken = "refused"
	// SawSecret: a key or a token of the person was in the output. It is not in the files, but the lock does
	// not hold what it says, so the test must stop.
	SawSecret Broken = "saw_secret"
	// OtherModel: another model than the one of the test did the work.
	OtherModel Broken = "other_model"
	// NotListed: the agent did not know the skill on the side that has it.
	NotListed Broken = "not_listed"
	// Leaked: the agent knew the skill on the side without it.
	Leaked Broken = "leaked"
)

// Tokens are those of a whole run.
type Tokens struct{ Input, CacheRead, CacheWrite, Output int64 }

// Attempt is what a run did.
type Attempt struct {
	End    End
	Broken Broken
	// Why has the words of Claude Code when it failed.
	Why string
	// Version is that of Claude Code, and Models are those that answered the main agent.
	Version string
	Models  []string
	// Opened is true when the agent, or one that it started, read the skill.
	Opened bool
	// Others are the other skills that it opened, with the tool for skills or by reading the file.
	Others []string
	Turns  int
	// Refused is how many calls the lock did not allow. A skill that needs more than the lock gives, such as the
	// internet, has many of them.
	Refused int
	Tokens  Tokens
	// Dollars is what an API key would pay, by Claude Code's own list. On a plan nobody pays it.
	Dollars float64
	// Work is Dollars as if the start of the run was in the cache: what it reads before its first word. Whether it is
	// there depends on the runs before, not on the skill. 0 is not known.
	Work   float64
	Answer string
	Took   time.Duration
	// Calls are the calls of all tools that came back, in the order in which they began.
	Calls []*Call
	// Limit says which limit of the plan is reached or near. "" is none.
	Limit string
	// KnowsLimit is true when the API said how much of the plan is used. A program between Claude Code and the API can
	// leave that out, and then an empty Limit does not mean that there is room.
	KnowsLimit bool

	broken []Broken
	// isAtLimit is true when Limit is reached, and not only near.
	isAtLimit bool
	// costsMoney is true when the run used more than the plan has.
	costsMoney bool
	// isWaiting is true while Claude Code asks the API again after an error of it.
	isWaiting bool
}

// Call is one call of a tool.
type Call struct {
	Tool string
	// Line is the command of the shell, and File the file that another tool was for.
	Line, File string
	// Output is what the agent got.
	Output string
	Failed bool

	id     string
	isBack bool
}

type event struct {
	Type       string          `json:"type"`
	Subtype    string          `json:"subtype"`
	Parent     string          `json:"parent_tool_use_id"`
	Version    string          `json:"claude_code_version"`
	Mode       string          `json:"permissionMode"`
	Sandbox    *bool           `json:"sandbox_enabled"`
	Tools      []string        `json:"tools"`
	Commands   []string        `json:"slash_commands"`
	Skills     []string        `json:"skills"`
	MCPServers json.RawMessage `json:"mcp_servers"`
	IsError    bool            `json:"is_error"`
	Result     string          `json:"result"`
	Turns      int             `json:"num_turns"`
	Dollars    float64         `json:"total_cost_usd"`
	Denials    []struct {
		Tool string `json:"tool_name"`
	} `json:"permission_denials"`
	// Status is the answer of the API for a try that did not work.
	Status int `json:"error_status"`
	// Plan is what the API says about the limits of the plan.
	Plan struct {
		Status    string `json:"status"`
		Kind      string `json:"rateLimitType"`
		ResetsAt  int64  `json:"resetsAt"`
		IsOverage bool   `json:"isUsingOverage"`
		// Used is the part that is used, from 0 to 1, and Windows has the same for each limit.
		Used    *float64 `json:"utilization"`
		Windows map[string]struct {
			Used float64 `json:"utilization"`
		} `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
	Message struct {
		Model   string          `json:"model"`
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			Input      int64 `json:"input_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
			Output     int64 `json:"output_tokens"`
			Written    struct {
				Long int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
	ModelUsage map[string]struct {
		Input      int64 `json:"inputTokens"`
		CacheRead  int64 `json:"cacheReadInputTokens"`
		CacheWrite int64 `json:"cacheCreationInputTokens"`
		Output     int64 `json:"outputTokens"`
	} `json:"modelUsage"`
}

type block struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	ToolUse string          `json:"tool_use_id"`
	IsError bool            `json:"is_error"`
	Content json.RawMessage `json:"content"`
}

// reading is an attempt while its output is read.
type reading struct {
	*Attempt
	expect *Expect
	// asked are the calls that would open the skill, until their result says if they did, and askedOther has the names
	// of other skills in the same way.
	asked      map[string]bool
	askedOther map[string]string
	// begun are the conversations with a first answer: "" for the main one, and one for each subagent. cold is what
	// they paid more than for a start from the cache, or below 0 when a price is not known.
	begun map[string]bool
	cold  float64
	// counted are the answers whose tokens are in the sum.
	counted map[string]bool
	// commands are the calls of the shell, and unapproved those that Claude Code wanted to ask the person about.
	commands        map[string]bool
	ran, unapproved int
	// calls counts the tools that the agent used, without those for the skill, and hasChanged is true when it began
	// to change files.
	calls               int
	hasChanged          bool
	hasStart, hasResult bool
}

// IsPause is for a run that says nothing about the skill or the test: Claude Code could not do it.
func (b Broken) IsPause() bool { return b == Failed || b == NoResult }

// inOrder are the reasons, the one that explains the others first.
var inOrder = []Broken{NotLocked, Failed, Stopped, NoResult, Refused, OtherModel, Leaked, NotListed}

// notNow are the words of Claude Code for an error that has nothing to do with the task. tooMuch are those for a run
// that read or wrote more than fits, which a skill can be the reason of. atLimit are those for a limit of the plan.
var (
	notNow = regexp.MustCompile(`(?i)(hit your|usage|rate|session|weekly|hour|opus|sonnet|spending) limit|limit reached|limit will reset|log ?in\b|` +
		`api key|credit|billing|overloaded|authenti|authori|connect|network|api error: (401|403|429|5\d\d)\b`)
	noCredit = regexp.MustCompile(`(?i)(extra usage|usage credits)`)
	atLimit  = regexp.MustCompile(`(?i)(hit your|usage|rate|session|weekly|hour|opus|sonnet|spending) limit|limit reached|limit will reset|credit|billing|api error: 429\b`)
	tooMuch  = regexp.MustCompile(`(?i)context|compact|too (long|large)`)
)

// nearLimit is the part of a limit of the plan at which a test waits, so that some is left for the person.
const nearLimit = 0.9

// noSandbox is what a shell command gives when Claude Code can't confine it.
const noSandbox = "Sandbox is required but failed to initialize"

func newReading(expect *Expect) *reading {
	return &reading{
		Attempt: &Attempt{}, expect: expect, asked: map[string]bool{}, askedOther: map[string]string{}, begun: map[string]bool{},
		counted: map[string]bool{}, commands: map[string]bool{},
	}
}

// Read reads the output of a run, the lines of --output-format stream-json.
func Read(from io.Reader, expect *Expect) (*Attempt, error) {
	r := newReading(expect)
	lines := bufio.NewScanner(from)
	lines.Buffer(nil, 64<<20)
	for lines.Scan() {
		var e event
		if json.Unmarshal(lines.Bytes(), &e) == nil { // The last line of a stopped run can be half of one.
			r.add(&e)
		}
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("read the output of the run: %w", err)
	}
	switch {
	case !r.hasStart:
		r.broken = append(r.broken, Failed)
	case !r.hasResult:
		r.broken = append(r.broken, NoResult)
	}
	if r.unapproved > 0 && r.ran == 0 {
		r.broken = append(r.broken, Refused)
	}
	r.choose()
	r.Calls = slices.DeleteFunc(r.Calls, func(c *Call) bool { return !c.isBack })
	if r.cold >= 0 && r.begun[""] {
		r.Work = max(0, r.Dollars-r.cold)
	}
	return r.Attempt, nil
}

// choose takes the first of the reasons.
func (a *Attempt) choose() {
	a.Broken = ""
	for _, reason := range inOrder {
		if slices.Contains(a.broken, reason) {
			a.Broken = reason
			return
		}
	}
}

// stopped marks a run that we stopped, at its limit or because it showed enough. So a missing end is no reason any
// more, and being slow is a result of the task, unless the API was. The other reasons stay: a run that saw what it
// must not see still says nothing.
func (a *Attempt) stopped(end End) {
	if a.End != "" {
		return // It was done just before.
	}
	if a.isAtLimit { // The time went to waiting for the plan.
		a.broken = append(a.broken, Failed)
		a.choose()
		return
	}
	a.End = end
	if end == EndLooked { // It stops too early to show that no command may run.
		a.broken = slices.DeleteFunc(a.broken, func(reason Broken) bool { return reason == Refused })
	}
	if a.Turns > 0 && !a.isWaiting {
		a.broken = slices.DeleteFunc(a.broken, func(reason Broken) bool { return reason == NoResult })
		a.choose()
	}
}

func (r *reading) add(e *event) {
	switch e.Type {
	case "system":
		switch e.Subtype {
		case "init":
			r.start(e)
		case "api_retry":
			r.isWaiting = true
			if e.Status == http.StatusTooManyRequests {
				r.reach("the API took no more requests", true)
			}
		}
	case "rate_limit_event":
		r.limit(e)
	case "assistant":
		r.isWaiting = false
		r.count(e)
		// Subagents can have a model of their own, the same on both sides.
		if e.Parent == "" && e.Message.Model != "" && e.Message.Model != "<synthetic>" {
			if !slices.Contains(r.Models, e.Message.Model) {
				r.Models = append(r.Models, e.Message.Model)
			}
			if !isModel(r.expect.Model, e.Message.Model) {
				r.broken = append(r.broken, OtherModel)
			}
			r.Turns = max(r.Turns, 1)
		}
		r.blocks(e.Message.Content, e.Parent)
	case "user":
		r.blocks(e.Message.Content, e.Parent)
	case "result":
		r.result(e)
	}
}

// count adds up what the answers cost, for a run that is stopped before Claude Code says it. It is a little too low:
// the last words of an answer come after its count.
func (r *reading) count(e *event) {
	used := e.Message.Usage
	if used == nil || r.counted[e.Message.ID] {
		return // An answer comes in parts, each with the count of all.
	}
	r.counted[e.Message.ID] = true
	r.Tokens.Input += used.Input
	r.Tokens.CacheRead += used.CacheRead
	r.Tokens.CacheWrite += used.CacheWrite
	r.Tokens.Output += used.Output
	cost := func(tokens agentlog.Tokens, long int64) (dollars float64, isKnown bool) {
		is := price.Of(&agentlog.Step{Name: e.Message.Model, Tokens: tokens, CacheWriteLong: long})
		if is == nil {
			return 0, false
		}
		return float64(*is) / 1e9, true
	}
	billed, isKnown := cost(agentlog.Tokens{
		Input: used.Input, CacheRead: used.CacheRead, CacheWrite: used.CacheWrite, Output: used.Output,
	}, used.Written.Long)
	r.Dollars += billed
	if r.begun[e.Parent] || e.Message.Model == "<synthetic>" {
		return
	}
	r.begun[e.Parent] = true
	fromCache, _ := cost(agentlog.Tokens{CacheRead: used.Input + used.CacheRead + used.CacheWrite, Output: used.Output}, 0)
	switch {
	case !isKnown:
		r.cold = -1
	case r.cold >= 0:
		r.cold += billed - fromCache
	}
}

// limit reads what the API says about the plan. Above the limit a person can have allowed more use for money, and a
// test must not take that.
func (r *reading) limit(e *event) {
	r.KnowsLimit = e.Plan.Status != ""
	until := ""
	if e.Plan.ResetsAt > 0 {
		until = ", until " + time.Unix(e.Plan.ResetsAt, 0).Format("2 January 15:04")
	}
	kind := strings.TrimSpace(strings.ReplaceAll(e.Plan.Kind, "_", " ") + " limit")
	switch {
	case e.Plan.IsOverage:
		r.costsMoney = true
		r.reach("the "+kind+" is used up, and more costs money"+until, true)
	case e.Plan.Status == "rejected":
		r.reach("the "+kind+" is used up"+until, true)
	case e.Plan.Status == "allowed_warning" && (e.Plan.Used == nil || *e.Plan.Used >= nearLimit):
		r.reach("the "+kind+" is nearly used up"+until, false)
	}
	for _, name := range slices.Sorted(maps.Keys(e.Plan.Windows)) {
		if e.Plan.Windows[name].Used >= nearLimit {
			r.reach("the "+strings.ReplaceAll(name, "_", " ")+" limit is nearly used up", false)
		}
	}
}

// reach notes a limit. One that is reached says more than one that is near.
func (r *reading) reach(words string, isAt bool) {
	if r.Limit == "" || isAt && !r.isAtLimit {
		r.Limit, r.isAtLimit = words, isAt
	}
}

func (r *reading) start(e *event) {
	r.hasStart, r.Version = true, e.Version
	var servers []any
	isOther := func(tool string) bool { return !slices.Contains(tools, tool) }
	if e.Sandbox != nil && !*e.Sandbox || slices.ContainsFunc(e.Tools, isOther) {
		r.broken = append(r.broken, NotLocked)
	}
	if e.Mode != "dontAsk" || json.Unmarshal(e.MCPServers, &servers) != nil && len(e.MCPServers) > 0 || len(servers) > 0 {
		r.broken = append(r.broken, NotLocked)
	}
	isListed := slices.ContainsFunc(append(e.Skills, e.Commands...), r.isSkill)
	switch {
	case r.expect.Skill == "":
	case r.expect.With && !isListed:
		r.broken = append(r.broken, NotListed)
	case !r.expect.With && isListed:
		r.broken = append(r.broken, Leaked)
	}
}

func (r *reading) result(e *event) {
	r.hasResult, r.Turns, r.Answer = true, max(r.Turns, e.Turns), e.Result
	if e.Dollars > 0 {
		r.Dollars = e.Dollars
	}
	r.Refused = len(e.Denials)
	if len(e.ModelUsage) > 0 {
		r.Tokens = Tokens{} // A later result has the sums of the whole session.
	}
	for _, used := range e.ModelUsage {
		r.Tokens.Input += used.Input
		r.Tokens.CacheRead += used.CacheRead
		r.Tokens.CacheWrite += used.CacheWrite
		r.Tokens.Output += used.Output
	}
	switch {
	case e.Subtype == "error_max_turns":
		r.End = EndTurns
	case e.Subtype == "error_max_budget_usd":
		r.End = EndDollars
	case e.Subtype == "success" && !e.IsError:
		r.End = EndDone
	default: // An error of the API comes as "success" with is_error.
		if r.Why = e.Result; r.Why == "" {
			r.Why = e.Subtype
		}
		reason := Stopped
		if isPaid := noCredit.MatchString(r.Why); isPaid || notNow.MatchString(r.Why) && !tooMuch.MatchString(r.Why) {
			reason = Failed
			if isPaid || atLimit.MatchString(r.Why) {
				r.reach(r.Why, true)
			}
		}
		r.broken = append(r.broken, reason)
	}
}

func (r *reading) blocks(content json.RawMessage, parent string) {
	var blocks []block
	if json.Unmarshal(content, &blocks) != nil {
		return // A plain text.
	}
	for i := range blocks {
		switch b := &blocks[i]; b.Type {
		case "tool_use":
			if r.opens(b) {
				r.asked[b.ID] = true
			} else {
				r.other(b, parent)
			}
			if b.Name == "Bash" {
				r.commands[b.ID] = true
			}
			r.began(b)
		case "tool_result":
			text := textOf(b.Content)
			r.cameBack(b, text)
			if strings.Contains(text, noSandbox) {
				r.broken = append(r.broken, NotLocked)
			}
			if r.commands[b.ToolUse] {
				if b.IsError && (strings.Contains(text, "requires approval") || strings.Contains(text, "don't ask mode")) {
					r.unapproved++
				} else {
					r.ran++
				}
			}
			if r.asked[b.ToolUse] && !b.IsError {
				r.Opened = true
			}
			if slices.ContainsFunc(r.expect.Lines, func(line string) bool { return strings.Contains(text, line) }) {
				r.Opened = true
			}
			if name := r.askedOther[b.ToolUse]; name != "" && !b.IsError && !slices.ContainsFunc(r.Others, func(other string) bool { return lastOf(other) == lastOf(name) }) {
				r.Others = append(r.Others, name)
			}
			delete(r.asked, b.ToolUse)
			if r.Opened && !r.expect.With {
				r.broken = append(r.broken, Leaked)
			}
		}
	}
}

func (r *reading) began(b *block) {
	var input struct {
		Command string `json:"command"`
		File    string `json:"file_path"`
	}
	_ = json.Unmarshal(b.Input, &input) // Other tools have other arguments.
	r.Calls = append(r.Calls, &Call{Tool: b.Name, Line: input.Command, File: input.File, id: b.ID})
}

func (r *reading) cameBack(b *block, output string) {
	if i := slices.IndexFunc(r.Calls, func(c *Call) bool { return c.id == b.ToolUse }); i >= 0 {
		r.Calls[i].Output, r.Calls[i].Failed, r.Calls[i].isBack = output, b.IsError, true
	}
}

// other notes a call that does not open the skill.
func (r *reading) other(b *block, parent string) {
	// A plan, and what a subagent looks at, are not yet work without the skill.
	if parent == "" && !strings.HasPrefix(b.Name, "Task") && b.Name != "TodoWrite" && b.Name != "ToolSearch" {
		r.calls++
	}
	switch b.Name {
	case "Edit", "Write", "NotebookEdit":
		r.hasChanged = true
	case "Skill":
		var input struct {
			Skill string `json:"skill"`
		}
		if json.Unmarshal(b.Input, &input) == nil {
			r.askedOther[b.ID] = strings.TrimPrefix(input.Skill, "/")
		}
	case "Read":
		var input struct {
			Path string `json:"file_path"`
		}
		if json.Unmarshal(b.Input, &input) == nil {
			if parts := strings.Split(input.Path, "/"); len(parts) > 3 && parts[len(parts)-1] == "SKILL.md" && parts[len(parts)-3] == "skills" {
				r.askedOther[b.ID] = parts[len(parts)-2]
			}
		}
	}
}

// opens says if a call opens the skill: by the tool for skills, or by reading its file.
func (r *reading) opens(b *block) bool {
	var input struct {
		Skill string `json:"skill"`
		Path  string `json:"file_path"`
	}
	if json.Unmarshal(b.Input, &input) != nil {
		return false
	}
	switch b.Name {
	case "Skill":
		return r.isSkill(strings.TrimPrefix(input.Skill, "/"))
	case "Read":
		return strings.HasSuffix(input.Path, "/skills/"+r.expect.Skill+"/SKILL.md")
	}
	return false
}

// isSkill compares a name with that of the skill. A folder can stand before it, as in apps/web:deploy.
func (r *reading) isSkill(name string) bool {
	return name == r.expect.Skill || strings.HasSuffix(name, ":"+r.expect.Skill)
}

// lastOf is the name of a skill without the folder before it. Its file says only this one.
func lastOf(name string) string { return name[strings.LastIndex(name, ":")+1:] }

// textOf is what a tool gave back: a text, or a list with texts in it.
func textOf(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return string(content)
	}
	var all strings.Builder
	for _, part := range parts {
		_, _ = all.WriteString(part.Text + "\n")
	}
	return all.String()
}

// isModel says if the model that answered is the one that was asked for. The answer can have a date behind the
// name, and the question a size in brackets.
func isModel(asked, answered string) bool {
	asked, _, _ = strings.Cut(asked, "[")
	rest, isSame := strings.CutPrefix(answered, asked)
	return isSame && (rest == "" || len(rest) == len("-20260101") && strings.Trim(rest[1:], "0123456789") == "")
}

// hasLetter is not true for the line below the head of a table, which many texts have.
var hasLetter = regexp.MustCompile(`\pL`)

// LinesOf are lines by which a run without the skill shows that it saw it: long ones that no other file of the
// copy has. The text of the others is what the caller read there.
func LinesOf(skill string, others ...string) (lines []string) {
	for line := range strings.Lines(skill) {
		line = strings.TrimSpace(line)
		if len(line) < 40 || !hasLetter.MatchString(line) || slices.ContainsFunc(others, func(text string) bool { return strings.Contains(text, line) }) {
			continue
		}
		if lines = append(lines, line); len(lines) == 20 {
			break
		}
	}
	return lines
}
