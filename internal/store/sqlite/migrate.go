package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
)

// ErrSchemaTooNew reports a file whose schema version is newer than the migrations
// this binary holds: a newer continua wrote it.
var ErrSchemaTooNew = errors.New("database schema is newer than this binary")

// Migrate applies the migrations in fsys that the file behind db does not have yet,
// in one transaction. fsys holds files named NNNN_<name>.sql, numbered from 0001
// without gaps, such as schema.Platform. The table schema_versions keeps one version
// per component, so the platform and the engine (#457) share a file and migrate apart.
// A second run applies nothing and writes nothing. A file with a newer version than
// fsys knows fails with ErrSchemaTooNew and stays as it is.
//
// Migrate sets auto_vacuum=INCREMENTAL when the file has no table yet, because a file
// keeps that setting from its first table on. The other pragmas are per connection and
// belong to whoever opens db; with busy_timeout set, a second process that migrates at
// the same moment waits for the first and then finds nothing to do.
func Migrate(ctx context.Context, db *sql.DB, component string, fsys fs.FS) (err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open connection: %w", err)
	}
	defer func() {
		// A connection that a failed ROLLBACK discarded is closed already.
		if closeErr := conn.Close(); !errors.Is(closeErr, sql.ErrConnDone) {
			err = errors.Join(err, closeErr)
		}
	}()
	return migrateConn(ctx, conn, component, fsys)
}

// MigrateComponent applies the migrations of component in fsys, as Migrate does, on the
// store's write connection under the write gate. The engine journal (#457) creates its
// tables with it on the first engine write, while the server runs. As WithTx does, it
// fails with a *store.ConflictError after waiting past busy_timeout for another writer.
func (s *Store) MigrateComponent(ctx context.Context, component string, fsys fs.FS) error {
	return s.withWriteConn(ctx, func(conn *sql.Conn) error {
		return conflictOrErr(migrateConn(ctx, conn, component, fsys))
	})
}

// migrateConn is Migrate on one connection.
func migrateConn(ctx context.Context, conn *sql.Conn, component string, fsys fs.FS) (err error) {
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return fmt.Errorf("list %s migrations: %w", component, err)
	}
	for i, name := range names {
		if number, _, _ := strings.Cut(name, "_"); number != fmt.Sprintf("%04d", i+1) {
			return fmt.Errorf("%s migration %s: want number %04d", component, name, i+1)
		}
	}

	var tables int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tables); err != nil {
		return fmt.Errorf("count tables: %w", err)
	}
	if tables == 0 {
		// The pragma alone does not take once the first page exists, and opening a
		// connection with journal_mode=WAL writes it. VACUUM rebuilds the empty file.
		if _, err := conn.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL; VACUUM"); err != nil {
			return fmt.Errorf("set auto_vacuum: %w", err)
		}
	}

	// IMMEDIATE takes the write lock before the version read, so two processes that
	// start together cannot both apply a migration.
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin %s migrations: %w", component, err)
	}
	defer func() {
		if err != nil {
			if _, rollbackErr := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); rollbackErr != nil {
				// Discard the connection, which may still be in the transaction, so the
				// pool does not hand it out again.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				err = errors.Join(err, rollbackErr)
			}
		}
	}()
	version, err := schemaVersion(ctx, conn, component)
	if err != nil {
		return err
	}
	if version > len(names) {
		return fmt.Errorf("%w: %s schema version %d, this binary knows %d", ErrSchemaTooNew, component, version, len(names))
	}
	if version > 0 && version < len(names) {
		// A migration can read every row: fts_meta takes 8 s for 1,000,000 spans.
		slog.Info("sqlite_migrating", "component", component, "from_version", version, "to_version", len(names))
	}
	// From here the end of ctx does not stop it: minutes of work would be undone, and the next start would begin again.
	ctx = context.WithoutCancel(ctx)
	for _, name := range names[version:] {
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("read %s migration %s: %w", component, name, err)
		}
		if _, err := conn.ExecContext(ctx, string(body)); err != nil {
			return fmt.Errorf("apply %s migration %s: %w", component, name, err)
		}
	}
	// Rewriting an unchanged version changes no page, so a run with nothing to apply
	// commits no change.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO schema_versions (component, version) VALUES (?, ?)
		ON CONFLICT (component) DO UPDATE SET version = excluded.version`,
		component, len(names)); err != nil {
		return fmt.Errorf("record %s schema version: %w", component, err)
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit %s migrations: %w", component, err)
	}
	return nil
}

// schemaVersion returns the schema version of component, 0 for a component that has
// none yet. It creates schema_versions on a new file.
func schemaVersion(ctx context.Context, conn *sql.Conn, component string) (int, error) {
	if _, err := conn.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_versions (
		    component TEXT    NOT NULL PRIMARY KEY,
		    version   INTEGER NOT NULL
		) STRICT`); err != nil {
		return 0, fmt.Errorf("create schema_versions: %w", err)
	}
	var version int
	err := conn.QueryRowContext(ctx, "SELECT version FROM schema_versions WHERE component = ?", component).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read %s schema version: %w", component, err)
	}
	return version, nil
}
