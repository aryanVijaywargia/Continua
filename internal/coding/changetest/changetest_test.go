package changetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

const (
	line   = "For tests, builds and lint: start the command with `set -o pipefail`."
	passed = "ok  \tshop/cart\t0.1s"
	failed = "--- FAIL: TestCart (0.00s)\nFAIL\tshop/cart\t0.1s\nFAIL"
	piped  = "go test ./... | tail -5"
)

// world is a home folder with a project, its sessions and a line that Continua added.
type world struct {
	home, project, data string
	db                  *coding.DB
	change              *coding.SetupChange
}

type call struct {
	tool, line, output string
	isError            bool
}

var edit = call{tool: "Edit", output: "The file was changed."}

func bash(line, output string) call { return call{tool: "Bash", line: line, output: output} }

// newWorld has a session for each number of days, in which a check hid its failure, unless clean says so.
func newWorld(t *testing.T, sessions int, change func(*coding.SetupChange)) *world {
	t.Helper()
	here, err := filepath.Abs("../skilltest/testdata") // Not in /tmp, which the lock closes.
	require.NoError(t, err)
	home, err := os.MkdirTemp(here, "home")
	require.NoError(t, err)
	t.Cleanup(func() { _ = skilltest.TakeAway(home) })
	w := &world{home: home, project: filepath.Join(home, "shop"), data: filepath.Join(home, ".continua")}
	require.NoError(t, os.MkdirAll(w.data, 0o700))
	w.git(t, 40, "init", "-q")
	w.write(t, "go.mod", "module shop\n\ngo 1.21\n")
	w.write(t, "cart_test.go", "package cart\n\nimport \"testing\"\n\nfunc TestCart(t *testing.T) {}\n")
	w.write(t, "cart.go", "package cart // old\n")
	w.write(t, "CLAUDE.md", "Rules of last month.\n")
	w.commit(t, 30)
	w.write(t, "cart.go", "package cart // new\n")
	w.write(t, "answer.go", "package cart\n")
	w.write(t, "CLAUDE.md", "Rules of today.\n")
	w.commit(t, 1)

	for i := range sessions {
		w.session(t, i, 20-i, fmt.Sprintf("Add part %d to the cart", i+1),
			edit, bash(piped, failed), bash(piped, failed), edit, bash("go test ./...", passed))
	}
	w.db, err = coding.Open(t.Context(), filepath.Join(w.data, "coding.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, w.db.Close()) })
	progress, err := w.db.ReadOnce(t.Context(), claudecode.NewHistory(filepath.Join(home, "history")))
	require.NoError(t, err)
	require.Zero(t, progress.FilesFailed)

	findings, err := w.db.Findings(t.Context())
	require.NoError(t, err)
	subject := ""
	for i := range findings {
		if findings[i].Kind == coding.FindingUnmarked {
			subject = findings[i].ID
		}
	}
	add := &coding.SetupChange{
		Item: "a", Agent: agentlog.ClaudeCode, Kind: coding.KindAdvice, Name: line, Project: w.project, Subject: subject,
		Edit: agentsetup.Advice(w.project, filepath.Join(w.project, "CLAUDE.md"), line),
	}
	if change != nil {
		change(add)
	}
	id, err := w.db.SwitchOff(t.Context(), add)
	require.NoError(t, err)
	w.change, err = w.db.SetupChange(t.Context(), id)
	require.NoError(t, err)
	return w
}

func (w *world) write(t *testing.T, name, text string) {
	t.Helper()
	name = filepath.Join(w.project, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
	require.NoError(t, os.WriteFile(name, []byte(text), 0o600))
}

func (w *world) git(t *testing.T, daysAgo int, args ...string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(w.project, 0o700))
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", w.project, "-c", "user.name=dev", "-c", "user.email=dev@example.com"}, args...)...)
	at := time.Now().AddDate(0, 0, -daysAgo).Format(time.RFC3339)
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+at, "GIT_AUTHOR_DATE="+at)
	said, err := cmd.CombinedOutput()
	require.NoError(t, err, string(said))
}

func (w *world) commit(t *testing.T, daysAgo int) {
	t.Helper()
	w.git(t, daysAgo, "add", ".")
	w.git(t, daysAgo, "commit", "-q", "-m", "Work")
}

// session writes a history file of Claude Code with one request.
func (w *world) session(t *testing.T, number, daysAgo int, prompt string, calls ...call) {
	t.Helper()
	var text strings.Builder
	at, ids, parent := time.Now().AddDate(0, 0, -daysAgo), 0, ""
	add := func(kind string, message map[string]any) {
		ids++
		at = at.Add(time.Second)
		id := fmt.Sprintf("%08d-0000-4000-8000-%012d", number, ids)
		record := map[string]any{
			"type": kind, "uuid": id, "parentUuid": nil, "sessionId": fmt.Sprintf("s%d", number), "timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"),
			"cwd": w.project, "version": "2.1.190", "gitBranch": "gone", "isSidechain": false, "userType": "external", "message": message,
		}
		if parent != "" {
			record["parentUuid"] = parent
		} else {
			record["origin"], record["promptId"] = map[string]any{"kind": "human"}, "p"
		}
		parent = id
		data, err := json.Marshal(record)
		require.NoError(t, err)
		text.Write(append(data, '\n'))
	}
	add("user", map[string]any{"role": "user", "content": prompt})
	for i, c := range calls {
		id, input := fmt.Sprintf("toolu_%d_%d", number, i), map[string]any{"file_path": filepath.Join(w.project, "cart.go")}
		if c.line != "" {
			input = map[string]any{"command": c.line}
		}
		add("assistant", map[string]any{
			"role": "assistant", "id": fmt.Sprintf("msg_%d_%d", number, i), "model": "claude-opus-5-6", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
			"content": []any{map[string]any{"type": "tool_use", "id": id, "name": c.tool, "input": input}},
		})
		add("user", map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": c.output, "is_error": c.isError}}})
	}
	folder := filepath.Join(w.home, "history", "shop")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, fmt.Sprintf("s%d.jsonl", number)), []byte(text.String()), 0o600))
}

func (w *world) test(t *testing.T, do Agent) *Test {
	t.Helper()
	offer, err := Look(t.Context(), w.db, w.change)
	require.NoError(t, err)
	person, err := skilltest.ReadPerson(nil, w.home)
	require.NoError(t, err)
	return &Test{
		Change: w.change, Offer: offer, Model: "claude-opus-5-6", Home: w.home, Person: person, Data: w.data, Folder: folderOf(w.data, w.change),
		Runs: filepath.Join(w.home, ".cache", "1234"), AtOnce: 3, Say: func(string) {}, Do: do,
	}
}

func attempt(read int64, calls ...call) *skilltest.Attempt {
	a := &skilltest.Attempt{End: skilltest.EndDone, Version: "2.1.356", Dollars: 0.1, Tokens: skilltest.Tokens{Input: read}}
	for _, c := range calls {
		a.Calls = append(a.Calls, &skilltest.Call{Tool: c.tool, Line: c.line, Output: c.output, Failed: c.isError})
	}
	return a
}

// careful does as the line says when it has it.
func careful(_ context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
	if job.Expect.With {
		return attempt(80, edit, bash("set -o pipefail; "+piped, passed)), nil
	}
	return attempt(100, edit, bash(piped, passed), bash("go test ./...", passed)), nil
}

func play(t *testing.T, test *Test) *Report {
	t.Helper()
	last, err := test.Prepare(t.Context(), false)
	require.NoError(t, err)
	require.Nil(t, last)
	r, err := test.Play(t.Context())
	require.NoError(t, err)
	require.NoError(t, test.Close())
	return r
}

func TestPlay(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 5, nil)
	var lock sync.Mutex
	prompts := map[string]int{}
	test := w.test(t, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		lock.Lock()
		defer lock.Unlock()
		prompts[job.Prompt]++
		read := func(name string) string {
			text, _ := os.ReadFile(filepath.Join(job.Lock.Run, name))
			return string(text)
		}
		assert.Equal(t, "package cart // old\n", read("cart.go"), "the project as it was")
		assert.Empty(t, read("answer.go"), "nothing of what came later")
		assert.Contains(t, read("CLAUDE.md"), "Rules of today.", "and the instructions as they are")
		assert.Equal(t, job.Expect.With, strings.Contains(read("CLAUDE.md"), line))
		assert.Equal(t, job.Expect.With, strings.Contains(read("CLAUDE.md"), agentsetup.AdviceHeading))
		assert.Equal(t, []string{line}, job.Expect.Lines)
		assert.Contains(t, job.Lock.Closed, w.project)
		assert.Contains(t, job.Lock.Closed, w.data)
		said, err := exec.CommandContext(ctx, "git", "-C", job.Lock.Run, "status", "--short").CombinedOutput()
		assert.NoError(t, err)
		assert.Empty(t, string(said), "the agent sees no change of ours")
		for _, tell := range []string{"test", "with", "line", "true", "false"} {
			assert.NotContains(t, strings.TrimPrefix(job.Lock.Run, w.home), tell)
		}
		return careful(ctx, job)
	})
	r := play(t, test)
	assert.Equal(t, &verdict.ChangeVerdict{Problem: verdict.Gone, Without: 4, Kept: 4, Worse: []int{}}, r.Verdict)
	assert.Equal(t, 8, r.Runs)
	assert.Len(t, prompts, 4, "the newest four of five")
	assert.NotContains(t, prompts, "Add part 1 to the cart")
	headline, tone := r.Headline()
	assert.Equal(t, "The line works: the problem was gone, and your earlier requests still work", headline)
	assert.Equal(t, Good, tone)
	assert.Equal(t, []string{
		"A check ran in a way that can hide its error in 4 of 4 requests without the line, and in 0 with it.",
		"4 of 4 requests came out right both with the line and without it.",
		"The agent read 20% fewer tokens with the line. In so few runs that can be chance.",
	}, r.Says())
	assert.Contains(t, r.Text(), "8 runs with claude-opus-5-6.")

	last, err := Last(w.data, w.change)
	require.NoError(t, err)
	assert.Equal(t, r.Verdict, last.Verdict)
	files := 0
	require.NoError(t, filepath.WalkDir(filepath.Join(w.data, FolderName), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files++
		text, err := os.ReadFile(path)
		assert.NotContains(t, string(text), "to the cart", "the text of a request stays in the store")
		return err
	}))
	assert.Equal(t, 4, files, "the lock, the plan, the runs and the result, and no copy of the project")
	_, err = os.Stat(test.Runs)
	require.ErrorIs(t, err, os.ErrNotExist)
	text, err := os.ReadFile(filepath.Join(w.project, "CLAUDE.md"))
	require.NoError(t, err)
	assert.Contains(t, string(text), line, "the project itself stays as it is")

	again := w.test(t, careful)
	before, err := again.Prepare(t.Context(), false)
	require.NoError(t, err)
	require.NotNil(t, before)
	require.NoError(t, again.Close())
	again = w.test(t, careful)
	before, err = again.Prepare(t.Context(), true)
	require.NoError(t, err)
	require.Nil(t, before)
	require.NoError(t, again.Close())
	last, err = Last(w.data, w.change)
	require.NoError(t, err)
	require.NotNil(t, last, "a new start without a run takes nothing away")
	require.NoDirExists(t, filepath.Join(w.data, FolderName, w.change.ID(), "2"))
}

func TestPlay_Words(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		do       func(number int, with bool) *skilltest.Attempt
		runs     int
		headline string
		tone     Tone
	}{
		"worse each time": {
			do: func(number int, with bool) *skilltest.Attempt {
				if with && number == 3 {
					return attempt(1, edit, bash("go test ./...", failed))
				}
				return attempt(1, edit, bash(piped, passed), bash("go test ./...", passed))
			},
			runs: 12, headline: "With this line, one of your earlier requests does not work any more", tone: Bad,
		},
		"no difference": {
			do: func(int, bool) *skilltest.Attempt {
				return attempt(1, edit, bash(piped, passed), bash("go test ./...", passed))
			},
			runs: 8, headline: "The line made no difference to the problem in these runs", tone: NotYet,
		},
		"it did not come up": {
			do:   func(int, bool) *skilltest.Attempt { return attempt(1, edit, bash("go test ./...", passed)) },
			runs: 8, headline: "Your earlier requests still work. It is not clear yet if the line helps", tone: NotYet,
		},
		"no run comes to an end": {
			do: func(int, bool) *skilltest.Attempt {
				return &skilltest.Attempt{Broken: skilltest.Stopped, Why: "too long"}
			},
			runs: 8, headline: "Not sure: 8 runs do not say enough", tone: NotYet,
		},
		"the lock was in the way": {
			do: func(_ int, with bool) *skilltest.Attempt {
				a := attempt(1, edit, bash("go test ./...", passed))
				if with {
					a = attempt(1, edit, bash("go test ./...", failed))
					a.Refused = 1
				}
				return a
			},
			runs: 8, headline: "Not sure: 8 runs do not say enough", tone: NotYet,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, 4, nil)
			r := play(t, w.test(t, func(_ context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
				number := 0
				_, err := fmt.Sscanf(job.Prompt, "Add part %d", &number)
				return tt.do(number, job.Expect.With), err
			}))
			headline, tone := r.Headline()
			assert.Equal(t, tt.headline, headline)
			assert.Equal(t, tt.tone, tone)
			assert.Equal(t, tt.runs, r.Runs)
		})
	}
}

func TestPlay_GoesOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, nil)
	errStop := errors.New("stop")
	runs := 0
	first := w.test(t, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs > 2 {
			return nil, errStop
		}
		return careful(ctx, job)
	})
	first.AtOnce = 1
	_, err := first.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = first.Play(t.Context())
	require.ErrorIs(t, err, errStop)
	require.NoError(t, first.Close())
	w.write(t, "CLAUDE.md", "Rules of tomorrow.\n") // The test has its own copy.

	second := w.test(t, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		runs++
		text, err := os.ReadFile(filepath.Join(job.Lock.Run, "CLAUDE.md"))
		assert.NoError(t, err)
		assert.Contains(t, string(text), "Rules of today.")
		return careful(ctx, job)
	})
	second.AtOnce = 1
	r := play(t, second)
	assert.Equal(t, 6, r.Runs)
	assert.Equal(t, 7, runs, "none is done twice, but the one that stopped")
	assert.Equal(t, verdict.Gone, r.Verdict.Problem)
}

func TestLook_NoTest(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		sessions int
		change   func(*coding.SetupChange)
		says     string
	}{
		"too few requests": {2, nil, "Continua found only 2"},
		"for Codex":        {3, func(c *coding.SetupChange) { c.Agent = agentlog.Codex }, "this line is for Codex, and Continua can run only Claude Code in a test so far"},
		"for all projects": {3, func(c *coding.SetupChange) { c.Project = "" }, "this line is for all your projects"},
		"not a line":       {3, func(c *coding.SetupChange) { c.Kind = "skill" }, "only a line that Continua added"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, tt.sessions, tt.change)
			_, err := Look(t.Context(), w.db, w.change)
			require.ErrorIs(t, err, ErrNoTest)
			assert.ErrorContains(t, err, tt.says)
		})
	}
	t.Run("taken back", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, 3, nil)
		require.NoError(t, w.db.BringBack(t.Context(), w.change.ID()))
		change, err := w.db.SetupChange(t.Context(), w.change.ID())
		require.NoError(t, err)
		_, err = Look(t.Context(), w.db, change)
		require.ErrorIs(t, err, ErrNoTest)
	})
	t.Run("the same line for another agent", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, 3, nil)
		w.write(t, "AGENTS.md", "Rules for all.\n\n- "+line+"\n")
		play(t, w.test(t, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
			text, err := os.ReadFile(filepath.Join(job.Lock.Run, "AGENTS.md"))
			assert.NoError(t, err)
			assert.Equal(t, "Rules for all.\n\n", string(text))
			return careful(ctx, job)
		}))
	})
	t.Run("the line is there twice", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, 3, nil)
		w.write(t, "AGENTS.md", "Rules: "+line+"\n")
		test := w.test(t, careful)
		_, err := test.Prepare(t.Context(), false)
		require.ErrorIs(t, err, ErrNoTest)
		require.NoError(t, test.Close())
		assert.NoDirExists(t, filepath.Join(test.Folder, "1"), "no copy of the project stays")
	})
}
