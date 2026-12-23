package skillsuite

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

const (
	mostTurns  = 40
	mostTime   = 10 * time.Minute
	openTurns  = 6
	openTime   = 2 * time.Minute
	openCalls  = 4
	resultName = "result.json"
	// overName has the reason why a test can't go on.
	overName = "over.txt"
)

// Agent does one run. It is Job.Start, or a scripted one in tests.
type Agent func(context.Context, *skilltest.Job) (*skilltest.Attempt, error)

// Claude does a run with the Claude Code of the person.
func Claude(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
	return job.Start(ctx)
}

// RunsIn is the folder for the copies of a test: in the home folder, in no project, and with a name that tells an
// agent nothing.
func RunsIn(home, folder string) string {
	if cache, err := os.UserCacheDir(); err == nil && strings.HasPrefix(cache, home+string(filepath.Separator)) {
		return filepath.Join(cache, hash(folder))
	}
	return filepath.Join(home, ".cache", hash(folder))
}

// Test is a suite that is ready to start.
type Test struct {
	Suite *Suite
	Skill *Skill
	Model string
	// Claude is the program of Claude Code.
	Claude string
	Home   string
	Person *skilltest.Person
	// Data is the folder of Continua, which no run may read, and Folder the one of this test in it.
	Data, Folder string
	// Runs is the folder of the copies. It is in the home folder, where Claude Code closes the rest for a run, and its
	// name tells the agent nothing.
	Runs   string
	AtOnce int
	// Thorough is for the long test, which also finds a small difference. The other one takes few runs and finds only
	// a large one.
	Thorough bool
	// Say gets a line about each step.
	Say func(string)
	Do  Agent

	project  string
	supplies *skilltest.Supplies
	release  func() error
	// lines show that a run without the skill saw it.
	lines []string
}

// Report is what a test came to. It is a file beside the test.
type Report struct {
	Skill      string    `json:"skill"`
	Project    string    `json:"project"`
	Promise    string    `json:"promise"`
	SkillMark  string    `json:"skill_mark"`
	SuiteMark  string    `json:"suite_mark"`
	Model      string    `json:"model"`
	Versions   []string  `json:"versions"`
	FinishedAt time.Time `json:"finished_at"`

	Verdict *Verdict `json:"verdict,omitempty"`
	Opening *Opening `json:"opening,omitempty"`

	Runs    int `json:"runs"`
	Broken  int `json:"broken"`
	Refused int `json:"refused"`
	// LockMatters is skilltest.Played.LockMatters of any round, or nil in a report from before it was looked at.
	LockMatters *bool   `json:"lock_matters,omitempty"`
	Dollars     float64 `json:"dollars"`

	// Others are the other skills that the agent opened. It is nil in a report from before they were counted.
	Others []OtherSkill `json:"others"`
	// TaskRunsWithout and TaskRunsWith are the runs that Others counts in.
	TaskRunsWithout int `json:"task_runs_without,omitempty"`
	TaskRunsWith    int `json:"task_runs_with,omitempty"`
}

// Verdict is the answer of a test in all its rounds.
type Verdict struct {
	Word    verdict.Word     `json:"word"`
	Reasons []verdict.Reason `json:"reasons,omitempty"`
	// First is the word of the first round, when a second one had to confirm it.
	First         verdict.Word  `json:"first,omitempty"`
	PassedWithout float64       `json:"passed_without"`
	PassedWith    float64       `json:"passed_with"`
	Low           float64       `json:"low"`
	High          float64       `json:"high"`
	ByChance      float64       `json:"by_chance"`
	Cost          *verdict.Cost `json:"cost,omitempty"`
	Tasks         []TaskCount   `json:"tasks"`
	// Small is there for a small test, which has no PassedWith, range, chance and cost.
	Small *verdict.SmallCount `json:"small,omitempty"`
}

// TaskCount has the passes of one task: in the last round of a thorough test, and in all of a small one.
type TaskCount struct {
	Name string `json:"name"`
	// RunsWithout and Runs are the runs without the skill and with it. A report from before the small test has only Runs.
	RunsWithout int `json:"runs_without,omitempty"`
	Runs        int `json:"runs"`
	Without     int `json:"without"`
	With        int `json:"with"`
	Opened      int `json:"opened"`
	// SameCheck says what each run wanted to have and did not, when all went wrong at the same check on both sides.
	SameCheck string `json:"same_check,omitempty"`
}

// OtherSkill says in how many runs of tasks the agent opened a skill that is not the one of the test.
type OtherSkill struct {
	Name    string `json:"name"`
	Without int    `json:"without"`
	With    int    `json:"with"`
}

// Opening is the answer of an opening check.
type Opening struct {
	*verdict.Opening
	Requests []RequestCount `json:"requests"`
}

// RequestCount says in how many runs the agent opened the skill for one request. Position is its place in the test.
type RequestCount struct {
	Position int                 `json:"position"`
	Kind     verdict.RequestKind `json:"kind"`
	Runs     int                 `json:"runs"`
	Opened   int                 `json:"opened"`
}

// hash is a short mark of some texts.
func hash(texts ...string) string {
	sum := sha256.New()
	for _, text := range texts {
		_, _ = fmt.Fprintf(sum, "%d\n%s", len(text), text)
	}
	return hex.EncodeToString(sum.Sum(nil)[:4])
}

// mark changes with each change of the test.
func (s *Suite) mark() string {
	text, err := json.Marshal(s)
	if err != nil { // It has only texts and numbers.
		return ""
	}
	return hash(string(text))
}

// Play does all runs of the test and writes the report. After a stop it goes on where it was.
func (t *Test) Play(ctx context.Context) (*Report, error) {
	before, err := skilltest.State(ctx, t.Suite.Project)
	if err != nil {
		return nil, err
	}
	r, err := t.playAll(ctx)
	switch {
	case errors.Is(err, skilltest.ErrOver):
		why := strings.TrimPrefix(err.Error(), skilltest.ErrOver.Error()+": ")
		return nil, errors.Join(err, os.WriteFile(filepath.Join(t.Folder, overName), []byte(why), 0o600), t.forgetProject())
	case err != nil:
		return nil, err
	}
	if after, err := skilltest.State(ctx, t.Suite.Project); err != nil {
		t.Say(fmt.Sprintf("Continua can't see if the project is as it was before the test: %v", err))
	} else if changed := skilltest.Changed(before, after); len(changed) > 0 {
		t.Say(fmt.Sprintf("This changed in your project while the test ran: %s. The runs work in copies, so it was most likely you or another "+
			"program, and the result still counts. If you know nothing about it, please tell the makers of Continua.", Plain(list(changed))))
	}
	r.FinishedAt = time.Now().UTC()
	if err := t.write(r); err != nil {
		return nil, err
	}
	if err := errors.Join(t.forgetProject(), takeAway(t.Runs)); err != nil {
		t.Say(fmt.Sprintf("Copies of the project are left: %v", err))
	}
	return r, nil
}

func (t *Test) playAll(ctx context.Context) (*Report, error) {
	r := &Report{Skill: t.Suite.Skill, Project: t.Suite.Project, Promise: t.Suite.Promise, SkillMark: t.Skill.Mark, SuiteMark: t.Suite.mark(), Model: t.Model, LockMatters: new(bool)}
	if t.Suite.isSmall(t.Thorough) {
		return r, t.small(ctx, r)
	}
	if len(t.Suite.Requests) > 0 {
		if err := t.openings(ctx, r); err != nil {
			return nil, err
		}
	}
	if len(t.Suite.Tasks) > 0 {
		if err := t.rounds(ctx, r); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (t *Test) write(r *Report) error {
	data, err := json.MarshalIndent(r, "", " ")
	if err != nil {
		return err
	}
	name := filepath.Join(t.Folder, resultName)
	if err := os.WriteFile(name+".half", data, 0o600); err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	return os.Rename(name+".half", name)
}

// plan is one part of the test, whose name is that of its file with results.
func (t *Test) plan(name string, tasks []string) *skilltest.Plan {
	isSmall := name == smallPart
	plan := &skilltest.Plan{
		Tasks: tasks, Seed: seedOf(t.Folder + name), AtOnce: t.AtOnce, Log: filepath.Join(t.Folder, name+".jsonl"),
		About: []string{name, filepath.Base(t.Folder)}, // Its name is made from all that must stay the same.
		Note:  t.sayProgress(parts[name], isSmall, time.Now()),
	}
	if isSmall {
		plan.Step = func(is *verdict.SmallCount, next []verdict.Next) {
			if text := stepText(is, len(tasks), next); text != "" {
				t.Say(text)
			}
		}
	}
	return plan
}

// pause is how long nothing is said about the runs. The first one says that they work.
const pause = 30 * time.Second

// smallPart is the only part of a small test.
const smallPart = "small"

// parts are the names of the parts of a test, which are those of their files, for the person.
var parts = map[string]string{"requests": "Opening check", "tasks-1": "First round", "tasks-2": "Second round", smallPart: "Small test"}

// sayProgress says now and then how many runs of a part are done, so that nobody thinks that the test hangs. A small test
// says itself why more runs follow, with stepText.
func (t *Test) sayProgress(part string, isSmall bool, began time.Time) func(done, of int) {
	last, before, goesOn := time.Time{}, 0, false
	return func(done, of int) {
		if of != before && before > 0 && !isSmall {
			t.Say(fmt.Sprintf("There is no clear answer after %d runs, so %d more follow.", before, of-before))
		}
		goesOn = goesOn || before == 0 && done > 1 // The time of the runs from before is not known.
		before = of
		if done < of && time.Since(last) < pause {
			return
		}
		last = time.Now()
		after := ""
		if !goesOn {
			after = ", after " + tookText(time.Since(began))
		}
		t.Say(fmt.Sprintf("%s: %d of %d runs are done%s.", part, done, of, after))
	}
}

// stepText says what a small test of n tasks has seen, and what it does next. The first step needs no word.
func stepText(is *verdict.SmallCount, n int, next []verdict.Next) string {
	now := next[0]
	switch {
	case now.Number == 1 && !now.With:
		return ""
	case now.Number == 1 && is.Held == 0:
		others := n - is.Right
		return fmt.Sprintf("%s went wrong without the skill. Now the same %s with it.", tasksOf(others, n), pick(others, "one", "ones"))
	case now.Number == 1:
		return fmt.Sprintf("The skill made the difference in %d tasks. Now the %s right without it, to see that it breaks nothing there.",
			is.Held, pick(is.Right, "one that was", fmt.Sprintf("%d that were", is.Right)))
	}
	side := "without"
	if now.With {
		side = "with"
	}
	return fmt.Sprintf("So far the skill made the difference in %d %s. Now the same %s again %s it, because it can be luck.",
		is.Held, pick(is.Held, "task", "tasks"), pick(is.Held, "one", "ones"), side)
}

func tookText(took time.Duration) string {
	if took < time.Minute {
		return fmt.Sprintf("%d seconds", int(took.Seconds()))
	}
	minutes := int(took.Minutes())
	if minutes == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", minutes)
}

func seedOf(text string) (seed uint64) {
	sum := sha256.Sum256([]byte(text))
	for _, b := range sum[:8] {
		seed = seed<<8 | uint64(b)
	}
	return seed
}

func (s *Suite) taskNames() []string {
	names := make([]string, 0, len(s.Tasks))
	for i := range s.Tasks {
		names = append(names, s.Tasks[i].Name)
	}
	return names
}

// small does the runs of a small test.
func (t *Test) small(ctx context.Context, r *Report) error {
	names := t.Suite.taskNames()
	played, err := t.plan(smallPart, names).PlaySmall(ctx, func(ctx context.Context, spec skilltest.Spec) (*skilltest.Result, error) {
		return t.task(ctx, smallPart, spec)
	})
	if err != nil {
		return err
	}
	r.count(played.Results)
	r.countOthers(played.Results)
	r.Verdict = &Verdict{
		Word: played.Word, Reasons: played.Reasons, PassedWithout: played.PassedWithout, Tasks: t.Suite.countTasks(played.Results), Small: played.Small,
	}
	*r.LockMatters = played.LockMatters
	return nil
}

func (t *Test) rounds(ctx context.Context, r *Report) error {
	names := t.Suite.taskNames()
	round := func(name string, look func(*verdict.Test) (*verdict.Verdict, error), looks ...int) (*skilltest.Played, error) {
		plan := t.plan(name, names)
		plan.Look, plan.Looks = look, looks
		played, err := plan.Play(ctx, func(ctx context.Context, spec skilltest.Spec) (*skilltest.Result, error) {
			return t.task(ctx, name, spec)
		})
		if err == nil {
			r.count(played.Results)
			r.countOthers(played.Results)
			*r.LockMatters = *r.LockMatters || played.LockMatters
		}
		return played, err
	}
	played, err := round("tasks-1", verdict.First, 2, 3, 4)
	if err != nil {
		return err
	}
	first := verdict.Word("")
	if played.Word == verdict.Helps || played.Word == verdict.Hurts {
		first = played.Word
		t.Say("The first round has a clear result. New runs have to show it again before it counts.")
		if played, err = round("tasks-2", func(test *verdict.Test) (*verdict.Verdict, error) { return verdict.Confirm(test, first, 1) }, 2, 4); err != nil {
			return err
		}
	}
	r.Verdict = &Verdict{
		Word: played.Word, Reasons: played.Reasons, First: first, PassedWithout: played.PassedWithout, PassedWith: played.PassedWith,
		Low: played.Low, High: played.High, ByChance: min(played.ByChanceHelps, played.ByChanceHurts), Cost: played.Cost,
		Tasks: t.Suite.countTasks(played.Results),
	}
	return nil
}

func (s *Suite) countTasks(results []skilltest.Result) []TaskCount {
	counts := make([]TaskCount, 0, len(s.Tasks))
	for i := range s.Tasks {
		task := &s.Tasks[i]
		count, checks := TaskCount{Name: task.Name}, map[int]bool{}
		for j := range results {
			one := &results[j]
			if one.Task != task.Name || one.Broken != "" {
				continue
			}
			checks[one.FailedCheck] = true // It is 0 when it passed.
			if one.With {
				count.Runs++
				count.With += number(one.Passed)
				count.Opened += number(one.Opened)
			} else {
				count.RunsWithout++
				count.Without += number(one.Passed)
			}
		}
		if count.Runs > 0 && count.RunsWithout > 0 && len(checks) == 1 {
			for place := range checks {
				if place > 0 && place <= len(task.Checks) {
					count.SameCheck = task.Checks[place-1].Text()
				}
			}
		}
		counts = append(counts, count)
	}
	return counts
}

// countOthers adds the runs of tasks. Those of an opening check stop before the work.
func (r *Report) countOthers(results []skilltest.Result) {
	if r.Others == nil {
		r.Others = []OtherSkill{}
	}
	for i := range results {
		one := &results[i]
		if one.Broken != "" {
			continue
		}
		r.TaskRunsWith += number(one.With)
		r.TaskRunsWithout += number(!one.With)
		for _, name := range one.Others {
			at := slices.IndexFunc(r.Others, func(is OtherSkill) bool { return is.Name == name })
			if at < 0 {
				at, r.Others = len(r.Others), append(r.Others, OtherSkill{Name: name})
			}
			r.Others[at].With += number(one.With)
			r.Others[at].Without += number(!one.With)
		}
	}
	slices.SortStableFunc(r.Others, func(a, b OtherSkill) int {
		return cmp.Or(cmp.Compare(b.Without, a.Without), cmp.Compare(b.With, a.With), cmp.Compare(a.Name, b.Name))
	})
}

func number(is bool) int {
	if is {
		return 1
	}
	return 0
}

func (t *Test) openings(ctx context.Context, r *Report) error {
	names, kinds := make([]string, 0, len(t.Suite.Requests)), map[string]verdict.RequestKind{}
	for i := range t.Suite.Requests {
		name := strconv.Itoa(i + 1)
		names, kinds[name] = append(names, name), t.Suite.Requests[i].Kind
	}
	opened, err := t.plan("requests", names).Openings(ctx, kinds, func(ctx context.Context, spec skilltest.Spec) (*skilltest.Result, error) {
		position, err := strconv.Atoi(spec.Task)
		if err != nil {
			return nil, err
		}
		job := &skilltest.Job{Prompt: t.Suite.Requests[position-1].Ask, MaxTurns: openTurns, Limit: openTime, OnlyOpening: openCalls}
		return t.one(ctx, "requests", spec, job, nil)
	})
	if err != nil {
		return err
	}
	r.count(opened.Results)
	r.Opening = &Opening{Opening: opened.Opening}
	for i, name := range names {
		count := RequestCount{Position: i + 1, Kind: kinds[name]}
		for j := range opened.Results {
			if one := &opened.Results[j]; one.Task == name && one.Broken == "" {
				count.Runs++
				count.Opened += number(one.Opened)
			}
		}
		r.Opening.Requests = append(r.Opening.Requests, count)
	}
	return nil
}

func (r *Report) count(results []skilltest.Result) {
	versions := map[string]bool{}
	for _, version := range r.Versions {
		versions[version] = true
	}
	for i := range results {
		one := &results[i]
		r.Runs++
		r.Broken += number(one.Broken != "")
		r.Refused += one.Refused
		r.Dollars += one.Dollars
		if one.Version != "" {
			versions[one.Version] = true
		}
	}
	r.Versions = slices.Sorted(maps.Keys(versions))
}

func (t *Test) task(ctx context.Context, round string, spec skilltest.Spec) (*skilltest.Result, error) {
	i := slices.IndexFunc(t.Suite.Tasks, func(task Task) bool { return task.Name == spec.Task })
	if i < 0 {
		return nil, fmt.Errorf("there is no task %s", spec.Task)
	}
	task := &t.Suite.Tasks[i]
	return t.one(ctx, round, spec, &skilltest.Job{Prompt: task.Ask, MaxTurns: mostTurns, Limit: mostTime}, task)
}

// kept is what stays of a run in the folder of Continua, so that a person can look why it passed or failed.
type kept struct {
	skilltest.Spec
	Failed  string            `json:"failed,omitempty"`
	Changed map[string]string `json:"changed,omitempty"`
	Gone    []string          `json:"gone,omitempty"`
	Answer  string            `json:"answer,omitempty"`
}

// one does a run in a fresh copy, grades it and takes the copy away.
func (t *Test) one(ctx context.Context, round string, spec skilltest.Spec, job *skilltest.Job, task *Task) (*skilltest.Result, error) {
	if err := t.isSameSkill(); err != nil {
		return nil, err
	}
	place := hash(t.Folder, round, fmt.Sprint(spec))
	folder := filepath.Join(t.Runs, hash(place, rand.Text())) // Nothing that an earlier run left behind can write here.
	defer func() { _ = takeAway(folder) }()
	leftOut := ""
	if !spec.With {
		leftOut = t.Suite.Skill
	}
	run := filepath.Join(folder, "copy")
	if _, err := skilltest.Copy(ctx, t.project, run, leftOut); err != nil {
		return nil, err
	}
	before, err := filesOf(run, t.supplies.Packages...)
	if err != nil {
		return nil, err
	}
	if err := t.supplies.Fill(ctx, run); err != nil {
		return nil, err
	}
	job.Claude, job.Model, job.Out = t.Claude, t.Model, filepath.Join(folder, "out")
	job.Lock = t.lock(run, spec.With)
	job.Expect = skilltest.Expect{Skill: t.Suite.Skill, With: spec.With, Model: t.Model, Lines: t.lines}
	a, err := t.Do(ctx, job)
	if err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx) // This run is done.
	if err := t.isSameSkill(); err != nil {
		return nil, err
	}
	stays := &kept{Spec: spec, Answer: a.Answer}
	passed, check := false, 0
	if task != nil {
		o, err := outcomeOf(ctx, t.project, run, before, t.supplies.Packages, task.Checks)
		if err != nil {
			return nil, err
		}
		if stays.Failed, check = task.firstFailed(o); a.End != skilltest.EndDone {
			stays.Failed, check = "it did not come to its end: "+string(a.End), 0
		}
		passed = stays.Failed == ""
		stays.Changed, stays.Gone = o.changed, sorted(o.gone)
	}
	if a.Broken != skilltest.SawSecret {
		if err := t.keep(place, spec.Try, stays); err != nil {
			return nil, err
		}
	}
	return &skilltest.Result{
		Passed: passed, FailedCheck: check, Opened: a.Opened, Folder: place, Version: a.Version, Refused: a.Refused, Dollars: a.Dollars, Work: a.Work,
		End: a.End, Broken: a.Broken, Why: a.Why, Limit: a.Limit, KnowsLimit: a.KnowsLimit, Others: a.Others,
	}, nil
}

func (t *Test) keep(place string, try int, stays *kept) error {
	folder := filepath.Join(t.Folder, "runs")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return fmt.Errorf("keep what the run made: %w", err)
	}
	var text bytes.Buffer
	encoder := json.NewEncoder(&text)
	encoder.SetEscapeHTML(false) // Hide would not know a secret with an & in it.
	if err := encoder.Encode(stays); err != nil {
		return err
	}
	data, _ := t.Person.Hide(text.Bytes())
	if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("%s-%d.json", place, try)), data, 0o600); err != nil {
		return fmt.Errorf("keep what the run made: %w", err)
	}
	return nil
}
