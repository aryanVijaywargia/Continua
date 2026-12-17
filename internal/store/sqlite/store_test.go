package sqlite_test

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
	"github.com/continua-ai/continua/internal/testutil"
)

// The tests of the store on SQLite that the store.Store contract tests in
// internal/store do not cover: the file, the locks, and the write load.

func openStore(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	return s
}

// ingestBatch runs one ingest batch on s as the ingest service does, without its
// retries, so that a lock conflict fails the test.
func ingestBatch(ctx context.Context, s store.Store, projectID uuid.UUID, req *ingest.IngestRequest) error {
	processor := ingest.NewProcessor(s)
	if err := processor.Validate(req); err != nil {
		return err
	}
	return s.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.ClaimBatch(ctx, projectID, req.BatchKey, "hash"); err != nil {
			return err
		}
		_, err := processor.ProcessBatch(ctx, tx, projectID, req)
		return err
	})
}

// A path may hold the characters of a URI, and a second store opens the file that the
// first one migrated. The write connection enforces the foreign keys: deleting a
// project deletes its rows.
func TestOpenSharesTheFileAndCascades(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a?b#c%d e.db")
	first := openStore(t, path)
	second := openStore(t, path)
	_, err := os.Stat(path)
	require.NoError(t, err)

	project, err := first.CreateProject(ctx, "p")
	require.NoError(t, err)
	var traceID uuid.UUID
	require.NoError(t, second.WithTx(ctx, func(tx store.Tx) error {
		trace, err := tx.UpsertTrace(ctx, &store.UpsertTraceParams{ProjectID: project.ID, TraceID: "t", Status: "running"})
		traceID = trace.ID
		return err
	}))
	_, err = first.GetTrace(ctx, store.BoundScope(project.ID), traceID)
	require.NoError(t, err)

	require.NoError(t, second.DeleteProject(ctx, project.ID))
	_, err = first.GetTrace(ctx, store.BoundScope(project.ID), traceID)
	require.ErrorIs(t, err, store.ErrNotFound)
	require.ErrorIs(t, first.DeleteProject(ctx, project.ID), store.ErrNotFound)
}

// OpenReadOnly reads a file that the server migrated, while the server has it open too,
// and writes nothing: no file where there is none, no row, no migration. It refuses a
// file whose schema version is not this binary's.
func TestOpenReadOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()

	missing := filepath.Join(dir, "missing.db")
	_, err := sqlite.OpenReadOnly(ctx, missing)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.NoFileExists(t, missing)

	path := filepath.Join(dir, "continua.db")
	server := openStore(t, path)
	project, err := server.CreateProject(ctx, "p")
	require.NoError(t, err)

	reader, err := sqlite.OpenReadOnly(ctx, path)
	require.NoError(t, err)
	found, err := reader.GetProjectByName(ctx, "p")
	require.NoError(t, err)
	assert.Equal(t, project.ID, found.ID)
	_, err = reader.GetOrCreateProjectByName(ctx, "new")
	require.ErrorIs(t, err, sqlite.ErrReadOnly)
	require.ErrorIs(t, reader.WithTx(ctx, func(store.Tx) error { return nil }), sqlite.ErrReadOnly)
	require.NoError(t, reader.Close())
	_, err = server.GetProjectByName(ctx, "new")
	require.ErrorIs(t, err, store.ErrNotFound)

	db := openFile(t, path)
	for _, tc := range []struct {
		shift     int
		wantErrIs error
	}{
		{shift: 1, wantErrIs: sqlite.ErrSchemaTooNew},
		{shift: -2, wantErrIs: sqlite.ErrSchemaTooOld},
	} {
		_, err := db.Exec("UPDATE schema_versions SET version = version + ? WHERE component = 'platform'", tc.shift)
		require.NoError(t, err)
		_, err = sqlite.OpenReadOnly(ctx, path)
		require.ErrorIs(t, err, tc.wantErrIs)
	}
}

// A reader creates the -wal and -shm files of a closed file and removes them at close.
// In a read-only directory it cannot, and OpenReadOnly says so.
func TestOpenReadOnly_InAReadOnlyDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that the test user cannot write")
	}
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "continua.db")
	server, err := sqlite.Open(context.Background(), path)
	require.NoError(t, err)
	require.NoError(t, server.Close())

	reader, err := sqlite.OpenReadOnly(context.Background(), path)
	require.NoError(t, err)
	_, err = reader.GetProjectByName(context.Background(), "p")
	require.ErrorIs(t, err, store.ErrNotFound)
	require.NoError(t, reader.Close())
	require.NoFileExists(t, path+"-shm")
	require.NoFileExists(t, path+"-wal")

	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { require.NoError(t, os.Chmod(dir, 0o700)) })

	_, err = sqlite.OpenReadOnly(context.Background(), path)
	require.ErrorContains(t, err, dir+" is read-only")
}

// Open creates the file's directory, as $CONTINUA_HOME on the first start, readable by
// its owner only (#453).
func TestOpenCreatesTheDirectory(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "home", "nested")
	openStore(t, filepath.Join(dir, "continua.db"))
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}
}

// The file and its WAL and shared-memory files hold the user's traces: only the owner may
// read them, also in a home that other users can list, such as a Docker volume (#453).
// A file that exists keeps its mode.
func TestOpenCreatesTheFilesForTheOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix file modes")
	}
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o755))
	path := filepath.Join(dir, "continua.db")
	s := openStore(t, path)
	testutil.CreateProject(t, s) // a write, so the WAL holds a commit

	for _, file := range []string{path, path + "-wal", path + "-shm"} {
		info, err := os.Stat(file)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), file)
	}

	shared := filepath.Join(dir, "shared.db")
	require.NoError(t, os.WriteFile(shared, nil, 0o640))
	require.NoError(t, os.Chmod(shared, 0o640))
	openStore(t, shared)
	info, err := os.Stat(shared)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())
}

// RepairTraceTotals recomputes, from the spans, the totals of every trace that a write
// outside the span triggers left wrong, and then each trace's rollup (#522).
func TestRepairTraceTotals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s := openStore(t, path)
	projectID := testutil.CreateProject(t, s).ID
	start := t0Time()
	for i, status := range []string{"completed", "failed", "running"} {
		traceID := fmt.Sprint("trace-", i)
		require.NoError(t, ingestBatch(ctx, s, projectID, &ingest.IngestRequest{
			BatchKey: traceID,
			Traces:   []ingest.TraceInput{{TraceID: traceID, StartTime: &start}},
			Spans: []ingest.SpanInput{
				{TraceID: traceID, SpanID: "a", Name: "a", StartTime: start, Status: &status,
					PromptTokens: testutil.Ptr[int64](3), CompletionTokens: testutil.Ptr[int64](2), TotalCost: testutil.Ptr(0.25)},
				{TraceID: traceID, SpanID: "b", Name: "b", StartTime: start, TotalCost: testutil.Ptr(0.5)},
			},
		}))
	}
	listTraces := func() []store.TraceRead {
		traces, err := s.ListTraces(ctx, store.BoundScope(projectID), 10, 0, store.SortDirectionAsc)
		require.NoError(t, err)
		return traces
	}
	want := listTraces()
	require.Len(t, want, 3)

	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	_, err = db.ExecContext(ctx, `UPDATE traces SET total_spans = 99, total_tokens_in = 0, total_tokens_out = 0,
		span_cost_sum = 7, failed_spans = 5, total_cost = 7, error_count = 5`)
	require.NoError(t, err)
	require.NotEqual(t, want, listTraces())

	repaired, err := s.RepairTraceTotals(ctx)
	require.NoError(t, err)
	assert.Equal(t, 3, repaired)
	assert.Equal(t, want, listTraces())
}

// The repair's token totals stop at the INTEGER maximum, as the span triggers' do.
// Its SUM failed on an integer overflow (#382).
func TestRepairTraceTotals_TokenTotalsStopAtTheMaximum(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStore(t, filepath.Join(t.TempDir(), "continua.db"))
	projectID := testutil.CreateProject(t, s).ID
	traceID := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "huge-tokens"}).ID
	for _, spanID := range []string{"a", "b"} {
		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: projectID, TraceID: traceID, SpanID: spanID, Name: spanID,
			Type: "llm", Status: "completed", Level: "default", StartTime: t0Time(),
			PromptTokens: testutil.Ptr[int64](1 << 62), CompletionTokens: testutil.Ptr[int64](1),
		})
	}

	_, err := s.RepairTraceTotals(ctx)
	require.NoError(t, err)
	trace := testutil.TraceByExternalID(t, s, projectID, "huge-tokens")
	assert.Equal(t, int64(math.MaxInt64), trace.TotalTokensIn)
	assert.Equal(t, int64(2), trace.TotalTokensOut)
}

// A store that opens the file through a symbolic link shares its locks and its write gate
// with one that opens the file itself: they share the data.
func TestLocksFollowSymlinks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	direct := openStore(t, path)
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "continua.db")
	require.NoError(t, os.Symlink(path, link))
	linked := openStore(t, link)
	_, err := linked.GetOrCreateProjectByName(ctx, "linked")
	require.NoError(t, err)

	unlock, locked, err := linked.TryLock(ctx, 1)
	require.NoError(t, err)
	require.True(t, locked)
	_, locked, err = direct.TryLock(ctx, 1)
	require.NoError(t, err)
	assert.False(t, locked)
	unlock()
	unlock, locked, err = direct.TryLock(ctx, 1)
	require.NoError(t, err)
	require.True(t, locked)
	unlock()

	entries, err := os.ReadDir(linkDir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "every lock file must be next to the real file")
}

// Lock waits for the holder of the lock, or until its context ends.
func TestLockWaitsForTheHolder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	first, second := openStore(t, path), openStore(t, path)
	unlock, err := first.Lock(ctx, 1)
	require.NoError(t, err)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = second.Lock(cancelled, 1)
	require.ErrorIs(t, err, context.Canceled)

	var released atomic.Bool
	taken := make(chan error, 1)
	go func() {
		unlock, err := second.Lock(ctx, 1)
		if err == nil {
			assert.True(t, released.Load(), "two holders")
			unlock()
		}
		taken <- err
	}()
	released.Store(true)
	unlock()
	require.NoError(t, <-taken)
}

// TryLock has one holder across the stores, as across processes, that open one file.
func TestTryLockHasOneHolderAcrossStores(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	first, second := openStore(t, path), openStore(t, path)

	unlock, locked, err := first.TryLock(ctx, 1)
	require.NoError(t, err)
	require.True(t, locked)
	_, locked, err = second.TryLock(ctx, 1)
	require.NoError(t, err)
	assert.False(t, locked)
	otherKey, locked, err := second.TryLock(ctx, 2)
	require.NoError(t, err)
	assert.True(t, locked, "another key is free")
	otherKey()

	unlock()
	unlock, locked, err = second.TryLock(ctx, 1)
	require.NoError(t, err)
	assert.True(t, locked)
	unlock()
}

// Writers in several processes (here, stores) that share a file take turns at the
// write gate: none waits out busy_timeout or gets SQLITE_BUSY, though half of the
// batches write to one trace.
func TestConcurrentIngestFromManyStoresHasNoConflict(t *testing.T) {
	t.Parallel()
	const stores, clientsPerStore, batches = 4, 4, 10
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	project, err := openStore(t, path).CreateProject(ctx, "p")
	require.NoError(t, err)
	start := t0Time()

	var wg sync.WaitGroup
	errs := make(chan error, stores*clientsPerStore*batches)
	for i := range stores {
		s := openStore(t, path)
		for c := range clientsPerStore {
			wg.Go(func() {
				for b := range batches {
					traceID := "shared"
					if b%2 == 1 {
						traceID = fmt.Sprintf("own-%d-%d", i, c)
					}
					spanID := fmt.Sprintf("%d-%d-%d", i, c, b)
					errs <- ingestBatch(ctx, s, project.ID, &ingest.IngestRequest{
						BatchKey: spanID,
						Traces:   []ingest.TraceInput{{TraceID: traceID, StartTime: &start}},
						Spans: []ingest.SpanInput{{
							TraceID: traceID, SpanID: spanID, Name: "s", StartTime: start, PromptTokens: testutil.Ptr[int64](1),
						}},
					})
				}
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	s := openStore(t, path)
	traces, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: store.BoundScope(project.ID), Query: "shared", Limit: 1})
	require.NoError(t, err)
	require.Len(t, traces.Traces, 1)
	shared := traces.Traces[0]
	const sharedSpans = stores * clientsPerStore * batches / 2
	assert.Equal(t, testutil.Ptr[int32](sharedSpans), shared.TotalSpans)
	assert.Equal(t, int64(sharedSpans), shared.TotalTokensIn)
}

// A trace that grows to 50,000 spans, one span per batch, as an OTLP simple span
// processor sends them: a batch's rollup does not slow down as the trace grows, and the
// totals stay exact (#522). Spans 500 to 49,499 go in with one INSERT, which fires the
// same span triggers, so that the test runs in seconds under the race detector, which
// CI uses: 50,000 batches there take minutes.
func TestRollupCostDoesNotGrowWithTheTrace(t *testing.T) {
	t.Parallel()
	const spans, window = 50_000, 500
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s := openStore(t, path)
	project, err := s.CreateProject(ctx, "p")
	require.NoError(t, err)
	start := t0Time()

	// ingestSpans sends the spans from, up to but not including to, one per batch, and
	// returns the median time of a batch: a GC pause or a slow fsync does not move it.
	ingestSpans := func(from, to int) time.Duration {
		durations := make([]time.Duration, 0, to-from)
		for i := from; i < to; i++ {
			req := &ingest.IngestRequest{
				BatchKey: fmt.Sprint(i),
				Spans: []ingest.SpanInput{{
					TraceID: "big", SpanID: fmt.Sprint(i), Name: "s", StartTime: start,
					PromptTokens: testutil.Ptr[int64](3), CompletionTokens: testutil.Ptr[int64](2), TotalCost: testutil.Ptr(0.25),
				}},
			}
			if i == 0 {
				req.Traces = []ingest.TraceInput{{TraceID: "big", StartTime: &start}}
			}
			began := time.Now()
			require.NoError(t, ingestBatch(ctx, s, project.ID, req))
			durations = append(durations, time.Since(began))
		}
		slices.Sort(durations)
		return durations[len(durations)/2]
	}

	early := ingestSpans(0, window)

	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	_, err = db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT ? UNION ALL SELECT i + 1 FROM n WHERE i + 1 < ?)
		INSERT INTO spans (id, project_id, trace_id, span_id, name, start_time, server_received_at, created_at, updated_at,
			prompt_tokens, completion_tokens, total_cost)
		SELECT 'bulk-' || i, ?, (SELECT id FROM traces WHERE trace_id = 'big'), CAST(i AS TEXT), 's', ?, ?, ?, ?, 3, 2, 0.25
		FROM n`, window, spans-window, project.ID, t0, t0, t0, t0)
	require.NoError(t, err)

	// A rollup that read every span would take about 25 times as long here as near the
	// start.
	late := ingestSpans(spans-window, spans)
	assert.Less(t, late, 3*early, "a batch took %v near the start and %v at 50,000 spans", early, late)

	traces, err := s.ListTraces(ctx, store.BoundScope(project.ID), 1, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	require.Len(t, traces, 1)
	trace := traces[0]
	assert.Equal(t, testutil.Ptr[int32](spans), trace.TotalSpans)
	assert.Equal(t, int64(3*spans), trace.TotalTokensIn)
	assert.Equal(t, int64(2*spans), trace.TotalTokensOut)
	assert.Equal(t, testutil.Ptr(0.25*spans), trace.TotalCost)
}

func t0Time() time.Time {
	return time.UnixMicro(t0).UTC()
}

// Tx.UpsertSpan stores the columns that no store read returns, and a later record with
// the default level keeps the stored level. The test reads the file with SQL; the
// Postgres twin in internal/store/pg reads them through sqlc.
func TestUpsertSpan_StoresTheColumnsNoReadReturns(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s := openStore(t, path)
	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "trace-span-columns"}).ID
	start := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)

	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID:   projectID,
		TraceID:     trace,
		SpanID:      "span-1",
		Name:        "charge",
		Type:        "llm",
		Status:      "completed",
		Level:       "error",
		StartTime:   start,
		TotalTokens: testutil.Int64Ptr(30),
		Sequence:    testutil.Int32Ptr(3),
		Depth:       testutil.Int32Ptr(1),
	})
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace, SpanID: "span-1", Name: "charge",
		Type: "default", Status: "running", Level: "default", StartTime: start,
	})

	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	var level string
	var totalTokens, sequence, depth *int64
	require.NoError(t, db.QueryRowContext(ctx,
		"SELECT level, total_tokens, sequence, depth FROM spans WHERE trace_id = ? AND span_id = 'span-1'", trace,
	).Scan(&level, &totalTokens, &sequence, &depth))
	assert.Equal(t, "error", level)
	assert.Equal(t, testutil.Int64Ptr(30), totalTokens)
	assert.Equal(t, testutil.Int64Ptr(3), sequence)
	assert.Equal(t, testutil.Int64Ptr(1), depth)
}
