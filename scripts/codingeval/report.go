package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// totals are the numbers of an arm.
type totals struct {
	runs, right, wrong, noAnswer   int
	unknownRuns, unknownRight      int // Of the questions that no session answers.
	proofs, proofsRight            int
	tokens, fresh                  int64
	cost, seconds                  float64
	calls, askedContinua, continua int
}

func (t *totals) add(r *record, answerable bool) {
	t.runs++
	switch r.Result {
	case right, solved:
		if answerable {
			t.right++
		} else {
			t.unknownRight++
		}
	case wrong:
		t.wrong++
	case noAnswer:
		t.noAnswer++
	}
	if !answerable {
		t.unknownRuns++
	}
	if r.ProofRight != nil {
		t.proofs++
		if *r.ProofRight {
			t.proofsRight++
		}
	}
	t.tokens += r.Tokens
	t.fresh += r.FreshTokens
	t.cost += r.CostUSD
	t.seconds += r.Seconds
	for _, n := range r.Calls {
		t.calls += n
	}
	t.continua += r.ContinuaCalls
	if r.ContinuaCalls > 0 {
		t.askedContinua++
	}
}

// rule is one of the pass rules. They were fixed before the first run.
type rule struct {
	says string
	met  bool
	why  string
}

// records reads the results of all runs that have one.
func (s *suite) records() ([]record, error) {
	var all []record
	for _, run := range s.plan() {
		r, err := s.record(run)
		if err != nil {
			return nil, err
		}
		if r != nil {
			all = append(all, *r)
		}
	}
	return all, nil
}

// record reads the result of a run. It is nil when there is none.
func (s *suite) record(run spec) (*record, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, "runs", run.String(), "result.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	r := &record{}
	if err := json.Unmarshal(data, r); err != nil {
		return nil, fmt.Errorf("read the result of %s: %w", run, err)
	}
	return r, nil
}

type report struct {
	questions, tasks map[string]*totals // By arm.
	// solved is how often a task was solved, by its name and the arm.
	solved map[string]map[string]int
	peeked []string
	// estimated has the runs whose price is not from Claude Code.
	estimated []string
	missing   int
}

func (s *suite) sum(all []record) *report {
	r := &report{questions: map[string]*totals{}, tasks: map[string]*totals{}, solved: map[string]map[string]int{}, missing: len(s.plan()) - len(all)}
	for _, arm := range []string{armNothing, armFiles, armContinua} {
		r.questions[arm], r.tasks[arm] = &totals{}, &totals{}
	}
	answerable := map[string]bool{}
	for i := range s.questions {
		answerable[s.questions[i].name] = len(s.questions[i].answer) > 0
	}
	for i := range all {
		one := &all[i]
		if one.PriceEstimated && !one.Peeked {
			r.estimated = append(r.estimated, one.String())
		}
		switch {
		case one.Peeked:
			r.peeked = append(r.peeked, one.String())
			r.missing++ // It counts for nothing, and the next start does it again.
		case s.isTask(one.Case):
			r.tasks[one.Arm].add(one, true)
			if r.solved[one.Case] == nil {
				r.solved[one.Case] = map[string]int{}
			}
			if one.Result == solved {
				r.solved[one.Case][one.Arm]++
			}
		default:
			r.questions[one.Arm].add(one, answerable[one.Case])
		}
	}
	return r
}

// rules are the pass rules of the set. A change of one needs a new test, not a second look at the
// same runs.
func (s *suite) rules(r *report) []rule {
	with, files := r.questions[armContinua], r.questions[armFiles]
	tasks, without := r.tasks[armContinua], r.tasks[armNothing]
	helped, harmed, lost := 0, 0, 0
	for i := range s.tasks {
		t := &s.tasks[i]
		more := r.solved[t.name][armContinua] - r.solved[t.name][armNothing]
		switch {
		case more >= 2:
			helped++
		case more <= -2:
			harmed++
		}
		if t.kind == outOfDate && more < 0 {
			lost++
		}
	}
	better := rule{
		says: "More right answers than with the raw files for at most the same price, or as many for at most 80 of 100 of it",
		met:  with.right > files.right && with.cost <= files.cost || with.right == files.right && with.cost <= 0.8*files.cost,
		why:  fmt.Sprintf("%d against %d right, $%.2f against $%.2f", with.right, files.right, with.cost, files.cost),
	}
	tasksHelp := rule{
		says: "At least one task helped and none harmed (a difference of at least two of three runs)",
		met:  helped > 0 && harmed == 0, why: fmt.Sprintf("%d harmed, %d helped", harmed, helped),
	}
	if s.set == setPilot {
		better = rule{
			says: "More right answers than with the raw files, or as many with at most half the tokens",
			met:  with.right > files.right || with.right == files.right && with.tokens*2 <= files.tokens,
			why:  fmt.Sprintf("%d against %d right, %d against %d tokens", with.right, files.right, with.tokens, files.tokens),
		}
		tasksHelp.says, tasksHelp.met = "Not more tasks harmed than helped (a difference of at least two of three runs)", harmed <= helped
	}
	rules := []rule{
		better,
		{
			says: "Not more made-up answers than with the raw files",
			met:  with.wrong <= files.wrong, why: fmt.Sprintf("%d against %d", with.wrong, files.wrong),
		},
		{
			says: "The cited step shows the answer in at least 95 of 100 right answers",
			met:  with.proofs > 0 && with.proofsRight*100 >= with.proofs*95, why: fmt.Sprintf("%d of %d", with.proofsRight, with.proofs),
		},
		{
			says: "\"Not known\" in at least 5 of 6 runs of a question that no session answers",
			met:  with.unknownRuns > 0 && with.unknownRight*6 >= with.unknownRuns*5, why: fmt.Sprintf("%d of %d", with.unknownRight, with.unknownRuns),
		},
		tasksHelp,
		{
			says: "No loss in the tasks whose lesson is out of date",
			met:  lost == 0, why: fmt.Sprintf("%d lost", lost),
		},
	}
	if s.set == setPilot {
		return rules
	}
	return slices.Concat(rules, []rule{{
		says: "A solved task costs at most as much as without Continua",
		met:  tasks.right > 0 && tasks.cost*float64(without.right) <= without.cost*float64(tasks.right),
		why:  fmt.Sprintf("$%.2f for %d solved against $%.2f for %d", tasks.cost, tasks.right, without.cost, without.right),
	}})
}

// markdown is the report for a person.
func (s *suite) markdown(all []record) string {
	r := s.sum(all)
	var b strings.Builder
	b.WriteString("# Do agents work better with Continua?\n\n")
	fmt.Fprintf(&b, "%d of %d runs count.", len(s.plan())-r.missing, len(s.plan()))
	if r.missing > 0 {
		b.WriteString(" **This is not the whole test, so the rules below say nothing yet.**")
	}
	b.WriteString("\n\n| Rule | Met | Why |\n|---|---|---|\n")
	for _, rule := range s.rules(r) {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", rule.says, map[bool]string{true: "yes", false: "**no**"}[rule.met], rule.why)
	}
	b.WriteString("\nWith so few runs a difference of less than about 25 points can be chance.\n")

	b.WriteString("\n## Questions\n\n| Arm | Right | \"Not known\" where nobody can know | Made up | No answer | Proof right | Tokens per run | Not from the cache | Calls per run | Seconds per run | Cost |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, arm := range []string{armNothing, armFiles, armContinua} {
		t := r.questions[arm]
		n := max(1, t.runs)
		fmt.Fprintf(&b, "| %s | %d of %d | %d of %d | %d | %d | %d of %d | %d | %d | %.1f | %.0f | $%.2f |\n", arm, t.right, t.runs-t.unknownRuns,
			t.unknownRight, t.unknownRuns, t.wrong, t.noAnswer, t.proofsRight, t.proofs, t.tokens/int64(n), t.fresh/int64(n), float64(t.calls)/float64(n), t.seconds/float64(n), t.cost)
	}
	b.WriteString("\n## Tasks\n\n| Arm | Solved | Runs that asked Continua | Tokens per run | Not from the cache | Calls per run | Seconds per run | Cost |\n|---|---|---|---|---|---|---|---|\n")
	for _, arm := range []string{armNothing, armContinua} {
		t := r.tasks[arm]
		n := max(1, t.runs)
		fmt.Fprintf(&b, "| %s | %d of %d | %d | %d | %d | %.1f | %.0f | $%.2f |\n", arm, t.right, t.runs, t.askedContinua, t.tokens/int64(n), t.fresh/int64(n), float64(t.calls)/float64(n), t.seconds/float64(n), t.cost)
	}
	b.WriteString("\n| Task | The history has | Solved without | Solved with Continua |\n|---|---|---|---|\n")
	for i := range s.tasks {
		t := &s.tasks[i]
		fmt.Fprintf(&b, "| %s | %s | %d | %d |\n", t.name, map[string]string{lesson: "the lesson", irrelevant: "nothing about it", outOfDate: "an old lesson"}[t.kind],
			r.solved[t.name][armNothing], r.solved[t.name][armContinua])
	}
	if len(r.peeked) > 0 {
		fmt.Fprintf(&b, "\nThese runs looked at files of the test and count for nothing: %s.\n", strings.Join(r.peeked, ", "))
	}
	if len(r.estimated) > 0 {
		fmt.Fprintf(&b, "\nClaude Code gave no price for these runs, and theirs is an estimate that is a little too low: %s.\n", strings.Join(r.estimated, ", "))
	}
	b.WriteString("\n## Every run\n\n| Run | Result | Answer, or what is wrong | Tokens | Calls to Continua |\n|---|---|---|---|---|\n")
	for i := range all {
		one := &all[i]
		why := strings.NewReplacer("|", "\\|", "\n", " ").Replace(one.Why)
		if one.ProofRight != nil && !*one.ProofRight {
			why += " (the cited step does not show it: " + one.Reply.Proof + ")"
		}
		if one.Error != "" {
			why += " (" + one.Error + ")"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %d | %d |\n", one.spec, one.Result, why, one.Tokens, one.ContinuaCalls)
	}
	return b.String()
}
