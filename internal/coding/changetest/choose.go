package changetest

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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
	mostLacking  = 30 // Commits that need a module that is not here. To see that takes a second or two for each.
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
	Lacks Why = "lacks"
)

// choose tries the tasks in copies of the project and keeps those whose check passes there, until it has enough. A check
// can need the network, a port or a package that a run does not have. To find that out takes no model. isAgain forgets the
// tries of an earlier start.
func (t *Test) choose(ctx context.Context, isAgain bool) error {
	next, known := append(append([]Request{}, t.Requests...), t.spare...), readTries(t.Folder, t.AtOnce)
	if isAgain {
		clear(known.Tried)
	}
	t.Requests, t.leftOut = nil, nil
	if t.Try != nil {
		if err := t.works(ctx); err != nil {
			return err
		}
		t.Say("Continua tries the check of each task in a closed copy, before anything is changed. This asks no model, and can take some minutes.")
	}
	lacking := 0
	for tried := 0; len(t.Requests) < verdict.MostRequests && tried < mostTried; {
		size := verdict.MostRequests - len(t.Requests)
		if t.Try != nil { // More than it needs, at the same time, because the first one can fail.
			size = max(size, t.AtOnce)
		}
		var some []Request
		sure := len(t.Requests)
		for ; len(next) > 0 && len(some) < min(size, mostTried-tried) && sure < verdict.MostRequests && lacking < mostLacking; next = next[1:] {
			one := &next[0]
			last, isKnown := known.of(one)
			if t.Try == nil || isKnown && last.Why == "" {
				sure++
				some = append(some, *one)
				continue
			}
			if isKnown { // So the next start gets to other ones.
				t.leaveOut(one, last.Why)
				t.Say(one.ID() + ": left out, as at the last start. --again tries it once more.")
				continue
			}
			module, err := skilltest.MissingModule(ctx, t.Change.Project, one.Commit, one.files, filepath.Join(t.Runs, "modules"))
			if err != nil {
				return err
			}
			if module != "" {
				lacking++
				t.leaveOut(one, Lacks)
				t.Say(fmt.Sprintf("%s: left out: its check needs the Go module %s, which is not on this computer.", one.ID(), module))
				if err := known.add(one, Lacks, nil); err != nil {
					return err
				}
				continue
			}
			some = append(some, *one)
		}
		if len(some) == 0 {
			break
		}
		if err := t.tryCopies(ctx, some, known, tried+1); err != nil {
			return err
		}
		tried += len(some)
	}
	n := len(t.Requests)
	t.Unseen = t.unseen(t.past) // A request with the problem can be gone.
	if t.Try != nil {
		if err := t.noteStart(n < verdict.FewestRequests); err != nil {
			return err
		}
	}
	if n < verdict.FewestRequests {
		more := ". With --again it tries them once more"
		if len(next) > 0 {
			more = ". There are more commits. The same command goes on with them, and with --again it tries all of them once more"
		}
		return fmt.Errorf("%w: it needs %d earlier tasks, and only %d of %d are left. %s", ErrNoTest, verdict.FewestRequests, n, n+len(t.leftOut), strings.TrimSuffix(t.LeftOutText(), ".")+more)
	}
	return nil
}

// failure is why a check did not pass.
type failure struct {
	text string
	why  Why
}

// tryCopies makes the copies for the tasks whose check it has to try, and keeps the tasks that can stay, as many as the test
// takes.
func (t *Test) tryCopies(ctx context.Context, some []Request, known *tries, first int) error {
	if t.Try != nil {
		if err := t.copyAll(ctx, slices.DeleteFunc(slices.Clone(some), func(r Request) bool {
			_, isKnown := known.of(&r)
			return isKnown
		})); err != nil {
			return err
		}
		for i := range some {
			one, _ := known.of(&some[i])
			for _, text := range one.Gets { // Of the last start, because nothing was copied for it now.
				t.sayOnce(text)
			}
		}
	}
	whys, untried, err := t.tryAll(ctx, some, known, first)
	if err != nil {
		return err
	}
	if err := t.mustWork(ctx, some, whys, known); err != nil {
		return err
	}
	keeps := map[int]bool{}
	for _, second := range []bool{false, true} { // A commit that nobody could try is the second choice.
		for i := range some {
			if whys[i] == nil && len(t.Requests) < verdict.MostRequests && (untried[i] && some[i].Change != "") == second {
				t.Requests, keeps[i] = append(t.Requests, some[i]), true
			}
		}
	}
	for i := range some {
		if keeps[i] {
			continue
		}
		one := &some[i]
		if whys[i] != nil {
			t.leaveOut(one, whys[i].why)
		}
		if err := takeAway(t.base(one, false), t.base(one, true), t.packages(one)); err != nil {
			return err
		}
	}
	return nil
}

// mustWork is an error when Claude Code did not work in any closed copy, because the runs could not work either. When it
// worked at an earlier start, one of those tasks says if it still does. When its check does not pass any more, it is left out:
// whys are the failures of some.
func (t *Test) mustWork(ctx context.Context, some []Request, whys []*failure, known *tries) error {
	if t.noStart == nil || t.canRun.Load() {
		return nil
	}
	all := slices.Concat(t.Requests, some)
	for i := range all {
		one := &all[i]
		if last, isKnown := known.of(one); !isKnown || last.Why != "" {
			continue
		}
		t.Say("Claude Code did not work there. Continua tries it once more with a task whose check passed at the last start.")
		if err := t.copyAll(ctx, all[i:i+1]); err != nil {
			return err
		}
		why, err := t.try(ctx, one)
		if err != nil && !errors.Is(err, skilltest.ErrNotTried) {
			return err
		}
		if why != nil {
			t.Say(one.ID() + ": left out: " + why.text + ".")
			if n := len(t.Requests); i >= n {
				whys[i-n] = why
			} else {
				t.leaveOut(one, why.why)
				t.Requests = slices.Delete(t.Requests, i, i+1)
			}
			return known.add(one, why.why, nil)
		}
		if t.canRun.Load() {
			return nil
		}
		break
	}
	return noRun("a closed copy of your project", t.noStart)
}

// works starts Claude Code in an empty project. When it does not work even there, nobody has to wait for the copies.
func (t *Test) works(ctx context.Context) error {
	if t.Works == nil {
		return nil
	}
	t.Say("Continua starts Claude Code once behind the lock of the runs, to see if it works. This asks no model.")
	folder := filepath.Join(t.Runs, hash(t.started, rand.Text()))
	run := filepath.Join(folder, "copy")
	if err := os.MkdirAll(run, 0o700); err != nil {
		return fmt.Errorf("make an empty project: %w", err)
	}
	defer func() { _ = skilltest.TakeAway(folder) }()
	if err := skilltest.Commit(ctx, run); err != nil {
		return err
	}
	const longest = 2 * time.Minute
	err := t.Works(ctx, &skilltest.Job{
		Claude: t.Claude, Out: filepath.Join(folder, "out"), Limit: longest,
		Lock:   &skilltest.Lock{Run: run, Home: t.Home, Person: t.Person, Closed: []string{t.Change.Project, t.Data}},
		Expect: skilltest.Expect{Lines: []string{t.line()}},
	})
	if errors.Is(err, skilltest.ErrNoStart) {
		return noRun("a closed folder", err)
	}
	return err
}

// noRun is the end of the test because of a Claude Code that does not work.
func noRun(where string, err error) error {
	why := strings.TrimPrefix(strings.TrimPrefix(err.Error(), skilltest.ErrNotTried.Error()+": "), skilltest.ErrNoStart.Error()+": ")
	return fmt.Errorf("Claude Code does not work in %s, so no run could: %s. No run was started. `claude doctor` looks for what is wrong with Claude Code, and `claude update` gets its newest version. Then start this test again", where, why) //nolint:staticcheck // ST1005: a name.
}

func (t *Test) copyAll(ctx context.Context, some []Request) error {
	switch n := len(some); n {
	case 0:
		return nil
	case 1:
		t.Say("Copying your project as it was before the next task.")
	default:
		t.Say(fmt.Sprintf("Copying your project as it was before each of %d tasks.", n))
	}
	for i := range some {
		if err := t.copyProject(ctx, &some[i]); err != nil {
			return err
		}
	}
	return t.supply(ctx, some)
}

// makeReady makes the copies for the tasks that have none yet, because nobody had to try them at this start.
func (t *Test) makeReady(ctx context.Context) error {
	var some []Request
	for i := range t.Requests {
		if t.supplies[t.Requests[i].key()] == nil {
			some = append(some, t.Requests[i])
		}
	}
	return t.copyAll(ctx, some)
}

func (t *Test) leaveOut(r *Request, why Why) {
	t.leftOut = append(t.leftOut, LeftOut{Session: r.Session, Change: r.Change, Why: why})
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
	if !errors.Is(err, skilltest.ErrNoStart) {
		t.canRun.Store(true)
	}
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
		if name, isLacking := skilltest.LacksModule(output); isLacking {
			text := "its check needs a Go module that the closed copy does not have"
			if name != "" {
				text += ": " + name
			}
			return &failure{text: text, why: Lacks}, nil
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
	// Go names the module that it could not get, after the one that asks for it.
	regexp.MustCompile(`\S@v\S+: (Get |reading |missing go\.sum|module lookup)`),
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
		return fmt.Sprintf("%d tasks were left out: their checks ", n) + strings.NewReplacer("does ", "do ", "takes ", "take ", "shows ", "show ", "needs ", "need ").Replace(why)
	}
	var texts []string
	for _, one := range []struct {
		why  Why
		text string
	}{
		{Fails, "does not pass in a closed copy of the project, even before a change."},
		{Slow, fmt.Sprintf("takes longer than %d minutes.", int(longestCheck.Minutes()))},
		{Leaks, "shows a key or a token of yours."},
		{Lacks, "needs a Go module that the closed copy does not have."},
	} {
		if n := count[one.why]; n > 0 {
			texts = append(texts, tasks(n, one.text))
		}
	}
	return strings.Join(texts, " ")
}
