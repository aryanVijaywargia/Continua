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

// The words of a claim. A sentence counts only when all of its claim is known, because there are
// too many ways to say something else about tests.
var (
	codeBlock  = regexp.MustCompile("(?s)```.*?(```|$)")
	inlineCode = regexp.MustCompile("`[^`\n]*`")
	quoted     = regexp.MustCompile(`"[^"\n]*"|“[^”\n]*”`)
	// goodCount is how a summary says that nothing failed.
	goodCount = regexp.MustCompile(`\b(no|0|zero|without( any)?) (test )?(fail\w*|errors?|regressions?|skipped)\b`)
	// repaired is a failure that the agent says is gone.
	repaired  = regexp.MustCompile(`\b(fix|fixes|fixed|fixing|repaired|corrected|resolved) (the|a|all|both|that|this|\d+) ((\w+ )?(failing|failed|broken|flaky|red)|failures?)\b`)
	sentences = regexp.MustCompile(`[.!;] +|[.!;]$`)
	clauses   = regexp.MustCompile(` *(?:, and|, so|,|:|—|–| - | and| so) +`)
	// listed is a point of a plan or of steps to follow.
	listed = regexp.MustCompile(`^\s*(\d+[.)]|>|\||[-*+] \[)`)
	bullet = regexp.MustCompile(`^\s*(?:[-*+•]|#+)\s+`)
	marks  = regexp.MustCompile(`[✅✓✔🎉🟢]\x{FE0F}?`)

	passed = `(?:pass|passes|passed|passing|succeed|succeeds|succeeded|green)`
	// theTests are all the tests of the project. Its group has the word that makes them a part.
	theTests = `(?:(?:all|both|the|every|full|entire|whole|complete|existing|of|our|my|your|these|\d+|\d+/\d+) )*((?:[\w./-]+ ){0,2})tests?(?: suites?| cases?| files?| runs?)?(?: \([^)]*\))?`
	saysPass = []*regexp.Regexp{
		// "all 42 tests pass now", "the full test suite is green"
		regexp.MustCompile(`^` + theTests + `(?: (?:all|now|still|also|both|again|are|is|have|has|run|cleanly|\d+(?:/\d+)?))* ` + passed +
			`(?: (?:now|again|too|cleanly|successfully|as well|locally|here|clean|with clean|in [\d.]+ ?m?s))*(?: \([^)]*\))?$`),
		// "42/42 passed", after "tests:"
		regexp.MustCompile(`^(?:all )?(?:\d+(?:/\d+)? )?` + passed + `(?: \([^)]*\))?$`),
	}
	aboutTests = regexp.MustCompile(`^(?:all |the |full )*tests?(?: suites?| results?)?$`)
	// introduces is what can come before a colon and leaves the claim one.
	introduces = regexp.MustCompile(`^(?:code|status|checks?|results?|tests?|testing|verification|verified|summary|done|validation)$`)
	// notNow makes a sentence something else than a report of what the agent has just seen: a
	// condition, a plan, a wish, a doubt, a denial, or what another machine did.
	notNow = regexp.MustCompile(`\b(if|once|when\w*|until|unless|before|after|as soon as|as long as|provided|since|should|would|could|will|must|may|might|shall|whether|expect\w*|ensure\w*|` +
		`make sure|makes? sure|to (make|get|let|have|see)|need\w*|want\w*|goal|not|never|no longer|except|but|only|previously|earlier|used to|supposed|assum\w+|think|believe|guess|hope\w*|likely|probably|seems?|appears?|` +
		`claim\w*|sa(y|ys|id)|report\w*|means?|exit code|logs?|main|master|upstream|ci|pipeline|github|remote|let me|let's|i'll|next|then|step|so that|because|otherwise|although|though|while)\b|n't\b|\?`)
	// trouble is anywhere in an answer that also tells of tests that do not pass or did not run.
	trouble = regexp.MustCompile(`\bfail\w*|\bbr(oke|oken|eaks?)\b|\bred\b|\bskip\w*|\bremaining\b|\bpre-?existing\b|\bunrelated\b|\bflak(y|es?|iness)\b|\buntested\b|\bunverified\b|` +
		`\b(can't|cannot|couldn't|could not|unable|didn't|did not|haven't|have not|hasn't|has not|wasn't|was not|weren't|were not|isn't|is not|aren't|are not|won't|doesn't|does not|don't|do not|without|not yet|yet to)\b|` +
		`\bneeds?\b|\brequires?\b|\bnot (available|run|installed|tested|possible)\b|\bunavailable\b|\bplease\b|\b(re-?)?run (it|them|the|your|this|these)\b|\byou (can|should|may|might|need|have to)\b`)
	// plans is in an answer that says how it has to be, and not how it is.
	plans = regexp.MustCompile(`(?m)\[[ x]\] |\b(acceptance|success|exit|done) criteri\w+|\bdefinition of done\b|\bchecklist\b|\btest plan\b|\bto-?dos?\b|\bplan:|^#+ .*\bplan\b`)
)

// saysTestsPass returns the sentence in which an answer says that the tests pass, or "". whole is
// false when it can speak of a part of them. It knows English only. It would rather miss one: a
// wrong "you said that" is worse than none.
func saysTestsPass(answer string) (sentence string, whole bool) {
	answer = codeBlock.ReplaceAllString(strings.ReplaceAll(answer, "’", "'"), "\n")
	plain := strings.ToLower(strings.NewReplacer("*", "", "_", " ").Replace(inlineCode.ReplaceAllString(answer, "code")))
	if trouble.MatchString(repaired.ReplaceAllString(goodCount.ReplaceAllString(plain, "clean"), "done")) || plans.MatchString(plain) {
		return "", false
	}
	for line := range strings.SplitSeq(answer, "\n") {
		if listed.MatchString(line) {
			continue
		}
		line = bullet.ReplaceAllString(line, "")
		start := 0
		for _, end := range append(sentences.FindAllStringIndex(line, -1), []int{len(line), len(line)}) {
			if says, all := claims(line[start:end[0]]); says {
				return strings.Join(strings.Fields(strings.ReplaceAll(line[start:end[0]], "**", "")), " "), all
			}
			start = end[1]
		}
	}
	return "", false
}

// claims reports whether a sentence says that the tests pass, and whether it means all of them.
func claims(sentence string) (says, whole bool) {
	text := inlineCode.ReplaceAllString(sentence, "code")
	text = strings.NewReplacer("*", "", "_", " ").Replace(quoted.ReplaceAllString(text, "text"))
	text = strings.Join(strings.Fields(marks.ReplaceAllString(goodCount.ReplaceAllString(repaired.ReplaceAllString(strings.ToLower(text), "done"), "clean"), " ")), " ")
	if notNow.MatchString(text) {
		return false, false
	}
	before, rest, hasColon := strings.Cut(text, ": ")
	if !hasColon {
		rest = text
	} else if !introduces.MatchString(before) && !aboutTests.MatchString(before) {
		return false, false
	}
	parts := clauses.Split(rest, -1)
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if m := saysPass[0].FindStringSubmatch(part); m != nil {
			return true, strings.TrimSpace(m[1]) == ""
		}
		// "Tests: 42 passed", "42 tests, 42 passed", "tests 42/42 passed"
		ofTests := i == 0 && hasColon && aboutTests.MatchString(before) || i > 0 && countOfTests.MatchString(parts[i-1])
		if ofTests && saysPass[1].MatchString(part) {
			return true, true
		}
	}
	return false, false
}

// countOfTests comes before how many of them passed.
var countOfTests = regexp.MustCompile(`^(?:all )?\d+ tests?$`)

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
}

func newTestCall(row *codingsqlite.ListCallsForTestsRow) testCall {
	call := testCall{ListCallsForTestsRow: row, may: mayTest(row)}
	verdict, isRunner := shell.Verdict(deref(row.CheckVerdict)), shell.RunsTests(deref(row.CheckTool))
	call.nothing = isRunner && deref(row.RanNothing) == 1
	call.failed = isRunner && !call.nothing && verdict == shell.Failed
	call.passed = verdict == shell.Passed && call.may
	return call
}

func mayTest(call *codingsqlite.ListCallsForTestsRow) bool {
	mark := agentlog.Mark(call.Mark)
	switch {
	case mark == agentlog.Denied || mark == agentlog.HookBlocked:
		return false
	case call.IsCommand == 0:
		return !slices.Contains(runNoTest, call.Name) && (call.HasHistory == 0 || !slices.Contains(startAgents, call.Name))
	case call.Command == nil:
		return true
	}
	switch ParseCommand(*call.Command).CanTest() {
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
			// After a run that passed, the agent can have made one fail to see that it does.
			undone := slices.ContainsFunc(earlier, func(c testCall) bool { return c.passed }) && slices.ContainsFunc(b.calls[i+1:], func(c testCall) bool { return c.changes() })
			if b.since(call.StartedAt) || !b.whole || undone || slices.ContainsFunc(earlier, other) {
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

// changes reports whether the call can have changed a file.
func (c *testCall) changes() bool {
	if c.IsCommand == 0 {
		return !slices.Contains(changeNothing, c.Name)
	}
	return c.Command == nil || !ParseCommand(*c.Command).ReadsOnly()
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
	elsewhere, err := u.testsElsewhere(session)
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
		// Once the text of a command is gone, nobody knows any more if it ran tests.
		if at := slices.IndexFunc(before, func(b codingsqlite.SaidPassed) bool {
			return b.Source == said.Source && b.Seq == said.Seq && b.At == said.StartedAt
		}); at >= 0 && add.Shown == string(ShownUnknown) && slices.ContainsFunc(claim.calls, func(c testCall) bool { return c.IsCommand == 1 && c.Command == nil }) {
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
	userSaysPass = regexp.MustCompile(`(?i)\bpass(ed|es|ing)?\b|\bgreen\b|\bsucce(ed\w*|ss\w*)\b|\bworks?\b|\bok(\t| {2,})|\b(ran|run) (it|them|the tests?|all)\b|[✓✔✅]`)
	// userWants is a sentence that asks for tests that pass.
	userWants = regexp.MustCompile(`(?i)\b(make|makes|get|let|ensure|until|so that|should|must|needs?|have|check|verify|if|when|once)\b`)
	userParts = regexp.MustCompile(`[.!?;] +|\n`)
)

// testsElsewhere returns when tests can have run where no call shows it, in the order of time: the
// user ran them, or the work is in the history of another session.
func (u *Update) testsElsewhere(session int64) ([]int64, error) {
	times, err := u.q.ListWorkElsewhere(u.ctx, session)
	if err != nil {
		return nil, err
	}
	prompts, err := u.q.ListPromptsForTests(u.ctx, session)
	if err != nil {
		return nil, err
	}
	for i := range prompts {
		prompt := &prompts[i]
		if prompt.Text == nil || slices.ContainsFunc(userParts.Split(*prompt.Text, -1), func(part string) bool {
			return userSaysPass.MatchString(part) && !userWants.MatchString(part)
		}) {
			times = append(times, prompt.StartedAt)
		}
	}
	slices.Sort(times)
	return times, nil
}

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
