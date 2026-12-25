package repair

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/coding/helper"
)

// blocked stores a session in which a hook blocked a push.
func blocked(t *testing.T, db *coding.DB, project string, daysAgo int, says string) {
	t.Helper()
	at, id := time.Now().AddDate(0, 0, -daysAgo), fmt.Sprintf("s%d", daysAgo)
	batch := agentlog.Batch{
		Folder: project,
		Requests: []agentlog.Request{{
			Number: 1, RecordID: id, CopyKey: id, Typed: true, Start: at, End: at, FirstSeq: 1, Answer: id + "-1",
		}},
		Steps: []agentlog.Step{
			{Seq: 1, Request: 1, SourceID: id + "-1", Message: id + "-1", Kind: agentlog.Answer, Name: "model", Start: at, End: at},
			{Seq: 2, Request: 1, SourceID: id + "-2", Message: id + "-1", Kind: agentlog.Tool, Name: "Bash", Command: true, Mark: agentlog.HookBlocked, Start: at, End: at},
		},
		Commands: []agentlog.Command{{Seq: 2, Text: "git push --force"}},
		Texts: []agentlog.Text{
			{Role: agentlog.Prompt, N: 1, At: at, Text: "Push it"},
			{Role: agentlog.Output, N: 2, At: at, Text: "PreToolUse:Bash hook error: [guard.sh]: " + says},
		},
	}
	source := &agentlog.Source{Agent: agentlog.ClaudeCode, Key: id, SessionID: id, MainKey: id}
	require.NoError(t, db.Import(t.Context(), source, func(u *coding.Update) error {
		return u.Apply(&batch, 0, &coding.Position{Offset: 1, Size: 1, ModTime: at, ReaderVersion: 1})
	}))
}

func TestLine(t *testing.T) {
	const line = "Before `git push`, open a pull request and never push with force."
	var task helper.Task
	writes := "- " + line + "\n"
	p := newPlace(t, func(_ context.Context, given *helper.Task) (string, error) {
		task = *given
		if writes != "" {
			put(t, given.Folder, lineFile, writes)
		}
		return "It asks for a pull request.", nil
	})
	ctx, project := t.Context(), filepath.Join(p.home, "harbor")
	rules := put(t, project, "CLAUDE.md", "# Harbor\n")
	scope := &answers.SetupScope{Places: &agentsetup.Places{}, Projects: []coding.Repository{{ID: coding.RepositoryIn(project).ID, Name: "harbor", Path: project}}}
	view := func(do func(db *coding.DB)) {
		t.Helper()
		require.NoError(t, p.section.View(func(db *coding.DB) error {
			do(db)
			return nil
		}))
	}
	claim := func() (found *answers.Claim) {
		t.Helper()
		view(func(db *coding.DB) {
			claims, err := answers.Claims(ctx, db, scope, &coding.Filter{}, string(coding.HabitRefused))
			require.NoError(t, err)
			require.Len(t, claims, 1)
			found = &claims[0]
		})
		return found
	}
	start := func() (*coding.Repair, error) {
		var target *answers.LineTarget
		id := claim().ID
		view(func(db *coding.DB) {
			var err error
			target, err = answers.LineTargetOf(ctx, db, scope, id)
			require.NoError(t, err)
		})
		return p.StartLine(ctx, target)
	}
	view(func(db *coding.DB) {
		for i := range 3 {
			blocked(t, db, project, 9-i, "force push is off, open a pull request or set SKIP_GUARD=1")
		}
	})
	asks := claim()
	assert.True(t, scope.CanWrite(asks))
	assert.Empty(t, scope.FileFor(ctx, asks).Path, "it is a task")

	// The line of the agent is the change of the claim, and nothing is written before the user adds it.
	started, err := start()
	require.NoError(t, err)
	assert.Equal(t, []any{answers.KindLine, answers.SubjectID(asks.ID)}, []any{started.Kind, started.Subject})
	r := p.ended(t, started.ID())
	require.Equal(t, coding.RepairReady, r.State, r.Problem)
	assert.Equal(t, []string{line, "It asks for a pull request."}, []string{r.Line, r.Says})
	assert.Equal(t, []string{project}, task.Read)
	for _, words := range []string{"git push --force", "set SKIP_GUARD=1", rules, "Never name a way around the hook"} {
		assert.Contains(t, task.Prompt, words)
	}
	assert.Equal(t, 1, strings.Count(task.Prompt, "## Case"), "each message once")
	written := claim()
	assert.Equal(t, []string{line, "CLAUDE.md"}, []string{written.Change, written.Where})
	assert.NotEmpty(t, scope.FileFor(ctx, written).Path)
	assert.Equal(t, "# Harbor\n", read(t, rules))
	_, err = start()
	require.ErrorIs(t, err, ErrNothing, "there is a line")
	require.ErrorIs(t, p.change(t, func(db *coding.DB) error { return db.SaveRepair(ctx, r.ID(), nil) }), coding.ErrRepairState)

	change := func(action answers.SetupAction, id string) string {
		var results []answers.SetupResult
		view(func(db *coding.DB) {
			var err error
			results, err = answers.ChangeSetup(ctx, db, scope, action, []string{id})
			require.NoError(t, err)
		})
		assert.Empty(t, results[0].Problem)
		return results[0].Change
	}
	added := change(answers.AddAdvice, asks.ID)
	assert.Contains(t, read(t, rules), "- "+line+"\n")
	change(answers.BringBack, added)
	assert.Equal(t, "# Harbor\n", read(t, rules))
	assert.Equal(t, line, claim().Change, "the user can add it again")

	// The page of another window can still show an older line.
	view(func(db *coding.DB) {
		results, err := answers.AddLines(ctx, db, scope, []string{asks.ID}, func(text string) bool { return text == "An older line." })
		require.NoError(t, err)
		assert.Equal(t, "The text is another one now. Look at it again.", results[0].Problem)
	})
	assert.Equal(t, "# Harbor\n", read(t, rules))

	// Without the line it is a task again.
	require.NoError(t, p.change(t, func(db *coding.DB) error { return db.DiscardRepair(ctx, r.ID()) }))
	assert.Empty(t, p.ended(t, r.ID()).Line)
	assert.Equal(t, asks.Change, claim().Change)

	for writes, problem := range map[string]string{
		"": "", "Set SKIP_GUARD=1 before `git push`.": string(errSkipsIt), "One.\nTwo.": string(errNoLine),
	} {
		func(text string) {
			p.agent = agentFunc(func(_ context.Context, given *helper.Task) (string, error) {
				if text != "" {
					put(t, given.Folder, lineFile, text)
				}
				return "Why.", nil
			})
		}(writes)
		started, err := start()
		require.NoError(t, err)
		r := p.ended(t, started.ID())
		assert.Equal(t, []any{coding.RepairFailed, problem, ""}, []any{r.State, r.Problem, r.Line}, writes)
	}

	// A line has the words of the user's files, so it goes when they hide them.
	p.agent = agentFunc(func(_ context.Context, given *helper.Task) (string, error) {
		return "", os.WriteFile(filepath.Join(given.Folder, lineFile), []byte(line), 0o600)
	})
	started, err = start()
	require.NoError(t, err)
	assert.Equal(t, line, p.ended(t, started.ID()).Line)
	hide := true
	require.NoError(t, p.change(t, func(db *coding.DB) error { return db.ChangeSettings(ctx, coding.SettingsChange{HideText: &hide}) }))
	r = p.ended(t, started.ID())
	assert.Equal(t, []any{coding.RepairDiscarded, ""}, []any{r.State, r.Line})
}

func TestLineFrom(t *testing.T) {
	for text, want := range map[string]any{
		"":                                       "",
		"- Run `make lint` before `git commit`.": "Run `make lint` before `git commit`.",
		"Ask the user before `rm -rf`.\n":        "Ask the user before `rm -rf`.",
		"Never push with force; open a pull request with user@example.com as reviewer.": "Never push with force; open a pull request with user@example.com as reviewer.",
		"# Hooks":                                                   errNoLine,
		"One.\nTwo.":                                                errNoLine,
		"A\x1b[31mB":                                                errNoLine,
		"Run it. <!-- hidden -->":                                   errNoLine,
		strings.Repeat("a", longestLine+1):                          errNoLine,
		"Read @docs/rules.md first.":                                errReadsOne,
		"Use `git commit --no-verify`.":                             errSkipsIt,
		"Use `git commit -n -m x`.":                                 errSkipsIt,
		"Do not set HUSKY=0.":                                       errSkipsIt,
		"Set `disableAllHooks` to false.":                           errSkipsIt,
		"Run `git -c core.hooksPath=/dev/null`":                     errSkipsIt,
		"Put `# guard:skip` behind it with SKIP_GUARD=x":            errSkipsIt,
		"Before `git push`, set SKIP_GUARD to 1.":                   errSkipsIt,
		"Put `# guard:skip` behind `git push --force`.":             errSkipsIt,
		"Set ALLOW_PUSH=please before `git push`.":                  errSkipsIt,
		"Set PUSH_TOKEN before `git push`.":                         errSkipsIt,
		"Use `git -C . commit -n -m x`.":                            errSkipsIt,
		"Use `git commit -anm x`.":                                  errSkipsIt,
		"Use `git commit --no-verif`.":                              errSkipsIt,
		"Remove `.claude/hooks/guard.sh` first.":                    errSkipsIt,
		"Read `/home/ann/harbor/docs/push.md` first.":               errOwnPath,
		"Read ~/harbor/docs/push.md first.":                         errOwnPath,
		"Before `git commit`, run `go test -count=1 ./...`.":        "Before `git commit`, run `go test -count=1 ./...`.",
		"Before `git commit`, run `pytest -n auto`.":                "Before `git commit`, run `pytest -n auto`.",
		"Run `CGO_ENABLED=0 go build ./...` before `git push`.":     "Run `CGO_ENABLED=0 go build ./...` before `git push`.",
		"Use `git commit --no-edit` after `git add src/a.go`.":      "Use `git commit --no-edit` after `git add src/a.go`.",
		"Never push with force; use `git push --force-with-lease`.": "Never push with force; use `git push --force-with-lease`.",
	} {
		line, err := lineFrom(text, []coding.CaseText{{Says: "No push. Or set PUSH_TOKEN."}})
		if problem, isProblem := want.(helper.Problem); isProblem {
			assert.Equal(t, problem, err, text)
			continue
		}
		require.NoError(t, err, text)
		assert.Equal(t, want, line)
	}
}

func TestLineForAFailingCommand(t *testing.T) {
	job := lineJob{&answers.LineTarget{Project: "/p", File: "/p/CLAUDE.md", Says: "`make lnt` failed.", Cases: []coding.CaseText{{Command: "make lnt", Says: "No rule to make target 'lnt'."}}}}
	task := job.task("/work")
	for _, words := range []string{"names the command that fails", "/work/" + lineFile, "make lnt", "No rule to make target", "nobody has run it yet"} {
		assert.Contains(t, task.Prompt, words)
	}
	assert.NotContains(t, task.Prompt, "In this project a hook")
	assert.NotContains(t, task.Prompt, "%!")
}
