package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// ErrInUse reports that a connection, in this process or another, has the SQLite file
// open.
var ErrInUse = errors.New("the database file is open")

// gatePath returns the path of the write gate of the SQLite file at path.
func gatePath(path string) string {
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
// it (busy_timeout). A file that does not exist is not in use, and InUse does not create
// it.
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
	if isBusy(err) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock %s: %w", path, err)
	}
	return false, nil
}

// Delete deletes the SQLite file at path, its WAL and shared-memory files, and its write
// gate, and no other file. It refuses with ErrInUse, and deletes nothing, while a
// connection has the file open (InUse) or a writer holds the write gate. A file that does
// not exist is not an error.
func Delete(ctx context.Context, path string) error {
	gate, err := tryLockPath(gatePath(path))
	if errors.Is(err, errLocked) {
		return ErrInUse
	}
	if err != nil {
		return err
	}
	err = deleteUnlessInUse(ctx, path)
	// Windows removes no open file, so the gate closes before its file goes.
	releaseLock(gate)
	if err != nil {
		return err
	}
	return removeIfExists(gatePath(path))
}

// deleteUnlessInUse deletes the file at path, its WAL and its shared-memory file, unless
// a connection has the file open. Its caller holds the write gate, which a store takes
// before its first connection to the file, so no store connects between the check and
// the deletes.
func deleteUnlessInUse(ctx context.Context, path string) error {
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

// SchemaVersions returns the schema version that Migrate recorded for each component in
// the SQLite file at path. It neither creates nor migrates the file. A read-only
// connection would leave the shared-memory file behind when no other connection has the
// file open; this query-only one removes it at close, as a store does.
func SchemaVersions(ctx context.Context, path string) (versions map[string]int, err error) {
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=rw&_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	rows, err := db.QueryContext(ctx, "SELECT component, version FROM schema_versions")
	if err != nil {
		return nil, fmt.Errorf("read the schema versions of %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	versions = make(map[string]int)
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
