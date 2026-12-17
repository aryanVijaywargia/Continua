package pg

import (
	"strconv"
	"strings"

	"github.com/continua-ai/continua/internal/store"
)

// traceFilterColumns maps each filter field of a trace to its column expression over
// the trace t, as internal/store/sqlite does.
var traceFilterColumns = map[store.FilterField]string{
	store.FieldStatus: `CASE WHEN t.status IN ('completed', 'ok') THEN 'completed'
		WHEN t.status IN ('failed', 'error', 'cancelled') THEN 'failed' ELSE 'running' END`,
	store.FieldName:        "t.name",
	store.FieldUserID:      "t.user_id",
	store.FieldSessionID:   "t.session_id",
	store.FieldEnvironment: "t.environment",
	store.FieldRelease:     "t.release",
	store.FieldTags:        "t.tags",
	store.FieldStartTime:   "COALESCE(t.start_time, t.server_received_at)",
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
// span s.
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
// conditions, each list to AND. It appends each value to args as a positional argument.
func conditionsSQL(conditions []store.Condition, args *[]any) (onTrace, onSpan []string) {
	bind := func(value any) string {
		*args = append(*args, value)
		param := "$" + strconv.Itoa(len(*args))
		if _, isInt := value.(int64); isInt {
			// Without the cast, an int4 column makes its parameter an int4 too, and a
			// larger value fails.
			param += "::bigint"
		}
		return param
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
		params := make([]string, len(c.Values))
		for i, value := range c.Values {
			params[i] = bind(value)
		}
		return column + " IN (" + strings.Join(params, ", ") + ")"
	case store.OpContains:
		if c.Field == store.FieldTags {
			return bind(c.Values[0]) + " = ANY(" + column + ")"
		}
		return column + " ILIKE " + bind("%"+escapeLike(c.Values[0].(string))+"%")
	}
	operators := map[store.FilterOp]string{store.OpEq: "=", store.OpNe: "IS DISTINCT FROM", store.OpGte: ">=", store.OpLte: "<="}
	return column + " " + operators[c.Op] + " " + bind(c.Values[0])
}
