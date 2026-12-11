package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib" // Register the pgx database/sql driver for golang-migrate.

	pgmigrations "github.com/continua-ai/continua/db/platform/migrations/postgres"
	enginemigrations "github.com/continua-ai/continua/engine/db/migrations/postgres"
)

const (
	// MigrationLockKey is the Postgres advisory lock that MigratePlatform and
	// MigrateEngine hold while they migrate.
	MigrationLockKey int64 = 7_246_301_301
	// migrationLockRetry is the pause between pg_try_advisory_lock attempts.
	migrationLockRetry = 50 * time.Millisecond
	// engineMigrationsTable records the engine schema version apart from the
	// platform's schema_migrations. continua-engine migrate uses the same table.
	engineMigrationsTable = "engine_schema_migrations"
	// syncIngestMigration is the platform migration that drops async ingest (#442).
	syncIngestMigration = 27
)

// NewPlatformMigrator returns a migrator for the platform migrations. The
// caller closes it.
func NewPlatformMigrator(databaseURL string) (*migrate.Migrate, error) {
	return newMigrator(databaseURL, pgmigrations.Migrations, &postgres.Config{})
}

// MigratePlatform applies the pending platform migrations. It changes nothing
// while migration 27 cannot run safely (checkSyncIngestUpgrade).
func MigratePlatform(ctx context.Context, databaseURL string) error {
	return migrateUp(ctx, "platform", databaseURL, pgmigrations.Migrations, &postgres.Config{}, checkSyncIngestUpgrade)
}

// MigrateEngine applies the pending engine migrations.
func MigrateEngine(ctx context.Context, databaseURL string) error {
	return migrateUp(ctx, "engine", databaseURL, enginemigrations.Migrations, &postgres.Config{
		MigrationsTable: engineMigrationsTable,
	}, nil)
}

// migrateUp applies the pending migrations from source while it holds
// MigrationLockKey, so processes that migrate one database at the same time
// apply each migration once, and the later ones find nothing to apply. A
// non-nil preflight runs under the lock before any migration. ctx bounds the
// wait for the lock and the preflight, because golang-migrate takes no context.
func migrateUp(
	ctx context.Context,
	name, databaseURL string,
	source fs.FS,
	config *postgres.Config,
	preflight func(context.Context, *pgx.Conn, *migrate.Migrate) error,
) (err error) {
	lockCtx, cancel := context.WithTimeout(ctx, migrate.DefaultLockTimeout)
	defer cancel()
	lockConn, err := lockMigrations(lockCtx, databaseURL)
	if err != nil {
		return fmt.Errorf("apply %s migrations: %w", name, err)
	}
	// Closing the session releases its advisory lock.
	defer func() { err = errors.Join(err, lockConn.Close(context.Background())) }()

	m, err := newMigrator(databaseURL, source, config)
	if err != nil {
		return fmt.Errorf("apply %s migrations: %w", name, err)
	}
	defer func() {
		sourceErr, dbErr := m.Close()
		err = errors.Join(err, sourceErr, dbErr)
	}()

	if preflight != nil {
		if err := preflight(ctx, lockConn, m); err != nil {
			return fmt.Errorf("apply %s migrations: %w", name, err)
		}
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply %s migrations: %w", name, withoutMigrationSQL(m, err))
	}
	return nil
}

// withoutMigrationSQL drops the SQL that golang-migrate puts in a database
// error. For a failed migration that SQL is the whole migration file, and it
// hides the database's own message, so the version that failed takes its place.
// An error with no message or no cause of its own is returned as it is.
func withoutMigrationSQL(m interface{ Version() (uint, bool, error) }, err error) error {
	var dbErr database.Error
	if !errors.As(err, &dbErr) {
		var dbErrPtr *database.Error
		if !errors.As(err, &dbErrPtr) || dbErrPtr == nil {
			return err
		}
		dbErr = *dbErrPtr
	}
	if dbErr.Err == "" || dbErr.OrigErr == nil {
		return err
	}
	if version, dirty, versionErr := m.Version(); versionErr == nil && dirty {
		return fmt.Errorf("version %d: %s: %w", version, dbErr.Err, dbErr.OrigErr)
	}
	return fmt.Errorf("%s: %w", dbErr.Err, dbErr.OrigErr)
}

// checkSyncIngestUpgrade refuses to migrate when migration 27 cannot run
// safely. It runs before m.Up, so a refusal changes nothing.
//
// Migration 27 drops the table that holds the batches an older server accepted
// with 202, so it must wait until each of them is ingested. And a database
// marked as version 27 that still has that table never ran migration 27, after
// a wrong `migrate force 27`: later migrations and the 27 down migration do not
// expect its schema. Migration 27 checks the pending batches again in SQL, as a
// backstop.
func checkSyncIngestUpgrade(ctx context.Context, conn *pgx.Conn, m *migrate.Migrate) error {
	version, dirty, err := m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read migration version: %w", err)
	}
	// m.Up reports any other dirty version with the usual recovery.
	if version > syncIngestMigration || (dirty && version != syncIngestMigration) {
		return nil
	}

	var hasPayloads bool
	if err := conn.QueryRow(ctx,
		"SELECT to_regclass('ingest_batch_payloads') IS NOT NULL").Scan(&hasPayloads); err != nil {
		return fmt.Errorf("find async batch payloads: %w", err)
	}
	if !hasPayloads {
		return nil
	}

	rows, err := conn.Query(ctx, `
		SELECT format('batch_id=%s batch_key=%s', b.id, b.batch_key), COUNT(*) OVER ()
		FROM ingest_batch_payloads AS p
		JOIN ingest_batches AS b ON b.id = p.batch_id
		WHERE b.status <> 'failed'
		ORDER BY b.server_received_at, b.id
		LIMIT 10`)
	if err != nil {
		return fmt.Errorf("list async batches: %w", err)
	}
	type pendingBatch struct {
		Label string
		Total int
	}
	pending, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pendingBatch])
	if err != nil {
		return fmt.Errorf("list async batches: %w", err)
	}
	if len(pending) == 0 {
		if version != syncIngestMigration {
			return nil
		}
		return errors.New("the database is marked as version 27, but migration 27 did not complete: " +
			"the async ingest tables are still there. Run `continua migrate force 26`, then start again")
	}

	labels := make([]string, len(pending))
	for i, batch := range pending {
		labels[i] = batch.Label
	}
	list := strings.Join(labels, ", ")
	total := pending[0].Total
	if total > len(pending) {
		list += fmt.Sprintf(" (and %d more)", total-len(pending))
	}
	count := fmt.Sprintf("%d async ingest batches are", total)
	if total == 1 {
		count = "1 async ingest batch is"
	}
	start := fmt.Sprintf("The database stays at version %d. Start", version)
	if version == syncIngestMigration {
		start = "Run `continua migrate force 26`, then start"
	}
	return fmt.Errorf("%s accepted with 202 and not ingested yet: %s. %s the previous release until each "+
		"batch is completed or failed, then start this release again. If a batch stays queued, re-queue its "+
		"River job first: see \"Upgrade with async batches still pending\" in the self-hosting guide. "+
		"To discard a batch instead, delete its ingest_batches row", count, list, start)
}

// lockMigrations takes MigrationLockKey on a dedicated session and returns it.
// golang-migrate waits for its own lock with a blocking pg_advisory_lock, and
// that waiting statement holds a snapshot. The engine's CREATE INDEX
// CONCURRENTLY migrations wait for every older snapshot, so the lock holder and
// the waiter deadlock, and Postgres can kill the migration and leave its
// version dirty. Polling pg_try_advisory_lock holds no snapshot between
// attempts. It gives up when ctx ends.
func lockMigrations(ctx context.Context, databaseURL string) (_ *pgx.Conn, err error) {
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect for migration lock: %w", err)
	}
	defer func() {
		if err != nil {
			_ = conn.Close(context.Background())
		}
	}()

	retry := time.NewTicker(migrationLockRetry)
	defer retry.Stop()
	for {
		var locked bool
		err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", MigrationLockKey).Scan(&locked)
		switch {
		case ctx.Err() != nil:
			// Checked first: the deadline can also expire during an attempt.
			return nil, fmt.Errorf("another process holds the migration lock: %w", ctx.Err())
		case err != nil:
			return nil, fmt.Errorf("try migration lock: %w", err)
		case locked:
			return conn, nil
		}
		select {
		case <-ctx.Done():
		case <-retry.C:
		}
	}
}

func newMigrator(databaseURL string, source fs.FS, config *postgres.Config) (*migrate.Migrate, error) {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	driver, err := postgres.WithInstance(db, config)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create postgres migration driver: %w", err)
	}

	sourceDriver, err := iofs.New(source, ".")
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create migration source: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", sourceDriver, "postgres", driver)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create migrator: %w", err)
	}
	return m, nil
}
