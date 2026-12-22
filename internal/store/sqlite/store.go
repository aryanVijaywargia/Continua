// Package sqlite implements store.Store on one SQLite file, and applies the platform
// migrations of db/schema to it. File is the part that knows no table: the connections, the
// write gate and the migrations. internal/coding keeps its own file with it.
//
// Connections. A File opens the file twice: one write connection (MaxOpenConns 1,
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
// Differences from the Postgres store (internal/store/pg):
//   - Times are microseconds since the Unix epoch, and read back as UTC.
//   - A span's cost is stored unrounded, so a cost below 0.0000005 is kept (#373). A
//     trace's total cost is the sum rounded to 6 decimals.
//   - The span triggers of the schema keep a trace's span totals, so RollupTrace reads
//     the trace row only (#522).
//   - Search finds words with the FTS5 table fts_meta, which folds case and diacritics
//     but has no stemmer: "checkouts" does not match "checkout", where Postgres matches
//     word stems (#614). The substring match is a LIKE, whose case folding covers ASCII
//     letters only. A trace search is newest first in each group of matches unless
//     filter.ByRank is set, where Postgres always ranks the matches (see
//     ListTracesFiltered and SearchSpans).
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
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/db/schema"
	"github.com/continua-ai/continua/internal/filelock"
	"github.com/continua-ai/continua/internal/store"
)

// ErrReadOnly reports a write to a store that OpenReadOnly opened.
var ErrReadOnly = errors.New("sqlite: the store is open read-only")

// ErrSchemaTooOld reports a file whose schema version is older than the migrations this
// binary holds. The next continua serve migrates it.
var ErrSchemaTooOld = errors.New("database schema is older than this binary")

// Store implements store.Store on one SQLite file.
type Store struct {
	*File
	// q runs the reads on the read pool.
	q *platformsqlite.Queries
	// writeQ holds every query prepared once on the write connection. A write
	// transaction runs them with WithTx.
	writeQ *platformsqlite.Queries

	// payloadLocks holds a chan struct{} of capacity 1 for each project whose payload index
	// catches up. It holds a value while a catch-up runs.
	payloadLocks sync.Map
}

var _ store.Store = (*Store)(nil)

// Open opens the SQLite file at path, and creates it and its directory when they do not
// exist. It applies the platform migrations before it returns, so it fails with
// SQLITE_BUSY after 5 s when another program holds the file's write lock (see the
// package comment). Close releases the store.
func Open(ctx context.Context, path string) (*Store, error) {
	s := &Store{}
	file, err := OpenFile(ctx, path, Component{
		Name:       "platform",
		Migrations: schema.Platform,
		Prepare: func(ctx context.Context, write *sql.DB) (io.Closer, error) {
			var err error
			s.writeQ, err = platformsqlite.Prepare(ctx, write)
			return s.writeQ, err
		},
	})
	if err != nil {
		return nil, err
	}
	s.File, s.q = file, platformsqlite.New(file.read)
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
	file, err := OpenFileReadOnly(ctx, path, Component{Name: "platform", Migrations: schema.Platform})
	if err != nil {
		return nil, err
	}
	return &Store{File: file, q: platformsqlite.New(file.read)}, nil
}

// OpenFileReadOnly opens the SQLite file at path for reads, as OpenReadOnly does, when it has
// the component in the version that this binary migrates to. It does not prepare the component.
// Each connection runs the statements of setup first, which can make temporary views.
func OpenFileReadOnly(ctx context.Context, path string, component Component, setup ...string) (*File, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := checkSchemaVersion(ctx, path, component); err != nil {
		return nil, err
	}
	connector, err := moderncsqlite.NewConnector(fileURI(path) + "?mode=rw&" + component.readPragmas())
	if err != nil {
		return nil, fmt.Errorf("open %s for reads: %w", path, err)
	}
	read := sql.OpenDB(setupConnector{Connector: connector, setup: setup})
	read.SetMaxOpenConns(readConns)
	read.SetMaxIdleConns(readConns)
	return &File{path: path, read: read}, nil
}

// setupConnector opens query-only connections that have run some statements before.
type setupConnector struct {
	driver.Connector
	setup []string
}

func (c setupConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil || len(c.setup) == 0 {
		return conn, err
	}
	// A query-only connection makes no temporary view either.
	statements := slices.Concat([]string{"PRAGMA query_only = 0"}, c.setup, []string{"PRAGMA query_only = 1"})
	for _, statement := range statements {
		if _, err := conn.(driver.ExecerContext).ExecContext(ctx, statement, nil); err != nil {
			return nil, errors.Join(fmt.Errorf("set up a connection: %w", err), conn.Close())
		}
	}
	return conn, nil
}

// checkSchemaVersion fails unless the component of the file at path has the version that this
// binary migrates to.
func checkSchemaVersion(ctx context.Context, path string, component Component) error {
	migrations, err := fs.Glob(component.Migrations, "*.sql")
	if err != nil {
		return fmt.Errorf("list %s migrations: %w", component.Name, err)
	}
	versions, err := SchemaVersions(ctx, path)
	var sqliteErr *moderncsqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_READONLY_DIRECTORY {
		return fmt.Errorf("SQLite must create its -wal and -shm files for a read, and %s is read-only: %w", filepath.Dir(path), err)
	}
	if err != nil {
		return err
	}
	version := versions[component.Name]
	switch {
	case version > len(migrations):
		return fmt.Errorf("%w: %s has %s schema version %d, this binary knows %d", ErrSchemaTooNew, path, component.Name, version, len(migrations))
	case version < len(migrations):
		return fmt.Errorf("%w: %s has %s schema version %d, this binary migrates to %d", ErrSchemaTooOld, path, component.Name, version, len(migrations))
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
func (s *Store) WithEngineTx(ctx context.Context, fn func(*sql.Tx, store.Tx) error) error {
	return s.withWriteConn(ctx, func(conn *sql.Conn) error {
		return inWriteTx(context.WithoutCancel(ctx), conn, s.writeQ, func(tx *Tx) error { return fn(tx.sql, tx) })
	})
}

// WriteDB lets the engine journal prepare its queries on the write connection. Only
// WithEngineTx may run them: a write outside it skips the write gate.
func (s *Store) WriteDB() *sql.DB {
	return s.write
}

// writeTx runs fn in one write transaction and commits when fn returns nil.
func (s *Store) writeTx(ctx context.Context, fn func(*Tx) error) error {
	return s.withWriteConn(ctx, func(conn *sql.Conn) error { return inWriteTx(ctx, conn, s.writeQ, fn) })
}

// inWriteTx runs fn in one transaction on the write connection. q holds the prepared
// platform queries.
func inWriteTx(ctx context.Context, conn *sql.Conn, q *platformsqlite.Queries, fn func(*Tx) error) error {
	return inSQLTx(ctx, conn, func(sqlTx *sql.Tx) error {
		// The write lock is held from here to the commit, so a transaction that commits
		// later reads a later clock, as Postgres's NOW() does for a later transaction.
		tx := &Tx{q: q.WithTx(sqlTx), sql: sqlTx, now: time.Now().UnixMicro()}
		if err := fn(tx); err != nil {
			return err
		}
		if err := tx.q.IndexNewRows(ctx); err != nil {
			return fmt.Errorf("index new rows: %w", err)
		}
		return nil
	})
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
	path, err := filepath.EvalSymlinks(s.path)
	if err != nil {
		return "", fmt.Errorf("resolve the path of lock %d: %w", key, err)
	}
	return path + ".lock-" + strconv.FormatInt(key, 10), nil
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
	// writes gets the same time, as with Postgres's NOW().
	now int64
}

var _ store.Tx = (*Tx)(nil)
