package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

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
// A search query matches a trace in two ways. fts_meta finds the query's words in the
// trace's name, trace_id, user_id or session external id, or in the name, status message
// or span_id of one of its spans: "checkout_flow" matches the name "Checkout Flow", and
// "émile" matches "Émile". There is no stemmer, so "checkouts" does not match
// "checkout", where Postgres matches word stems. And the query matches, as a substring
// whose ASCII letters fold case, the trace's trace_id, name, user_id or session external
// id, or the name, status message or span_id of one of its spans: a pasted part of an id
// still finds its trace. A query of 8 to 36 hex digits and dashes also matches the
// internal id (store.CanBePartOfID). The results come in this order: traces with a field
// equal to the query, then traces with a field that contains it or whose own words match,
// then traces that match through a span only. Each group is newest first, so a list that
// refreshes shows a new trace at the top of its group; with filter.ByRank, it is in bm25
// order.
//
//nolint:gocritic // hugeParam: store.Store takes TraceFilter by value.
func (s *Store) ListTracesFiltered(ctx context.Context, filter store.TraceFilter) (store.TraceSearchResult, error) {
	result := store.TraceSearchResult{}
	conditions, err := filter.Validate()
	if err != nil {
		return result, err
	}

	where := []string{"t.project_id = @project_id"}
	args := []any{sql.Named("project_id", filter.Scope.ProjectID())}
	add := func(clause string, named ...any) {
		where = append(where, clause)
		args = append(args, named...)
	}

	with := ""
	from := "FROM traces t LEFT JOIN sessions sess ON sess.id = t.session_id AND sess.project_id = t.project_id"
	query := strings.TrimSpace(filter.Query)
	// The console shows the internal id whole in the trace URL and in part in the list (#654).
	idEqual, idContains := "", ""
	if store.CanBePartOfID(query) {
		idEqual, idContains = " OR t.id = @query COLLATE NOCASE", ` OR t.id LIKE @pattern ESCAPE '\'`
	}
	if query != "" {
		// hits holds each trace whose own row or a span's row has every word, whether the
		// trace's own row matched, and with ByRank its best rank. The columns of an FTS5 table
		// have no type, and SQLite joins on an untyped column without an index: each trace
		// would scan every hit. The CAST gives the column a type.
		rank := ""
		if filter.ByRank {
			rank = ", min(rank) AS rank"
		}
		with = `WITH hits AS (
				SELECT CAST(trace_rowid AS INTEGER) AS trace_rowid, max(kind = 'trace') AS on_trace` + rank + `
				FROM fts_meta WHERE fts_meta MATCH @match GROUP BY trace_rowid
			) `
		from += " LEFT JOIN hits h ON h.trace_rowid = t.rowid"
		add(`(h.trace_rowid IS NOT NULL
			OR t.trace_id LIKE @pattern ESCAPE '\'`+idContains+`
			OR t.name LIKE @pattern ESCAPE '\'
			OR t.user_id LIKE @pattern ESCAPE '\'
			OR sess.external_id LIKE @pattern ESCAPE '\'
			OR EXISTS (
				SELECT 1 FROM spans s
				WHERE s.trace_id = t.id AND s.project_id = t.project_id
				  AND (s.name LIKE @pattern ESCAPE '\' OR s.status_message LIKE @pattern ESCAPE '\'
				    OR s.span_id LIKE @pattern ESCAPE '\')
			))`, sql.Named("query", query), sql.Named("pattern", containsPattern(query)), sql.Named("match", ftsQuery(query)))
	}

	if filter.Near != nil {
		// Each trace counts once, by the nearest of its own document and its spans' ones.
		with = `WITH near AS MATERIALIZED (
				SELECT d.trace_rowid, min(vec_distance_cosine(v.embedding, @near)) AS distance
				FROM span_vec_docs d CROSS JOIN span_vec v ON v.doc_id = d.doc_id
				WHERE d.project_id = @project_id GROUP BY d.trace_rowid
			) `
		from = "FROM near CROSS JOIN traces t ON t.rowid = near.trace_rowid LEFT JOIN sessions sess ON sess.id = t.session_id AND sess.project_id = t.project_id"
		args = append(args, sql.Named("near", vecBlob(filter.Near)))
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
	onTrace, onSpan := conditionsSQL(conditions, &args)
	where = append(where, onTrace...)
	if len(onSpan) > 0 {
		where = append(where, hasSpan(onSpan))
	}

	whereClause := strings.Join(where, " AND ")
	// The joins find at most one session and one hit per trace, so each trace counts
	// once. Only the search query reads them. Without the session join, the count of a
	// status reads idx_traces_status alone and no trace row: 6 ms for 90,000 traces in
	// place of 27 ms.
	countFrom := "FROM traces t"
	if query != "" || filter.Near != nil {
		countFrom = from
	}
	if err := s.read.QueryRowContext(ctx, with+"SELECT COUNT(*) "+countFrom+" WHERE "+whereClause, args...).Scan(&result.Total); err != nil {
		return result, fmt.Errorf("count traces: %w", err)
	}

	ranked := query != "" && !filter.Unranked
	direction := "DESC"
	if filter.SortDir == store.SortDirectionAsc && !ranked {
		direction = "ASC"
	}
	orderBy := fmt.Sprintf("%[1]s %[2]s, t.id %[2]s", traceSortTime, direction)
	if filter.Near != nil {
		orderBy = "near.distance, " + orderBy
	}
	if ranked {
		if filter.ByRank {
			orderBy = "h.rank NULLS LAST, " + orderBy
		}
		orderBy = `CASE
				WHEN t.trace_id = @query COLLATE NOCASE` + idEqual + ` OR t.name = @query COLLATE NOCASE
					OR t.user_id = @query COLLATE NOCASE OR sess.external_id = @query COLLATE NOCASE THEN 0
				WHEN h.on_trace OR t.trace_id LIKE @pattern ESCAPE '\'` + idContains + ` OR t.name LIKE @pattern ESCAPE '\'
					OR t.user_id LIKE @pattern ESCAPE '\' OR sess.external_id LIKE @pattern ESCAPE '\' THEN 1
				ELSE 2
			END, ` + orderBy
	}
	if filter.After != nil {
		whereClause += " AND (" + traceSortTime + ", t.id) < (@after_time, @after_id)"
		args = append(args, sql.Named("after_time", filter.After.StartedAt.UnixMicro()), sql.Named("after_id", filter.After.ID))
	}

	rows, err := s.read.QueryContext(ctx,
		with+"SELECT "+traceColumns+", sess.external_id "+from+" WHERE "+whereClause+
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

// ftsQuery returns the fts_meta query of a search query: each of its words as a phrase,
// so a row matches when it has every word. A word is split at punctuation and symbols, as
// the tokenizer splits the indexed text, so "user_1" is the phrase "user 1". A word
// without a letter or digit is an empty phrase, which FTS5 skips; a query of such words
// matches no row.
//
// Words with the same tokens, such as "Step," and "step", are there once: bm25 scores each
// phrase in each row, so 50 copies of three common words took 8 s on 100,000 traces. The
// tokens that repeat inside a word stay, because "10.10.10.10" must not match each "10".
func ftsQuery(query string) string {
	words := strings.Fields(query)
	for i, word := range words {
		tokens := strings.FieldsFunc(word, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) })
		words[i] = strings.Join(tokens, " ")
	}
	slices.SortFunc(words, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	words = slices.CompactFunc(words, strings.EqualFold)
	return `"` + strings.Join(words, `" "`) + `"`
}

// ftsTokens returns the fts_payload query of a search query: each of its tokens once. A
// token is a run of letters, numbers and marks, as the unicode61 tokenizer splits the
// indexed text. fts_payload keeps no positions (detail=none), so it has no phrases: a token
// that FTS5 split again would be refused, and "user_1" matches a row with "user" and "1"
// anywhere.
func ftsTokens(query string) string {
	tokens := strings.FieldsFunc(query, func(r rune) bool {
		return !unicode.In(r, unicode.L, unicode.N, unicode.M, unicode.Co)
	})
	slices.SortFunc(tokens, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	tokens = slices.CompactFunc(tokens, strings.EqualFold)
	return `"` + strings.Join(tokens, `" "`) + `"`
}

// ftsError returns err, as an ErrInvalidQuery when FTS5 refused the query.
func ftsError(err error) error {
	if err != nil && strings.Contains(err.Error(), "fts5:") {
		return fmt.Errorf("%w: %w", store.ErrInvalidQuery, err)
	}
	return err
}

// SearchesPlainWords implements store.Store.
func (s *Store) SearchesPlainWords() bool { return true }

// SearchSpans implements store.Store. fts_meta finds the query's words in a span's name,
// status message or span_id, and ranks the spans by bm25. The query also matches one of
// the three as a substring whose ASCII letters fold case: "timeout" matches
// "ReadTimeoutError", and a pasted part of an id finds its span. Such a span has no
// snippet and ranks after the spans whose words match. Ties go to the newest span. With
// search.InPayloads, fts_payload finds the words in the payload text instead, with no
// substring match and no snippet.
//
//nolint:gocritic // hugeParam: store.Store takes SpanSearch by value.
func (s *Store) SearchSpans(ctx context.Context, search store.SpanSearch) ([]store.SpanMatch, error) {
	conditions, err := search.Validate()
	if err != nil {
		return nil, err
	}
	query := strings.TrimSpace(search.Query)
	if query == "" && search.Near == nil {
		return nil, nil
	}
	args := []any{
		sql.Named("project_id", search.Scope.ProjectID()),
		sql.Named("limit", search.Limit),
		sql.Named("offset", search.Offset),
	}
	var with, from, snippet, orderBy string
	switch {
	case search.Near != nil:
		args = append(args, sql.Named("near", vecBlob(search.Near)))
		// The vectors are the inner loop, so a filter drops a span before its vector is read.
		from = `(SELECT doc_id FROM span_vec_docs WHERE project_id = @project_id) AS d
			CROSS JOIN spans s ON s.rowid = d.doc_id
			CROSS JOIN traces t ON t.id = s.trace_id
			CROSS JOIN span_vec v ON v.doc_id = d.doc_id`
		snippet, orderBy = "NULL", "vec_distance_cosine(v.embedding, @near), s.start_time DESC, s.id DESC"
	case search.InPayloads:
		args = append(args, sql.Named("match", ftsTokens(query)), sql.Named("redacted", payloadForm(search.PayloadsRedacted)))
		// The index holds no text, so the caller makes the snippets. A document past the
		// cursor can be one of an index of the other form, which a delete left behind.
		with = `WITH found AS MATERIALIZED (
				SELECT d.span_rowid, f.rank FROM fts_payload f
				CROSS JOIN fts_payload_docs d ON d.span_rowid = f.rowid
				WHERE fts_payload MATCH @match AND d.project_id = @project_id AND d.stale = 0
				  AND d.span_rowid <= (SELECT spans_through FROM fts_payload_state WHERE project_id = @project_id AND redacted = @redacted)
			) `
		from = `found
			CROSS JOIN spans s ON s.rowid = found.span_rowid
			CROSS JOIN traces t ON t.id = s.trace_id`
		snippet, orderBy = "NULL", "s.start_time DESC, s.id DESC"
		if !search.Unranked {
			orderBy = "found.rank, " + orderBy
		}
	default:
		args = append(args, sql.Named("match", ftsQuery(query)), sql.Named("pattern", containsPattern(query)))
		// found holds each matching span once: the spans whose words match, then those that
		// only contain the query. The CROSS JOINs keep it the outer loop. With 43 filters or
		// more, SQLite expected so few rows from spans that it read all of the hits for each
		// span, and the search did not end. The LIKE reads fts_meta, because its rows are
		// smaller than those of spans, which hold the payloads.
		with = `WITH hits AS MATERIALIZED (
				SELECT CAST(span_rowid AS INTEGER) AS span_rowid, rank, snippet(fts_meta, -1, '«', '»', '…', 12) AS snippet
				FROM fts_meta WHERE fts_meta MATCH @match AND kind = 'span'
			), found AS MATERIALIZED (
				SELECT span_rowid, rank, snippet FROM hits
				UNION ALL
				SELECT CAST(span_rowid AS INTEGER), NULL, NULL FROM fts_meta
				WHERE kind = 'span' AND rowid NOT IN (SELECT span_rowid FROM hits)
				  AND (name LIKE @pattern ESCAPE '\' OR status_message LIKE @pattern ESCAPE '\' OR ids LIKE @pattern ESCAPE '\')
			) `
		from = `found
			CROSS JOIN spans s ON s.rowid = found.span_rowid
			CROSS JOIN traces t ON t.id = s.trace_id`
		snippet, orderBy = "found.snippet", "s.start_time DESC, s.id DESC"
		if !search.Unranked {
			orderBy = "found.rank NULLS LAST, " + orderBy
		}
	}
	onTrace, onSpan := conditionsSQL(conditions, &args)
	where := append(append([]string{"s.project_id = @project_id"}, onTrace...), onSpan...)
	rows, err := s.read.QueryContext(ctx, with+`
		SELECT s.id, s.trace_id, s.span_id, s.name, s.type, s.status, s.status_message, s.model, s.provider,
		       s.start_time, s.duration_ms, `+snippet+`
		FROM `+from+`
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY `+orderBy+`
		LIMIT @limit OFFSET @offset`, args...)
	if err != nil {
		return nil, fmt.Errorf("search spans: %w", ftsError(err))
	}
	defer func() { _ = rows.Close() }()
	var matches []store.SpanMatch
	for rows.Next() {
		var m store.SpanMatch
		var startTime int64
		if err := rows.Scan(&m.ID, &m.TraceID, &m.SpanID, &m.Name, &m.Type, &m.Status, &m.StatusMessage, &m.Model,
			&m.Provider, &startTime, &m.DurationMs, &m.Snippet); err != nil {
			return nil, fmt.Errorf("scan span: %w", err)
		}
		m.StartTime = fromMicros(startTime)
		matches = append(matches, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate spans: %w", ftsError(err))
	}
	return matches, nil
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
