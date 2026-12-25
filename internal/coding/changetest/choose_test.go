package changetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/madeup"
	"github.com/continua-ai/continua/internal/coding/skilltest"
)

// checks answers in place of the lock: what a folder of the project has in the file check.txt.
type checks struct {
	sync.Mutex
	lines []string
	// own is what the check of a request prints when it fails.
	own string
}

func (c *checks) try(_ context.Context, job *skilltest.Job, lines []string) (*skilltest.Attempt, error) {
	c.Lock()
	defer c.Unlock()
	a := &skilltest.Attempt{End: skilltest.EndDone}
	for _, line := range lines {
		if line == "go test ./..." && c.own != "" {
			a.Calls = append(a.Calls, &skilltest.Call{Tool: "Bash", Line: line, Failed: true, Output: "Exit code 1\n" + c.own})
			continue
		}
		c.lines = append(c.lines, strings.ReplaceAll(line, job.Lock.Run, "RUN"))
		folder := strings.TrimPrefix(line, "go test ")
		text, _ := os.ReadFile(filepath.Join(job.Lock.Run, folder, "check.txt")) // The top has none.
		switch string(text) {
		case "slow":
			a.End = skilltest.EndTime
			return a, nil
		case "unknown":
			return nil, fmt.Errorf("%w: Claude Code is ill", skilltest.ErrNotTried)
		case "port":
			a.Calls = append(a.Calls, &skilltest.Call{
				Tool: "Bash", Line: line, Failed: true,
				Output: "Exit code 1\n--- FAIL: TestTax\n    " + job.Lock.Run + "/tax.go:1: listen tcp 127.0.0.1:0: bind: operation not permitted\nFAIL",
			})
		default:
			a.Calls = append(a.Calls, &skilltest.Call{Tool: "Bash", Line: line, Output: passed})
		}
	}
	return a, nil
}

func TestPrepare_LeavesOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	folders := map[string]string{"port1": "port", "port2": "port", "slow1": "slow", "good1": "good", "ill1": "unknown", "good2": "good"}
	names := []string{"good2", "ill1", "good1", "slow1", "port2", "port1"}
	for name, text := range folders {
		w.Write(t, name+"/a.go", "package a\n")
		w.Write(t, name+"/check.txt", text)
	}
	w.Commit(t, 0, "Work")
	for _, name := range names {
		w.Write(t, name+"/a.go", "package a\n\n// A is new.\nconst A = 1\n")
		w.Commit(t, 0, "Add the number of "+name)
	}
	is := &checks{}
	var said []string
	test := newTest(t, w, careful)
	test.Try, test.Say = is.try, func(line string) { said = append(said, line) }
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, []string{"Add part 2 to the cart", "Add part 1 to the cart", "Add the number of good1", "Add the number of ill1"}, texts(test.Requests))
	assert.Len(t, test.leftOut, 3)
	assert.Equal(t, "2 tasks were left out: their checks do not pass in a closed copy of the project, even before a change. "+
		"1 task was left out: its check takes longer than 5 minutes.", test.LeftOutText())
	all := strings.Join(said, "\n")
	assert.Contains(t, all, "left out: its check does not pass in a closed copy, even before a change (go test ./port1): ./tax.go:1: listen tcp 127.0.0.1:0: bind: operation not permitted.")
	assert.Contains(t, all, "it could not be tried: Claude Code is ill.")
	assert.Equal(t, 2, len(slices.DeleteFunc(slices.Clone(is.lines), func(line string) bool { return line != "go test ./..." })), "a request with its own check")
	copies, err := filepath.Glob(filepath.Join(test.started, "project-*"))
	require.NoError(t, err)
	assert.Len(t, copies, 8, "those of the tasks that were left out are gone")

	r, err := test.Play(t.Context())
	require.NoError(t, err)
	require.NoError(t, test.Close())
	assert.Equal(t, 8, r.Runs)
	assert.Contains(t, r.Says(), test.LeftOutText())
	no, err := NoStart(w.Data, w.Change)
	require.NoError(t, err)
	assert.Empty(t, no)
}

func TestPrepare_TooFewLeft(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	w.Write(t, "port/a.go", "package a\n")
	w.Write(t, "port/check.txt", "port")
	w.Commit(t, 0, "Work")
	w.Write(t, "port/a.go", "package a\n\n// A is new.\nconst A = 1\n")
	w.Commit(t, 0, "Add the number of the port")
	test := newTest(t, w, careful)
	test.Try = (&checks{}).try
	_, err := test.Prepare(t.Context(), false)
	require.ErrorIs(t, err, ErrNoTest)
	require.ErrorContains(t, err, "only 2 of 3 are left. 1 task was left out: its check does not pass")
	require.NoError(t, test.Close())
	assert.NoDirExists(t, test.started)
	no, err := NoStart(w.Data, w.Change)
	require.NoError(t, err)
	assert.Equal(t, "The last start came to no run, because only 2 of 3 tasks were left. 1 task was left out: its check does not pass in a closed copy of the project, even before a change.", no)

	test = newTest(t, w, careful)
	play(t, test) // Without the tries.
	no, err = NoStart(w.Data, w.Change)
	require.NoError(t, err)
	assert.Empty(t, no)
}

// TestPrepare_Requests has checks that pass only after the work of the request. That is no reason to leave it out.
func TestPrepare_Requests(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4, nil)
	var said []string
	test := newTest(t, w, careful)
	test.Try, test.Say = (&checks{own: "FAIL\t./discount/... [setup failed]"}).try, func(line string) { said = append(said, line) }
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	assert.Len(t, test.Requests, 4)
	assert.Contains(t, strings.Join(said, "\n"), "it could not be tried: its check needs the work of the task (go test ./...): FAIL ./discount/... [setup failed].")
	require.NoError(t, test.Close())

	test = newTest(t, w, careful)
	test.Try = (&checks{own: "listen tcp: bind: operation not permitted"}).try
	_, err = test.Prepare(t.Context(), false)
	require.ErrorContains(t, err, "only 0 of 4 are left. 4 tasks were left out: their checks do not pass")
	require.NoError(t, test.Close())
}

// TestPrepare_Remembers starts twice. The second start tries only what nobody knows.
func TestPrepare_Remembers(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	for name, text := range map[string]string{"port": "port", "ill": "unknown", "good": "good"} {
		w.Write(t, name+"/a.go", "package a\n")
		w.Write(t, name+"/check.txt", text)
	}
	w.Commit(t, 0, "Work")
	for _, name := range []string{"good", "ill", "port"} {
		w.Write(t, name+"/a.go", "package a\n\n// A is new.\nconst A = 1\n")
		w.Commit(t, 0, "Add the number of "+name)
	}
	start := func(isAgain bool, change func(*Test)) (test *Test, tried int, said string) {
		is, lines := &checks{}, []string{}
		test = newTest(t, w, careful)
		test.Try, test.Say = is.try, func(line string) { lines = append(lines, line) }
		if change != nil {
			change(test)
		}
		_, err := test.Prepare(t.Context(), isAgain)
		require.NoError(t, err)
		require.NoError(t, test.Close())
		assert.Len(t, test.Requests, 4)
		assert.Len(t, test.leftOut, 1)
		return test, len(is.lines), strings.Join(lines, "\n")
	}
	test, tried, said := start(false, nil)
	assert.Equal(t, 5, tried)
	assert.Contains(t, said, "Try 5 of at most 12, ")
	name := filepath.Join(test.Folder, triesName)
	text, err := os.ReadFile(name)
	require.NoError(t, err)
	assert.NotContains(t, string(text), "listen", "no output of a check stays")

	_, tried, said = start(false, nil)
	assert.Equal(t, 1, tried, "only the ill one")
	assert.Contains(t, said, "Copying your project as it was before the next task.", "only for the ill one")
	assert.Equal(t, 1, strings.Count(said, "left out, as at the last start."))
	assert.Equal(t, 3, strings.Count(said, "its check passed at the last start."))
	assert.Equal(t, 1, strings.Count(said, "it could not be tried"), "that is no answer, so it is tried again")

	_, tried, _ = start(true, nil)
	assert.Equal(t, 5, tried, "--again")

	for what, change := range map[string]func(*tries){
		"another Continua": func(known *tries) { known.Program = "another" },
		"too old": func(known *tries) {
			for key, one := range known.Tried {
				one.At = one.At.Add(-asBefore)
				known.Tried[key] = one
			}
		},
	} {
		known := readTries(test.Folder, test.AtOnce)
		change(known)
		data, err := json.Marshal(known)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(name, data, 0o600))
		_, tried, _ = start(false, nil)
		assert.Equal(t, 5, tried, what)
	}
	require.NoError(t, os.WriteFile(name, []byte("{"), 0o600))
	_, tried, _ = start(false, nil)
	assert.Equal(t, 5, tried, "damaged")
}

// TestPrepare_GoesOn has more commits that no run can do than a start tries. The next start gets to the good ones.
func TestPrepare_GoesOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 1, nil)
	names := append(make([]string, 0, 3+mostTried), "good1", "good2", "good3")
	for i := range mostTried {
		names = append(names, fmt.Sprintf("port%d", i))
	}
	for _, name := range names {
		w.Write(t, name+"/a.go", "package a\n")
		w.Write(t, name+"/check.txt", strings.TrimRight(name, "0123456789"))
	}
	w.Commit(t, 0, "Work")
	for _, name := range names {
		w.Write(t, name+"/a.go", "package a\n\n// A is new.\nconst A = 1\n")
		w.Commit(t, 0, "Add the number of "+name)
	}
	test := newTest(t, w, careful)
	test.Try = (&checks{}).try
	_, err := test.Prepare(t.Context(), false)
	require.ErrorContains(t, err, "only 1 of 12 are left. 11 tasks were left out")
	require.ErrorContains(t, err, "There are more commits. The same command goes on with them")
	require.NoError(t, test.Close())

	is := &checks{}
	test = newTest(t, w, careful)
	test.Try = is.try
	_, err = test.Prepare(t.Context(), false)
	require.NoError(t, err)
	require.NoError(t, test.Close())
	assert.Len(t, test.Requests, 4)
	assert.Len(t, test.leftOut, mostTried)
	assert.Len(t, is.lines, 4, "one more port, and the good ones")

	// All is known now, so nothing is copied before the person said yes.
	var said []string
	test = newTest(t, w, careful)
	test.Try, test.Say = is.try, func(line string) { said = append(said, line) }
	_, err = test.Prepare(t.Context(), false)
	require.NoError(t, err)
	assert.Len(t, test.Requests, 4)
	assert.Len(t, is.lines, 4)
	copies, err := filepath.Glob(filepath.Join(test.started, "project-*"))
	require.NoError(t, err)
	assert.Empty(t, copies)
	assert.NoDirExists(t, test.Runs)
	assert.Contains(t, strings.Join(said, "\n"), "the runs also get", "it is known from the last start")
	assert.Len(t, is.lines, 4)
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 8, r.Runs)
	require.NoError(t, test.Close())
}

// numbered makes a commit with a change in each of some folders. The name of a folder without its number says how its check ends.
func numbered(t *testing.T, w *madeup.World, names ...string) {
	t.Helper()
	for _, name := range names {
		w.Write(t, name+"/a.go", "package a\n")
		w.Write(t, name+"/check.txt", strings.TrimRight(name, "0123456789"))
	}
	w.Commit(t, 0, "Work")
	for _, name := range names {
		w.Write(t, name+"/a.go", "package a\n\n// A is new.\nconst A = 1\n")
		w.Commit(t, 0, "Add the number of "+name)
	}
}

// TestPrepare_SameAgain has a request whose check nobody can try, so nothing remembers it. It stays before the commits.
func TestPrepare_SameAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	numbered(t, w, "good1", "good2", "good3", "good4", "good5", "good6")
	var first []string
	for i := range 3 {
		test := newTest(t, w, careful)
		test.Try = (&checks{own: "FAIL\t./discount/... [setup failed]"}).try
		_, err := test.Prepare(t.Context(), false)
		require.NoError(t, err)
		if i == 0 {
			first = texts(test.Requests)
			assert.Contains(t, first, "Add part 1 to the cart")
			assert.Contains(t, first, "Add part 2 to the cart")
		}
		assert.Equal(t, first, texts(test.Requests))
		require.NoError(t, test.Close())
	}
}

// TestPrepare_NoMoreThanNeeded has places for more checks than the test needs. A second start tries none beside those it knows.
func TestPrepare_NoMoreThanNeeded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	numbered(t, w, "good1", "good2", "good3", "good4", "good5", "good6", "port1", "port2")
	var first []string
	for i := range 2 {
		is := &checks{}
		test := newTest(t, w, careful)
		test.Try, test.AtOnce = is.try, 6
		_, err := test.Prepare(t.Context(), false)
		require.NoError(t, err)
		require.NoError(t, test.Close())
		if i == 0 {
			first = texts(test.Requests)
			assert.Len(t, is.lines, 6)
			continue
		}
		assert.Equal(t, first, texts(test.Requests))
		assert.Empty(t, is.lines)
	}
}

// TestPrepare_OneIll has one task that Claude Code never works for. At the next start the others are known, and not tried.
func TestPrepare_OneIll(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	numbered(t, w, "good1", "ill1")
	is, works, breaks := (&checks{}).try, true, false
	start := func() (*Test, error) {
		test := newTest(t, w, careful)
		test.Try = func(ctx context.Context, job *skilltest.Job, lines []string) (*skilltest.Attempt, error) {
			if !works || strings.Contains(strings.Join(lines, ""), "ill") {
				return nil, fmt.Errorf("%w: %w: it did not start in time", skilltest.ErrNotTried, skilltest.ErrNoStart)
			}
			if breaks {
				return (&checks{own: "FAIL\tlisten: operation not permitted"}).try(ctx, job, lines)
			}
			return is(ctx, job, lines)
		}
		_, err := test.Prepare(t.Context(), false)
		return test, errors.Join(err, test.Close())
	}
	for range 2 {
		test, err := start()
		require.NoError(t, err)
		assert.Len(t, test.Requests, 4)
	}
	breaks = true
	test, err := start()
	require.NoError(t, err)
	assert.Len(t, test.Requests, 3, "the check of the one that it tried does not pass any more")
	assert.Len(t, test.leftOut, 1)
	works = false
	_, err = start()
	require.ErrorContains(t, err, "Claude Code does not work in a closed copy of your project")
}

// TestPrepare_ManyLack has more commits that lack a module than a start looks at.
func TestPrepare_ManyLack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	sum := "h1:" + strings.Repeat("A", 43) + "=\n"
	w.Write(t, "go.mod", "module shop\n\ngo 1.24\n\nrequire example.com/none v1.2.3\n")
	w.Write(t, "go.sum", "example.com/none v1.2.3 "+sum+"example.com/none v1.2.3/go.mod "+sum)
	numbered(t, w, "good1", "good2")
	for i := range mostLacking + 1 {
		w.Write(t, fmt.Sprintf("far%d/a.go", i), "package far\n\nimport _ \"example.com/none\"\n")
	}
	w.Commit(t, 0, "More work")
	for i := range mostLacking + 1 {
		w.Write(t, fmt.Sprintf("far%d/b.go", i), "package far\n\n// B is new.\nconst B = 1\n")
		w.Commit(t, 0, fmt.Sprintf("Add the number of the far shop %d", i))
	}
	for _, want := range []int{2, 4} {
		test := newTest(t, w, careful)
		test.Try = (&checks{}).try
		_, err := test.Prepare(t.Context(), false)
		if want == 4 {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "There are more commits. The same command goes on with them")
		}
		assert.Len(t, test.Requests, want)
		require.NoError(t, test.Close())
	}
}

// TestPrepare_Untried has a commit that nobody could try beside enough that passed.
func TestPrepare_Untried(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	for _, name := range []string{"good1", "good2", "unknown"} {
		w.Write(t, name+"/a.go", "package a\n")
		w.Write(t, name+"/check.txt", strings.TrimRight(name, "12"))
	}
	w.Commit(t, 0, "Work")
	for _, name := range []string{"good1", "good2", "unknown"} {
		w.Write(t, name+"/a.go", "package a\n\n// A is new.\nconst A = 1\n")
		w.Commit(t, 0, "Add the number of "+name)
	}
	test := newTest(t, w, careful)
	test.Try, test.AtOnce = (&checks{}).try, 5
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"Add part 2 to the cart", "Add part 1 to the cart", "Add the number of good1", "Add the number of good2"}, texts(test.Requests))
	assert.Empty(t, test.leftOut)
	require.NoError(t, test.Close())
}

// TestTryAll_Says has checks that take long. The person sees that it goes on.
func TestTryAll_Says(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, nil)
	test := newTest(t, w, careful)
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	require.NoError(t, test.makeReady(t.Context()))
	synctest.Test(t, func(t *testing.T) {
		said := []string{}
		test.Say = func(line string) { said = append(said, line) }
		test.Try = func(context.Context, *skilltest.Job, []string) (*skilltest.Attempt, error) {
			time.Sleep(45 * time.Second)
			return &skilltest.Attempt{End: skilltest.EndDone}, nil
		}
		whys, _, err := test.tryAll(t.Context(), test.Requests[:1], readTries(test.Folder, test.AtOnce), 3)
		require.NoError(t, err)
		assert.Equal(t, []*failure{nil}, whys)
		name := "Try 3 of at most 12, " + test.Requests[0].ID() + ": "
		assert.Equal(t, []string{
			name + "started.",
			"Still trying. The longest check runs for 20s now, and has 5 minutes.",
			"Still trying. The longest check runs for 40s now, and has 5 minutes.",
			name + "its check passed, in 45s.",
		}, said)
	})
	require.NoError(t, test.Close())
}

// TestPrepare_NoStart has a Claude Code that does not work behind the lock. Nobody is asked to start runs with it.
func TestPrepare_NoStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 5, nil)
	test, tries := newTest(t, w, careful), 0
	is := (&checks{}).try
	test.AtOnce = 1
	test.Try = func(context.Context, *skilltest.Job, []string) (*skilltest.Attempt, error) {
		tries++
		return nil, fmt.Errorf("%w: %w: it did not run them (failed no sandbox here)", skilltest.ErrNotTried, skilltest.ErrNoStart)
	}
	_, err := test.Prepare(t.Context(), false)
	require.ErrorContains(t, err, "Claude Code does not work in a closed copy of your project, so no run could: it did not run them (failed no sandbox here). No run was started. `claude doctor` ")
	assert.Equal(t, 4, tries)
	require.NoError(t, test.Close())
	assert.NoDirExists(t, test.started)

	test, tries = newTest(t, w, careful), 0
	test.AtOnce = 1
	test.Try = func(ctx context.Context, job *skilltest.Job, lines []string) (*skilltest.Attempt, error) {
		if tries++; tries == 1 {
			return nil, fmt.Errorf("%w: %w: it did not start in time", skilltest.ErrNotTried, skilltest.ErrNoStart)
		}
		return is(ctx, job, lines)
	}
	_, err = test.Prepare(t.Context(), false)
	require.NoError(t, err, "it works for the others")
	assert.Len(t, test.Requests, 4)
	require.NoError(t, test.Close())
}

// TestPrepare_Works starts Claude Code before anything is copied. When it does not work there, that is the end.
func TestPrepare_Works(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 5, nil)
	for _, works := range []bool{true, false} {
		var said []string
		is := &checks{}
		test := newTest(t, w, careful)
		test.Try, test.Say = is.try, func(line string) { said = append(said, line) }
		test.Works = func(_ context.Context, job *skilltest.Job) error {
			assert.DirExists(t, job.Lock.Run)
			copies, err := filepath.Glob(filepath.Join(test.started, "project-*"))
			require.NoError(t, err)
			assert.Empty(t, copies)
			if works {
				return nil
			}
			return fmt.Errorf("%w: %w: its sandbox did not start", skilltest.ErrNotTried, skilltest.ErrNoStart)
		}
		_, err := test.Prepare(t.Context(), !works)
		if works {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "Claude Code does not work in a closed folder, so no run could: its sandbox did not start. No run was started. `claude doctor` ")
			assert.NotContains(t, strings.Join(said, "\n"), "Copying")
		}
		require.NoError(t, test.Close())
		assert.NoDirExists(t, test.Runs)
	}
}

// TestPrepare_LacksModule has a commit whose tests need a module that is not here. Nothing is copied for it.
func TestPrepare_LacksModule(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, nil)
	sum := "h1:" + strings.Repeat("A", 43) + "=\n"
	w.Write(t, "go.mod", "module shop\n\ngo 1.24\n\nrequire example.com/none v1.2.3\n")
	w.Write(t, "go.sum", "example.com/none v1.2.3 "+sum+"example.com/none v1.2.3/go.mod "+sum)
	w.Write(t, "far/a.go", "package far\n\nimport _ \"example.com/none\"\n")
	w.Commit(t, 0, "Work")
	w.Write(t, "far/b.go", "package far\n\n// B is new.\nconst B = 1\n")
	w.Commit(t, 0, "Add the number of the far shop")
	var said []string
	test := newTest(t, w, careful)
	test.Try, test.Say = (&checks{}).try, func(line string) { said = append(said, line) }
	_, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	assert.Len(t, test.Requests, 3)
	assert.Contains(t, strings.Join(said, "\n"), ": left out: its check needs the Go module example.com/none v1.2.3, which is not on this computer.")
	assert.Equal(t, "1 task was left out: its check needs a Go module that the closed copy does not have.", test.LeftOutText())
	require.NoError(t, test.Close())
}

func TestMovedTo(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]string{
		"cd /home/u/shop/web && npm test":    "cd /run/$1/copy/web && npm test",
		"cd /home/u/shop; make test":         "cd /run/$1/copy; make test",
		"make -C /home/u/shop":               "make -C /run/$1/copy",
		"go test ./...":                      "go test ./...",
		"cd /home/u/shop-web && npm test":    "",
		"cd ~/other && npm test":             "",
		"go test ./... > /tmp/out.txt":       "",
		`cd "$HOME/shop" && go test ./...`:   "",
		"cd /home/u/shop && ls /home/u/data": "",
	} {
		got, isInside := movedTo(line, "/home/u/shop", "/run/$1/copy", "/home/u")
		assert.Equal(t, want, got)
		assert.Equal(t, want != "", isInside, line)
	}
}

func TestLeftOutText(t *testing.T) {
	t.Parallel()
	assert.Empty(t, leftOutText(nil))
	assert.Equal(t, "1 task was left out: its check takes longer than 5 minutes. 2 tasks were left out: their checks show a key or a token of yours.",
		leftOutText([]LeftOut{{Why: Leaks}, {Why: Slow}, {Why: Leaks}}))
}

func TestReason(t *testing.T) {
	t.Parallel()
	assert.Equal(t, ": listen: operation not permitted", reason("error here\nlisten: operation not permitted\n"))
	assert.Equal(t, ": an error came", reason("=== RUN\n  an error came.\nFAIL"))
	assert.Equal(t, ": FAIL", reason("\nFAIL\n"))
	assert.Equal(t, ": deny network-outbound 0.0.0.0:4 (host is not on the allow list)", reason("--- FAIL: TestA\nit was denied\n<sandbox_violations>\ndeny network-outbound 0.0.0.0:4 (host is not on the allow list)\n"))
	assert.Equal(t, ": --- FAIL: TestA (0.00s)", reason("a warning: no error\n--- FAIL: TestA (0.00s)\n"))
	assert.Equal(t, ": a.go:8:2: example.com/none@v1.2.3: module lookup disabled by GOPROXY=off", reason("# shop\na.go:8:2: example.com/none@v1.2.3: module lookup disabled by GOPROXY=off\nFAIL\n"))
	assert.Empty(t, reason(" \n"))
	assert.Len(t, []rune(reason(strings.Repeat("ä", 300))), 206)
}
