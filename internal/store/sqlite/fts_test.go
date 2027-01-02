package sqlite_test

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/db/schema"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// The tests of fts_meta, the keyword index of the search (#614).

// ftsRows returns the rows of fts_meta as kind, name, status_message and ids: the trace
// rows first, by their negated trace rowid, then the span rows.
func ftsRows(t *testing.T, db *sql.DB) [][4]any {
	t.Helper()
	rows, err := db.Query("SELECT kind, name, status_message, ids FROM fts_meta ORDER BY kind DESC, rowid")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var got [][4]any
	for rows.Next() {
		var row [4]any
		require.NoError(t, rows.Scan(&row[0], &row[1], &row[2], &row[3]))
		got = append(got, row)
	}
	require.NoError(t, rows.Err())
	return got
}

// fts_meta is in step with the traces and spans after each write transaction, also one
// that updates the rows it inserted, or that follows a delete: a new row can then take
// the rowid of a deleted one.
func TestFTSMetaFollowsWrites(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s := openStore(t, path)
	db := openFile(t, path)
	projectID := testutil.CreateProject(t, s).ID

	var trace store.Trace
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		session, err := tx.UpsertSessionContext(ctx, projectID, "sess-9", store.SessionContextParams{})
		if err != nil {
			return err
		}
		trace, err = tx.UpsertTrace(ctx, &store.UpsertTraceParams{
			ProjectID: projectID, TraceID: "t-1", Name: testutil.Ptr("Émile checkout"), UserID: testutil.Ptr("alice"),
			SessionID: &session.ID, Status: "running",
		})
		return err
	}))
	span := store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "s-1", Name: "charge card", Type: "tool", Status: "failed",
		StatusMessage: testutil.Ptr("card declined"), Level: "default", StartTime: t0Time(),
	}
	testutil.UpsertSpan(t, s, &span)
	assert.Equal(t, [][4]any{
		{"trace", "Émile checkout", nil, "t-1 alice sess-9"},
		{"span", "charge card", "card declined", "s-1"},
	}, ftsRows(t, db))

	testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "t-1", Name: testutil.Ptr("refund")})
	span.Name, span.StatusMessage = "charge wallet", testutil.Ptr("wallet empty")
	testutil.UpsertSpan(t, s, &span)
	assert.Equal(t, [][4]any{
		{"trace", "refund", nil, "t-1 alice sess-9"},
		{"span", "charge wallet", "wallet empty", "s-1"},
	}, ftsRows(t, db))

	require.NoError(t, s.DeleteProject(ctx, projectID))
	assert.Empty(t, ftsRows(t, db))

	projectID = testutil.CreateProject(t, s).ID
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		for _, name := range []string{"draft", "final"} {
			trace, err := tx.UpsertTrace(ctx, &store.UpsertTraceParams{
				ProjectID: projectID, TraceID: "t-2", Name: &name, Status: "running",
			})
			if err != nil {
				return err
			}
			if err := tx.UpsertSpan(ctx, &store.UpsertSpanParams{
				ProjectID: projectID, TraceID: trace.ID, SpanID: "s-2", Name: name, Type: "tool", Status: "running",
				Level: "default", StartTime: t0Time(),
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	assert.Equal(t, [][4]any{{"trace", "final", nil, "t-2"}, {"span", "final", nil, "s-2"}}, ftsRows(t, db))
}

// Each write transaction indexes its new rows, so the statement must search for them, also
// with the statistics of a large file: with these, SQLite once read every span of the file.
func TestIndexNewRowsReadsOnlyNewRows(t *testing.T) {
	t.Parallel()
	db := openFile(t, filepath.Join(t.TempDir(), "continua.db"))
	db.SetMaxOpenConns(1)
	require.NoError(t, sqlite.Migrate(context.Background(), db, "platform", schema.Platform))
	_, err := db.Exec(`
		ANALYZE;
		DELETE FROM sqlite_stat1;
		INSERT INTO sqlite_stat1 (tbl, idx, stat) VALUES
			('traces', 'sqlite_autoindex_traces_1', '850 1'), ('traces', 'sqlite_autoindex_traces_2', '850 850 1'),
			('spans', 'sqlite_autoindex_spans_1', '92839 1'), ('spans', 'sqlite_autoindex_spans_2', '92839 14 1');
		ANALYZE sqlite_schema;`)
	require.NoError(t, err)
	source, err := os.ReadFile("../../../db/platform/queries/sqlite/search.sql")
	require.NoError(t, err)
	_, query, found := strings.Cut(string(source), "-- name: IndexNewRows :exec\n")
	require.True(t, found)
	query, _, _ = strings.Cut(query, ";\n")
	// The comment of the query stands before it.
	plan := queryPlan(t, db, query[strings.Index(query, "INSERT INTO"):])
	assert.Contains(t, plan, "SEARCH s USING INTEGER PRIMARY KEY (rowid>?)")
	assert.Contains(t, plan, "SEARCH t USING INTEGER PRIMARY KEY (rowid>?)")
}

// queryPlan returns the steps of the plan of a query.
func queryPlan(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN " + query)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var plan []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	return plan
}

// FTS5 writes its memory to the file before a rowid below the last one, so a batch of new
// traces, whose rowids are negated, must not become a segment each (#826).
func TestIndexNewRowsWritesOneSegment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s, db := openStore(t, path), openFile(t, path)
	segments := func() (n int) {
		require.NoError(t, db.QueryRow("SELECT count(DISTINCT segid) FROM fts_meta_idx").Scan(&n))
		return n
	}
	before := segments()
	project, err := s.CreateProject(ctx, "p")
	require.NoError(t, err)
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		for i := range 3 {
			if _, err := tx.UpsertTrace(ctx, &store.UpsertTraceParams{
				ProjectID: project.ID, TraceID: fmt.Sprintf("t-%d", i), Status: "running", StartTime: testutil.Ptr(t0Time()),
			}); err != nil {
				return err
			}
		}
		return nil
	}))
	assert.Equal(t, 1, segments()-before)
}

// openFileBefore returns a file with the migrations that come before this one.
func openFileBefore(t *testing.T, migration string) *sql.DB {
	t.Helper()
	names, err := fs.Glob(schema.Platform, "*.sql")
	require.NoError(t, err)
	earlier := fstest.MapFS{}
	for _, name := range names[:slices.Index(names, migration)] {
		body, err := fs.ReadFile(schema.Platform, name)
		require.NoError(t, err)
		earlier[name] = &fstest.MapFile{Data: body}
	}
	db := openFile(t, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, sqlite.Migrate(context.Background(), db, "platform", earlier))
	return db
}

// insertEarlierSpan writes a span named n with the columns that each version of the file
// has: the query of the store needs the latest one.
func insertEarlierSpan(t *testing.T, db *sql.DB, trace *platformsqlite.Trace, spanID string) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO spans (id, project_id, trace_id, span_id, name, type, status, level, start_time,
			server_received_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'n', 'default', 'running', 'default', ?5, ?5, ?5, ?5)`,
		uuid.NewString(), trace.ProjectID.String(), trace.ID.String(), spanID, t0)
	require.NoError(t, err)
}

// The migration indexes the traces and spans that a file had before it.
func TestFTSMetaBackfill(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openFileBefore(t, "0006_fts_meta.sql")
	q := platformsqlite.New(db)
	projectID := createProject(t, q, "p", t0).ID
	session := createSession(t, q, projectID, "sess-9", t0)
	params := traceParams(projectID, "t-1", t0)
	params.Name, params.UserID, params.SessionID = testutil.Ptr("checkout"), testutil.Ptr("alice"), &session.ID
	trace := upsertTrace(t, q, params)
	insertEarlierSpan(t, db, &trace, "s-1")
	upsertTrace(t, q, traceParams(projectID, "t-2", t0))

	require.NoError(t, sqlite.Migrate(ctx, db, "platform", schema.Platform))
	assert.Equal(t, [][4]any{
		{"trace", nil, nil, "t-2"},
		{"trace", "checkout", nil, "t-1 alice sess-9"},
		{"span", "n", nil, "s-1"},
	}, ftsRows(t, db))
}

// A span that a file had before the engine's mark (#455) is not the engine's: ingest still
// changes it, and the index follows.
func TestEngineSpansMigration(t *testing.T) {
	t.Parallel()
	db := openFileBefore(t, "0008_engine_spans.sql")
	q := platformsqlite.New(db)
	projectID, trace := newTrace(t, q)
	insertEarlierSpan(t, db, &trace, "s-1")
	require.NoError(t, q.IndexNewRows(context.Background()))

	require.NoError(t, sqlite.Migrate(context.Background(), db, "platform", schema.Platform))
	params := spanParams(projectID, trace.ID, "s-1", t0)
	params.Name = "later"
	span := upsertSpan(t, q, params)
	assert.Equal(t, "later", span.Name)
	assert.Zero(t, span.EngineOwned)
	assert.Equal(t, [][4]any{{"trace", nil, nil, "t"}, {"span", "later", nil, "s-1"}}, ftsRows(t, db))
}

// The columns of the old engine go (#611), and the trace of a run keeps its payloads and
// the run that it belongs to.
func TestDropOldEngineColumnsMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openFileBefore(t, "0015_drop_old_engine_columns.sql")
	q := platformsqlite.New(db)
	projectID, trace := newTrace(t, q)
	runID := newID()
	input := `{"text":"` + strings.Repeat("x", 100_000) + `"}`
	_, err := db.ExecContext(ctx, "UPDATE traces SET engine_run_id = ?, input = ? WHERE id = ?", runID, input, trace.ID)
	require.NoError(t, err)

	require.NoError(t, sqlite.Migrate(ctx, db, "platform", schema.Platform))
	row, err := q.GetTrace(ctx, platformsqlite.GetTraceParams{ID: trace.ID, ProjectID: projectID})
	require.NoError(t, err)
	want := trace
	want.EngineRunID, want.Input = &runID, &input
	assert.Equal(t, want, row.Trace)
	var left int
	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT count(*) FROM pragma_table_info('traces') WHERE name LIKE 'engine_%' AND name <> 'engine_run_id'").Scan(&left))
	assert.Zero(t, left)
}

// A thread that a file had before its sources were known (#702) goes with the trace that it
// is about.
func TestAIThreadSourcesMigration(t *testing.T) {
	t.Parallel()
	db := openFileBefore(t, "0009_ai_thread_sources.sql")
	projectID, trace := newTrace(t, platformsqlite.New(db))
	for _, scope := range [][2]string{{"trace", trace.ID.String()}, {"project", ""}} {
		_, err := db.Exec(`
			INSERT INTO ai_threads (id, project_id, scope_kind, scope_id, title, created_at, updated_at)
			VALUES (?, ?, ?, ?, '', ?5, ?5)`, uuid.NewString(), projectID.String(), scope[0], scope[1], t0)
		require.NoError(t, err)
	}

	require.NoError(t, sqlite.Migrate(context.Background(), db, "platform", schema.Platform))
	_, err := db.Exec("DELETE FROM traces WHERE id = ?", trace.ID.String())
	require.NoError(t, err)
	var left string
	require.NoError(t, db.QueryRow("SELECT group_concat(scope_kind) FROM ai_threads").Scan(&left))
	assert.Equal(t, "project", left)
}

// Both searches rank the rows whose words match by bm25, and the span search marks the
// matched words of its snippet.
func TestSearchRanksByBM25(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStore(t, filepath.Join(t.TempDir(), "continua.db"))
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)
	seed := func(traceID, traceName string, start time.Time, span store.UpsertSpanParams) {
		trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID, TraceID: traceID, Name: &traceName, StartTime: &start,
		})
		span.ProjectID, span.TraceID, span.Type, span.Status, span.Level, span.StartTime =
			projectID, trace.ID, "default", "failed", "default", start
		testutil.UpsertSpan(t, s, &span)
	}
	// The newer rows match the query once in more words, so they rank lower.
	seed("t-1", "timeout retry", t0Time(), store.UpsertSpanParams{
		SpanID: "s-1", Name: "timeout", StatusMessage: testutil.Ptr("timeout after 30 seconds"),
	})
	seed("t-2", "a long trace name with one timeout among many other words", t0Time().Add(time.Minute), store.UpsertSpanParams{
		SpanID: "s-2", Name: "fetch",
		StatusMessage: testutil.Ptr("the upstream service answered slowly and then a timeout ended the long request"),
	})
	// A part of a word matches without a whole word: no snippet, and last.
	seed("t-3", "other", t0Time().Add(2*time.Minute), store.UpsertSpanParams{SpanID: "abc-timeoutx-1", Name: "other"})

	traces, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: scope, Query: "timeout", ByRank: true, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{"t-1", "t-2", "t-3"}, traceExternalIDs(traces.Traces))

	spans, err := s.SearchSpans(ctx, store.SpanSearch{Scope: scope, Query: "TIMEOUT", Limit: 10})
	require.NoError(t, err)
	require.Len(t, spans, 3)
	got := make([][2]any, len(spans))
	for i := range spans {
		got[i] = [2]any{spans[i].SpanID, spans[i].Snippet}
	}
	assert.Equal(t, [][2]any{
		{"s-1", testutil.Ptr("«timeout»")},
		{"s-2", testutil.Ptr("the upstream service answered slowly and then a «timeout» ended the long…")},
		{"abc-timeoutx-1", (*string)(nil)},
	}, got)
}

// Without ByRank, each group of equal matches is newest first, also when an older trace
// has a better rank: the console refreshes its search and shows a new trace on top.
func TestSearchListsEachGroupNewestFirst(t *testing.T) {
	t.Parallel()
	s := openStore(t, filepath.Join(t.TempDir(), "continua.db"))
	projectID := testutil.CreateProject(t, s).ID
	at := t0Time()
	for _, group := range []struct{ id, traceName, spanName string }{
		{"exact", "timeout", "fetch"},
		{"contains", "timeout retry", "fetch"},
		{"span", "other", "timeout"},
	} {
		// The longer id of the newer trace and its span gives them the lower rank.
		for _, id := range []string{group.id, group.id + " with a longer id than the older trace"} {
			at = at.Add(time.Minute)
			trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
				ProjectID: projectID, TraceID: id, Name: &group.traceName, StartTime: &at,
			})
			testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
				ProjectID: projectID, TraceID: trace.ID, SpanID: id, Name: group.spanName, Type: "default",
				Status: "completed", Level: "default", StartTime: at,
			})
		}
	}
	result, err := s.ListTracesFiltered(context.Background(), store.TraceFilter{Scope: store.BoundScope(projectID), Query: "timeout", Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"exact with a longer id than the older trace", "exact",
		"contains with a longer id than the older trace", "contains",
		"span with a longer id than the older trace", "span",
	}, traceExternalIDs(result.Traces))
}

// An exported file has its trace in fts_meta before any server writes to it.
func TestExportTraceIndexesTheTrace(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := openStore(t, filepath.Join(dir, "continua.db"))
	projectID := testutil.CreateProject(t, s).ID
	// The exported rows get other rowids than they have in the store.
	for _, id := range []string{"t-1", "t-2"} {
		trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: id, Name: testutil.Ptr("checkout " + id)})
		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: projectID, TraceID: trace.ID, SpanID: "s-" + id, Name: "charge", Type: "tool", Status: "completed",
			Level: "default", StartTime: t0Time(),
		})
	}
	dest := filepath.Join(dir, "export.db")
	_, err := s.ExportTrace(context.Background(), "t-2", dest)
	require.NoError(t, err)
	assert.Equal(t, [][4]any{
		{"trace", "checkout t-2", nil, "t-2"},
		{"span", "charge", nil, "s-t-2"},
	}, ftsRows(t, openFile(t, dest)))
}

// A query is words, never FTS5 syntax, so no query fails.
func TestSearchTakesAnyQuery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStore(t, filepath.Join(t.TempDir(), "continua.db"))
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "t-1", Name: testutil.Ptr(`say "hi" NOT now`)})
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "s-1", Name: "a OR b", Type: "default", Status: "running",
		Level: "default", StartTime: t0Time(),
	})

	// The tokenizer drops the characters that are not letters or digits, so "say*" is
	// the word "say" and "(" no word.
	matches := map[string]bool{
		`"hi"`: true, `say "hi`: true, "NOT": true, "a OR b": true, "say*": true, "^say": true,
		"name:say": false, "NEAR(a b)": false, "(": false, "+": false, `\`: false,
	}
	for query, match := range matches {
		traces, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: scope, Query: query, Limit: 10})
		require.NoError(t, err, query)
		assert.Equal(t, match, len(traces.Traces) == 1, query)
		_, err = s.SearchSpans(ctx, store.SpanSearch{Scope: scope, Query: query, Limit: 10})
		require.NoError(t, err, query)
	}
}

func traceExternalIDs(traces []store.TraceRead) []string {
	ids := make([]string, len(traces))
	for i := range traces {
		ids[i] = traces[i].TraceID
	}
	return ids
}
