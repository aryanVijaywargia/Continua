package changetest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/shell"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

const (
	mostTurns = 60
	mostTime  = 15 * time.Minute

	lockName   = "lock"
	planName   = "plan.json"
	logName    = "runs.jsonl"
	resultName = "result.json"
	overName   = "over.txt"
)

// plan is what must stay the same while a test goes on.
type plan struct {
	Model    string    `json:"model"`
	Line     string    `json:"line"`
	Requests []Request `json:"requests"`
	// Faults are those of the offer: what the sessions show can change while the test waits.
	Faults []coding.Fault `json:"faults"`
	// LeftOut are the tasks whose check could not pass.
	LeftOut []LeftOut `json:"left_out,omitempty"`
}

// Prepare gets the copies ready that the runs start from. A test that was stopped goes on with its own requests. After a
// finished one its report comes back, and isAgain starts a new one instead. No other process can use the test until Close.
func (t *Test) Prepare(ctx context.Context, isAgain bool) (*Report, error) {
	if err := t.canStart(ctx); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(t.Folder, 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the test: %w", err)
	}
	var err error
	if t.release, err = skilltest.Hold(filepath.Join(t.Folder, lockName)); err != nil {
		return nil, err
	}
	last, err := lastStart(t.Folder)
	if err != nil {
		return nil, err
	}
	t.started = filepath.Join(t.Folder, strconv.Itoa(max(last, 1)))
	report, why, err := endOf(t.started)
	if report != nil && report.Line != t.line() {
		report, why = nil, "it was for another line"
		isAgain = true
	}
	switch {
	case err != nil:
		return nil, err
	case report != nil && !isAgain:
		return report, nil
	case why != "" && !isAgain:
		return nil, fmt.Errorf("%w: %s", skilltest.ErrOver, why)
	case report != nil, why != "":
		t.started = filepath.Join(t.Folder, strconv.Itoa(last+1))
	}
	if err := skilltest.TakeAway(t.Runs); err != nil { // Copies from a test that was killed.
		return nil, err
	}
	return nil, t.goOn(ctx, isAgain) //nolint:nilnil // There is no report yet.
}

func (t *Test) canStart(ctx context.Context) error {
	if err := t.canHold(ctx, t.Change, t.Runs); err != nil {
		return err
	}
	if _, err := skilltest.State(ctx, t.Change.Project); err != nil {
		return fmt.Errorf("%w: the project needs Git and at least one commit: %w", ErrNoTest, err)
	}
	return nil
}

// lastStart is the number of the last start of a test, or 0.
func lastStart(folder string) (last int, err error) {
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, fmt.Errorf("read the folder of the test: %w", err)
	}
	for _, entry := range entries {
		if n, err := strconv.Atoi(entry.Name()); err == nil {
			last = max(last, n)
		}
	}
	return last, nil
}

// endOf is the report of a finished start, or why it can't go on, or nothing.
func endOf(started string) (report *Report, why string, err error) {
	data, err := os.ReadFile(filepath.Join(started, resultName)) //nolint:gosec // G304: in the folder of Continua.
	if err == nil {
		report = &Report{}
		if json.Unmarshal(data, report) != nil || report.Verdict == nil {
			return nil, "the file with its result is damaged", nil
		}
		return report, "", nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		data, err = os.ReadFile(filepath.Join(started, overName)) //nolint:gosec // G304: as above.
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	return nil, string(data), err
}

// goOn takes the requests, the model and the copies of a start that has runs, or makes new ones. With isAgain another model
// starts a new test.
func (t *Test) goOn(ctx context.Context, isAgain bool) error {
	now := plan{Model: t.Model, Line: t.line(), Requests: t.Requests, Faults: t.Faults}
	data, err := os.ReadFile(filepath.Join(t.started, planName)) //nolint:gosec // G304: in the folder of Continua.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read the test: %w", err)
	}
	if err == nil {
		var was plan
		done, err := t.done()
		if err != nil {
			return err
		}
		isPlan := done > 0 && json.Unmarshal(data, &was) == nil
		if isPlan && isAgain && (was.Model != now.Model || slices.ContainsFunc(was.Requests, func(r Request) bool { return t.isSkipped(&r) })) {
			number, err := strconv.Atoi(filepath.Base(t.started))
			if err != nil {
				return err
			}
			t.replaces, t.started, isPlan = t.started, filepath.Join(t.Folder, strconv.Itoa(number+1)), false
		}
		if isPlan {
			if was.Line != now.Line {
				return t.over("it was for another line")
			}
			for i := range was.Requests {
				r := &was.Requests[i]
				if _, err := os.Stat(t.base(r, false)); err != nil {
					return t.over("its copies of the project are gone, or another version of Continua made them")
				}
				if t.isSkipped(r) {
					return fmt.Errorf("%w: the test from before has the task %s. --again starts a new one without it", ErrNoTest, r.ID())
				}
				if r.Change != "" {
					if r.text = skilltest.ChangeText(ctx, t.Change.Project, r.Change); r.text == "" {
						return t.over("one of its commits is not in the project any more")
					}
					continue
				}
				if r.text = t.prompts[r.Session]; r.text == "" {
					return t.over("the text of one of its requests is not stored any more")
				}
			}
			t.Requests, t.Faults, t.Model, t.leftOut = was.Requests, was.Faults, was.Model, was.LeftOut
			text := fmt.Sprintf("This goes on with the test from before: %d runs are done.", done)
			if was.Model != now.Model {
				text += fmt.Sprintf(" It stays with %s, because it began with that.", was.Model)
			}
			t.Say(text)
			return t.supply(ctx, t.Requests)
		}
	}
	if err := canBeWithout(t.Change); err != nil { // Nobody looked yet when a paused test was there.
		return err
	}
	if err := skilltest.TakeAway(t.started); err != nil { // From a start that did no run.
		return err
	}
	if err := os.MkdirAll(t.started, 0o700); err != nil {
		return fmt.Errorf("make the folder of the test: %w", err)
	}
	if err := t.choose(ctx, isAgain); err != nil {
		return err
	}
	now.Requests, now.LeftOut = t.Requests, t.leftOut
	if data, err = json.Marshal(&now); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(t.started, planName), data, 0o600)
}

// over notes that a start can't go on.
func (t *Test) over(why string) error {
	return errors.Join(fmt.Errorf("%w: %s", skilltest.ErrOver, why), end(t.started, why), skilltest.TakeAway(t.Runs))
}

func end(started, why string) error {
	return errors.Join(os.WriteFile(filepath.Join(started, overName), []byte(why), 0o600), forget(started))
}

// forget takes away the copies that the runs of a start begin with.
func forget(started string) error {
	copies, err := filepath.Glob(filepath.Join(started, "project-*"))
	errs := append(make([]error, 0, len(copies)+1), err)
	for _, folder := range copies {
		errs = append(errs, skilltest.TakeAway(folder))
	}
	return errors.Join(errs...)
}

// key is the name of a request in the folders of the test.
func (r *Request) key() string { return hash(r.Change, r.Session) }

// base is the copy that the runs of a request start from.
func (t *Test) base(request *Request, with bool) string {
	return filepath.Join(t.started, fmt.Sprintf("project-%s-%t", request.key(), with))
}

// copyProject makes the two copies for a request. They are the same but for the line.
func (t *Test) copyProject(ctx context.Context, request *Request) error {
	without, with := t.base(request, false), t.base(request, true)
	copied, err := skilltest.CopyOld(ctx, t.Change.Project, request.Commit, without)
	if err != nil {
		return err
	}
	if len(copied.LeftOut) > 0 {
		t.sayOnce("Files that can hold a secret, or lead out of the project, are not in the copies.")
	}
	if data, isIn := skilltest.NameIn(t.Change.Project, t.Data); isIn {
		if _, err := os.Lstat(filepath.Join(without, filepath.FromSlash(data))); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: a copy of the project has the folder %s, where the data of Continua is", ErrNoTest, data)
		}
	}
	name, err := nameOfFile(t.Change)
	if err != nil {
		return err
	}
	if err := takeOut(t.Change, without, name); err != nil {
		return err
	}
	if _, err := skilltest.Copy(ctx, without, with, ""); err != nil {
		return err
	}
	if err := agentsetup.Advice(with, filepath.Join(with, name), t.Change.Name).Apply(); err != nil {
		return fmt.Errorf("put the line into the copy: %w", err)
	}
	// Git can ignore the file, and then it would not be in the copies of this copy.
	return skilltest.Commit(ctx, with)
}

// isAsPlanned reports whether the line is in a copy when it has to be, and only then.
func (t *Test) isAsPlanned(folder string, with bool) (bool, error) {
	name, err := filepath.Rel(t.Change.Project, t.Change.Edit.File)
	if err != nil {
		return false, err
	}
	text, err := os.ReadFile(filepath.Join(folder, name)) //nolint:gosec // G304: in the copy.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("look for the line in the copy: %w", err)
	}
	return strings.Contains(string(text), t.line()) == with, nil
}

// supply finds the packages for each request, because an older project can need others.
func (t *Test) supply(ctx context.Context, requests []Request) error {
	t.sayOnce("Getting the packages that the project needs. This can take a minute.")
	if t.supplies == nil {
		t.supplies, t.gets = map[string]*skilltest.Supplies{}, map[string][]string{}
	}
	for i := range requests {
		if i > 0 {
			t.Say(fmt.Sprintf("The packages for task %d of %d.", i+1, len(requests)))
		}
		s, err := skilltest.Supply(ctx, t.Change.Project, t.base(&requests[i], false), t.Home, t.packages(&requests[i]), "", "")
		if err != nil {
			return err
		}
		t.supplies[requests[i].key()] = s
		for _, text := range []string{join("To build and test the project the runs also get", s.About), join("What the runs do not get, on both sides", s.Missing)} {
			if text != "" {
				t.sayOnce(text)
				t.gets[requests[i].key()] = append(t.gets[requests[i].key()], text)
			}
		}
	}
	return nil
}

// packages is the folder of the packages for a request.
func (t *Test) packages(request *Request) string {
	return filepath.Join(t.Runs, hash(t.started, request.key()))
}

// sayOnce says what is true for several requests.
func (t *Test) sayOnce(text string) {
	if !slices.Contains(t.said, text) {
		t.said = append(t.said, text)
		t.Say(text)
	}
}

func join(what string, names []string) string {
	if len(names) == 0 {
		return ""
	}
	return what + ": " + strings.Join(names, ", ") + "."
}

// Close lets other processes use the test. What Prepare made goes away when no run was done after it.
func (t *Test) Close() error {
	if t.release == nil {
		return nil
	}
	defer func() { _ = t.release() }()
	if t.started == "" {
		return nil
	}
	t.Say("Taking the copies away. This can take some seconds.")
	if done, err := t.done(); err != nil || done > 0 {
		return errors.Join(err, takeAway(t.Runs))
	}
	return takeAway(t.started, t.Runs)
}

// takeAway deletes folders of copies. It takes the folders in them at the same time, because each can have the packages of
// a project.
func takeAway(folders ...string) error {
	var all []string
	for _, folder := range folders {
		if info, err := os.Lstat(folder); err != nil || !info.IsDir() { // What a link leads to is not a copy.
			continue
		}
		in, err := os.ReadDir(folder)
		if err != nil {
			return fmt.Errorf("look into the copies: %w", err)
		}
		for _, one := range in {
			all = append(all, filepath.Join(folder, one.Name()))
		}
	}
	errs, group := make([]error, len(all)), sync.WaitGroup{}
	for i := range all {
		group.Go(func() { errs[i] = skilltest.TakeAway(all[i]) })
	}
	group.Wait()
	for _, folder := range folders {
		errs = append(errs, skilltest.TakeAway(folder))
	}
	return errors.Join(errs...)
}

// done counts the runs of this start that count.
func (t *Test) done() (n int, err error) { return runsIn(t.started) }

func runsIn(started string) (n int, err error) {
	data, err := os.ReadFile(filepath.Join(started, logName)) //nolint:gosec // G304: in the folder of Continua.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, fmt.Errorf("read the results: %w", err)
	}
	_, results, _ := bytes.Cut(data, []byte("\n")) // The first line says which test it is.
	for line := range bytes.Lines(results) {
		var r skilltest.Result
		if json.Unmarshal(line, &r) == nil && r.Broken == "" {
			n++
		}
	}
	return n, nil
}

// Play does the runs and writes the report. After a stop it goes on where it was.
func (t *Test) Play(ctx context.Context) (*Report, error) {
	if err := t.makeReady(ctx); err != nil {
		return nil, err
	}
	before, err := skilltest.State(ctx, t.Change.Project)
	if err != nil {
		return nil, err
	}
	if t.replaces != "" { // Only now the person said yes.
		if err := end(t.replaces, "you started a new one"); err != nil {
			return nil, err
		}
	}
	names := make([]string, len(t.Requests))
	for i := range names {
		names[i] = strconv.Itoa(i + 1)
	}
	seed := sha256.Sum256([]byte(t.started))
	play := &skilltest.Plan{
		Tasks: names, Seed: uint64(seed[0])<<8 | uint64(seed[1]), AtOnce: t.AtOnce, Log: filepath.Join(t.started, logName),
		About: []string{t.Model, hash(t.line())}, Note: t.progress(),
	}
	results, err := play.PlayNext(ctx, t.one, func(results []skilltest.Result) (specs []skilltest.Spec) {
		_, next := verdict.Change(pairsOf(len(names), results), len(t.Faults) > 0)
		if len(results) > 0 && len(next) > 0 && next[0].Number > 1 {
			t.Say("A task went wrong with the line and right without it. Both run again, because it can be chance.")
		}
		for _, n := range next {
			specs = append(specs, skilltest.Spec{Task: names[n.Task], With: n.With, Number: n.Number})
		}
		return specs
	})
	if errors.Is(err, skilltest.ErrOver) {
		return nil, t.over(strings.TrimPrefix(err.Error(), skilltest.ErrOver.Error()+": "))
	}
	if err != nil {
		return nil, err
	}
	if after, err := skilltest.State(ctx, t.Change.Project); err == nil {
		if changed := skilltest.Changed(before, after); len(changed) > 0 {
			t.Say(fmt.Sprintf("%d files changed in your project while the test ran. The runs work in copies, so it was most likely you or another program.", len(changed)))
		}
	}
	r := t.report(results)
	data, err := json.MarshalIndent(r, "", " ")
	if err != nil {
		return nil, err
	}
	name := filepath.Join(t.started, resultName)
	if err := errors.Join(os.WriteFile(name+".half", data, 0o600), os.Rename(name+".half", name)); err != nil {
		return nil, fmt.Errorf("write the result: %w", err)
	}
	if err := errors.Join(t.noteStart(false), forget(t.started), skilltest.TakeAway(t.Runs)); err != nil {
		t.Say(fmt.Sprintf("Copies of the project are left: %v", err))
	}
	return r, nil
}

// progress says now and then how many runs are done.
func (t *Test) progress() func(done, of int) {
	last := time.Time{}
	return func(done, of int) {
		if done < of && time.Since(last) < 30*time.Second {
			return
		}
		last = time.Now()
		t.Say(fmt.Sprintf("%d of %d runs are done.", done, of))
	}
}

// pairsOf puts the runs of each request together. The number of a run is its place on its side.
func pairsOf(requests int, results []skilltest.Result) []verdict.ChangePair {
	pairs := make([]verdict.ChangePair, requests)
	sorted := slices.Clone(results)
	slices.SortStableFunc(sorted, func(a, b skilltest.Result) int { return cmp.Compare(a.Number, b.Number) }) //nolint:gocritic // hugeParam: a few.
	for i := range sorted {
		r := &sorted[i]
		at, err := strconv.Atoi(r.Task)
		if err != nil || at < 1 || at > requests || r.Broken != "" {
			continue
		}
		side := &pairs[at-1].Without
		if r.With {
			side = &pairs[at-1].With
		}
		*side = append(*side, verdict.ChangeRun{Right: r.Passed, Wrong: !r.Passed && !r.Unclear, Problems: r.Problems})
	}
	return pairs
}

// one does a run in a fresh copy and takes the copy away.
func (t *Test) one(ctx context.Context, spec skilltest.Spec) (*skilltest.Result, error) {
	number, err := strconv.Atoi(spec.Task)
	if err != nil || number < 1 || number > len(t.Requests) {
		return nil, fmt.Errorf("there is no request %s", spec.Task)
	}
	job, done, err := t.job(ctx, &t.Requests[number-1], spec.With)
	defer done()
	if err != nil {
		return nil, err
	}
	run := job.Lock.Run
	if isIt, err := t.isAsPlanned(run, spec.With); err != nil || !isIt {
		return nil, errors.Join(err, errors.New("the copy of the project does not have the instructions that this run needs, so no run was started"))
	}
	a, err := t.Do(ctx, job)
	if err != nil {
		return nil, err
	}
	r := &skilltest.Result{
		Version: a.Version, Refused: a.Refused, Dollars: a.Dollars, Work: a.Work, End: a.End, Broken: a.Broken, Why: a.Why, Limit: a.Limit, KnowsLimit: a.KnowsLimit,
		Read: a.Tokens.Input + a.Tokens.CacheRead + a.Tokens.CacheWrite,
	}
	t.grade(r, a, run)
	return r, nil
}

// job makes a run in a fresh copy ready. done takes the copy away.
func (t *Test) job(ctx context.Context, request *Request, with bool) (_ *skilltest.Job, done func(), err error) {
	folder := filepath.Join(t.Runs, hash(t.started, rand.Text())) // Its name tells the agent nothing.
	done = func() { _ = skilltest.TakeAway(folder) }
	run, supplies := filepath.Join(folder, "copy"), t.supplies[request.key()]
	if _, err := skilltest.Copy(ctx, t.base(request, with), run, ""); err != nil {
		return nil, done, err
	}
	if err := supplies.Fill(ctx, run); err != nil {
		return nil, done, err
	}
	return &skilltest.Job{
		Claude: t.Claude, Model: t.Model, Prompt: request.prompt(), Out: filepath.Join(folder, "out"), MaxTurns: mostTurns, Limit: mostTime,
		Lock:   &skilltest.Lock{Run: run, Home: t.Home, Person: t.Person, Closed: []string{t.Change.Project, t.Data}, Supplies: supplies},
		Expect: skilltest.Expect{With: with, Model: t.Model, Lines: []string{t.line()}},
	}, done, nil
}

// grade says from the calls of a run how it went.
func (t *Test) grade(r *skilltest.Result, a *skilltest.Attempt, run string) {
	work, isDone := &coding.Work{}, a.End == skilltest.EndDone && a.Broken == ""
	r.Problems = make([]verdict.Shown, len(t.Faults))
	for _, call := range a.Calls {
		output, code := exitCode(call)
		one := &coding.FaultCall{Tool: call.Tool, Line: call.Line, File: call.File, Output: output, Failed: call.Failed, ExitCode: code}
		for i := range t.Faults {
			switch {
			case t.Faults[i].CameUp(one, t.Change.Project, run):
				r.Problems[i] = verdict.Present
			case r.Problems[i] == verdict.Unknown && isDone && t.Faults[i].CouldShow(one):
				r.Problems[i] = verdict.Absent
			}
		}
		var check shell.Verdict
		if call.Line != "" {
			if is := shell.Parse(call.Line).Check(shell.Result{Output: output, Marked: call.Failed, ExitCode: code}); is != nil {
				check = is.Verdict
			}
		}
		work.Did(call.Tool, call.Line, !call.Failed, check)
	}
	r.Passed = a.End == skilltest.EndDone && work.Changed && work.Check == shell.Passed
	switch {
	case r.Broken == skilltest.Stopped, r.Broken == skilltest.Refused:
		// An old request can be too much for one run. That is no reason to stop the others.
		r.Broken, r.Passed, r.Unclear = "", false, true
	case !r.Passed && a.Refused > 0: // The lock can be why.
		r.Unclear = true
	case a.End == skilltest.EndDone && work.Changed && work.Check == "": // No check says if it is right.
		r.Unclear = true
	}
}

// exitCode takes the first line of the output of a command that failed, which Claude Code adds.
func exitCode(call *skilltest.Call) (output string, code *int) {
	line, rest, _ := strings.Cut(call.Output, "\n")
	number, isCode := strings.CutPrefix(line, "Exit code ")
	if n, err := strconv.Atoi(strings.TrimSpace(number)); call.Line != "" && call.Failed && isCode && err == nil {
		return rest, &n
	}
	return call.Output, nil
}

func hash(texts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(texts, "\n")))
	return fmt.Sprintf("%x", sum[:4])
}
