package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/golang-migrate/migrate/v4"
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
)

// NewPlatformMigrator returns a migrator for the platform migrations. The
// caller closes it.
func NewPlatformMigrator(databaseURL string) (*migrate.Migrate, error) {
	return newMigrator(databaseURL, pgmigrations.Migrations, &postgres.Config{})
}

// MigratePlatform applies the pending platform migrations.
func MigratePlatform(ctx context.Context, databaseURL string) error {
	return migrateUp(ctx, "platform", databaseURL, pgmigrations.Migrations, &postgres.Config{})
}

// MigrateEngine applies the pending engine migrations.
func MigrateEngine(ctx context.Context, databaseURL string) error {
	return migrateUp(ctx, "engine", databaseURL, enginemigrations.Migrations, &postgres.Config{
		MigrationsTable: engineMigrationsTable,
	})
}

// migrateUp applies the pending migrations from source while it holds
// MigrationLockKey, so processes that migrate one database at the same time
// apply each migration once, and the later ones find nothing to apply. ctx
// bounds only the wait for the lock, because golang-migrate takes no context.
func migrateUp(ctx context.Context, name, databaseURL string, source fs.FS, config *postgres.Config) (err error) {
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

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply %s migrations: %w", name, err)
	}
	return nil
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
