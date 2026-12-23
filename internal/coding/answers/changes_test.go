package answers

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// compared has 40 sessions before the change.
func compared(before, after float64, sessionsAfter int, trend coding.Trend) coding.Compared {
	return coding.Compared{Before: before, After: after, SessionsBefore: 40, SessionsAfter: sessionsAfter, Trend: trend}
}

func TestEffect_Verdict(t *testing.T) {
	lower, higher := compared(0.5, 0.1, 40, coding.TrendLower), compared(0.1, 0.5, 40, coding.TrendHigher)
	same, unknown := compared(0.5, 0.5, 40, coding.TrendSame), compared(0.5, 0.45, 12, coding.TrendUnknown)
	gone := compared(0.05, 0, 40, coding.TrendSame)
	habit := &coding.Habit{Kind: coding.HabitCompactions}
	const noBig = "There is no big difference in how often something went wrong since then."
	answered := func(c coding.Compared) []coding.Answered { return []coding.Answered{{Habit: habit, Compared: c}} }
	for name, tt := range map[string]struct {
		change  coding.Change
		verdict Verdict
		says    string
	}{
		"one number is lower":      {coding.Change{Problems: lower, Cost: same}, VerdictBetter, "It is better since then: less went wrong."},
		"one is higher":            {coding.Change{Problems: higher}, VerdictWorse, "It is worse since then: more went wrong."},
		"it only costs more":       {coding.Change{Kind: coding.ChangeAdded, Problems: same, Setup: higher, Cost: higher}, VerdictSame, noBig},
		"it only costs less":       {coding.Change{Kind: coding.ChangeModel, Problems: unknown, Cost: lower}, VerdictUnknown, "There is no clear difference in how often something went wrong, in the 12 sessions since then. A small one takes more sessions to see."},
		"what went out":            {coding.Change{Kind: coding.ChangeSwitchedOff, Problems: same, Setup: lower}, VerdictBetter, "It is better since then: the agent reads less before it begins."},
		"it is smaller, but worse": {coding.Change{Kind: coding.ChangeRemoved, Problems: higher, Setup: lower}, VerdictWorse, "It is worse since then: more went wrong."},
		"it is smaller, and nobody knows if it is worse": {
			coding.Change{Kind: coding.ChangeSwitchedOff, Problems: compared(0.1, 0.4, 12, coding.TrendUnknown), Setup: lower}, VerdictUnknown,
			"Nobody can say. There is a difference, but it can be chance or other work.",
		},
		"others came with it": {
			coding.Change{Problems: unknown, Crowded: true}, VerdictUnknown,
			"Nobody can say, because other changes came so close to it that too few sessions show this one alone.",
		},
		"nobody sees what else changed": {
			coding.Change{Problems: unknown, Crowded: true, Unseen: true}, VerdictUnknown,
			"Nobody can say, because the text of sessions close to it is hidden or deleted. So Continua can't see if the instructions changed too.",
		},
		"few, and other changes too": {
			coding.Change{Problems: compared(0.5, 0, 8, coding.TrendUnknown), Crowded: true}, VerdictUnknown,
			"Nobody can say, because other changes came so close to it that too few sessions show this one alone.",
		},
		"it grew anyway": {
			coding.Change{Problems: coding.Compared{Before: 0.1, After: 0.5, SessionsBefore: 40, SessionsAfter: 40, Trend: coding.TrendUnknown, Gradual: true}}, VerdictUnknown,
			"Nobody can say. There is a difference, but it did not clearly come with this change: it can be one that grew over time.",
		},
		"none": {coding.Change{Problems: same}, VerdictSame, noBig},
		"one is the same and one not clear": {
			coding.Change{Answered: append(answered(unknown), answered(same)...)}, VerdictUnknown,
			"There is no clear difference in how often the problem came, in the 40 sessions since then. A small one takes more sessions to see.",
		},
		"one of two was rare": {
			coding.Change{Answered: append(answered(gone), answered(same)...)}, VerdictSame, "There is no big difference in how often the problem came since then.",
		},
		"the work moved": {
			coding.Change{Before: -40, After: -1, Moved: true}, VerdictUnknown,
			"Nobody can say, because no project has sessions from before it and from after it.",
		},
		"one came": {
			coding.Change{After: 1, Open: true}, VerdictUnknown, "It is too early to say. It takes 10 sessions or more, and there was 1 since then.",
		},
		"tokens of another model": {coding.Change{Kind: coding.ChangeModel, Problems: same, Setup: higher}, VerdictSame, noBig},
		"its own problem decides": {coding.Change{Problems: lower, Cost: higher, Answered: answered(same)}, VerdictSame, "There is no big difference in how often the problem came since then."},
		"its problem is rarer":    {coding.Change{Problems: higher, Answered: answered(lower)}, VerdictBetter, "It is better since then: the problem is rarer."},
		"it fails for another reason": {
			coding.Change{Answered: []coding.Answered{{Habit: habit, Compared: lower, StillFails: true}}}, VerdictMixed,
			"The error of before is rarer, but the work fails more often for another reason now.",
		},
		"nobody ran it since": {
			coding.Change{Answered: answered(compared(0.5, 0, 0, coding.TrendUnknown)), Open: true}, VerdictUnknown,
			"It is too early to say. It takes 10 sessions or more that can show the problem, and there were 0 since then.",
		},
		"nobody ran it in time": {
			coding.Change{Answered: answered(compared(0.5, 0, 0, coding.TrendUnknown))}, VerdictUnknown,
			"Nobody can say, because no session that can show the problem came after it in the time that counts.",
		},
		"it was rare before": {
			coding.Change{Problems: lower, Answered: answered(gone)}, VerdictUnknown,
			"The problem did not come back, but it was rare before too. So nobody can say if the change is the reason.",
		},
		"a large one that can be chance": {
			coding.Change{Problems: compared(0.5, 0.4, 40, coding.TrendUnknown)}, VerdictUnknown, "Nobody can say. There is a difference, but it can be chance or other work.",
		},
		"with a new skill": {
			coding.Change{Answered: []coding.Answered{{Habit: habit, Compared: compared(0.5, 0, 40, coding.TrendUnknown), Unsure: true}}}, VerdictUnknown,
			"Nobody can say, because some of the sessions used a new skill. It can be the one that you made for this, so Continua can't tell if the problem came back.",
		},
		"not clear": {coding.Change{Problems: unknown, After: 12}, VerdictUnknown, "There is no clear difference in how often something went wrong, in the 12 sessions since then. A small one takes more sessions to see."},
		"too early": {
			coding.Change{Problems: compared(0.5, 0, 3, coding.TrendUnknown), After: 3, Open: true}, VerdictUnknown,
			"It is too early to say. It takes 10 sessions or more, and there were 3 since then.",
		},
		"too few came":   {coding.Change{After: 1}, VerdictUnknown, "Nobody can say, because only 1 session came after it in the time that counts."},
		"nothing before": {coding.Change{Before: -40, After: 40}, VerdictUnknown, "Nobody can say, because Continua has no session from the time before."},
	} {
		tt.change.Before += 40
		if tt.change.Kind == "" {
			tt.change.Kind = coding.ChangeInstructions
		}
		tt.change.Names = []coding.Changed{{Kind: "file", Name: "CLAUDE.md"}, {Kind: "file", Name: "AGENTS.md"}}
		if tt.change.Answered != nil {
			tt.change.Kind = coding.ChangeSuggestion
		}
		if tt.change.After == 0 {
			tt.change.After = 40
		}
		e := effectOf(&tt.change)
		assert.Equal(t, tt.verdict, e.Verdict, name)
		assert.Equal(t, tt.says, e.Says, name)
	}
}

func TestEffect_Title(t *testing.T) {
	skill := func(names ...string) (changed []coding.Changed) {
		for _, name := range names {
			changed = append(changed, coding.Changed{Kind: "skill", Name: name})
		}
		return changed
	}
	shop := coding.Repository{ID: "1", Name: "shop"}
	server := coding.Changed{Kind: "mcp_server", Name: "0f9d2c11-1b2c-4d5e-8f90-aabbccddeeff"}
	failing := coding.Answered{Habit: &coding.Habit{Kind: coding.HabitFailing, Name: "make preview"}}
	again := coding.Answered{Finding: &coding.Finding{Kind: coding.FindingRepeated, Repeated: &coding.Repeated{Commands: []string{"go vet", "go test", "git push"}}}}
	for want, c := range map[string]coding.Change{
		"You switched off the skill `forms` for all projects":                       {Scope: coding.ScopeAllProjects, Kind: coding.ChangeSwitchedOff, Names: skill("forms")},
		"You switched off 4 skills such as `a`, `b` and `c`":                        {Kind: coding.ChangeSwitchedOff, Names: skill("a", "b", "c", "d"), Repository: shop},
		"You switched off the MCP server `0f9d2c11…` and 2 rules":                   {Kind: coding.ChangeSwitchedOff, Names: []coding.Changed{{Kind: "rule", Name: "long"}, server, {Kind: "rule", Name: "text"}}, Repository: shop},
		"The skills `a` and `b` are new":                                            {Kind: coding.ChangeAdded, Names: skill("a", "b"), Repository: shop},
		"The skill `a` is gone":                                                     {Kind: coding.ChangeRemoved, Names: skill("a"), Repository: shop},
		"`new` became the main model, after `old`":                                  {Kind: coding.ChangeModel, Names: []coding.Changed{{Name: "new"}, {Name: "old"}}},
		"An agent changed the skill `deploy` and CLAUDE.md":                         {Kind: coding.ChangeInstructions, Names: []coding.Changed{{Kind: "file", Name: "CLAUDE.md"}, {Kind: "skill", Name: "deploy"}}, Repository: shop},
		"You made a change because `make preview` failed":                           {Kind: coding.ChangeSuggestion, Answered: []coding.Answered{failing}, Repository: shop},
		"You made a change because agents ran `go vet` and 2 more commands by hand": {Kind: coding.ChangeSuggestion, Answered: []coding.Answered{again}, Repository: shop},
		"You made a change because `make preview` failed, and for 1 other problem":  {Kind: coding.ChangeSuggestion, Answered: []coding.Answered{failing, again}, Repository: shop},
	} {
		assert.Equal(t, want, titleOf(&c))
	}
}

func TestEffect_Beside(t *testing.T) {
	model := &coding.Change{Kind: coding.ChangeModel, Names: []coding.Changed{{Name: "new"}, {Name: "old"}}}
	c := coding.Change{Kind: coding.ChangeInstructions, Names: []coding.Changed{{Kind: "file", Name: "AGENTS.md"}}, Repository: coding.Repository{ID: "1"}}
	model.Near, c.Near = []*coding.Change{&c}, []*coding.Change{model}
	assert.Empty(t, effectOf(model).Beside, "there is no number that it can explain")
	model.Problems, c.Problems = compared(0.5, 0.5, 40, coding.TrendSame), compared(0.5, 0.5, 40, coding.TrendSame)
	assert.Equal(t, "While these sessions ran, an agent changed AGENTS.md, so this can be the reason too.", effectOf(model).Beside)
	c.Near = []*coding.Change{model, model, model, model, model}
	assert.Equal(t, "While these sessions ran, `new` became the main model, after `old`, `new` became the main model, after `old`, "+
		"`new` became the main model, after `old` and 2 other changes, so this can be the reason too.", effectOf(&c).Beside)
}

// A skill that came with the 13th of 40 sessions, in histories as Claude Code writes them.
func TestEffects(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	story := samplekit.Story{Folder: "/home/dev/harbor"}
	for i := range 40 {
		session := samplekit.StorySession{
			Name: fmt.Sprint(i), Before: time.Duration(45-i) * 24 * time.Hour, Skills: []string{"tides: Read them"},
			Turns: []samplekit.StoryTurn{{Prompt: "Look", Answer: "Done."}},
		}
		if i >= 12 {
			session.Skills = append(session.Skills, "boats: Count them")
		}
		if i < 12 {
			session.Turns[0].Steps = []samplekit.StoryStep{{Tool: "Bash", Input: map[string]any{"command": "rm -r /"}, Refused: true}, {Tool: "Bash", Input: map[string]any{"command": "rm -r /"}, Refused: true}, {Tool: "Bash", Input: map[string]any{"command": "rm -r /"}, Refused: true}}
		}
		story.Sessions = append(story.Sessions, session)
	}
	require.NoError(t, samplekit.WriteStories(dir, samplekit.Options{End: time.Now()}, story))
	db, err := coding.Open(ctx, dir+"/coding.db")
	require.NoError(t, err)
	defer db.Close()
	_, err = db.ReadOnce(ctx, claudecode.NewHistory(dir+"/claude/projects"))
	require.NoError(t, err)

	effects, err := Effects(ctx, db, &coding.Filter{Agents: []agentlog.Agent{agentlog.ClaudeCode}})
	require.NoError(t, err)
	require.Len(t, effects, 1)
	e := effects[0]
	assert.Equal(t, "The skill `boats` is new", e.Title)
	assert.Equal(t, VerdictBetter, e.Verdict)
	assert.Equal(t, "Before, something went wrong in 12 of 12 sessions (100%), and since then in 0 of 28 (0%).", e.Numbers[0].Says)
}

func TestEffect_Numbers(t *testing.T) {
	c := compared(0.5, 0.1, 30, coding.TrendLower)
	says := func(a coding.Answered) string {
		a.Compared = c
		return effectOf(&coding.Change{Kind: coding.ChangeSuggestion, Answered: []coding.Answered{a}}).Numbers[0].Says
	}
	const numbers = " (50%), and since then in 3 of 30 (10%)."
	assert.Equal(t, "Before, `make preview` failed (a file was missing) in 20 of 40 sessions that ran it"+numbers,
		says(coding.Answered{Habit: &coding.Habit{Kind: coding.HabitFailing, Name: "make preview", Class: shell.NoSuchFile}}))
	assert.Equal(t, "Before, `pytest` failed (a command, script or target was not found) in 20 of 40 sessions that ran it or `uv run pytest`"+numbers,
		says(coding.Answered{Finding: &coding.Finding{Kind: coding.FindingWorkedInstead, WorkedInstead: &coding.WorkedInstead{Failed: "pytest", Worked: "uv run pytest", Class: shell.NotFound}}}))
	assert.Equal(t, "Before, you asked for “Release it” without the skill `release` in 20 of 40 sessions"+numbers, says(coding.Answered{Finding: &coding.Finding{
		Kind: coding.FindingRepeated, Repeated: &coding.Repeated{Request: "Release it"}, Decision: coding.Decision{Skill: "release"},
	}}))
	assert.Equal(t, "Before, the last check failed, a failure was not reported or calls were refused in 20 of 40 sessions"+numbers, effectOf(&coding.Change{Problems: c, Kind: coding.ChangeAdded, Names: []coding.Changed{{Kind: "skill", Name: "a"}}}).Numbers[0].Says)

	for want, value := range map[string]float64{"$0.00023": 0.000234, "$0.046": 0.0456, "$0.12": 0.123, "$3.10": 3.1, "$0.00": 0} {
		assert.Equal(t, want, dollars(value))
	}
	for want, value := range map[string]float64{"512": 512, "31,000": 31_400, "1,235,000": 1_234_567} {
		assert.Equal(t, want, thousands(value))
	}
}

func TestEffect_Several(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2026, 5, day, 12, 0, 0, 0, time.Local) }
	added := &coding.Change{Kind: coding.ChangeAdded, Names: []coding.Changed{{Kind: "skill", Name: "maps"}, {Kind: "skill", Name: "forms"}}}
	gone := &coding.Change{Kind: coding.ChangeRemoved, Names: []coding.Changed{{Kind: "skill", Name: "old"}}}
	model := &coding.Change{Kind: coding.ChangeModel, Names: []coding.Changed{{Name: "new"}, {Name: "older"}}}
	several := func(parts ...*coding.Change) *coding.Change {
		return &coding.Change{
			Kind: coding.ChangeSeveral, From: at(4), At: at(4), Before: 40, After: 40, Together: parts,
			Problems: compared(0.5, 0.1, 40, coding.TrendLower), Setup: compared(20_000, 10_000, 40, coding.TrendLower),
		}
	}
	e := effectOf(several(added, model))
	assert.Equal(t, "`maps`, `forms` and 1 more thing changed at about the same time", e.Title)
	assert.Equal(t, []string{"The skills `maps` and `forms` are new", "`new` became the main model, after `older`"}, e.Parts)
	assert.Equal(t, VerdictBetter, e.Verdict)
	assert.Equal(t, "It is better since then: less went wrong. Nobody can say which of these changes did it.", e.Says)
	assert.Len(t, e.Numbers, 1, "each model counts its own tokens")

	c := several(gone, gone)
	c.Problems.Trend = coding.TrendSame
	assert.Equal(t, VerdictBetter, effectOf(c).Verdict, "all of it went out, so a smaller start is better")
	c.Together = append(c.Together, added)
	assert.Equal(t, VerdictSame, effectOf(c).Verdict)

	c.At = at(7)
	assert.Equal(t, "`old`, `maps` and 1 more thing changed within 3 days", titleOf(c))

	// A suggestion and a rule have no short name.
	suggestion := &coding.Change{Kind: coding.ChangeSuggestion, Answered: []coding.Answered{{Finding: &coding.Finding{}}}}
	rule := &coding.Change{Kind: coding.ChangeSwitchedOff, Names: []coding.Changed{{Kind: coding.KindRule, Name: "Bash(a very long rule)"}}}
	assert.Equal(t, "2 things changed at about the same time", titleOf(several(suggestion, rule)))
	assert.Equal(t, "The main model and 1 more thing changed at about the same time", titleOf(several(suggestion, model)))
	assert.Equal(t, "`old` and the main model changed at about the same time", titleOf(several(gone, model)))
	assert.Equal(t, "The main model changed more than once at about the same time", titleOf(several(model, model)))

	// Nobody knows a server by its id.
	servers := func(names ...string) *coding.Change {
		c := &coding.Change{Kind: coding.ChangeAdded}
		for _, name := range names {
			c.Names = append(c.Names, coding.Changed{Kind: "mcp_server", Name: name})
		}
		return c
	}
	const one, two = "0f9d2c11-1b2c-4d5e-8f90-aabbccddeeff", "0f9d2c11-1b2c-4d5e-8f90-000000000000"
	for want, parts := range map[string][]*coding.Change{
		"The main model and an MCP server changed":          {servers(one), model},
		"The main model and 2 MCP servers changed":          {servers(one, two), model},
		"`board`, 2 MCP servers and 1 more thing changed":   {servers(one, two), rule, servers("board")},
		"`board`, the main model and 2 more things changed": {servers(one, two, "board"), model},
		"2 MCP servers changed":                             {servers(one), servers(two)},
		"An MCP server and 1 more thing changed":            {servers(one), rule},
		"An MCP server changed more than once":              {servers(one), servers(one)},
	} {
		assert.Equal(t, want+" at about the same time", titleOf(several(parts...)))
	}
	assert.Equal(t, "The MCP servers `board` and `0f9d2c11…` are new", titleOf(servers(one, "board")), "the parts tell them apart")

	again := &coding.Change{Kind: coding.ChangeInstructions, Names: []coding.Changed{{Kind: "file", Name: "CLAUDE.md"}}}
	e = effectOf(several(again, again))
	assert.Equal(t, "CLAUDE.md changed more than once at about the same time", e.Title)
	assert.Equal(t, []string{"An agent changed CLAUDE.md"}, e.Parts)

	off := &coding.Change{Kind: coding.ChangeSwitchedOff, Names: gone.Names, Until: at(20), Before: 20, After: 20}
	assert.Equal(t, []string{"You switched off the skill `old`, and you took that back on 2026-05-20 (also judged alone)", "The skill `old` is gone"},
		effectOf(several(off, gone)).Parts)

	// Another project lost a skill at the same moment.
	c = several()
	c.Kind, c.Names, c.Elsewhere = coding.ChangeRemoved, gone.Names, 1
	e = effectOf(c)
	assert.Equal(t, "The skill `old` and 1 more from elsewhere are gone", e.Title)
	assert.Empty(t, e.Parts)

	// Each project has its own file with the same name, and so has the home folder.
	in := func(name string) *coding.Change {
		return &coding.Change{Kind: again.Kind, Names: again.Names, Scope: coding.ScopeProject, Repository: coding.Repository{ID: name, Name: name}}
	}
	everywhere := &coding.Change{Kind: again.Kind, Names: again.Names, Scope: coding.ScopeAllProjects}
	e = effectOf(several(in("shop"), in("other"), everywhere, in("shop")))
	assert.Equal(t, "CLAUDE.md and 2 more things changed at about the same time", e.Title)
	assert.Equal(t, []string{"An agent changed CLAUDE.md in shop", "An agent changed CLAUDE.md in other", "An agent changed CLAUDE.md for all projects"}, e.Parts)

	c = several(gone)
	c.At, c.Elsewhere, c.Crowded, c.Problems.Trend, c.Setup.Trend = at(9), 2, true, coding.TrendUnknown, coding.TrendUnknown
	e = effectOf(c)
	assert.Equal(t, "`old` changed here, and 2 changes came elsewhere within 5 days", e.Title)
	assert.Equal(t, "Nobody can say, because other changes came so close to these that too few sessions show these alone.", e.Says)
}

func TestAdvice(t *testing.T) {
	early, crowded, better := Effect{Change: &coding.Change{}, Verdict: VerdictUnknown}, Effect{Change: &coding.Change{Crowded: true}, Verdict: VerdictUnknown}, Effect{Change: &coding.Change{}, Verdict: VerdictBetter}
	assert.Empty(t, Advice(nil))
	assert.Empty(t, Advice([]Effect{crowded, better}))
	assert.Contains(t, Advice([]Effect{early}), "It takes 10 sessions or more before a change and after it")
	assert.Contains(t, Advice([]Effect{early, crowded}), "change one thing and then nothing else for 20 sessions or more")
	isNew := Effect{Change: &coding.Change{Open: true, Before: 30, After: 4, Together: []*coding.Change{{}, {}}}, Verdict: VerdictUnknown}
	assert.Contains(t, Advice([]Effect{isNew, crowded}), "Change nothing else until 20 sessions or more came after it.")
	assert.Contains(t, Advice([]Effect{crowded, isNew}), "To find out, change one thing", "another one came after it")
	unseen := Effect{Change: &coding.Change{Crowded: true, Unseen: true}, Verdict: VerdictUnknown}
	assert.Contains(t, Advice([]Effect{early, unseen}), "hidden or deleted")
	unseen.Together = isNew.Together
	assert.Contains(t, Advice([]Effect{unseen}), "hidden or deleted")
}
