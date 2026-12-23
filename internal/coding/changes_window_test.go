package coding

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	codingsqlite "github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// spring is a time with no change of the clock.
func spring(day float64) time.Time {
	return time.Date(2026, 5, 1, 12, 0, 0, 0, time.Local).Add(time.Duration(day * 24 * float64(time.Hour)))
}

// oneADay has one session of an hour in each project on each of so many days.
func oneADay(days int, projects ...string) (sessions []*Session) {
	for i := range days {
		for _, project := range projects {
			at := spring(float64(i))
			sessions = append(sessions, &Session{
				ID: fmt.Sprint(project, i), Agent: agentlog.ClaudeCode, Repository: Repository{ID: project}, StartedAt: at, LastActivity: at.Add(time.Hour), row: &codingsqlite.Session{},
			})
		}
	}
	return sessions
}

func changeOn(from, at float64, projects ...string) *Change {
	c := &Change{Agent: agentlog.ClaudeCode, From: spring(from).Add(-time.Minute), At: spring(at).Add(-time.Minute)}
	if len(projects) > 0 {
		c.projects = map[string]bool{}
	}
	for _, project := range projects {
		c.projects[project] = true
	}
	return c
}

func TestChange_Windows(t *testing.T) {
	all := func(*Session) bool { return true }
	undone := changeOn(-100, -100)
	undone.Until = spring(30.5)
	both := oneADay(50, "shop", "other")
	long := oneADay(50, "shop")
	long[44].LastActivity = spring(45.5)
	type answer struct {
		before, after         int
		open, crowded, unseen bool
	}
	for name, tt := range map[string]struct {
		change   *Change
		sessions []*Session
		others   []*Change
		unseen   []window
		now      float64
		want     answer
	}{
		"alone":                        {want: answer{before: 30, after: 20, open: true}},
		"after 60 days":                {now: 95, want: answer{before: 30, after: 20}},
		"too early":                    {sessions: oneADay(33, "shop"), now: 33, want: answer{before: 30, after: 3, open: true}},
		"at the same time":             {others: []*Change{changeOn(30, 30)}, want: answer{before: 30, after: 20, crowded: true}},
		"at the same time elsewhere":   {others: []*Change{changeOn(30, 30, "other")}, want: answer{before: 30, after: 20, open: true}},
		"while it went on":             {change: changeOn(30, 31), others: []*Change{changeOn(30.5, 30.5)}, want: answer{before: 30, after: 19, crowded: true}},
		"taken back while it went on":  {change: changeOn(30, 31), others: []*Change{undone}, want: answer{before: 30, after: 19, crowded: true}},
		"another one later":            {others: []*Change{changeOn(45, 45)}, want: answer{before: 30, after: 15}},
		"one that ran until then":      {sessions: long, others: []*Change{changeOn(45, 45)}, want: answer{before: 30, after: 14}},
		"soon, with few sessions":      {sessions: oneADay(38, "shop"), others: []*Change{changeOn(33, 33)}, now: 38, want: answer{before: 30, after: 8, crowded: true}},
		"nobody worked after another":  {sessions: oneADay(33, "shop"), others: []*Change{changeOn(33, 33)}, want: answer{before: 30, after: 3}},
		"60 sessions are enough":       {sessions: oneADay(50, "a", "b", "c"), want: answer{before: 90, after: 60}},
		"a moment before":              {sessions: oneADay(33, "shop"), others: []*Change{changeOn(27, 27)}, now: 33, want: answer{before: 30, after: 3, crowded: true}},
		"soon in one of the projects":  {sessions: both, others: []*Change{changeOn(33, 33, "other")}, want: answer{before: 60, after: 23, open: true}},
		"later in both":                {sessions: both, others: []*Change{changeOn(33, 33, "other"), changeOn(45, 45, "shop")}, want: answer{before: 60, after: 18}},
		"an unseen edit a moment ago":  {unseen: []window{{spring(26), spring(28.5)}}, want: answer{before: 30, after: 20, crowded: true, unseen: true}},
		"an unseen edit soon":          {unseen: []window{{spring(32), spring(32)}}, want: answer{before: 30, after: 20, crowded: true, unseen: true}},
		"an unseen edit long before":   {unseen: []window{{spring(4), spring(4.5)}}, want: answer{before: 25, after: 20, open: true}},
		"an unseen edit and a change":  {others: []*Change{changeOn(33, 33)}, unseen: []window{{spring(28), spring(28)}}, want: answer{before: 30, after: 20, crowded: true}},
		"an unseen edit goes on by it": {unseen: []window{{spring(5), spring(40)}}, want: answer{before: 30, after: 20, crowded: true, unseen: true}},
	} {
		t.Run(name, func(t *testing.T) {
			c, now := tt.change, 50.0
			if c == nil {
				c = changeOn(30, 30)
			}
			if tt.now > 0 {
				now = tt.now
			}
			if tt.sessions == nil {
				tt.sessions = oneADay(50, "shop")
			}
			c.compare(tt.sessions, append(tt.others, c), map[agentIn][]window{{agentlog.ClaudeCode, "shop"}: tt.unseen}, all, spring(now))
			assert.Equal(t, tt.want, answer{c.Before, c.After, c.Open, c.Crowded, c.Unseen})
		})
	}
}

// The problem of a suggestion counts in all sessions, and the other numbers only up to the next change.
func TestChange_SuggestionBesideAnother(t *testing.T) {
	all, sessions := func(*Session) bool { return true }, oneADay(50, "shop")
	could := map[string]bool{}
	for _, s := range sessions {
		could[s.ID] = true
	}
	c := changeOn(30, 30)
	c.Answered = []Answered{{Habit: &Habit{measured: &measured{could: could}}}}
	c.compare(sessions, []*Change{c, changeOn(45, 45)}, nil, all, spring(50))
	assert.Equal(t, []int{30, 20, 30, 15}, []int{c.Answered[0].SessionsBefore, c.Answered[0].SessionsAfter, c.Problems.SessionsBefore, c.Problems.SessionsAfter})
	assert.True(t, c.Open)
	assert.Equal(t, spring(49), c.until)
	c.compare(sessions, []*Change{c, changeOn(33, 33)}, nil, all, spring(50))
	assert.Equal(t, []bool{true, true}, []bool{c.Crowded, c.Open}, "its own problem can still get an answer")
}

// What lies nearest counts, but not a project of which only one side is near.
func TestNearest(t *testing.T) {
	type part struct{ project, sessions int }
	at := spring(30)
	countOf := func(perDay int, before, after []part) (inBefore, inAfter map[int]int) {
		projects := []*inProject{{}, {}}
		step := 24 * time.Hour / time.Duration(perDay)
		i := 0
		for _, p := range before { // From the change on into the past.
			for range p.sessions {
				i++
				projects[p.project].before = append(projects[p.project].before, &Session{StartedAt: at.Add(-time.Duration(i) * step)})
			}
		}
		i = 0
		for _, p := range after {
			for range p.sessions {
				projects[p.project].after = append(projects[p.project].after, &Session{StartedAt: at.Add(time.Duration(i) * step)})
				i++
			}
		}
		inBefore, inAfter = map[int]int{}, map[int]int{}
		var last time.Time
		for _, s := range nearest(projects, func(*Session) (float64, bool) { return 1, true }) {
			assert.False(t, s.at.Before(last), "in their order")
			last = s.at
			if s.after {
				inAfter[s.project]++
			} else {
				inBefore[s.project]++
			}
		}
		return inBefore, inAfter
	}
	for name, tt := range map[string]struct {
		perDay                int
		before, after         []part
		wantBefore, wantAfter map[int]int
	}{
		"few":                       {2, []part{{0, 12}}, []part{{0, 9}}, map[int]int{0: 12}, map[int]int{0: 9}},
		"many":                      {2, []part{{0, 90}}, []part{{0, 90}}, map[int]int{0: 60}, map[int]int{0: 60}},
		"many on one day":           {24, []part{{0, 500}}, []part{{0, 500}}, map[int]int{0: 228}, map[int]int{0: 228}},
		"another one long ago":      {2, []part{{0, 60}, {1, 12}}, []part{{0, 8}, {1, 52}, {0, 60}}, map[int]int{0: 60}, map[int]int{0: 60}},
		"each first on one side":    {2, []part{{0, 60}, {1, 12}}, []part{{1, 60}, {0, 60}}, map[int]int{0: 60}, map[int]int{0: 60}},
		"two projects on each side": {2, []part{{0, 20}, {1, 20}}, []part{{1, 20}, {0, 20}}, map[int]int{0: 20, 1: 20}, map[int]int{0: 20, 1: 20}},
		"nothing in common":         {2, []part{{0, 20}}, []part{{1, 20}}, map[int]int{}, map[int]int{1: 20}},
	} {
		t.Run(name, func(t *testing.T) {
			before, after := countOf(tt.perDay, tt.before, tt.after)
			if name == "many on one day" { // Where the days begin depends on the hour of the change.
				assert.InDelta(t, 228, before[0], 12)
				assert.InDelta(t, 228, after[0], 12)
				return
			}
			assert.Equal(t, tt.wantBefore, before)
			assert.Equal(t, tt.wantAfter, after)
		})
	}
	full := Compared{SessionsAfter: 60}
	samples := make([]sample, 60)
	for i := range samples {
		samples[i] = sample{at: spring(float64(i / 7)), after: true}
	}
	full.setEnds(samples)
	assert.False(t, full.isFull, "nine days")
	samples[59].at = spring(9)
	full.setEnds(samples)
	assert.True(t, full.isFull)
}

func TestRanked(t *testing.T) {
	ranks := ranked([]sample{{value: 1}, {value: 100}, {value: 1}, {value: 7, project: 1}, {value: 3}})
	assert.Equal(t, []sample{{value: -2}, {value: 3}, {value: -2}, {project: 1}, {value: 1}}, ranks)

	// One huge session hides nothing.
	project, sessions := &inProject{}, oneADay(60, "shop")
	project.before, project.after = sessions[:30], sessions[30:]
	value := map[*Session]float64{}
	for i, s := range sessions {
		value[s] = float64(100 + i%5 + 50*int(flag(i >= 30)))
	}
	value[sessions[40]] = 1e9
	assert.Equal(t, TrendHigher, valuesIn([]*inProject{project}, func(s *Session) (float64, bool) { return value[s], true }).Trend)
}

// That a skill is new in the lists is no change besides the one of the agent that wrote it.
func TestChanges_SkillOfAnAgent(t *testing.T) {
	for file, writes := range map[string]int{"/home/dev/shop/.claude/skills/boats/SKILL.md": 24, "/home/dev/.claude/skills/boats/SKILL.md": 25, "later": 33} {
		db := openTestDB(t)
		storeAll(t, db, daily(56, 50, func(i int, h *history) {
			h.answer(1).lists(agentlog.Skill, "tides")
			if i >= 25 {
				h.lists(agentlog.Skill, "boats")
			}
			if i == writes {
				if file == "later" {
					file = "/home/dev/shop/.claude/skills/boats/SKILL.md"
				}
				h.edits(file)
			}
		})...)
		changes := singleChanges(t, db, &Filter{})
		if writes == 33 {
			assert.Len(t, changes, 2, "a skill from elsewhere that an agent changed later")
			continue
		}
		require.Len(t, changes, 1)
		assert.Equal(t, ChangeInstructions, changes[0].Kind)
		assert.False(t, changes[0].Crowded)
	}
}

// What an agent changed in the instructions does not become a change that never was when its text goes.
func TestChanges_EditsWithoutText(t *testing.T) {
	for days, want := range map[int][]bool{0: {true, false}, 90: {true, true}} {
		db := openTestDB(t)
		require.NoError(t, db.ChangeSettings(context.Background(), SettingsChange{KeepTextDays: &days}))
		storeAll(t, db, daily(135, 60, func(i int, h *history) {
			h.answer(1).lists(agentlog.Skill, "tides")
			if i == 25 {
				h.edits("/home/dev/shop/CLAUDE.md")
			}
			if i >= 27 {
				h.lists(agentlog.Skill, "forms")
			}
		})...)
		c := singleChanges(t, db, &Filter{})[0]
		assert.Equal(t, []Changed{{"skill", "forms"}}, c.Names)
		assert.Equal(t, want, []bool{c.Crowded, c.Unseen})
	}
}

// A change for all projects counts wherever an agent made it, and in each view.
func TestChanges_ForAllFromElsewhere(t *testing.T) {
	for name, file := range map[string]string{"a file": "/home/dev/.claude/CLAUDE.md", "a skill that nobody lists": "/home/dev/.claude/skills/boats/SKILL.md"} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			run := day(28, "").answer(1).edits(file)
			run.Folder = "/tmp/run"
			storeAll(t, db, append(daily(56, 50, func(i int, h *history) {
				h.answer(1).lists(agentlog.Skill, "tides")
				if i >= 25 {
					h.lists(agentlog.Skill, "forms")
				}
			}), run)...)
			for _, filter := range []*Filter{{}, {Projects: []string{RepositoryIn("/home/dev/shop").ID}}} {
				changes := singleChanges(t, db, filter)
				c := changes[len(changes)-1]
				assert.Equal(t, []Changed{{"skill", "forms"}}, c.Names)
				assert.True(t, c.Crowded)
			}
		})
	}
}

// Skills that went at one moment are one change, also when one was in more projects. No session can tell
// their moments apart then, but one with only one of them can.
func TestChanges_GoneTogether(t *testing.T) {
	names := func(changes []*Change) (all [][]Changed) {
		for _, c := range changes {
			all = append(all, c.Names)
		}
		return all
	}
	for name, tt := range map[string]struct {
		// maps and forms are the days on which each skill goes. Only the other project has forms.
		maps, forms int
		want        [][]Changed
	}{
		"at one moment":             {30, 30, [][]Changed{{{"skill", "forms"}, {"skill", "maps"}}}},
		"with a session that shows": {30, 32, [][]Changed{{{"skill", "forms"}}, {{"skill", "maps"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			storeAll(t, db, daily(56, 50, func(i int, h *history) {
				h.answer(1).lists(agentlog.Skill, "tides")
				if i%2 == 1 {
					h.Folder = "/home/dev/other"
					if i < tt.forms {
						h.lists(agentlog.Skill, "forms")
					}
				}
				if i < tt.maps {
					h.lists(agentlog.Skill, "maps")
				}
			})...)
			changes := singleChanges(t, db, &Filter{})
			require.Equal(t, tt.want, names(changes))
			if len(changes) == 1 {
				assert.Equal(t, []int{30, 20}, []int{changes[0].Before, changes[0].After})
				assert.False(t, changes[0].Crowded)
				assert.Equal(t, ScopeSomeProjects, changes[0].Scope)
			}
			inShop := singleChanges(t, db, &Filter{Projects: []string{RepositoryIn("/home/dev/shop").ID}})
			require.Equal(t, [][]Changed{{{"skill", "maps"}}}, names(inShop), "this project never had the other skill")
			last := changes[len(changes)-1]
			assert.Equal(t, []int{last.Before, last.After}, []int{inShop[0].Before, inShop[0].After}, "the same answer in each view")
			assert.Equal(t, len(last.Names)-1, inShop[0].Elsewhere, "what went only from the other project is a number")
		})
	}
}

// Two projects without a common skill have nothing to do with each other, until a third skill was in both.
func TestChanges_GoneElsewhere(t *testing.T) {
	for name, tt := range map[string]struct {
		both []string
		want [][]Changed
	}{
		"apart":    {nil, [][]Changed{{{"skill", "forms"}}, {{"skill", "maps"}}}},
		"together": {[]string{"notes"}, [][]Changed{{{"skill", "forms"}, {"skill", "maps"}, {"skill", "notes"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			storeAll(t, db, daily(56, 50, func(i int, h *history) {
				h.answer(1).lists(agentlog.Skill, "tides")
				own := "maps"
				if i%2 == 1 {
					h.Folder, own = "/home/dev/other", "forms"
				}
				if i < 30 {
					h.lists(agentlog.Skill, append(tt.both, own)...)
				}
			})...)
			got := make([][]Changed, 0, len(tt.want))
			for _, c := range changesOf(t, db, &Filter{}) {
				got = append(got, c.Names)
				assert.False(t, c.Crowded)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}
