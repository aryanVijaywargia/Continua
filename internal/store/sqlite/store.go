// Package sqlite implements store.Store on one SQLite file, and applies the platform
// migrations of db/schema to it.
//
// Connections. A Store opens the file twice: one write connection (MaxOpenConns 1,
// _txlock=immediate) and a pool of query_only read connections. Every write
// transaction opens with BEGIN IMMEDIATE, so it holds the database's one write lock
// from its first statement: a transaction that reads and then writes cannot fail with
// SQLITE_BUSY between the two, and a read inside it keeps every other writer off the
// rows it read. That is why LockTraceUUID needs no lock of its own. The file is in WAL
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
// Write gate. Before BEGIN IMMEDIATE, a writer takes a flock on <file>.write.lock.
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
// Differences from the Postgres store (internal/store/pg):
//   - Times are microseconds since the Unix epoch, and read back as UTC.
//   - A span's cost is stored unrounded, so a cost below 0.0000005 is kept (#373). A
//     trace's total cost is the sum rounded to 6 decimals.
//   - The span triggers of the schema keep a trace's span totals, so RollupTrace reads
//     the trace row only (#522).
//   - Search matches with LIKE, whose case folding covers ASCII letters only: "É" does
//     not match "é", where Postgres ILIKE folds every letter. There is no full-text
//     search, so no word or stem matches (see ListTracesFiltered).
//   - A JSON document reads back as the text that was stored. Postgres jsonb reformats
//     it and reorders its keys.
//   - TryLock takes an OS file lock in place of an advisory lock.
//   - A NUL character (\u0000) in a JSON document is stored as sent, where Postgres
//     jsonb rejects it. Ingest rejects every record with a NUL in any of its strings,
//     so neither store receives one.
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
	"time"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/db/schema"
	"github.com/continua-ai/continua/internal/store"
)

const (
	// writePragmas configure the write connection. analysis_limit bounds the rows
	// that PRAGMA optimize reads per index.
	writePragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)" +
		"&_pragma=checkpoint_fullfsync(1)&_pragma=foreign_keys(1)&_pragma=analysis_limit(1000)&_txlock=immediate"
	// readPragmas configure the read connections. Open has switched the file to WAL
	// before the first of them opens.
	readPragmas = "_pragma=busy_timeout(5000)&_pragma=query_only(1)"
	// readConns is the size of the read pool.
	readConns = 4
	// optimizeInterval is how often the store refreshes the planner's statistics.
	optimizeInterval = time.Hour
)

// errLocked reports that another open file holds a lock that a caller did not wait for.
var errLocked = errors.New("sqlite: the lock is held by another open file")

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

	stopOptimize chan struct{}
	optimizeDone chan struct{}
	closeOnce    sync.Once
	closeErr     error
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
	if err := createOwnerOnly(path); err != nil {
		return nil, err
	}
	s := &Store{path: path, stopOptimize: make(chan struct{}), optimizeDone: make(chan struct{})}
	if err := s.open(ctx); err != nil {
		return nil, errors.Join(err, s.closeDBs())
	}
	// Close stops the loop and waits for it.
	go s.optimizeEvery(optimizeInterval)
	return s, nil
}

// OpenReadOnly opens the SQLite file at path for reads only, for a command that must
// not change a file that the server may be using, such as `continua tools`. It never
// creates the database file, applies no migration and runs no background work, and
// each write fails with ErrReadOnly. A reader of a WAL file still needs its -wal and
// -shm files, and SQLite creates them when they are missing, so the directory must be
// writable. The file's schema version must be the one this binary migrates to: an
// older one fails with ErrSchemaTooOld, a newer one with ErrSchemaTooNew. Close
// releases the store.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	read, err := sql.Open("sqlite", fileURI(path)+"?mode=ro&"+readPragmas)
	if err != nil {
		return nil, fmt.Errorf("open %s for reads: %w", path, err)
	}
	read.SetMaxOpenConns(readConns)
	read.SetMaxIdleConns(readConns)
	if err := checkSchemaVersion(ctx, read, path); err != nil {
		var sqliteErr *moderncsqlite.Error
		if errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_READONLY_DIRECTORY {
			err = fmt.Errorf("read %s: SQLite must create its -wal and -shm files beside it, and %s is read-only: %w",
				path, filepath.Dir(path), err)
		}
		return nil, errors.Join(err, read.Close())
	}
	return &Store{path: path, read: read, q: platformsqlite.New(read)}, nil
}

// checkSchemaVersion fails unless the platform schema of the file behind db has the
// version that this binary migrates to.
func checkSchemaVersion(ctx context.Context, db *sql.DB, path string) error {
	migrations, err := fs.Glob(schema.Platform, "*.sql")
	if err != nil {
		return fmt.Errorf("list platform migrations: %w", err)
	}
	var version int
	if err := db.QueryRowContext(ctx, "SELECT version FROM schema_versions WHERE component = 'platform'").Scan(&version); err != nil {
		return fmt.Errorf("read the platform schema version of %s: %w", path, err)
	}
	switch {
	case version > len(migrations):
		return fmt.Errorf("%w: %s has platform schema version %d, this binary knows %d", ErrSchemaTooNew, path, version, len(migrations))
	case version < len(migrations):
		return fmt.Errorf("%w: %s has platform schema version %d, this binary migrates to %d", ErrSchemaTooOld, path, version, len(migrations))
	}
	return nil
}

// open opens both connection pools. It holds the write gate while it opens the first
// connection, migrates and gathers statistics, as a write transaction would.
func (s *Store) open(ctx context.Context) error {
	gate, err := s.lockGate(ctx)
	if err != nil {
		return err
	}
	defer releaseLock(gate)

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
	if _, err := s.write.ExecContext(ctx, "PRAGMA optimize=0x10002"); err != nil {
		return fmt.Errorf("gather planner statistics: %w", err)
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
	return nil
}

// createOwnerOnly creates an empty file at path, with mode 0600, when there is none: an
// empty file is an empty database. SQLite gives the WAL and shared-memory files the mode
// of the database file, so they are the owner's only too. A file that exists keeps its
// mode.
func createOwnerOnly(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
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
		close(s.stopOptimize)
		<-s.optimizeDone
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
		case <-s.stopOptimize:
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
		if _, err := conn.ExecContext(ctx, "PRAGMA optimize"); err != nil {
			return fmt.Errorf("gather planner statistics: %w", err)
		}
		return nil
	})
}

// WithTx implements store.Store. A transaction that waited past busy_timeout for a
// writer outside the write gate fails with a *store.ConflictError.
func (s *Store) WithTx(ctx context.Context, fn func(store.Tx) error) error {
	return s.writeTx(ctx, func(tx *Tx) error { return fn(tx) })
}

// writeTx runs fn in one write transaction and commits when fn returns nil.
func (s *Store) writeTx(ctx context.Context, fn func(*Tx) error) error {
	return s.withWriteConn(ctx, func(conn *sql.Conn) error {
		sqlTx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return conflictOrErr(fmt.Errorf("begin transaction: %w", err))
		}
		defer func() { _ = sqlTx.Rollback() }()

		// The write lock is held from here to the commit, so a transaction that commits
		// later reads a later clock, as Postgres's NOW() does for a later transaction.
		tx := &Tx{q: s.writeQ.WithTx(sqlTx), now: time.Now().UnixMicro()}
		if err := fn(tx); err != nil {
			return conflictOrErr(err)
		}
		if err := sqlTx.Commit(); err != nil {
			return conflictOrErr(fmt.Errorf("commit transaction: %w", err))
		}
		return nil
	})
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
	gate, err := s.lockGate(ctx)
	if err != nil {
		return err
	}
	defer releaseLock(gate)
	return fn(conn)
}

// lockGate takes the write gate. It returns at once when no other process holds it;
// otherwise it waits until the kernel hands the gate over, or until ctx ends. Each call
// opens the lock file anew, so a wait that ctx abandoned holds its own open file and
// releases only its own lock.
func (s *Store) lockGate(ctx context.Context) (*os.File, error) {
	path := s.path + ".write.lock"
	gate, err := tryLockPath(path)
	if !errors.Is(err, errLocked) {
		return gate, err
	}

	gate, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the write gate: %w", err)
	}
	locked := make(chan error, 1)
	// Ends when the gate is free; nothing else touches gate until it has.
	go func() { locked <- lockFile(gate, true) }()
	select {
	case err := <-locked:
		if err != nil {
			_ = gate.Close()
			return nil, fmt.Errorf("take the write gate: %w", err)
		}
		return gate, nil
	case <-ctx.Done():
		// Releases the gate if the abandoned wait takes it.
		go func() {
			if <-locked == nil {
				releaseLock(gate)
				return
			}
			_ = gate.Close()
		}()
		return nil, fmt.Errorf("wait for the write gate: %w", ctx.Err())
	}
}

// TryLock implements store.Store with an OS file lock on <file>.lock-<key>: one holder
// in every process that opens the file, this one included. The OS drops the lock when
// the holder's process exits, so a crashed holder leaves nothing to expire.
func (s *Store) TryLock(_ context.Context, key int64) (unlock func(), ok bool, err error) {
	f, err := tryLockPath(s.path + ".lock-" + strconv.FormatInt(key, 10))
	if errors.Is(err, errLocked) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("take lock %d: %w", key, err)
	}
	var once sync.Once
	return func() { once.Do(func() { releaseLock(f) }) }, true, nil
}

// tryLockPath opens path, and creates it, and takes its lock without waiting. It fails
// with errLocked when another open file holds the lock.
func tryLockPath(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := lockFile(f, false); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// releaseLock releases the lock on f and closes it. Closing alone releases a flock;
// the explicit unlock also releases a Windows lock at once.
func releaseLock(f *os.File) {
	if err := errors.Join(unlockFile(f), f.Close()); err != nil {
		slog.Warn("sqlite_unlock_failed", "path", f.Name(), "err", err)
	}
}

// conflictOrErr returns err as a *store.ConflictError when SQLite gave up waiting for
// the write lock (SQLITE_BUSY), and unchanged otherwise. The transaction wrote nothing.
func conflictOrErr(err error) error {
	var sqliteErr *moderncsqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == sqlite3.SQLITE_BUSY {
		return &store.ConflictError{Code: "SQLITE_BUSY", Err: err}
	}
	return err
}

// isUniqueViolation reports whether err is a write that a unique index refused.
func isUniqueViolation(err error) bool {
	var sqliteErr *moderncsqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}

// Tx implements store.Tx on a SQLite write transaction.
type Tx struct {
	q *platformsqlite.Queries
	// now is the transaction's clock, in microseconds since the Unix epoch: every row it
	// writes gets the same time, as with Postgres's NOW().
	now int64
}

var _ store.Tx = (*Tx)(nil)
