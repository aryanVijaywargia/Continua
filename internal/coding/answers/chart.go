package answers

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
)

// maxSlots is how many slots a chart has at most.
const maxSlots = 1000

// ErrTooManySlots says that a period is too long for the step of a chart.
var ErrTooManySlots = errors.New("answers: too many slots")

// Step is how long a slot of a chart is.
type Step string

// The steps. A week is seven days, and the last one ends with the last day of the chart.
const (
	Hourly Step = "hour"
	Daily  Step = "day"
	Weekly Step = "week"
)

// Split is what a chart has a series for.
type Split string

// The splits.
const (
	ByProject Split = "project"
	ByModel   Split = "model"
	ByAgent   Split = "agent"
	ByProblem Split = "problem"
)

// ChartQuery picks what a chart shows. Hours and days start as they do in Zone.
type ChartQuery struct {
	coding.Filter
	Step  Step
	Split Split
	Zone  *time.Location
}

// ChartSlot is a time from From on and before To.
type ChartSlot struct{ From, To time.Time }

// Point is what some sessions add up to in a slot. A session with a problem has it in each slot.
type Point struct {
	coding.Count
	Tokens int64
	Spent  coding.Spent
}

// SeriesOf is what a series is about. One field is set.
type SeriesOf struct {
	Repository coding.Repository
	Model      string
	Agent      agentlog.Agent
	Problem    coding.FactKind
}

// Series is the part of one project, model, agent or kind of problem in each slot.
type Series struct {
	SeriesOf
	// Total has each session once.
	Total  Point
	Points []Point
	// Stacked counts each session in at most one series of a slot, so that these add up to the slot.
	Stacked []coding.Count
}

// Chart has the numbers of each slot, and of each series.
type Chart struct {
	Slots  []ChartSlot
	Points []Point
	Series []Series
	// NewModels are those that first answered in these slots, the first one first.
	NewModels []ModelUse
	// Unpriced is how many answers have no price.
	Unpriced int64
}

// Draw answers for the sessions that the query picks. The period of the query counts in quarters
// of an hour. Without an end it goes to the end of today, and without a start it begins with the
// first session, or as early as maxSlots allows.
func Draw(ctx context.Context, db *coding.DB, query *ChartQuery) (*Chart, error) {
	quarters, err := db.Quarters(ctx, &query.Filter)
	if err != nil {
		return nil, err
	}
	chart := &Chart{}
	if chart.Slots, err = slotsOf(query, quarters, time.Now()); err != nil || len(chart.Slots) == 0 {
		return chart, err
	}
	chart.add(query.Split, quarters)
	uses, err := db.FirstUses(ctx, &query.Filter)
	if err != nil {
		return nil, err
	}
	for model, at := range uses {
		if !at.Before(chart.Slots[0].From) && at.Before(chart.Slots[len(chart.Slots)-1].To) {
			chart.NewModels = append(chart.NewModels, ModelUse{model, at})
		}
	}
	sortUses(chart.NewModels)
	return chart, nil
}

func sortUses(uses []ModelUse) {
	slices.SortFunc(uses, func(a, b ModelUse) int { return cmp.Or(a.FirstAt.Compare(b.FirstAt), cmp.Compare(a.Model, b.Model)) })
}

func slotsOf(query *ChartQuery, quarters []coding.Quarter, now time.Time) ([]ChartSlot, error) {
	from, to := query.From, query.To
	if to.IsZero() {
		to = nextDay(now.In(query.Zone))
	}
	if from.IsZero() {
		if len(quarters) == 0 {
			return nil, nil
		}
		// One wrong clock must not make a chart impossible, so an old history loses its start.
		from = later(slices.MinFunc(quarters, func(a, b coding.Quarter) int { return a.At.Compare(b.At) }).At, longestAgo(query.Step, to))
	}
	if !from.Before(to) {
		return nil, nil
	}
	from, to = from.In(query.Zone), to.In(query.Zone)
	var slots []ChartSlot
	if query.Step == Weekly {
		for end := nextDay(to.Add(-1)); end.After(from); {
			if len(slots) == maxSlots {
				return nil, ErrTooManySlots
			}
			year, month, day := end.Date()
			start := midnight(year, month, day-7, query.Zone)
			slots = append(slots, ChartSlot{later(start, from), earlier(end, to)})
			end = start
		}
		slices.Reverse(slots)
		return slots, nil
	}
	next := nextDay
	if query.Step == Hourly {
		next = nextHour
	}
	for from.Before(to) {
		if len(slots) == maxSlots {
			return nil, ErrTooManySlots
		}
		end := earlier(next(from), to)
		slots = append(slots, ChartSlot{from, end})
		from = end
	}
	return slots, nil
}

// longestAgo returns a start that leaves less than maxSlots before the end.
func longestAgo(step Step, to time.Time) time.Time {
	switch step {
	case Hourly:
		return to.Add(-(maxSlots - 1) * time.Hour)
	case Weekly:
		return to.AddDate(0, 0, -7*(maxSlots-1))
	default:
		return to.AddDate(0, 0, -(maxSlots - 1))
	}
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func nextDay(at time.Time) time.Time {
	year, month, day := at.Date()
	return midnight(year, month, day+1, at.Location())
}

// nextHour returns when the next hour starts on the clock. In a zone that is half an hour off, that
// is not a full hour of the epoch.
func nextHour(at time.Time) time.Time {
	return at.Add(time.Hour - time.Duration(at.Minute())*time.Minute - time.Duration(at.Second())*time.Second - time.Duration(at.Nanosecond()))
}

// line adds up points. The quarters come session by session, so the last one is enough to count
// each session once.
type line struct {
	points []Point
	last   []*coding.Session
}

func newLine(slots int) *line { return &line{make([]Point, slots), make([]*coding.Session, slots)} }

func (l *line) add(slot int, q *coding.Quarter) {
	point := &l.points[slot]
	if l.last[slot] != q.Session {
		l.last[slot] = q.Session
		countIn(&point.Count, q.Session)
	}
	point.Tokens += q.Tokens.Input + q.Tokens.CacheWrite + q.Tokens.CacheRead + q.Tokens.Output
	point.Spent = point.Spent.Add(q.Spent)
}

func countIn(count *coding.Count, s *coding.Session) {
	count.Sessions++
	if s.HasProblem() {
		count.WithProblems++
	}
}

// seriesLine has the slots of a series, and all of them as one.
type seriesLine struct {
	slots, total *line
	stacked      []coding.Count
}

func (c *Chart) add(split Split, quarters []coding.Quarter) {
	all, series := newLine(len(c.Slots)), map[SeriesOf]*seriesLine{}
	// The folders of a project can have names of their own when the project has none.
	repositories := map[string]coding.Repository{}
	for len(quarters) > 0 {
		s, end := quarters[0].Session, 1
		for end < len(quarters) && quarters[end].Session == s {
			end++
		}
		if _, ok := repositories[s.Repository.ID]; !ok {
			repositories[s.Repository.ID] = s.Repository
		}
		about := aboutSession(split, s, repositories)
		// What each model wrote in each slot.
		wrote := map[int]map[string]int64{}
		for i := range quarters[:end] {
			q := &quarters[i]
			slot := c.slotAt(q.At)
			if slot < 0 {
				continue
			}
			c.Unpriced += q.Spent.Unpriced
			all.add(slot, q)
			if wrote[slot] == nil {
				wrote[slot] = map[string]int64{}
			}
			if q.Model != "" {
				wrote[slot][q.Model] += q.Tokens.Output
			}
			if split == ByModel && q.Model != "" {
				about = []SeriesOf{{Model: q.Model}}
			} else if split == ByModel {
				about = nil
			}
			for i := range about {
				of := about[i]
				l := series[of]
				if l == nil {
					l = &seriesLine{newLine(len(c.Slots)), newLine(1), make([]coding.Count, len(c.Slots))}
					series[of] = l
				}
				l.slots.add(slot, q)
				l.total.add(0, q)
			}
		}
		for slot, models := range wrote {
			if split == ByModel {
				about = nil
				if len(models) > 0 {
					about = []SeriesOf{{Model: mostOf(models)}}
				}
			}
			if len(about) > 0 {
				countIn(&series[about[0]].stacked[slot], s)
			}
		}
		quarters = quarters[end:]
	}
	c.Points = all.points
	for of, l := range series {
		c.Series = append(c.Series, Series{SeriesOf: of, Total: l.total.points[0], Points: l.slots.points, Stacked: l.stacked})
	}
	slices.SortFunc(c.Series, func(a, b Series) int {
		return cmp.Or(cmp.Compare(b.Total.Sessions, a.Total.Sessions), cmp.Compare(a.Repository.Name, b.Repository.Name),
			cmp.Compare(a.Repository.ID, b.Repository.ID), cmp.Compare(a.Model, b.Model), cmp.Compare(a.Agent, b.Agent), cmp.Compare(a.Problem, b.Problem))
	})
}

// aboutSession returns the series that a session is in, the main one first. For ByModel each
// answer says it.
func aboutSession(split Split, s *coding.Session, repositories map[string]coding.Repository) (about []SeriesOf) {
	switch split {
	case ByProject:
		return []SeriesOf{{Repository: repositories[s.Repository.ID]}}
	case ByAgent:
		return []SeriesOf{{Agent: s.Agent}}
	case ByProblem:
		for _, kind := range coding.ProblemKinds() {
			if s.Times(kind) > 0 {
				about = append(about, SeriesOf{Problem: kind})
			}
		}
	}
	return about
}

func mostOf(models map[string]int64) (most string) {
	for model, tokens := range models {
		if most == "" || tokens > models[most] || tokens == models[most] && model < most {
			most = model
		}
	}
	return most
}

// slotAt returns the slot of a quarter, or -1. The quarter in which the first slot starts is in it.
func (c *Chart) slotAt(at time.Time) int {
	slot := sort.Search(len(c.Slots), func(i int) bool { return at.Before(c.Slots[i].To) })
	if slot == len(c.Slots) || !at.Add(coding.QuarterLength).After(c.Slots[0].From) {
		return -1
	}
	return slot
}

// Hours has the sessions of each hour of the week, Monday first.
type Hours [7][24]coding.Count

// HoursOfWeek counts the sessions that the filter picks in the hours in which they did something. A
// session counts once in an hour, also when it did so in several weeks.
func HoursOfWeek(ctx context.Context, db *coding.DB, filter *coding.Filter, zone *time.Location) (*Hours, error) {
	quarters, err := db.Quarters(ctx, filter)
	if err != nil {
		return nil, err
	}
	hours, last := &Hours{}, [7][24]*coding.Session{}
	for i := range quarters {
		at := quarters[i].At.In(zone)
		day, hour := (int(at.Weekday())+6)%7, at.Hour()
		if last[day][hour] != quarters[i].Session {
			last[day][hour] = quarters[i].Session
			countIn(&hours[day][hour], quarters[i].Session)
		}
	}
	return hours, nil
}
