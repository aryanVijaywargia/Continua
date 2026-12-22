package coding

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

const opus = "claude-opus-5-6"

// after lets time go by.
func (h *history) after(pause time.Duration) *history {
	h.at = h.at.Add(pause)
	return h
}

func spendingIn(t *testing.T, db *DB, filter *Filter) (Spending, Spent, agentlog.Tokens) {
	t.Helper()
	activity, err := db.Activity(context.Background(), filter)
	require.NoError(t, err)
	var all Spending
	var spent Spent
	var tokens agentlog.Tokens
	for i := range activity.Slots {
		slot := &activity.Slots[i]
		all, spent, tokens = all.Add(&slot.For), spent.Add(slot.Spent), tokens.Add(slot.Tokens)
	}
	return all, spent, tokens
}

func TestSpending(t *testing.T) {
	db := openTestDB(t)
	h := newHistory("/home/dev/shop", start).prompt("Fix").
		answerOf(opus, agentlog.Tokens{Input: 100, CacheWrite: 19_900, Output: 500}).                   // It begins with 20,000.
		answerOf(opus, agentlog.Tokens{Input: 100, CacheWrite: 2_900, CacheRead: 20_000, Output: 500}). // 3,000 new.
		answerOf(opus, agentlog.Tokens{Input: 100, CacheWrite: 1_900, CacheRead: 23_000, Output: 500}). // 2,000 new, and 3,000 of the conversation.
		after(time.Hour).
		answerOf(opus, agentlog.Tokens{CacheWrite: 26_000, Output: 500}). // 1,000 new, and 25,000 again.
		answerOf("claude-sonnet-5-6", agentlog.Tokens{CacheWrite: 26_000, Output: 500}).
		step(agentlog.Compaction, "auto", 0, nil).
		answerOf("claude-sonnet-5-6", agentlog.Tokens{CacheWrite: 5_000, CacheRead: 18_000, Output: 500}). // A summary is new text.
		answerOf("claude-sonnet-5-6", agentlog.Tokens{CacheWrite: 1_000, CacheRead: 230_000}).
		answerOf("another-model", agentlog.Tokens{Input: 10, CacheRead: 231_000, Output: 1})
	h.step(agentlog.Tool, "Task", time.Minute, func(step *agentlog.Step) { step.SourceID = "call-1" })
	store(t, db, mainFile("a"), &h.Batch)
	source := subagentFile("a")
	source.Subagent = &agentlog.Subagent{ID: "child", Name: "Explore", StartedBy: "call-1"}
	store(t, db, source, &newHistory("/home/dev/shop", start.Add(time.Minute)).answerOf(opus, agentlog.Tokens{Input: 1000, CacheRead: 9000, Output: 10}).Batch)

	all, spent, tokens := spendingIn(t, db, &Filter{})
	assert.Equal(t, int64(20_000+20_000+20_000+18_000+20_000+20_000), all.Setup.Tokens)
	assert.Equal(t, int64(3_000+210_000+211_000), all.History.Tokens)
	assert.Equal(t, int64(25_000+26_000), all.Lost.Tokens)
	assert.Equal(t, int64(3_000+2_000+1_000+5_000+1_000+10), all.Fresh.Tokens)
	assert.Equal(t, int64(6*500+1), all.Output.Tokens)
	assert.Equal(t, int64(10_010), all.Subagents.Tokens)
	assert.Equal(t, int64(231_000+231_011), all.Long.Tokens)
	assert.Equal(t, tokens.Input+tokens.CacheWrite+tokens.CacheRead+tokens.Output, all.All().Tokens, "the parts are all of it")
	assert.Equal(t, spent.Nanos, all.All().Nanos)
	assert.Equal(t, int64(500*20_000*4+500*10_000*2), all.Output.Nanos)
	assert.InDelta(t, 3_000*200+210_000*100, all.History.Nanos, 2, "the model without a price is in no amount")
	assert.InDelta(t, 25_000*5_000+26_000*2_500, all.Lost.Nanos, 2)

	detail, err := db.Session(context.Background(), "a")
	require.NoError(t, err)
	row := detail.Session.row
	assert.Equal(t, []int64{2, 1, 1, 20_000}, []int64{row.LostTimes, row.LostByPause, row.LostByModel, row.SetupTokens})
	assert.Equal(t, int64(8), *row.LongSeq)
}

// What a session has a copy of counts where it came from, and says all the same what came before.
func TestSpending_Inherited(t *testing.T) {
	db := openTestDB(t)
	first := func() *history {
		return newHistory("/home/dev/shop", start).prompt("Fix").answerOf(opus, agentlog.Tokens{CacheWrite: 20_000, Output: 5})
	}
	store(t, db, mainFile("a"), &first().Batch)
	store(t, db, mainFile("b"), &first().prompt("Go on").answerOf(opus, agentlog.Tokens{CacheWrite: 1_000, CacheRead: 20_000, Output: 5}).Batch)
	all, spent, _ := spendingIn(t, db, &Filter{})
	assert.Equal(t, int64(40_000), all.Setup.Tokens)
	assert.Equal(t, int64(1_000), all.Fresh.Tokens)
	assert.Equal(t, spent.Nanos, all.All().Nanos)
}

func TestHabits_Spending(t *testing.T) {
	kinds := []HabitKind{HabitLongSessions, HabitLostCache, HabitLargeSetup}
	found := func(sessions ...*history) map[HabitKind]Habit {
		db := openTestDB(t)
		storeAll(t, db, sessions...)
		habits, err := db.Habits(context.Background(), &Filter{})
		require.NoError(t, err)
		byKind := map[HabitKind]Habit{}
		for i := range habits {
			for _, kind := range kinds {
				if habits[i].Kind == kind {
					byKind[kind] = habits[i]
				}
			}
		}
		return byKind
	}
	small := func(ago int) *history {
		return day(ago, "x").answerOf(opus, agentlog.Tokens{CacheWrite: 20_000, Output: 100})
	}
	long := func(ago int) *history {
		return small(ago).answerOf(opus, agentlog.Tokens{CacheWrite: 1_000, CacheRead: 300_000}).answerOf(opus, agentlog.Tokens{CacheWrite: 1_000, CacheRead: 301_000})
	}
	lost := func(ago int) *history {
		return small(ago).after(time.Hour).answerOf(opus, agentlog.Tokens{CacheWrite: 21_000, Output: 100})
	}
	large := func(ago int) *history {
		return day(ago, "x").answerOf(opus, agentlog.Tokens{CacheWrite: 60_000, Output: 100})
	}

	assert.Empty(t, found(small(9), small(8), small(7), small(6)))
	assert.Empty(t, found(long(9), long(8), small(7)), "two sessions are no habit")

	h := found(small(9), long(8), long(7), long(6))[HabitLongSessions]
	assert.Equal(t, []int{3, 4}, []int{h.Sessions, h.OfSessions})
	assert.Equal(t, StillTrue, h.StillTrue)
	assert.InDelta(t, 0.39, h.Spending.Share(), 0.1)

	// One that was long only for a moment is one of them all the same.
	short := small(5).answerOf(opus, agentlog.Tokens{CacheWrite: 500_000, CacheRead: 20_000}).
		answerOf(opus, agentlog.Tokens{CacheRead: 190_000}).answerOf(opus, agentlog.Tokens{CacheRead: 201_000})
	unpriced := day(4, "x").answerOf("another-model", agentlog.Tokens{CacheWrite: 20_000, CacheRead: 300_000})
	h = found(small(9), long(8), long(7), long(6), short, unpriced)[HabitLongSessions]
	assert.Equal(t, []int{4, 5, 1}, []int{h.Sessions, h.OfSessions, h.Spending.Unpriced})

	h = found(small(9), lost(8), lost(7), lost(6))[HabitLostCache]
	assert.Equal(t, []int{3, 3, 4, 3}, []int{h.Times, h.Sessions, h.OfSessions, h.Spending.ByPause})

	h = found(large(9), large(8), large(7), small(6))[HabitLargeSetup]
	assert.Equal(t, []int{3, 4}, []int{h.Sessions, h.OfSessions})
	assert.Equal(t, int64(60_000), h.Spending.Tokens)
}

// The start of a session is not the prompt, and one that goes on from another does not show it.
func TestSpending_Setup(t *testing.T) {
	db := openTestDB(t)
	long := newHistory("/home/dev/shop", start).prompt(strings.Repeat("a line of a log\n", 12_000)).
		answerOf(opus, agentlog.Tokens{CacheRead: 12_000, CacheWrite: 48_000})
	store(t, db, mainFile("a"), &long.Batch)
	all, _, _ := spendingIn(t, db, &Filter{})
	assert.Equal(t, []int64{12_000, 0, 48_000}, []int64{all.Setup.Tokens, all.History.Tokens, all.Fresh.Tokens})

	db = openTestDB(t)
	source := mainFile("b")
	source.GoesOnFrom = mainFile("a").Key
	fork := newHistory("/home/dev/shop", start).prompt("Go on").answerOf(opus, agentlog.Tokens{CacheRead: 150_000, CacheWrite: 1_000}).
		answerOf(opus, agentlog.Tokens{CacheRead: 151_000, CacheWrite: 500})
	store(t, db, source, &fork.Batch)
	all, _, _ = spendingIn(t, db, &Filter{})
	assert.Equal(t, []int64{0, 301_000, 1_500}, []int64{all.Setup.Tokens, all.History.Tokens, all.Fresh.Tokens})
}

// The cache kept no more than the start, so the conversation was paid again.
func TestSpending_Lost(t *testing.T) {
	const later = 2 * time.Hour
	for name, tt := range map[string]struct {
		goesOn  bool
		prompt  string
		answers []agentlog.Tokens
		pause   time.Duration
		lost    int64
	}{
		"a large start is still there":             {answers: []agentlog.Tokens{{CacheWrite: 60_000}, {CacheRead: 60_000, CacheWrite: 40_000}, {CacheRead: 60_000, CacheWrite: 41_000}}, pause: later, lost: 40_000},
		"old results are taken out":                {answers: []agentlog.Tokens{{CacheWrite: 20_000}, {CacheRead: 20_000, CacheWrite: 180_000}, {CacheRead: 10_000, CacheWrite: 160_000}}, pause: later, lost: 160_000},
		"the same without a pause":                 {answers: []agentlog.Tokens{{CacheWrite: 20_000}, {CacheRead: 20_000, CacheWrite: 180_000}, {CacheRead: 10_000, CacheWrite: 160_000}}},
		"a session goes on later":                  {goesOn: true, answers: []agentlog.Tokens{{CacheWrite: 151_000}}, lost: 151_000},
		"and the user goes back":                   {goesOn: true, answers: []agentlog.Tokens{{CacheRead: 150_000, CacheWrite: 1_000}, {CacheRead: 151_000, CacheWrite: 9_000}, {CacheRead: 60_000, CacheWrite: 90_000}}},
		"the user goes back behind a large prompt": {prompt: strings.Repeat("a line of a log\n", 25_000), answers: []agentlog.Tokens{{CacheRead: 12_000, CacheWrite: 100_000}, {CacheRead: 112_000, CacheWrite: 60_000}, {CacheRead: 80_000, CacheWrite: 90_000}}},
	} {
		db := openTestDB(t)
		source := mainFile("b")
		if tt.goesOn {
			source.GoesOnFrom = mainFile("a").Key
		}
		h := newHistory("/home/dev/shop", start).prompt("Go" + tt.prompt)
		for i, tokens := range tt.answers {
			if i == len(tt.answers)-1 {
				h.after(tt.pause)
			}
			h.answerOf(opus, tokens)
		}
		store(t, db, source, &h.Batch)
		all, spent, _ := spendingIn(t, db, &Filter{})
		assert.Equal(t, tt.lost, all.Lost.Tokens, name)
		assert.Equal(t, spent.Nanos, all.All().Nanos, name)
	}
}

// Text that was changed is new text, and the cache lost nothing.
func TestSpending_NotLost(t *testing.T) {
	for name, last := range map[string]agentlog.Tokens{
		"the user went back":        {CacheRead: 60_000, CacheWrite: 40_000},
		"and wrote more":            {CacheRead: 30_000, CacheWrite: 75_000},
		"it was made shorter":       {CacheRead: 19_000, CacheWrite: 1_000},
		"most of it is still there": {CacheRead: 90_000, CacheWrite: 12_000},
	} {
		db := openTestDB(t)
		h := newHistory("/home/dev/shop", start).prompt("Fix").answerOf(opus, agentlog.Tokens{CacheWrite: 20_000}).
			answerOf(opus, agentlog.Tokens{CacheRead: 20_000, CacheWrite: 80_000}).answerOf(opus, last)
		store(t, db, mainFile("a"), &h.Batch)
		all, _, _ := spendingIn(t, db, &Filter{})
		assert.Zero(t, all.Lost, name)
	}
}
