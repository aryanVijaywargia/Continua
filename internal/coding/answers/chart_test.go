package answers

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
)

func zoneOf(t *testing.T, name string) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation(name)
	require.NoError(t, err)
	return zone
}

func TestSlotsOf(t *testing.T) {
	berlin, india := zoneOf(t, "Europe/Berlin"), zoneOf(t, "Asia/Kolkata")
	const minute = "2006-01-02 15:04"
	for name, tc := range map[string]struct {
		zone     *time.Location
		step     Step
		from, to string
		want     []string
	}{
		"days":                       {berlin, Daily, "2026-12-20 13:00", "2026-12-22 09:30", []string{"2026-12-20 13:00", "2026-12-21 00:00", "2026-12-22 00:00"}},
		"an end at midnight":         {berlin, Daily, "2026-12-20 00:00", "2026-12-22 00:00", []string{"2026-12-20 00:00", "2026-12-21 00:00"}},
		"hours of India":             {india, Hourly, "2026-12-22 00:00", "2026-12-22 02:10", []string{"2026-12-22 00:00", "2026-12-22 01:00", "2026-12-22 02:00"}},
		"weeks end with the end":     {berlin, Weekly, "2026-12-01 00:00", "2026-12-22 09:30", []string{"2026-12-01 00:00", "2026-12-02 00:00", "2026-12-09 00:00", "2026-12-16 00:00"}},
		"weeks until midnight":       {berlin, Weekly, "2026-12-08 00:00", "2026-12-22 00:00", []string{"2026-12-08 00:00", "2026-12-15 00:00"}},
		"a week over a clock change": {berlin, Weekly, "2026-10-20 00:00", "2026-11-03 00:00", []string{"2026-10-20 00:00", "2026-10-27 00:00"}},
	} {
		from, err := time.ParseInLocation(minute, tc.from, tc.zone)
		require.NoError(t, err)
		to, err := time.ParseInLocation(minute, tc.to, tc.zone)
		require.NoError(t, err)
		slots, err := slotsOf(&ChartQuery{Filter: coding.Filter{From: from.UTC(), To: to.UTC()}, Step: tc.step, Zone: tc.zone}, nil, to)
		require.NoError(t, err)
		got := make([]string, len(slots))
		for i, slot := range slots {
			got[i] = slot.From.Format(minute)
			if i > 0 {
				assert.Equal(t, slots[i-1].To, slot.From, name)
			}
		}
		assert.Equal(t, tc.want, got, name)
		assert.True(t, slots[len(slots)-1].To.Equal(to), name)
	}

	// The clock is put back at 3:00, so that day has 25 hours, and each is a slot.
	day := time.Date(2026, 10, 25, 0, 0, 0, 0, berlin)
	hours, err := slotsOf(&ChartQuery{Filter: coding.Filter{From: day, To: day.AddDate(0, 0, 1)}, Step: Hourly, Zone: berlin}, nil, day)
	require.NoError(t, err)
	assert.Len(t, hours, 25)

	_, err = slotsOf(&ChartQuery{Filter: coding.Filter{From: time.Unix(0, 0)}, Step: Hourly, Zone: berlin}, nil, time.Now())
	require.ErrorIs(t, err, ErrTooManySlots)
	_, err = slotsOf(&ChartQuery{Filter: coding.Filter{From: time.Time{}.Add(time.Hour)}, Step: Weekly, Zone: berlin}, nil, time.Now())
	require.ErrorIs(t, err, ErrTooManySlots)

	for _, step := range []Step{Hourly, Daily, Weekly} {
		none, err := slotsOf(&ChartQuery{Filter: coding.Filter{From: day, To: day.Add(-time.Hour)}, Step: step, Zone: berlin}, nil, day)
		require.NoError(t, err)
		assert.Empty(t, none, "%s: a period that ends before it starts", step)
		long, err := slotsOf(&ChartQuery{Step: step, Zone: berlin}, []coding.Quarter{{At: time.Unix(0, 0)}, {At: day}}, day)
		require.NoError(t, err)
		assert.InDelta(t, maxSlots, len(long), 1, "%s: a wrong clock", step)
	}

	now := time.Date(2026, 12, 22, 9, 30, 0, 0, berlin)
	open, err := slotsOf(&ChartQuery{Step: Daily, Zone: berlin}, []coding.Quarter{{At: now.AddDate(0, 0, -1)}}, now)
	require.NoError(t, err)
	require.Len(t, open, 2, "from the first session to the end of today")
	assert.Equal(t, time.Date(2026, 12, 23, 0, 0, 0, 0, berlin), open[1].To)
}

// The chart shows the numbers of the overview.
func TestDraw(t *testing.T) {
	ctx := context.Background()
	db, facts := openFacts(t)
	filter := coding.Filter{Projects: []string{projectID(t, db, facts.Name)}}
	all, err := Summarize(ctx, db, nil, &filter)
	require.NoError(t, err)
	total := Point{Count: coding.Count{Sessions: all.Total.Sessions, WithProblems: all.Total.WithProblems}, Tokens: sumOf(all.Total.Tokens), Spent: all.Total.Spent}

	for _, step := range []Step{Daily, Weekly} {
		for _, split := range []Split{"", ByProject, ByModel, ByAgent, ByProblem} {
			chart, err := Draw(ctx, db, &ChartQuery{Filter: filter, Step: step, Split: split, Zone: time.Local})
			require.NoError(t, err)
			require.Len(t, chart.Points, len(chart.Slots))
			var tokens int64
			var spent coding.Spent
			for _, point := range chart.Points {
				tokens, spent = tokens+point.Tokens, spent.Add(point.Spent)
			}
			assert.Equal(t, []any{total.Tokens, total.Spent}, []any{tokens, spent}, "%s %s", step, split)
			assert.Equal(t, all.ByModel[0].FirstSeen, chart.NewModels[0].FirstAt)

			switch split {
			case "":
				assert.Empty(t, chart.Series)
			case ByProblem:
				require.Len(t, chart.Series, len(all.Problems))
				for i, series := range chart.Series {
					assert.Equal(t, all.Problems[i].Kind, series.Problem)
					assert.Equal(t, all.Problems[i].Sessions, series.Total.Sessions)
				}
				for slot, point := range chart.Points {
					sum := 0
					for i := range chart.Series {
						sum += chart.Series[i].Stacked[slot].Sessions
					}
					assert.Equal(t, point.WithProblems, sum, "each session with a problem is in one bar")
				}
			default:
				require.Len(t, chart.Series, 1, split)
				series := &chart.Series[0]
				assert.Equal(t, total, series.Total, split)
				for slot := range chart.Points {
					assert.Equal(t, chart.Points[slot].Count, series.Stacked[slot], "%s %s", step, split)
				}
			}
		}
	}

	old, err := Draw(ctx, db, &ChartQuery{Filter: coding.Filter{From: all.ByModel[0].FirstSeen.AddDate(0, 0, -9), To: all.ByModel[0].FirstSeen.AddDate(0, 0, -1)}, Step: Daily, Zone: time.Local})
	require.NoError(t, err)
	assert.Empty(t, old.NewModels, "it came later")

	none, err := Draw(ctx, db, &ChartQuery{Filter: coding.Filter{Projects: []string{"gone"}}, Step: Daily, Zone: time.Local})
	require.NoError(t, err)
	assert.Equal(t, &Chart{}, none)
	filter.Projects, filter.From = []string{"gone"}, time.Now().AddDate(0, 0, -13)
	empty, err := Draw(ctx, db, &ChartQuery{Filter: filter, Step: Daily, Split: ByProject, Zone: time.Local})
	require.NoError(t, err)
	assert.Len(t, empty.Points, 14, "a slot stays when nothing happened in it")
}

func sumOf(tokens agentlog.Tokens) int64 {
	return tokens.Input + tokens.CacheWrite + tokens.CacheRead + tokens.Output
}

func TestChart_Models(t *testing.T) {
	day := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	chart := &Chart{Slots: []ChartSlot{{day, day.AddDate(0, 0, 1)}, {day.AddDate(0, 0, 1), day.AddDate(0, 0, 2)}}}
	db, _ := openFacts(t)
	page, err := db.Sessions(context.Background(), &coding.SessionQuery{Limit: 100})
	require.NoError(t, err)
	quiet := slices.DeleteFunc(page.Sessions, func(s coding.Session) bool { return s.HasProblem() })
	one, two := &quiet[0], &quiet[1]
	quarter := func(s *coding.Session, hours int, model string, output int64) coding.Quarter {
		return coding.Quarter{Session: s, At: day.Add(time.Duration(hours) * time.Hour), Model: model, Tokens: agentlog.Tokens{Input: 1000, Output: output}}
	}
	chart.add(ByModel, []coding.Quarter{
		quarter(one, -1, "large", 500), quarter(one, 1, "large", 5), quarter(one, 2, "small", 6), quarter(one, 3, "large", 5), quarter(one, 30, "small", 1),
		{Session: two, At: day.Add(time.Hour)}, quarter(two, 5, "small", 9), quarter(two, 60, "small", 9),
	})
	assert.Equal(t, []coding.Count{{Sessions: 2}, {Sessions: 1}}, []coding.Count{chart.Points[0].Count, chart.Points[1].Count})
	require.Len(t, chart.Series, 2)
	small, large := chart.Series[0], chart.Series[1]
	assert.Equal(t, []string{"small", "large"}, []string{small.Model, large.Model})
	assert.Equal(t, 2, small.Points[0].Sessions, "both sessions used it")
	assert.Equal(t, []coding.Count{{Sessions: 1}, {Sessions: 1}}, small.Stacked)
	assert.Equal(t, []coding.Count{{Sessions: 1}, {}}, large.Stacked, "it wrote more in the first session")
	assert.Equal(t, Point{Count: coding.Count{Sessions: 1}, Tokens: 2010}, large.Total)
	assert.Equal(t, Point{Count: coding.Count{Sessions: 2}, Tokens: 3016}, small.Total, "what is outside the slots is left out")
	assert.Zero(t, chart.Unpriced)

	chart = &Chart{Slots: chart.Slots}
	unpriced := quarter(one, 1, "large", 5)
	unpriced.Spent.Unpriced = 2
	main, folder := *one, *two
	main.Repository, folder.Repository = coding.Repository{ID: "p", Name: "shop"}, coding.Repository{ID: "p", Name: "shop-fix"}
	unpriced.Session = &main
	chart.add(ByProject, []coding.Quarter{unpriced, quarter(&folder, 2, "large", 5)})
	assert.Equal(t, int64(2), chart.Unpriced)
	require.Len(t, chart.Series, 1, "one project whose folders have other names")
	assert.Equal(t, coding.Count{Sessions: 2}, chart.Series[0].Stacked[0])
}

func TestHoursOfWeek(t *testing.T) {
	ctx := context.Background()
	db, facts := openFacts(t)
	filter := &coding.Filter{Projects: []string{projectID(t, db, facts.Name)}}
	page, err := db.Sessions(ctx, &coding.SessionQuery{Filter: *filter, Limit: 100})
	require.NoError(t, err)
	for _, name := range []string{"UTC", "Asia/Kolkata", "America/New_York"} {
		zone := zoneOf(t, name)
		hours, err := HoursOfWeek(ctx, db, filter, zone)
		require.NoError(t, err)
		sum := coding.Count{}
		for day := range hours {
			for _, count := range hours[day] {
				sum.Sessions += count.Sessions
				sum.WithProblems += count.WithProblems
			}
		}
		assert.GreaterOrEqual(t, sum.Sessions, facts.Sessions)
		assert.NotZero(t, sum.WithProblems)
		for i := range page.Sessions {
			at := page.Sessions[i].StartedAt.In(zone)
			day := int(at.Weekday()) - 1
			if day < 0 {
				day = 6
			}
			assert.NotZero(t, hours[day][at.Hour()].Sessions, "%s in %s", at, name)
		}
	}
}
