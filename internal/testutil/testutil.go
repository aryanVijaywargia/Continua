// Package testutil provides shared utilities for testing.
package testutil

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store/pg"
)

// DatabaseURL returns TEST_DATABASE_URL, the Postgres database of the tests that need
// Postgres. It skips the test when the variable is not set, or in short mode.
func DatabaseURL(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping a Postgres test in short mode")
	}
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("Skipping a Postgres test: TEST_DATABASE_URL is not set")
	}
	return dbURL
}

// TestDB returns a connection pool on the Postgres test database at TEST_DATABASE_URL,
// with the platform and engine migrations applied. It skips the test when
// TEST_DATABASE_URL is not set, and fails it when the database is set but unreachable.
func TestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	dbURL := DatabaseURL(t)

	pool, err := pgxpool.New(ctx, dbURL)
	require.NoError(t, err, "connect to TEST_DATABASE_URL")
	t.Cleanup(pool.Close)
	require.NoError(t, pool.Ping(ctx), "ping TEST_DATABASE_URL")
	require.NoError(t, applyRepoMigrations(ctx, dbURL), "apply test migrations")
	return pool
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

// DirNames returns the names of the entries of dir.
func DirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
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

// ToolArgs returns the required arguments of a tool with the JSON schema inputSchema and
// the API path path. It takes each from values by name, and id by the part of path before
// {id}. A test that runs every tool fails here when a new tool needs a new value.
func ToolArgs(t *testing.T, inputSchema []byte, path string, values map[string]any) map[string]any {
	t.Helper()
	var schema struct{ Required []string }
	require.NoError(t, json.Unmarshal(inputSchema, &schema))
	args := map[string]any{}
	for _, name := range schema.Required {
		key := name
		if name == "id" {
			key, _, _ = strings.Cut(path, "{id}")
		}
		require.Contains(t, values, key, "add a value for the argument %s of %s", name, path)
		args[name] = values[key]
	}
	return args
}
