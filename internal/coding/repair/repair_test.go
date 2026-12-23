package repair

import (
	"context"
	"errors"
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

// agentFunc works in the place of an agent.
type agentFunc func(ctx context.Context, task *helper.Task) (string, error)

func (agentFunc) Status(context.Context) (helper.Status, error) {
	return helper.Status{Agent: agentlog.ClaudeCode, State: helper.Ready}, nil
}

func (f agentFunc) Run(ctx context.Context, task *helper.Task) (string, error) { return f(ctx, task) }

type place struct {
	*Service
	section *coding.Service
	home    string
	targets []answers.RepairTarget
}

func put(t *testing.T, folder, name, text string) string {
	t.Helper()
	path := filepath.Join(folder, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

// newPlace has a skill of a project with two files, one of the user, and a command.
func newPlace(t *testing.T, agent agentFunc) *place {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	section := coding.NewService(filepath.Join(home, ".continua", "coding.db"))
	require.NoError(t, section.Consent(t.Context(), nil, coding.SettingsChange{}))
	project := filepath.Join(home, "harbor")
	p := &place{section: section, home: home, Service: New(section, agent)}
	t.Cleanup(func() {
		p.Close()
		assert.NoError(t, section.Close())
	})
	put(t, project, ".claude/skills/tides/references/table.md", "high\n")
	put(t, project, ".claude/skills/tides/node_modules/a.js", "a\n")
	put(t, project, ".claude/skills/tides/logo.png", "\xff\xfe")
	put(t, project, ".claude/commands/other.md", "Another command.\n")
	p.targets = []answers.RepairTarget{
		{Skill: "tides", File: put(t, project, ".claude/skills/tides/SKILL.md", "Run `docs/old.sh`.\n"), Shown: "~/harbor/.claude/skills/tides/SKILL.md", Project: project, Read: []string{project}, Faults: []string{"It names `docs/old.sh`."}},
		{Skill: "ropes", File: put(t, home, ".claude/skills/ropes/SKILL.md", "Tie.\n"), Shown: "~/.claude/skills/ropes/SKILL.md", Faults: []string{"It has no description."}},
		{Skill: "ship", File: put(t, project, ".claude/commands/ship.md", "Ship.\n"), Shown: "~/harbor/.claude/commands/ship.md", Project: project, Read: []string{project}, Faults: []string{"It names `gone`."}},
	}
	return p
}

func (p *place) start(t *testing.T) string {
	t.Helper()
	r, err := p.Start(t.Context(), "gone", p.targets)
	require.NoError(t, err)
	assert.Equal(t, coding.RepairWorking, r.State)
	return r.ID()
}

// ended waits for the agent and returns the repair.
func (p *place) ended(t *testing.T, id string) *coding.Repair {
	t.Helper()
	p.Service.ended.Wait()
	var r *coding.Repair
	require.NoError(t, p.section.View(func(db *coding.DB) (err error) {
		r, err = db.Repair(t.Context(), id)
		return err
	}))
	return r
}

func (p *place) change(t *testing.T, do func(db *coding.DB) error) error {
	t.Helper()
	return p.section.View(do)
}

func TestRepair(t *testing.T) {
	var task helper.Task
	p := newPlace(t, func(_ context.Context, given *helper.Task) (string, error) {
		task = *given
		folder := given.Folder
		assert.NoFileExists(t, filepath.Join(folder, "1-tides/node_modules/a.js"))
		assert.NoFileExists(t, filepath.Join(folder, "3-ship/other.md"))
		assert.Equal(t, "high\n", read(t, filepath.Join(folder, "1-tides/references/table.md")))
		put(t, folder, "1-tides/SKILL.md", "Run `tools/new.sh`.\n")
		put(t, folder, "1-tides/references/more.md", "More.\n")
		put(t, folder, "1-tides/node_modules/b.js", "not for the skill\n")
		put(t, folder, "2-ropes/SKILL.md", "---\ndescription: Use it to tie.\n---\nTie.\n")
		put(t, folder, "3-ship/SKILL.md", "not for the command\n")
		put(t, folder, "notes.md", "in no skill\n")
		return "I corrected " + folder + "/1-tides/SKILL.md.", os.Remove(filepath.Join(folder, "1-tides/references/table.md"))
	})
	id := p.start(t)
	r := p.ended(t, id)
	require.Equal(t, coding.RepairReady, r.State, r.Problem)
	assert.Equal(t, []string{"tides", "ropes", "ship"}, r.Skills)
	assert.Equal(t, "I corrected ~/harbor/.claude/skills/tides/SKILL.md.", r.Says)
	assert.Equal(t, []string{filepath.Join(p.home, "harbor")}, task.Read)
	for _, words := range []string{"It names `docs/old.sh`.", "It has no description.", "Its project: " + filepath.Join(p.home, "harbor"), "not in the copy: node_modules"} {
		assert.Contains(t, task.Prompt, words)
	}
	tides, ropes := p.targets[0].File, p.targets[1].File
	more := filepath.Join(filepath.Dir(tides), "references/more.md")
	require.Len(t, r.Files, 3)
	files := map[string]coding.RepairFile{}
	for _, file := range r.Files {
		files[file.File] = file
	}
	assert.Equal(t, "Run `docs/old.sh`.\n", *files[tides].Before)
	assert.Nil(t, files[more].Before)
	assert.Equal(t, "Run `docs/old.sh`.\n", read(t, tides), "nothing is changed before the user saves it")
	left, err := os.ReadDir(filepath.Join(p.home, ".continua", "repairs"))
	require.NoError(t, err)
	assert.Empty(t, left)

	_, err = p.Start(t.Context(), "gone", p.targets[1:2])
	require.ErrorIs(t, err, ErrRunning, "the other one waits for the user")

	// Only one of the skills is saved.
	require.NoError(t, p.change(t, func(db *coding.DB) error { return db.SaveRepair(t.Context(), id, []string{"tides"}) }))
	assert.Equal(t, "Run `tools/new.sh`.\n", read(t, tides))
	assert.Equal(t, "More.\n", read(t, more))
	assert.Equal(t, "high\n", read(t, filepath.Join(filepath.Dir(tides), "references/table.md")), "nothing is deleted")
	assert.Equal(t, "Tie.\n", read(t, ropes))
	require.ErrorIs(t, p.change(t, func(db *coding.DB) error { return db.SaveRepair(t.Context(), id, nil) }), coding.ErrRepairState)

	// The user goes on to write in the file, so the way back is closed until that is gone.
	put(t, filepath.Dir(tides), "SKILL.md", "Mine.\n")
	require.ErrorIs(t, p.change(t, func(db *coding.DB) error { return db.UndoRepair(t.Context(), id) }), agentsetup.ErrChanged)
	assert.Equal(t, coding.RepairSaved, p.ended(t, id).State)
	assert.FileExists(t, more)
	put(t, filepath.Dir(tides), "SKILL.md", "Run `tools/new.sh`.\n")
	require.NoError(t, p.change(t, func(db *coding.DB) error { return db.UndoRepair(t.Context(), id) }))
	assert.Equal(t, "Run `docs/old.sh`.\n", read(t, tides))
	assert.NoFileExists(t, more)
	assert.Equal(t, coding.RepairUndone, p.ended(t, id).State)
}

func TestRepair_ChangedSince(t *testing.T) {
	p := newPlace(t, func(_ context.Context, task *helper.Task) (string, error) {
		put(t, task.Folder, "1-tides/SKILL.md", "New.\n")
		put(t, task.Folder, "2-ropes/SKILL.md", "New.\n")
		return "", nil
	})
	id := p.start(t)
	p.ended(t, id)
	put(t, filepath.Dir(p.targets[1].File), "SKILL.md", "Mine.\n")
	require.ErrorIs(t, p.change(t, func(db *coding.DB) error { return db.SaveRepair(t.Context(), id, nil) }), agentsetup.ErrChanged)
	assert.Equal(t, "Run `docs/old.sh`.\n", read(t, p.targets[0].File), "all or nothing")
	r := p.ended(t, id)
	assert.Equal(t, coding.RepairReady, r.State)
	assert.False(t, r.Files[0].Saved)
	require.NoError(t, p.change(t, func(db *coding.DB) error { return db.DiscardRepair(t.Context(), id) }))
	r = p.ended(t, id)
	assert.Equal(t, coding.RepairDiscarded, r.State)
	assert.Empty(t, r.Files)
}

func TestRepair_Fails(t *testing.T) {
	for name, tt := range map[string]struct {
		agent   agentFunc
		problem string
	}{
		"no change":     {func(context.Context, *helper.Task) (string, error) { return "I found no replacement.", nil }, ""},
		"a problem":     {func(context.Context, *helper.Task) (string, error) { return "", helper.Problem("At a limit.") }, "At a limit."},
		"another error": {func(context.Context, *helper.Task) (string, error) { return "", errors.New("secret detail") }, "Continua had an error"},
		"signed out":    {func(context.Context, *helper.Task) (string, error) { return "", helper.ErrNotReady }, "not signed in"},
		"a large file": {func(_ context.Context, task *helper.Task) (string, error) {
			return "", os.WriteFile(filepath.Join(task.Folder, "1-tides/SKILL.md"), []byte(strings.Repeat("a", maxFile+1)), 0o600)
		}, "very large file"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlace(t, tt.agent)
			r := p.ended(t, p.start(t))
			assert.Equal(t, coding.RepairFailed, r.State)
			assert.Contains(t, r.Problem, tt.problem)
			assert.Equal(t, tt.problem == "", r.Says != "")
			assert.Empty(t, r.Files)
			_ = p.start(t) // The user can try again.
		})
	}
}

func TestRepair_Stop(t *testing.T) {
	p := newPlace(t, func(ctx context.Context, task *helper.Task) (string, error) {
		put(t, task.Folder, "1-tides/SKILL.md", "Half.\n")
		<-ctx.Done()
		return "", ctx.Err()
	})
	id := p.start(t)
	require.NoError(t, p.Stop(t.Context(), id))
	r := p.ended(t, id)
	assert.Equal(t, coding.RepairStopped, r.State)
	assert.Empty(t, r.Files)
	require.ErrorIs(t, p.Stop(t.Context(), id), coding.ErrRepairState)
	require.ErrorIs(t, p.Stop(t.Context(), "repair_99"), coding.ErrNotFound)

	// The end of the server stops the agent, and a server that crashed left its repair at work.
	second := p.start(t)
	p.Close()
	assert.Equal(t, coding.RepairStopped, p.ended(t, second).State)
	_, err := p.Start(t.Context(), "gone", p.targets)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, p.section.View(func(db *coding.DB) error {
		_, err := db.StartRepair(t.Context(), "gone", []string{"tides"}, agentlog.ClaudeCode)
		return err
	}))
	next := New(p.section, p.agent)
	repairs, err := next.List(t.Context())
	require.NoError(t, err)
	require.Len(t, repairs, 3)
	assert.Equal(t, coding.RepairStopped, repairs[0].State)
	_, err = next.Start(t.Context(), "gone", nil)
	require.ErrorIs(t, err, ErrNothing)
}

// The user can delete all that Continua knows while an agent works.
func TestRepair_DeleteAll(t *testing.T) {
	p := newPlace(t, func(ctx context.Context, _ *helper.Task) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	p.start(t)
	began := time.Now()
	p.StopAll()
	require.NoError(t, p.section.DeleteAll(t.Context()))
	assert.Less(t, time.Since(began), 5*time.Second)
	_, err := p.List(t.Context())
	require.ErrorIs(t, err, coding.ErrNoConsent)
}
