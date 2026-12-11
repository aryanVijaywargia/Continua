// Package testutil provides shared utilities for testing.
package testutil

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// DefaultTestDBURL is the default database URL for integration tests.
const DefaultTestDBURL = "postgres://continua:continua@localhost:5432/continua_test?sslmode=disable"

// TestDB returns a connection pool for testing.
// Requires TEST_DATABASE_URL environment variable or uses DefaultTestDBURL.
// Skips the test if the database is not available.
func TestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()

	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	dbURL := testDatabaseURL()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Skipf("Skipping test: could not connect to test database: %v", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Skipf("Skipping test: could not ping test database: %v", err)
	}

	if err := applyRepoMigrations(ctx, dbURL); err != nil {
		pool.Close()
		t.Fatalf("apply test migrations: %v", err)
	}

	t.Cleanup(func() {
		pool.Close()
	})

	return pool
}

func testDatabaseURL() string {
	if dbURL := os.Getenv("TEST_DATABASE_URL"); dbURL != "" {
		return dbURL
	}
	return DefaultTestDBURL
}

// NewSQLiteStore returns a SQLite store on a new file in a temp directory, which the
// test closes.
func NewSQLiteStore(t *testing.T) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	return s
}

// EachStore runs fn as a subtest on each store: Postgres on the test database, which
// skips without one, and SQLite on a new file.
func EachStore(t *testing.T, fn func(t *testing.T, s store.Store)) {
	t.Helper()
	t.Run("postgres", func(t *testing.T) { fn(t, pg.New(TestDB(t))) })
	t.Run("sqlite", func(t *testing.T) { fn(t, NewSQLiteStore(t)) })
}

// CreateTestProject creates a test project and returns its ID.
// Automatically cleans up the project after the test.
//
//nolint:revive // Keep testing.T first in shared test helper signatures.
func CreateTestProject(t *testing.T, ctx context.Context, q *platform.Queries) uuid.UUID {
	t.Helper()

	project, err := q.CreateProject(ctx, "test-project-"+uuid.NewString())
	require.NoError(t, err)

	t.Cleanup(func() {
		// Best-effort cleanup - deletes cascade from project
		// Note: DeleteProject doesn't exist in SQLC queries, rely on test DB cleanup
	})

	return project.ID
}

// ForceInsertSQLState makes every insert into table for projectID fail with sqlState
// until the test ends. Tests use it to force a database error, such as a deadlock
// (40P01), that no deterministic schedule of real writers could produce on demand.
//
//nolint:revive // Keep testing.T first in shared test helper signatures.
func ForceInsertSQLState(t *testing.T, pool *pgxpool.Pool, table string, projectID uuid.UUID, sqlState string) {
	t.Helper()
	forceInsertSQLState(t, pool, table, projectID, sqlState, false)
}

// ForceInsertSQLStateOnce makes only the first insert into table for projectID fail with
// sqlState, so a caller that retries succeeds on its next attempt. The returned func
// reports how many inserts the trigger has seen. A sequence counts them, because
// nextval survives the rollback of the transaction that failed.
//
//nolint:revive // Keep testing.T first in shared test helper signatures.
func ForceInsertSQLStateOnce(
	t *testing.T, pool *pgxpool.Pool, table string, projectID uuid.UUID, sqlState string,
) (inserts func() int64) {
	t.Helper()
	name := forceInsertSQLState(t, pool, table, projectID, sqlState, true)
	return func() int64 {
		var n int64
		require.NoError(t, pool.QueryRow(context.Background(),
			fmt.Sprintf(`SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM %s`, name)).Scan(&n))
		return n
	}
}

// forceInsertSQLState installs the trigger behind ForceInsertSQLState and
// ForceInsertSQLStateOnce, and returns the name of its function, trigger, and counting sequence.
func forceInsertSQLState(t *testing.T, pool *pgxpool.Pool, table string, projectID uuid.UUID, sqlState string, once bool) string {
	t.Helper()
	ctx := context.Background()
	name := "force_" + table + "_" + strings.ReplaceAll(projectID.String(), "-", "")
	fail := "TRUE"
	if once {
		fail = fmt.Sprintf("nextval('%s') = 1", name)
	}
	_, err := pool.Exec(ctx, fmt.Sprintf(`
		CREATE SEQUENCE %[1]s;
		CREATE FUNCTION %[1]s() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF %[5]s THEN
				RAISE EXCEPTION 'forced SQLSTATE %[4]s' USING ERRCODE = '%[4]s';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER %[1]s BEFORE INSERT ON %[2]s FOR EACH ROW
		WHEN (NEW.project_id = '%[3]s') EXECUTE FUNCTION %[1]s();`, name, table, projectID, sqlState, fail))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := pool.Exec(ctx, fmt.Sprintf(`DROP TRIGGER %[1]s ON %[2]s; DROP FUNCTION %[1]s(); DROP SEQUENCE %[1]s;`, name, table))
		require.NoError(t, err)
	})
	return name
}

// CreateTestTrace creates a test trace and returns its UUID.
//
//nolint:revive // Keep testing.T first in shared test helper signatures.
func CreateTestTrace(t *testing.T, ctx context.Context, q *platform.Queries, projectID uuid.UUID, traceID string) uuid.UUID {
	t.Helper()

	trace, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)

	return trace.ID
}

// Ptr returns a pointer to the given value.
// Useful for creating pointers to literals in test code.
func Ptr[T any](v T) *T {
	return &v
}

// StrPtr returns a pointer to the given string.
func StrPtr(s string) *string {
	return &s
}

// IntPtr returns a pointer to the given int.
func IntPtr(i int) *int {
	return &i
}

// Int32Ptr returns a pointer to the given int32.
func Int32Ptr(i int32) *int32 {
	return &i
}

// Int64Ptr returns a pointer to the given int64.
func Int64Ptr(i int64) *int64 {
	return &i
}

// BoolPtr returns a pointer to the given bool.
func BoolPtr(b bool) *bool {
	return &b
}

// UniqueID returns a unique ID string for use in tests.
func UniqueID(prefix string) string {
	return prefix + "-" + uuid.New().String()[:8]
}

// PgtypeUUID converts a uuid.UUID to pgtype.UUID for use in SQLC params.
func PgtypeUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

// PgtypeTimestamptz converts a time.Time to pgtype.Timestamptz.
func PgtypeTimestamptz(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: true}
}

// PgtypeTimestamptzPtr converts a *time.Time to pgtype.Timestamptz.
func PgtypeTimestamptzPtr(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{Valid: false}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

// PgtypeNumericFromFloat64 converts a float64 to pgtype.Numeric.
func PgtypeNumericFromFloat64(f float64) pgtype.Numeric {
	var n pgtype.Numeric
	_ = n.Scan(strconv.FormatFloat(f, 'f', -1, 64))
	return n
}

// applyRepoMigrations applies the platform and engine migrations the way the
// server does. ctx bounds only the wait for the migration lock.
func applyRepoMigrations(ctx context.Context, databaseURL string) error {
	if err := pg.MigratePlatform(ctx, databaseURL); err != nil {
		return err
	}
	return pg.MigrateEngine(ctx, databaseURL)
}
