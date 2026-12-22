package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/filelock"
)

const (
	// writePragmas configure the write connection. analysis_limit bounds the rows
	// that PRAGMA optimize reads per index.
	writePragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)" +
		"&_pragma=checkpoint_fullfsync(1)&_pragma=foreign_keys(1)&_pragma=analysis_limit(1000)&_txlock=immediate"
	// readPragmas configure the read connections. Open has switched the file to WAL
	// before the first of them opens. A scan, such as a semantic search, fills a read
	// connection's page cache, and modernc.org/sqlite's allocator keeps that memory
	// when the server is idle again. A 4 KiB page takes an 8 KiB slot there, so the
	// four caches at SQLite's default of 2 MB held about 13 MB (#737). At 500 KiB the
	// OS file cache serves what they miss: the measured reads took as long, or 0.3 ms
	// more.
	readPragmas = "_pragma=busy_timeout(5000)&_pragma=query_only(1)&_pragma=cache_size(-500)"
	// mapPragma lets SQLite read the file through a memory map, as Component.MapReads says. SQLite
	// maps less of a larger file, and reads the rest as usual.
	mapPragma = "&_pragma=mmap_size(2147418112)"
	// readConns is the size of the read pool.
	readConns = 4
	// optimizeInterval is how often a file refreshes the planner's statistics.
	optimizeInterval = time.Hour
)

// File is one SQLite file with its write connection, its read pool and its write gate, as
// the package comment describes them. It knows nothing of the tables: Store is the platform
// on a File, and internal/coding has a File of its own.
type File struct {
	path  string
	reads string // the pragmas of its read connections
	write *sql.DB
	read  *sql.DB
	// prepared holds the statements that Component.Prepare made on the write connection.
	prepared io.Closer

	stopOptimize chan struct{}
	optimizeDone chan struct{}
	closeOnce    sync.Once
	closeErr     error
}

// Component is what a file holds: its name in schema_versions and its migrations.
type Component struct {
	Name       string
	Migrations fs.FS
	// Prepare prepares the component's queries on the write connection, after the
	// migrations. The file closes what it returns before it closes the connection. A nil
	// Prepare prepares nothing.
	Prepare func(ctx context.Context, write *sql.DB) (io.Closer, error)
	// MapReads is for a file whose reads go through very many pages: each page that is not in the
	// small cache of a connection takes a system call, and on a busy computer those take most of the
	// time. The map counts as memory of the process, but the system can take it back at any time. When
	// another program shortens the file meanwhile, a read of the map ends the process: nothing may do
	// that with an open database. Windows does not map: it can't shorten a mapped file, so Rebuild
	// would leave what it removes.
	MapReads bool
}

func (c *Component) readPragmas() string {
	if c.MapReads && runtime.GOOS != "windows" {
		return readPragmas + mapPragma
	}
	return readPragmas
}

// OpenFile opens the SQLite file at path, and creates it and its directory when they do not
// exist. It applies the migrations of component before it returns, so it fails with
// SQLITE_BUSY after 5 s when another program holds the file's write lock (see the package
// comment). Close releases the file.
func OpenFile(ctx context.Context, path string, component Component) (*File, error) {
	// The file holds the user's data: the directory and the file are the owner's only.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create the directory of %s: %w", path, err)
	}
	f := &File{path: path, reads: component.readPragmas(), stopOptimize: make(chan struct{}), optimizeDone: make(chan struct{})}
	if err := f.open(ctx, component); err != nil {
		return nil, errors.Join(err, f.closeDBs())
	}
	// Close stops the loop and waits for it.
	go f.optimizeEvery(optimizeInterval)
	return f, nil
}

// open opens both connection pools. It holds the write gate while it creates the file,
// opens the first connection, migrates and gathers statistics, as a write transaction
// would. A reset that deletes the file holds the gate too, so the file that the store
// opens is the one that it created with mode 0600, or one that was there before.
func (f *File) open(ctx context.Context, component Component) error {
	unlock, err := f.lockGate(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := createOwnerOnly(f.path); err != nil {
		return err
	}

	file := fileURI(f.path) + "?"
	if f.write, err = sql.Open("sqlite", file+writePragmas); err != nil {
		return fmt.Errorf("open %s: %w", f.path, err)
	}
	f.write.SetMaxOpenConns(1)
	if err := Migrate(ctx, f.write, component.Name, component.Migrations); err != nil {
		return err
	}
	// 0x10002 checks every table, not only those this connection has queried: SQLite's
	// advice for a connection that has just opened.
	if _, err := f.write.ExecContext(ctx, "PRAGMA optimize=0x10002"); err != nil {
		return fmt.Errorf("gather planner statistics: %w", err)
	}
	if component.Prepare != nil {
		prepared, err := component.Prepare(ctx, f.write)
		if err != nil {
			return fmt.Errorf("prepare the queries on the write connection: %w", err)
		}
		f.prepared = prepared
	}

	f.read, err = f.MoreReads()
	return err
}

// MoreReads returns another pool like that of ReadDB, for reads that take so long that the others
// would wait for a connection. The caller closes it before the file.
func (f *File) MoreReads() (*sql.DB, error) {
	read, err := sql.Open("sqlite", fileURI(f.path)+"?"+f.reads)
	if err != nil {
		return nil, fmt.Errorf("open %s for reads: %w", f.path, err)
	}
	read.SetMaxOpenConns(readConns)
	read.SetMaxIdleConns(readConns)
	return read, nil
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
func (f *File) Close() error {
	f.closeOnce.Do(func() {
		if f.write == nil {
			// OpenReadOnly opened no write connection and started no background work.
			f.closeErr = f.closeDBs()
			return
		}
		close(f.stopOptimize)
		<-f.optimizeDone
		f.closeErr = errors.Join(f.optimize(context.Background()), f.closeDBs())
	})
	return f.closeErr
}

// closeDBs closes the prepared statements and then both connection pools.
func (f *File) closeDBs() error {
	var err error
	if f.prepared != nil {
		err = f.prepared.Close()
	}
	if f.read != nil {
		err = errors.Join(err, f.read.Close())
	}
	if f.write != nil {
		err = errors.Join(err, f.write.Close())
	}
	return err
}

// optimizeEvery runs PRAGMA optimize every interval until Close, as SQLite advises for
// a long-lived connection: the planner then has statistics for a file that has grown
// since it opened. It closes optimizeDone when it returns.
func (f *File) optimizeEvery(interval time.Duration) {
	defer close(f.optimizeDone)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-f.stopOptimize:
			return
		case <-ticker.C:
			if err := f.optimize(context.Background()); err != nil {
				slog.Warn("sqlite_optimize_failed", "path", f.path, "err", err)
			}
		}
	}
}

// optimize runs PRAGMA optimize, which may write statistics, as a writer.
func (f *File) optimize(ctx context.Context) error {
	return f.withWriteConn(ctx, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, "PRAGMA optimize"); err != nil {
			return fmt.Errorf("gather planner statistics: %w", err)
		}
		return nil
	})
}

// withWriteConn runs fn on the write connection, which one writer of this process has
// at a time, while that writer holds the write gate.
func (f *File) withWriteConn(ctx context.Context, fn func(*sql.Conn) error) error {
	if f.write == nil {
		return ErrReadOnly
	}
	conn, err := f.write.Conn(ctx)
	if err != nil {
		return fmt.Errorf("take the write connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	unlock, err := f.lockGate(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return fn(conn)
}

// lockGate takes the write gate.
func (f *File) lockGate(ctx context.Context) (unlock func(), err error) {
	unlock, err = filelock.Lock(ctx, gatePath(f.path))
	if err != nil {
		return nil, fmt.Errorf("take the write gate: %w", err)
	}
	return unlock, nil
}

// ReadDB lets a package that keeps its own tables, such as the engine journal, run its own
// queries without the write connection. Its connections are query_only: a write on them
// fails.
func (f *File) ReadDB() *sql.DB {
	return f.read
}

// WithSQLTx runs fn in one write transaction and commits when fn returns nil. It fails with
// a *store.ConflictError when it waited past busy_timeout for a writer outside the write
// gate. The platform's own writes go through Store.WithTx, which also indexes the new rows.
func (f *File) WithSQLTx(ctx context.Context, fn func(*sql.Tx) error) error {
	return f.withWriteConn(ctx, func(conn *sql.Conn) error { return inSQLTx(ctx, conn, fn) })
}

// inSQLTx runs fn in one transaction on the write connection.
func inSQLTx(ctx context.Context, conn *sql.Conn, fn func(*sql.Tx) error) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return conflictOrErr(fmt.Errorf("begin transaction: %w", err))
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return conflictOrErr(err)
	}
	if err := tx.Commit(); err != nil {
		return conflictOrErr(fmt.Errorf("commit transaction: %w", err))
	}
	return nil
}

// Rebuild writes the file again without the content of deleted rows, and empties the WAL, so
// no byte of a deleted value stays in the file or in its side files. It fails when a reader
// in another process still needs the WAL after busy_timeout; the caller can try again.
//
// Then it runs done in a transaction, before another process can write: what done notes as
// removed is what this rebuild removed.
func (f *File) Rebuild(ctx context.Context, done func(*sql.Tx) error) error {
	return f.withWriteConn(ctx, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, "VACUUM"); err != nil {
			return conflictOrErr(fmt.Errorf("rebuild %s: %w", f.path, err))
		}
		var busy, frames, moved int
		if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &moved); err != nil {
			return conflictOrErr(fmt.Errorf("empty the WAL of %s: %w", f.path, err))
		}
		if busy != 0 {
			return fmt.Errorf("empty the WAL of %s: %w", f.path, ErrInUse)
		}
		return inSQLTx(ctx, conn, done)
	})
}
