package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	moderncsqlite "modernc.org/sqlite"

	"github.com/aryanvijaywargia/continua/internal/ingest"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// A writer that gives up waiting for the write lock gets a *store.ConflictError, which
// the API answers with 503; another error passes unchanged.
func TestConflictOrErrMapsBusy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	open := func(busyTimeout string) *sql.DB {
		db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout("+busyTimeout+")&_pragma=journal_mode(WAL)&_txlock=immediate")
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		return db
	}
	holder, err := open("5000").BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, holder.Rollback()) }()

	_, err = open("0").BeginTx(ctx, nil)
	require.Error(t, err)
	var conflict *store.ConflictError
	require.ErrorAs(t, conflictOrErr(err), &conflict)
	assert.Equal(t, "SQLITE_BUSY", conflict.Code)

	other := errors.New("other")
	assert.Equal(t, other, conflictOrErr(other))
}

// A program outside the write gate, such as a sqlite3 shell, holds the write lock. A write
// that waits longer than busy_timeout fails with a *store.ConflictError and stores nothing.
// A write that gets the lock in time stores the time at which it got it, not the time at
// which it began: the live timeline poll resumes after the newest row that it has seen, so
// a row that commits later must sort after it (#419).
func TestWithTxBehindAForeignWriter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s, err := Open(ctx, path)
	require.NoError(t, err)
	defer func() { require.NoError(t, s.Close()) }()
	project, err := s.CreateProject(ctx, "p")
	require.NoError(t, err)
	other, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate")
	require.NoError(t, err)
	defer func() { require.NoError(t, other.Close()) }()
	write := func() (trace store.Trace, err error) {
		err = s.WithTx(ctx, func(tx store.Tx) (err error) {
			trace, err = tx.UpsertTrace(ctx, &store.UpsertTraceParams{ProjectID: project.ID, TraceID: "t", Status: "running"})
			return err
		})
		return trace, err
	}

	_, err = s.write.ExecContext(ctx, "PRAGMA busy_timeout = 0")
	require.NoError(t, err)
	holder, err := other.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = write()
	var conflict *store.ConflictError
	require.ErrorAs(t, err, &conflict)

	_, err = s.write.ExecContext(ctx, "PRAGMA busy_timeout = 5000")
	require.NoError(t, err)
	var trace store.Trace
	written := make(chan error)
	go func() {
		var err error
		trace, err = write()
		written <- err
	}()
	time.Sleep(50 * time.Millisecond) // The write waits for the lock now.
	released := time.Now().Truncate(time.Microsecond)
	require.NoError(t, holder.Rollback())
	require.NoError(t, <-written)
	assert.False(t, trace.CreatedAt.Before(released), "created at %s, the lock was free at %s", trace.CreatedAt, released)
}

// MigrateComponent gives up on a writer outside the write gate as WithTx does, with a
// *store.ConflictError, and creates nothing. It succeeds when the writer is gone.
func TestMigrateComponentMapsBusy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s, err := Open(ctx, path)
	require.NoError(t, err)
	defer func() { require.NoError(t, s.Close()) }()
	_, err = s.write.ExecContext(ctx, "PRAGMA busy_timeout = 0")
	require.NoError(t, err)
	other, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate")
	require.NoError(t, err)
	defer func() { require.NoError(t, other.Close()) }()
	holder, err := other.BeginTx(ctx, nil)
	require.NoError(t, err)

	migrations := fstest.MapFS{"0001_init.sql": {Data: []byte("CREATE TABLE engine_test (id INTEGER) STRICT")}}
	err = s.MigrateComponent(ctx, "engine", migrations)
	var conflict *store.ConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, "SQLITE_BUSY", conflict.Code)
	versions, err := SchemaVersions(ctx, path)
	require.NoError(t, err)
	assert.NotContains(t, versions, "engine")

	require.NoError(t, holder.Rollback())
	require.NoError(t, s.MigrateComponent(ctx, "engine", migrations))
	versions, err = SchemaVersions(ctx, path)
	require.NoError(t, err)
	assert.Equal(t, 1, versions["engine"])
}

// Open configures each connection pool, and a second Close returns the first one's
// result instead of panicking.
func TestOpenConfiguresTheConnections(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)

	tests := []struct {
		db     *sql.DB
		pragma string
		want   string
	}{
		{s.write, "journal_mode", "wal"},
		{s.write, "synchronous", "2"}, // FULL: an acknowledged commit survives an OS crash
		{s.write, "checkpoint_fullfsync", "1"},
		{s.write, "foreign_keys", "1"},
		{s.write, "busy_timeout", "5000"},
		{s.write, "cache_size", "-8000"}, // 8 MB: a burst of calls fits into it (#959)
		{s.write, "wal_autocheckpoint", "4000"},
		// A checkpoint syncs as its own connection says.
		{s.checkpoints, "synchronous", "2"},
		{s.checkpoints, "checkpoint_fullfsync", "1"},
		{s.read, "query_only", "1"},
		{s.read, "busy_timeout", "5000"},
		{s.read, "cache_size", "-500"}, // 500 KiB: an idle server keeps what a scan fills (#737)
	}
	for _, tt := range tests {
		var got string
		require.NoError(t, tt.db.QueryRowContext(ctx, "PRAGMA "+tt.pragma).Scan(&got))
		assert.Equal(t, tt.want, got, tt.pragma)
	}

	require.NoError(t, s.Close())
	require.NoError(t, s.Close())
}

// The background copies the WAL into the database file once enough pages are in it, while the
// store is open and no writer waits for that (#959). TruncateWAL empties the WAL.
func TestCheckpointsInTheBackground(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s, err := Open(ctx, path)
	require.NoError(t, err)
	defer func() { require.NoError(t, s.Close()) }()
	size := func(path string) int64 {
		info, err := os.Stat(path)
		require.NoError(t, err)
		return info.Size()
	}

	const pages = 2 * checkpointPages // fewer than wal_autocheckpoint, so no commit copies them
	require.NoError(t, s.WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
		if _, err := tx.ExecContext(ctx, "CREATE TABLE filler (body BLOB)"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO filler VALUES (zeroblob(?))", pages*4096)
		return err
	}))
	require.Eventually(t, func() bool { return size(path) >= pages*4096 }, 10*time.Second, 5*time.Millisecond)

	assert.Positive(t, size(path+"-wal"))
	busy, err := s.TruncateWAL(ctx)
	require.NoError(t, err)
	assert.False(t, busy)
	assert.Zero(t, size(path+"-wal"))
}

// A read that is open keeps a checkpoint from copying the WAL. Then the next commit after the read
// asks again, also when it is a small one: on macOS, a power loss can take the commits since the last
// checkpoint.
func TestCheckpointRunsAgainAfterALongRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s, err := Open(ctx, path)
	require.NoError(t, err)
	defer func() { require.NoError(t, s.Close()) }()
	insert := func(pages int) {
		require.NoError(t, s.WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO filler VALUES (zeroblob(?))", pages*4096)
			return err
		}))
	}
	_, err = s.write.ExecContext(ctx, "CREATE TABLE filler (body BLOB)")
	require.NoError(t, err)

	read, err := s.read.BeginTx(ctx, nil)
	require.NoError(t, err)
	var rows int
	require.NoError(t, read.QueryRowContext(ctx, "SELECT count(*) FROM filler").Scan(&rows))
	const pages = checkpointPages + 100
	insert(pages)
	// The checkpoint ran, and the next writer asks for another one.
	require.Eventually(t, func() bool { return s.walPages.Load() >= checkpointPages }, 10*time.Second, 5*time.Millisecond)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Less(t, info.Size(), int64(pages*4096))

	require.NoError(t, read.Rollback())
	insert(1)
	require.Eventually(t, func() bool {
		info, err := os.Stat(path)
		return err == nil && info.Size() >= pages*4096
	}, 10*time.Second, 5*time.Millisecond)
}

// Only an engine transaction keeps its savepoints in memory: a statement of another one can change
// a large part of the file.
func TestEngineTxKeepsSavepointsInMemory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, s.Close()) }()
	const inMemory, inFile = 2, 0

	failed := errors.New("failed")
	for _, want := range []error{nil, failed} {
		var got int
		err = s.WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
			return errors.Join(tx.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&got), want)
		})
		require.ErrorIs(t, err, want)
		assert.Equal(t, inMemory, got)
		require.NoError(t, s.write.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&got))
		assert.Equal(t, inFile, got)
	}
}

// The write connection prepares each query once (#569): more ingest batches add no
// prepared statement to it, and Close closes the statements. A statement left open
// would keep its connection, and with it the WAL, open: the last connection to close
// removes the WAL.
func TestWriteConnectionPreparesEachQueryOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	s, err := Open(ctx, path)
	require.NoError(t, err)
	project, err := s.CreateProject(ctx, "p")
	require.NoError(t, err)

	processor := ingest.NewProcessor(s)
	ingestBatch := func(i int) {
		start := time.UnixMicro(int64(i)).UTC()
		req := &ingest.IngestRequest{
			BatchKey: fmt.Sprint(i),
			Traces:   []ingest.TraceInput{{TraceID: fmt.Sprint(i), StartTime: &start}},
			Spans:    []ingest.SpanInput{{TraceID: fmt.Sprint(i), SpanID: "s", Name: "s", StartTime: start}},
			Events:   []ingest.EventInput{{TraceID: fmt.Sprint(i), SpanID: "s", EventTs: &start}},
		}
		require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
			// The transaction runs the statements that Open prepared. Without them
			// each call prepares its SQL again, and ingest is about 3 times slower (#569).
			if reflect.ValueOf(tx.(*Tx).q).Elem().FieldByName("upsertSpanStmt").IsNil() {
				return errors.New("the transaction's queries carry no prepared statements")
			}
			if _, err := tx.ClaimBatch(ctx, project.ID, req.BatchKey, "hash"); err != nil {
				return err
			}
			_, err := processor.ProcessBatch(ctx, tx, project.ID, req)
			return err
		}))
	}
	// statementBytes is the memory that the prepared statements of the write connection
	// hold.
	statementBytes := func() int {
		conn, err := s.write.Conn(ctx)
		require.NoError(t, err)
		defer func() { require.NoError(t, conn.Close()) }()
		var used int
		require.NoError(t, conn.Raw(func(driverConn any) (err error) {
			used, _, err = driverConn.(moderncsqlite.DBStatus).Status(moderncsqlite.DBStatusStmtUsed, false)
			return err
		}))
		return used
	}

	// FTS5 prepares the statements of its segment merge at the first merge of fts_meta,
	// a few transactions in (#614), so the count starts after a warm-up.
	const warmUp = 50
	for i := range warmUp {
		ingestBatch(i)
	}
	prepared := statementBytes()
	require.Positive(t, prepared, "the statements stay prepared between transactions")
	for i := warmUp; i < warmUp+200; i++ {
		ingestBatch(i)
	}
	assert.Equal(t, prepared, statementBytes())

	require.NoError(t, s.Close())
	_, err = s.writeQ.GetProject(ctx, project.ID)
	require.EqualError(t, err, "sql: statement is closed")
	assert.NoFileExists(t, path+"-wal")
}

// FTS5 deletes a merged segment with a range of ids. With the row counts of a new file the
// planner read the whole table for it, on the connection of the server that made the file
// (#826).
func TestFTSDataKeepsTheStatisticsOfALargeTable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	checkPlans := func() {
		for _, table := range []string{"fts_meta_data", "fts_payload_data"} {
			var id, parent, notUsed int
			var detail string
			require.NoError(t, s.write.QueryRow("EXPLAIN QUERY PLAN DELETE FROM "+table+" WHERE id >= 1 AND id <= 2").
				Scan(&id, &parent, &notUsed, &detail))
			assert.Equal(t, "SEARCH "+table+" USING INTEGER PRIMARY KEY (rowid>? AND rowid<?)", detail)
		}
	}
	checkPlans()
	_, err = s.write.Exec("ANALYZE")
	require.NoError(t, err)
	require.NoError(t, s.optimize(ctx))
	checkPlans()
}

// fileURI escapes the characters that a file: URI gives a meaning ('?', '#', '%') and a
// Windows path's backslashes; SQLite decodes each %HH back to its byte. The URI of a
// Windows path is the same on every OS, so this runs everywhere.
func TestFileURI(t *testing.T) {
	t.Parallel()
	tests := []struct{ path, want string }{
		{`C:\Users\me\.continua\continua.db`, `file:C:%5CUsers%5Cme%5C.continua%5Ccontinua.db`},
		{`C:\Users\Jo Doe\a?b#c%d.db`, `file:C:%5CUsers%5CJo%20Doe%5Ca%3Fb%23c%25d.db`},
		{"/home/me/.continua/continua.db", "file:/home/me/.continua/continua.db"},
	}
	for _, tt := range tests {
		got := fileURI(tt.path)
		assert.Equal(t, tt.want, got)
		decoded, err := url.PathUnescape(strings.TrimPrefix(got, "file:"))
		require.NoError(t, err)
		assert.Equal(t, tt.path, decoded)
	}
}

// FTS5 reads every row of each phrase, so a repeated word costs time and finds no more.
func TestFTSQueryHasEachWordOnce(t *testing.T) {
	t.Parallel()
	for query, want := range map[string]string{
		"step Step STEP":       `"step"`,
		"step, step. (step)!":  `"step"`,
		"card card-no card_no": `"card" "card no"`,
		"10.10.10.10":          `"10 10 10 10"`,
		`say "hi"`:             `"hi" "say"`,
	} {
		assert.True(t, strings.EqualFold(want, ftsQuery(query)), "%s: %s", query, ftsQuery(query))
	}
}
