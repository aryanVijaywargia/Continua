package answers

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/cursor"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/coding"
)

func TestSummarize(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	setup := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	project := projectID(t, db, facts.Name)
	all, err := Summarize(ctx, db, setup, &coding.Filter{Projects: []string{project}})
	require.NoError(t, err)

	assert.Equal(t, facts.Sessions, all.Total.Sessions)
	page, err := db.Sessions(ctx, &coding.SessionQuery{Filter: coding.Filter{Projects: []string{project}}, Limit: 100})
	require.NoError(t, err)
	var tokens agentlog.Tokens
	var active time.Duration
	problems, dollars := 0, 0.0
	for i := range page.Sessions {
		tokens = tokens.Add(page.Sessions[i].Tokens)
		active += page.Sessions[i].Length
		dollars += page.Sessions[i].Cost.Dollars
		if page.Sessions[i].HasProblem() {
			problems++
		}
	}
	spent := all.Total.Spent
	assert.InDelta(t, dollars, spent.Cost().Dollars, 1e-6)
	assert.Equal(t, Totals{Sessions: facts.Sessions, WithProblems: problems, Active: active, Tokens: tokens, Spent: spent}, all.Total, "as in the list of sessions")
	assert.Equal(t, 6, problems)
	assert.Equal(t, []ProblemCount{{Kind: coding.EndedFailing, Sessions: 6, Times: 6}, {Kind: coding.SaidPassed, Sessions: 3, Times: 3}, {Kind: coding.UnmarkedFailures, Sessions: 3, Times: 3}}, all.Problems)
	assert.Nil(t, all.Previous, "a period without a start has none before it")
	assert.Len(t, all.Claims, topClaims)
	assert.Equal(t, len(facts.Facts), all.ClaimTotal)
	assert.Empty(t, all.NotCovered)
	assert.WithinDuration(t, time.Now().Add(-24*time.Hour), all.ReadUpTo, time.Hour)

	assert.Equal(t, coding.SpentOn{Tokens: tokens.Input + tokens.CacheWrite + tokens.CacheRead + tokens.Output, Nanos: spent.Nanos}, all.For.All(), "nothing is missing and nothing counts twice")
	for _, purpose := range Purposes(&all.For) {
		assert.GreaterOrEqual(t, purpose.Tokens, int64(0), purpose.Name)
		assert.GreaterOrEqual(t, purpose.Nanos, int64(0), purpose.Name)
	}
	assert.Greater(t, all.For.History.Tokens, int64(16*400_000/2), "the long sessions read it again and again")
	assert.InDelta(t, 16*420_903, all.For.Long.Tokens, 16*100)

	require.Len(t, all.ByAgent, 1)
	assert.Equal(t, all.Total, all.ByAgent[0].Totals)
	require.Len(t, all.ByProject, 1)
	assert.Equal(t, facts.Name, all.ByProject[0].Repository.Name)
	require.Len(t, all.ByModel, 1)
	assert.Equal(t, tokens, all.ByModel[0].Tokens)
	assert.Equal(t, spent, all.ByModel[0].Spent)
	assert.WithinDuration(t, page.Sessions[len(page.Sessions)-1].StartedAt, all.ByModel[0].FirstSeen, time.Minute)
	var days Totals
	var last coding.Count
	for i := range all.ByDay {
		part := &all.ByDay[i]
		assert.Equal(t, part.Day, startOfDay(part.Day))
		last.Sessions, last.WithProblems = last.Sessions+part.Last.Sessions, last.WithProblems+part.Last.WithProblems
		days.Tokens, days.Active, days.Spent = days.Tokens.Add(part.Tokens), days.Active+part.Active, days.Spent.Add(part.Spent)
	}
	assert.Equal(t, Totals{Tokens: tokens, Active: active, Spent: spent}, days)
	assert.Equal(t, coding.Count{Sessions: all.Total.Sessions, WithProblems: problems}, last, "each session is in one day")
}

func TestSummarize_Period(t *testing.T) {
	ctx := context.Background()
	db, facts := openFacts(t)
	// The sessions are two days apart, and the last one is a day old. The ends of the weeks are
	// not at the time of a session.
	noon := time.Now().Add(-12 * time.Hour)
	filter := &coding.Filter{Projects: []string{projectID(t, db, facts.Name)}, From: noon.Add(-10 * 24 * time.Hour), To: noon}
	recent, err := Summarize(ctx, db, nil, filter)
	require.NoError(t, err)
	assert.Equal(t, 5, recent.Total.Sessions)
	require.NotNil(t, recent.Previous)
	assert.Equal(t, 5, recent.Previous.Sessions)
	assert.NotZero(t, recent.Previous.Tokens.Output)
	require.Len(t, recent.ByModel, 1)
	assert.WithinDuration(t, time.Now().Add(-47*24*time.Hour), recent.ByModel[0].FirstSeen, 2*time.Hour, "a model is not new because the period is")

	require.Len(t, recent.Weeks, weeks)
	sum := 0
	for i, w := range recent.Weeks {
		sum += w.Sessions
		assert.Empty(t, w.NewModels, "it is older than these weeks")
		assert.Equal(t, week, w.To.Sub(w.From))
		if i > 0 {
			assert.Equal(t, recent.Weeks[i-1].To, w.From)
		}
	}
	assert.Equal(t, 14, sum, "28 days, whatever the period is")

	filter.From = time.Now().Add(-365 * 24 * time.Hour)
	year, err := Summarize(ctx, db, nil, filter)
	require.NoError(t, err)
	assert.Nil(t, year.Previous, "nothing is that old")

	filter.From, filter.To = time.Time{}, noon.Add(-40*24*time.Hour)
	early, err := Summarize(ctx, db, nil, filter)
	require.NoError(t, err)
	require.Len(t, early.Weeks[weeks-1].NewModels, 1)
	assert.Equal(t, early.ByModel[0].FirstSeen, early.Weeks[weeks-1].NewModels[0].FirstAt)
}

func TestEachDay(t *testing.T) {
	midnight := time.Date(2026, 3, 10, 0, 0, 0, 0, time.Local)
	var took []time.Duration
	eachDay(midnight.Add(-time.Hour), midnight.Add(26*time.Hour), func(day time.Time, d time.Duration) {
		assert.Equal(t, midnight.AddDate(0, 0, len(took)-1), day)
		took = append(took, d)
	})
	assert.Equal(t, []time.Duration{time.Hour, 24 * time.Hour, 2 * time.Hour}, took)
}

func TestTokens(t *testing.T) {
	assert.Equal(t, "11,000", tokens(43_000))
	assert.Equal(t, "5,000", tokens(20_000))
	assert.Equal(t, "900", tokens(3_999))
}

func TestShort(t *testing.T) {
	assert.Equal(t, "`a b`", command("a\n  b"))
	assert.Equal(t, 1+maxQuote+1, len([]rune(command(strings.Repeat("é", 200)))))
}

// In some zones the clock skips midnight, or has it twice.
func TestEachDay_ClockChanges(t *testing.T) {
	for _, name := range []string{"Atlantic/Azores", "America/Havana", "America/Santiago", "Africa/Cairo", "Europe/Berlin", "Asia/Beirut", "UTC"} {
		zone, err := time.LoadLocation(name)
		require.NoError(t, err)
		start := time.Date(2026, time.January, 1, 12, 7, 0, 0, zone)
		var last time.Time
		var sum time.Duration
		days := 0
		eachDay(start, start.Add(400*24*time.Hour), func(day time.Time, took time.Duration) {
			require.True(t, day.After(last), "%s: %s after %s", name, day, last)
			require.LessOrEqual(t, took, 25*time.Hour, "%s: %s", name, day)
			last, sum, days = day, sum+took, days+1
		})
		assert.Equal(t, 400*24*time.Hour, sum, name)
		assert.Equal(t, 401, days, name)
	}
}

func TestDaysBefore(t *testing.T) {
	local := time.Local
	t.Cleanup(func() { time.Local = local })
	zone, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	time.Local = zone
	at := func(month time.Month, day, hour int) time.Time {
		return time.Date(2026, month, day, hour, 0, 0, 0, zone)
	}
	for name, tc := range map[string]struct{ from, to, wantFrom, wantTo time.Time }{
		"today until now":              {at(12, 22, 0), at(12, 22, 13), at(12, 21, 0), at(12, 21, 13)},
		"a whole day":                  {at(12, 21, 0), at(12, 22, 0), at(12, 20, 0), at(12, 21, 0)},
		"seven days until now":         {at(12, 15, 13), at(12, 22, 13), at(12, 8, 13), at(12, 15, 13)},
		"this month until now":         {at(12, 1, 0), at(12, 22, 13), at(11, 9, 0), at(11, 30, 13)},
		"the day after a short day":    {at(3, 30, 0), at(3, 30, 9), at(3, 29, 0), at(3, 29, 9)},
		"a short day":                  {at(3, 29, 0), at(3, 30, 0), at(3, 28, 0), at(3, 29, 0)},
		"a week with a long day in it": {at(10, 20, 0), at(10, 27, 0), at(10, 13, 0), at(10, 20, 0)},
	} {
		from, to := daysBefore(tc.from.UTC(), tc.to.UTC())
		assert.True(t, tc.wantFrom.Equal(from) && tc.wantTo.Equal(to), "%s: %s to %s", name, from, to)
	}
}

func TestGrouped(t *testing.T) {
	const pipefail, claude, codex = "Set pipefail.", agentlog.ClaudeCode, agentlog.Codex
	unused, unmarked, repeated := string(coding.HabitUnused), string(coding.FindingUnmarked), string(coding.FindingRepeated)
	shop, blog := coding.Repository{ID: "shop"}, coding.Repository{ID: "blog"}
	groups := Grouped([]Claim{
		{ID: "1", Kind: unmarked, Agent: claude, Repository: shop, Change: pipefail},
		{ID: "2", Kind: string(coding.HabitFailing), Agent: claude, Repository: shop},
		{ID: "3", Kind: unmarked, Agent: claude, Repository: shop, Change: pipefail},
		{ID: "4", Kind: string(coding.HabitFailing), Agent: claude, Repository: shop},
		{ID: "5", Kind: unmarked, Agent: codex, Repository: shop, Change: pipefail},
		{ID: "6", Kind: unmarked, Agent: claude, Repository: blog, Change: pipefail},
		{ID: "7", Kind: repeated, Agent: claude, Repository: shop, Change: "Make a skill."},
		{ID: "8", Kind: repeated, Agent: claude, Repository: shop, Change: "Make a skill."},
		{ID: "9", Kind: unused, Agent: claude, Repository: shop, Change: "Switch off a."},
		{ID: "10", Kind: unused, Agent: claude, Repository: shop, Change: "Switch off b."},
		{ID: "11", Kind: unused, Agent: claude, Setup: true, Change: "Switch off c."},
		{ID: "12", Kind: unmarked, Agent: claude, Repository: shop, Change: pipefail, StillTrue: coding.NoLonger},
		{ID: "13", Kind: unmarked, Agent: claude, Repository: shop, Change: pipefail},
	})
	got := make([]string, 0, len(groups))
	for _, group := range groups {
		ids := group.ID
		for _, other := range group.SameChange {
			ids += " " + other.ID
		}
		got = append(got, ids)
	}
	assert.Equal(t, []string{"1 3 13", "2", "4", "5", "6", "7", "8", "9 10", "11", "12"}, got)

	large := make([]Claim, 12)
	for i := range large {
		large[i] = ofHabit(&coding.Habit{ID: fmt.Sprint(i), Kind: coding.HabitLargeOutput, Agent: claude, Repository: shop, Name: fmt.Sprintf("cat %d.json", i), Bytes: 90_000}, nil)
	}
	large[11].Repository = blog
	groups = Grouped(large)
	require.Len(t, groups, 2)
	assert.Len(t, groups[0].SameChange, 10)
	assert.Contains(t, groups[0].Change, "`cat 0.json`, `cat 1.json`")
	assert.Contains(t, groups[0].Change, "`cat 7.json` and 3 more.")
	assert.Equal(t, groups[0].Change, groups[0].SameChange[9].Change)
	assert.Contains(t, groups[1].Change, "Do not read all that `cat 11.json` returns. Search it")

	// Nobody can search what a tool returns.
	tool := func(name string, arguments ...string) Claim {
		return ofHabit(&coding.Habit{ID: name, Kind: coding.HabitLargeOutput, Agent: claude, Repository: shop, Name: name, Arguments: arguments}, nil)
	}
	page, js, click := tool("mcp__wiki__get_page", "title", "page", "maxTokens"), tool("mcp__repl__js", "code"), tool("mcp__screen__click", "x", "y")
	assert.Equal(t, "Do not read all that the tool `get_page` of the MCP server `wiki` returns. Ask for less with its argument `maxTokens`.", page.Change)
	assert.Contains(t, js.Change, "Let the `code` that you give it return only what you need.")
	groups = Grouped([]Claim{large[0], page, click, js})
	require.Len(t, groups, 2)
	assert.Equal(t, "These return large results: `cat 0.json`, the tool `get_page` of the MCP server `wiki` (ask for less with `maxTokens`), "+
		"the tool `js` of the MCP server `repl` (return only what you need from `code`). Do not read all of one. Search a file, or read the lines that you need.", groups[0].Change)

	// A line about a tool that can't return less costs tokens, and helps nobody.
	assert.Equal(t, click.ID, groups[1].ID)
	assert.Empty(t, groups[1].Change+groups[1].Where)
	assert.Contains(t, groups[1].Next, "knows no argument with which it returns less")
}

func TestAddLimits_Running(t *testing.T) {
	written := agentlog.Tokens{Output: 1}
	for want, sessions := range map[string][]*coding.Session{
		"1 session: still running, so its numbers can change.":    {{Live: true, Tokens: written}, {Tokens: written}},
		"2 sessions: still running, so their numbers can change.": {{Live: true, Tokens: written}, {Live: true, Tokens: written}},
	} {
		o := &Overview{}
		o.addLimits(&coding.Limits{}, &coding.Activity{Sessions: sessions}, time.Now())
		assert.Contains(t, o.NotCovered, want)
	}
}

// Cursor keeps no results, so nobody can say that its sessions had no problem.
func TestCount_AgentWithoutResults(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	require.NoError(t, samplekit.WriteCursor(dir, samplekit.Options{End: time.Now()}))
	db, err := coding.Open(ctx, filepath.Join(dir, "coding.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	_, err = db.ReadOnce(ctx, cursor.NewHistory(filepath.Join(dir, "cursor", "projects")))
	require.NoError(t, err)

	all, err := Count(ctx, db, &coding.Filter{})
	require.NoError(t, err)
	require.Positive(t, all.Total.Sessions)
	assert.Equal(t, all.Total.Sessions, all.Total.WithoutResults)
	assert.Contains(t, strings.Join(all.NotCovered, "\n"), "the agent keeps no results, so a problem in them is not known")
	require.Len(t, all.ByAgent, 1)
	assert.Equal(t, all.Total.Sessions, all.ByAgent[0].WithoutResults)
	for _, week := range all.Weeks {
		for _, use := range week.NewModels {
			assert.NotEqual(t, agentlog.UnknownModel, use.Model, "an unknown model is not a new one")
		}
	}
}
