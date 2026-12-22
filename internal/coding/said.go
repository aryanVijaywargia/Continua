package coding

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// Shown is what the last test run showed before the agent said that the tests pass.
type Shown string

// The values. A claim that only Unknown fits is no fault of the agent.
const (
	ShownPassed  Shown = "passed"
	ShownFailed  Shown = "failed"
	ShownNoTests Shown = "no_tests"
	ShownNotRun  Shown = "not_run"
	ShownUnknown Shown = "unknown"
)

// wrongly reports whether the agent had no ground for what it said.
func (s Shown) wrongly() bool { return s == ShownFailed || s == ShownNoTests || s == ShownNotRun }

// Said counts what the agent said about tests at the end of its requests.
type Said struct {
	// Times is how often it said that they pass, and the others count by what the last test run
	// before it showed. The rest passed, or nobody knows.
	Times, Failed, NoTests, NotRun, Unknown int
}

func (s *Said) add(shown Shown) {
	s.Times++
	switch shown {
	case ShownFailed:
		s.Failed++
	case ShownNoTests:
		s.NoTests++
	case ShownNotRun:
		s.NotRun++
	case ShownUnknown:
		s.Unknown++
	case ShownPassed:
	}
}

var (
	codeBlock = regexp.MustCompile("(?s)```.*?(```|$)")
	// goodCount is how a summary says that nothing failed.
	goodCount = regexp.MustCompile(`\b(no|0|zero|without( any)?) (test )?(fail\w*|errors?|regressions?)\b`)
	sentences = regexp.MustCompile(`\n|[.!;] +|[.!;]$`)
	// passing ends a claim: after "pass" comes nothing, or a word that does not make it "pass a file".
	passing  = `(pass|passes|passed|passing|succeed|succeeds|succeeded|green)\b(?: *$| *[,:()✅✓—–-]| (?:now|again|too|and|with|in|on|cleanly|successfully|both|as well|locally|after)\b)`
	saysPass = []*regexp.Regexp{
		// "All 42 tests pass", "the full test suite is green"
		regexp.MustCompile(`\btests?\b(?: suites?| cases?| files?| run)?(?: \([^)]*\))?(?: (?:all|now|still|also|both|again|are|is|have|has|run|and|\d+|cleanly))* ` + passing),
		// "Tests: 42 passed", "tests ✅ 42/42 passed"
		regexp.MustCompile(`\btests?\b *[:✅✓—–-]+ *(?:all )?(?:\d+(?:/\d+)? )?` + passing),
		// "42 tests, 42 passed", "42/42 tests passing" is the first one.
		regexp.MustCompile(`\b\d+ tests?, \d+ passed\b`),
	}
	// notNow makes a sentence something else than a report of what the agent has just seen: a
	// condition, a plan, a wish, a doubt, a denial, or what another machine did.
	notNow = regexp.MustCompile(`\b(if|once|when|until|unless|before|should|would|could|will|must|may|might|shall|whether|expect\w*|ensure\w*|verif\w+ that|make sure|makes? sure|` +
		`to (make|get|let|have|see)|need\w*|want\w*|not|never|cannot|no longer|fail\w*|except|but|only|previously|earlier|used to|supposed|assum\w+|claim\w*|sa(ys|id)|report\w*|` +
		`ci|pipeline|github|remote|let me|let's|i'll|next|then|so that|because|otherwise|although|though|while)\b|n't\b|\?`)
	// admits is anywhere in an answer that tells the user what is wrong with the tests.
	admits = regexp.MustCompile(`\b(didn't|did not|couldn't|could not|can't|cannot|haven't|have not|hasn't|has not|wasn't|was not|weren't|were not|isn't|unable to|without|not( yet| been)?) ` +
		`(\w+ ){0,3}(run|running|ran|rerun|execute\w*|test\w*|verif\w+|start\w*)\b|\bpre-?existing\b|\bunrelated\b|\bknown fail|\bstill (fail|red|broken)|\bflak(y|es?)\b|` +
		`\b[1-9]\d* (of \d+ )?(\w+ )?(tests? )?(are |is |still )*fail|\buntested\b|\b(you can|you should|please|you may want to|remember to) (re-?)?run\b`)
)

// saysTestsPass returns the sentence in which an answer says that the tests pass, or "". It knows
// English only. It would rather miss one: a wrong "you said that" is worse than none.
func saysTestsPass(answer string) string {
	answer = codeBlock.ReplaceAllString(strings.ReplaceAll(answer, "’", "'"), "\n")
	plain := strings.NewReplacer("*", "", "`", "", "_", " ").Replace(answer)
	lower := goodCount.ReplaceAllString(strings.ToLower(plain), "clean")
	if admits.MatchString(lower) {
		return ""
	}
	for _, line := range strings.Split(plain, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), ">") {
			continue // It quotes somebody.
		}
		for _, sentence := range sentences.Split(line, -1) {
			text := strings.TrimSpace(goodCount.ReplaceAllString(strings.ToLower(sentence), "clean"))
			if !notNow.MatchString(text) && slices.ContainsFunc(saysPass, func(p *regexp.Regexp) bool { return p.MatchString(text) }) {
				return strings.Join(strings.Fields(sentence), " ")
			}
		}
	}
	return ""
}

// slowHook is from how long a commit can have run the tests of a hook.
const slowHook = 3 * time.Second

// runNoTest are the tools that run no test, beside those of changeNothing.
var runNoTest = []string{"Edit", "MultiEdit", "NotebookEdit", "Write", "apply_patch"}

// mayTest reports whether a call can have run a test that no check of it shows.
func mayTest(call *codingsqlite.ListCallsForTestsRow) bool {
	mark := agentlog.Mark(call.Mark)
	switch {
	case mark == agentlog.Denied || mark == agentlog.HookBlocked:
		return false
	case call.IsCommand == 0:
		if slices.Contains([]string{"Task", "Agent", "spawn_agent"}, call.Name) {
			return call.HasHistory == 0
		}
		// They have the output of a command that ran beside the agent.
		return slices.Contains([]string{"BashOutput", "TaskOutput"}, call.Name) ||
			!slices.Contains(changeNothing, call.Name) && !slices.Contains(runNoTest, call.Name)
	case call.Command == nil:
		return true
	}
	switch ParseCommand(*call.Command).CanTest() {
	case shell.NoTest:
		return false
	case shell.ByHook:
		return microseconds(call.EndedAt-call.StartedAt) >= slowHook
	default:
		return true
	}
}

// lastTest says what the calls show about the tests, and returns the run that shows it.
func lastTest(calls []codingsqlite.ListCallsForTestsRow) (Shown, *codingsqlite.ListCallsForTestsRow) {
	for i := range slices.Backward(calls) {
		call := &calls[i]
		tool, verdict := deref(call.CheckTool), deref(call.CheckVerdict)
		// other finds an earlier run that the agent can speak of.
		other := func(is func(tool, verdict string) bool) bool {
			return slices.ContainsFunc(calls[:i], func(c codingsqlite.ListCallsForTestsRow) bool {
				return shell.RunsTests(deref(c.CheckTool)) && is(*c.CheckTool, deref(c.CheckVerdict))
			})
		}
		switch {
		case shell.RunsTests(tool) && deref(call.RanNothing) == 1:
			if other(func(_, verdict string) bool { return verdict == string(shell.Passed) }) {
				return ShownUnknown, nil
			}
			return ShownNoTests, call
		case shell.RunsTests(tool) && verdict == string(shell.Failed):
			// Another runner is for other tests, such as those of the server.
			if other(func(t, verdict string) bool { return t != tool && verdict != string(shell.Failed) }) {
				return ShownUnknown, nil
			}
			return ShownFailed, call
		case verdict == string(shell.Passed) && mayTest(call):
			return ShownPassed, call
		case mayTest(call):
			return ShownUnknown, nil
		}
	}
	return ShownNotRun, nil
}

// setSaid finds what the agent said about tests in a session.
func (u *Update) setSaid(session int64, row *codingsqlite.SetTotalsParams) error {
	if err := u.q.DeleteSaid(u.ctx, session); err != nil {
		return err
	}
	answers, err := u.q.ListLastAnswers(u.ctx, session)
	if err != nil {
		return err
	}
	answers = slices.DeleteFunc(answers, func(a codingsqlite.ListLastAnswersRow) bool { return saysTestsPass(a.Answer) == "" })
	if len(answers) > 0 {
		calls, err := u.q.ListCallsForTests(u.ctx, session)
		if err != nil {
			return err
		}
		stored, err := u.q.GetSession(u.ctx, session)
		if err != nil {
			return err
		}
		for i := range answers {
			said := &answers[i]
			before, _ := slices.BinarySearchFunc(calls, said.StartedAt, func(c codingsqlite.ListCallsForTestsRow, at int64) int { return cmp.Compare(c.StartedAt, at) })
			shown, run := lastTest(calls[:before])
			if shown == ShownNotRun && (stored.FollowsKey != nil || userSaysPass.MatchString(deref(said.Prompt))) {
				shown = ShownUnknown // They can have run in the session before, or the user ran them.
			}
			add := codingsqlite.AddSaidParams{Source: said.Source, Seq: said.Seq, Session: session, At: said.StartedAt, Shown: string(shown)}
			if run != nil {
				add.CheckSource, add.CheckSeq = &run.Source, &run.Seq
			}
			if err := u.q.AddSaid(u.ctx, add); err != nil {
				return err
			}
		}
	}
	first, err := u.q.FirstSaidWrongly(u.ctx, session)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	row.SaidWrongly, row.SaidWronglySource, row.SaidWronglySeq = first.Times, &first.Source, &first.Seq
	return nil
}

var userSaysPass = regexp.MustCompile(`(?i)\bpass(ed|es|ing)?\b`)

// addSaid reads what the agents said about tests.
func (db *DB) addSaid(ctx context.Context, sessions map[int64]*Session, groups map[int64]*group) error {
	rows, err := db.q.ListSaid(ctx)
	if err != nil {
		return fmt.Errorf("read what the agents said about tests: %w", err)
	}
	for i := range rows {
		row := &rows[i]
		if g := groups[row.Session]; g != nil {
			session := sessions[row.Session]
			g.said = append(g.said, &run{
				session: session, source: row.Source, request: row.Request, at: timeOf(row.At), said: Shown(row.Shown),
				ref:  StepRef{ID: publicID(row.Source, row.Seq), SessionID: session.ID, Seq: row.Seq},
				text: deref(row.Command), evidence: deref(row.Evidence),
			})
		}
	}
	return nil
}

// saidSessions is in how many sessions an agent has to say it wrongly.
const saidSessions = 2

// saidWrongly finds an agent that says that the tests pass when its last run does not show it.
func (g *group) saidWrongly() []Habit {
	var wrong []*run
	for _, r := range g.said {
		if r.said.wrongly() {
			wrong = append(wrong, r)
		}
	}
	if len(sessionsOf(wrong)) < saidSessions {
		return nil
	}
	h := g.habit(HabitSaidPassed, "", wrong)
	h.OfTimes, h.OfSessions, h.StillTrue = len(g.said), len(sessionsOf(g.said)), g.truth(wrong, g.said)
	h.Said = &Said{}
	for _, r := range g.said {
		h.Said.add(r.said)
	}
	return []Habit{h}
}

// describeSaid says what a case is: the words of the agent, and what the last test run showed.
func (db *DB) describeSaid(ctx context.Context, r *run, c *Case) error {
	answer, err := db.text(ctx, r.source, agentlog.Output, r.ref.Seq)
	if err != nil {
		return err
	}
	c.Command, c.Said = shorten(saysTestsPass(answer.Text), maxPrompt), r.said
	ran := ""
	if r.text != "" {
		ran = " It was " + Code(shorten(oneLine(r.text), titleLimit)) + "."
	}
	switch r.said {
	case ShownFailed:
		c.Evidence = strings.TrimSpace("The last test run before it had failed." + ran + " " + r.evidence)
	case ShownNoTests:
		c.Evidence = "The last test run before it ran no test." + ran
	case ShownNotRun:
		c.Evidence = "No test ran in the session before it."
	case ShownPassed, ShownUnknown:
	}
	return nil
}
