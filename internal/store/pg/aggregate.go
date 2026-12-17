package pg

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/store"
)

// measureColumns maps each measure to its expression over the rows that Aggregate
// selects. The sum of the tokens stops at the maximum, as in internal/store/sqlite.
// percentile_disc is the nearest rank.
var measureColumns = map[store.Measure]string{
	store.MeasureCount:       "count(*)",
	store.MeasureSumCost:     "round(sum(cost), 10)::float8",
	store.MeasureSumTokens:   "CASE WHEN sum(tokens) > 9223372036854775807 THEN 9223372036854775807 ELSE sum(tokens) END::bigint",
	store.MeasureAvgDuration: "round(avg(duration_ms), 3)::float8",
	store.MeasureP50Duration: "percentile_disc(0.5) WITHIN GROUP (ORDER BY duration_ms)",
	store.MeasureP95Duration: "percentile_disc(0.95) WITHIN GROUP (ORDER BY duration_ms)",
	store.MeasureErrorRate:   "round(avg(CASE outcome WHEN 'failed' THEN 1.0 WHEN 'completed' THEN 0.0 END), 4)::float8",
}

// Aggregate implements store.Store.
func (s *Store) Aggregate(ctx context.Context, a *store.Aggregation) ([]store.AggregateGroup, error) {
	conditions, err := a.Validate()
	if err != nil {
		return nil, err
	}
	args := []any{a.Scope.ProjectID(), a.From, a.To, a.Limit}
	onTrace, onSpan := conditionsSQL(conditions, &args)

	from, alias, columns := "traces t", "t", traceFilterColumns
	tokens := "t.total_tokens_in::numeric + t.total_tokens_out"
	where := onTrace
	if a.Entity == store.EntitySpans {
		from, alias, columns = "spans s", "s", spanFilterColumns
		tokens = "COALESCE(s.prompt_tokens::numeric + s.completion_tokens, s.prompt_tokens, s.completion_tokens)"
		if len(onTrace) > 0 {
			from += " JOIN traces t ON t.id = s.trace_id"
		}
		where = append(where, onSpan...)
	} else if len(onSpan) > 0 {
		where = append(where, hasSpan(onSpan))
	}
	start := columns[store.FieldStartTime]
	where = append(where, alias+".project_id = $1", start+" >= $2", start+" < $3")

	// picked has a column for each value that the groups and the measures read. Scan needs
	// every dimension and measure, so the others are NULL.
	picked := []string{
		columns[store.FieldStatus] + " AS outcome", columns[store.FieldTotalCost] + " AS cost",
		tokens + " AS tokens", columns[store.FieldDurationMs] + " AS duration_ms", alias + ".id::text AS id",
	}
	selected := make([]string, 0, len(store.Dimensions)+len(store.Measures))
	for _, d := range store.Dimensions {
		if !slices.Contains(a.GroupBy, d) {
			selected = append(selected, "NULL")
			continue
		}
		column := "(" + columns[store.FilterField(d)] + `) COLLATE "C"`
		if d == store.DimensionDay || d == store.DimensionHour {
			column = fmt.Sprintf("date_trunc('%s', %s, 'UTC')", d, start)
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
	groupBy, orderBy := "", string(a.OrderBy)+" DESC NULLS LAST"
	if len(a.GroupBy) > 0 {
		groupBy = "GROUP BY " + store.JoinNames(a.GroupBy)
	}
	if a.TiesByID {
		orderBy += ", min(id)"
	}
	for _, d := range a.GroupBy {
		orderBy += ", " + string(d) + " NULLS LAST"
	}
	rows, err := s.pool.Query(ctx, fmt.Sprintf("SELECT %s FROM (SELECT %s FROM %s WHERE %s) picked %s ORDER BY %s LIMIT $4",
		strings.Join(selected, ", "), strings.Join(picked, ", "), from, strings.Join(where, " AND "), groupBy, orderBy), args...)
	if err != nil {
		return nil, fmt.Errorf("aggregate %s: %w", a.Entity, err)
	}
	defer rows.Close()
	var groups []store.AggregateGroup
	for rows.Next() {
		var g store.AggregateGroup
		if err := rows.Scan(&g.Status, &g.Name, &g.Kind, &g.Model, &g.Provider, &g.Day, &g.Hour, &g.Count, &g.SumCostUSD,
			&g.SumTokens, &g.AvgDurationMs, &g.P50DurationMs, &g.P95DurationMs, &g.ErrorRate); err != nil {
			return nil, fmt.Errorf("scan a group of %s: %w", a.Entity, err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate the groups of %s: %w", a.Entity, err)
	}
	return groups, nil
}
