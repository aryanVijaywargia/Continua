package changetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/shell"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

const (
	// mostTried is how many tasks a start tries, and longestCheck how long each of them can take.
	mostTried    = 12
	longestCheck = 5 * time.Minute

	startName = "last-start.json"
)

// LeftOut is a task that no run could do right, because its check does not even pass in a copy that nobody changed.
type LeftOut struct {
	Session string `json:"session,omitempty"`
	Change  string `json:"change,omitempty"`
	// IsSlow is true when the check took too long, and else it failed.
	IsSlow bool `json:"is_slow,omitempty"`
}

// choose tries the tasks in copies of the project and keeps those whose check passes there, until it has enough. A check
// can need the network, a port or a package that a run does not have. To find that out takes no model.
func (t *Test) choose(ctx context.Context) error {
	next := append(append([]Request{}, t.Requests...), t.spare...)
	t.Requests, t.leftOut = nil, nil
	for tried := 0; len(t.Requests) < verdict.MostRequests && len(next) > 0 && tried < mostTried; {
		some := next[:min(verdict.MostRequests-len(t.Requests), len(next), mostTried-tried)]
		next, tried = next[len(some):], tried+len(some)
		t.sayOnce("Copying your project as it was before each task.")
		for i := range some {
			if err := t.copyProject(ctx, &some[i]); err != nil {
				return err
			}
		}
		if err := t.supply(ctx, some); err != nil {
			return err
		}
		whys, err := t.tryAll(ctx, some)
		if err != nil {
			return err
		}
		for i := range some {
			one := &some[i]
			if whys[i] == nil {
				t.Requests = append(t.Requests, *one)
				continue
			}
			t.Say(fmt.Sprintf("The task %s is left out: %s.", one.ID(), whys[i].text))
			t.leftOut = append(t.leftOut, LeftOut{Session: one.Session, Change: one.Change, IsSlow: whys[i].isSlow})
			if err := errors.Join(skilltest.TakeAway(t.base(one, false)), skilltest.TakeAway(t.base(one, true)), skilltest.TakeAway(t.packages(one))); err != nil {
				return err
			}
		}
	}
	n := len(t.Requests)
	t.Unseen = t.unseen(t.past) // A request with the problem can be gone.
	if err := t.noteStart(n < verdict.FewestRequests); err != nil {
		return err
	}
	if n < verdict.FewestRequests {
		return fmt.Errorf("%w: it needs %d earlier tasks whose checks pass in a closed copy of the project, and only %d of the %d that Continua tried do", ErrNoTest, verdict.FewestRequests, n, n+len(t.leftOut))
	}
	return nil
}

// failure is why a check did not pass.
type failure struct {
	text   string
	isSlow bool
}

// tryAll tries the checks of some tasks. A task without a failure stays.
func (t *Test) tryAll(ctx context.Context, some []Request) ([]*failure, error) {
	whys, errs := make([]*failure, len(some)), make([]error, len(some))
	if t.Try == nil {
		return whys, nil
	}
	t.sayOnce("Trying the check of each task in a closed copy, before anything is changed. This asks no model, and can take some minutes.")
	var all sync.WaitGroup
	places := make(chan struct{}, max(t.AtOnce, 1))
	for i := range some {
		all.Go(func() {
			places <- struct{}{}
			defer func() { <-places }()
			whys[i], errs[i] = t.try(ctx, &some[i])
		})
	}
	all.Wait()
	for i, err := range errs {
		if errors.Is(err, skilltest.ErrNotTried) { // It says nothing about the task.
			t.Say(fmt.Sprintf("The task %s was not tried, and stays: %s.", some[i].ID(), strings.TrimPrefix(err.Error(), skilltest.ErrNotTried.Error()+": ")))
			errs[i] = nil
		}
	}
	return whys, errors.Join(errs...)
}

func (t *Test) try(ctx context.Context, request *Request) (*failure, error) {
	job, done, err := t.job(ctx, request, false)
	defer done()
	if err != nil {
		return nil, err
	}
	lines := skilltest.ChecksOf(job.Lock.Run, request.files)
	if request.check != "" {
		lines = []string{strings.ReplaceAll(request.check, t.Change.Project, job.Lock.Run)}
	}
	if strings.Contains(strings.ReplaceAll(strings.Join(lines, "\n"), job.Lock.Run, ""), t.Home) {
		return nil, fmt.Errorf("%w: its check was in another folder", skilltest.ErrNotTried)
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("%w: Continua does not know how to check these files", skilltest.ErrNotTried)
	}
	short := func(text string) string { return skillsuite.Plain(strings.ReplaceAll(text, job.Lock.Run, ".")) }
	job.Limit = longestCheck
	a, err := t.Try(ctx, job, lines)
	switch {
	case err != nil:
		return nil, err
	case a.Broken == skilltest.SawSecret:
		return &failure{text: "its check shows a key or a token of yours"}, nil
	case a.End == skilltest.EndTime:
		return &failure{text: fmt.Sprintf("its check takes longer than %d minutes", int(longestCheck.Minutes())), isSlow: true}, nil
	}
	for _, call := range a.Calls {
		output, code := exitCode(call)
		is := shell.Parse(call.Line).Check(shell.Result{Output: output, Marked: call.Failed, ExitCode: code})
		if call.Failed || is != nil && is.Verdict == shell.Failed {
			return &failure{text: fmt.Sprintf("its check does not pass in a closed copy, even before a change (%s)%s", short(call.Line), short(reason(output)))}, nil
		}
	}
	return nil, nil //nolint:nilnil // It passed.
}

// says are the words in the line of an output that most likely says why a check failed, the best first.
// Claude Code adds the ones with "deny" for what its sandbox did not allow.
var says = []*regexp.Regexp{
	regexp.MustCompile(`^deny \S+`), regexp.MustCompile(`(?i)not permitted|denied|missing go\.sum|cannot find|not on the allow`),
	regexp.MustCompile(`^\S+:\d+:\d+: |^--- FAIL|^(FAIL|FAILED)\s+\S`), regexp.MustCompile(`(?i)\berror\b`), regexp.MustCompile(`\S`),
}

func reason(output string) string {
	const longest = 200
	for _, words := range says {
		for line := range strings.Lines(output) {
			line = strings.TrimSuffix(strings.TrimSpace(line), ".")
			if !words.MatchString(line) {
				continue
			}
			if text := []rune(line); len(text) > longest {
				line = string(text[:longest]) + " ..."
			}
			return ": " + line
		}
	}
	return ""
}

// lastTry is a start that came to no run, for the page.
type lastTry struct {
	Line    string    `json:"line"`
	Kept    int       `json:"kept"`
	LeftOut []LeftOut `json:"left_out"`
}

// noteStart keeps why a start came to no run, until another one does.
func (t *Test) noteStart(isOver bool) error {
	name := filepath.Join(t.Folder, startName)
	if !isOver {
		if err := os.Remove(name); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(&lastTry{Line: t.line(), Kept: len(t.Requests), LeftOut: t.leftOut})
	if err != nil {
		return err
	}
	return os.WriteFile(name, data, 0o600)
}

// NoStart says why the last start of a test came to no run, or "".
func NoStart(data string, change *coding.SetupChange) (string, error) {
	text, err := os.ReadFile(filepath.Join(folderOf(data, change), startName))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	var last lastTry
	if err != nil || json.Unmarshal(text, &last) != nil || last.Line != lineOf(change) {
		return "", err
	}
	return fmt.Sprintf("The last start came to no run, because only %d of %d tasks were left. %s", last.Kept, last.Kept+len(last.LeftOut), leftOutText(last.LeftOut)), nil
}

// LeftOutText says how many tasks the tries left out, and why, or "".
func (t *Test) LeftOutText() string { return leftOutText(t.leftOut) }

func leftOutText(left []LeftOut) string {
	slow := 0
	for _, one := range left {
		if one.IsSlow {
			slow++
		}
	}
	tasks := func(n int, why string) string {
		if n == 1 {
			return "1 task was left out: its check " + why
		}
		return fmt.Sprintf("%d tasks were left out: their checks ", n) + strings.NewReplacer("does ", "do ", "takes ", "take ").Replace(why)
	}
	var texts []string
	if n := len(left) - slow; n > 0 {
		texts = append(texts, tasks(n, "does not pass in a closed copy of the project, even before a change."))
	}
	if slow > 0 {
		texts = append(texts, tasks(slow, fmt.Sprintf("takes longer than %d minutes.", int(longestCheck.Minutes()))))
	}
	return strings.Join(texts, " ")
}
