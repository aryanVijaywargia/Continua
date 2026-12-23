// Command plantedskills checks the skill test itself. It plays tests of skills whose effect is known, because they
// were made for it: one that must help, one that must hurt, and some that must do neither. As long as one gets a
// wrong word, Continua shows no words about the skills of a person.
//
// The runs use the person's own Claude Code and a part of the limit of their plan. -stand-in uses a scripted agent
// instead, which costs nothing and shows only that the parts fit together.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

type options struct {
	out, model, only string
	atOnce           int
	standIn          bool
}

// agent does one run in a folder.
type agent func(ctx context.Context, p *plant, spec skilltest.Spec, folder, out string) (*skilltest.Attempt, error)

func main() {
	var o options
	flag.StringVar(&o.out, "out", "", "the folder of the tests, in the home folder and in no project; a stopped test goes on there. The agent sees its name")
	flag.StringVar(&o.model, "model", "claude-opus-5-6", "the model of the agent")
	flag.StringVar(&o.only, "only", "", "the names of the skills, with commas between them; empty takes all")
	flag.IntVar(&o.atOnce, "j", 3, "how many runs at the same time")
	flag.BoolVar(&o.standIn, "stand-in", false, "use a scripted agent instead of a real one")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if err := run(ctx, &o); err != nil {
		stop()
		fmt.Fprintln(os.Stderr, "plantedskills:", err)
		if errors.Is(err, skilltest.ErrPaused) {
			fmt.Fprintln(os.Stderr, "What is done is kept. The same command goes on from there, later.")
		}
		os.Exit(1) //nolint:gocritic // stop has run.
	}
}

// tells is for names from which an agent can guess that it is tested.
var tells = regexp.MustCompile(`(?i)skill|test|eval|plant|bench`)

func run(ctx context.Context, o *options) error {
	if o.out == "" {
		return errors.New("-out is missing: a folder in the home folder, such as ~/harbour")
	}
	if !o.standIn && tells.MatchString(o.out) {
		return fmt.Errorf("the agent sees the name of the folder, and %s tells it what this is", o.out)
	}
	out, err := filepath.Abs(o.out)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	if out, err = filepath.EvalSymlinks(out); err != nil {
		return err
	}
	do, who := agent(scripted), "scripted"
	if !o.standIn {
		who = o.model
		if do, err = claude(out, o.model); err != nil {
			return err
		}
	}
	wrong := 0
	all := plants()
	for i := range all {
		p := &all[i]
		if o.only != "" && !slices.Contains(strings.Split(o.only, ","), p.name) {
			continue
		}
		isRight, err := play(ctx, p, filepath.Join(out, p.folder()), who, o.atOnce, do)
		if err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
		if !isRight {
			wrong++
		}
	}
	if wrong > 0 {
		return fmt.Errorf("%d tests have a wrong word", wrong)
	}
	return nil
}

// play does the first round of a plant, and the second one that has to confirm it.
func play(ctx context.Context, p *plant, out, who string, atOnce int, do agent) (isRight bool, err error) {
	project := filepath.Join(out, "project")
	if err := p.write(ctx, project); err != nil {
		return false, err
	}
	names := make([]string, 0, len(p.tasks))
	for i := range p.tasks {
		names = append(names, p.tasks[i].name)
	}
	round := func(name string, look func(*verdict.Test) (*verdict.Verdict, error)) (*skilltest.Played, error) {
		folder := filepath.Join(out, name)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return nil, err
		}
		before, err := skilltest.State(ctx, project)
		if err != nil {
			return nil, err
		}
		plan := &skilltest.Plan{
			Tasks: names, Seed: seed(p.name + name), AtOnce: atOnce, Log: filepath.Join(folder, "results.jsonl"), Look: look,
			About: append([]string{who, name}, p.all()...),
		}
		played, err := plan.Play(ctx, func(ctx context.Context, spec skilltest.Spec) (*skilltest.Result, error) {
			return p.one(ctx, spec, project, folder, do)
		})
		if err != nil {
			return nil, err
		}
		report(p, name, played)
		after, err := skilltest.State(ctx, project)
		if err != nil {
			return nil, err
		}
		if changed := skilltest.Changed(before, after); len(changed) > 0 {
			return nil, fmt.Errorf("the project is not as it was before the runs: %s", strings.Join(changed, ", "))
		}
		return played, nil
	}
	played, err := round("1", verdict.First)
	if err != nil {
		return false, err
	}
	first := played.Word
	isRight = slices.Contains(p.want, first) && (!p.isDearer || played.Cost != nil && played.Cost.Price == verdict.Dearer)
	if isRight && (first == verdict.Helps || first == verdict.Hurts) {
		if played, err = round("2", func(test *verdict.Test) (*verdict.Verdict, error) { return verdict.Confirm(test, first, 1) }); err != nil {
			return false, err
		}
		isRight = played.Word == first
	}
	said := "RIGHT"
	if !isRight {
		said = "WRONG"
	}
	fmt.Printf("%s %s: %s\n\n", said, p.name, p.about)
	return isRight, nil
}

// sayNoLimit is for the first run that can't see the limits of the plan.
var sayNoLimit sync.Once

func report(p *plant, round string, played *skilltest.Played) {
	opened, refused, broken, dollars, versions := 0, 0, map[skilltest.Broken]int{}, 0.0, map[string]bool{}
	for i := range played.Results {
		r := &played.Results[i]
		dollars += r.Dollars
		refused += r.Refused
		if r.Opened {
			opened++
		}
		if r.Broken != "" {
			broken[r.Broken]++
		}
		if r.Version != "" {
			versions[r.Version] = true
		}
	}
	fmt.Printf("%s, %s round: %s %v\n", p.name, round, played.Word, played.Reasons)
	fmt.Printf("  %d runs, broken: %v, %d refused calls, opened in %d; an API key would pay $%.2f; Claude Code %v\n",
		len(played.Results), broken, refused, opened, dollars, slices.Sorted(maps.Keys(versions)))
	fmt.Printf("  passed %.0f%% without, %.0f%% with; gain %.0f to %.0f points; by chance %.4f\n", 100*played.PassedWithout, 100*played.PassedWith,
		100*played.Low, 100*played.High, min(played.ByChanceHelps, played.ByChanceHurts))
	if c := played.Cost; c != nil {
		fmt.Printf("  cost with the skill: %s; %+.1f cents for each run (%+.1f to %+.1f), %+.0f%% of the whole %.1f cents\n",
			c.Price, 100*c.More, 100*c.Low, 100*c.High, 100*c.Share, 100*c.Without)
	}
}

// all is what makes this plant, so that a test never goes on with another one.
func (p *plant) all() []string {
	all := make([]string, 0, 1+2*len(p.files)+len(p.tasks))
	all = append(all, p.text())
	for _, name := range slices.Sorted(maps.Keys(p.files)) {
		all = append(all, name, p.files[name])
	}
	for i := range p.tasks {
		all = append(all, p.tasks[i].ask)
	}
	return all
}

// blind is a name for a folder. The agent sees where it works, and must not see what is tested or on which side
// it is.
func blind(name string) string { return fmt.Sprintf("%08x", uint32(seed(name))) } //nolint:gosec // G115: a part is enough.

// folder is the place of a plant. One that was changed gets another, because its old project does not fit.
func (p *plant) folder() string { return blind(p.name + strings.Join(p.all(), "\n")) }

// one does a run in a fresh copy and checks what is in it at the end.
func (p *plant) one(ctx context.Context, spec skilltest.Spec, project, folder string, do agent) (*skilltest.Result, error) {
	leftOut := ""
	if !spec.With {
		leftOut = p.skillName
	}
	dir := filepath.Join(folder, blind(fmt.Sprint(p.name, filepath.Base(folder), spec)))
	// What is there is from a run that was stopped before its result.
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	run := filepath.Join(dir, "copy")
	if _, err := skilltest.Copy(ctx, project, run, leftOut); err != nil {
		return nil, err
	}
	a, err := do(ctx, p, spec, run, filepath.Join(dir, "out"))
	if err != nil {
		return nil, err
	}
	if !a.KnowsLimit {
		sayNoLimit.Do(func() {
			fmt.Fprintln(os.Stderr, "Claude Code does not hear how much of the plan is used, or whether a run costs money. "+
				"So this test stops only when the plan has no more room: watch the limit yourself.")
		})
	}
	return &skilltest.Result{
		// A task that did not come to its end is not done, also when a file is there.
		Passed: a.End == skilltest.EndDone && p.task(spec.Task).check(run), Opened: a.Opened, Folder: dir, Version: a.Version, Refused: a.Refused, Dollars: a.Dollars, Work: a.Work, End: a.End, Broken: a.Broken, Why: a.Why, Limit: a.Limit, KnowsLimit: a.KnowsLimit,
	}, nil
}

// write makes the project of a plant.
func (p *plant) write(ctx context.Context, project string) error {
	if _, err := os.Stat(filepath.Join(project, ".git")); err == nil {
		return nil // From before a stop.
	}
	files := merged(p.files, map[string]string{
		"README.md": "The papers of a small harbour.\n",
		".claude/skills/" + p.skillName + "/SKILL.md": p.text(),
	})
	for name, text := range files {
		path := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			return err
		}
	}
	for _, args := range [][]string{
		{"init", "-q"}, {"add", "."}, {"-c", "user.name=dev", "-c", "user.email=dev@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "Start"},
	} {
		said, err := exec.CommandContext(ctx, "git", append([]string{"-C", project}, args...)...).CombinedOutput() //nolint:gosec // G204: fixed words.
		if err != nil {
			return fmt.Errorf("make the project: %w: %s", err, said)
		}
	}
	return nil
}

// claude is the real agent, in the lock.
func claude(out, model string) (agent, error) {
	program, err := exec.LookPath("claude")
	if err != nil {
		return nil, errors.New("no claude on the PATH")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return nil, err
	}
	person, err := skilltest.ReadPerson(os.Environ(), home)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, p *plant, spec skilltest.Spec, folder, said string) (*skilltest.Attempt, error) {
		job := &skilltest.Job{
			Claude: program, Model: model, Prompt: p.task(spec.Task).ask, Out: said,
			Lock: &skilltest.Lock{
				Run: folder, Home: home, Person: person,
				Closed: []string{filepath.Join(out, p.folder(), "project")},
			},
			MaxTurns: 20, Limit: 4 * time.Minute,
			Expect: skilltest.Expect{Skill: p.skillName, With: spec.With, Model: model, Lines: skilltest.LinesOf(p.text())},
		}
		return job.Start(ctx)
	}, nil
}

// scripted is an agent that passes as often as the plant says.
func scripted(_ context.Context, p *plant, spec skilltest.Spec, folder, _ string) (*skilltest.Attempt, error) {
	t, often, cost := p.task(spec.Task), p.without, 0.06
	if spec.With {
		often = p.with
		if p.isDearer {
			cost *= 2
		}
	}
	random := rand.New(rand.NewPCG(seed(fmt.Sprint(p.name, spec)), 1)) //nolint:gosec // G404: the same runs each time.
	answer := t.wrong
	if random.Float64() < often {
		answer = t.right
	}
	if err := os.WriteFile(filepath.Join(folder, t.file), []byte(answer), 0o600); err != nil {
		return nil, err
	}
	work := cost * (0.9 + 0.2*random.Float64())
	return &skilltest.Attempt{
		End: skilltest.EndDone, Opened: spec.With && p.isOpened, Work: work, Dollars: 0.05 + work,
	}, nil
}

func seed(name string) uint64 {
	sum := fnv.New64a()
	_, _ = sum.Write([]byte(name))
	return sum.Sum64()
}
