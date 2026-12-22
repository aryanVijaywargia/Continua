package pg

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// ListTracesFiltered returns traces matching the filter criteria.
// Supports full-text search on trace name, user_id, and span names, and a substring
// match on the trace's ids and name and on its spans' names, status messages and ids.
// Results are ordered by relevance when a search query is provided.
//
//nolint:gocritic // Pass-by-value keeps this immutable and avoids accidental caller mutation.
func (s *Store) ListTracesFiltered(ctx context.Context, filter store.TraceFilter) (store.TraceSearchResult, error) {
	result := store.TraceSearchResult{}
	conditions, err := filter.Validate()
	if err != nil {
		return result, err
	}

	// Build the base query
	var whereClauses []string
	var args []any
	argNum := 1
	fromClause := "FROM traces t LEFT JOIN sessions sess ON sess.id = t.session_id AND sess.project_id = t.project_id"

	// Enforce the resolved read scope in SQL: a scope sees exactly one project.
	whereClauses = append(whereClauses, fmt.Sprintf("t.project_id = $%d::uuid", argNum))
	args = append(args, filter.Scope.ProjectID())
	argNum++

	// Trim whitespace from query - per spec, whitespace-only queries should be ignored
	searchQuery := strings.TrimSpace(filter.Query)
	hasSearchQuery := searchQuery != ""
	searchArgNum := 0

	// Full-text search query - searches both trace fields and span names
	if hasSearchQuery {
		searchArgNum = argNum
		fromClause = fmt.Sprintf("%s CROSS JOIN (SELECT plainto_tsquery('english', $%d) AS search_query) q", fromClause, searchArgNum)
		// The console shows the internal id whole in the trace URL and in part in the
		// list (#654). Only a query that can be a part of a UUID reads it. The text of a
		// uuid is lower case, and LIKE on it is cheaper than ILIKE.
		idMatch := ""
		if store.CanBePartOfID(searchQuery) {
			idMatch = fmt.Sprintf("OR t.id::text LIKE lower($%d)", searchArgNum+1)
		}
		// Search generated FTS vectors plus ID-style fields that operators paste
		// from related screens.
		// Use EXISTS for efficient span search with proper project scoping
		whereClauses = append(whereClauses, fmt.Sprintf(`(
			t.search_vector @@ q.search_query
			OR t.trace_id ILIKE $%[1]d
			%[2]s
			OR COALESCE(t.name, '') ILIKE $%[1]d
			OR COALESCE(t.user_id, '') ILIKE $%[1]d
			OR COALESCE(sess.external_id, '') ILIKE $%[1]d
			OR EXISTS (
				SELECT 1 FROM spans s
				WHERE s.trace_id = t.id
				AND s.project_id = t.project_id
				AND (
					s.search_vector @@ q.search_query
					OR COALESCE(s.name, '') ILIKE $%[1]d
					OR s.status_message ILIKE $%[1]d
					OR s.span_id ILIKE $%[1]d
				)
			)
		)`, searchArgNum+1, idMatch))
		args = append(args, searchQuery, "%"+escapeLike(searchQuery)+"%")
		argNum += 2
	}

	// Status filter (case-insensitive mapping)
	if filter.Status != "" {
		status := strings.ToLower(filter.Status)
		// Map API status values to database values
		switch status {
		case "running":
			whereClauses = append(whereClauses, fmt.Sprintf("t.status = $%d", argNum))
			args = append(args, "running")
			argNum++
		case "completed":
			// Include 'ok' as an alias for completed per spec
			whereClauses = append(whereClauses, "(t.status = 'completed' OR t.status = 'ok')")
		case "failed", "error":
			// Accept both "failed" and "error" to match FAILED status
			// Also include "cancelled" as a failed state per spec
			whereClauses = append(whereClauses, "(t.status = 'failed' OR t.status = 'error' OR t.status = 'cancelled')")
		}
	}

	// Time range filters
	// Use COALESCE(start_time, server_received_at) for time filtering
	if filter.StartTimeFrom != nil {
		whereClauses = append(whereClauses, fmt.Sprintf("COALESCE(t.start_time, t.server_received_at) >= $%d", argNum))
		args = append(args, *filter.StartTimeFrom)
		argNum++
	}
	if filter.StartTimeTo != nil {
		whereClauses = append(whereClauses, fmt.Sprintf("COALESCE(t.start_time, t.server_received_at) <= $%d", argNum))
		args = append(args, *filter.StartTimeTo)
		argNum++
	}

	// User ID filter
	if filter.UserID != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("t.user_id = $%d", argNum))
		args = append(args, filter.UserID)
		argNum++
	}

	if filter.EngineInstanceKey != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_instance_key = $%d", argNum))
		args = append(args, filter.EngineInstanceKey)
		argNum++
	}

	if filter.EngineRunID != nil {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_run_id = $%d", argNum))
		args = append(args, *filter.EngineRunID)
		argNum++
	}

	if filter.EngineDefinitionName != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_definition_name = $%d", argNum))
		args = append(args, filter.EngineDefinitionName)
		argNum++
	}

	if filter.EngineDefinitionVersion != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_definition_version = $%d", argNum))
		args = append(args, filter.EngineDefinitionVersion)
		argNum++
	}

	if filter.EngineRunStatus != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_run_status = $%d", argNum))
		args = append(args, strings.ToLower(strings.TrimSpace(filter.EngineRunStatus)))
		argNum++
	}

	if filter.EngineParentRunID != nil {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_parent_run_id = $%d", argNum))
		args = append(args, *filter.EngineParentRunID)
		argNum++
	}

	if filter.EngineRootRunID != nil {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_root_run_id = $%d", argNum))
		args = append(args, *filter.EngineRootRunID)
		argNum++
	}

	if filter.EngineChildKey != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_child_key = $%d", argNum))
		args = append(args, filter.EngineChildKey)
		argNum++
	}

	if filter.EngineChildDepth != nil {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_child_depth = $%d", argNum))
		args = append(args, *filter.EngineChildDepth)
		argNum++
	}

	if filter.EngineProjectionState != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("t.engine_projection_state = $%d", argNum))
		args = append(args, strings.TrimSpace(filter.EngineProjectionState))
		argNum++
	}

	if filter.EngineOnly {
		whereClauses = append(whereClauses, "t.engine_run_id IS NOT NULL")
	}

	// Session ID filter
	if filter.SessionID != nil {
		whereClauses = append(whereClauses, fmt.Sprintf("t.session_id = $%d", argNum))
		args = append(args, *filter.SessionID)
		argNum++
	}

	// A trace that failed has errors even before its rollup counts them.
	if filter.HasErrors != nil && *filter.HasErrors {
		whereClauses = append(whereClauses, "(t.error_count > 0 OR t.status IN ('failed', 'error', 'cancelled'))")
	}

	// Duration filter
	// Duration = end_time - start_time (or now() - start_time for running traces)
	if filter.MinDurationMs != nil {
		whereClauses = append(whereClauses,
			fmt.Sprintf("EXTRACT(EPOCH FROM (COALESCE(t.end_time, now()) - COALESCE(t.start_time, t.server_received_at))) * 1000 >= $%d", argNum))
		args = append(args, *filter.MinDurationMs)
	}

	onTrace, onSpan := conditionsSQL(conditions, &args)
	argNum = len(args) + 1
	whereClauses = append(whereClauses, onTrace...)
	if len(onSpan) > 0 {
		whereClauses = append(whereClauses, hasSpan(onSpan))
	}

	whereClause := strings.Join(whereClauses, " AND ")

	// The only join of a table is to the session of a trace, by its primary key, so no trace
	// has two rows here. A DISTINCT made Postgres sort them all (#319).
	countQuery := fmt.Sprintf(`SELECT COUNT(*) %s WHERE %s`, fromClause, whereClause)

	err = s.pool.QueryRow(ctx, countQuery, args...).Scan(&result.Total)
	if err != nil {
		return result, fmt.Errorf("count traces: %w", err)
	}

	// Build ORDER BY clause
	// If search query is provided, order by relevance with time tie-breaker
	// Trace matches must rank higher than span-only matches.
	var orderByClause string
	var rankingSelectClause string
	ranked := hasSearchQuery && !filter.Unranked
	const sortTimeSelectClause = ", COALESCE(t.start_time, t.server_received_at) AS sort_time"
	if ranked {
		traceRankExpr := "ts_rank(t.search_vector, q.search_query)"
		spanRankExpr := `COALESCE((
				SELECT MAX(ts_rank(s.search_vector, q.search_query))
				FROM spans s
				WHERE s.trace_id = t.id AND s.project_id = t.project_id
			), 0)`

		rankingSelectClause = fmt.Sprintf(`,
			CASE WHEN %s > 0 THEN 1 ELSE 0 END AS trace_match_priority,
			GREATEST(%s, %s) AS combined_rank
		`, traceRankExpr, traceRankExpr, spanRankExpr)
		orderByClause = "trace_match_priority DESC, combined_rank DESC, sort_time DESC, t.id DESC"
	} else {
		sortDirectionSQL := "DESC"
		idDirectionSQL := "DESC"
		if filter.SortDir == store.SortDirectionAsc {
			sortDirectionSQL = "ASC"
			idDirectionSQL = "ASC"
		}
		orderByClause = fmt.Sprintf("sort_time %s, t.id %s", sortDirectionSQL, idDirectionSQL)
	}

	if filter.After != nil {
		whereClause += fmt.Sprintf(" AND (COALESCE(t.start_time, t.server_received_at), t.id) < ($%d, $%d)", argNum, argNum+1)
		args = append(args, filter.After.StartedAt, filter.After.ID)
		argNum += 2
	}

	// Main query with limit and offset
	limitArg := argNum
	offsetArg := argNum + 1

	selectQuery := fmt.Sprintf(`
		SELECT t.id, t.project_id, t.session_id, t.trace_id, t.name, t.user_id, t.tags, t.environment, t.release,
		       t.metadata, t.input, t.output, t.status, t.start_time, t.end_time, t.server_received_at, t.duration_ms, t.total_spans, t.total_cost,
		       t.error_count, t.version, t.created_at, t.updated_at, t.search_vector, t.total_tokens_in, t.total_tokens_out,
		       t.engine_run_id, t.engine_definition_name, t.engine_definition_version, t.engine_projection_state,
		       t.engine_latest_history_id, t.engine_last_projected_history_id, t.engine_projection_updated_at, t.engine_instance_key,
		       t.engine_run_status, t.engine_custom_status, t.engine_wait_state, t.engine_pending_activity_tasks, t.engine_pending_inbox_items,
		       t.engine_parent_run_id, t.engine_root_run_id, t.engine_child_key, t.engine_child_depth,
		       t.input_truncated, t.input_original_size_bytes, t.input_truncation_reason,
		       t.output_truncated, t.output_original_size_bytes, t.output_truncation_reason,
		       sess.external_id AS session_external_id%s%s
		%s
		WHERE %s
		ORDER BY %s
		LIMIT $%d OFFSET $%d
	`, rankingSelectClause, sortTimeSelectClause, fromClause, whereClause, orderByClause, limitArg, offsetArg)

	args = append(args, filter.Limit, filter.Offset)

	rows, err := s.pool.Query(ctx, selectQuery, args...)
	if err != nil {
		return result, fmt.Errorf("query traces: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var trace platform.Trace
		var sessionExternalID *string
		var traceMatchPriority int
		var combinedRank float32
		var sortTime time.Time

		scanArgs := []any{
			&trace.ID, &trace.ProjectID, &trace.SessionID, &trace.TraceID, &trace.Name, &trace.UserID,
			&trace.Tags, &trace.Environment, &trace.Release, &trace.Metadata, &trace.Input, &trace.Output,
			&trace.Status, &trace.StartTime, &trace.EndTime, &trace.ServerReceivedAt, &trace.DurationMs,
			&trace.TotalSpans, &trace.TotalCost, &trace.ErrorCount, &trace.Version, &trace.CreatedAt,
			&trace.UpdatedAt, &trace.SearchVector, &trace.TotalTokensIn, &trace.TotalTokensOut,
			&trace.EngineRunID, &trace.EngineDefinitionName, &trace.EngineDefinitionVersion, &trace.EngineProjectionState,
			&trace.EngineLatestHistoryID, &trace.EngineLastProjectedHistoryID, &trace.EngineProjectionUpdatedAt, &trace.EngineInstanceKey,
			&trace.EngineRunStatus, &trace.EngineCustomStatus, &trace.EngineWaitState, &trace.EnginePendingActivityTasks, &trace.EnginePendingInboxItems,
			&trace.EngineParentRunID, &trace.EngineRootRunID, &trace.EngineChildKey, &trace.EngineChildDepth,
			&trace.InputTruncated, &trace.InputOriginalSizeBytes, &trace.InputTruncationReason,
			&trace.OutputTruncated, &trace.OutputOriginalSizeBytes, &trace.OutputTruncationReason,
			&sessionExternalID,
		}
		if ranked {
			scanArgs = append(scanArgs, &traceMatchPriority, &combinedRank)
		}
		scanArgs = append(scanArgs, &sortTime)

		err := rows.Scan(scanArgs...)
		if err != nil {
			return result, fmt.Errorf("scan trace: %w", err)
		}
		result.Traces = append(result.Traces, store.TraceRead{Trace: traceFromRow(&trace), SessionExternalID: sessionExternalID})
	}

	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("iterate traces: %w", err)
	}

	return result, nil
}

// SearchesPlainWords implements store.Store.
func (s *Store) SearchesPlainWords() bool { return false }

// SearchSpans implements store.Store. A span matches when its name and status message
// together have the query's word stems, or when its name, status message or span_id
// contains the query (ILIKE). search_vector indexes the name only, so the stems of a
// status message are computed per span; few spans have one. The snippet is ts_headline
// over the name and status message, which marks the stems of the query between « and »;
// a span that matched by ILIKE only gets the text without marks. Spans rank by ts_rank
// of the name, then newest first.
//
//nolint:gocritic // hugeParam: store.Store takes SpanSearch by value.
func (s *Store) SearchSpans(ctx context.Context, search store.SpanSearch) ([]store.SpanMatch, error) {
	conditions, err := search.Validate()
	if err != nil {
		return nil, err
	}
	if search.InPayloads {
		return nil, store.ErrNoPayloadStore
	}
	query := strings.TrimSpace(search.Query)
	if query == "" {
		return nil, nil
	}
	args := []any{search.Scope.ProjectID(), query, "%" + escapeLike(query) + "%", search.Limit, search.Offset}
	onTrace, onSpan := conditionsSQL(conditions, &args)
	where := append([]string{
		"s.project_id = $1",
		`(s.search_vector @@ q.query
			OR (s.status_message IS NOT NULL AND to_tsvector('english', s.name || ' ' || s.status_message) @@ q.query)
			OR s.name ILIKE $3 OR s.status_message ILIKE $3 OR s.span_id ILIKE $3)`,
	}, append(onTrace, onSpan...)...)
	orderBy := "s.start_time DESC, s.id DESC"
	if !search.Unranked {
		orderBy = "ts_rank(s.search_vector, q.query) DESC, " + orderBy
	}
	rows, err := s.pool.Query(ctx, `
		SELECT s.id, s.trace_id, s.span_id, s.name, s.type, s.status, s.status_message, s.model, s.provider,
		       s.start_time, s.duration_ms,
		       ts_headline('english', concat_ws(' ', s.name, s.status_message), q.query,
		                   'StartSel=«, StopSel=», MaxWords=12, MinWords=4')
		FROM spans s
		JOIN traces t ON t.id = s.trace_id
		CROSS JOIN plainto_tsquery('english', $2) AS q(query)
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY `+orderBy+`
		LIMIT $4 OFFSET $5`, args...)
	if err != nil {
		return nil, fmt.Errorf("search spans: %w", err)
	}
	defer rows.Close()
	var matches []store.SpanMatch
	for rows.Next() {
		var m store.SpanMatch
		if err := rows.Scan(&m.ID, &m.TraceID, &m.SpanID, &m.Name, &m.Type, &m.Status, &m.StatusMessage, &m.Model,
			&m.Provider, &m.StartTime, &m.DurationMs, &m.Snippet); err != nil {
			return nil, fmt.Errorf("scan span: %w", err)
		}
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate spans: %w", err)
	}
	return matches, nil
}

// likeEscaper makes a search string match only itself inside a LIKE pattern, where
// '%' and '_' are wildcards and '\' is the default escape character.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func escapeLike(s string) string {
	return likeEscaper.Replace(s)
}
