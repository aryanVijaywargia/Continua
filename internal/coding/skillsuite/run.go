package skillsuite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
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
	// Say gets a line about each step.
	Say func(string)
	Do  Agent

	project string
	// lines show that a run without the skill saw it.
	lines []string
}

// Report is what a test came to. It is a file beside the test.
type Report struct {
	Skill      string    `json:"skill"`
	Project    string    `json:"project"`
	Promise    string    `json:"promise"`
	SkillMark  string    `json:"skill_mark"`
	Model      string    `json:"model"`
	Versions   []string  `json:"versions"`
	FinishedAt time.Time `json:"finished_at"`

	Verdict *Verdict `json:"verdict,omitempty"`
	Opening *Opening `json:"opening,omitempty"`

	Runs    int     `json:"runs"`
	Broken  int     `json:"broken"`
	Refused int     `json:"refused"`
	Dollars float64 `json:"dollars"`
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
}

// TaskCount has the passes of one task in the last round.
type TaskCount struct {
	Name    string `json:"name"`
	Runs    int    `json:"runs"`
	Without int    `json:"without"`
	With    int    `json:"with"`
	Opened  int    `json:"opened"`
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

// isModel is for the full name of a model. Behind a short one can be another model tomorrow.
var isModel = regexp.MustCompile(`^claude-[a-z0-9.-]*\d[a-z0-9.-]*$`)

// Prepare makes the copy of the project that all runs start from, and proves the checks on it. A test that was stopped
// goes on with the copy that it has. With isAgain it starts anew, also after one that can't go on. Without it, the
// report of a finished test comes back.
func (t *Test) Prepare(ctx context.Context, isAgain bool) (*Report, error) {
	if !isModel.MatchString(t.Model) {
		return nil, fmt.Errorf("%q is not the full name of a model, such as claude-opus-5-6", t.Model)
	}
	for _, folder := range []string{t.Data, t.Runs, t.Home} {
		if isIn(t.Suite.Project, folder) { // The copies would have the answers, or each other.
			return nil, fmt.Errorf("%w: the project %s has %s in it", ErrSuite, t.Suite.Project, folder)
		}
	}
	report, err := t.choose(isAgain)
	if err != nil || report != nil {
		return report, err
	}
	if err := os.MkdirAll(t.Folder, 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the test: %w", err)
	}
	if isStarted, err := t.isStarted(); err != nil {
		return nil, err
	} else if !isStarted { // A copy from an earlier look can be older than the project.
		if err := t.copyProject(ctx); err != nil {
			return nil, err
		}
	}
	if err := t.Suite.Prove(t.project); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(t.Runs, 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the runs: %w", err)
	}
	// What the side without the skill starts from. It also fails when the skill can't be taken out.
	without := filepath.Join(t.Runs, hash(t.Folder, "without"))
	if err := takeAway(without); err != nil {
		return nil, err
	}
	defer func() { _ = takeAway(without) }()
	if _, err := skilltest.Copy(ctx, t.project, without, t.Suite.Skill); err != nil {
		return nil, err
	}
	if err := (&skilltest.Lock{Run: without, Home: t.Home, Person: t.Person}).Check(); err != nil {
		return nil, err
	}
	t.lines, err = t.Skill.linesIn(ctx, without)
	return nil, err
}

// choose finds the folder of the runs. Each new start has its own, whose name is made from all that must stay the same.
func (t *Test) choose(isAgain bool) (*Report, error) {
	text, err := json.Marshal(t.Suite)
	if err != nil {
		return nil, err
	}
	root := t.Folder
	place := func(n int) {
		t.Folder = filepath.Join(root, hash(string(text), t.Skill.Mark, t.Model, strconv.Itoa(n)))
		t.project = filepath.Join(t.Folder, "project")
	}
	last := 0
	for n := 1; ; n++ {
		place(n)
		isStarted, err := t.isStarted()
		if err != nil {
			return nil, err
		}
		if !isStarted {
			break
		}
		last = n
	}
	if last == 0 {
		return nil, nil //nolint:nilnil // There is no report yet.
	}
	place(last)
	data, err := os.ReadFile(filepath.Join(t.Folder, resultName)) //nolint:gosec // G304: in the folder of Continua.
	isFinished := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the last result: %w", err)
	}
	if isFinished && !isAgain {
		report := &Report{}
		return report, json.Unmarshal(data, report)
	}
	if _, err := os.Stat(t.project); isAgain || errors.Is(err, fs.ErrNotExist) {
		if err := takeAway(t.project); err != nil { // Nothing goes on from there.
			return nil, err
		}
		place(last + 1)
	}
	return nil, nil //nolint:nilnil // As above.
}

// isIn says if path is the folder or in it.
func isIn(folder, path string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && filepath.IsLocal(rel)
}

// isStarted is true when the test has results.
func (t *Test) isStarted() (bool, error) {
	logs, err := filepath.Glob(filepath.Join(t.Folder, "*.jsonl"))
	return len(logs) > 0, err
}

// Forget takes away what Prepare made, when no run was done after it.
func (t *Test) Forget() error {
	if t.project == "" { // It came to no folder of its own.
		return nil
	}
	if isStarted, err := t.isStarted(); err != nil || isStarted {
		return err
	}
	return errors.Join(takeAway(t.Folder), takeAway(t.Runs))
}

// copyProject copies under another name first, so that a stop in the middle leaves no half copy.
func (t *Test) copyProject(ctx context.Context) error {
	half := t.project + ".half"
	if err := os.RemoveAll(half); err != nil {
		return err
	}
	copied, err := skilltest.Copy(ctx, t.Suite.Project, half, "")
	if err != nil {
		return err
	}
	if err := os.RemoveAll(t.project); err != nil {
		return err
	}
	if !t.Skill.IsPersonal {
		if _, err := os.Stat(filepath.Join(half, ".claude", "skills", t.Skill.Name, "SKILL.md")); err != nil {
			return fmt.Errorf("%w: a copy of the project does not have the skill, because its folder is a link to a place outside of the project or to one that Git ignores", ErrSuite)
		}
	}
	if len(copied.LeftOut) > 0 {
		t.Say(fmt.Sprintf("Not in the copies, because they can hold a secret or lead out of the project: %s", list(copied.LeftOut)))
	}
	return os.Rename(half, t.project)
}

func list(names []string) string {
	const most = 8
	text := ""
	for i, name := range names[:min(len(names), most)] {
		if i > 0 {
			text += ", "
		}
		text += name
	}
	if len(names) > most {
		text += fmt.Sprintf(" and %d more", len(names)-most)
	}
	return text
}

// Play does all runs of the test and writes the report. After a stop it goes on where it was.
func (t *Test) Play(ctx context.Context) (*Report, error) {
	before, err := skilltest.State(ctx, t.Suite.Project)
	if err != nil {
		return nil, fmt.Errorf("%w (it needs at least one commit)", err)
	}
	r := &Report{Skill: t.Suite.Skill, Project: t.Suite.Project, Promise: t.Suite.Promise, SkillMark: t.Skill.Mark, Model: t.Model}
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
	if err := t.isSameSkill(); err != nil {
		return nil, err
	}
	if after, err := skilltest.State(ctx, t.Suite.Project); err != nil || after != before {
		t.Say("The project is not as it was before the test. If nobody worked in it, tell the makers of Continua: a run must not reach it.")
	}
	r.FinishedAt = time.Now().UTC()
	if err := t.write(r); err != nil {
		return nil, err
	}
	if err := errors.Join(takeAway(t.project), takeAway(t.Runs)); err != nil {
		t.Say(fmt.Sprintf("Copies of the project are left: %v", err))
	}
	return r, nil
}

// ErrChanged is for a skill that the person changed during its test.
var ErrChanged = errors.New("the skill was changed during the test, so its runs do not belong together; the next start is a new test")

// isSameSkill looks at a personal skill, which each run reads from its own folder. One of the project is in the copy.
func (t *Test) isSameSkill() error {
	if !t.Skill.IsPersonal {
		return nil
	}
	mark, err := markOf(t.Skill.Folder)
	if err == nil && mark != t.Skill.Mark {
		err = ErrChanged
	}
	if errors.Is(err, ErrChanged) {
		return errors.Join(err, takeAway(t.project))
	}
	return err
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
	return &skilltest.Plan{
		Tasks: tasks, Seed: seedOf(t.Folder + name), AtOnce: t.AtOnce, Log: filepath.Join(t.Folder, name+".jsonl"),
		About: []string{name, filepath.Base(t.Folder)}, // Its name is made from all that must stay the same.
	}
}

func seedOf(text string) (seed uint64) {
	sum := sha256.Sum256([]byte(text))
	for _, b := range sum[:8] {
		seed = seed<<8 | uint64(b)
	}
	return seed
}

func (t *Test) rounds(ctx context.Context, r *Report) error {
	names := make([]string, 0, len(t.Suite.Tasks))
	for i := range t.Suite.Tasks {
		names = append(names, t.Suite.Tasks[i].Name)
	}
	round := func(name string, look func(*verdict.Test) (*verdict.Verdict, error)) (*skilltest.Played, error) {
		plan := t.plan(name, names)
		plan.Look = look
		played, err := plan.Play(ctx, func(ctx context.Context, spec skilltest.Spec) (*skilltest.Result, error) {
			return t.task(ctx, name, spec)
		})
		if err == nil {
			r.count(played.Results)
		}
		return played, err
	}
	played, err := round("tasks-1", verdict.First)
	if err != nil {
		return err
	}
	first := verdict.Word("")
	if played.Word == verdict.Helps || played.Word == verdict.Hurts {
		first = played.Word
		t.Say("The first round has a clear result. New runs have to show it again before it counts.")
		if played, err = round("tasks-2", func(test *verdict.Test) (*verdict.Verdict, error) { return verdict.Confirm(test, first, 1) }); err != nil {
			return err
		}
	}
	r.Verdict = &Verdict{
		Word: played.Word, Reasons: played.Reasons, First: first, PassedWithout: played.PassedWithout, PassedWith: played.PassedWith,
		Low: played.Low, High: played.High, ByChance: min(played.ByChanceHelps, played.ByChanceHurts), Cost: played.Cost,
	}
	for _, name := range names {
		count := TaskCount{Name: name}
		for i := range played.Results {
			one := &played.Results[i]
			if one.Task != name || one.Broken != "" {
				continue
			}
			if one.With {
				count.Runs++
				count.With += number(one.Passed)
				count.Opened += number(one.Opened)
			} else {
				count.Without += number(one.Passed)
			}
		}
		r.Verdict.Tasks = append(r.Verdict.Tasks, count)
	}
	return nil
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
	folder := filepath.Join(t.Runs, place)
	// What is there is from a run that was stopped before its result.
	if err := takeAway(folder); err != nil {
		return nil, err
	}
	defer func() { _ = takeAway(folder) }()
	leftOut := ""
	if !spec.With {
		leftOut = t.Suite.Skill
	}
	run := filepath.Join(folder, "copy")
	if _, err := skilltest.Copy(ctx, t.project, run, leftOut); err != nil {
		return nil, err
	}
	before, err := filesOf(run)
	if err != nil {
		return nil, err
	}
	job.Claude, job.Model, job.Out = t.Claude, t.Model, filepath.Join(folder, "out")
	job.Lock = &skilltest.Lock{Run: run, Home: t.Home, Person: t.Person, Closed: []string{t.Suite.Project, t.Data}}
	link := filepath.Join(t.Person.Config, "skills", t.Skill.Name)
	isLink := t.Skill.IsPersonal && t.Skill.Folder != link
	switch {
	case t.Skill.IsPersonal && !spec.With:
		job.Lock.Off = t.Skill.Name
		if isLink {
			job.Lock.Closed = append(job.Lock.Closed, t.Skill.Folder)
		}
	case isLink:
		job.Lock.Open = []string{link, t.Skill.Folder}
	}
	job.Expect = skilltest.Expect{Skill: t.Suite.Skill, With: spec.With, Model: t.Model, Lines: t.lines}
	a, err := t.Do(ctx, job)
	if err != nil {
		return nil, err
	}
	stays := &kept{Spec: spec, Answer: a.Answer}
	passed := false
	if task != nil {
		o, err := outcomeOf(ctx, t.project, run, before, task.Checks)
		if err != nil {
			return nil, err
		}
		if stays.Failed = task.grade(o); a.End != skilltest.EndDone {
			stays.Failed = "it did not come to its end: " + string(a.End)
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
		Passed: passed, Opened: a.Opened, Folder: place, Version: a.Version, Refused: a.Refused, Dollars: a.Dollars, Work: a.Work,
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
