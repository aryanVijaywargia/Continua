package sqlite_test

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/testutil"
)

// newBaseline returns a new file with the platform baseline, holding project 'p' with
// trace 't'.
func newBaseline(t *testing.T) *sql.DB {
	t.Helper()
	db := newFile(t)
	_, err := db.Exec(`
		INSERT INTO projects (id, name, created_at, updated_at) VALUES ('p', 'fixture', 0, 0);
		INSERT INTO traces (id, project_id, trace_id, server_received_at, created_at, updated_at)
		VALUES ('t', 'p', 'fixture', 0, 0, 0)`)
	require.NoError(t, err)
	return db
}

// pgOnlyTables are the Postgres tables the baseline leaves out.
var pgOnlyTables = []string{
	"payloads",                 // nothing reads or writes it
	"schema_migrations",        // golang-migrate's versions; Migrate keeps schema_versions
	"engine_schema_migrations", // the same, for the engine
}

// pgOnly lists the columns and indexes of the kept tables that the baseline leaves
// out, with the reason. The baseline also differs where the rules of
// db/schema/0001_init.sql say so: types, the STRICT tables, json_valid CHECKs, and no
// DEFAULT for ids (gen_random_uuid) and times (now).
var pgOnly = map[string]string{
	"column spans.thinking":           "nothing writes it",
	"column spans.thinking_truncated": "nothing writes it",
	"column spans.search_vector":      "SQLite keeps the search index in fts_meta (#614)",
	"column traces.search_vector":     "SQLite keeps the search index in fts_meta (#614)",
	"index spans (search_vector)":     "SQLite keeps the search index in fts_meta (#614)",
	"index traces (search_vector)":    "SQLite keeps the search index in fts_meta (#614)",

	"index ingest_batches (project_id, batch_key)":       "the unique key has these columns",
	"index traces (project_id, trace_id)":                "the unique key has these columns",
	"index spans (trace_id, span_id)":                    "the unique key has these columns",
	"index spans (trace_id)":                             "leads the unique key (trace_id, span_id)",
	"index sessions (project_id)":                        "leads the unique key (project_id, external_id)",
	"index span_events (trace_id)":                       "leads idx_span_events_trace_span",
	"index spans (project_id, type)":                     "no query filters spans by type",
	"index spans (trace_id, parent_span_id)":             "no query needs more than the unique key's trace_id",
	"index spans (start_time)":                           "no query reads spans by time across traces",
	"index traces (project_id, start_time DESC)":         "the trace lists order by COALESCE(start_time, server_received_at)",
	"index traces (project_id, server_received_at DESC)": "the trace lists order by COALESCE(start_time, server_received_at)",
	"index traces (project_id, session_id)":              "idx_traces_project_session adds the trace-list order to it (#450)",
	"index traces (project_id, status)":                  "idx_traces_status adds the trace-list order to it (#451)",
	"index span_events (event_ts)":                       "no query reads events by time across traces",

	// A new file has no sqlite_stat1, so the planner read a trace through these
	// (TestBaselineReadsATraceByTraceID).
	"index spans (project_id)":       "only the project-delete cascade needs it, and the planner picks it over the trace index",
	"index span_events (project_id)": "only the project-delete cascade needs it, and the planner picks it over the trace index",
}

// sqliteOnly lists the columns and indexes of the baseline that Postgres does not
// have, with the reason. Neither catalog names a column for an expression, so both
// schemas write "expression" in its place. Postgres has the project index since
// migration 000033 (#704).
var sqliteOnly = map[string]string{
	"index traces (project_id, session_id, expression DESC, id DESC)": "the order of the trace lists of a session (#450)",
	"index traces (project_id, status, expression DESC, id DESC)":     "the order of the trace lists of a status (#451)",
	"index traces (session_id) partial":                               "the delete of a session clears it from its traces (#770)",
	"column traces.span_cost_sum":                                     "the span triggers keep the totals incremental (#522)",
	"column traces.failed_spans":                                      "the span triggers keep the totals incremental (#522)",
	"column spans.engine_owned":                                       "the engine journal is only in SQLite (#455)",
}

// TestBaselineMatchesPostgres compares the columns, indexes and foreign keys of the
// baseline with the schema that the Postgres migrations build, so a change to one
// schema that the other lacks fails here while both stores exist (until #462).
func TestBaselineMatchesPostgres(t *testing.T) {
	t.Parallel()
	want := postgresSchema(t, testutil.TestDB(t))
	for key, reason := range pgOnly {
		_, ok := want[key]
		assert.Truef(t, ok, "pgOnly lists %q (%s), which the Postgres schema does not have", key, reason)
		delete(want, key)
	}
	// Postgres keeps what the old engine wrote there; SQLite never had it (#611).
	maps.DeleteFunc(want, func(key, _ string) bool {
		return strings.Contains(key, " traces") && strings.Contains(strings.ReplaceAll(key, "engine_run_id", ""), "engine_")
	})
	got := sqliteSchema(t, newBaseline(t))
	for key, reason := range sqliteOnly {
		_, ok := got[key]
		assert.Truef(t, ok, "sqliteOnly lists %q (%s), which the baseline does not have", key, reason)
		delete(got, key)
	}
	assert.Equal(t, want, got)
}

// postgresSchema describes the platform tables of pool in the baseline's types.
func postgresSchema(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	ctx := context.Background()
	described := map[string]string{}

	rows, err := pool.Query(ctx, `
		SELECT c.table_name, c.column_name, c.data_type, c.is_nullable = 'NO', COALESCE(c.column_default, '')
		FROM information_schema.columns AS c
		JOIN information_schema.tables AS t USING (table_schema, table_name)
		WHERE c.table_schema = 'public' AND t.table_type = 'BASE TABLE' AND NOT (c.table_name = ANY ($1))`,
		pgOnlyTables)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var table, column, pgType, pgDefault string
		var notNull bool
		require.NoError(t, rows.Scan(&table, &column, &pgType, &notNull, &pgDefault))
		described["column "+table+"."+column] = describeColumn(sqliteType(pgType), notNull, sqliteDefault(pgType, pgDefault))
	}
	require.NoError(t, rows.Err())

	rows, err = pool.Query(ctx, `
		SELECT t.relname, ix.indisunique, ix.indpred IS NOT NULL,
		       array_to_string(ARRAY(
		           SELECT COALESCE(a.attname, 'expression') || CASE WHEN ix.indoption[k.ord - 1] & 1 = 1 THEN ' DESC' ELSE '' END
		           FROM unnest(ix.indkey::int2[]) WITH ORDINALITY AS k(attnum, ord)
		           LEFT JOIN pg_attribute AS a ON a.attrelid = ix.indrelid AND a.attnum = k.attnum
		           ORDER BY k.ord), ', ')
		FROM pg_index AS ix
		JOIN pg_class AS t ON t.oid = ix.indrelid
		WHERE t.relnamespace = 'public'::regnamespace AND NOT ix.indisprimary AND NOT (t.relname = ANY ($1))`,
		pgOnlyTables)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var table, columns string
		var unique, partial bool
		require.NoError(t, rows.Scan(&table, &unique, &partial, &columns))
		described[describeIndex(table, unique, partial, columns)] = ""
	}
	require.NoError(t, rows.Err())

	rows, err = pool.Query(ctx, `
		SELECT cl.relname || '.' || a.attname, rf.relname || '.' || af.attname || ' ON DELETE ' ||
		       CASE c.confdeltype WHEN 'c' THEN 'CASCADE' WHEN 'n' THEN 'SET NULL' WHEN 'r' THEN 'RESTRICT'
		                          WHEN 'd' THEN 'SET DEFAULT' ELSE 'NO ACTION' END
		FROM pg_constraint AS c
		JOIN pg_class AS cl ON cl.oid = c.conrelid
		JOIN pg_class AS rf ON rf.oid = c.confrelid
		JOIN pg_attribute AS a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		JOIN pg_attribute AS af ON af.attrelid = c.confrelid AND af.attnum = c.confkey[1]
		WHERE c.contype = 'f' AND c.connamespace = 'public'::regnamespace AND NOT (cl.relname = ANY ($1))`,
		pgOnlyTables)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var column, references string
		require.NoError(t, rows.Scan(&column, &references))
		described["fk "+column] = references
	}
	require.NoError(t, rows.Err())
	return described
}

// sqliteSchema describes the platform tables of db. It leaves out the virtual table
// fts_meta and its shadow tables, the search index that Postgres keeps in the
// search_vector columns (#614), and the tables of the semantic index (#618) and of the
// payload index (#624), which only this store has.
func sqliteSchema(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	described := map[string]string{}

	rows, err := db.Query(`
		SELECT m.name, c.name, c.type, c."notnull", COALESCE(c.dflt_value, '')
		FROM sqlite_schema AS m, pragma_table_info(m.name) AS c
		WHERE m.name IN (SELECT name FROM pragma_table_list WHERE type = 'table')
		  AND m.name != 'schema_versions' AND m.name NOT LIKE 'span\_vec%' ESCAPE '\' AND m.name NOT LIKE 'fts\_payload%' ESCAPE '\'`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var table, column, columnType, columnDefault string
		var notNull bool
		require.NoError(t, rows.Scan(&table, &column, &columnType, &notNull, &columnDefault))
		described["column "+table+"."+column] = describeColumn(columnType, notNull, columnDefault)
	}
	require.NoError(t, rows.Err())

	rows, err = db.Query(`
		SELECT m.name, il."unique", il.partial,
		       (SELECT group_concat(COALESCE(x.name, 'expression') || iif(x."desc", ' DESC', ''), ', ' ORDER BY x.seqno)
		        FROM pragma_index_xinfo(il.name) AS x WHERE x.key)
		FROM sqlite_schema AS m, pragma_index_list(m.name) AS il
		WHERE m.name IN (SELECT name FROM pragma_table_list WHERE type = 'table')
		  AND m.name != 'schema_versions' AND m.name NOT LIKE 'span\_vec%' ESCAPE '\' AND m.name NOT LIKE 'fts\_payload%' ESCAPE '\' AND il.origin != 'pk'`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var table, columns string
		var unique, partial bool
		require.NoError(t, rows.Scan(&table, &unique, &partial, &columns))
		described[describeIndex(table, unique, partial, columns)] = ""
	}
	require.NoError(t, rows.Err())

	rows, err = db.Query(`
		SELECT m.name || '.' || f."from", f."table" || '.' || f."to" || ' ON DELETE ' || f.on_delete
		FROM sqlite_schema AS m, pragma_foreign_key_list(m.name) AS f
		WHERE m.name IN (SELECT name FROM pragma_table_list WHERE type = 'table')
		  AND m.name NOT LIKE 'span\_vec%' ESCAPE '\' AND m.name NOT LIKE 'fts\_payload%' ESCAPE '\'`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var column, references string
		require.NoError(t, rows.Scan(&column, &references))
		described["fk "+column] = references
	}
	require.NoError(t, rows.Err())
	return described
}

func describeColumn(columnType string, notNull bool, columnDefault string) string {
	described := columnType
	if notNull {
		described += " NOT NULL"
	}
	if columnDefault != "" {
		described += " DEFAULT " + columnDefault
	}
	return described
}

func describeIndex(table string, unique, partial bool, columns string) string {
	kind := "index"
	if unique {
		kind = "unique"
	}
	described := fmt.Sprintf("%s %s (%s)", kind, table, columns)
	if partial {
		described += " partial"
	}
	return described
}

// sqliteType maps a Postgres column type to its baseline type. A type with no mapping
// maps to itself, so it fails the comparison.
func sqliteType(pgType string) string {
	switch pgType {
	case "uuid", "text", "jsonb", "ARRAY":
		return "TEXT"
	case "timestamp with time zone", "bigint", "integer", "smallint", "boolean":
		return "INTEGER"
	case "numeric":
		return "REAL"
	}
	return pgType
}

// sqliteDefault maps a Postgres column default to the baseline's.
func sqliteDefault(pgType, pgDefault string) string {
	switch {
	case pgDefault == "gen_random_uuid()" || pgDefault == "now()":
		return "" // the store generates ids and binds times
	case pgType == "ARRAY" && pgDefault == "'{}'::text[]":
		return "'[]'"
	case pgDefault == "false":
		return "0"
	case pgDefault == "true":
		return "1"
	}
	value, _, _ := strings.Cut(pgDefault, "::")
	return value
}

// TestBaselineHasTheUpsertKeys runs the ON CONFLICT target of each upsert in
// db/platform/queries. SQLite rejects a target that matches no unique index.
func TestBaselineHasTheUpsertKeys(t *testing.T) {
	t.Parallel()
	db := newBaseline(t)
	tests := []struct{ query, insert string }{
		{"GetOrCreateProjectByName", `INSERT INTO projects (id, name, created_at, updated_at) VALUES (?, 'n', 0, 0)
			ON CONFLICT (name) DO NOTHING`},
		{"ClaimBatch", `INSERT INTO ingest_batches (id, project_id, batch_key, created_at) VALUES (?, 'p', 'k', 0)
			ON CONFLICT (project_id, batch_key) DO NOTHING`},
		{"UpsertSessionContext", `INSERT INTO sessions (id, project_id, external_id, created_at, updated_at) VALUES (?, 'p', 's', 0, 0)
			ON CONFLICT (project_id, external_id) DO NOTHING`},
		{"UpsertTrace", `INSERT INTO traces (id, project_id, trace_id, server_received_at, created_at, updated_at) VALUES (?, 'p', 'x', 0, 0, 0)
			ON CONFLICT (project_id, trace_id) DO NOTHING`},
		{"UpsertSpan", `INSERT INTO spans (id, project_id, trace_id, span_id, name, start_time, server_received_at, created_at, updated_at)
			VALUES (?, 'p', 't', 's', 'n', 0, 0, 0, 0)
			ON CONFLICT (trace_id, span_id) DO NOTHING`},
		{"InsertSpanEvent", `INSERT INTO span_events (id, project_id, trace_id, span_id, event_type, server_ingested_at, idempotency_key, created_at)
			VALUES (?, 'p', 't', 's', 'e', 0, 'k', 0)
			ON CONFLICT (project_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			// The first insert stores a row and the second, with a new id, conflicts.
			for i, want := range []int64{1, 0} {
				result, err := db.Exec(tt.insert, fmt.Sprintf("%s-%d", tt.query, i))
				require.NoError(t, err)
				stored, err := result.RowsAffected()
				require.NoError(t, err)
				assert.Equal(t, want, stored)
			}
		})
	}
}

// TestBaselineRejectsInvalidValues covers the STRICT tables, which fail a value of the
// wrong type where SQLite would otherwise store it as it came (#447), and the CHECKs.
func TestBaselineRejectsInvalidValues(t *testing.T) {
	t.Parallel()
	db := newBaseline(t)
	tests := []struct {
		name, column string
		value        any
	}{
		{"JSON bound as bytes is a BLOB", "metadata", []byte(`{"a":1}`)},
		{"a time.Time binds as text", "start_time", time.Now()},
		{"metadata that is not JSON", "metadata", "{"},
		{"tags that are not an array", "tags", `{"a":1}`},
		{"tags in JSON5, which json_type parses", "tags", "[1,]"},
		{"a name source out of range", "name_source", 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := db.Exec("UPDATE traces SET "+tt.column+" = ? WHERE id = 't'", tt.value)
			assert.Error(t, err)
		})
	}
}

// TestBaselineReadsATraceByTraceID checks the plan of the trace reads as the store
// issues them, on a new file without sqlite_stat1. With an index on project_id alone,
// SQLite read every span of the project for one trace.
func TestBaselineReadsATraceByTraceID(t *testing.T) {
	t.Parallel()
	db := newBaseline(t)
	tests := []struct{ query, plan string }{
		{"SELECT * FROM spans WHERE trace_id = ? AND project_id = ?\n" +
			"ORDER BY coalesce(start_time, server_received_at), sequence NULLS LAST",
			// The unique key (trace_id, span_id); autoindex 1 is the primary key.
			"SEARCH spans USING INDEX sqlite_autoindex_spans_2 (trace_id=?)"},
		{"SELECT * FROM span_events WHERE trace_id = ? AND project_id = ?\n" +
			"ORDER BY coalesce(event_ts, server_ingested_at), sequence NULLS LAST",
			"SEARCH span_events USING INDEX idx_span_events_trace_span (trace_id=?)"},
		// The foreign key action of a session delete (#770).
		{"UPDATE traces SET session_id = NULL WHERE session_id = ? AND ? IS NOT NULL",
			"SEARCH traces USING COVERING INDEX idx_traces_session (session_id=?)"},
	}
	for _, tt := range tests {
		// The first row of the plan is the table read; the sort follows it.
		var id, parent, notUsed int
		var plan string
		require.NoError(t, db.QueryRow("EXPLAIN QUERY PLAN "+tt.query, "t", "p").Scan(&id, &parent, &notUsed, &plan))
		assert.Equal(t, tt.plan, plan)
	}
}

// TestBaselineListsTracesInIndexOrder checks the plan of the trace lists in
// db/platform/queries/sqlite/traces.sql and of the status filter in search.go on a new
// file: each reads its page from an index in list order, with no sort.
func TestBaselineListsTracesInIndexOrder(t *testing.T) {
	t.Parallel()
	db := newBaseline(t)
	tests := []struct{ where, read string }{
		{"t.project_id = ?1", "SEARCH t USING INDEX idx_traces_project_time (project_id=?)"},
		{"t.session_id = ?2 AND t.project_id = ?1", "SEARCH t USING INDEX idx_traces_project_session (project_id=? AND session_id=?)"},
		{"t.project_id = ?1 AND t.status = 'running'", "SEARCH t USING INDEX idx_traces_status (project_id=? AND status=?)"},
	}
	for _, tt := range tests {
		for _, direction := range []string{"DESC", "ASC"} {
			query := "SELECT t.*, s.external_id FROM traces t\n" +
				"LEFT JOIN sessions s ON s.id = t.session_id AND s.project_id = t.project_id\n" +
				"WHERE " + tt.where + "\n" +
				fmt.Sprintf("ORDER BY COALESCE(t.start_time, t.server_received_at) %[1]s, t.id %[1]s LIMIT 50", direction)
			rows, err := db.Query("EXPLAIN QUERY PLAN "+query, "p", "s")
			require.NoError(t, err)
			var plan []string
			for rows.Next() {
				var id, parent, notUsed int
				var detail string
				require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
				plan = append(plan, detail)
			}
			require.NoError(t, rows.Err())
			require.NoError(t, rows.Close())
			assert.Equal(t, []string{tt.read, "SEARCH s USING INDEX sqlite_autoindex_sessions_1 (id=?) LEFT-JOIN"}, plan, query)
		}
	}
}

// TestBaselineCountsASessionsStatusFromTheSessionIndex checks the plan of a status and
// session filter in search.go with the statistics that Open samples (analysis_limit) at
// 100,000 traces, half of them without a session. The sample of the session index then
// sees one session, and the session and status indexes rate alike. Without the unary +
// on the status, the count read idx_traces_status: every running trace (#453).
func TestBaselineCountsASessionsStatusFromTheSessionIndex(t *testing.T) {
	t.Parallel()
	db := newBaseline(t)
	_, err := db.Exec(`ANALYZE;
		DELETE FROM sqlite_stat1;
		INSERT INTO sqlite_stat1 (tbl, idx, stat) VALUES
			('traces', 'idx_traces_project_session', '100000 1001 1001 1 1'),
			('traces', 'idx_traces_project_time', '100000 1001 1 1'),
			('traces', 'idx_traces_status', '100000 1001 1001 1 1');
		ANALYZE sqlite_schema`)
	require.NoError(t, err)

	var id, parent, notUsed int
	var plan string
	require.NoError(t, db.QueryRow("EXPLAIN QUERY PLAN SELECT COUNT(*) FROM traces t "+
		"WHERE t.project_id = ?1 AND +t.status = 'running' AND t.session_id = ?2", "p", "s").
		Scan(&id, &parent, &notUsed, &plan))
	assert.Equal(t, "SEARCH t USING INDEX idx_traces_project_session (project_id=? AND session_id=?)", plan)
}

// TestBaselineBumpsTraceVersionOnSpanWrite covers the triggers that replace the
// Postgres version trigger. An upsert that updates fires only the UPDATE trigger.
func TestBaselineBumpsTraceVersionOnSpanWrite(t *testing.T) {
	t.Parallel()
	db := newBaseline(t)
	upsert := `INSERT INTO spans (id, project_id, trace_id, span_id, name, start_time, server_received_at, created_at, updated_at)
		VALUES (?, 'p', 't', 's', 'n', 0, 0, ?, ?)
		ON CONFLICT (trace_id, span_id) DO UPDATE SET updated_at = excluded.updated_at`
	for i, writtenAt := range []int64{10, 20} {
		_, err := db.Exec(upsert, fmt.Sprintf("s-%d", i), writtenAt, writtenAt)
		require.NoError(t, err)
		var version int
		var updatedAt int64
		require.NoError(t, db.QueryRow("SELECT version, updated_at FROM traces WHERE id = 't'").Scan(&version, &updatedAt))
		assert.Equal(t, 2+i, version)
		assert.Equal(t, writtenAt, updatedAt)
	}
}

// TestBaselineStoresCosts is #373: NUMERIC(12,6) on Postgres stored a cost of
// 0.0000004 as 0 and failed on 2,000,000.
func TestBaselineStoresCosts(t *testing.T) {
	t.Parallel()
	db := newBaseline(t)
	costs := []float64{0.0000004, 2_000_000}
	for i, cost := range costs {
		_, err := db.Exec(`INSERT INTO spans (id, project_id, trace_id, span_id, name, start_time, server_received_at, created_at, updated_at, total_cost)
			VALUES (?, 'p', 't', ?, 'n', 0, 0, 0, 0, ?)`, fmt.Sprintf("s-%d", i), fmt.Sprintf("span-%d", i), cost)
		require.NoError(t, err)
	}
	_, err := db.Exec("UPDATE traces SET total_cost = (SELECT sum(total_cost) FROM spans WHERE trace_id = 't') WHERE id = 't'")
	require.NoError(t, err)

	var stored []float64
	rows, err := db.Query("SELECT total_cost FROM spans WHERE trace_id = 't' ORDER BY span_id")
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var cost float64
		require.NoError(t, rows.Scan(&cost))
		stored = append(stored, cost)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, costs, stored)
	var total float64
	require.NoError(t, db.QueryRow("SELECT total_cost FROM traces WHERE id = 't'").Scan(&total))
	assert.InDelta(t, 2_000_000.0000004, total, 1e-9)
}
