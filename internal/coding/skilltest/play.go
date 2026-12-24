package skilltest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

// Spec names one run of a test.
type Spec struct {
	Task string `json:"task"`
	With bool   `json:"with"`
	// Number counts the runs of this task on this side, from 1.
	Number int `json:"number"`
	// Try is 1, or more when the ones before broke.
	Try int `json:"try"`
}

// Result is what one run came to.
type Result struct {
	Spec
	Passed bool `json:"passed"`
	Opened bool `json:"opened"`
	// Folder has what the run said and made. Its name says nothing, because the agent sees it.
	Folder  string  `json:"folder,omitempty"`
	Version string  `json:"version,omitempty"`
	Refused int     `json:"refused,omitempty"`
	Dollars float64 `json:"dollars"`
	// Work is Attempt.Work, the cost that the two sides are compared by.
	Work   float64 `json:"work,omitempty"`
	End    End     `json:"end,omitempty"`
	Broken Broken  `json:"broken,omitempty"`
	Why    string  `json:"why,omitempty"`
	// Limit is Attempt.Limit. After a run with one the test waits.
	Limit string `json:"limit,omitempty"`
	// KnowsLimit is Attempt.KnowsLimit.
	KnowsLimit bool `json:"knows_limit,omitempty"`
	// FailedCheck is the place of the first check of the task that did not hold, from 1. It is 0 for a run that passed or
	// did not come to its end.
	FailedCheck int `json:"failed_check,omitempty"`
	// Others is Attempt.Others.
	Others []string `json:"others,omitempty"`
	// These are for the test of a change. Unclear is true when nobody can say if the run did its work, CameUp when the
	// problem of the change did, Could when it had the chance to, and Read are the tokens that the agent read.
	Unclear bool  `json:"unclear,omitempty"`
	CameUp  bool  `json:"came_up,omitempty"`
	Could   bool  `json:"could,omitempty"`
	Read    int64 `json:"read,omitempty"`
}

// ErrOther is for a file with the results of another test.
var ErrOther = errors.New("the results are from another test")

// ErrBusy is for a test that another process is playing.
var ErrBusy = errors.New("this test is running already")

// ErrPaused is for a test that can go on later from where it is, such as after a limit of the plan.
var ErrPaused = errors.New("the test is paused")

const (
	mostRuns, mostTries = 4, 3
	// mostFailed is after how many runs in a row, that Claude Code could not do, the test waits.
	mostFailed = 3
)

// Plan is a test that is about to run. Nothing in it may change once the first run is done.
type Plan struct {
	Tasks []string
	// About names all that must stay the same until the end: the model, the text of the skill, the project. A
	// test that stopped goes on only with the same ones.
	About []string
	// Seed makes the order of the runs, so that the same plan has the same one.
	Seed uint64
	// AtOnce is how many runs go on at the same time.
	AtOnce int
	// Log is the file with the results. A test that stopped goes on after the last one in it.
	Log string
	// Look is verdict.First, or verdict.Confirm for the round after it. PlaySmall has its own rule.
	Look func(*verdict.Test) (*verdict.Verdict, error)
	// Looks are after how many runs of a task on each side Look can have a word: 2, 3 and 4, or fewer of them.
	Looks []int
	// Note, when it is there, hears after each run that counts how many are done, and how many it takes at least to an
	// answer. That number grows when the answer is not clear. Only one call at a time.
	Note func(done, of int)
	// Step, when it is there, hears before each step of a small test what the rule has counted so far, and which runs
	// come now.
	Step func(is *verdict.SmallCount, next []verdict.Next)
}

// next is the number of runs of a task on each side at the next look, when this one is about to run.
func (p *Plan) next(number int) int {
	for _, look := range p.Looks {
		if look >= number {
			return look
		}
	}
	return max(number, 2)
}

// Played is a finished test.
type Played struct {
	*verdict.Verdict
	Cost    *verdict.Cost
	Results []Result
	// LockMatters is true when the rule could have another word if the runs that went wrong after the lock refused a call
	// had come right.
	LockMatters bool
}

// Play does the runs of a test until the rule has a word. do does a single run and says if it passed.
func (p *Plan) Play(ctx context.Context, do func(context.Context, Spec) (*Result, error)) (*Played, error) {
	g := &game{plan: p, do: do}
	if err := g.open(); err != nil {
		return nil, err
	}
	defer func() { _ = unlockFile(g.log) }()
	for number := 1; number <= mostRuns; number++ {
		specs := make([]Spec, 0, 2*len(p.Tasks))
		for _, task := range p.Tasks {
			for _, with := range []bool{false, true} {
				specs = append(specs, Spec{Task: task, With: with, Number: number})
			}
		}
		g.of = len(specs) * p.next(number)
		if err := g.round(ctx, number, specs); err != nil {
			return nil, err
		}
		test := g.test(number)
		v, err := p.Look(test)
		if err != nil {
			return nil, err
		}
		if v.Word != verdict.GoOn {
			matters, err := g.lockMatters(v.Word, func(g *game) (*verdict.Verdict, error) { return p.Look(g.test(number)) })
			if err != nil {
				return nil, err
			}
			return &Played{Verdict: v, Cost: verdict.CostOf(test), Results: g.results, LockMatters: matters}, nil
		}
	}
	return nil, errors.New("the rule has no word after the last run")
}

// PlaySmall does the runs of a small test: those that verdict.Small asks for, until it has a word. The runs of one step go
// on at the same time.
func (p *Plan) PlaySmall(ctx context.Context, do func(context.Context, Spec) (*Result, error)) (*Played, error) {
	g := &game{plan: p, do: do}
	if err := g.open(); err != nil {
		return nil, err
	}
	defer func() { _ = unlockFile(g.log) }()
	for step := 1; ; step++ {
		test, done := g.smallTest()
		v, next, err := verdict.Small(test)
		if err != nil {
			return nil, err
		}
		if v.Word != verdict.GoOn {
			matters, err := g.lockMatters(v.Word, func(g *game) (*verdict.Verdict, error) {
				test, _ := g.smallTest()
				v, _, err := verdict.Small(test)
				return v, err
			})
			if err != nil {
				return nil, err
			}
			return &Played{Verdict: v, Results: g.results, LockMatters: matters}, nil
		}
		specs := make([]Spec, 0, len(next))
		for _, n := range next {
			specs = append(specs, Spec{Task: p.Tasks[n.Task], With: n.With, Number: n.Number})
		}
		if p.Step != nil {
			p.Step(v.Small, next)
		}
		g.of = done + len(specs)
		if err := g.round(ctx, step, specs); err != nil {
			return nil, err
		}
	}
}

// PlayNext does the runs that next asks for, until it asks for none. next gets the results that count, and the runs of one
// step go on at the same time.
func (p *Plan) PlayNext(ctx context.Context, do func(context.Context, Spec) (*Result, error), next func([]Result) []Spec) ([]Result, error) {
	g := &game{plan: p, do: do}
	if err := g.open(); err != nil {
		return nil, err
	}
	defer func() { _ = unlockFile(g.log) }()
	for step := 1; ; step++ {
		count := slices.DeleteFunc(slices.Clone(g.results), func(r Result) bool { return r.Broken != "" }) //nolint:gocritic // hugeParam: a few.
		specs := next(count)
		if len(specs) == 0 {
			return g.results, nil
		}
		g.of = len(count) + len(specs)
		if err := g.round(ctx, step, specs); err != nil {
			return nil, err
		}
	}
}

// ErrOver is for a test that can't go on: a run broke each time, or the lock did not hold.
var ErrOver = errors.New("this test can't go on")

// Hold keeps other processes from what the file stands for until release is called. When another one has it, the error
// is ErrBusy.
func Hold(name string) (release func() error, err error) {
	file, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: the caller's own file.
	if err != nil {
		return nil, fmt.Errorf("open the lock file: %w", err)
	}
	if err := lockFile(file); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", name, err), file.Close())
	}
	return func() error { return unlockFile(file) }, nil
}

type game struct {
	plan *Plan
	// kinds is for an opening check.
	kinds map[string]verdict.RequestKind
	do    func(context.Context, Spec) (*Result, error)
	log   *os.File

	lock    sync.Mutex
	results []Result
	// of is what Plan.Note hears as the number of all runs.
	of     int
	failed int
	// limit is what the first run at a limit of the plan said.
	limit string
}

// lockMatters asks the rule again as if the runs that went wrong after a refused call had come right: on each side alone,
// and on both. When it would want more runs, nobody knows its word, so that counts as another one.
func (g *game) lockMatters(word verdict.Word, judge func(*game) (*verdict.Verdict, error)) (bool, error) {
	for _, sides := range [][]bool{{false}, {true}, {false, true}} {
		other, isOther := &game{plan: g.plan, results: slices.Clone(g.results)}, false
		for i := range other.results {
			if r := &other.results[i]; r.Refused > 0 && !r.Passed && slices.Contains(sides, r.With) {
				r.Passed, isOther = true, true
			}
		}
		if !isOther {
			continue
		}
		if v, err := judge(other); err != nil || v.Word != word {
			return err == nil, err
		}
	}
	return false, nil
}

// head is the first line of the results.
type head struct {
	Plan string `json:"plan"`
}

// open takes the file with the results and reads what was done before.
func (g *game) open() (err error) {
	is := []any{g.plan.Tasks, g.plan.Seed, g.plan.About}
	if g.kinds != nil { // Its results are none for a test of the skill.
		is = append(is, "openings", g.kinds)
	}
	plan, err := json.Marshal(is)
	if err != nil {
		return fmt.Errorf("write the plan: %w", err)
	}
	sum := sha256.Sum256(plan)
	first := head{Plan: hex.EncodeToString(sum[:])}
	g.log, err = os.OpenFile(g.plan.Log, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open the results: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, g.log.Close())
		}
	}()
	if err := lockFile(g.log); err != nil {
		return fmt.Errorf("lock %s: %w", g.plan.Log, err)
	}
	data, err := io.ReadAll(g.log)
	if err != nil {
		return fmt.Errorf("read the results: %w", err)
	}
	// A line without an end is from a crash. That run is done again.
	data = data[:bytes.LastIndexByte(data, '\n')+1]
	if err := g.read(data, first); err != nil {
		return err
	}
	if err = g.log.Truncate(int64(len(data))); err == nil && len(data) == 0 {
		err = g.write(first)
	}
	if err != nil {
		return fmt.Errorf("write the results: %w", err)
	}
	return nil
}

// read takes the results of the same test, one in each line after the head.
func (g *game) read(data []byte, is head) error {
	for i, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		if len(data) == 0 {
			break
		}
		var was head
		var r Result
		switch {
		case i == 0:
			if json.Unmarshal(line, &was) != nil || was != is {
				return fmt.Errorf("%w: %s", ErrOther, g.plan.Log)
			}
			continue
		case json.Unmarshal(line, &r) != nil:
			return fmt.Errorf("%w: line %d of %s is no result", ErrOther, i+1, g.plan.Log)
		case r.Broken == NotLocked || r.Broken == SawSecret:
			return isOpenLock(&r)
		}
		g.results = append(g.results, r)
	}
	return nil
}

func (g *game) write(line any) error {
	data, err := json.Marshal(line)
	if err == nil {
		_, err = g.log.Write(append(data, '\n'))
	}
	if err != nil {
		return fmt.Errorf("write a result: %w", err)
	}
	return nil
}

func isOpenLock(r *Result) error {
	return fmt.Errorf("%w: %w: %s in task %s", ErrOver, ErrLock, r.Broken, r.Task)
}

// round does those of the runs with this number that are missing, in a random order. So a slow hour, or a change at
// the maker of the model, comes to all tasks, and in a thorough test to both sides. In a small test the steps go to and
// fro between the sides, so a change in the middle can look like a help: Report.Notes says it when Claude Code changed.
func (g *game) round(ctx context.Context, number int, specs []Spec) error {
	order := rand.New(rand.NewPCG(g.plan.Seed, uint64(number))) //nolint:gosec // G404: an order, not a secret.
	order.Shuffle(len(specs), func(i, j int) { specs[i], specs[j] = specs[j], specs[i] })
	// The others first, so that one that never comes to its end does not keep them from it, and shows as the reason.
	slices.SortStableFunc(specs, func(a, b Spec) int { return cmp.Compare(g.cut(a), g.cut(b)) })

	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	next := make(chan Spec)
	var all sync.WaitGroup
	for range max(1, g.plan.AtOnce) {
		all.Go(func() {
			for spec := range next {
				if err := g.run(ctx, spec); err != nil {
					stop(err)
				}
			}
		})
	}
	for _, spec := range specs {
		if ctx.Err() != nil || g.atLimit() != nil {
			break
		}
		next <- spec
	}
	close(next)
	all.Wait()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	for _, spec := range specs {
		if !g.isDone(spec) {
			return g.atLimit()
		}
	}
	return nil
}

// atLimit is the error for a test that waits for the plan of the person. The runs that go on at that time come to
// their end, and no new one starts.
func (g *game) atLimit() error {
	g.lock.Lock()
	defer g.lock.Unlock()
	if g.limit == "" {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrPaused, g.limit)
}

// run does one run, again when it breaks.
func (g *game) run(ctx context.Context, spec Spec) error {
	if g.isDone(spec) {
		return nil
	}
	if g.isHopeless(spec) {
		return fmt.Errorf("%w: Claude Code stopped in the middle of task %s each time, and other runs worked", ErrOver, spec.Task)
	}
	failed := 0
	for spec.Try = g.tries(spec) + 1; spec.Try <= mostTries; {
		if err := ctx.Err(); err != nil {
			return err
		}
		if g.atLimit() != nil {
			return nil // round says it when the others are done.
		}
		r, err := g.do(ctx, spec)
		if err != nil {
			return err
		}
		r.Spec = spec
		switch r.Broken {
		case NotLocked, SawSecret:
			return errors.Join(isOpenLock(r), g.add(r))
		case Failed, NoResult:
			// The next runs would most likely fail in the same way, such as without a sign-in or enough memory.
			if err := g.add(r); err != nil {
				return err
			}
			failed++
			if g.noteFailed(true) >= mostFailed || failed >= mostFailed {
				return fmt.Errorf("%w: Claude Code can't go on: %s", ErrPaused, cmp.Or(r.Why, "it stopped in the middle of its runs"))
			}
			continue
		}
		g.noteFailed(false)
		if err := g.add(r); err != nil {
			return err
		}
		if r.Broken == "" {
			return nil
		}
		spec.Try++
	}
	return g.broke(spec)
}

// broke is the error for a run that broke each time, with the words of the last one.
func (g *game) broke(spec Spec) error {
	g.lock.Lock()
	defer g.lock.Unlock()
	why := ""
	for i := range g.results {
		if r := &g.results[i]; r.Task == spec.Task && r.With == spec.With && r.Number == spec.Number && !r.Broken.IsPause() {
			why = strings.TrimSpace(string(r.Broken) + " " + r.Why)
		}
	}
	return fmt.Errorf("%w: task %s broke %d times: %s", ErrOver, spec.Task, mostTries, why)
}

// noteFailed counts the runs in a row that Claude Code could not do.
func (g *game) noteFailed(isFailed bool) int {
	g.lock.Lock()
	defer g.lock.Unlock()
	g.failed++
	if !isFailed {
		g.failed = 0
	}
	return g.failed
}

func (g *game) add(r *Result) error {
	g.lock.Lock()
	defer g.lock.Unlock()
	if err := g.write(r); err != nil {
		return err
	}
	g.results = append(g.results, *r)
	if g.plan.Note != nil && r.Broken == "" {
		done := 0
		for i := range g.results {
			if g.results[i].Broken == "" {
				done++
			}
		}
		g.plan.Note(done, g.of)
	}
	if g.limit == "" {
		g.limit = r.Limit
	}
	return nil
}

// cut counts how often Claude Code stopped in the middle of a run.
func (g *game) cut(spec Spec) (n int) {
	g.lock.Lock()
	defer g.lock.Unlock()
	for i := range g.results {
		if r := &g.results[i]; r.Task == spec.Task && r.With == spec.With && r.Number == spec.Number && r.Broken == NoResult {
			n++
		}
	}
	return n
}

// isHopeless is true for a run that never came to its end in at least three starts, while others did after its first try.
func (g *game) isHopeless(spec Spec) bool {
	if g.cut(spec) < 3*mostFailed {
		return false
	}
	g.lock.Lock()
	defer g.lock.Unlock()
	first := slices.IndexFunc(g.results, func(r Result) bool { //nolint:gocritic // hugeParam: it is rare.
		return r.Task == spec.Task && r.With == spec.With && r.Number == spec.Number && r.Broken == NoResult
	})
	return slices.ContainsFunc(g.results[first:], func(r Result) bool { return r.Broken == "" }) //nolint:gocritic // As above.
}

// tries are those of a run that count. One that Claude Code could not do does not, so a test can always go on after it.
func (g *game) tries(spec Spec) (n int) {
	g.lock.Lock()
	defer g.lock.Unlock()
	for i := range g.results {
		if r := &g.results[i]; r.Task == spec.Task && r.With == spec.With && r.Number == spec.Number && !r.Broken.IsPause() {
			n++
		}
	}
	return n
}

func (g *game) isDone(spec Spec) bool {
	g.lock.Lock()
	defer g.lock.Unlock()
	for i := range g.results {
		if r := &g.results[i]; r.Task == spec.Task && r.With == spec.With && r.Number == spec.Number && r.Broken == "" {
			return true
		}
	}
	return false
}

// test has the results up to this number, in the form of the rule. Their order in the file does not matter.
func (g *game) test(number int) *verdict.Test {
	test := &verdict.Test{Tasks: make([]verdict.Task, len(g.plan.Tasks))}
	for i, name := range g.plan.Tasks {
		task := &test.Tasks[i]
		task.Without, task.With = make([]verdict.Run, number), make([]verdict.Run, number)
		for j := range g.results {
			r := &g.results[j]
			if r.Task != name || r.Number > number || r.Broken.IsPause() {
				continue
			}
			side, lost := task.Without, &test.LostWithout
			if r.With {
				side, lost = task.With, &test.LostWith
			}
			if r.Broken != "" {
				*lost++
				continue
			}
			side[r.Number-1] = verdict.Run{Passed: r.Passed, Opened: r.Opened, Cost: r.Work, Whole: r.Dollars}
		}
	}
	return test
}

// smallTest has all results in the form of the rule of the small test, and how many runs count. The tasks have
// different numbers of runs there.
func (g *game) smallTest() (test *verdict.Test, done int) {
	test = &verdict.Test{Tasks: make([]verdict.Task, len(g.plan.Tasks))}
	byNumber := slices.Clone(g.results)                                                               // A task has only one run at a time, but the order says so in one place.
	slices.SortStableFunc(byNumber, func(a, b Result) int { return cmp.Compare(a.Number, b.Number) }) //nolint:gocritic // hugeParam: a few.
	for i := range byNumber {
		r := &byNumber[i]
		if r.Broken.IsPause() {
			continue
		}
		task := &test.Tasks[slices.Index(g.plan.Tasks, r.Task)] // The head of the file says that it has the same tasks.
		side, lost := &task.Without, &test.LostWithout
		if r.With {
			side, lost = &task.With, &test.LostWith
		}
		if r.Broken != "" {
			*lost++
			continue
		}
		*side = append(*side, verdict.Run{Passed: r.Passed, Opened: r.Opened, Cost: r.Work, Whole: r.Dollars})
		done++
	}
	return test, done
}
