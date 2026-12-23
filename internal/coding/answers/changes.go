package answers

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/shell"
)

const (
	// maxNamed is how many things a title names, and maxNear how many other changes a sentence has.
	maxNamed, maxNear = 3, 3
	// maxNamedTogether is how many the title of several changes names. Its parts have the others.
	maxNamedTogether = 2
	// fewSessions is how many sessions each side of a change needs for an answer.
	fewSessions = 10
	// quietSessions is how many sessions without any other change the advice asks for. Of the made-up changes
	// that took a problem from half of the sessions to one in ten, half show after so many, and few more later.
	quietSessions = 20
	// manyMore is how much larger the part of the sessions with a problem may not be when a change is called
	// better for another reason, also when nobody knows why it is larger.
	manyMore = 0.1
)

// Verdict says if things are better since a change, as in the contract.
type Verdict string

// The verdicts. VerdictUnknown is the honest one for a few sessions.
const (
	VerdictBetter  Verdict = "better"
	VerdictWorse   Verdict = "worse"
	VerdictMixed   Verdict = "mixed"
	VerdictSame    Verdict = "same"
	VerdictUnknown Verdict = "unknown"
)

// NumberKind is what a Number counts, as in the contract.
type NumberKind string

// The numbers.
const (
	NumberProblem  NumberKind = "its_problem"
	NumberProblems NumberKind = "problems"
	NumberCost     NumberKind = "request_cost"
	NumberSetup    NumberKind = "setup_tokens"
)

// Number is one number before and after a change, in a sentence too. Less is better for all of them.
type Number struct {
	Kind NumberKind
	Says string
	coding.Compared
}

// What a number says when it is lower since a change, and when it is higher.
var (
	lessOf = map[NumberKind]string{
		NumberProblem: "the problem is rarer", NumberProblems: "less went wrong", NumberCost: "one request costs less", NumberSetup: "the agent reads less before it begins",
	}
	moreOf = map[NumberKind]string{
		NumberProblem: "the problem comes more often", NumberProblems: "more went wrong", NumberCost: "one request costs more", NumberSetup: "the agent reads more before it begins",
	}
)

// Effect is a change of the setup with what came after it.
type Effect struct {
	*coding.Change
	Title string
	// Parts say what changed, when several things did at about the same time.
	Parts   []string
	Verdict Verdict
	// Says is why the verdict is so.
	Says    string
	Numbers []Number
	// Beside names other changes of about the same time, or is "".
	Beside string
}

// Effects says for each change of the setup if it helped, the last change first.
func Effects(ctx context.Context, db *coding.DB, filter *coding.Filter) ([]Effect, error) {
	changes, err := db.Changes(ctx, filter)
	if err != nil {
		return nil, err
	}
	effects := make([]Effect, len(changes))
	for i, change := range changes {
		effects[i] = effectOf(change)
	}
	return effects, nil
}

// Advice says why no change has an answer and what the user can do about it. It is "" when one has an answer,
// or when there is no change. The effects have the last change first.
func Advice(effects []Effect) string {
	isTogether, isUnseen := false, false
	for i := range effects {
		e := &effects[i]
		if e.Verdict != VerdictUnknown {
			return ""
		}
		isUnseen = isUnseen || e.Unseen
		isTogether = isTogether || !e.Unseen && (e.Crowded || len(e.Together) > 0)
	}
	const only = " Even then only a big difference shows."
	switch {
	case len(effects) == 0:
		return ""
	case effects[0].isEarly() && effects[0].Before >= fewSessions:
		return fmt.Sprintf("No change has a clear answer yet, and the last one is too new for one. Change nothing else until %d sessions or more came after it.", quietSessions) + only
	case isTogether:
		return fmt.Sprintf("No change has a clear answer. Some came with fewer than %d sessions between them, so nobody can say what each one did. "+
			"To find out, change one thing and then nothing else for %d sessions or more.", fewSessions, quietSessions) + only + " For a skill, a test can say more."
	case isUnseen:
		return "No change has a clear answer. The text of some sessions is hidden or deleted, so Continua can't see if the instructions changed too. It can say more about a change when it has the text of the sessions around it."
	default:
		return fmt.Sprintf("No change has a clear answer yet. It takes %d sessions or more before a change and after it, and a small difference takes many more.", fewSessions)
	}
}

// isEarly reports whether too few sessions came after the change, and more can come.
func (e *Effect) isEarly() bool { return e.Open && e.After < fewSessions }

func effectOf(c *coding.Change) Effect {
	e := Effect{Change: c, Title: titleOf(c)}
	type changedIn struct{ says, project string }
	seen := map[changedIn]bool{}
	for _, part := range c.Together {
		says := titleOf(part)
		if part.Scope == coding.ScopeProject && c.Scope != coding.ScopeProject {
			says += " in " + part.Repository.Name
		}
		if !part.Until.IsZero() {
			says += ", and you took that back on " + day(part.Until)
		}
		if part.StandsAlone() {
			says += " (also judged alone)"
		}
		if in := (changedIn{says, part.Repository.ID}); !seen[in] { // An agent can change the same file on two days.
			seen[in] = true
			e.Parts = append(e.Parts, says)
		}
	}
	if c.Kind == coding.ChangeSeveral && c.Elsewhere > 0 {
		e.Parts = append(e.Parts, counted(c.Elsewhere, "change")+" elsewhere")
	}
	for i := range c.Answered {
		a := &c.Answered[i]
		e.add(NumberProblem, &a.Compared, shares(problemOf(a)+reasonOf(a), judgedBy(a), &a.Compared))
	}
	wrong := "something went wrong"
	if !c.AllProblems {
		wrong = "the last check failed, a failure was not reported or calls were refused"
	}
	e.add(NumberProblems, &c.Problems, shares(wrong, "", &c.Problems))
	e.add(NumberCost, &c.Cost, fmt.Sprintf("One request cost about %s before and %s since.", dollars(c.Cost.Before), dollars(c.Cost.After)))
	if !c.Is(coding.ChangeModel) { // Each model counts its own tokens.
		e.add(NumberSetup, &c.Setup, fmt.Sprintf("The agent read about %s tokens before it began to work, and %s since.", thousands(c.Setup.Before), thousands(c.Setup.After)))
	}
	e.judge()
	if len(c.Near) > 0 && len(e.Numbers) > 0 {
		var names []string
		for _, other := range c.Near[:min(maxNear, len(c.Near))] {
			names = append(names, lowerFirst(titleOf(other)))
		}
		if more := len(c.Near) - maxNear; more > 0 {
			names = append(names, counted(more, "other change"))
		}
		e.Beside = "While these sessions ran, " + listed(names) + ", so this can be the reason too."
	}
	return e
}

func (e *Effect) add(kind NumberKind, c *coding.Compared, says string) {
	if c.SessionsBefore > 0 && c.SessionsAfter > 0 {
		e.Numbers = append(e.Numbers, Number{kind, says, *c})
	}
}

// decides reports whether the verdict goes by a number. A change for a problem is judged by that problem
// alone. Any other is judged by what went wrong. A new skill or a larger model costs more by itself, and no
// number shows what it is good for, so the cost and the start decide nothing. Only who takes something out
// wants a smaller start.
func (e *Effect) decides(n *Number) bool {
	switch n.Kind {
	case NumberProblem:
		return true
	case NumberProblems:
		return len(e.Answered) == 0
	case NumberSetup:
		isOut := !e.Is(coding.ChangeSuggestion, coding.ChangeModel, coding.ChangeAdded, coding.ChangeInstructions)
		return isOut && n.Trend == coding.TrendLower && e.Problems.After-e.Problems.Before < manyMore
	default:
		return false
	}
}

// judge sets the verdict.
func (e *Effect) judge() {
	var less, more []string
	same, unknown, gone, stillFails, unsure, gradual, isLarge := 0, 0, 0, false, false, false, false
	before, after, showing, what := e.Before, e.After, "", "something went wrong"
	if e.Problems.SessionsBefore > 0 && e.Problems.SessionsAfter > 0 {
		before, after = e.Problems.SessionsBefore, e.Problems.SessionsAfter
	}
	if len(e.Answered) > 0 {
		before, after, showing, what = 0, 0, " that can show the problem", "the problem came"
	}
	for i := range e.Answered {
		a := &e.Answered[i]
		before, after, stillFails = max(before, a.SessionsBefore), max(after, a.SessionsAfter), stillFails || a.StillFails
		unsure = unsure || a.Unsure
	}
	for i := range e.Numbers {
		n := &e.Numbers[i]
		if !e.decides(n) {
			continue
		}
		gradual = gradual || n.Gradual
		switch n.Trend {
		case coding.TrendLower:
			less = append(less, lessOf[n.Kind])
		case coding.TrendHigher:
			more = append(more, moreOf[n.Kind])
		case coding.TrendSame:
			same++
			gone += flag(n.Kind == NumberProblem && n.After == 0)
		case coding.TrendUnknown:
			unknown++
			isLarge = isLarge || math.Abs(n.After-n.Before) > manyMore-1e-9
		}
	}
	e.Verdict = VerdictUnknown
	switch {
	case stillFails:
		e.Verdict, e.Says = VerdictMixed, "The error of before is rarer, but the work fails more often for another reason now."
	case len(less) > 0 && len(more) > 0:
		e.Verdict, e.Says = VerdictMixed, "Some of it is better since then, and some is worse: "+listed(append(less, more...))+"."
	case len(less) > 0:
		e.Verdict, e.Says = VerdictBetter, "It is better since then: "+listed(less)+"."
	case len(more) > 0:
		e.Verdict, e.Says = VerdictWorse, "It is worse since then: "+listed(more)+"."
	case e.Unseen && len(e.Answered) == 0:
		e.Says = "Nobody can say, because the text of sessions close to it is hidden or deleted. So Continua can't see if the instructions changed too."
	case e.Crowded && e.Kind == coding.ChangeSeveral:
		e.Says = "Nobody can say, because other changes came so close to these that too few sessions show these alone."
	case e.Crowded && len(e.Answered) == 0:
		e.Says = "Nobody can say, because other changes came so close to it that too few sessions show this one alone."
	case e.Moved:
		e.Says = "Nobody can say, because no project has sessions from before it and from after it."
	case unsure:
		e.Says = "Nobody can say, because some of the sessions used a new skill. It can be the one that you made for this, so Continua can't tell if the problem came back."
	case before == 0:
		e.Says = fmt.Sprintf("Nobody can say, because Continua has no session%s from the time before.", showing)
	case before < fewSessions:
		e.Says = fmt.Sprintf("Nobody can say, because Continua can compare only %s%s from the time before.", sessions(before), showing)
	case after < fewSessions && e.Open:
		e.Says = fmt.Sprintf("It is too early to say. It takes %d sessions or more%s, and there %s %d since then.", fewSessions, showing, was(after), after)
	case after == 0:
		e.Says = fmt.Sprintf("Nobody can say, because no session%s came after it in the time that counts.", showing)
	case after < fewSessions:
		e.Says = fmt.Sprintf("Nobody can say, because only %s%s came after it in the time that counts.", sessions(after), showing)
	case gradual:
		e.Says = "Nobody can say. There is a difference, but it did not clearly come with this change: it can be one that grew over time."
	case gone > 0 && gone == same && unknown == 0:
		e.Says = "The problem did not come back, but it was rare before too. So nobody can say if the change is the reason."
	case same > 0 && unknown == 0:
		e.Verdict, e.Says = VerdictSame, "There is no big difference in how often "+what+" since then."
	case isLarge:
		e.Says = "Nobody can say. There is a difference, but it can be chance or other work."
	default:
		e.Says = fmt.Sprintf("There is no clear difference in how often %s, in the %s since then. A small one takes more sessions to see.", what, sessions(after))
	}
	if e.Kind == coding.ChangeSeveral && e.Verdict != VerdictUnknown && e.Verdict != VerdictSame {
		e.Says += " Nobody can say which of these changes did it."
	}
}

// shares says in how many of the sessions something was. which says what these sessions are.
func shares(what, which string, c *coding.Compared) string {
	in := func(share float64, all int) int { return int(math.Round(share * float64(all))) }
	return fmt.Sprintf("Before, %s in %d of %s%s (%d%%), and since then in %d of %d (%d%%).", what,
		in(c.Before, c.SessionsBefore), sessions(c.SessionsBefore), which, percent(c.Before), in(c.After, c.SessionsAfter), c.SessionsAfter, percent(c.After))
}

// dollars writes a small amount with two digits that say something.
func dollars(value float64) string {
	digits := 2
	if value > 0 && value < 0.1 {
		digits = 1 - int(math.Floor(math.Log10(value)))
	}
	return "$" + strconv.FormatFloat(value, 'f', digits, 64)
}

// thousands rounds to what a person can read.
func thousands(value float64) string {
	if value < 1000 {
		return strconv.Itoa(int(value))
	}
	if value = math.Round(value / 1000); value >= 1000 {
		return fmt.Sprintf("%d,%03d,000", int(value)/1000, int(value)%1000)
	}
	return fmt.Sprintf("%d,000", int(value))
}

func was(count int) string {
	if count == 1 {
		return "was"
	}
	return "were"
}

func flag(is bool) int {
	if is {
		return 1
	}
	return 0
}

func titleOf(c *coding.Change) string {
	everywhere := ""
	if c.Scope == coding.ScopeAllProjects {
		everywhere = " for all projects"
	}
	switch c.Kind {
	case coding.ChangeSeveral:
		what, things := thingsIn(c.Together)
		within := "at about the same time"
		if days := daysOf(c); days > 1 {
			within = fmt.Sprintf("within %d days", days)
		}
		switch what = upperFirst(what); {
		case things == 1 && c.Elsewhere == 0:
			return what + " changed more than once " + within
		case things == 1:
			return what + " changed here, and " + counted(c.Elsewhere, "change") + " came elsewhere " + within
		default:
			return what + " changed " + within
		}
	case coding.ChangeSuggestion:
		title := "You made a change because " + problemOf(&c.Answered[0])
		if more := len(c.Answered) - 1; more > 0 {
			title += ", and for " + counted(more, "other problem")
		}
		return title
	case coding.ChangeSwitchedOff:
		return "You switched off " + namesOf(c) + everywhere
	case coding.ChangeModel:
		return fmt.Sprintf("%s became the main model, after %s", command(c.Names[0].Name), command(c.Names[1].Name))
	case coding.ChangeAdded:
		return fmt.Sprintf("%s %s new", upperFirst(namesOf(c)), isOrAre(c))
	case coding.ChangeRemoved:
		return fmt.Sprintf("%s %s gone", upperFirst(namesOf(c)), isOrAre(c))
	default:
		return "An agent changed " + namesOf(c) + everywhere
	}
}

// daysOf is about how many days a change took.
func daysOf(c *coding.Change) int { return int(math.Round(c.At.Sub(c.From).Hours() / 24)) }

// thingsIn says what the changes were about, with the first names, and how many things that is.
// One that came and then changed is one. A suggestion and a rule have no short name, and nobody
// knows a server by its id.
func thingsIn(changes []*coding.Change) (what string, count int) {
	type thing struct {
		coding.Changed
		project string
	}
	seen := map[thing]bool{}
	var names []string
	ids := 0
	for _, c := range changes {
		changed := c.Names
		switch c.Kind {
		case coding.ChangeSuggestion:
			count++
		case coding.ChangeModel:
			changed = []coding.Changed{{Kind: "model"}} // There and back is one thing.
		}
		for _, name := range changed {
			it := thing{Changed: name}
			if name.Kind == "file" { // Each project has its own.
				it.project = c.Repository.ID
			}
			if seen[it] {
				continue
			}
			seen[it] = true
			count++
			switch shown := shownName(name); {
			case hasOnlyID(name):
				ids++
			case name.Kind != coding.KindRule && !slices.Contains(names, shown):
				names = append(names, shown)
			}
		}
	}
	names = names[:min(maxNamedTogether, len(names))]
	more := count - len(names)
	if ids > 0 && len(names) < maxNamedTogether {
		more -= ids
		if ids == 1 {
			names = append(names, "an MCP server")
		} else {
			names = append(names, counted(ids, "MCP server"))
		}
	}
	if len(names) == 0 {
		return counted(more, "thing"), count
	}
	if more > 0 {
		names = append(names, counted(more, "more thing"))
	}
	return listed(names), count
}

// hasOnlyID is true for a server that the histories know by an id, and not by a name.
func hasOnlyID(name coding.Changed) bool {
	return name.Kind == string(agentlog.MCPServer) && connector.MatchString(name.Name)
}

func isOrAre(c *coding.Change) string {
	if len(c.Names)+c.Elsewhere == 1 {
		return "is"
	}
	return "are"
}

// namesOf lists what changed. What no project of the filter had is only a number.
func namesOf(c *coding.Change) string {
	if c.Elsewhere == 0 {
		return named(c.Names)
	}
	return listed([]string{named(c.Names), fmt.Sprintf("%d more from elsewhere", c.Elsewhere)})
}

// named lists what changed: the skills, the servers and the files with their names, and the rules as
// a number, because their text is long. A server that has only an id comes after those with a name.
func named(names []coding.Changed) string {
	of := map[string][]string{}
	names = slices.Clone(names)
	slices.SortStableFunc(names, func(a, b coding.Changed) int {
		switch {
		case hasOnlyID(a) == hasOnlyID(b):
			return 0
		case hasOnlyID(a):
			return 1
		default:
			return -1
		}
	})
	for _, name := range names {
		of[name.Kind] = append(of[name.Kind], shownName(name))
	}
	var parts []string
	for _, kind := range []struct{ kind, one string }{
		{string(agentlog.Skill), "skill"}, {string(agentlog.MCPServer), "MCP server"}, {coding.KindPlugin, "plugin"}, {coding.KindRule, "rule"}, {"file", "file"},
	} {
		all := of[kind.kind]
		shown := listed(all[:min(maxNamed, len(all))])
		switch {
		case len(all) == 0:
		case kind.kind == coding.KindRule:
			parts = append(parts, counted(len(all), "rule"))
		case len(all) > maxNamed:
			parts = append(parts, counted(len(all), kind.one)+" such as "+shown)
		case kind.kind == "file":
			parts = append(parts, shown)
		case len(all) == 1:
			parts = append(parts, "the "+kind.one+" "+shown)
		default:
			parts = append(parts, "the "+kind.one+"s "+shown)
		}
	}
	return listed(parts)
}

func shownName(name coding.Changed) string {
	switch {
	case name.Kind == "file":
		return name.Name
	case name.Kind == "model":
		return "the main model"
	case connector.MatchString(name.Name):
		return command(name.Name[:8] + "…")
	default:
		return command(name.Name)
	}
}

// listed joins the parts of a sentence.
func listed(parts []string) string {
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

func lowerFirst(text string) string {
	for _, start := range []string{"You ", "An ", "The "} {
		if strings.HasPrefix(text, start) {
			return strings.ToLower(text[:1]) + text[1:]
		}
	}
	return text
}

// judgedBy says which sessions can have the problem.
func judgedBy(a *coding.Answered) string {
	if f := a.Finding; f != nil {
		switch f.Kind {
		case coding.FindingUnmarked:
			return " that ran it"
		case coding.FindingWorkedInstead:
			return " that ran it or " + command(f.WorkedInstead.Worked)
		default:
			return ""
		}
	}
	switch a.Habit.Kind {
	case coding.HabitFailing:
		return " that ran it"
	case coding.HabitRefused:
		return " that tried it"
	case coding.HabitFailingExtension:
		return " that used it"
	case coding.HabitSaidPassed:
		return " that spoke of tests"
	default:
		return ""
	}
}

// reasonOf says why a command failed. The same command can fail for other reasons, which do not count.
func reasonOf(a *coding.Answered) string {
	var class shell.ErrorClass
	switch {
	case a.Habit != nil:
		class = a.Habit.Class
	case a.Finding.WorkedInstead != nil:
		class = a.Finding.WorkedInstead.Class
	}
	switch words := classWords[class]; {
	case words != "":
		return " (" + words + ")"
	case a.Finding != nil && a.Finding.Repeated != nil && a.Finding.Repeated.Request != "" && a.Finding.Decision.Skill != "":
		return " without the skill " + command(a.Finding.Decision.Skill)
	default:
		return ""
	}
}

// problemOf says what happened, as the end of a sentence that begins with "because".
func problemOf(a *coding.Answered) string {
	if f := a.Finding; f != nil {
		switch f.Kind {
		case coding.FindingUnmarked:
			return command(f.Unmarked.Check) + " failed and the shell reported no error"
		case coding.FindingWorkedInstead:
			return command(f.WorkedInstead.Failed) + " failed"
		default:
			if f.Repeated.Request != "" {
				return "you asked for “" + short(f.Repeated.Request) + "”"
			}
			row := f.Repeated.Row
			if len(row) == 0 {
				row = f.Repeated.Commands
			}
			ran := "agents ran " + command(row[0])
			if more := len(row) - 1; more > 0 {
				ran += " and " + counted(more, "more command")
			}
			return ran + " by hand"
		}
	}
	h := a.Habit
	switch h.Kind {
	case coding.HabitFailing:
		return command(h.Name) + " failed"
	case coding.HabitRefused:
		if len(h.Programs) > 1 {
			return "the hook blocked a command with this message"
		}
		return command(h.Name) + " was refused"
	case coding.HabitSaidPassed:
		return "an agent said that the tests pass and no test run showed it"
	case coding.HabitLargeOutput:
		return call(h.Name) + " returned a large result"
	case coding.HabitCompactions:
		return "the context was full two times or more"
	case coding.HabitLongSessions:
		return "a conversation went on past 200,000 tokens"
	case coding.HabitLostCache:
		return "much of a conversation was paid again as new text"
	case coding.HabitLargeSetup:
		return "the agent read 40,000 tokens or more before it began"
	default:
		return extension(h) + " failed"
	}
}
