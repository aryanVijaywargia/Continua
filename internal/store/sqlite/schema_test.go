package sqlite_test

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// TestBaselineHasTheUpsertKeys runs the ON CONFLICT target of each upsert in
// db/platform/queries/sqlite. SQLite rejects a target that matches no unique index.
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

// TestBaselineBumpsTraceVersionOnSpanWrite covers the triggers that raise the
// version of a trace. An upsert that updates fires only the UPDATE trigger.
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

// TestBaselineStoresCosts is #373: a column with a fixed scale stored a cost of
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
