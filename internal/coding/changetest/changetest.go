// Package changetest tests a line that Continua added to the instructions of an agent, with earlier tasks of the same
// project: requests of the person that can run again, and else small commits, whose text is the request then. Each one runs
// with the line and without it, in a locked copy of the project as it was before the task. It asks two things: did the
// problem that the line is for get smaller, and do the tasks still work? The rule is verdict.Change, and one run is that of
// internal/coding/skilltest. Offer.Unseen says it before the start when so few runs can only answer the second question.
//
// No model and no person judges a run. It is right when the agent came to its end, changed files, and its last check after
// the last change passed. The text of the requests stays in the store of the sessions: the files of a test have only
// their ids, so a person who deletes a session deletes its text here too.
package changetest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

// FolderName is the folder of these tests in that of Continua. It has a folder for each change.
const FolderName = skillsuite.ChangesFolder

// ErrNoTest is for a change that can't be tested. The text after it says why, for the person.
var ErrNoTest = errors.New("this change can't be tested")

// WhyNot is the reason in an ErrNoTest, as a sentence.
func WhyNot(err error) string {
	why := strings.TrimPrefix(err.Error(), ErrNoTest.Error()+": ")
	return strings.ToUpper(why[:1]) + why[1:] + "."
}

// Request is a task of a test: an earlier request of the person, or a small commit of the project.
type Request struct {
	// Session is that of a request.
	Session string `json:"session,omitempty"`
	// Change is the id of a commit whose work the runs do again.
	Change string    `json:"change,omitempty"`
	At     time.Time `json:"at"`
	// Commit is what the project was before the task.
	Commit string `json:"commit"`
	// HadProblem is true when the problem came up in the session of a request, or in one at the time of a commit.
	HadProblem bool `json:"had_problem"`

	text string
	// check is the command that checked the request, and files are those that a commit changed. Both only say how to try it.
	check string
	files []string
}

// Text is what the person asked for, or what the commit says.
func (r *Request) Text() string { return r.text }

// ID names the task in the command.
func (r *Request) ID() string { return ShortID(cmp.Or(r.Change, r.Session)) }

// ShortID is the start of an id of a session or a commit.
func ShortID(id string) string {
	const short = 8
	return id[:min(short, len(id))]
}

func (r *Request) prompt() string {
	if r.Change == "" {
		return r.text
	}
	return "Make this change in the project, and check it the way this project is checked:\n\n" + r.text
}

// Title is the start of the text, on one line.
func (r *Request) Title() string {
	const most = 90
	for i := range r.text {
		if r.text[i] == '\n' || utf8.RuneCountInString(r.text[:i]) == most {
			return r.text[:i] + " ..."
		}
	}
	return r.text
}

// isNamed reports whether this is the id of the task, or enough of its start. Git shows 7 letters of a commit.
func (r *Request) isNamed(id string) bool {
	const fewest = 7
	whole := cmp.Or(r.Change, r.Session)
	return len(id) >= min(fewest, len(whole)) && strings.HasPrefix(strings.ToLower(whole), strings.ToLower(id))
}

// Offer says what a test of a change would be.
type Offer struct {
	Requests []Request
	// Faults are what the change is for, as far as a run can show it.
	Faults []coding.Fault
	// Unseen says why these runs will most likely not show what the change is for. It is "" when they can.
	Unseen string

	// spare are more commits, the best first, for those whose check can't pass in a copy.
	spare []Request
	// skip are the ids that the person leaves out, and skipped the tasks with them.
	skip    []string
	skipped []Request
	past    *coding.Past
	// prompts are the requests whose text is stored, by their session, for a test that goes on.
	prompts map[string]string
}

// isSkipped reports whether the person leaves the task out.
func (o *Offer) isSkipped(r *Request) bool { return slices.ContainsFunc(o.skip, r.isNamed) }

// knows reports whether an id is that of a request, also when the test would not take it.
func (o *Offer) knows(id string) bool {
	for session := range o.prompts {
		if (&Request{Session: session}).isNamed(id) {
			return true
		}
	}
	return false
}

// add takes a task that the person does not leave out.
func (o *Offer) add(r *Request) {
	switch {
	case o.isSkipped(r):
		o.skipped = append(o.skipped, *r)
	case len(o.Requests) < verdict.MostRequests:
		o.Requests = append(o.Requests, *r)
	default:
		o.spare = append(o.spare, *r)
	}
}

const (
	// oftenEnough is the share of the earlier sessions in which a problem has to come up, so that a few runs can show it, and
	// fewestSessions is how many of them say something.
	oftenEnough, fewestSessions = 0.6, 5
	// workedOn is how long after a session or a request a commit can be from the same work.
	workedOn = 2 * time.Hour
)

// Look finds the tasks for a test of the change, without those that the person leaves out by their ids. It starts nothing
// and stores nothing. The error is ErrNoTest for a change without a test.
func Look(ctx context.Context, db *coding.DB, place *Place, change *coding.SetupChange, skip ...string) (*Offer, error) {
	if err := CanTest(ctx, db, place, change); err != nil {
		return nil, err
	}
	offer := &Offer{skip: skip}
	past, err := db.EarlierRequests(ctx, change, func(r *coding.EarlierRequest) (enough bool, err error) {
		commit, err := skilltest.CommitBefore(ctx, change.Project, r.Branch, r.At)
		if errors.Is(err, skilltest.ErrNoCommit) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		request := Request{Session: r.SessionID, At: r.At, Commit: commit, HadProblem: r.HadProblem, text: r.Prompt, check: r.Check}
		offer.add(&request)
		return len(offer.Requests) == verdict.MostRequests, nil
	})
	if err != nil {
		return nil, err
	}
	offer.prompts, offer.past = past.Prompts, past
	changes, err := skilltest.SmallChanges(ctx, change.Project)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil { // Else Git has not all of the old files here, and the requests can still be enough.
		offer.addCommits(changes, past, skilltest.FindHard(ctx, change.Project))
	}
	for _, id := range skip {
		if !offer.knows(id) && !skilltest.IsCommit(ctx, change.Project, id) {
			return nil, fmt.Errorf("--skip %s: no request and no commit of this project has this id. The list before the start has the ids", id)
		}
	}
	if n := len(offer.Requests); n < verdict.FewestRequests {
		return nil, fmt.Errorf("%w: a test needs %d earlier tasks of this project: small commits that changed code, or requests that changed files, used nothing but the project, and ended with a passed test, build or lint. Continua found %s", ErrNoTest, verdict.FewestRequests, offer.count())
	}
	offer.Faults = slices.DeleteFunc(slices.Clone(past.Faults), func(f coding.Fault) bool { return !f.CanCount(change.Project) })
	offer.Unseen = offer.unseen(past)
	return offer, nil
}

// repairsCheck is in the first line of a commit after which a check works again, so that it can't pass before it. The kind of
// work can come first, as in "test(cart): repair the price".
var repairsCheck = regexp.MustCompile(`(?i)^(?:[^\n]*\b(?:fix|fixes|fixed|repair|repairs|unbreak)\b[^\n]*\b(?:tests?|build|compile|compilation|ci|lint)\b|(?:tests?|ci|build)(?:\([^)\n]*\))?!?:[^\n]*\b(?:fix|repair|unbreak))`)

// addCommits fills up the tasks with small commits: first those from the time of a session with the problem, then those with
// a test. Those whose check most likely can't pass in a copy come last. Among equal ones
// it takes the newest of a day and a part of the project that the test has least of.
func (o *Offer) addCommits(changes []skilltest.SmallChange, past *coding.Past, hard *skilltest.Hard) {
	const last = 10
	requests := slices.Concat(o.Requests, o.skipped)
	commits, rank := []Request{}, map[string]int{}
	for i := range changes {
		c := &changes[i]
		request := Request{Change: c.ID, Commit: c.Parent, At: c.At, text: c.Text, files: c.Files}
		request.HadProblem = slices.ContainsFunc(past.With, func(s coding.SessionTime) bool {
			return !c.At.Before(s.From) && c.At.Before(s.To.Add(workedOn))
		})
		isTwice := slices.ContainsFunc(requests, func(r Request) bool { return !c.At.Before(r.At) && c.At.Before(r.At.Add(workedOn)) }) ||
			slices.ContainsFunc(commits, func(r Request) bool { return r.text == c.Text })
		if !isTwice && coding.StandsAlone(c.Text) {
			commits = append(commits, request)
			switch {
			case !request.HadProblem && !c.HasTest:
				rank[c.ID] = 3
			case !request.HadProblem:
				rank[c.ID] = 2
			case !c.HasTest:
				rank[c.ID] = 1
			}
			if hard.Has(c.Files) || repairsCheck.MatchString(c.Text) {
				rank[c.ID] += last
			}
		}
	}
	taken := map[string]int{}
	for len(commits) > 0 {
		next := slices.MinFunc(commits, func(a, b Request) int { //nolint:gocritic // hugeParam: a few hundred.
			return cmp.Or(rank[a.Change]-rank[b.Change], taken[a.day()]+taken[a.part()]-taken[b.day()]-taken[b.part()], b.At.Compare(a.At))
		})
		commits = slices.DeleteFunc(commits, func(r Request) bool { return r.Change == next.Change }) //nolint:gocritic // As above.
		if !o.isSkipped(&next) {
			taken[next.day()]++
			taken[next.part()]++
		}
		o.add(&next)
	}
}

func (r *Request) day() string { return r.At.Local().Format(time.DateOnly) }

// part is the part of the project that most of the files of a commit are in: the first two folders of their names.
func (r *Request) part() string {
	const deep = 2
	most, seen := "", map[string]int{}
	for _, name := range r.files {
		folders := strings.Split(name, "/")
		part := "in " + strings.Join(folders[:min(deep, len(folders)-1)], "/")
		seen[part]++
		if seen[part] > seen[most] {
			most = part
		}
	}
	return most
}

// unseen is Offer.Unseen.
func (o *Offer) unseen(past *coding.Past) string {
	const works = " They say if earlier work still succeeds with the line."
	if len(o.Faults) == 0 {
		return "These runs can't say if the problem that the line is for is gone." + works
	}
	const rest = works + " If the line helps, only your next sessions can show, and that takes no extra runs."
	had := 0 // A request in which it came up can show it again.
	for i := range o.Requests {
		if o.Requests[i].Session != "" && o.Requests[i].HadProblem {
			had++
		}
	}
	switch {
	case had >= verdict.FewestRequests:
		return ""
	case past.Sessions < fewestSessions:
		return "Too few earlier sessions tell how often the problem comes up, so these runs may not show it." + rest
	case float64(past.Showed) >= oftenEnough*float64(past.Sessions):
		return ""
	}
	return fmt.Sprintf("The problem came up in only %d of %d earlier sessions, so these few runs will most likely not show it.", past.Showed, past.Sessions) + rest
}

// count says how many tasks there are, when they are too few.
func (o *Offer) count() string {
	n := "none"
	if len(o.Requests) > 0 {
		n = fmt.Sprintf("only %d", len(o.Requests))
	}
	if len(o.skipped) > 0 {
		n += " without those that you leave out"
	}
	return n
}

// CanTest is ErrNoTest for a change that no test can try, for all reasons that are found at once. Look also finds out if there
// are tasks for it.
func CanTest(ctx context.Context, db *coding.DB, place *Place, change *coding.SetupChange) error {
	switch {
	case change.Kind != answers.KindAdvice:
		return fmt.Errorf("%w: only a line that Continua added to CLAUDE.md can be tested so far", ErrNoTest)
	case change.State != coding.SetupOff || change.Edit == nil: // SetupOff is for each change that Continua made and did not undo.
		return fmt.Errorf("%w: you took it back", ErrNoTest)
	case change.Agent != agentlog.ClaudeCode:
		return fmt.Errorf("%w: this line is for %s, and Continua can run only Claude Code in a test so far", ErrNoTest, change.Agent.Name())
	case change.Project == "":
		return fmt.Errorf("%w: this line is for all your projects, and a test can only leave out a line of one project", ErrNoTest)
	case change.Edit.IsUndone(): // Somebody took it out in the file, or wrote it anew.
		return fmt.Errorf("%w: the line is not in %s any more, or somebody changed it there", ErrNoTest, filepath.Base(change.Edit.File))
	case !skilltest.IsRoot(ctx, change.Project):
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: the folder of this project is not there, or it is not the top folder of a Git repository with a commit", ErrNoTest)
	}
	if err := place.canHold(ctx, change, place.runs(change)); err != nil {
		return err
	}
	hasCheck, err := db.HasPassedCheck(ctx, change)
	if err == nil && !hasCheck {
		err = fmt.Errorf("%w: a run is right when a test, build or lint passed, and Continua can't see one that passed in the earlier sessions of this project", ErrNoTest)
	}
	return err
}

// Agent does one run. It is skillsuite.Claude, or a scripted one in tests.
type Agent = skillsuite.Agent

// Test is a test that is ready to start.
type Test struct {
	Change *coding.SetupChange
	*Offer
	*Place
	Model string
	// Works says before anything is copied if Claude Code works behind the lock. It can be nil.
	Works func(ctx context.Context, job *skilltest.Job) error
	// Claude is the program of Claude Code.
	Claude string
	// Folder is that of this test in the data of Continua.
	Folder string
	// Runs is the folder of the copies, in the home folder.
	Runs   string
	AtOnce int
	// Say gets a line about each step.
	Say func(string)
	Do  Agent
	// Try runs the checks of a task in its copy, skilltest.Try. Without it no task is tried.
	Try func(ctx context.Context, job *skilltest.Job, lines []string) (*skilltest.Attempt, error)

	leftOut  []LeftOut
	started  string                         // The folder of this start in Folder.
	replaces string                         // That of a paused one with another model, which can't go on after this one began.
	supplies map[string]*skilltest.Supplies // By the key of the request.
	canRun   atomic.Bool                    // Claude Code did work in a closed copy.
	noStart  error                          // Why it did not work in one of them.
	gets     map[string][]string            // What the runs of a request get and do not get, for the person. By its key.
	said     []string
	release  func() error
}

// Open makes a test of the change ready. For the runs it needs the program of Claude Code and Do.
func Open(place *Place, change *coding.SetupChange, offer *Offer) *Test {
	return &Test{
		Change: change, Offer: offer, Place: place, Model: skillsuite.Model, Folder: folderOf(place.Data, change), Runs: place.runs(change),
		AtOnce: 3, Say: func(string) {},
	}
}

func folderOf(data string, change *coding.SetupChange) string {
	return filepath.Join(data, FolderName, change.ID())
}

// line is the text of the change.
func (t *Test) line() string { return lineOf(t.Change) }

func lineOf(change *coding.SetupChange) string { return strings.Join(strings.Fields(change.Name), " ") }

// Command does the test of a change, or shows what it came to.
func Command(change *coding.SetupChange) string { return "continua changes test " + change.ID() }
