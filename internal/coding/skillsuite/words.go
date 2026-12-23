package skillsuite

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

// Runs is how few and how many runs a test can take. It stops at the first clear answer.
type Runs struct {
	Fewest, Most int
	// Usual is what a test seldom goes above, or 0 when nobody knows.
	Usual int
}

// String is for the middle of a sentence: "usually 8 to 24 runs, and at most 29".
func (r Runs) String() string {
	if r.Usual > 0 {
		return fmt.Sprintf("usually %d to %d runs, and at most %d", r.Fewest, r.Usual, r.Most)
	}
	return fmt.Sprintf("%d to %d runs", r.Fewest, r.Most)
}

// isSmall says if the runs are those of a small test. A file without tasks has only one kind of test.
func (s *Suite) isSmall(thorough bool) bool { return !thorough && len(s.Tasks) > 0 }

// Runs are those of the small test, or of the thorough one. The small one leaves the requests out.
func (s *Suite) Runs(thorough bool) (runs Runs) {
	const sides, firstLook, lastLook, rounds = 2, 2, 4, 2
	n := len(s.Tasks)
	if s.isSmall(thorough) {
		runs.Fewest, runs.Usual, runs.Most = verdict.SmallRuns(n)
		return runs
	}
	runs.Fewest, runs.Most = n*sides*firstLook, n*sides*lastLook*rounds
	for i := range s.Requests {
		runs.Fewest, runs.Most = runs.Fewest+1, runs.Most+1
		if s.Requests[i].Kind != verdict.Far {
			runs.Most++
		}
	}
	return runs
}

// Advice is what to do with the skill.
type Advice string

// The advices, as in the contract.
const (
	Keep    Advice = "keep"
	Drop    Advice = "drop"
	NotSure Advice = "not_sure"
)

// Advice follows from the word. It is about these tasks and this model.
func (v *Verdict) Advice() Advice {
	switch v.Word {
	case verdict.Helps:
		return Keep
	case verdict.Hurts, verdict.NotNeeded:
		return Drop
	}
	return NotSure
}

// Text is the advice as a sentence.
func (a Advice) Text() string {
	switch a {
	case Keep:
		return "Keep it."
	case Drop:
		return "Try to work without it."
	}
	return "Not sure yet."
}

// words are the first sentence about a verdict. None of them says more than the tasks show.
var words = map[verdict.Word]string{
	verdict.Helps:     "The skill helps with these tasks.",
	verdict.Hurts:     "The skill makes the result worse in these tasks.",
	verdict.NotNeeded: "The agent does these tasks as well without the skill.",
	verdict.CantTell:  "This test can't tell if the skill helps.",
	verdict.NotTested: "The skill was not tested.",
}

var reasons = map[verdict.Reason]string{
	verdict.Broken:       "Too many runs broke, or many more on one side.",
	verdict.NeverOpened:  "The agent never opened it. Its description may not say when to use it.",
	verdict.RarelyOpened: "The agent opened it in only a few tasks. Its description may not say when to use it.",
	verdict.TooEasy:      "Most tasks work without the skill, so there is little that it could make better.",
	verdict.TooHard:      "Most tasks fail with the skill and without it, so they say nothing about it.",
	verdict.OneTask:      "The difference comes from a single task.",
	verdict.NoGap:        "Both sides were about the same, and more runs would most likely not change that.",
	verdict.NotAgain:     "The first round had a clear result, but new runs did not show it again.",
	verdict.Unclear:      "Chance can explain the difference.",
	verdict.Breaks:       "It makes some tasks right, and others that work without it go wrong with it.",
}

var reaches = map[verdict.Reach]string{
	verdict.Opens:     "The agent opens the skill when a request needs it.",
	verdict.Sometimes: "The agent opens the skill only sometimes when a request needs it.",
	verdict.Rarely:    "The agent rarely opens the skill when a request needs it. Its description may not say when to use it.",
	verdict.OnlyNamed: "The agent opens the skill only when the request has the words of its description.",
	verdict.NoReach:   "Too many runs broke, so this check says nothing.",
}

// Text is the report for a person, one thought in each line.
func (r *Report) Text() string {
	var text strings.Builder
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(&text, format+"\n", args...) }
	say("%s with %s", r.Skill, r.Model)
	say("Promise: %s", Plain(r.Promise))
	if o := r.Opening; o != nil {
		say("")
		for _, line := range o.Says() {
			say("%s", line)
		}
		for _, line := range o.Lines() {
			say("  opened in %d of %d runs: %s", line.Opened, line.Runs, line.About)
		}
	}
	if v := r.Verdict; v != nil {
		v.text(say)
	}
	say("")
	if warning := r.Warning(); warning != "" {
		say("%s", warning)
	}
	for _, line := range r.Notes() {
		say("%s", line)
	}
	return text.String()
}

// Notes says how the runs of the test went.
func (r *Report) Notes() []string {
	notes := []string{fmt.Sprintf("%d runs with Claude Code %s, %d of them broken and not counted.", r.Runs, strings.Join(r.Versions, ", "), r.Broken)}
	if note := r.othersText(); note != "" {
		notes = append(notes, note)
	}
	if len(r.Versions) > 1 {
		notes = append(notes, "Claude Code changed its version during the test. That alone can make a difference, so do the test again if the answer matters.")
	}
	if r.Refused > 0 {
		note := fmt.Sprintf("The lock refused %d %s of the agent.", r.Refused, pick(r.Refused, "call", "calls"))
		switch {
		case r.LockMatters == nil:
			note += " If the skill needs the internet or files outside of the project, this test is not fair to it."
		case !*r.LockMatters:
			note += " The answer does not depend on that."
		}
		notes = append(notes, note)
	}
	if r.Dollars < 0.01 { // Claude Code does not say it for a run that is stopped early, or for a new model.
		return append(notes, "How much these runs cost is not known. With a paid API key they cost money, and on a plan they use a part of its limit.")
	}
	return append(notes, fmt.Sprintf("With a paid API key these runs would cost about $%.2f. On a plan they use a part of its limit.", r.Dollars))
}

// othersText says which other skills the agent opened, because it can have the rules from there. A report from before they
// were counted says nothing.
func (r *Report) othersText() string {
	if r.Verdict == nil || r.Others == nil {
		return ""
	}
	if len(r.Others) == 0 {
		return "Continua did not see the agent open another skill in these runs."
	}
	const most = 5
	texts := []string{}
	for _, other := range r.Others[:min(most, len(r.Others))] {
		in := []string{}
		if other.Without > 0 {
			in = append(in, fmt.Sprintf("%d of %d %s without this one", other.Without, r.TaskRunsWithout, pick(r.TaskRunsWithout, "run", "runs")))
		}
		if other.With > 0 {
			in = append(in, fmt.Sprintf("%d of %d %s with it", other.With, r.TaskRunsWith, pick(r.TaskRunsWith, "run", "runs")))
		}
		texts = append(texts, fmt.Sprintf("%s in %s", Plain(other.Name), strings.Join(in, " and ")))
	}
	if more := len(r.Others) - most; more > 0 {
		texts = append(texts, fmt.Sprintf("and %d more", more))
	}
	return "The agent also opened other skills: " + strings.Join(texts, ", ") + ". What it did right can come from there."
}

// Warning says why the answer can be wrong though the test went well, or "".
func (r *Report) Warning() string {
	warnings := []string{}
	if text := r.lockWarning(); text != "" {
		warnings = append(warnings, text)
	}
	if r.Verdict != nil {
		if text := r.Verdict.sameChecks(); text != "" {
			warnings = append(warnings, text)
		}
	}
	return strings.Join(warnings, " ")
}

// sameChecks is about tasks in which each run on both sides went wrong at the same check. Then nobody knows yet if the
// check is wrong or the skill.
func (v *Verdict) sameChecks() string {
	const most, longest = 3, 100
	texts := []string{}
	n, isOpened := 0, false
	for _, task := range v.Tasks {
		if task.SameCheck == "" {
			continue
		}
		isOpened = isOpened || task.Opened > 0
		n++
		if n > most {
			continue
		}
		check := []rune(Plain(task.SameCheck))
		if len(check) > longest {
			check = append(check[:longest], '…')
		}
		texts = append(texts, fmt.Sprintf("%s (%s)", task.Name, string(check)))
	}
	if n == 0 {
		return ""
	}
	if n > most {
		texts = append(texts, fmt.Sprintf("and %d more", n-most))
	}
	runs, other := "in each run", "or the skill does not say this clearly"
	if v.First != "" { // The counts of the tasks are those of the second round.
		runs = "in each run of the second round"
	}
	if !isOpened {
		other = "or the agent needs the skill there and did not open it"
	}
	return fmt.Sprintf("%s went wrong %s at the same check, with the skill and without it: %s. Look at %s: it can refuse good answers, %s.",
		tasksOf(n, len(v.Tasks)), runs, strings.Join(texts, ", "), pick(n, "this check", "each of these checks"), other)
}

func (r *Report) lockWarning() string {
	if r.LockMatters == nil || !*r.LockMatters {
		return ""
	}
	return "In some runs that went wrong, the lock had refused a call. If the tasks need the internet or files outside of the project, this answer can be wrong."
}

// Says is what the opening check showed, the answer first.
func (o *Opening) Says() []string {
	says := []string{reaches[o.Reach]}
	if o.TooBroad {
		says = append(says, "It also opens the skill for requests that do not need it.")
	}
	return says
}

// OpeningLine is about one kind of request.
type OpeningLine struct {
	About string
	verdict.Count
}

// Lines has the kinds of requests that the check had.
func (o *Opening) Lines() []OpeningLine {
	return slices.DeleteFunc([]OpeningLine{
		{"needs it, with its words", o.Named}, {"needs it, in other words", o.Unnamed},
		{"sounds like it, but does not need it", o.Near}, {"about something else", o.Far},
	}, func(line OpeningLine) bool { return line.Runs == 0 })
}

// Says is the answer of the test and its reasons, the answer first.
func (v *Verdict) Says() []string {
	if v.Small != nil {
		return v.smallSays()
	}
	says := []string{words[v.Word]}
	for _, reason := range v.Reasons {
		says = append(says, reasons[reason])
	}
	if better, worse := v.differs(); v.Word == verdict.Helps {
		says = append(says, fmt.Sprintf("It did better in %d of %d tasks.", better, len(v.Tasks)))
	} else if v.Word == verdict.Hurts {
		says = append(says, fmt.Sprintf("It did worse in %d of %d tasks.", worse, len(v.Tasks)))
	}
	if v.First != "" && v.First == v.Word {
		says = append(says, "New runs showed the same again. The numbers are from these new runs.")
	}
	return says
}

// differs counts the tasks in which the two sides are not the same.
func (v *Verdict) differs() (better, worse int) {
	for _, task := range v.Tasks {
		switch {
		case task.With > task.Without:
			better++
		case task.With < task.Without:
			worse++
		}
	}
	return better, worse
}

// CostText says how much more or less a run with the skill costs, or "" when nobody knows.
func (v *Verdict) CostText() string {
	if v.Cost == nil {
		return ""
	}
	return costText(v.Cost)
}

func (v *Verdict) text(say func(string, ...any)) {
	say("")
	say("%s", v.Advice().Text())
	for _, line := range v.Says() {
		say("%s", line)
	}
	if v.Small != nil {
		say("  task: done right without it / with it")
		for _, task := range v.Tasks {
			with := "not tried"
			if task.Runs > 0 {
				with = fmt.Sprintf("%d of %d", task.With, task.Runs)
			}
			say("  %-20s %d of %d / %s", task.Name, task.Without, task.RunsWithout, with)
		}
		say("")
		for _, line := range v.Limits() {
			say("%s", line)
		}
		return
	}
	say("  done right without it: %.0f%%, with it: %.0f%%", 100*v.PassedWithout, 100*v.PassedWith)
	if v.Word != verdict.NotTested {
		say("  difference: most likely between %+.0f and %+.0f points", 100*v.Low, 100*v.High)
	}
	if cost := v.CostText(); cost != "" {
		say("  %s", cost)
	}
	say("  task: done right without / with it, and in how many runs with it the agent opened it")
	for _, task := range v.Tasks {
		say("  %-20s %d / %d of %d, opened in %d", task.Name, task.Without, task.With, task.Runs, task.Opened)
	}
}

func costText(c *verdict.Cost) string {
	share := math.Abs(100 * c.Share)
	switch c.Price {
	case verdict.Dearer:
		return fmt.Sprintf("A run with it costs about %.0f%% more, of a plan's limit or in money.", share)
	case verdict.Cheaper:
		return fmt.Sprintf("A run with it costs about %.0f%% less, of a plan's limit or in money.", share)
	case verdict.SamePrice:
		return "A run with it costs about as much as one without it."
	}
	return "It is not clear if a run with it costs more or less."
}

// Plain is a text from the file of a test for a terminal. An agent wrote it, and it must not hide anything from the
// person who reads it, such as with codes that move the cursor.
func Plain(text string) string {
	var plain strings.Builder
	for _, r := range text {
		switch {
		case r == '\n':
			plain.WriteString("\n    ")
		case unicode.IsGraphic(r):
			plain.WriteRune(r)
		default:
			_, _ = fmt.Fprintf(&plain, "<%U>", r)
		}
	}
	return plain.String()
}

// Text says what a check wants.
func (c *Check) Text() string {
	where := c.File
	if where == "" {
		where = "what the run adds" + c.inWords()
	}
	switch {
	case c.Most != nil:
		return fmt.Sprintf("%s has %s at most %d times", where, c.wanted(), *c.Most)
	case c.Is != nil:
		return fmt.Sprintf("%s is %q", where, *c.Is)
	case c.Has != "":
		return fmt.Sprintf("%s has %q", where, c.Has)
	case c.Lacks != "":
		return fmt.Sprintf("%s does not have %q", where, c.Lacks)
	case c.Matches != "":
		return fmt.Sprintf("%s matches %s", where, c.Matches)
	case c.MatchesNot != "":
		return fmt.Sprintf("%s does not match %s", where, c.MatchesNot)
	case c.Same:
		return where + " stays as it is"
	case c.Gone:
		return where + " is deleted"
	case len(c.Only) > 0:
		return "nothing else is changed than " + strings.Join(c.Only, ", ")
	}
	return fmt.Sprintf("%s has at most %d lines", where, *c.MostAdded)
}
