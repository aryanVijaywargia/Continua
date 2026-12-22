package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/continua-ai/continua/internal/filelock"
)

// ErrInUse reports that a connection, in this process or another, has the SQLite file
// open.
var ErrInUse = errors.New("the database file is open")

// gatePath returns the path of the write gate of the SQLite file at path. Every symbolic
// link to the file gives the same gate. A file that does not exist yet has no link to
// resolve.
func gatePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return path + ".write.lock"
}

// Sizes returns the bytes of the SQLite file at path and of its WAL. A file that does
// not exist counts 0.
func Sizes(path string) (file, wal int64, err error) {
	if file, err = fileSize(path); err != nil {
		return 0, 0, err
	}
	if wal, err = fileSize(path + "-wal"); err != nil {
		return 0, 0, err
	}
	return file, wal, nil
}

func fileSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// InUse reports whether a connection, in this process or another, has the SQLite file at
// path open: a server, a command such as continua demo, or a sqlite3 shell. A store opens
// the file in WAL mode, and a connection in WAL mode holds a shared lock on the file for
// as long as it is open, idle or not; InUse asks for an exclusive lock without waiting.
// A connection that opens the file while InUse holds that lock, for a moment, waits for
// it (busy_timeout). A file that does not exist, is not an SQLite database or is damaged
// is not in use: no server can open it. InUse does not create the file.
//
// When no connection has the file open, InUse's own connection is the last to close, and
// SQLite then moves a WAL that a crash left behind into the file, as the next start
// would. The driver offers no way to stop that (SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE), and a
// read-only connection cannot take the exclusive lock.
func InUse(ctx context.Context, path string) (inUse bool, err error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	// locking_mode=EXCLUSIVE makes a connection to a WAL file take an exclusive lock on
	// the file when it first reads it, in place of the shared-memory locks.
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=rw&_pragma=busy_timeout(0)&_pragma=locking_mode(EXCLUSIVE)")
	if err != nil {
		return false, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var tables int
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tables)
	switch {
	case isBusy(err):
		return true, nil
	case err == nil, IsNotADatabase(err):
		return false, nil
	default:
		return false, fmt.Errorf("lock %s: %w", path, err)
	}
}

// Delete deletes the SQLite file at path and its WAL and shared-memory files, and no
// other file. It refuses with ErrInUse, and deletes nothing, while a connection has the
// file open (InUse) or a writer holds the write gate. A file that does not exist is not
// an error.
//
// Delete keeps the gate's empty file. A process that waits for the gate holds that file
// open; were a new file to take its place, that process and a later one would each hold
// a gate.
func Delete(ctx context.Context, path string) error {
	unlock, err := filelock.TryLock(gatePath(path))
	if errors.Is(err, filelock.ErrLocked) {
		return ErrInUse
	}
	if err != nil {
		return err
	}
	// A store creates the file and opens its first connection while it holds the gate,
	// so none connects between the check and the deletes.
	defer unlock()
	inUse, err := InUse(ctx, path)
	if err != nil {
		return err
	}
	if inUse {
		return ErrInUse
	}
	for _, file := range []string{path, path + "-wal", path + "-shm"} {
		err = errors.Join(err, removeIfExists(file))
	}
	return err
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// NeedsMigration reports whether an earlier version wrote the component in the SQLite file at path,
// so that opening it applies migrations, which can take minutes. A file that does not exist, or
// does not have the component yet, needs none that takes long.
func NeedsMigration(ctx context.Context, path string, component Component) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	migrations, err := fs.Glob(component.Migrations, "*.sql")
	if err != nil {
		return false, fmt.Errorf("list %s migrations: %w", component.Name, err)
	}
	versions, err := SchemaVersions(ctx, path)
	version := versions[component.Name]
	return version > 0 && version < len(migrations), err
}

// SchemaVersions returns the schema version that Migrate recorded for each component in
// the SQLite file at path, and no version for a file that Migrate has not run on, such
// as an empty one. It neither creates nor migrates the file. A read-only connection
// would leave the shared-memory file behind when no other connection has the file open;
// this query-only one removes it at close, as a store does, and so moves a WAL that a
// crash left behind into the file (see InUse).
func SchemaVersions(ctx context.Context, path string) (versions map[string]int, err error) {
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=rw&_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	versions = make(map[string]int)
	var tables int
	if err := db.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'schema_versions'").Scan(&tables); err != nil {
		return nil, fmt.Errorf("read the schema versions of %s: %w", path, err)
	}
	if tables == 0 {
		return versions, nil
	}
	rows, err := db.QueryContext(ctx, "SELECT component, version FROM schema_versions")
	if err != nil {
		return nil, fmt.Errorf("read the schema versions of %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var component string
		var version int
		if err := rows.Scan(&component, &version); err != nil {
			return nil, fmt.Errorf("read the schema versions of %s: %w", path, err)
		}
		versions[component] = version
	}
	return versions, rows.Err()
}
