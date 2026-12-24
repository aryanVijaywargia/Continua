// Package changetest tests a line that Continua added to the instructions of an agent, with earlier requests of the person
// in the same project. Each one runs with the line and without it, in a locked copy of the project as it was before the
// request. It asks two things: did the problem that the line is for get smaller, and do the requests still work? The rule
// is verdict.Change, and one run is that of internal/coding/skilltest.
//
// No model and no person judges a run. It is right when the agent came to its end, changed files, and its last check after
// the last change passed. The text of the requests stays in the store of the sessions: the files of a test have only
// their ids, so a person who deletes a session deletes its text here too.
package changetest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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

// Request is an earlier request of a test.
type Request struct {
	Session string    `json:"session"`
	At      time.Time `json:"at"`
	// Commit is what the project was before the request.
	Commit string `json:"commit"`
	// HadProblem is true when the problem came up in its session.
	HadProblem bool `json:"had_problem"`

	prompt string
}

// Prompt is what the person asked for.
func (r *Request) Prompt() string { return r.prompt }

// Offer says what a test of a change would be.
type Offer struct {
	Requests []Request
	// Faults are what the change is for, as far as a run can show it.
	Faults []coding.Fault
}

// Look finds the requests for a test of the change. It starts nothing and stores nothing. The error is ErrNoTest for a
// change without one.
func Look(ctx context.Context, db *coding.DB, change *coding.SetupChange) (*Offer, error) {
	if err := CanTest(change); err != nil {
		return nil, err
	}
	if !skilltest.IsRoot(ctx, change.Project) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: the folder of this project is not there, or it is not the top folder of a Git repository", ErrNoTest)
	}
	offer := &Offer{}
	faults, err := db.EarlierRequests(ctx, change, func(r *coding.EarlierRequest) (enough bool, err error) {
		commit, err := skilltest.CommitBefore(ctx, change.Project, r.Branch, r.At)
		if errors.Is(err, skilltest.ErrNoCommit) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		offer.Requests = append(offer.Requests, Request{Session: r.SessionID, At: r.At, Commit: commit, HadProblem: r.HadProblem, prompt: r.Prompt})
		return len(offer.Requests) == verdict.MostRequests, nil
	})
	if err != nil {
		return nil, err
	}
	if n := len(offer.Requests); n < verdict.FewestRequests {
		return nil, fmt.Errorf("%w: a test needs %d earlier requests of this project that changed files, used nothing but the project, and ended with a passed test, build or lint. Continua found %s", ErrNoTest, verdict.FewestRequests, count(n))
	}
	offer.Faults = slices.DeleteFunc(faults, func(f coding.Fault) bool { return !f.CanCount(change.Project) })
	return offer, nil
}

func count(n int) string {
	if n == 0 {
		return "none"
	}
	return fmt.Sprintf("only %d", n)
}

// CanTest is ErrNoTest for a change of a sort that no test can try. Look also finds out if there are requests for it.
func CanTest(change *coding.SetupChange) error {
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
	}
	return nil
}

// Agent does one run. It is skillsuite.Claude, or a scripted one in tests.
type Agent = skillsuite.Agent

// Test is a test that is ready to start.
type Test struct {
	Change *coding.SetupChange
	*Offer
	Model string
	// Claude is the program of Claude Code.
	Claude string
	Home   string
	Person *skilltest.Person
	// Data is the folder of Continua, which no run may read, and Folder that of this test in it.
	Data, Folder string
	// Runs is the folder of the copies, in the home folder.
	Runs   string
	AtOnce int
	// Say gets a line about each step.
	Say func(string)
	Do  Agent

	started  string // The folder of this start in Folder.
	replaces string // That of a paused one with another model, which can't go on after this one began.
	supplies []*skilltest.Supplies
	release  func() error
}

// Open makes a test of the change ready. For the runs it needs the program of Claude Code and Do.
func Open(data string, change *coding.SetupChange, offer *Offer) (*Test, error) {
	if place, err := filepath.EvalSymlinks(data); err == nil { // The lock closes paths, not links to them.
		data = place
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
	folder := folderOf(data, change)
	return &Test{
		Change: change, Offer: offer, Model: skillsuite.Model, Home: home, Person: person, Data: data, Folder: folder,
		Runs: skillsuite.RunsIn(home, folder), AtOnce: 3, Say: func(string) {},
	}, nil
}

func folderOf(data string, change *coding.SetupChange) string {
	return filepath.Join(data, FolderName, change.ID())
}

// line is the text of the change.
func (t *Test) line() string { return lineOf(t.Change) }

func lineOf(change *coding.SetupChange) string { return strings.Join(strings.Fields(change.Name), " ") }

// Command does the test of a change, or shows what it came to.
func Command(change *coding.SetupChange) string { return "continua changes test " + change.ID() }
