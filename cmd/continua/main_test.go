package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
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

// Rollup jobs still queued at upgrade have no worker after 000025, so that migration
// recomputes the totals of every trace whose stored totals are stale (#441, #309). It
// also clears token counts outside 0..1e12 (#503), so later rollups of the trace work.
func TestMigrations24And25RepairTraceTotalsLeftToTheRollupWorker(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	t.Setenv("DATABASE_URL", db.databaseURL)
	ctx := context.Background()

	var version int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version))
	require.NoError(t, runMigrationsDown(version-23))

	traceID := uuid.New()
	seed := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO projects (id, name, api_key_hash) VALUES ($1, 'rollup repair', 'test-api-key-hash')`,
			[]any{defaultPlatformProjectID}},
		{`INSERT INTO traces (id, project_id, trace_id, status, start_time, end_time, total_spans)
		  VALUES ($1, $2, 'stale', 'failed', '2026-01-01 00:00:00Z', '2026-01-01 00:00:03Z', 1)`,
			[]any{traceID, defaultPlatformProjectID}},
		{`INSERT INTO spans (trace_id, project_id, span_id, name, start_time, prompt_tokens, completion_tokens, total_cost)
		  VALUES ($1, $2, 'a', 'llm', NOW(), 10, 5, 600000), ($1, $2, 'b', 'llm', NOW(), 20, 10, 600000)`,
			[]any{traceID, defaultPlatformProjectID}},
		{`INSERT INTO spans (trace_id, project_id, span_id, name, start_time, prompt_tokens, completion_tokens, total_tokens)
		  VALUES ($1, $2, 'bad', 'llm', NOW(), 9223372036854775807, -5, 1000000000001)`,
			[]any{traceID, defaultPlatformProjectID}},
		{`INSERT INTO river_job (args, kind, max_attempts, queue)
		  VALUES (jsonb_build_object('trace_id', $1::uuid), 'trace_rollup', 25, 'rollup')`,
			[]any{traceID}},
	}
	for _, stmt := range seed {
		_, err := db.pool.Exec(ctx, stmt.sql, stmt.args...)
		require.NoError(t, err)
	}

	require.NoError(t, runMigrationsUp())

	readTotals := func() []any {
		var spans, errorCount int32
		var tokensIn, tokensOut, durationMs int64
		var cost string
		require.NoError(t, db.pool.QueryRow(ctx, `
			SELECT total_spans, error_count, total_tokens_in, total_tokens_out, total_cost::text, duration_ms
			FROM traces WHERE id = $1
		`, traceID).Scan(&spans, &errorCount, &tokensIn, &tokensOut, &cost, &durationMs))
		return []any{spans, errorCount, tokensIn, tokensOut, cost, durationMs}
	}
	want := []any{int32(3), int32(1), int64(30), int64(15), "1200000.000000", int64(3000)}
	assert.Equal(t, want, readTotals(),
		"a cost sum past NUMERIC(12,6) fits, a failed trace counts an error, and bad token counts add nothing")

	var promptTokens, completionTokens, totalTokens *int64
	require.NoError(t, db.pool.QueryRow(ctx,
		"SELECT prompt_tokens, completion_tokens, total_tokens FROM spans WHERE trace_id = $1 AND span_id = 'bad'",
		traceID).Scan(&promptTokens, &completionTokens, &totalTokens))
	assert.Equal(t, []*int64{nil, nil, nil}, []*int64{promptTokens, completionTokens, totalTokens})

	require.NoError(t, platform.New(db.pool).RollupTrace(ctx, traceID), "the next ingest can roll up the trace")
	assert.Equal(t, want, readTotals())

	var jobs int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT COUNT(*) FROM river_job WHERE kind = 'trace_rollup'").Scan(&jobs))
	assert.Zero(t, jobs)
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

func TestServerURL(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		addr string
		want string
	}{
		{addr: "0.0.0.0:8080", want: "http://localhost:8080"},
		{addr: "[::]:8080", want: "http://localhost:8080"},
		{addr: "127.0.0.1:8080", want: "http://127.0.0.1:8080"},
		{addr: "[::1]:9000", want: "http://[::1]:9000"},
		{addr: "192.168.1.5:80", want: "http://192.168.1.5:80"},
	}

	for _, tc := range testCases {
		t.Run(tc.addr, func(t *testing.T) {
			t.Parallel()
			addr, err := net.ResolveTCPAddr("tcp", tc.addr)
			require.NoError(t, err)
			assert.Equal(t, tc.want, serverURL(addr))
		})
	}
}

var defaultPlatformProjectID = uuid.MustParse("00000000-0000-0000-0000-000000000001")

type isolatedPlatformTestDatabase struct {
	pool        *pgxpool.Pool
	databaseURL string
}

func newIsolatedPlatformTestDatabase(t *testing.T) *isolatedPlatformTestDatabase {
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

	databaseURL, err := withDatabaseName(baseDatabaseURL, databaseName)
	if err != nil {
		adminPool.Close()
		t.Fatalf("build isolated database URL: %v", err)
	}

	migrator, err := newMigrator(databaseURL)
	if err != nil {
		_ = dropIsolatedDatabase(ctx, adminPool, databaseName)
		adminPool.Close()
		t.Fatalf("create migrator: %v", err)
	}
	if err := migrator.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		closeMigrator(migrator)
		_ = dropIsolatedDatabase(ctx, adminPool, databaseName)
		adminPool.Close()
		t.Fatalf("apply migrations: %v", err)
	}
	closeMigrator(migrator)

	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		_ = dropIsolatedDatabase(ctx, adminPool, databaseName)
		adminPool.Close()
		t.Fatalf("connect isolated database: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		_ = dropIsolatedDatabase(ctx, adminPool, databaseName)
		adminPool.Close()
		t.Fatalf("ping isolated database: %v", err)
	}

	t.Cleanup(func() {
		pool.Close()
		if err := dropIsolatedDatabase(ctx, adminPool, databaseName); err != nil {
			t.Fatalf("drop isolated database: %v", err)
		}
		adminPool.Close()
	})

	return &isolatedPlatformTestDatabase{
		pool:        pool,
		databaseURL: databaseURL,
	}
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
