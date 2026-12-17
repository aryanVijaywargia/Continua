package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Aggregation measures the traces or the spans of a project that started in a time
// range, in groups. It counts each row of its Entity once: a measure of traces reads the
// totals of the trace, and a measure of spans the values of the span.
type Aggregation struct {
	Scope  Scope
	Entity Entity
	// Measures are the measures to compute, at least one. Each group has its count in any
	// case.
	Measures []Measure
	// GroupBy splits the rows: one group for each combination of values. With none, all
	// the rows are one group, also when there are no rows.
	GroupBy []Dimension
	// Filters are the filters of a trace search for EntityTraces, and of a span search
	// for EntitySpans. A row must pass every one.
	Filters []Filter
	// From and To bound the start of the rows: at or after From, and before To.
	From, To time.Time
	// OrderBy is MeasureCount or one of Measures. The group with the largest value is
	// first, and the groups without a value are last. Groups with the same value are in
	// the order of their GroupBy values: text by its bytes, and no value last.
	OrderBy Measure
	// TiesByID orders the groups with the same value by the smallest id of their rows, so
	// the order does not compare the GroupBy values.
	TiesByID bool
	Limit    int32
}

// Entity is what an Aggregation counts.
type Entity string

const (
	EntityTraces Entity = "traces"
	EntitySpans  Entity = "spans"
)

// Measure is a number that an Aggregation computes for each group.
//
// A row without a value, such as the duration of a running span, is no part of a sum, an
// average or a percentile; a group where no row has one has no value.
//
// The stores round the cost to 10 decimals, which keeps the cost of one token, the average
// to 3 and the error rate to 4. So a sum shows no digits that only binary floats have.
type Measure string

const (
	MeasureCount     Measure = "count"
	MeasureSumCost   Measure = "sum_cost_usd"
	MeasureSumTokens Measure = "sum_tokens" // the input and the output tokens
	// The percentiles are nearest-rank: the smallest duration that at least 50 % or 95 %
	// of the durations do not exceed. So a percentile is the duration of one row.
	MeasureAvgDuration Measure = "avg_duration_ms"
	MeasureP50Duration Measure = "p50_duration_ms"
	MeasureP95Duration Measure = "p95_duration_ms"
	// MeasureErrorRate is the share of failed rows among the completed and failed ones,
	// with the status of FieldStatus.
	MeasureErrorRate Measure = "error_rate"
)

// Measures lists every measure.
var Measures = []Measure{
	MeasureCount, MeasureSumCost, MeasureSumTokens, MeasureAvgDuration, MeasureP50Duration, MeasureP95Duration, MeasureErrorRate,
}

// Dimension is a value that an Aggregation groups by.
type Dimension string

// The dimensions. The first five have the values of the filter field with the same name.
// Only spans have DimensionKind, DimensionModel and DimensionProvider: a trace has many
// spans, so it would be in many groups.
const (
	DimensionStatus   Dimension = "status"
	DimensionName     Dimension = "name"
	DimensionKind     Dimension = "kind"
	DimensionModel    Dimension = "model"
	DimensionProvider Dimension = "provider"
	DimensionDay      Dimension = "day"  // the UTC day of the start
	DimensionHour     Dimension = "hour" // the UTC hour of the start, such as 2026-12-01 09:00
)

// Dimensions lists every dimension.
var Dimensions = []Dimension{
	DimensionStatus, DimensionName, DimensionKind, DimensionModel, DimensionProvider, DimensionDay, DimensionHour,
}

// ErrInvalidAggregation reports an Aggregation without a range or a measure, or with a
// name that it does not take.
var ErrInvalidAggregation = errors.New("invalid aggregation")

// Validate returns the conditions of a.Filters. It fails with ErrInvalidAggregation, and
// with a *FilterError as ValidateTraceFilters and ValidateSpanFilters do.
func (a *Aggregation) Validate() ([]Condition, error) {
	if a.Entity == "" {
		return nil, fmt.Errorf("%w: entity is required: traces or spans", ErrInvalidAggregation)
	}
	if a.Entity != EntityTraces && a.Entity != EntitySpans {
		return nil, fmt.Errorf("%w: the entity is traces or spans, not %q", ErrInvalidAggregation, a.Entity)
	}
	if a.From.IsZero() || a.To.IsZero() {
		return nil, fmt.Errorf("%w: start_time_from and start_time_to are required, and take no 0001-01-01T00:00:00Z", ErrInvalidAggregation)
	}
	if !a.From.Before(a.To) {
		return nil, fmt.Errorf("%w: the time range must end after it starts", ErrInvalidAggregation)
	}
	if len(a.Measures) == 0 {
		return nil, fmt.Errorf("%w: name at least one measure of %s", ErrInvalidAggregation, JoinNames(Measures))
	}
	for _, m := range a.Measures {
		if !slices.Contains(Measures, m) {
			return nil, fmt.Errorf("%w: unknown measure %q, want one of %s", ErrInvalidAggregation, m, JoinNames(Measures))
		}
	}
	if a.OrderBy != MeasureCount && !slices.Contains(a.Measures, a.OrderBy) {
		return nil, fmt.Errorf("%w: the order is by count or one of the measures %s, not %q", ErrInvalidAggregation, JoinNames(a.Measures), a.OrderBy)
	}
	if len(a.GroupBy) > len(Dimensions) {
		return nil, fmt.Errorf("%w: more than %d dimensions", ErrInvalidAggregation, len(Dimensions))
	}
	for _, d := range a.GroupBy {
		if !slices.Contains(Dimensions, d) {
			return nil, fmt.Errorf("%w: unknown dimension %q, want one of %s", ErrInvalidAggregation, d, JoinNames(Dimensions))
		}
		if a.Entity == EntityTraces && filterSpecs[FilterField(d)].owner == spanOnly {
			return nil, fmt.Errorf(
				"%w: a trace has no %s: group spans by it, or keep the traces that have a span with it with a filter", ErrInvalidAggregation, d)
		}
	}
	if a.Entity == EntityTraces {
		return ValidateTraceFilters(a.Filters)
	}
	return ValidateSpanFilters(a.Filters)
}

// JoinNames returns names as a list with commas.
func JoinNames[T ~string](names []T) string {
	list := make([]string, len(names))
	for i, name := range names {
		list[i] = string(name)
	}
	return strings.Join(list, ", ")
}

// AggregateGroup is one group of an Aggregation. A dimension or a measure that the
// Aggregation does not name is nil, and so is one without a value.
type AggregateGroup struct {
	Status   *string
	Name     *string
	Kind     *string
	Model    *string
	Provider *string
	Day      *time.Time
	Hour     *time.Time

	Count         int64
	SumCostUSD    *float64
	SumTokens     *int64 // stops at the maximum
	AvgDurationMs *float64
	P50DurationMs *int64
	P95DurationMs *int64
	ErrorRate     *float64 // 0 to 1
}
