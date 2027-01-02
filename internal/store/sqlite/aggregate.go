package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aryanvijaywargia/continua/internal/store"
)

// startOf is the start of the UTC day or hour of a time column, as microseconds since
// the Unix epoch. % is negative for a time before the epoch, so it is applied twice.
const startOf = "%[1]s - ((%[1]s %% %[2]d) + %[2]d) %% %[2]d"

// measureColumns maps each measure to its expression over the rows that Aggregate
// selects. The sum of the tokens is a REAL, because a sum of INTEGERs past the maximum is
// an error; the CAST stops it at the maximum. An average is rounded as a whole number of
// its last decimal: a half such as 0.01875 is exact there, and not as a REAL.
var measureColumns = map[store.Measure]string{
	store.MeasureCount:       "count(*)",
	store.MeasureSumCost:     "round(sum(cost), 10)",
	store.MeasureSumTokens:   "CAST(sum(CAST(tokens AS REAL)) AS INTEGER)",
	store.MeasureAvgDuration: "round(avg(duration_ms * 1000.0)) / 1000",
	store.MeasureP50Duration: "max(duration_ms) FILTER (WHERE place = (timed * 50 + 99) / 100)",
	store.MeasureP95Duration: "max(duration_ms) FILTER (WHERE place = (timed * 95 + 99) / 100)",
	store.MeasureErrorRate:   "round(avg(CASE outcome WHEN 'failed' THEN 10000.0 WHEN 'completed' THEN 0.0 END)) / 10000",
}

// Aggregate implements store.Store. SQLite has no percentile function here, so a window
// gives each row its place among the durations of its group, and the percentile is the
// duration at the place of the nearest rank.
func (s *Store) Aggregate(ctx context.Context, a *store.Aggregation) ([]store.AggregateGroup, error) {
	conditions, err := a.Validate()
	if err != nil {
		return nil, err
	}
	args := []any{
		sql.Named("project_id", a.Scope.ProjectID()),
		sql.Named("from", a.From.UnixMicro()),
		sql.Named("to", a.To.UnixMicro()),
		sql.Named("limit", a.Limit),
	}
	onTrace, onSpan := conditionsSQL(conditions, &args)

	from, alias, columns := "traces t", "t", traceFilterColumns
	tokens := "t.total_tokens_in + t.total_tokens_out"
	where := onTrace
	if a.Entity == store.EntitySpans {
		from, alias, columns = "spans s", "s", spanFilterColumns
		tokens = "COALESCE(s.prompt_tokens + s.completion_tokens, s.prompt_tokens, s.completion_tokens)"
		if len(onTrace) > 0 {
			from += " JOIN traces t ON t.id = s.trace_id"
		}
		where = append(where, onSpan...)
	} else if len(onSpan) > 0 {
		where = append(where, hasSpan(onSpan))
	}
	start := columns[store.FieldStartTime]
	where = append(where, alias+".project_id = @project_id", start+" >= @from", start+" < @to")

	// picked has a column for each value that the groups and the measures read. Scan needs
	// every dimension and measure, so the others are NULL.
	picked := []string{
		columns[store.FieldStatus] + " AS outcome", columns[store.FieldTotalCost] + " AS cost",
		tokens + " AS tokens", columns[store.FieldDurationMs] + " AS duration_ms", alias + ".id AS id",
	}
	selected := make([]string, 0, len(store.Dimensions)+len(store.Measures))
	for _, d := range store.Dimensions {
		if !slices.Contains(a.GroupBy, d) {
			selected = append(selected, "NULL")
			continue
		}
		column := columns[store.FilterField(d)]
		switch d {
		case store.DimensionDay:
			column = fmt.Sprintf(startOf, start, (24 * time.Hour).Microseconds())
		case store.DimensionHour:
			column = fmt.Sprintf(startOf, start, time.Hour.Microseconds())
		}
		picked = append(picked, column+" AS "+string(d))
		selected = append(selected, string(d))
	}
	for _, m := range store.Measures {
		if m != store.MeasureCount && !slices.Contains(a.Measures, m) {
			selected = append(selected, "NULL")
			continue
		}
		selected = append(selected, measureColumns[m]+" AS "+string(m))
	}
	partition, groupBy, orderBy := "", "", string(a.OrderBy)+" DESC NULLS LAST"
	if len(a.GroupBy) > 0 {
		names := store.JoinNames(a.GroupBy)
		partition, groupBy = "PARTITION BY "+names, "GROUP BY "+names
	}
	if a.TiesByID {
		orderBy += ", min(id)"
	}
	for _, d := range a.GroupBy {
		orderBy += ", " + string(d) + " NULLS LAST"
	}
	source := fmt.Sprintf("SELECT %s FROM %s WHERE %s", strings.Join(picked, ", "), from, strings.Join(where, " AND "))
	if slices.Contains(a.Measures, store.MeasureP50Duration) || slices.Contains(a.Measures, store.MeasureP95Duration) {
		source = fmt.Sprintf(`SELECT *, row_number() OVER (%[1]s ORDER BY duration_ms NULLS LAST) AS place,
			count(duration_ms) OVER (%[1]s) AS timed FROM (%[2]s)`, partition, source)
	}
	rows, err := s.read.QueryContext(ctx, fmt.Sprintf("SELECT %s FROM (%s) %s ORDER BY %s LIMIT @limit",
		strings.Join(selected, ", "), source, groupBy, orderBy), args...)
	if err != nil {
		return nil, fmt.Errorf("aggregate %s: %w", a.Entity, err)
	}
	defer func() { _ = rows.Close() }()
	var groups []store.AggregateGroup
	for rows.Next() {
		var g store.AggregateGroup
		var day, hour *int64
		if err := rows.Scan(&g.Status, &g.Name, &g.Kind, &g.Model, &g.Provider, &day, &hour, &g.Count, &g.SumCostUSD,
			&g.SumTokens, &g.AvgDurationMs, &g.P50DurationMs, &g.P95DurationMs, &g.ErrorRate); err != nil {
			return nil, fmt.Errorf("scan a group of %s: %w", a.Entity, err)
		}
		g.Day, g.Hour = fromMicrosPtr(day), fromMicrosPtr(hour)
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate the groups of %s: %w", a.Entity, err)
	}
	return groups, nil
}
