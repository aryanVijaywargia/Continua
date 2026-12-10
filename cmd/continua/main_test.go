package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestRunMigrationsDownRejectsTerminatedTracesWithIdentifiers(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	t.Setenv("DATABASE_URL", db.databaseURL)

	_, err := db.pool.Exec(context.Background(), `
		INSERT INTO projects (id, name, api_key_hash)
		VALUES ($1, $2, $3)
	`, defaultPlatformProjectID, "rollback guard test", "test-api-key-hash")
	if err != nil {
		t.Fatalf("insert project: %v", err)
	}

	traceRowID := uuid.New()
	traceExternalID := "terminated-rollback-trace"
	_, err = db.pool.Exec(context.Background(), `
		INSERT INTO traces (
		    id,
		    project_id,
		    trace_id,
		    name,
		    status,
		    start_time,
		    engine_run_status
		)
		VALUES ($1, $2, $3, $4, 'error', NOW(), 'terminated')
	`, traceRowID, defaultPlatformProjectID, traceExternalID, "terminated rollback guard")
	if err != nil {
		t.Fatalf("insert terminated trace: %v", err)
	}

	// Step down through 000017, whose down migration holds the guard, whatever the
	// number of later migrations.
	var version int
	require.NoError(t, db.pool.QueryRow(context.Background(), "SELECT version FROM schema_migrations").Scan(&version))
	err = runMigrationsDown(version - 16)
	if err == nil {
		t.Fatal("expected migrating down through 000017 to fail when terminated trace rows exist")
	}

	message := err.Error()
	if !strings.Contains(message, traceRowID.String()) || !strings.Contains(message, traceExternalID) {
		t.Fatalf("expected rollback error to identify offending trace row, got %q", message)
	}
	if !strings.Contains(message, "terminated rows") {
		t.Fatalf("expected rollback error to mention terminated rows, got %q", message)
	}
}

func TestNewServerApp_RejectsInvalidRetentionConfiguration(t *testing.T) {
	testCases := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name: "history without projection",
			env: map[string]string{
				"ENGINE_HISTORY_RETENTION_AFTER": "720h",
			},
			wantErr: "ENGINE_HISTORY_RETENTION_AFTER requires ENGINE_PROJECTION_RETENTION_AFTER",
		},
		{
			name: "history not greater than projection",
			env: map[string]string{
				"ENGINE_PROJECTION_RETENTION_AFTER": "168h",
				"ENGINE_HISTORY_RETENTION_AFTER":    "168h",
			},
			wantErr: "ENGINE_HISTORY_RETENTION_AFTER must be greater than ENGINE_PROJECTION_RETENTION_AFTER",
		},
		{
			name: "unparseable projection retention",
			env: map[string]string{
				"ENGINE_PROJECTION_RETENTION_AFTER": "not-a-duration",
			},
			wantErr: "ENGINE_PROJECTION_RETENTION_AFTER must be a valid duration",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://continua:continua@localhost:5432/continua?sslmode=disable")
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			app := newServerApp()
			require.Error(t, app.Err())
			assert.Contains(t, app.Err().Error(), tc.wantErr)
		})
	}
}

// TestServeMigratesAnEmptyDatabase starts the server on an empty database. The
// platform schema exists before the server starts, and the engine schema waits
// for the first /v1/engine request.
func TestServeMigratesAnEmptyDatabase(t *testing.T) {
	databaseURL := newEmptyTestDatabase(t)
	setServeTestEnv(t, databaseURL)
	ctx := context.Background()

	var handler http.Handler
	app := newServerApp(fx.Populate(&handler))
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(ctx))
	t.Cleanup(func() { require.NoError(t, app.Stop(context.Background())) })

	requirePlatformSchemaCurrent(t, databaseURL)
	pool, err := pgxpool.New(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	// Local single-user mode reads one selected project.
	projectQuery := "?project_id=" + defaultPlatformProjectID.String()
	assert.Equal(t, http.StatusOK, serveLoopbackRequest(handler, "/api/traces"+projectQuery).Code)
	assert.False(t, engineSchemaExists(t, pool), "serve must not create the engine schema before the engine is used")

	assert.Equal(t, http.StatusOK, serveLoopbackRequest(handler, "/v1/engine/health"+projectQuery).Code)
	assert.True(t, engineSchemaExists(t, pool), "the first /v1/engine request must create the engine schema")

	restart := newServerApp()
	require.NoError(t, restart.Err(), "a restart on a current database must start")
	require.NoError(t, restart.Start(ctx))
	require.NoError(t, restart.Stop(ctx))
}

// Two servers that start together on one empty database must leave one clean
// migration state. Engine retention makes start apply the engine migrations
// too, whose CREATE INDEX CONCURRENTLY steps deadlock a blocked lock waiter.
func TestServeConcurrentStartsMigrateOnce(t *testing.T) {
	databaseURL := newEmptyTestDatabase(t)
	setServeTestEnv(t, databaseURL)
	t.Setenv("ENGINE_PROJECTION_RETENTION_AFTER", "720h")

	const servers = 2
	errs := make(chan error, servers)
	for range servers {
		go func() { errs <- newServerApp().Err() }()
	}
	for range servers {
		require.NoError(t, <-errs)
	}

	requirePlatformSchemaCurrent(t, databaseURL)
	pool, err := pgxpool.New(context.Background(), databaseURL)
	require.NoError(t, err)
	defer pool.Close()
	var engineDirty bool
	require.NoError(t, pool.QueryRow(context.Background(),
		"SELECT dirty FROM engine_schema_migrations").Scan(&engineDirty))
	assert.False(t, engineDirty, "engine migration version is dirty")
}

// continua with no subcommand runs serve, and both stop with an error when a
// migration fails.
func TestServeStopsOnFailedMigration(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	_, err := db.pool.Exec(context.Background(), "UPDATE schema_migrations SET dirty = true")
	require.NoError(t, err)
	setServeTestEnv(t, db.databaseURL)

	for _, args := range [][]string{{}, {"serve"}} {
		t.Run(strings.Join(append([]string{"continua"}, args...), " "), func(t *testing.T) {
			cmd := newRootCmd()
			cmd.SetArgs(args)

			var err error
			fxLog := captureStderr(t, func() { err = cmd.Execute() })

			// main prints the returned error, so Fx must not print it too.
			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), "apply platform migrations: Dirty database version"), err.Error())
			assert.NotContains(t, fxLog, "Dirty database version")
		})
	}
}

// The recovery for a dirty version: after the operator checks the schema,
// migrate force clears the flag and serve can start again.
func TestMigrateForceClearsADirtyVersion(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	var version int
	require.NoError(t, db.pool.QueryRow(context.Background(),
		"UPDATE schema_migrations SET dirty = true RETURNING version").Scan(&version))
	t.Setenv("DATABASE_URL", db.databaseURL)

	cmd := newRootCmd()
	cmd.SetArgs([]string{"migrate", "force", strconv.Itoa(version)})
	require.NoError(t, cmd.Execute())

	requirePlatformSchemaCurrent(t, db.databaseURL)
}

// captureStderr returns what fn writes to os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	output := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		output <- string(b)
	}()

	stderr := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = stderr }()
	fn()
	require.NoError(t, w.Close())
	return <-output
}

// setServeTestEnv points serve at databaseURL on a free loopback port, with the
// engine API on and credential-free loopback access.
func setServeTestEnv(t *testing.T, databaseURL string) {
	t.Helper()
	t.Setenv("DATABASE_URL", databaseURL)
	t.Setenv("HOST", "127.0.0.1")
	t.Setenv("PORT", "0")
	t.Setenv("LOCAL_SINGLE_USER_MODE", "true")
	t.Setenv("ENGINE_PUBLIC_API_ENABLED", "true")
}

func serveLoopbackRequest(handler http.Handler, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, http.NoBody)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// requirePlatformSchemaCurrent fails unless every platform migration is applied
// and the version is clean.
func requirePlatformSchemaCurrent(t *testing.T, databaseURL string) {
	t.Helper()
	migrator, err := store.NewPlatformMigrator(databaseURL)
	require.NoError(t, err)
	defer closeMigrator(migrator)

	_, dirty, err := migrator.Version()
	require.NoError(t, err)
	require.False(t, dirty, "platform migration version is dirty")
	require.ErrorIs(t, migrator.Up(), migrate.ErrNoChange, "platform migrations are pending")
}

func engineSchemaExists(t *testing.T, pool *pgxpool.Pool) bool {
	t.Helper()
	var exists bool
	require.NoError(t, pool.QueryRow(context.Background(),
		"SELECT to_regnamespace('engine') IS NOT NULL").Scan(&exists))
	return exists
}

var defaultPlatformProjectID = uuid.MustParse("00000000-0000-0000-0000-000000000001")

type isolatedPlatformTestDatabase struct {
	pool        *pgxpool.Pool
	databaseURL string
}

func newIsolatedPlatformTestDatabase(t *testing.T) *isolatedPlatformTestDatabase {
	t.Helper()

	databaseURL := newEmptyTestDatabase(t)
	require.NoError(t, store.MigratePlatform(context.Background(), databaseURL))

	pool, err := pgxpool.New(context.Background(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	return &isolatedPlatformTestDatabase{
		pool:        pool,
		databaseURL: databaseURL,
	}
}

// newEmptyTestDatabase creates an empty database next to the test database and
// returns its URL. The database is dropped when the test ends.
func newEmptyTestDatabase(t *testing.T) string {
	t.Helper()

	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	baseDatabaseURL := os.Getenv("TEST_DATABASE_URL")
	if baseDatabaseURL == "" {
		baseDatabaseURL = testutil.DefaultTestDBURL
	}

	adminPool, err := pgxpool.New(ctx, baseDatabaseURL)
	if err != nil {
		t.Skipf("Skipping platform migration test: could not connect to admin database: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Skipf("Skipping platform migration test: could not ping admin database: %v", err)
	}

	databaseName := "continua_platform_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := adminPool.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s", quoteIdentifier(databaseName))); err != nil {
		adminPool.Close()
		t.Skipf("Skipping platform migration test: could not create isolated database: %v", err)
	}
	t.Cleanup(func() {
		if err := dropIsolatedDatabase(ctx, adminPool, databaseName); err != nil {
			t.Errorf("drop isolated database: %v", err)
		}
		adminPool.Close()
	})

	databaseURL, err := withDatabaseName(baseDatabaseURL, databaseName)
	require.NoError(t, err, "build isolated database URL")
	return databaseURL
}

func dropIsolatedDatabase(ctx context.Context, adminPool *pgxpool.Pool, databaseName string) error {
	if _, err := adminPool.Exec(ctx, `
		SELECT pg_terminate_backend(pid)
		FROM pg_stat_activity
		WHERE datname = $1
		  AND pid <> pg_backend_pid()
	`, databaseName); err != nil {
		return fmt.Errorf("terminate active connections: %w", err)
	}

	if _, err := adminPool.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s", quoteIdentifier(databaseName))); err != nil {
		return fmt.Errorf("drop database: %w", err)
	}
	return nil
}

func withDatabaseName(databaseURL, databaseName string) (string, error) {
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		return "", err
	}
	parsed.Path = "/" + databaseName
	return parsed.String(), nil
}

func quoteIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}
