// Package journal is the store of the engine v2 call journal (#578): runs, steps,
// gates, payloads, policy versions and executors, in the platform SQLite file.
//
// Schema. The server does not create the engine tables at start. The first write
// (Store.WithTx) applies db/schema/engine and records its version as the component
// "engine" of schema_versions, once, also when writes race: a mutex orders the writes
// of this process, and sqlite.Migrate's BEGIN IMMEDIATE those of another process on the
// same file. A read on a file without the engine tables creates nothing: a get finds
// nothing (ErrNotFound), and a list or a count is empty. A read never migrates and never
// waits for a writer: on tables of another version it fails, with ErrSchemaOutdated or
// ErrSchemaTooNew. The process that owns the engine migrates older tables before it
// reads (internal/engine/supervisor).
//
// One writer. Every write runs in a write transaction of the platform store
// (sqlite.Store.WithEngineTx), on its one write connection and under its write gate. So
// the engine adds no writer to the file, and a call's step and its span can commit in
// one transaction (#455). Reads run in a read transaction on the platform store's read
// pool, so a run and its steps come from one snapshot.
//
// The store keeps rows; its caller decides the transitions. The store assigns what
// must be unique: run and gate ids, a step's seq and completion order, the next policy
// version, and payload hashes.
package journal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"sync/atomic"
	"time"

	"github.com/continua-ai/continua/db/gen/go/enginesqlite"
	engineschema "github.com/continua-ai/continua/db/schema/engine"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// component names the engine tables in schema_versions.
const component = "engine"

// ErrNotFound reports a run, step, gate, payload, executor or policy version that the
// journal does not have, or that belongs to another project. It is a store.ErrNotFound.
var ErrNotFound = fmt.Errorf("journal: %w", store.ErrNotFound)

// ErrSchemaOutdated reports a read on engine tables that are older than this binary.
// Migrate, or the next write, migrates them.
var ErrSchemaOutdated = errors.New("journal: the engine tables are older than this binary")

// ErrSchemaTooNew reports engine tables that a newer continua wrote. This binary neither
// reads nor writes them.
var ErrSchemaTooNew = sqlite.ErrSchemaTooNew

// Store is the journal on one platform SQLite store.
type Store struct {
	db *sqlite.Store
	// ready is true once the file had the engine tables at this binary's version.
	// Another process can migrate them later: Migrate and CheckSchema look again.
	ready atomic.Bool
}

// New returns the journal on db. It touches no table: the first write creates the
// engine tables.
func New(db *sqlite.Store) *Store {
	return &Store{db: db}
}

// Tx is one write transaction of the journal. Its reads see its own writes.
type Tx struct {
	reader
	// Platform writes the platform's rows, such as a run's trace or a step's span, in
	// the same transaction.
	Platform store.Tx
	now      time.Time
}

// Now is the transaction's clock: every time that the store sets in it is this one.
func (t *Tx) Now() time.Time {
	return t.now
}

// WithTx runs fn in one write transaction and commits when fn returns nil. It creates
// the engine tables first, when the file does not have them.
func (s *Store) WithTx(ctx context.Context, fn func(*Tx) error) error {
	if !s.ready.Load() {
		if err := s.Migrate(ctx); err != nil {
			return err
		}
	}
	return s.db.WithEngineTx(ctx, func(sqlTx *sql.Tx, platform store.Tx) error {
		// Microseconds, as the columns store it, so a row reads back as it was written.
		now := time.UnixMicro(time.Now().UnixMicro()).UTC()
		return fn(&Tx{reader: reader{q: enginesqlite.New(sqlTx)}, Platform: platform, now: now})
	})
}

// Migrate creates the engine tables, or brings older ones to this binary's version. It
// reads their version in the file each time: it applies nothing when another process has
// applied the migrations, and fails with ErrSchemaTooNew when a newer one has.
func (s *Store) Migrate(ctx context.Context) error {
	err := s.db.MigrateComponent(ctx, component, engineschema.Migrations)
	s.ready.Store(err == nil)
	if err != nil {
		return fmt.Errorf("migrate the engine tables: %w", err)
	}
	return nil
}

// CheckSchema reads the version of the engine tables in the file, and fails with
// ErrSchemaOutdated or ErrSchemaTooNew when it is not this binary's. A file without the
// engine tables passes.
func (s *Store) CheckSchema(ctx context.Context) error {
	exists, err := s.readSchema(ctx)
	s.ready.Store(exists)
	return err
}

// schemaExists reports whether the file has the engine tables, and fails when their
// version is not this binary's.
func (s *Store) schemaExists(ctx context.Context) (bool, error) {
	if s.ready.Load() {
		return true, nil
	}
	exists, err := s.readSchema(ctx)
	if exists {
		s.ready.Store(true)
	}
	return exists, err
}

// readSchema is schemaExists without the cache. It only reads, so it waits for no writer.
func (s *Store) readSchema(ctx context.Context) (bool, error) {
	migrations, err := fs.Glob(engineschema.Migrations, "*.sql")
	if err != nil {
		return false, fmt.Errorf("list the engine migrations: %w", err)
	}
	var version int
	err = s.db.ReadDB().QueryRowContext(ctx,
		"SELECT version FROM schema_versions WHERE component = ?", component).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the engine schema version: %w", err)
	}
	if known := len(migrations); version != known {
		mismatch := ErrSchemaOutdated
		if version > known {
			mismatch = ErrSchemaTooNew
		}
		return false, fmt.Errorf("%w: engine schema version %d, this binary knows %d", mismatch, version, known)
	}
	return true, nil
}

// read runs fn in one read transaction. On a file without the engine tables it runs
// nothing and returns absent: ErrNotFound for a get, nil for a list or a count.
func read[T any](ctx context.Context, s *Store, absent error, fn func(reader) (T, error)) (T, error) {
	var zero T
	ok, err := s.schemaExists(ctx)
	if err != nil {
		return zero, err
	}
	if !ok {
		return zero, absent
	}
	tx, err := s.db.ReadDB().BeginTx(ctx, nil)
	if err != nil {
		return zero, fmt.Errorf("begin a journal read: %w", err)
	}
	// A read has nothing to commit.
	defer func() { _ = tx.Rollback() }()
	return fn(reader{q: enginesqlite.New(tx)})
}

// reader runs the journal's queries, in a read transaction (Store) or in a write
// transaction (Tx).
type reader struct {
	q *enginesqlite.Queries
}

// rowErr names the row that a get or an update failed on. A row that does not exist is
// ErrNotFound.
func rowErr(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}
