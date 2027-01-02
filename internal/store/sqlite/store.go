// Package sqlite implements store.Store on one SQLite file, and applies the platform
// migrations of db/schema to it.
//
// Connections. A Store has one write connection (MaxOpenConns 1, _txlock=immediate), a
// pool of query_only read connections, and a connection that only runs checkpoints. Every write
// transaction opens with BEGIN IMMEDIATE, so it holds the database's one write lock
// from its first statement: a transaction that reads and then writes cannot fail with
// SQLITE_BUSY between the two, and a read inside it keeps every other writer off the
// rows it read. The file is in WAL
// mode, so readers never wait for the writer.
//
// Prepared statements. Open prepares every query once on the write connection, and a
// write transaction runs those statements (WithTx). Preparing a query at each call cost
// most of an ingest batch: about 180 µs for UpsertSpan with its span triggers. With
// the statements prepared once, `make measure` ingests about 13,500 spans/s, against
// about 4,000 before (#569). The read pool still prepares a query at each call:
// preparing every query on it too saved about 17 µs a read, but Open then prepares
// them on a read connection, and the server starts later. Close closes the statements
// before the connections.
//
// Durability. No acknowledged data is lost: synchronous=FULL syncs the WAL at each
// commit, so a commit that the store acknowledged survives a crash of the process or of
// the OS. On Linux it also survives a power loss. On macOS, fsync does not flush the
// drive's cache, so a power loss can still lose the commits since the last checkpoint,
// unless fullfsync is on. fullfsync stays off: F_FULLFSYNC at each commit takes `make
// measure` from about 13,500 to about 3,500 spans/s, below the 10,000 of the plan
// (#569). checkpoint_fullfsync makes each checkpoint use F_FULLFSYNC instead: one full
// flush per checkpoint, not per commit (#447).
//
// Checkpoints. A checkpoint copies the pages of the WAL into the database file and syncs
// both, with F_FULLFSYNC on macOS. SQLite runs it in the commit that brings the WAL to 1,000
// pages, and the callers of that commit wait for it. A burst of 100 engine calls changes more
// pages than that, so each of its commits did (#959). Now a goroutine runs them on its own
// connection, and a writer does not wait (checkpoint.go). When a commit is acknowledged, its
// pages are synced in the WAL, so the durability is the same. This needs SQLite 3.51.3 or
// later: before, a checkpoint beside a commit of another connection could damage the file
// (https://www.sqlite.org/wal.html, section 11).
//
// Write gate. Before BEGIN IMMEDIATE, a writer takes a flock on <file>.write.lock, next
// to the real file when the path is a symbolic link.
// SQLite's busy handler polls with sleeps and keeps no queue, so a writer in one
// process could wait seconds while writers in another process took the lock in turn;
// the kernel hands the flock to the next waiter when it is released (#447). Every
// process that writes the file must take the gate. Open also holds it while it opens
// the first connection and migrates, because two connections that switch a new file to
// WAL at the same moment can fail with SQLITE_BUSY without waiting for busy_timeout.
// A writer outside the gate, such as a sqlite3 shell in a transaction or a backup tool,
// still holds SQLite's write lock: Open, which migrates in a BEGIN IMMEDIATE
// transaction, and every write fail with SQLITE_BUSY after busy_timeout (5 s) while it
// does.
//
// Values:
//   - Times are microseconds since the Unix epoch, and read back as UTC.
//   - A trace's total cost is the sum of its spans rounded to 10 decimals
//     (#373).
//   - The span triggers of the schema keep a trace's span totals, so RollupTrace reads
//     the trace row only (#522).
//   - Search finds words with the FTS5 table fts_meta, which folds case and diacritics
//     but has no stemmer: "checkouts" does not match "checkout" (#614). The substring match is a LIKE, whose case folding covers ASCII
//     letters only. A trace search is newest first in each group of matches unless
//     filter.ByRank is set (see ListTracesFiltered and SearchSpans).
//   - A JSON document reads back as the text that was stored.
//   - TryLock takes an OS file lock.
//   - A NUL character (\u0000) in a JSON document is stored as sent, but
//     ingest rejects every record with a NUL in any of its strings.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/db/schema"
	"github.com/aryanvijaywargia/continua/internal/filelock"
	"github.com/aryanvijaywargia/continua/internal/store"
)

const (
	// writePragmas configure the write connection. analysis_limit bounds the rows
	// that PRAGMA optimize reads per index. The cache of 8 MB holds the pages that a burst
	// of 100 calls changes in one transaction: at SQLite's default of 2 MB, a transaction
	// writes pages to the WAL before its commit, and reads them back (#959). The background
	// runs the checkpoints (checkpoint.go). wal_autocheckpoint is for a writer that gives it
	// no moment to empty the WAL: then a commit copies what is left at 4,000 pages, 16 MB.
	writePragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)" +
		"&_pragma=checkpoint_fullfsync(1)&_pragma=wal_autocheckpoint(4000)&_pragma=foreign_keys(1)&_pragma=analysis_limit(1000)&_pragma=cache_size(-8000)&_txlock=immediate"
	// readPragmas configure the read connections. Open has switched the file to WAL
	// before the first of them opens. A scan, such as a semantic search, fills a read
	// connection's page cache, and modernc.org/sqlite's allocator keeps that memory
	// when the server is idle again. A 4 KiB page takes an 8 KiB slot there, so the
	// four caches at SQLite's default of 2 MB held about 13 MB (#737). At 500 KiB the
	// OS file cache serves what they miss: the measured reads took as long, or 0.3 ms
	// more.
	readPragmas = "_pragma=busy_timeout(5000)&_pragma=query_only(1)&_pragma=cache_size(-500)"
	// readConns is the size of the read pool.
	readConns = 4
	// optimizeInterval is how often the store refreshes the planner's statistics.
	optimizeInterval = time.Hour
)

// ErrReadOnly reports a write to a store that OpenReadOnly opened.
var ErrReadOnly = errors.New("sqlite: the store is open read-only")

// ErrSchemaTooOld reports a file whose schema version is older than the migrations this
// binary holds. The next continua serve migrates it.
var ErrSchemaTooOld = errors.New("database schema is older than this binary")

// Store implements store.Store on one SQLite file.
type Store struct {
	path  string
	write *sql.DB
	read  *sql.DB
	// q runs the reads on the read pool.
	q *platformsqlite.Queries
	// writeQ holds every query prepared once on the write connection. A write
	// transaction runs them with WithTx.
	writeQ *platformsqlite.Queries

	// payloadLocks holds a chan struct{} of capacity 1 for each project whose payload index
	// catches up. It holds a value while a catch-up runs.
	payloadLocks sync.Map

	// checkpoints is the connection of the background checkpoints (checkpointLoop), and
	// checkpointMu lets one checkpoint of this process run at a time. walPages counts the
	// pages since the last one was asked for (countPages).
	checkpoints  *sql.DB
	checkpointMu sync.Mutex
	walPages     atomic.Int64
	checkpoint   chan struct{}

	stopBackground  chan struct{}
	optimizeDone    chan struct{}
	checkpointsDone chan struct{}
	closeOnce       sync.Once
	closeErr        error
}

var _ store.Store = (*Store)(nil)

// Open opens the SQLite file at path, and creates it and its directory when they do not
// exist. It applies the platform migrations before it returns, so it fails with
// SQLITE_BUSY after 5 s when another program holds the file's write lock (see the
// package comment). Close releases the store.
func Open(ctx context.Context, path string) (*Store, error) {
	// The file holds the user's traces: the directory and the file are the owner's only.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create the directory of %s: %w", path, err)
	}
	s := &Store{
		path: path, checkpoint: make(chan struct{}, 1),
		stopBackground: make(chan struct{}), optimizeDone: make(chan struct{}), checkpointsDone: make(chan struct{}),
	}
	if err := s.open(ctx); err != nil {
		return nil, errors.Join(err, s.closeDBs())
	}
	// Close stops the loops and waits for them.
	go s.optimizeEvery(optimizeInterval)
	go s.checkpointLoop()
	return s, nil
}

// OpenReadOnly opens the SQLite file at path for reads only, for a command that must
// not change the data of a file that the server may be using, such as `continua tools`.
// It never creates the database file, applies no migration and runs no background work,
// and each write fails with ErrReadOnly. Its connections are query-only and not
// mode=ro, as in SchemaVersions: SQLite needs the -wal and -shm files for a read, and
// the last connection removes them at close. So the directory must be writable. The
// file's schema version must be the one this binary migrates to: an older one fails
// with ErrSchemaTooOld, a newer one with ErrSchemaTooNew. Close releases the store.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := checkSchemaVersion(ctx, path); err != nil {
		return nil, err
	}
	read, err := sql.Open("sqlite", fileURI(path)+"?mode=rw&"+readPragmas)
	if err != nil {
		return nil, fmt.Errorf("open %s for reads: %w", path, err)
	}
	read.SetMaxOpenConns(readConns)
	read.SetMaxIdleConns(readConns)
	return &Store{path: path, read: read, q: platformsqlite.New(read)}, nil
}

// checkSchemaVersion fails unless the platform schema of the file at path has the
// version that this binary migrates to.
func checkSchemaVersion(ctx context.Context, path string) error {
	migrations, err := fs.Glob(schema.Platform, "*.sql")
	if err != nil {
		return fmt.Errorf("list platform migrations: %w", err)
	}
	versions, err := SchemaVersions(ctx, path)
	var sqliteErr *moderncsqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_READONLY_DIRECTORY {
		return fmt.Errorf("SQLite must create its -wal and -shm files for a read, and %s is read-only: %w", filepath.Dir(path), err)
	}
	if err != nil {
		return err
	}
	version := versions["platform"]
	switch {
	case version > len(migrations):
		return fmt.Errorf("%w: %s has platform schema version %d, this binary knows %d", ErrSchemaTooNew, path, version, len(migrations))
	case version < len(migrations):
		return fmt.Errorf("%w: %s has platform schema version %d, this binary migrates to %d", ErrSchemaTooOld, path, version, len(migrations))
	}
	return nil
}

// open opens both connection pools. It holds the write gate while it creates the file,
// opens the first connection, migrates and gathers statistics, as a write transaction
// would. A reset that deletes the file holds the gate too, so the file that the store
// opens is the one that it created with mode 0600, or one that was there before.
func (s *Store) open(ctx context.Context) error {
	unlock, err := s.lockGate(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := createOwnerOnly(s.path); err != nil {
		return err
	}

	file := fileURI(s.path) + "?"
	if s.write, err = sql.Open("sqlite", file+writePragmas); err != nil {
		return fmt.Errorf("open %s: %w", s.path, err)
	}
	s.write.SetMaxOpenConns(1)
	if err := Migrate(ctx, s.write, "platform", schema.Platform); err != nil {
		return err
	}
	// 0x10002 checks every table, not only those this connection has queried: SQLite's
	// advice for a connection that has just opened.
	if err := gatherStatistics(ctx, s.write, "PRAGMA optimize=0x10002"); err != nil {
		return err
	}
	if s.writeQ, err = platformsqlite.Prepare(ctx, s.write); err != nil {
		return fmt.Errorf("prepare the queries on the write connection: %w", err)
	}

	if s.read, err = sql.Open("sqlite", file+readPragmas); err != nil {
		return fmt.Errorf("open %s for reads: %w", s.path, err)
	}
	s.read.SetMaxOpenConns(readConns)
	s.read.SetMaxIdleConns(readConns)
	s.q = platformsqlite.New(s.read)

	if s.checkpoints, err = sql.Open("sqlite", file+checkpointPragmas); err != nil {
		return fmt.Errorf("open %s for checkpoints: %w", s.path, err)
	}
	s.checkpoints.SetMaxOpenConns(1)
	return nil
}

// createOwnerOnly creates an empty file at path, with mode 0600, when there is none: an
// empty file is an empty database. SQLite gives the WAL and shared-memory files the mode
// of the database file, so they are the owner's only too. A file that exists keeps its
// mode.
func createOwnerOnly(path string) error {
	if err := createExclusive(path); !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// createExclusive creates an empty file at path, with mode 0600, and fails with
// fs.ErrExist when path exists.
func createExclusive(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	return f.Close()
}

// fileURI returns the file: URI of path. The URI form lets a path hold '?', '#' or '%',
// and EscapedPath escapes them, and a Windows path's backslashes, as %HH, which SQLite
// decodes.
func fileURI(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath()
}

// Close stops the store's background work, refreshes the planner's statistics, and
// closes the file. The store must not be used after Close. A second Close does nothing
// and returns the first one's result.
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		if s.write == nil {
			// OpenReadOnly opened no write connection and started no background work.
			s.closeErr = s.closeDBs()
			return
		}
		close(s.stopBackground)
		<-s.optimizeDone
		<-s.checkpointsDone
		s.closeErr = errors.Join(s.optimize(context.Background()), s.closeDBs())
	})
	return s.closeErr
}

// closeDBs closes the prepared statements and then both connection pools.
func (s *Store) closeDBs() error {
	var err error
	if s.writeQ != nil {
		err = s.writeQ.Close()
	}
	if s.read != nil {
		err = errors.Join(err, s.read.Close())
	}
	if s.checkpoints != nil {
		err = errors.Join(err, s.checkpoints.Close())
	}
	if s.write != nil {
		err = errors.Join(err, s.write.Close())
	}
	return err
}

// optimizeEvery runs PRAGMA optimize every interval until Close, as SQLite advises for
// a long-lived connection: the planner then has statistics for a file that has grown
// since it opened. It closes optimizeDone when it returns.
func (s *Store) optimizeEvery(interval time.Duration) {
	defer close(s.optimizeDone)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopBackground:
			return
		case <-ticker.C:
			if err := s.optimize(context.Background()); err != nil {
				slog.Warn("sqlite_optimize_failed", "path", s.path, "err", err)
			}
		}
	}
}

// optimize runs PRAGMA optimize, which may write statistics, as a writer.
func (s *Store) optimize(ctx context.Context) error {
	return s.withWriteConn(ctx, func(conn *sql.Conn) error {
		return gatherStatistics(ctx, conn, "PRAGMA optimize")
	})
}

// gatherStatistics runs a PRAGMA optimize and then gives the FTS5 data tables the
// statistics of a large table. FTS5 deletes each segment that it merged with a range of
// ids. When the statistics say that the table has a few rows, as they do for a new file,
// the planner reads the whole table for each such delete, so ingest slows down with the
// size of the file until the next optimize. The range is right at every size. A deleted
// row would not do: SQLite keeps the last row count of a table without statistics.
func gatherStatistics(ctx context.Context, conn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, optimize string,
) error {
	if _, err := conn.ExecContext(ctx, optimize); err != nil {
		return fmt.Errorf("gather planner statistics: %w", err)
	}
	// PRAGMA optimize creates sqlite_stat1 only when it analyzes a table.
	var tables int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_schema WHERE name = 'sqlite_stat1'").Scan(&tables); err != nil {
		return fmt.Errorf("find the planner statistics: %w", err)
	}
	if tables == 0 {
		return nil
	}
	res, err := conn.ExecContext(ctx, "UPDATE sqlite_stat1 SET stat = '1000000' WHERE tbl GLOB 'fts_*_data' AND stat <> '1000000'")
	if err != nil {
		return fmt.Errorf("set the planner statistics of the search index: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	// Makes this connection, which runs the deletes of FTS5, read the statistics again.
	if _, err := conn.ExecContext(ctx, "ANALYZE sqlite_schema"); err != nil {
		return fmt.Errorf("reload the planner statistics: %w", err)
	}
	return nil
}

// WithTx implements store.Store. A transaction that waited past busy_timeout for a
// writer outside the write gate fails with a *store.ConflictError.
func (s *Store) WithTx(ctx context.Context, fn func(store.Tx) error) error {
	return s.writeTx(ctx, func(tx *Tx) error { return fn(tx) })
}

// WithEngineTx runs fn in one write transaction, as WithTx does, and also hands fn the
// transaction itself: the engine journal (internal/engine/journal, #457) writes its own
// tables there, and the platform's rows through store.Tx, so a step and its span commit
// together, and the engine adds no second writer to the file.
//
// ctx bounds the wait for the transaction only. Once it has begun, the end of ctx does not
// roll it back: it holds the writes of other callers too (the journal's group commit).
//
// Each of these writes has a savepoint, and SQLite keeps a copy of each page that the write
// changes, in memory and not in a temporary file. With this and the larger cache, 100 calls at
// once take about 80 ms on a Mac and not 93 ms; on Linux it makes no clear difference (#959). Other
// transactions keep the file, because one statement of theirs can change a large part of the
// database, such as a migration or the delete of a project.
func (s *Store) WithEngineTx(ctx context.Context, fn func(*sql.Tx, store.Tx) error) error {
	return s.withWriteConn(ctx, func(conn *sql.Conn) error {
		ctx := context.WithoutCancel(ctx)
		if _, err := conn.ExecContext(ctx, "PRAGMA temp_store = MEMORY"); err != nil {
			return fmt.Errorf("keep the savepoints in memory: %w", err)
		}
		defer func() {
			if _, err := conn.ExecContext(ctx, "PRAGMA temp_store = DEFAULT"); err != nil {
				slog.Warn("sqlite_temp_store_not_reset", "path", s.path, "err", err)
			}
		}()
		return inWriteTx(ctx, conn, s.writeQ, func(tx *Tx) error { return fn(tx.sql, tx) })
	})
}

// WriteDB lets the engine journal prepare its queries on the write connection. Only
// WithEngineTx may run them: a write outside it skips the write gate.
func (s *Store) WriteDB() *sql.DB {
	return s.write
}

// ReadDB lets the engine journal run its own queries without the write connection. Its
// connections are query_only: a write on them fails.
func (s *Store) ReadDB() *sql.DB {
	return s.read
}

// writeTx runs fn in one write transaction and commits when fn returns nil.
func (s *Store) writeTx(ctx context.Context, fn func(*Tx) error) error {
	return s.withWriteConn(ctx, func(conn *sql.Conn) error { return inWriteTx(ctx, conn, s.writeQ, fn) })
}

// inWriteTx runs fn in one transaction on the write connection. q holds the prepared
// platform queries.
func inWriteTx(ctx context.Context, conn *sql.Conn, q *platformsqlite.Queries, fn func(*Tx) error) error {
	sqlTx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return conflictOrErr(fmt.Errorf("begin transaction: %w", err))
	}
	defer func() { _ = sqlTx.Rollback() }()

	// The write lock is held from here to the commit, so a transaction that commits
	// later reads a later clock.
	tx := &Tx{q: q.WithTx(sqlTx), sql: sqlTx, now: time.Now().UnixMicro()}
	if err := fn(tx); err != nil {
		return conflictOrErr(err)
	}
	if err := tx.q.IndexNewRows(ctx); err != nil {
		return conflictOrErr(fmt.Errorf("index new rows: %w", err))
	}
	if err := sqlTx.Commit(); err != nil {
		return conflictOrErr(fmt.Errorf("commit transaction: %w", err))
	}
	return nil
}

// withWriteConn runs fn on the write connection, which one writer of this process has
// at a time, while that writer holds the write gate.
func (s *Store) withWriteConn(ctx context.Context, fn func(*sql.Conn) error) error {
	if s.write == nil {
		return ErrReadOnly
	}
	conn, err := s.write.Conn(ctx)
	if err != nil {
		return fmt.Errorf("take the write connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	unlock, err := s.lockGate(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	defer s.countPages(conn)
	return fn(conn)
}

// lockGate takes the write gate.
func (s *Store) lockGate(ctx context.Context) (unlock func(), err error) {
	unlock, err = filelock.Lock(ctx, gatePath(s.path))
	if err != nil {
		return nil, fmt.Errorf("take the write gate: %w", err)
	}
	return unlock, nil
}

// TryLock implements store.Store with an OS file lock on <file>.lock-<key>: one holder
// in every process that opens the file, this one included. The OS drops the lock when
// the holder's process exits, so a crashed holder leaves nothing to expire. Stores that
// open one file through different symbolic links share its locks.
func (s *Store) TryLock(_ context.Context, key int64) (unlock func(), ok bool, err error) {
	path, err := s.keyPath(key)
	if err != nil {
		return nil, false, err
	}
	unlock, err = filelock.TryLock(path)
	if errors.Is(err, filelock.ErrLocked) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("take lock %d: %w", key, err)
	}
	return unlock, true, nil
}

// Lock takes the lock that TryLock takes, and waits for its holder until ctx ends.
func (s *Store) Lock(ctx context.Context, key int64) (unlock func(), err error) {
	path, err := s.keyPath(key)
	if err != nil {
		return nil, err
	}
	unlock, err = filelock.Lock(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("take lock %d: %w", key, err)
	}
	return unlock, nil
}

// keyPath returns the path of the lock file of key. It fails when it cannot resolve the
// links to the SQLite file, which exists since Open: two holders could result otherwise.
func (s *Store) keyPath(key int64) (string, error) {
	path, err := s.Path()
	if err != nil {
		return "", fmt.Errorf("find the file of lock %d: %w", key, err)
	}
	return path + ".lock-" + strconv.FormatInt(key, 10), nil
}

// Path returns the path of the SQLite file without the links to it.
func (s *Store) Path() (string, error) {
	path, err := filepath.EvalSymlinks(s.path)
	if err != nil {
		return "", fmt.Errorf("resolve the path of the SQLite file: %w", err)
	}
	return path, nil
}

// conflictOrErr returns err as a *store.ConflictError when SQLite gave up waiting for
// the write lock (SQLITE_BUSY), and unchanged otherwise. The transaction wrote nothing.
func conflictOrErr(err error) error {
	if isBusy(err) {
		return &store.ConflictError{Code: "SQLITE_BUSY", Err: err}
	}
	return err
}

// IsNotADatabase reports whether err says that the file is not an SQLite database, or is
// a damaged one: SQLITE_NOTADB or SQLITE_CORRUPT.
func IsNotADatabase(err error) bool {
	var sqliteErr *moderncsqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	code := sqliteErr.Code() & 0xff
	return code == sqlite3.SQLITE_NOTADB || code == sqlite3.SQLITE_CORRUPT
}

// isBusy reports whether err is SQLite's SQLITE_BUSY, or one of its extended codes: a
// lock that another connection held past busy_timeout.
func isBusy(err error) bool {
	var sqliteErr *moderncsqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == sqlite3.SQLITE_BUSY
}

// IsUniqueViolation reports whether err is a write that a unique index refused.
func IsUniqueViolation(err error) bool {
	var sqliteErr *moderncsqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}

// isForeignKeyViolation reports whether err is a write whose parent row is missing.
func isForeignKeyViolation(err error) bool {
	var sqliteErr *moderncsqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY
}

// Tx implements store.Tx on a SQLite write transaction.
type Tx struct {
	q *platformsqlite.Queries
	// sql is the transaction itself, for the engine journal (WithEngineTx).
	sql *sql.Tx
	// now is the transaction's clock, in microseconds since the Unix epoch: every row it
	// writes gets the same time.
	now int64
}

var _ store.Tx = (*Tx)(nil)
