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
	Why     Why    `json:"why"`
}

// Why says what was wrong with the check of a task.
type Why string

// The reasons.
const (
	Fails Why = "fails"
	Slow  Why = "slow"
	Leaks Why = "leaks"
)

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
			t.leftOut = append(t.leftOut, LeftOut{Session: one.Session, Change: one.Change, Why: whys[i].why})
			if err := errors.Join(skilltest.TakeAway(t.base(one, false)), skilltest.TakeAway(t.base(one, true)), skilltest.TakeAway(t.packages(one))); err != nil {
				return err
			}
		}
	}
	n := len(t.Requests)
	t.Unseen = t.unseen(t.past) // A request with the problem can be gone.
	if t.Try != nil {
		if err := t.noteStart(n < verdict.FewestRequests); err != nil {
			return err
		}
	}
	if n < verdict.FewestRequests {
		return fmt.Errorf("%w: it needs %d earlier tasks, and only %d of %d are left. %s", ErrNoTest, verdict.FewestRequests, n, n+len(t.leftOut), strings.TrimSuffix(t.LeftOutText(), "."))
	}
	return nil
}

// failure is why a check did not pass.
type failure struct {
	text string
	why  Why
}

// tryAll tries the checks of some tasks. A task without a failure stays.
func (t *Test) tryAll(ctx context.Context, some []Request) ([]*failure, error) {
	whys, errs := make([]*failure, len(some)), make([]error, len(some))
	if t.Try == nil {
		return whys, nil
	}
	t.sayOnce("Continua tries the check of each task in a closed copy, before anything is changed. This asks no model.")
	t.Say(fmt.Sprintf("Trying %d tasks. This can take some minutes.", len(some)))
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
		line, isInside := movedTo(request.check, t.Change.Project, job.Lock.Run, t.Home)
		if !isInside {
			return nil, fmt.Errorf("%w: its check used a folder outside of the project", skilltest.ErrNotTried)
		}
		lines = []string{line}
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("%w: Continua does not know how to check these files", skilltest.ErrNotTried)
	}
	short := func(text string) string {
		return skillsuite.Plain(strings.ReplaceAll(strings.ReplaceAll(text, job.Lock.Run, "."), "\t", " "))
	}
	job.Limit = longestCheck
	a, err := t.Try(ctx, job, lines)
	switch {
	case err != nil:
		return nil, err
	case a.Broken == skilltest.SawSecret:
		return &failure{text: "its check shows a key or a token of yours", why: Leaks}, nil
	case a.End == skilltest.EndTime:
		return &failure{text: fmt.Sprintf("its check takes longer than %d minutes", int(longestCheck.Minutes())), why: Slow}, nil
	}
	for _, call := range a.Calls {
		output, code := exitCode(call)
		is := shell.Parse(call.Line).Check(shell.Result{Output: output, Marked: call.Failed, ExitCode: code})
		if !call.Failed && (is == nil || is.Verdict != shell.Failed) {
			continue
		}
		if request.check != "" && !byLock.MatchString(output) {
			// It passed after the work of the request, and can need a test or a folder that this work made.
			return nil, fmt.Errorf("%w: its check needs the work of the task (%s)%s", skilltest.ErrNotTried, short(call.Line), short(reason(output)))
		}
		return &failure{text: fmt.Sprintf("its check does not pass in a closed copy, even before a change (%s)%s", short(call.Line), short(reason(output))), why: Fails}, nil
	}
	return nil, nil //nolint:nilnil // It passed.
}

// movedTo is a command of the person's project in a copy of it. It is not inside when it also names another place, which the
// lock closes.
func movedTo(line, project, run, home string) (_ string, isInside bool) {
	const end = `([/\s"';&|)]|$)`
	path := regexp.MustCompile(regexp.QuoteMeta(project) + end)
	rest := path.ReplaceAllString(line, "$1")
	for _, other := range []string{home, "~/", "$HOME", "${HOME}", "/tmp/", "/var/"} {
		if strings.Contains(rest, other) {
			return "", false
		}
	}
	return path.ReplaceAllString(line, strings.ReplaceAll(run, "$", "$$")+"$1"), true
}

// byLock is in the output of a command that needs what the lock of the runs does not allow, or a package that is not there.
var byLock = regexp.MustCompile(`(?im)^deny \S+|not permitted|missing go\.sum|not on the allow|network allowlist|no such host|network is unreachable`)

// says are the words in the line of an output that most likely says why a check failed, the best first.
// Claude Code adds the ones with "deny" for what its sandbox did not allow.
var says = []*regexp.Regexp{
	regexp.MustCompile(`^deny \S+`), regexp.MustCompile(`(?i)not permitted|denied|missing go\.sum|cannot find|not on the allow`),
	regexp.MustCompile(`^\S+:\d+:\d+: |^--- FAIL`), regexp.MustCompile(`(?i)\berror\b`), regexp.MustCompile(`\S`),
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
	count := map[Why]int{}
	for _, one := range left {
		count[one.Why]++
	}
	tasks := func(n int, why string) string {
		if n == 1 {
			return "1 task was left out: its check " + why
		}
		return fmt.Sprintf("%d tasks were left out: their checks ", n) + strings.NewReplacer("does ", "do ", "takes ", "take ", "shows ", "show ").Replace(why)
	}
	var texts []string
	for _, one := range []struct {
		why  Why
		text string
	}{
		{Fails, "does not pass in a closed copy of the project, even before a change."},
		{Slow, fmt.Sprintf("takes longer than %d minutes.", int(longestCheck.Minutes()))},
		{Leaks, "shows a key or a token of yours."},
	} {
		if n := count[one.why]; n > 0 {
			texts = append(texts, tasks(n, one.text))
		}
	}
	return strings.Join(texts, " ")
}
