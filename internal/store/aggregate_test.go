package store_test

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

func TestAggregationValidate(t *testing.T) {
	t.Parallel()
	valid := func() *store.Aggregation {
		return &store.Aggregation{
			Entity: store.EntitySpans, Measures: []store.Measure{store.MeasureCount}, OrderBy: store.MeasureCount,
			From: t0, To: t0.Add(time.Hour),
		}
	}
	_, err := valid().Validate()
	require.NoError(t, err)

	for want, change := range map[string]func(a *store.Aggregation){
		"entity is required: traces or spans":              func(a *store.Aggregation) { a.Entity = "" },
		`the entity is traces or spans, not "sessions"`:    func(a *store.Aggregation) { a.Entity = "sessions" },
		"start_time_from and start_time_to are required":   func(a *store.Aggregation) { a.To = time.Time{} },
		"the time range must end after it starts":          func(a *store.Aggregation) { a.To = a.From },
		"name at least one measure of count, sum_cost_usd": func(a *store.Aggregation) { a.Measures = nil },
		`unknown measure "max(id)", want one of count`:     func(a *store.Aggregation) { a.Measures = []store.Measure{"max(id)"} },
		`the order is by count or one of the measures count, not "error_rate"`: func(a *store.Aggregation) {
			a.OrderBy = store.MeasureErrorRate
		},
		"more than 7 dimensions":                          func(a *store.Aggregation) { a.GroupBy = make([]store.Dimension, 8) },
		`unknown dimension "user_id", want one of status`: func(a *store.Aggregation) { a.GroupBy = []store.Dimension{"user_id"} },
		"a trace has no model": func(a *store.Aggregation) {
			a.Entity, a.GroupBy = store.EntityTraces, []store.Dimension{store.DimensionModel}
		},
	} {
		a := valid()
		change(a)
		_, err := a.Validate()
		require.ErrorIs(t, err, store.ErrInvalidAggregation, want)
		assert.ErrorContains(t, err, want)
	}

	a := valid()
	a.Measures = []store.Measure{store.MeasureSumCost}
	_, err = a.Validate()
	require.NoError(t, err, "the order by count needs no count in the measures")

	// trace_status is a field of a span search only.
	a = valid()
	a.Filters = []store.Filter{{Field: "trace_status", Op: store.OpEq, Value: "failed"}}
	_, err = a.Validate()
	require.NoError(t, err)
	a.Entity = store.EntityTraces
	_, err = a.Validate()
	var filterErr *store.FilterError
	require.ErrorAs(t, err, &filterErr)
}

// seedAggregate writes three traces: checkout-1 (completed, in prod) with three spans,
// checkout-2 (failed, a day later) with two, and search (running, an hour after it) with
// none.
func seedAggregate(t *testing.T) (store.Store, store.Scope) {
	t.Helper()
	ctx := context.Background()
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	day := 24 * time.Hour
	at := func(d time.Duration) *time.Time { return testutil.Ptr(t0.Add(d)) }
	tokens := testutil.Ptr[int64]
	for _, trace := range []struct {
		params store.UpsertTraceParams
		spans  []store.UpsertSpanParams
	}{
		{
			store.UpsertTraceParams{
				TraceID: "checkout-1", Name: testutil.Ptr("checkout"), Environment: testutil.Ptr("prod"), Status: "completed",
				StartTime: at(0), EndTime: at(4 * time.Second),
			},
			[]store.UpsertSpanParams{
				{
					Name: "plan", Type: "llm", Status: "completed", StartTime: *at(0), EndTime: at(100 * time.Millisecond),
					Model: testutil.Ptr("gpt-x"), Provider: testutil.Ptr("openai"), PromptTokens: tokens(10), CompletionTokens: tokens(5),
					TotalCost: testutil.Ptr(0.25),
				},
				{
					Name: "plan", Type: "llm", Status: "failed", StartTime: *at(time.Minute), EndTime: at(time.Minute + 200*time.Millisecond),
					Model: testutil.Ptr("gpt-x"), Provider: testutil.Ptr("openai"), PromptTokens: tokens(20), TotalCost: testutil.Ptr(0.5),
				},
				{
					Name: "lookup", Type: "tool", Status: "completed", StartTime: *at(time.Hour), EndTime: at(time.Hour + 300*time.Millisecond),
				},
			},
		},
		{
			store.UpsertTraceParams{
				TraceID: "checkout-2", Name: testutil.Ptr("checkout"), Status: "failed", StartTime: at(day), EndTime: at(day + 2*time.Second),
			},
			[]store.UpsertSpanParams{
				{
					Name: "plan", Type: "llm", Status: "running", StartTime: *at(day), Model: testutil.Ptr("gpt-y"), Provider: testutil.Ptr("azure"),
				},
				{
					Name: "lookup", Type: "tool", Status: "completed", StartTime: *at(day), EndTime: at(day + time.Second), CompletionTokens: tokens(1),
					TotalCost: testutil.Ptr(1.0),
				},
			},
		},
		{params: store.UpsertTraceParams{TraceID: "search", Name: testutil.Ptr("search"), Status: "running", StartTime: at(day + time.Hour)}},
	} {
		trace.params.ProjectID = projectID
		id := testutil.UpsertTrace(t, s, &trace.params).ID
		for i := range trace.spans {
			span := trace.spans[i]
			span.ProjectID, span.TraceID, span.SpanID, span.Level = projectID, id, fmt.Sprintf("s%d", i), "default"
			testutil.UpsertSpan(t, s, &span)
		}
		require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error { return tx.RollupTrace(ctx, id) }))
	}
	return s, store.BoundScope(projectID)
}

func TestStores_Aggregate(t *testing.T) {
	s, scope := seedAggregate(t)
	p := testutil.Ptr[float64]
	n := testutil.Ptr[int64]
	str := testutil.Ptr[string]
	firstDay, secondDay := t0.Truncate(24*time.Hour), t0.Truncate(24*time.Hour).Add(24*time.Hour)
	tests := []struct {
		name     string
		entity   store.Entity
		measures []store.Measure // the first one gives the order
		groupBy  []store.Dimension
		filters  []store.Filter
		want     []store.AggregateGroup
	}{
		{
			// The running span has no duration, and the lookup of checkout-1 no tokens and
			// no cost. One of four ended spans failed.
			name: "every measure of spans", entity: store.EntitySpans, measures: store.Measures,
			want: []store.AggregateGroup{{
				Count: 5, SumCostUSD: p(1.75), SumTokens: n(36), AvgDurationMs: p(400), P50DurationMs: n(200), P95DurationMs: n(1000),
				ErrorRate: p(0.25),
			}},
		},
		{
			name: "every measure of traces", entity: store.EntityTraces, measures: store.Measures,
			want: []store.AggregateGroup{{
				Count: 3, SumCostUSD: p(1.75), SumTokens: n(36), AvgDurationMs: p(3000), P50DurationMs: n(2000), P95DurationMs: n(4000),
				ErrorRate: p(0.5),
			}},
		},
		{
			name: "spans by model and provider", entity: store.EntitySpans, measures: []store.Measure{store.MeasureSumCost, store.MeasureAvgDuration},
			groupBy: []store.Dimension{store.DimensionModel, store.DimensionProvider},
			want: []store.AggregateGroup{
				{Count: 2, SumCostUSD: p(1), AvgDurationMs: p(650)},
				{Model: str("gpt-x"), Provider: str("openai"), Count: 2, SumCostUSD: p(0.75), AvgDurationMs: p(150)},
				{Model: str("gpt-y"), Provider: str("azure"), Count: 1}, // no value is last
			},
		},
		{
			name: "spans by kind", entity: store.EntitySpans, measures: []store.Measure{store.MeasureP95Duration},
			groupBy: []store.Dimension{store.DimensionKind},
			want: []store.AggregateGroup{
				{Kind: str("tool"), Count: 2, P95DurationMs: n(1000)},
				{Kind: str("llm"), Count: 3, P95DurationMs: n(200)},
			},
		},
		{
			name: "spans by name", entity: store.EntitySpans, measures: []store.Measure{store.MeasureCount},
			groupBy: []store.Dimension{store.DimensionName},
			want:    []store.AggregateGroup{{Name: str("plan"), Count: 3}, {Name: str("lookup"), Count: 2}},
		},
		{
			name: "spans by status", entity: store.EntitySpans, measures: []store.Measure{store.MeasureErrorRate},
			groupBy: []store.Dimension{store.DimensionStatus},
			want: []store.AggregateGroup{
				{Status: str("failed"), Count: 1, ErrorRate: p(1)},
				{Status: str("completed"), Count: 3, ErrorRate: p(0)},
				{Status: str("running"), Count: 1},
			},
		},
		{
			name: "spans by hour", entity: store.EntitySpans, measures: []store.Measure{store.MeasureSumTokens},
			groupBy: []store.Dimension{store.DimensionHour},
			want: []store.AggregateGroup{
				{Hour: &t0, Count: 2, SumTokens: n(35)},
				{Hour: testutil.Ptr(t0.Add(24 * time.Hour)), Count: 2, SumTokens: n(1)},
				{Hour: testutil.Ptr(t0.Add(time.Hour)), Count: 1},
			},
		},
		{
			name: "traces by day and status", entity: store.EntityTraces, measures: []store.Measure{store.MeasureSumCost},
			groupBy: []store.Dimension{store.DimensionDay, store.DimensionStatus},
			want: []store.AggregateGroup{
				{Day: &secondDay, Status: str("failed"), Count: 1, SumCostUSD: p(1)},
				{Day: &firstDay, Status: str("completed"), Count: 1, SumCostUSD: p(0.75)},
				{Day: &secondDay, Status: str("running"), Count: 1, SumCostUSD: p(0)},
			},
		},
		{
			name: "traces by name", entity: store.EntityTraces, measures: []store.Measure{store.MeasureCount},
			groupBy: []store.Dimension{store.DimensionName},
			want:    []store.AggregateGroup{{Name: str("checkout"), Count: 2}, {Name: str("search"), Count: 1}},
		},
		{
			name: "two spans of a trace pass the filter, and the trace counts once", entity: store.EntityTraces,
			measures: []store.Measure{store.MeasureSumCost},
			filters:  []store.Filter{{Field: store.FieldModel, Op: store.OpEq, Value: "gpt-x"}},
			want:     []store.AggregateGroup{{Count: 1, SumCostUSD: p(0.75)}},
		},
		{
			name: "filters on the span and on its trace", entity: store.EntitySpans, measures: []store.Measure{store.MeasureCount},
			filters: []store.Filter{
				{Field: store.FieldEnvironment, Op: store.OpEq, Value: "prod"}, {Field: store.FieldStatus, Op: store.OpEq, Value: "completed"},
			},
			want: []store.AggregateGroup{{Count: 2}},
		},
		{
			name: "no row and no dimension", entity: store.EntitySpans, measures: store.Measures,
			filters: []store.Filter{{Field: store.FieldName, Op: store.OpEq, Value: "none"}},
			want:    []store.AggregateGroup{{}},
		},
		{
			name: "no row and a dimension", entity: store.EntitySpans, measures: store.Measures, groupBy: []store.Dimension{store.DimensionKind},
			filters: []store.Filter{{Field: store.FieldName, Op: store.OpEq, Value: "none"}},
		},
	}
	for _, tt := range tests {
		got, err := s.Aggregate(context.Background(), &store.Aggregation{
			Scope: scope, Entity: tt.entity, Measures: tt.measures, GroupBy: tt.groupBy, Filters: tt.filters,
			From: t0, To: t0.Add(48 * time.Hour), OrderBy: tt.measures[0], Limit: 10,
		})
		require.NoError(t, err, tt.name)
		assert.Equal(t, utcGroups(tt.want), utcGroups(got), tt.name)
	}

	// The range has its start and not its end, and the limit keeps the first groups.
	for _, tt := range []struct {
		from, to time.Time
		limit    int32
		want     []store.AggregateGroup
	}{
		{t0, t0.Add(time.Minute), 10, []store.AggregateGroup{{Name: str("plan"), Count: 1}}},
		{t0.Add(time.Microsecond), t0.Add(time.Minute + time.Microsecond), 10, []store.AggregateGroup{{Name: str("plan"), Count: 1}}},
		{t0, t0.Add(48 * time.Hour), 1, []store.AggregateGroup{{Name: str("plan"), Count: 3}}},
	} {
		got, err := s.Aggregate(context.Background(), &store.Aggregation{
			Scope: scope, Entity: store.EntitySpans, Measures: []store.Measure{store.MeasureCount}, OrderBy: store.MeasureCount,
			GroupBy: []store.Dimension{store.DimensionName}, From: tt.from, To: tt.to, Limit: tt.limit,
		})
		require.NoError(t, err)
		assert.Equal(t, tt.want, got)
	}
}

func utcGroups(groups []store.AggregateGroup) []store.AggregateGroup {
	for i := range groups {
		for _, at := range []**time.Time{&groups[i].Day, &groups[i].Hour} {
			if *at != nil {
				*at = testutil.Ptr((*at).UTC())
			}
		}
	}
	return groups
}

// Aggregate gives the nearest-rank percentile: the value at place ceil(p * n).
func TestStores_AggregatePercentiles(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "t"})
	want := map[string][2]int64{}
	for n, percentiles := range map[int][2]int64{1: {10, 10}, 2: {10, 20}, 4: {20, 40}, 19: {100, 190}, 20: {100, 190}, 21: {110, 200}, 100: {500, 950}} {
		name := fmt.Sprintf("%d durations", n)
		want[name] = percentiles
		for i := range n + 1 {
			span := store.UpsertSpanParams{
				ProjectID: projectID, TraceID: trace.ID, SpanID: fmt.Sprintf("%d-%d", n, i), Name: name, Type: "tool", Level: "default",
				Status: "running", StartTime: t0,
			}
			if i > 0 { // one running span without a duration
				span.Status, span.EndTime = "completed", testutil.Ptr(t0.Add(time.Duration(i)*10*time.Millisecond))
			}
			testutil.UpsertSpan(t, s, &span)
		}
	}
	groups, err := s.Aggregate(context.Background(), &store.Aggregation{
		Scope: store.BoundScope(projectID), Entity: store.EntitySpans, GroupBy: []store.Dimension{store.DimensionName},
		Measures: []store.Measure{store.MeasureP50Duration, store.MeasureP95Duration}, OrderBy: store.MeasureP95Duration,
		From: t0, To: t0.Add(time.Hour), Limit: 10,
	})
	require.NoError(t, err)
	got := map[string][2]int64{}
	for i := range groups {
		got[*groups[i].Name] = [2]int64{*groups[i].P50DurationMs, *groups[i].P95DurationMs}
	}
	assert.Equal(t, want, got)
}

// A day and an hour start at their UTC start, also before 1970, and a sum of tokens past
// the int64 range stops at the maximum.
func TestStores_AggregateEdges(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "t"})
	epoch := time.Unix(0, 0).UTC()
	for i, at := range []time.Time{epoch.Add(-time.Microsecond), epoch, epoch.Add(24*time.Hour - time.Microsecond)} {
		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: projectID, TraceID: trace.ID, SpanID: fmt.Sprint(i), Name: "step", Type: "tool", Level: "default", Status: "completed",
			StartTime: at, PromptTokens: testutil.Ptr[int64](math.MaxInt64 / 2), CompletionTokens: testutil.Ptr[int64](math.MaxInt64 / 4),
		})
	}
	groups, err := s.Aggregate(context.Background(), &store.Aggregation{
		Scope: store.BoundScope(projectID), Entity: store.EntitySpans, GroupBy: []store.Dimension{store.DimensionDay, store.DimensionHour},
		Measures: []store.Measure{store.MeasureCount}, OrderBy: store.MeasureCount, From: epoch.Add(-time.Hour), To: epoch.Add(48 * time.Hour), Limit: 10,
	})
	require.NoError(t, err)
	assert.Equal(t, []store.AggregateGroup{
		{Day: testutil.Ptr(epoch.Add(-24 * time.Hour)), Hour: testutil.Ptr(epoch.Add(-time.Hour)), Count: 1},
		{Day: &epoch, Hour: &epoch, Count: 1},
		{Day: &epoch, Hour: testutil.Ptr(epoch.Add(23 * time.Hour)), Count: 1},
	}, utcGroups(groups))

	groups, err = s.Aggregate(context.Background(), &store.Aggregation{
		Scope: store.BoundScope(projectID), Entity: store.EntitySpans, Measures: []store.Measure{store.MeasureSumTokens},
		OrderBy: store.MeasureSumTokens, From: epoch.Add(-time.Hour), To: epoch.Add(48 * time.Hour), Limit: 10,
	})
	require.NoError(t, err)
	assert.Equal(t, []store.AggregateGroup{{Count: 3, SumTokens: testutil.Ptr[int64](math.MaxInt64)}}, groups)
}

// Aggregate rounds halves up, and orders the groups with one value by their
// dimensions: text by its bytes, and no value last.
func TestStores_AggregateRoundsAndOrdersTies(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "t"})
	models := []*string{nil, testutil.Ptr("b"), testutil.Ptr("B"), testutil.Ptr("é"), testutil.Ptr("a_b"), testutil.Ptr("a b"), testutil.Ptr("")}
	for i, model := range models {
		// 3 of 160 spans failed: 0.01875. Their durations are 1 ms, and 0 ms for the others.
		for j := range 160 {
			span := store.UpsertSpanParams{
				ProjectID: projectID, TraceID: trace.ID, SpanID: fmt.Sprintf("%d-%d", i, j), Name: "step", Type: "llm", Level: "default",
				Status: "completed", StartTime: t0, EndTime: &t0, Model: model,
			}
			if j < 3 {
				span.Status, span.EndTime, span.TotalCost = "failed", testutil.Ptr(t0.Add(time.Millisecond)), testutil.Ptr(0.1)
			}
			testutil.UpsertSpan(t, s, &span)
		}
	}
	for _, order := range []store.Measure{store.MeasureSumCost, store.MeasureCount} {
		groups, err := s.Aggregate(context.Background(), &store.Aggregation{
			Scope: store.BoundScope(projectID), Entity: store.EntitySpans, GroupBy: []store.Dimension{store.DimensionModel},
			Measures: []store.Measure{store.MeasureSumCost, store.MeasureAvgDuration, store.MeasureErrorRate}, OrderBy: order,
			From: t0, To: t0.Add(time.Hour), Limit: 10,
		})
		require.NoError(t, err)
		want := make([]store.AggregateGroup, len(models))
		for i, model := range []*string{testutil.Ptr(""), testutil.Ptr("B"), testutil.Ptr("a b"), testutil.Ptr("a_b"), testutil.Ptr("b"), testutil.Ptr("é"), nil} {
			want[i] = store.AggregateGroup{
				Model: model, Count: 160, SumCostUSD: testutil.Ptr(0.3), AvgDurationMs: testutil.Ptr(0.019), ErrorRate: testutil.Ptr(0.0188),
			}
		}
		assert.Equal(t, want, groups, order)
	}
}
