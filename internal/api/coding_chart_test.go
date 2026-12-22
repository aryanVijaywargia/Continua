package api

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingActivity(t *testing.T) {
	router, section := newCodingRouter(t)
	for _, id := range []string{"s1", "s2", "s3"} {
		storeCodingSession(t, section, id)
	}
	at := time.Now().UTC().Truncate(time.Hour).AddDate(0, 0, -7)
	period := url.Values{
		"from": {at.Add(-time.Hour).Format(time.RFC3339)}, "to": {at.Add(2 * time.Hour).Format(time.RFC3339)},
		"time_zone": {"UTC"}, "step": {"hour"},
	}
	chart := getCoding[CodingActivity](t, router, "/api/coding/activity?"+period.Encode())
	assert.Equal(t, []any{Hour, "UTC", false, 3}, []any{chart.Step, chart.TimeZone, chart.CostIsPartial, len(chart.Slots)})
	assert.True(t, at.Equal(chart.Slots[1].From) && at.Add(time.Hour).Equal(chart.Slots[1].To))
	assert.Equal(t, CodingActivityValues{
		Sessions: []int{0, 3, 0}, WithProblems: []int{0, 3, 0}, Tokens: []int64{0, 21, 0}, EstimatedCostUsd: []float64{0, 0.00042, 0},
	}, chart.Values)
	assert.Nil(t, chart.Split)
	assert.Empty(t, chart.Series)
	require.Len(t, chart.NewModels, 1)
	assert.Equal(t, "claude-opus-5-6", chart.NewModels[0].Model)

	for split, check := range map[string]func(*CodingActivitySeries) bool{
		"project": func(s *CodingActivitySeries) bool { return s.Repository != nil && s.Repository.Name == "shop" },
		"model":   func(s *CodingActivitySeries) bool { return s.Model != nil && *s.Model == "claude-opus-5-6" },
		"agent":   func(s *CodingActivitySeries) bool { return s.Agent != nil && *s.Agent == ClaudeCode },
		"problem": func(s *CodingActivitySeries) bool {
			return s.Problem != nil && *s.Problem == CodingFactKindEndedFailing && s.Repository == nil
		},
	} {
		period.Set("split", split)
		chart := getCoding[CodingActivity](t, router, "/api/coding/activity?"+period.Encode())
		assert.Equal(t, split, string(*chart.Split))
		require.NotEmpty(t, chart.Series, split)
		series := &chart.Series[0]
		assert.True(t, check(series), split)
		assert.Equal(t, chart.Values, series.Values, split)
		assert.Equal(t, []int{0, 3, 0}, series.StackedSessions, split)
		assert.Equal(t, []int{0, 3, 0}, series.StackedWithProblems, split)
		assert.Equal(t, []int{3, 3}, []int{series.Total.Sessions, series.Total.WithProblems}, split)
		assert.Equal(t, int64(21), series.Total.Tokens, split)
	}

	days := getCoding[CodingActivity](t, router, "/api/coding/activity")
	assert.Equal(t, []any{Day, "Local"}, []any{days.Step, days.TimeZone})
	assert.GreaterOrEqual(t, len(days.Slots), 7)

	hours := getCoding[CodingHours](t, router, "/api/coding/activity/hours?time_zone=Asia/Kolkata")
	require.Len(t, hours.Days, 7)
	local := at.In(time.FixedZone("", 5*3600+1800))
	for i, day := range hours.Days {
		assert.Equal(t, i+1, day.Weekday)
		require.Len(t, day.Sessions, 24)
		for hour, sessions := range day.Sessions {
			if (i+1)%7 == int(local.Weekday()) && hour == local.Hour() {
				assert.Equal(t, []int{3, 3}, []int{sessions, day.WithProblems[hour]})
			} else {
				assert.Zero(t, sessions)
			}
		}
	}

	assert.Equal(t, 3, getCoding[CodingSessionList](t, router, "/api/coding/sessions?model=claude-opus-5-6").Total)
	assert.Zero(t, getCoding[CodingSessionList](t, router, "/api/coding/sessions?model=other").Total)

	latest := getCoding[CodingLatestSessions](t, router, "/api/coding/sessions/latest?per_project=2")
	require.Len(t, latest.Projects, 1)
	assert.Equal(t, []any{"shop", 3, 2}, []any{latest.Projects[0].Repository.Name, latest.Projects[0].Total, len(latest.Projects[0].Sessions)})

	for _, target := range []string{
		"/api/coding/activity?time_zone=Mars/Base", "/api/coding/activity/hours?time_zone=../passwd", "/api/coding/activity?step=year",
		"/api/coding/activity?split=color", "/api/coding/activity?model=other", "/api/coding/sessions/latest?problem=true",
		"/api/coding/activity?step=hour&from=2020-01-01T00:00:00Z",
	} {
		assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodGet, target, "").Code, target)
	}
}
