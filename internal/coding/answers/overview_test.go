package answers

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
)

func TestSummarize(t *testing.T) {
	ctx := context.Background()
	db, facts := openFacts(t)
	project := projectID(t, db, facts.Name)
	all, err := Summarize(ctx, db, &coding.Filter{Projects: []string{project}})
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
	assert.Equal(t, 3, problems)
	assert.Equal(t, []ProblemCount{{Kind: coding.EndedFailing, Sessions: 3, Times: 3}, {Kind: coding.UnmarkedFailures, Sessions: 3, Times: 3}}, all.Problems)
	assert.Nil(t, all.Previous, "a period without a start has none before it")
	assert.Len(t, all.Claims, topClaims)
	assert.Equal(t, len(facts.Facts), all.ClaimTotal)
	assert.Empty(t, all.NotCovered)
	assert.WithinDuration(t, time.Now().Add(-24*time.Hour), all.ReadUpTo, time.Hour)

	require.Len(t, all.ByAgent, 1)
	assert.Equal(t, all.Total, all.ByAgent[0].Totals)
	require.Len(t, all.ByProject, 1)
	assert.Equal(t, facts.Name, all.ByProject[0].Repository.Name)
	require.Len(t, all.ByModel, 1)
	assert.Equal(t, tokens, all.ByModel[0].Tokens)
	assert.Equal(t, spent, all.ByModel[0].Spent)
	assert.WithinDuration(t, page.Sessions[len(page.Sessions)-1].StartedAt, all.ByModel[0].FirstSeen, time.Minute)
	var days Totals
	for i := range all.ByDay {
		part := &all.ByDay[i]
		assert.Equal(t, part.Day, startOfDay(part.Day))
		days.Tokens, days.Active, days.Spent = days.Tokens.Add(part.Tokens), days.Active+part.Active, days.Spent.Add(part.Spent)
	}
	assert.Equal(t, Totals{Tokens: tokens, Active: active, Spent: spent}, days)
}

func TestSummarize_Period(t *testing.T) {
	ctx := context.Background()
	db, facts := openFacts(t)
	// The sessions are two days apart, and the last one is a day old. The ends of the weeks are
	// not at the time of a session.
	noon := time.Now().Add(-12 * time.Hour)
	filter := &coding.Filter{Projects: []string{projectID(t, db, facts.Name)}, From: noon.Add(-10 * 24 * time.Hour), To: noon}
	recent, err := Summarize(ctx, db, filter)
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
		assert.Equal(t, week, w.To.Sub(w.From))
		if i > 0 {
			assert.Equal(t, recent.Weeks[i-1].To, w.From)
		}
	}
	assert.Equal(t, 14, sum, "28 days, whatever the period is")

	filter.From = time.Now().Add(-365 * 24 * time.Hour)
	year, err := Summarize(ctx, db, filter)
	require.NoError(t, err)
	assert.Nil(t, year.Previous, "nothing is that old")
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
