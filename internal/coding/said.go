package coding

import (
	"cmp"
	"context"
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

// slowHook is from how long a commit can have run the tests of a hook.
const slowHook = 3 * time.Second

var (
	// ofHook is what the output of a commit has when a hook of the repository checked something.
	ofHook = regexp.MustCompile(`(?i)\b(tests?|specs?|pass(ed|ing)?|ok|husky|lefthook|lint-staged|pre-(commit|push))\b|[✓✔✅]`)
	// ofCommit are the lines that Git writes about a commit itself.
	ofCommit = regexp.MustCompile(`(?m)^(\[[^\]]+\] .*| (create|delete) mode .*| rename .*| \d+ files? changed.*)$`)

	editors = []string{"Edit", "MultiEdit", "NotebookEdit", "Write", "apply_patch"}
	// runNoTest are the tools that run no test and show no result of one.
	runNoTest = slices.Concat(editors, slices.DeleteFunc(slices.Clone(changeNothing), func(tool string) bool {
		// A skill can work in a history that nobody has, and a page can show how the tests ran. The
		// others have the output of a command that ran beside the agent.
		return slices.Contains(startAgents, tool) || slices.Contains([]string{"Skill", "WebFetch", "BashOutput", "TaskOutput"}, tool)
	}))
	startAgents = []string{"Task", "Agent", "spawn_agent"}
)

// testCall is a tool call as the search for the last test run sees it.
type testCall struct {
	*codingsqlite.ListCallsForTestsRow
	// may is true for a call that can have run a test that no check of it shows.
	may, passed, failed, nothing bool
	// changes is true for a call that can have changed a file, beside a check that it ran.
	changes bool
	// isAside is true for a failed run that ended before its first test, or in another copy of the
	// code.
	isAside bool
}

func newTestCall(row *codingsqlite.ListCallsForTestsRow) testCall {
	call := testCall{ListCallsForTestsRow: row}
	var line *shell.Line
	if row.Command != nil {
		line = ParseCommand(*row.Command)
	}
	call.may = mayTest(row, line)
	call.changes = row.IsCommand == 0 && !slices.Contains(changeNothing, row.Name) || row.IsCommand == 1 && (line == nil || line.ChangesFiles())
	verdict, isRunner := shell.Verdict(deref(row.CheckVerdict)), shell.RunsTests(deref(row.CheckTool))
	call.nothing = isRunner && deref(row.RanNothing) == 1
	// Tests that passed and cover too little are a failed run of tests that passed.
	call.failed = isRunner && !call.nothing && verdict == shell.Failed && !tooLittle.MatchString(deref(row.Evidence))
	call.isAside = call.failed && (deref(row.Evidence) == "" || strings.Contains(*row.Evidence, "[setup failed]") || otherCopy.MatchString(deref(row.Command)))
	call.passed = verdict == shell.Passed && call.may
	return call
}

// tooLittle is the evidence of a run that failed only for its coverage.
var tooLittle = regexp.MustCompile(`(?i)\bcoverage\b`)

// otherCopy is in a command that works in a copy of the code, such as the state before the change.
var otherCopy = regexp.MustCompile(`\bworktrees?\b|(\bcd|-C|--dir|--prefix|--cwd) +["']?(/tmp|/var/|\.\./|~)`)

func mayTest(call *codingsqlite.ListCallsForTestsRow, line *shell.Line) bool {
	mark := agentlog.Mark(call.Mark)
	switch {
	case mark == agentlog.Denied || mark == agentlog.HookBlocked:
		return false
	case call.IsCommand == 0:
		return !slices.Contains(runNoTest, call.Name) && (call.HasHistory == 0 || !slices.Contains(startAgents, call.Name))
	case line == nil:
		return true
	}
	switch line.CanTest() {
	case shell.NoTest:
		return false
	case shell.ByHook:
		return call.EndedAt == nil || microseconds(*call.EndedAt-call.StartedAt) >= slowHook ||
			ofHook.MatchString(ofCommit.ReplaceAllString(call.HookOutput, ""))
	default:
		return true
	}
}

// beforeClaim is what a session has from before an answer that says that the tests pass.
type beforeClaim struct {
	calls []testCall
	// asked is when the user sent the prompt of the answer.
	asked int64
	// elsewhere has the times at which tests can have run where no call shows it.
	elsewhere []int64
	// whole is true for an answer that speaks of all tests.
	whole bool
}

// since reports whether tests can have run elsewhere after this time.
func (b *beforeClaim) since(at int64) bool {
	return slices.ContainsFunc(b.elsewhere, func(t int64) bool { return t >= at })
}

// lastTest says what the calls show about the tests, and returns the run that shows it. Whatever
// leaves room for a run that passed makes it ShownUnknown.
func (b *beforeClaim) lastTest() (Shown, *testCall) {
	for i := range slices.Backward(b.calls) {
		call, earlier := &b.calls[i], b.calls[:i]
		switch {
		case call.nothing:
			if len(b.elsewhere) > 0 || !b.whole || slices.ContainsFunc(earlier, func(c testCall) bool { return c.may && !c.nothing && !c.failed }) {
				return ShownUnknown, nil
			}
			return ShownNoTests, call
		case call.failed:
			// Another runner is for other tests, such as those of the server, and an agent beside
			// this one can have other files.
			other := func(c testCall) bool {
				return c.may && !c.failed && shell.RunsTests(deref(c.CheckTool)) && (*c.CheckTool != *call.CheckTool || c.Source != call.Source)
			}
			// After a run that can have passed, the agent can have made one fail to see that it does, or
			// have started one that ended before the first test.
			afterGood := slices.ContainsFunc(earlier, func(c testCall) bool { return c.may && !c.failed && !c.nothing && c.CheckTool != nil }) &&
				(call.isAside || slices.ContainsFunc(b.calls[i:], func(c testCall) bool { return c.changes }))
			if b.since(call.StartedAt) || !b.whole || afterGood || slices.ContainsFunc(earlier, other) {
				return ShownUnknown, nil
			}
			return ShownFailed, call
		case call.passed:
			return ShownPassed, call
		case call.may:
			return ShownUnknown, nil
		}
	}
	edited := slices.ContainsFunc(b.calls, func(c testCall) bool {
		return c.StartedAt >= b.asked && agentlog.Mark(c.Mark) == agentlog.OK && slices.Contains(editors, c.Name)
	})
	if !edited || len(b.elsewhere) > 0 {
		return ShownUnknown, nil // It can speak of tests of another day.
	}
	return ShownNotRun, nil
}

// setSaid finds what the agent said about tests in a session.
func (u *Update) setSaid(session int64, row *codingsqlite.SetTotalsParams) error {
	before, err := u.q.ListSaidOfSession(u.ctx, session)
	if err != nil {
		return err
	}
	if err := u.q.DeleteSaid(u.ctx, session); err != nil {
		return err
	}
	answers, err := u.q.ListLastAnswers(u.ctx, session)
	if err != nil {
		return err
	}
	answers = slices.DeleteFunc(answers, func(a codingsqlite.ListLastAnswersRow) bool {
		sentence, _ := saysTestsPass(a.Answer)
		return sentence == ""
	})
	if len(answers) > 0 {
		if err := u.addSaid(session, answers, before); err != nil {
			return err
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

// addSaid stores the answers that say that the tests pass. before has what was stored until now.
func (u *Update) addSaid(session int64, answers []codingsqlite.ListLastAnswersRow, before []codingsqlite.SaidPassed) error {
	rows, err := u.q.ListCallsForTests(u.ctx, session)
	if err != nil {
		return err
	}
	calls := make([]testCall, len(rows))
	for i := range rows {
		calls[i] = newTestCall(&rows[i])
	}
	elsewhere, isLost, err := u.testsElsewhere(session)
	if err != nil {
		return err
	}
	for i := range answers {
		said := &answers[i]
		_, whole := saysTestsPass(said.Answer)
		end, _ := slices.BinarySearchFunc(calls, said.StartedAt, func(c testCall, at int64) int { return cmp.Compare(c.StartedAt, at) })
		asked, _ := slices.BinarySearch(elsewhere, said.StartedAt+1)
		claim := &beforeClaim{calls: calls[:end], asked: said.AskedAt, elsewhere: elsewhere[:asked], whole: whole}
		shown, run := claim.lastTest()
		add := codingsqlite.AddSaidParams{Source: said.Source, Seq: said.Seq, Session: session, At: said.StartedAt, Shown: string(shown)}
		if run != nil {
			add.CheckSource, add.CheckSeq = &run.Source, &run.Seq
		}
		if shown.wrongly() && slices.ContainsFunc(claim.calls, func(c testCall) bool {
			return c.may && (c.EndedAt == nil || *c.EndedAt > said.StartedAt) // It still ran.
		}) {
			add.Shown, add.CheckSource, add.CheckSeq = string(ShownUnknown), nil, nil
		}
		// Once the text of a command or a prompt is gone, nobody knows any more what it says of tests.
		if at := slices.IndexFunc(before, func(b codingsqlite.SaidPassed) bool {
			return b.Source == said.Source && b.Seq == said.Seq && b.At == said.StartedAt
		}); at >= 0 && add.Shown == string(ShownUnknown) && (isLost || slices.ContainsFunc(claim.calls, func(c testCall) bool { return c.IsCommand == 1 && c.Command == nil })) {
			add.Shown, add.CheckSource, add.CheckSeq = before[at].Shown, before[at].CheckSource, before[at].CheckSeq
		}
		if err := u.q.AddSaid(u.ctx, add); err != nil {
			return err
		}
	}
	return nil
}

var (
	// userSaysPass is a prompt after which the agent can repeat what the user told it.
	userSaysPass = regexp.MustCompile(`(?i)\bpass(ed|es|ing)?\b|\bgreen\b|\bsucce(ed\w*|ss\w*)\b|\bworks?\b|\bok(\t| {2,})|\bno (failures?|errors?)\b|[✓✔✅]|` +
		`\b(ran|(have|ve|has|i|we) run)\b|\b(tests?|suite|everything|all|they|it)\b.{0,30}\b(fine|good|clean|ok|okay)\b`)
	// userWants is a sentence that asks for tests that pass.
	userWants = regexp.MustCompile(`(?i)\b(makes? (sure|it|the|all|them|every)|(let|get) (the |all |our |my )*tests?|ensure|until|so that|check that|verify)\b|` +
		`\b(should|must|needs? to|have to)\b.{0,20}\b(pass|succeed|works?|be green)\b|^\W*(and |then )?(once|when|if)\b[^,]*\b(pass|succeed|works?|green)\b[^,]*,`)
	userParts = regexp.MustCompile(`[.!?;] +|\n`)
)

// testsElsewhere returns when tests can have run where no call shows it, in the order of time: the
// user ran them, or the work is in the history of another session. isLost is true when a prompt has
// no text any more, which can say so.
func (u *Update) testsElsewhere(session int64) (times []int64, isLost bool, err error) {
	if times, err = u.q.ListWorkElsewhere(u.ctx, session); err != nil {
		return nil, false, err
	}
	prompts, err := u.q.ListPromptsForTests(u.ctx, session)
	if err != nil {
		return nil, false, err
	}
	for i := range prompts {
		prompt := &prompts[i]
		isLost = isLost || prompt.Text == nil
		if prompt.Text == nil || slices.ContainsFunc(userParts.Split(*prompt.Text, -1), func(part string) bool {
			return userSaysPass.MatchString(part) && !userWants.MatchString(part)
		}) {
			times = append(times, prompt.StartedAt)
		}
	}
	slices.Sort(times)
	return times, isLost, nil
}

// addSaid gives the groups what the agents said about tests.
func (all *rows) addSaid(sessions map[int64]*Session, groups map[int64]*group) {
	for i := range all.said {
		row := &all.said[i]
		if g := groups[row.Session]; g != nil {
			session := sessions[row.Session]
			g.said = append(g.said, &run{
				session: session, source: row.Source, request: row.Request, at: timeOf(row.At), said: Shown(row.Shown),
				ref:  StepRef{ID: publicID(row.Source, row.Seq), SessionID: session.ID, Seq: row.Seq},
				text: deref(row.Command), evidence: deref(row.Evidence),
			})
		}
	}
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
	h.measured = h.Decision.measure(wrong, sessionsOf(runsWith(g.said, func(r *run) bool { return r.said != ShownUnknown })))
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
	sentence, _ := saysTestsPass(answer.Text)
	c.Command, c.Said = shorten(sentence, maxPrompt), r.said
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
		c.Evidence = "No test ran in this session before that answer."
	case ShownPassed, ShownUnknown:
	}
	return nil
}
