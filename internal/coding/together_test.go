package coding

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	codingsqlite "github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

func TestCloseTogether(t *testing.T) {
	all := oneADay(60, "shop", "other", "busy", "busy", "busy")
	for i, s := range all { // The busy project has three on each day.
		s.StartedAt = s.StartedAt.Add(time.Duration(i%5) * time.Hour)
		s.LastActivity = s.StartedAt
	}
	sessions := map[agentlog.Agent][]*Session{agentlog.ClaudeCode: all}
	for name, tt := range map[string]struct {
		changes []*Change
		want    [][]int
	}{
		"far apart":                     {[]*Change{changeOn(10, 10, "shop"), changeOn(20, 20, "shop")}, nil},
		"nine sessions apart":           {[]*Change{changeOn(10, 10, "busy"), changeOn(13, 13, "busy")}, [][]int{{0, 1}}},
		"twelve sessions apart":         {[]*Change{changeOn(10, 10, "busy"), changeOn(14, 14, "busy")}, nil},
		"close, but more than a week":   {[]*Change{changeOn(10, 10, "shop"), changeOn(18, 18, "shop")}, nil},
		"in all projects":               {[]*Change{changeOn(10, 10), changeOn(15, 15)}, nil},
		"one after another":             {[]*Change{changeOn(10, 10, "busy"), changeOn(16, 16, "busy"), changeOn(13, 13, "busy")}, [][]int{{0, 2, 1}}},
		"in two projects":               {[]*Change{changeOn(10, 10, "shop"), changeOn(10, 10, "other")}, nil},
		"joined by one for all of them": {[]*Change{changeOn(10, 10, "shop"), changeOn(10, 10, "other"), changeOn(11, 11)}, [][]int{{0, 1, 2}}},
		"a week each":                   {[]*Change{changeOn(10, 10, "shop"), changeOn(14, 14, "shop"), changeOn(17, 17, "shop"), changeOn(18, 18, "shop"), changeOn(25, 25, "shop"), changeOn(26, 26, "shop")}, [][]int{{0, 1, 2}, {3, 4}}},
		"one goes on after the week":    {[]*Change{changeOn(20, 20, "shop"), changeOn(24, 29, "shop"), changeOn(26, 26, "shop")}, [][]int{{0, 2}}},
		"two groups":                    {[]*Change{changeOn(10, 10, "shop"), changeOn(11, 11, "shop"), changeOn(40, 40, "shop"), changeOn(41, 41, "shop")}, [][]int{{0, 1}, {2, 3}}},
		"one while the other went on":   {[]*Change{changeOn(10, 15, "shop"), changeOn(12, 12, "shop")}, [][]int{{1, 0}}},
	} {
		number := map[*Change]int{}
		for i, c := range tt.changes {
			number[c], c.ID = i, fmt.Sprint(i)
		}
		var got [][]int
		for _, group := range closeTogether(tt.changes, sessions) {
			var numbers []int
			for _, c := range group {
				numbers = append(numbers, number[c])
			}
			got = append(got, numbers)
		}
		assert.Equal(t, tt.want, got, name)
	}
}

// Three things change, and then nothing else goes wrong. They are one entry when they took less than a week. Else
// the last one begins another, and both are too close to each other for an answer.
func TestChanges_Together(t *testing.T) {
	for name, tt := range map[string]struct {
		last    int
		want    []int // How many changes each entry has, the last one first.
		trend   Trend
		crowded bool
	}{
		"in three days": {31, []int{3}, TrendLower, false},
		"in ten days":   {38, []int{0, 2}, TrendUnknown, true},
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			storeAll(t, db, daily(75, 70, func(i int, h *history) {
				h.answer(1).lists(agentlog.Skill, "tides")
				for name, from := range map[string]int{"forms": 29, "maps": (29 + tt.last) / 2, "boats": tt.last} {
					if i >= from {
						h.lists(agentlog.Skill, name)
					}
				}
				if i < 29 && i%3 > 0 {
					for range 3 {
						h.sh("make preview", "", agentlog.Denied)
					}
				}
			})...)
			changes := changesOf(t, db, &Filter{})
			got := make([]int, len(changes))
			for i, c := range changes {
				got[i] = len(c.Together)
				assert.Equal(t, tt.trend, c.Problems.Trend)
				assert.Equal(t, tt.crowded, c.Crowded)
				assert.Equal(t, "shop", c.Repository.Name)
			}
			require.Equal(t, tt.want, got)
			first := changes[len(changes)-1]
			assert.Equal(t, ChangeSeveral, first.Kind)
			assert.Equal(t, []Changed{{"skill", "forms"}}, first.Together[0].Names, "in the order of time")
			if len(changes) == 1 {
				assert.Equal(t, []int{29, 70 - tt.last}, []int{first.Before, first.After}, "what ran between them is on neither side")
				assert.Empty(t, first.Near)
			}
			assert.Empty(t, changesOf(t, db, &Filter{Projects: []string{"none of these"}}))
		})
	}
}

// The user took back what only another project had. A view of the first project ends there too.
func TestAsOne_TakenBackElsewhere(t *testing.T) {
	sessions := oneADay(100, "shop", "other")
	for _, isOutside := range []bool{false, true} {
		forms, mail := changeOn(40, 40), changeOn(41, 41)
		mail.Until, mail.outside = spring(70), isOutside
		c := asOne([]*Change{forms, mail})
		c.compare(sessions, nil, nil, func(*Session) bool { return true }, spring(200))
		assert.Equal(t, spring(70), c.takenBack())
		assert.Equal(t, []int{80, 58}, []int{c.Before, c.After}, "outside: %v", isOutside)
	}
}

// The text of a session between the two is gone, so nobody knows if a third thing changed.
func TestBetween_UnseenDuringChange(t *testing.T) {
	sessions := oneADay(80, "shop")
	c := asOne([]*Change{changeOn(38, 38, "shop"), changeOn(42, 42, "shop")})
	edits := map[agentIn][]window{{agentlog.ClaudeCode, "shop"}: {{spring(40), spring(40)}}}
	c.compare(sessions, nil, edits, func(*Session) bool { return true }, spring(200))
	assert.Equal(t, []bool{true, true}, []bool{c.Crowded, c.Unseen})
	assert.Equal(t, TrendUnknown, c.Problems.Trend)
}

func TestAsOne_KindsInEachView(t *testing.T) {
	gone, added := changeOn(10, 10, "shop"), changeOn(11, 11, "shop", "other")
	gone.Kind, added.Kind, added.outside = ChangeRemoved, ChangeAdded, true
	c := asOne([]*Change{gone, added})
	assert.Equal(t, 1, c.Elsewhere)
	assert.Len(t, c.Together, 1)
	assert.True(t, c.Is(ChangeAdded), "the filter does not change what it is")
	assert.False(t, c.Is(ChangeModel))
}

func TestChanges_PeriodInGroup(t *testing.T) {
	db := openTestDB(t)
	histories := daily(75, 70, func(i int, h *history) {
		h.answer(1).lists(agentlog.Skill, "tides")
		if i >= 34 {
			h.lists(agentlog.Skill, "forms")
		}
		if i >= 37 {
			h.lists(agentlog.Skill, "boats")
		}
	})
	storeAll(t, db, histories...)
	until := func(day int) *Filter { return &Filter{To: histories[0].at.AddDate(0, 0, day)} }
	assert.Len(t, changesOf(t, db, until(36)), 1, "the first came in this time")
	assert.Empty(t, changesOf(t, db, until(33)))
}

// More and more goes wrong for 40 days, and in the middle of it changes come for six and a half. What grew
// meanwhile must not look like a jump.
func TestTogether_GrowthDuringChange(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 5)) //nolint:gosec // G404: the same numbers each time are the point.
	const runs, perDay = 300, 25
	wrong := 0
	for range runs {
		sessions, had := make([]*Session, 0, 120*perDay), map[string]bool{}
		for i := range 120 * perDay {
			day := float64(i) / perDay
			s := &Session{ID: fmt.Sprint(i), StartedAt: spring(day)}
			s.LastActivity = s.StartedAt.Add(time.Minute)
			sessions, had[s.ID] = append(sessions, s), random.Float64() < 0.1+0.6*min(1, max(0, (day-40)/40))
		}
		c := changeOn(57, 63.5)
		c.since, c.until = c.From.Add(-comparedFor), c.At.Add(comparedFor)
		problems := sharesIn(c.count(sessions, c.whole), func(*Session) bool { return true }, func(s *Session) bool { return had[s.ID] }, ofOther)
		wrong += int(flag(problems.Trend == TrendLower || problems.Trend == TrendHigher))
	}
	assert.LessOrEqual(t, wrong, runs/25)
}

// A session that began long before a change and ran on is not one of those during it.
func TestSides_LongSession(t *testing.T) {
	c := changeOn(10, 12, "shop")
	c.since, c.until = spring(0), spring(20)
	long, inside := &Session{StartedAt: spring(5), LastActivity: spring(15)}, &Session{StartedAt: spring(11), LastActivity: spring(11)}
	long.Repository.ID, inside.Repository.ID = "shop", "shop"
	before, during, after := c.sides([]*Session{long, inside}, c.whole)
	assert.Empty(t, before)
	assert.Equal(t, []*Session{inside}, during)
	assert.Empty(t, after)
}

// In these histories nothing helped or harmed: the problems come by chance, grow, or go up and down by
// themselves. Five changes come within six days, and for a month before something changes nearly each day. No
// group of them must be a new way to a wrong answer, also where a week ended it.
func TestTogether_NoFalseAnswers(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 9)) //nolint:gosec // G404: the same numbers each time are the point.
	failed := int64(1)
	hasText := func(*Session) bool { return true }
	for name, share := range map[string]func(day int, walk float64) float64{
		"by chance":   func(int, float64) float64 { return 0.35 },
		"growing":     func(day int, _ float64) float64 { return 0.1 + 0.6*float64(day)/120 },
		"up and down": func(_ int, walk float64) float64 { return 1 / (1 + math.Exp(0.6-walk)) },
	} {
		wrong, judged, crowded := 0, 0, 0
		for range 300 {
			sessions, walk := make([]*Session, 0, 500), 0.0
			for day := range 120 {
				walk += 0.1 * random.NormFloat64()
				for i := range 1 + random.IntN(4) {
					s := &Session{ID: fmt.Sprint(day, " ", i), StartedAt: spring(float64(day) + float64(i)/20), row: &codingsqlite.Session{}}
					s.LastActivity = s.StartedAt.Add(time.Minute)
					if random.Float64() < share(day, walk) {
						s.row.FailedCheckSource = &failed
					}
					sessions = append(sessions, s)
				}
			}
			var changes []*Change
			add := func(day float64) {
				c := changeOn(day, day)
				c.ID = fmt.Sprint(len(changes))
				changes = append(changes, c)
			}
			for day := range 30 {
				add(10 + float64(day) + random.Float64())
			}
			for range 5 {
				add(67 + 6*random.Float64())
			}
			for _, group := range closeTogether(changes, map[agentlog.Agent][]*Session{agentlog.ClaudeCode: sessions}) {
				c := asOne(group)
				require.LessOrEqual(t, c.At.Sub(c.From), togetherFor)
				c.compare(sessions, slices.DeleteFunc(slices.Clone(changes), func(c *Change) bool { return slices.Contains(group, c) }), nil, hasText, spring(200))
				if c.Crowded {
					crowded++
				} else if min(c.Before, c.After) >= comparedSessions {
					judged++
				}
				wrong += int(flag(c.Problems.Trend == TrendLower || c.Problems.Trend == TrendHigher))
			}
		}
		require.Greater(t, judged, 300, name)
		require.Greater(t, crowded, 600, "%s: the weeks of the month are too close to each other", name)
		assert.LessOrEqual(t, wrong, judged/50, name)
	}
}
