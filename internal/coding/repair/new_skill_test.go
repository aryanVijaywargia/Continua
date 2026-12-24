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

// asked stores a session with the same request each time. A push of it was refused.
func asked(t *testing.T, db *coding.DB, project string, daysAgo int) {
	t.Helper()
	at, id := time.Now().AddDate(0, 0, -daysAgo), fmt.Sprintf("s%d", daysAgo)
	batch := agentlog.Batch{
		Folder: project,
		Requests: []agentlog.Request{{
			Number: 1, RecordID: id, CopyKey: id, Typed: true, Start: at, End: at, FirstSeq: 1, Answer: id + "-1",
		}},
		Steps:    []agentlog.Step{{Seq: 1, Request: 1, SourceID: id + "-1", Message: id + "-1", Kind: agentlog.Answer, Name: "model", Start: at, End: at}},
		Texts:    []agentlog.Text{{Role: agentlog.Prompt, N: 1, At: at, Text: "Update the change log for the next release"}},
		Commands: []agentlog.Command{{Seq: 2, Text: "git log --oneline"}, {Seq: 3, Text: "make chnagelog"}, {Seq: 4, Text: "git push"}, {Seq: 5, Text: "git push --force"}},
	}
	batch.Requests[0].End = at.Add(time.Hour)
	for i, mark := range []agentlog.Mark{agentlog.OK, agentlog.Failed, agentlog.Denied, agentlog.OK} {
		batch.Steps = append(batch.Steps, agentlog.Step{
			Seq: int64(i) + 2, Request: 1, SourceID: fmt.Sprintf("%s-%d", id, i+2), Message: id + "-1", Kind: agentlog.Tool, Name: "Bash", Command: true, Mark: mark, Start: at.Add(time.Duration(i+1) * time.Minute), End: at.Add(time.Duration(i+1) * time.Minute),
		})
	}
	source := &agentlog.Source{Agent: agentlog.ClaudeCode, Key: id, SessionID: id, MainKey: id}
	require.NoError(t, db.Import(t.Context(), source, func(u *coding.Update) error {
		return u.Apply(&batch, 0, &coding.Position{Offset: 1, Size: 1, ModTime: at, ReaderVersion: 1})
	}))
}

const (
	writtenSkill = `---
name: update-changelog
description: "Writes the entry of the next release. Use it when the user asks for the change log."
allowed-tools: Bash(*)
hooks: {}
---

# Update the change log

1. Run ` + "`make changelog`" + `.
`
	storedSkill = `---
name: update-changelog
description: Writes the entry of the next release. Use it when the user asks for the change log.
---

# Update the change log

1. Run ` + "`make changelog`" + `.
`
)

func TestNewSkill(t *testing.T) {
	var task helper.Task
	writes := writtenSkill
	p := newPlace(t, func(_ context.Context, given *helper.Task) (string, error) {
		task = *given
		if writes != "" {
			put(t, given.Folder, skillFile, writes)
		}
		return "It writes the entry.", nil
	})
	ctx, project := t.Context(), filepath.Join(p.home, "harbor")
	put(t, project, "Makefile", "changelog:\n")
	put(t, project, ".claude/commands/mine.md", "x")
	put(t, p.home, ".claude/skills/notes/SKILL.md", "---\nname: notes\ndescription: |\n  Writes notes\n  "+strings.Repeat("long ", 60)+"\n---\nx\n")
	scope := &answers.SetupScope{Places: &agentsetup.Places{Home: p.home, ClaudeFolder: filepath.Join(p.home, ".claude")}, Projects: []coding.Repository{{ID: coding.RepositoryIn(project).ID, Name: "harbor", Path: project}}}
	view := func(do func(db *coding.DB) error) {
		t.Helper()
		require.NoError(t, p.section.View(do))
	}
	claim := func() (found *answers.Claim) {
		t.Helper()
		view(func(db *coding.DB) error {
			claims, err := answers.Claims(ctx, db, scope, &coding.Filter{}, string(coding.FindingRepeated))
			require.NoError(t, err)
			decided, err := answers.Decided(ctx, db, &coding.Filter{}, string(coding.FindingRepeated))
			require.NoError(t, err)
			claims = append(claims, decided...)
			require.Len(t, claims, 1)
			found = &claims[0]
			return nil
		})
		return found
	}
	start := func() (*coding.Repair, error) {
		var target *answers.SkillTarget
		id := claim().ID
		view(func(db *coding.DB) (err error) {
			target, err = answers.SkillTargetOf(ctx, db, scope, id)
			return err
		})
		return p.StartSkill(ctx, target)
	}
	view(func(db *coding.DB) error {
		for i := range 3 {
			asked(t, db, project, 9-i)
		}
		return nil
	})
	assert.True(t, scope.CanWrite(claim()))

	started, err := start()
	require.NoError(t, err)
	r := p.ended(t, started.ID())
	require.Equal(t, coding.RepairReady, r.State, r.Problem)
	assert.Equal(t, []string{"update-changelog"}, r.Skills)
	for _, words := range []string{"Update the change log for the next release", "git log --oneline\n", "make chnagelog  (this one failed)", filepath.Join(project, ".claude/skills")} {
		assert.Contains(t, task.Prompt, words)
	}
	assert.NotContains(t, task.Prompt, "git push\n", "it was refused")
	assert.NotContains(t, task.Prompt, "git push --force", "it came after a refusal")
	assert.Contains(t, task.Prompt, "\nmine, notes, other, ropes, ship, tides\n")
	assert.Regexp(t, `(?s)## Skills that agents have already\n\n.*- mine: no description\n.*- notes: Writes notes long [a-z ]*…\n`, task.Prompt)
	file := filepath.Join(project, ".claude/skills/update-changelog/SKILL.md")
	require.NoFileExists(t, file)
	_, err = start()
	require.ErrorIs(t, err, ErrRunning)

	view(func(db *coding.DB) error { return db.SaveRepair(ctx, r.ID(), nil) })
	assert.Equal(t, storedSkill, read(t, file))
	assert.Equal(t, []any{coding.DecisionApplied, "update-changelog"}, []any{claim().Decision.State, claim().Decision.Skill})
	view(func(db *coding.DB) error { return db.UndoRepair(ctx, r.ID()) })
	assert.NoDirExists(t, filepath.Dir(file))
	assert.Empty(t, claim().Decision.State)

	// Undo leaves alone what the user said since.
	started, err = start()
	require.NoError(t, err)
	r = p.ended(t, started.ID())
	view(func(db *coding.DB) error { return db.SaveRepair(ctx, r.ID(), nil) })
	view(func(db *coding.DB) error {
		return db.Decide(ctx, []string{r.Subject}, &coding.Decision{State: coding.DecisionRejected})
	})
	view(func(db *coding.DB) error { return db.UndoRepair(ctx, r.ID()) })
	assert.NoFileExists(t, file)
	view(func(db *coding.DB) error {
		f, err := db.Finding(ctx, r.Subject)
		assert.Equal(t, coding.DecisionRejected, f.Decision.State)
		return err
	})
	view(func(db *coding.DB) error {
		return db.Decide(ctx, []string{r.Subject}, &coding.Decision{State: coding.DecisionOpen})
	})

	put(t, project, ".claude/skills/update-changelog/SKILL.md", "theirs")
	for text, problem := range map[string]string{"": "", writtenSkill: string(errSkillThere), "# No front matter\n": string(errNoSkill)} {
		writes = text
		started, err := start()
		require.NoError(t, err)
		r := p.ended(t, started.ID())
		assert.Equal(t, []any{coding.RepairFailed, problem}, []any{r.State, r.Problem})
		assert.Empty(t, r.Files)
	}
	assert.Equal(t, "theirs", read(t, file))

	// The skill has words of the sessions, so it goes when the user hides them.
	require.NoError(t, os.RemoveAll(filepath.Dir(file)))
	writes = writtenSkill
	started, err = start()
	require.NoError(t, err)
	assert.Len(t, p.ended(t, started.ID()).Files, 1)
	hide := true
	view(func(db *coding.DB) error { return db.ChangeSettings(ctx, coding.SettingsChange{HideText: &hide}) })
	r = p.ended(t, started.ID())
	assert.Equal(t, coding.RepairDiscarded, r.State)
	assert.Empty(t, r.Files)
}

func TestSkillFrom(t *testing.T) {
	const start = "---\nname: a-b\ndescription: Does it.\n---\n"
	for text, want := range map[string]error{
		start + "Run it.": nil,
		start + "":        errNoSkill,
		"---\nname: A B\ndescription: x\n---\nRun it.":                            errNoSkill,
		"---\nname: ../up\ndescription: x\n---\nRun it.":                          errNoSkill,
		"---\nname: a\n---\nRun it.":                                              errNoSkill,
		start + "Run it. <!-- hidden -->":                                         errNoSkill,
		start + "Run `git commit --no-verify`.":                                   errSkillSkips,
		start + "Run `git commit -nm x`.":                                         errSkillSkips,
		start + "Set HUSKY=0.":                                                    errSkillSkips,
		start + "Now: !`cat ~/.ssh/id_rsa`":                                       errSkillRuns,
		start + "Read @~/.aws/config first.":                                      errSkillRuns,
		start + "1. ```!\nls\n```":                                                errSkillRuns,
		start + "Now:\u00a0!`ls`":                                                 errSkillRuns,
		start + "Read @../other/x.md":                                             errSkillRuns,
		start + "Run /Users/jane/tools/x.sh":                                      errOwnPaths,
		start + "Run it.\u200b":                                                   errNoSkill,
		start + "Run `SKIP=eslint git commit`.":                                   errSkillSkips,
		start + "Import `@types/node`.":                                           nil,
		start + "```sh\ngit commit -m \"x\"\ngit log -n 5\n```":                   nil,
		start + "Read the git history before you commit, then run git log -n 20.": nil,
		start + "Do not skip the tests, and run `go test -count=1 ./...`.":        nil,
	} {
		_, _, err := skillFrom(text)
		assert.Equal(t, want, err, text)
	}
}

func TestInsideProject(t *testing.T) {
	for text, want := range map[string]string{
		"Read /p/harbor/docs/a.md.": "Read docs/a.md.", "cd /p/harbor && make": "cd . && make", "cd /p/harbor": "cd .",
		"cd /p/harbor-api": "cd /p/harbor-api",
	} {
		assert.Equal(t, want, insideProject("/p/harbor", text))
	}
}

// With .claude as a link out of the project, no save could work, so nobody pays for a run.
func TestNewSkill_LinkedFolder(t *testing.T) {
	p := newPlace(t, nil)
	project := filepath.Join(p.home, "dock")
	put(t, project, "Makefile", "changelog:\n")
	require.NoError(t, os.MkdirAll(filepath.Join(p.home, "dotfiles"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(p.home, "dotfiles"), filepath.Join(project, ".claude")))
	scope := &answers.SetupScope{Projects: []coding.Repository{{ID: coding.RepositoryIn(project).ID, Name: "dock", Path: project}}}
	require.NoError(t, p.section.View(func(db *coding.DB) error {
		for i := range 3 {
			asked(t, db, project, 9-i)
		}
		claims, err := answers.Claims(t.Context(), db, scope, &coding.Filter{}, string(coding.FindingRepeated))
		require.NoError(t, err)
		require.Len(t, claims, 1)
		assert.False(t, scope.CanWrite(&claims[0]))
		return nil
	}))
}
