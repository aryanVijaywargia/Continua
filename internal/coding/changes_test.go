package coding

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
)

// The numbers are those of SciPy 1.18.
func TestCompareSides(t *testing.T) {
	assert.InDelta(t, 0.034965, fisher(8, 2, 1, 5), 1e-6)
	assert.InDelta(t, 0.4857143, fisher(3, 1, 1, 3), 1e-6)
	assert.InDelta(t, 1, fisher(0, 10, 0, 20), 1e-9)
	before, after := []float64{1, 2, 2, 3, 4, 5, 6, 7, 8, 9}, []float64{2, 5, 8, 9, 10, 11, 12, 12, 13, 14, 15}
	assert.InDelta(t, 0.00474195169, mannWhitney([]values{{before, after}}), 1e-6)
	assert.InDelta(t, 0.00474195169, mannWhitney([]values{{after, before}}), 1e-6)
	assert.InDelta(t, 1, mannWhitney([]values{{[]float64{3, 3}, []float64{3, 3}}}), 1e-9)

	one, few := func(before, after []float64) Compared { return compareValues([]values{{before, after}}) }, []float64{4, 6}
	assert.Equal(t, Compared{Before: 5, After: 5, SessionsBefore: 1, SessionsAfter: 2, Trend: TrendUnknown}, one([]float64{5}, few))
	assert.Equal(t, TrendHigher, one(before, after).Trend)
	assert.Equal(t, TrendLower, one(after, before).Trend)
	for _, tt := range []struct {
		with, all, withAfter, allAfter int
		want                           Trend
	}{
		{9, 9, 0, 30, TrendUnknown}, // Too few before.
		{12, 40, 1, 35, TrendLower},
		{1, 35, 12, 40, TrendHigher},
		{3, 40, 0, 12, TrendUnknown},
		{12, 40, 10, 40, TrendUnknown}, // It can be 20 points.
		{24, 80, 20, 80, TrendSame},
		{15, 30, 8, 30, TrendUnknown},
		{400, 1000, 340, 1000, TrendSame}, // Certain, but small.
	} {
		assert.Equal(t, tt.want, compareShares([]counts{{tt.with, tt.all, tt.withAfter, tt.allAfter}}, ofOwn.chance).Trend, "%v", tt)
	}
}

// Nothing changed in either project, but the work moved to the one with fewer problems.
func TestCompareSides_Projects(t *testing.T) {
	moved := compareShares([]counts{{63, 90, 7, 10}, {0, 10, 0, 90}}, ofOwn.chance)
	assert.InDelta(t, 0.63, moved.Before, 1e-9)
	assert.InDelta(t, 0.07, moved.After, 1e-9)
	assert.Equal(t, TrendUnknown, moved.Trend)
	assert.Equal(t, TrendLower, compareShares([]counts{{20, 30, 5, 30}, {20, 30, 6, 30}}, ofOther.chance).Trend)
	assert.Equal(t, TrendSame, compareShares([]counts{{10, 60, 11, 60}, {20, 60, 19, 60}}, ofOther.chance).Trend)
	assert.Equal(t, TrendUnknown, compareShares([]counts{{40, 40, 0, 0}, {0, 0, 0, 40}}, ofOwn.chance).Trend)

	// By hand: the difference is 2, and the variance 2 * 10*10*10*10 / (20*20*19).
	_, chance := withinProjects([]counts{{6, 10, 4, 10}, {6, 10, 4, 10}})
	assert.InDelta(t, 0.3551417, chance, 1e-6)

	dear, cheap := []float64{9, 10, 11, 9, 10, 11, 9, 10, 11, 12}, []float64{1, 2, 3, 1, 2, 3, 1, 2, 3, 2}
	assert.Equal(t, TrendUnknown, compareValues([]values{{dear, dear[:1]}, {cheap[:1], cheap}}).Trend)
	assert.Equal(t, TrendLower, compareValues([]values{{dear, cheap}, {dear, cheap}}).Trend)
}

// samplesOf makes one session of each number, with so many a day.
func samplesOf(values []float64, before, perDay int) []sample {
	samples := make([]sample, len(values))
	for i, value := range values {
		samples[i] = sample{at: time.Date(2026, 5, 1+i/perDay, 12, i%perDay, 0, 0, time.Local), value: value, after: i >= before}
	}
	return samples
}

// The numbers are those of statsmodels 0.15, with errors by day, and of SciPy 1.18.
func TestJumpIn(t *testing.T) {
	samples := samplesOf([]float64{1, 0, 1, 1, 0, 1, 0, 1, 1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0}, 10, 2)
	for i, project := range []int{0, 0, 1, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 1} {
		samples[i].project = project
	}
	jump, chance := jumpIn(samples)
	assert.InDelta(t, -0.2295049, jump, 1e-6)
	assert.InDelta(t, 0.4600071, chance, 1e-6)
	for _, tt := range []struct {
		t       float64
		degrees int
		want    float64
	}{{2, 1, 0.2951672}, {2, 2, 0.1835034}, {-2.5, 9, 0.0338618}, {1.3, 30, 0.2035010}, {0, 5, 1}} {
		assert.InDelta(t, tt.want, student(tt.t, tt.degrees), 1e-6)
	}

	jump, chance = jumpIn(samplesOf([]float64{1, 2, 3, 4, 5, 6, 7, 8}, 4, 2))
	assert.InDelta(t, 0, jump, 1e-9, "it only grows")
	assert.InDelta(t, 1, chance, 1e-9)
	jump, chance = jumpIn(samplesOf([]float64{1, 2, 3, 4, 15, 16, 17, 18}, 4, 2))
	assert.InDelta(t, 10, jump, 1e-9)
	assert.Zero(t, chance)
	_, chance = jumpIn(samplesOf([]float64{1, 1, 1, 9, 9, 9}, 3, 6))
	assert.InDelta(t, 1, chance, 1e-9, "all of one day")
}

// Nothing happened in these histories, but the numbers go up all the time. The rule must not say so of a day
// in the middle, and still find a real jump.
func TestCompared_GrowthIsNoChange(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // G404: the same numbers each time are the point.
	const runs = 400
	perDay := 4
	trends := func(share func(i int) float64) (higher, lower, gradual int) {
		for range runs {
			had := make([]float64, 120)
			for i := range had {
				had[i] = float64(flag(random.Float64() < share(i)))
			}
			project := &inProject{}
			values := map[*Session]float64{}
			for _, s := range samplesOf(had, 60, perDay) {
				session := &Session{StartedAt: s.at}
				values[session] = s.value
				if s.after {
					project.after = append(project.after, session)
				} else {
					project.before = append(project.before, session)
				}
			}
			all := func(*Session) bool { return true }
			c := sharesIn([]*inProject{project}, all, func(s *Session) bool { return values[s] > 0 }, ofOther)
			higher, lower, gradual = higher+int(flag(c.Trend == TrendHigher)), lower+int(flag(c.Trend == TrendLower)), gradual+int(flag(c.Gradual))
		}
		return higher, lower, gradual
	}
	higher, lower, _ := trends(func(int) float64 { return 0.35 })
	assert.LessOrEqual(t, higher+lower, runs/50)
	grows := func(i int) float64 { return 0.1 + 0.6*float64(i)/120 }
	higher, lower, gradual := trends(grows)
	assert.LessOrEqual(t, higher+lower, runs/25)
	assert.Greater(t, gradual, runs/2, "the plain comparison finds it nearly each time")
	higher, lower, _ = trends(func(i int) float64 { return map[bool]float64{true: 0.05, false: 0.7}[i < 60] })
	assert.Greater(t, higher, runs*9/10)
	assert.Zero(t, lower)
	higher, lower, _ = trends(func(i int) float64 { return map[bool]float64{true: 0.6, false: 0.2}[i < 60] })
	assert.Greater(t, lower, runs*4/10)
	assert.Zero(t, higher)
	perDay = 30 // Four days are few, however much happened on each.
	higher, lower, _ = trends(grows)
	assert.LessOrEqual(t, higher+lower, runs/20)
}

func changesOf(t *testing.T, db *DB, filter *Filter) []*Change {
	t.Helper()
	changes, err := db.Changes(context.Background(), filter)
	require.NoError(t, err)
	return changes
}

// singleChanges is changesOf with each change by itself, also when it is judged together with others.
func singleChanges(t *testing.T, db *DB, filter *Filter) (single []*Change) {
	t.Helper()
	for _, c := range changesOf(t, db, filter) {
		for _, part := range append(slices.Clone(c.Together), c) {
			if part.Kind != ChangeSeveral && !slices.Contains(single, part) {
				single = append(single, part)
			}
		}
	}
	slices.SortFunc(single, func(a, b *Change) int { return cmp.Or(b.At.Compare(a.At), cmp.Compare(a.ID, b.ID)) })
	return single
}

func execute(t *testing.T, db *DB, query string, args ...any) {
	t.Helper()
	require.NoError(t, db.file.WithSQLTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}))
}

// decidedAt moves all decisions to another day.
func decidedAt(t *testing.T, db *DB, at time.Time) {
	t.Helper()
	execute(t, db, "UPDATE finding_answers SET decided_at = ?", at.UnixMicro())
	db.found.drop()
}

func (h *history) lists(kind agentlog.ExtensionKind, names ...string) *history {
	for _, name := range names {
		h.Listed = append(h.Listed, agentlog.Extension{Kind: kind, Name: name})
	}
	return h
}

func (h *history) edits(file string) *history {
	return h.step(agentlog.Tool, "Edit", time.Second, nil).say(agentlog.StepTitle, file)
}

// daily returns one session of each of these days, the first one so many days ago.
func daily(first, count int, each func(i int, h *history)) (histories []*history) {
	for i := range count {
		h := newHistory("/home/dev/shop", day(first-i, "").at).prompt("x")
		each(i, h)
		histories = append(histories, h)
	}
	return histories
}

// A failing command of which the user took the suggestion is compared by its own sessions, also when
// it became too rare to be a habit.
func TestChanges_Suggestion(t *testing.T) {
	db := openTestDB(t)
	fails := func(h *history) {
		h.sh("make preview", "make: *** No rule to make target 'preview'.  Stop.", agentlog.Failed)
	}
	histories := daily(55, 20, func(i int, h *history) {
		h.answer(1).sh("make preview", "", agentlog.OK)
		if i%2 == 0 {
			fails(h)
		}
	})
	storeAll(t, db, histories...)
	habits := habitsOf(t, db, HabitFailing)
	require.Len(t, habits, 1)
	assert.Empty(t, changesOf(t, db, &Filter{}))
	require.NoError(t, db.Decide(context.Background(), []string{habits[0].ID}, &Decision{State: DecisionApplied}))
	decidedAt(t, db, time.Now().AddDate(0, 0, -35))

	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 1)
	assert.Equal(t, []int{20, 0}, []int{changes[0].Before, changes[0].After})
	assert.Equal(t, TrendUnknown, changes[0].Answered[0].Trend)
	assert.True(t, changes[0].Open)

	histories = append(histories, daily(34, 33, func(i int, h *history) {
		h.answer(1).sh("make preview", "", agentlog.OK)
		if i == 5 {
			fails(h)
		}
	})...)
	storeAll(t, db, histories...)
	assert.Empty(t, habitsOf(t, db, HabitFailing), "it is rare now")
	changes = changesOf(t, db, &Filter{})
	require.Len(t, changes, 1)
	c := changes[0]
	assert.Equal(t, ChangeSuggestion, c.Kind)
	assert.Equal(t, "shop", c.Repository.Name)
	require.Len(t, c.Answered, 1)
	assert.Equal(t, habits[0].ID, c.Answered[0].Habit.ID)
	assert.Equal(t, TrendLower, c.Answered[0].Trend)
	assert.Equal(t, []int{20, 33, 1}, []int{c.Before, c.After, c.Answered[0].Again})
	assert.InDelta(t, 0.5, c.Answered[0].Before, 1e-9)
	assert.InDelta(t, 1.0/33, c.Answered[0].After, 1e-9)

	assert.Empty(t, changesOf(t, db, &Filter{Projects: []string{"other"}}))
	assert.Empty(t, changesOf(t, db, &Filter{Agents: []agentlog.Agent{agentlog.Codex}}))
	assert.Empty(t, changesOf(t, db, &Filter{From: time.Now().AddDate(0, 0, -30)}))
	assert.Len(t, changesOf(t, db, &Filter{Projects: []string{c.Repository.ID}}), 1)
}

func TestChanges_Models(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(50, 45, func(i int, h *history) {
		model, tokens := "claude-opus-5-6", agentlog.Tokens{Input: 40_000, Output: 1000}
		if i < 15 && i != 3 || i == 30 { // One session with the other model is no change.
			model = "claude-sonnet-5-6"
		}
		for range 3 {
			h.answerOf(model, tokens)
		}
		h.answerOf("claude-haiku-5-5", agentlog.Tokens{Output: 1})
	})...)
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 1)
	c := changes[0]
	assert.Equal(t, ChangeModel, c.Kind)
	assert.Equal(t, []Changed{{"model", "claude-opus-5-6"}, {"model", "claude-sonnet-5-6"}}, c.Names)
	assert.Equal(t, []int{15, 30}, []int{c.Before, c.After})
	assert.Empty(t, c.Repository.ID)
	assert.Equal(t, TrendHigher, c.Cost.Trend)
	assert.Equal(t, 15, c.Cost.SessionsBefore)
	assert.Equal(t, TrendUnknown, c.Problems.Trend, "15 sessions are too few to say that nothing changed")
}

// A model that is used now and then is not the main one.
func TestChanges_ModelsInTurn(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(50, 40, func(i int, h *history) { h.answerOf([]string{"a", "b"}[i%2], agentlog.Tokens{Output: 1}) })...)
	assert.Empty(t, changesOf(t, db, &Filter{}))
}

func TestChanges_Extensions(t *testing.T) {
	db := openTestDB(t)
	histories := daily(50, 40, func(i int, h *history) {
		h.answer(1)
		h.lists(agentlog.Skill, "init", "tides") // One is built in, and one is always there.
		h.lists(agentlog.MCPServer, "notes")
		if i >= 12 {
			h.lists(agentlog.Skill, "forms", "maps")
		}
		if i < 30 {
			h.lists(agentlog.Skill, "old")
		}
		if i%4 == 0 && i > 3 {
			h.lists(agentlog.MCPServer, "often-down")
		}
		if i == 2 || i > 37 {
			h.lists(agentlog.MCPServer, "seen-little")
		}
	})
	histories[39].Listed = nil // Nothing is known of this one.
	// Another project never had these skills.
	other := day(20, "x").lists(agentlog.Skill, "tides")
	other.Folder = "/home/dev/other"
	storeAll(t, db, append(histories, other)...)

	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 2)
	removed, added := changes[0], changes[1]
	assert.Equal(t, ChangeRemoved, removed.Kind)
	assert.Equal(t, []Changed{{"skill", "old"}}, removed.Names)
	assert.Equal(t, []int{18, 10}, []int{removed.Before, removed.After}, "from the other change on")
	assert.Equal(t, ChangeAdded, added.Kind)
	assert.Equal(t, []Changed{{"skill", "forms"}, {"skill", "maps"}}, added.Names)
	assert.Equal(t, []int{12, 18}, []int{added.Before, added.After})
	assert.Equal(t, "shop", added.Repository.Name)
	assert.Empty(t, added.Near, "each has sessions of its own")
	assert.False(t, added.Crowded)
}

func TestChanges_SwitchedOff(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(50, 40, func(i int, h *history) {
		h.lists(agentlog.Skill, "tides")
		if i < 20 {
			h.lists(agentlog.Skill, "forms", "maps")
		}
		h.answerOf("claude-opus-5-6", agentlog.Tokens{CacheWrite: int64(map[bool]int{true: 30_000, false: 20_000}[i < 20] + i), Output: 10})
	})...)
	at := day(30, "").at
	for i, name := range []string{"forms", "maps"} {
		execute(t, db, `INSERT INTO setup_changes (item, agent, kind, name, project, subject, state, at)
			VALUES (?, 'claude_code', 'skill', ?, '', '', 'off', ?)`, name, name, at.Add(-time.Duration(i+1)*time.Minute).UnixMicro())
	}
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 1, "that they are gone from the lists is no second change")
	c := changes[0]
	assert.Equal(t, ChangeSwitchedOff, c.Kind)
	assert.Equal(t, []Changed{{"skill", "maps"}, {"skill", "forms"}}, c.Names)
	assert.Equal(t, []int{20, 20}, []int{c.Before, c.After})
	assert.Equal(t, TrendLower, c.Setup.Trend)
	assert.InDelta(t, 30_009, c.Setup.Before, 1)

	// Another project sees the change only when it had one of them.
	other := day(60, "x").lists(agentlog.Skill, "maps")
	other.Folder = "/home/dev/other"
	store(t, db, mainFile("other"), &other.Batch)
	assert.Equal(t, []Changed{{"skill", "maps"}}, changesOf(t, db, &Filter{Projects: []string{RepositoryIn("/home/dev/other").ID}})[0].Names)
	assert.Empty(t, changesOf(t, db, &Filter{Projects: []string{"none of these"}}))

	// Back on, the days after that do not count.
	execute(t, db, "UPDATE setup_changes SET state = 'back', undone_at = ?", at.AddDate(0, 0, 10).UnixMicro())
	changes = changesOf(t, db, &Filter{})
	c = changes[len(changes)-1]
	assert.Equal(t, ChangeSwitchedOff, c.Kind)
	assert.Equal(t, 10, c.After)
	assert.False(t, c.Open)
}

// Off and back on between two sessions changed nothing, and one that goes again is still one name.
func TestChanges_SwitchedOffAndBack(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(50, 40, func(_ int, h *history) { h.lists(agentlog.Skill, "forms") })...)
	at := day(30, "").at.Add(-time.Minute)
	put := func(project string, after time.Duration) {
		execute(t, db, `INSERT INTO setup_changes (item, agent, kind, name, project, subject, state, at, undone_at)
			VALUES ('forms', 'claude_code', 'skill', 'forms', ?, '', 'back', ?, ?)`, project, at.Add(after).UnixMicro(), at.Add(after+2*time.Minute).UnixMicro())
	}
	put("", -time.Hour)
	put("/home/dev/other", 0) // A session began then, but in another project.
	assert.Empty(t, changesOf(t, db, &Filter{}))
	put("", 0)
	put("", time.Second)
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 1)
	assert.Equal(t, []Changed{{"skill", "forms"}}, changes[0].Names)
}

func TestChanges_SwitchedOffPlugin(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(50, 40, func(i int, h *history) {
		h.lists(agentlog.Skill, "tides")
		if i < 20 {
			h.lists(agentlog.Skill, "draw-kit:icons", "draw-kit:maps").lists(agentlog.MCPServer, "plugin_draw-kit_board")
		}
	})...)
	other := day(60, "x").lists(agentlog.Skill, "tides")
	other.Folder = "/home/dev/other"
	store(t, db, mainFile("other"), &other.Batch)
	execute(t, db, `INSERT INTO setup_changes (item, agent, kind, name, project, subject, state, at)
		VALUES ('kit', 'claude_code', 'plugin', 'draw-kit', '', '', 'off', ?)`, day(30, "").at.Add(-time.Minute).UnixMicro())
	for _, filter := range []*Filter{{}, {Projects: []string{RepositoryIn("/home/dev/shop").ID}}} {
		changes := changesOf(t, db, filter)
		require.Len(t, changes, 1, "that its parts are gone from the lists is no second change")
		assert.Equal(t, ChangeSwitchedOff, changes[0].Kind)
		assert.Equal(t, []Changed{{KindPlugin, "draw-kit"}}, changes[0].Names)
	}
	assert.Empty(t, changesOf(t, db, &Filter{Projects: []string{RepositoryIn("/home/dev/other").ID}}), "it never had the plugin")
}

func TestChanges_Instructions(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(50, 40, func(i int, h *history) {
		h.answer(1)
		switch i {
		case 10:
			h.edits("/home/dev/shop/CLAUDE.md").edits("/home/dev/shop/CLAUDE.md").edits("/home/dev/shop/testdata/CLAUDE.md").edits("/home/dev/other/CLAUDE.md")
		case 11:
			h.edits("/home/dev/shop/.claude/worktrees/x/.claude/skills/deploy/SKILL.md")
		case 12:
			h.edits("/home/dev/.claude/CLAUDE.md").edits("/home/dev/.claude/skills/tides/SKILL.md")
		case 20:
			h.edits("AGENTS.md").edits("/home/dev/shop/docs/SKILL.md")
		case 25:
			h.step(agentlog.Tool, "Read", time.Second, nil).say(agentlog.StepTitle, "/home/dev/shop/CLAUDE.md")
		}
	})...)
	changes := singleChanges(t, db, &Filter{})
	require.Len(t, changes, 3)
	names := make([]string, 0, len(changes))
	for _, c := range changes {
		assert.Equal(t, ChangeInstructions, c.Kind)
		names = append(names, fmt.Sprint(c.Repository.Name, c.Names))
	}
	assert.Equal(t, []string{"shop[{file AGENTS.md}]", "[{file CLAUDE.md} {skill tides}]", "shop[{file CLAUDE.md} {skill deploy}]"}, names)
	assert.Equal(t, []int{10, 28}, []int{changes[2].Before, changes[2].After}, "the sessions with the edits are on neither side")
	assert.True(t, changes[2].From.Before(changes[2].At))
	assert.Equal(t, []*Change{changes[1], changes[0]}, changes[2].Near, "the nearest first")

	// This project had no such skill, as far as its sessions say.
	assert.Equal(t, []Changed{{"file", "CLAUDE.md"}}, singleChanges(t, db, &Filter{Projects: []string{changes[0].Repository.ID}})[1].Names)
}

// An agent that edits a file each day makes a change for each week, and not one of a whole month.
func TestChanges_InstructionsEachDay(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(50, 40, func(i int, h *history) {
		h.answer(1)
		if i >= 10 && i < 26 {
			h.edits("/home/dev/shop/CLAUDE.md")
		}
	})...)
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 2)
	for _, c := range changes {
		assert.Equal(t, 7*24*time.Hour, c.At.Sub(c.From).Round(time.Hour))
		assert.True(t, c.Crowded)
	}
}

// A skill that came while the setup grew by itself, one that came with a jump, and one next to another change.
func TestChanges_WhatElseChanged(t *testing.T) {
	for name, tt := range map[string]struct {
		setup       func(i int) int
		other       int
		want        Trend
		gradual     bool
		crowded     bool
		temporarily bool
	}{
		"a jump":                     {setup: func(i int) int { return 20_000 + 10_000*int(flag(i >= 25)) }, want: TrendHigher},
		"it grew all the time":       {setup: func(i int) int { return 20_000 + 400*i }, want: TrendUnknown, gradual: true},
		"a change four sessions on":  {setup: func(i int) int { return 20_000 + 10_000*int(flag(i >= 25)) }, other: 29, want: TrendUnknown, crowded: true},
		"a change twenty on":         {setup: func(i int) int { return 20_000 + 10_000*int(flag(i >= 25)) }, other: 45, want: TrendHigher},
		"test runs in other folders": {setup: func(int) int { return 20_000 }, want: TrendUnknown, temporarily: true},
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			histories := daily(56, 50, func(i int, h *history) {
				h.lists(agentlog.Skill, "tides").answerOf("claude-opus-5-6", agentlog.Tokens{CacheWrite: int64(tt.setup(i) + i%3), Output: 10})
				if i >= 25 {
					h.lists(agentlog.Skill, "forms")
				}
				if tt.other > 0 && i >= tt.other {
					h.lists(agentlog.Skill, "maps")
				}
			})
			if tt.temporarily {
				for i := range 40 {
					h := day(50-i, "x").lists(agentlog.Skill, "forms").answerOf("claude-opus-5-6", agentlog.Tokens{CacheWrite: 90_000, Output: 10})
					h.Folder = "/tmp/run"
					histories = append(histories, h)
				}
			}
			storeAll(t, db, histories...)
			changes := singleChanges(t, db, &Filter{})
			c := changes[len(changes)-1]
			assert.Equal(t, []Changed{{"skill", "forms"}}, c.Names)
			assert.Equal(t, tt.want, c.Setup.Trend)
			assert.Equal(t, []bool{tt.gradual, tt.crowded}, []bool{c.Setup.Gradual, c.Crowded})
			if tt.temporarily {
				assert.Equal(t, []int{25, 25}, []int{c.Before, c.After})
				assert.InDelta(t, 20_001, c.Setup.After, 1)
				assert.Equal(t, ScopeProject, c.Scope)
			}
		})
	}
}

// The same change has the same answer for one project and for all, also when what lies beside it is in another
// project, or was only taken back at that time.
func TestChanges_SameInEachView(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(56, 50, func(i int, h *history) {
		if i%2 == 0 {
			h.Folder = "/home/dev/other"
		}
		if i == 28 {
			h.edits("/home/dev/other/CLAUDE.md")
		}
		model := "claude-sonnet-5-6"
		if i >= 25 {
			model = "claude-opus-5-6"
		}
		h.answerOf(model, agentlog.Tokens{Output: 10})
	})...)
	shop := &Filter{Projects: []string{RepositoryIn("/home/dev/shop").ID}}
	of := func(filter *Filter) *Change {
		changes := singleChanges(t, db, filter)
		i := slices.IndexFunc(changes, func(c *Change) bool { return c.Kind == ChangeModel })
		require.GreaterOrEqual(t, i, 0)
		return changes[i]
	}
	all, one := of(&Filter{}), of(shop)
	assert.False(t, all.Crowded)
	assert.Empty(t, all.Near)
	assert.Less(t, all.After, 20, "what the other project did after its own change does not count")
	assert.Equal(t, []int{all.Before, all.After}, []int{one.Before, one.After})
	assert.False(t, one.Crowded)

	execute(t, db, `INSERT INTO setup_changes (item, agent, kind, name, project, subject, state, at, undone_at)
		VALUES ('a', 'claude_code', 'mcp_server', 'files', '', '', 'back', ?, ?)`, day(200, "").at.UnixMicro(), day(33, "").at.UnixMicro())
	all, one = of(&Filter{}), of(shop)
	assert.Len(t, all.Near, 2)
	assert.Empty(t, one.Near, "it does not name what this project never had")
	assert.Equal(t, []bool{true, true}, []bool{all.Crowded, one.Crowded})
}

// A project that is only on one side is other work.
func TestChanges_OtherProjects(t *testing.T) {
	db := openTestDB(t)
	work := daily(50, 40, func(i int, h *history) {
		model := "a"
		if i >= 20 {
			model = "b"
			if i%2 == 0 {
				h.Folder = "/home/dev/new"
			}
		}
		h.answerOf(model, agentlog.Tokens{Output: 1}).answerOf(model, agentlog.Tokens{Output: 1})
	})
	tests := daily(50, 40, func(i int, h *history) {
		h.Folder = "/tmp/run"
		h.answerOf(map[bool]string{true: "a", false: "b"}[i < 20], agentlog.Tokens{Output: 1})
	})
	storeAll(t, db, append(work, tests...)...)
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 1)
	assert.Equal(t, []int{20, 10}, []int{changes[0].Before, changes[0].After})
}

// A server that failed and went with Continua is one change, and is a suggestion again when it is back.
func TestChanges_SwitchedOffFailing(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(65, 60, func(i int, h *history) {
		h.answer(1).lists(agentlog.MCPServer, "tracker").call("mcp__tracker__search", agentlog.Failed)
	})...)
	failing := theHabit(t, db, HabitFailingExtension)
	require.False(t, failing.Decided())
	file := filepath.Join(t.TempDir(), "settings.json")
	id, err := db.SwitchOff(context.Background(), &SetupChange{
		Item: "tracker", Agent: agentlog.ClaudeCode, Kind: string(agentlog.MCPServer), Name: "tracker", Subject: failing.ID + " habit_gone",
		Edit: &agentsetup.Edit{Form: agentsetup.AddElement, File: file, Path: []string{"deniedMcpServers"}, Value: map[string]any{"serverName": "tracker"}},
	})
	require.NoError(t, err)
	kinds := func() (kinds []ChangeKind) {
		for _, c := range changesOf(t, db, &Filter{}) {
			if c.Kind == ChangeSuggestion || c.Kind == ChangeSwitchedOff {
				kinds = append(kinds, c.Kind)
			}
		}
		return kinds
	}
	assert.Equal(t, DecisionApplied, theHabit(t, db, HabitFailingExtension).Decision.State)
	assert.Equal(t, []ChangeKind{ChangeSwitchedOff}, kinds())
	going := day(0, "").answer(1)
	going.at = time.Now().Add(time.Minute)
	going.call("mcp__tracker__search", agentlog.Failed)
	store(t, db, mainFile("going"), &going.Batch)
	failing = theHabit(t, db, HabitFailingExtension)
	assert.True(t, failing.LastSeen.After(failing.Decision.At))
	assert.True(t, failing.Decided(), "a session that began before still has it")
	require.NoError(t, db.BringBack(context.Background(), id))
	assert.False(t, theHabit(t, db, HabitFailingExtension).Decided())
	assert.Empty(t, kinds())
}
