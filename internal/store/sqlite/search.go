package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/store"
)

// likeEscaper makes a search string match only itself inside a LIKE pattern with
// ESCAPE '\', where '%' and '_' are wildcards (#381).
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// containsPattern is the LIKE pattern for a string that contains query.
func containsPattern(query string) string {
	return "%" + likeEscaper.Replace(query) + "%"
}

// traceColumns are the columns of the traces table, in the order of
// platformsqlite.Trace, which scanTrace reads.
const traceColumns = `t.id, t.project_id, t.session_id, t.trace_id, t.name, t.name_source, t.user_id, t.tags,
	t.environment, t."release", t.metadata, t.input, t.output, t.status, t.start_time, t.end_time,
	t.server_received_at, t.created_at, t.updated_at, t.version, t.duration_ms, t.total_spans, t.total_cost,
	t.total_tokens_in, t.total_tokens_out, t.error_count, t.span_cost_sum, t.failed_spans, t.engine_run_id,
	t.engine_parent_run_id, t.engine_root_run_id, t.engine_child_key, t.engine_child_depth, t.engine_instance_key,
	t.engine_definition_name, t.engine_definition_version, t.engine_run_status, t.engine_custom_status,
	t.engine_wait_state, t.engine_pending_activity_tasks, t.engine_pending_inbox_items, t.engine_projection_state,
	t.engine_latest_history_id, t.engine_last_projected_history_id, t.engine_projection_updated_at,
	t.input_truncated, t.input_original_size_bytes, t.input_truncation_reason, t.output_truncated,
	t.output_original_size_bytes, t.output_truncation_reason`

// traceSortTime is the time that the trace lists order by: the start, or the time the
// server received the trace.
const traceSortTime = "COALESCE(t.start_time, t.server_received_at)"

// ListTracesFiltered implements store.Store.
//
// A search query matches, as a substring, a trace's trace_id, name, user_id or session
// external id, or the name or span_id of one of its spans. A query of 8 to 36 hex
// digits and dashes also matches the internal id (store.CanBePartOfID). Matching folds
// the case of ASCII letters only. Postgres also matches the words of trace names, user
// ids and span names by full-text search, which splits the text and the query into word
// stems: there "checkout_flow" matches the name "Checkout Flow", and "checkouts" matches
// "checkout"; here neither does. The results come in this order: traces with a field
// equal to the query, then traces with a field that contains it, then traces that match
// through a span only; newest first in each group.
//
//nolint:gocritic // hugeParam: store.Store takes TraceFilter by value.
func (s *Store) ListTracesFiltered(ctx context.Context, filter store.TraceFilter) (store.TraceSearchResult, error) {
	result := store.TraceSearchResult{}
	if err := filter.Validate(); err != nil {
		return result, err
	}

	where := []string{"t.project_id = @project_id"}
	args := []any{sql.Named("project_id", filter.Scope.ProjectID())}
	add := func(clause string, named ...any) {
		where = append(where, clause)
		args = append(args, named...)
	}

	query := strings.TrimSpace(filter.Query)
	// The console shows the internal id whole in the trace URL and in part in the list (#654).
	idEqual, idContains := "", ""
	if store.CanBePartOfID(query) {
		idEqual, idContains = " OR t.id = @query COLLATE NOCASE", ` OR t.id LIKE @pattern ESCAPE '\'`
	}
	if query != "" {
		add(`(t.trace_id LIKE @pattern ESCAPE '\'`+idContains+`
			OR t.name LIKE @pattern ESCAPE '\'
			OR t.user_id LIKE @pattern ESCAPE '\'
			OR sess.external_id LIKE @pattern ESCAPE '\'
			OR EXISTS (
				SELECT 1 FROM spans s
				WHERE s.trace_id = t.id AND s.project_id = t.project_id
				  AND (s.name LIKE @pattern ESCAPE '\' OR s.span_id LIKE @pattern ESCAPE '\')
			))`, sql.Named("query", query), sql.Named("pattern", containsPattern(query)))
	}

	// A session's traces are few, so with a session the session index drives the read.
	// The unary + keeps the status off the status index: with the statistics that Open
	// samples (analysis_limit), the traces without a session look like one session, the
	// two indexes rate alike, and the status index read every trace of the status: 62 ms
	// for a session's running traces among 100,000 traces, 0.3 ms with the + (#453).
	status := "t.status"
	if filter.SessionID != nil {
		status = "+t.status"
	}
	switch strings.ToLower(filter.Status) {
	case "running":
		add(status + " = 'running'")
	case "completed":
		add(status + " IN ('completed', 'ok')")
	case "failed", "error":
		add(status + " IN ('failed', 'error', 'cancelled')")
	}
	if filter.StartTimeFrom != nil {
		add(traceSortTime+" >= @start_from", sql.Named("start_from", filter.StartTimeFrom.UnixMicro()))
	}
	if filter.StartTimeTo != nil {
		add(traceSortTime+" <= @start_to", sql.Named("start_to", filter.StartTimeTo.UnixMicro()))
	}
	if filter.UserID != "" {
		add("t.user_id = @user_id", sql.Named("user_id", filter.UserID))
	}
	if filter.SessionID != nil {
		add("t.session_id = @session_id", sql.Named("session_id", *filter.SessionID))
	}
	if addEngineFilters(&filter, add) {
		// Only engine runs have the engine columns. The indexes on them hold engine runs
		// only, and SQLite uses such a partial index only when the query names its
		// condition.
		add("t.engine_run_id IS NOT NULL")
	}
	// A trace that failed has errors even before its rollup counts them.
	if filter.HasErrors != nil && *filter.HasErrors {
		add("(t.error_count > 0 OR t.status IN ('failed', 'error', 'cancelled'))")
	}
	// A trace that has not ended runs until now. The product is in SQL, where an
	// integer overflow becomes a REAL.
	if filter.MinDurationMs != nil {
		add("COALESCE(t.end_time, @now) - "+traceSortTime+" >= @min_duration_ms * 1000",
			sql.Named("now", time.Now().UnixMicro()), sql.Named("min_duration_ms", *filter.MinDurationMs))
	}

	from := "FROM traces t LEFT JOIN sessions sess ON sess.id = t.session_id AND sess.project_id = t.project_id"
	whereClause := strings.Join(where, " AND ")
	// The join finds at most one session per trace, so each trace counts once. Only the
	// search query reads the session. Without the join, the count of a status reads
	// idx_traces_status alone and no trace row: 6 ms for 90,000 traces in place of 27 ms.
	countFrom := "FROM traces t"
	if query != "" {
		countFrom = from
	}
	if err := s.read.QueryRowContext(ctx, "SELECT COUNT(*) "+countFrom+" WHERE "+whereClause, args...).Scan(&result.Total); err != nil {
		return result, fmt.Errorf("count traces: %w", err)
	}

	direction := "DESC"
	if filter.SortDir == store.SortDirectionAsc && query == "" {
		direction = "ASC"
	}
	orderBy := fmt.Sprintf("%[1]s %[2]s, t.id %[2]s", traceSortTime, direction)
	if query != "" {
		orderBy = `CASE
				WHEN t.trace_id = @query COLLATE NOCASE` + idEqual + ` OR t.name = @query COLLATE NOCASE
					OR t.user_id = @query COLLATE NOCASE OR sess.external_id = @query COLLATE NOCASE THEN 0
				WHEN t.trace_id LIKE @pattern ESCAPE '\'` + idContains + ` OR t.name LIKE @pattern ESCAPE '\'
					OR t.user_id LIKE @pattern ESCAPE '\' OR sess.external_id LIKE @pattern ESCAPE '\' THEN 1
				ELSE 2
			END, ` + orderBy
	}

	rows, err := s.read.QueryContext(ctx,
		"SELECT "+traceColumns+", sess.external_id "+from+" WHERE "+whereClause+
			" ORDER BY "+orderBy+" LIMIT @limit OFFSET @offset",
		append(args, sql.Named("limit", filter.Limit), sql.Named("offset", filter.Offset))...)
	if err != nil {
		return result, fmt.Errorf("query traces: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row platformsqlite.Trace
		var sessionExternalID *string
		if err := rows.Scan(append(traceFields(&row), &sessionExternalID)...); err != nil {
			return result, fmt.Errorf("scan trace: %w", err)
		}
		trace, err := traceFromRow(&row)
		if err != nil {
			return result, err
		}
		result.Traces = append(result.Traces, store.TraceRead{Trace: trace, SessionExternalID: sessionExternalID})
	}
	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("iterate traces: %w", err)
	}
	return result, nil
}

// addEngineFilters adds the filter's conditions on the engine columns, and reports
// whether the filter selects engine runs only.
func addEngineFilters(filter *store.TraceFilter, add func(clause string, named ...any)) bool {
	engineOnly := filter.EngineOnly
	equal := func(column string, value any) {
		add("t."+column+" = @"+column, sql.Named(column, value))
		engineOnly = true
	}
	if filter.EngineRunID != nil {
		equal("engine_run_id", *filter.EngineRunID)
	}
	if filter.EngineInstanceKey != "" {
		equal("engine_instance_key", filter.EngineInstanceKey)
	}
	if filter.EngineDefinitionName != "" {
		equal("engine_definition_name", filter.EngineDefinitionName)
	}
	if filter.EngineDefinitionVersion != "" {
		equal("engine_definition_version", filter.EngineDefinitionVersion)
	}
	if filter.EngineRunStatus != "" {
		equal("engine_run_status", strings.ToLower(strings.TrimSpace(filter.EngineRunStatus)))
	}
	if filter.EngineParentRunID != nil {
		equal("engine_parent_run_id", *filter.EngineParentRunID)
	}
	if filter.EngineRootRunID != nil {
		equal("engine_root_run_id", *filter.EngineRootRunID)
	}
	if filter.EngineChildKey != "" {
		equal("engine_child_key", filter.EngineChildKey)
	}
	if filter.EngineChildDepth != nil {
		equal("engine_child_depth", *filter.EngineChildDepth)
	}
	if filter.EngineProjectionState != "" {
		equal("engine_projection_state", strings.TrimSpace(filter.EngineProjectionState))
	}
	return engineOnly
}

// traceFields returns the scan destinations of traceColumns.
func traceFields(row *platformsqlite.Trace) []any {
	return []any{
		&row.ID, &row.ProjectID, &row.SessionID, &row.TraceID, &row.Name, &row.NameSource, &row.UserID, &row.Tags,
		&row.Environment, &row.Release, &row.Metadata, &row.Input, &row.Output, &row.Status, &row.StartTime, &row.EndTime,
		&row.ServerReceivedAt, &row.CreatedAt, &row.UpdatedAt, &row.Version, &row.DurationMs, &row.TotalSpans, &row.TotalCost,
		&row.TotalTokensIn, &row.TotalTokensOut, &row.ErrorCount, &row.SpanCostSum, &row.FailedSpans, &row.EngineRunID,
		&row.EngineParentRunID, &row.EngineRootRunID, &row.EngineChildKey, &row.EngineChildDepth, &row.EngineInstanceKey,
		&row.EngineDefinitionName, &row.EngineDefinitionVersion, &row.EngineRunStatus, &row.EngineCustomStatus,
		&row.EngineWaitState, &row.EnginePendingActivityTasks, &row.EnginePendingInboxItems, &row.EngineProjectionState,
		&row.EngineLatestHistoryID, &row.EngineLastProjectedHistoryID, &row.EngineProjectionUpdatedAt,
		&row.InputTruncated, &row.InputOriginalSizeBytes, &row.InputTruncationReason, &row.OutputTruncated,
		&row.OutputOriginalSizeBytes, &row.OutputTruncationReason,
	}
}
