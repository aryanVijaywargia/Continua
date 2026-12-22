package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
)

// GetCodingActivity handles GET /api/coding/activity.
//
//nolint:gocritic // hugeParam: ServerInterface takes the parameters by value.
func (s *Server) GetCodingActivity(w http.ResponseWriter, r *http.Request, params GetCodingActivityParams) {
	zone, ok := codingZone(w, params.TimeZone)
	if !ok || refusesListFilter(w, r) {
		return
	}
	query := answers.ChartQuery{
		Filter: codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To),
		Step:   answers.Step(valueOf(params.Step)), Split: answers.Split(valueOf(params.Split)), Zone: zone,
	}
	if query.Step == "" {
		query.Step = answers.Daily
	}
	steps := []answers.Step{answers.Hourly, answers.Daily, answers.Weekly}
	splits := []answers.Split{"", answers.ByProject, answers.ByModel, answers.ByAgent, answers.ByProblem}
	if !slices.Contains(steps, query.Step) || !slices.Contains(splits, query.Split) {
		writeError(w, http.StatusBadRequest, "invalid_request", "step is hour, day or week, and split is project, model, agent or problem.")
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		chart, err := answers.Draw(r.Context(), db, &query)
		if err != nil {
			return nil, err
		}
		mapped := CodingActivity{
			Step: CodingActivityStep(query.Step), Split: params.Split, TimeZone: zone.String(), CostIsPartial: chart.Unpriced > 0,
			Values: codingActivityValues(chart.Points), Series: mapAll(chart.Series, codingActivitySeries),
			NewModels: mapAll(chart.NewModels, codingModelUse),
		}
		mapped.Slots = mapAll(chart.Slots, func(slot *answers.ChartSlot) (mapped struct {
			From time.Time `json:"from"`
			To   time.Time `json:"to"`
		}) {
			mapped.From, mapped.To = slot.From, slot.To
			return mapped
		})
		return mapped, nil
	})
}

// GetCodingHours handles GET /api/coding/activity/hours.
func (s *Server) GetCodingHours(w http.ResponseWriter, r *http.Request, params GetCodingHoursParams) {
	zone, ok := codingZone(w, params.TimeZone)
	if !ok || refusesListFilter(w, r) {
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		hours, err := answers.HoursOfWeek(r.Context(), db, &filter, zone)
		if err != nil {
			return nil, err
		}
		mapped := CodingHours{TimeZone: zone.String()}
		for day := range hours {
			sessions, withProblems := codingCounts(hours[day][:])
			mapped.Days = append(mapped.Days, struct {
				Sessions     []int `json:"sessions"`
				Weekday      int   `json:"weekday"`
				WithProblems []int `json:"with_problems"`
			}{sessions, day + 1, withProblems})
		}
		return mapped, nil
	})
}

// codingZone returns the time zone with this name, or that of the server without one.
func codingZone(w http.ResponseWriter, name *string) (*time.Location, bool) {
	if valueOf(name) == "" {
		return time.Local, true
	}
	zone, err := time.LoadLocation(*name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "time_zone needs the name of a time zone, such as Europe/Berlin.")
	}
	return zone, err == nil
}

func codingActivitySeries(series *answers.Series) CodingActivitySeries {
	mapped := CodingActivitySeries{
		Model: present(series.Model), Agent: present(CodingAgentId(series.Agent)), Problem: present(CodingFactKind(series.Problem)),
		Values: codingActivityValues(series.Points),
	}
	if mapped.Model == nil && mapped.Agent == nil && mapped.Problem == nil {
		repository := codingRepository(&series.Repository)
		mapped.Repository = &repository
	}
	mapped.StackedSessions, mapped.StackedWithProblems = codingCounts(series.Stacked)
	mapped.Total.Sessions, mapped.Total.WithProblems = series.Total.Sessions, series.Total.WithProblems
	mapped.Total.Tokens, mapped.Total.EstimatedCostUsd = series.Total.Tokens, series.Total.Spent.Dollars()
	return mapped
}

func codingActivityValues(points []answers.Point) CodingActivityValues {
	return CodingActivityValues{
		Sessions:         mapAll(points, func(point *answers.Point) int { return point.Sessions }),
		WithProblems:     mapAll(points, func(point *answers.Point) int { return point.WithProblems }),
		Tokens:           mapAll(points, func(point *answers.Point) int64 { return point.Tokens }),
		EstimatedCostUsd: mapAll(points, func(point *answers.Point) float64 { return point.Spent.Dollars() }),
	}
}

func codingCounts(counts []coding.Count) (sessions, withProblems []int) {
	return mapAll(counts, func(count *coding.Count) int { return count.Sessions }),
		mapAll(counts, func(count *coding.Count) int { return count.WithProblems })
}

func codingModelUse(use *answers.ModelUse) CodingModelUse {
	return CodingModelUse{Model: use.Model, FirstSeenAt: use.FirstAt}
}
