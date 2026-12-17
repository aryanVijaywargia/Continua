package sqlite

import (
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/store"
)

// traceFilterColumns maps each filter field of a trace to its column expression over
// the trace t. status buckets the stored value as the API reports it.
var traceFilterColumns = map[store.FilterField]string{
	store.FieldStatus: `CASE WHEN t.status IN ('completed', 'ok') THEN 'completed'
		WHEN t.status IN ('failed', 'error', 'cancelled') THEN 'failed' ELSE 'running' END`,
	store.FieldName:        "t.name",
	store.FieldUserID:      "t.user_id",
	store.FieldSessionID:   "t.session_id",
	store.FieldEnvironment: "t.environment",
	store.FieldRelease:     `t."release"`,
	store.FieldTags:        "t.tags",
	store.FieldStartTime:   traceSortTime,
	store.FieldDurationMs:  "t.duration_ms",
	store.FieldTotalCost:   "t.total_cost",
	store.FieldTokensIn:    "t.total_tokens_in",
	store.FieldTokensOut:   "t.total_tokens_out",
	store.FieldErrorCount:  "t.error_count",

	store.FieldEngineRunID:             "t.engine_run_id",
	store.FieldEngineParentRunID:       "t.engine_parent_run_id",
	store.FieldEngineRootRunID:         "t.engine_root_run_id",
	store.FieldEngineInstanceKey:       "t.engine_instance_key",
	store.FieldEngineDefinitionName:    "t.engine_definition_name",
	store.FieldEngineDefinitionVersion: "t.engine_definition_version",
	store.FieldEngineRunStatus:         "t.engine_run_status",
	store.FieldEngineChildKey:          "t.engine_child_key",
	store.FieldEngineChildDepth:        "t.engine_child_depth",
	store.FieldEngineProjectionState:   "t.engine_projection_state",
}

// spanFilterColumns maps each filter field of a span to its column expression over the
// span s. status and kind bucket the stored value as the API reports it.
var spanFilterColumns = map[store.FilterField]string{
	store.FieldStatus: `CASE WHEN s.status = 'completed' THEN 'completed'
		WHEN s.status IN ('failed', 'error') THEN 'failed' ELSE 'running' END`,
	store.FieldName:       "s.name",
	store.FieldStartTime:  "s.start_time",
	store.FieldDurationMs: "s.duration_ms",
	store.FieldTotalCost:  "s.total_cost",
	store.FieldTokensIn:   "s.prompt_tokens",
	store.FieldTokensOut:  "s.completion_tokens",
	store.FieldKind: `CASE WHEN s.type IN ('llm', 'tool', 'chain', 'agent', 'retrieval', 'embedding', 'generation',
		'evaluator', 'guardrail') THEN s.type ELSE 'custom' END`,
	store.FieldModel:    "s.model",
	store.FieldProvider: "s.provider",
}

// conditionsSQL returns the SQL of the trace conditions and of the span conditions in
// conditions, each list to AND. It appends each value to args as a named argument.
func conditionsSQL(conditions []store.Condition, args *[]any) (onTrace, onSpan []string) {
	bind := func(value any) string {
		name := "c" + strconv.Itoa(len(*args))
		*args = append(*args, sql.Named(name, value))
		return "@" + name
	}
	engineOnly := false
	for i := range conditions {
		c := &conditions[i]
		if c.OnSpan {
			onSpan = append(onSpan, conditionSQL(c, bind))
			continue
		}
		onTrace = append(onTrace, conditionSQL(c, bind))
		engineOnly = engineOnly || c.OnEngineRun()
	}
	if engineOnly {
		// The partial indexes on the engine columns serve a query that names their
		// condition.
		onTrace = append(onTrace, "t.engine_run_id IS NOT NULL")
	}
	return onTrace, onSpan
}

// hasSpan is the condition that one span of the trace t passes all of the conditions in
// onSpan.
func hasSpan(onSpan []string) string {
	return "EXISTS (SELECT 1 FROM spans s WHERE s.trace_id = t.id AND s.project_id = t.project_id AND " +
		strings.Join(onSpan, " AND ") + ")"
}

func conditionSQL(c *store.Condition, bind func(value any) string) string {
	column := traceFilterColumns[c.Field]
	if c.OnSpan {
		column = spanFilterColumns[c.Field]
	}
	switch c.Op {
	case store.OpExists:
		if c.Set {
			return column + " IS NOT NULL"
		}
		return column + " IS NULL"
	case store.OpIn:
		// The values are strings and UUIDs, so they always marshal. They are one argument,
		// because SQLite finds each named argument with a scan over all of them: 50 filters
		// of 500 values took 2.5 s on an empty file.
		values, _ := json.Marshal(c.Values)
		return column + " IN (SELECT value FROM json_each(" + bind(string(values)) + "))"
	case store.OpContains:
		if c.Field == store.FieldTags {
			return "EXISTS (SELECT 1 FROM json_each(" + column + ") WHERE value = " + bind(c.Values[0]) + ")"
		}
		return column + " LIKE " + bind(containsPattern(c.Values[0].(string))) + ` ESCAPE '\'`
	}
	operators := map[store.FilterOp]string{store.OpEq: "=", store.OpNe: "IS NOT", store.OpGte: ">=", store.OpLte: "<="}
	return column + " " + operators[c.Op] + " " + bind(sqlValue(c.Values[0]))
}

// sqlValue returns a condition value as the store binds it: a time as microseconds
// since the Unix epoch.
func sqlValue(value any) any {
	if at, ok := value.(time.Time); ok {
		return at.UnixMicro()
	}
	return value
}
