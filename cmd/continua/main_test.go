package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestRunMigrationsDownRejectsTerminatedTracesWithIdentifiers(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	t.Setenv("DATABASE_URL", db.databaseURL)

	_, err := db.pool.Exec(context.Background(), `
		INSERT INTO projects (id, name)
		VALUES ($1, $2)
	`, defaultPlatformProjectID, "rollback guard test")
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
}

// 000026 drops the API key column and makes project names unique. Duplicate names
// from before stay: the oldest project keeps the name and each later one gets its
// id as a suffix (#438).
func TestMigration26DropsAPIKeysAndMakesProjectNamesUnique(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	t.Setenv("DATABASE_URL", db.databaseURL)
	ctx := context.Background()
	var version int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version))
	require.NoError(t, runMigrationsDown(version-25))

	oldest, newer, other := uuid.New(), uuid.New(), uuid.New()
	_, err := db.pool.Exec(ctx, `
		INSERT INTO projects (id, name, api_key_hash, created_at) VALUES
		    ($1, 'agent', 'hash-1', '2026-01-01Z'),
		    ($2, 'agent', 'hash-2', '2026-01-02Z'),
		    ($3, 'other', 'hash-3', '2026-01-03Z')
	`, oldest, newer, other)
	require.NoError(t, err)
	_, err = db.pool.Exec(ctx, `INSERT INTO traces (project_id, trace_id, status) VALUES ($1, 'kept', 'ok')`, newer)
	require.NoError(t, err)

	require.NoError(t, runMigrationsUp())

	names := make(map[uuid.UUID]string)
	rows, err := db.pool.Query(ctx, "SELECT id, name FROM projects")
	require.NoError(t, err)
	for rows.Next() {
		var id uuid.UUID
		var name string
		require.NoError(t, rows.Scan(&id, &name))
		names[id] = name
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[uuid.UUID]string{oldest: "agent", newer: "agent (" + newer.String() + ")", other: "other"}, names)
	var traces int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT COUNT(*) FROM traces WHERE project_id = $1", newer).Scan(&traces))
	assert.Equal(t, 1, traces, "the renamed project keeps its data")
	assert.False(t, projectsColumnExists(t, db.pool, "api_key_hash"))
	_, err = db.pool.Exec(ctx, "INSERT INTO projects (name) VALUES ('other')")
	require.ErrorContains(t, err, "idx_projects_name")

	require.NoError(t, runMigrationsDown(version-25))
	assert.True(t, projectsColumnExists(t, db.pool, "api_key_hash"))
	var missingHashes int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT COUNT(*) FROM projects WHERE api_key_hash IS NULL").Scan(&missingHashes))
	assert.Zero(t, missingHashes)
	_, err = db.pool.Exec(ctx, "INSERT INTO projects (name, api_key_hash) VALUES ('other', 'hash-4')")
	require.NoError(t, err, "the down migration drops the unique name index")
}

// 000027 drops the async payload table. A batch that an older server accepted with 202
// and has not ingested yet would be lost with it, so serve and migrate up refuse before
// they run any migration: the version stays 26 and clean, and the short error names the
// batch. A wrong `migrate force 27` does not get past the check. After the previous
// release ingests the batch, the migration applies (#442).
func TestMigration27RefusesWhileAnAcceptedBatchIsNotIngested(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	setServeTestEnv(t, db.databaseURL)
	ctx := context.Background()
	var version int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version))
	require.NoError(t, runMigrationsDown(version-26))

	projectID, batchID := uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := db.pool.Exec(ctx, sql, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO projects (id, name) VALUES ($1, 'async upgrade')`, projectID)
	exec(`INSERT INTO ingest_batches (id, project_id, batch_key, status) VALUES ($1, $2, 'not-ingested', 'queued')`,
		batchID, projectID)
	exec(`INSERT INTO ingest_batch_payloads (batch_id, payload_bytes, byte_size) VALUES ($1, '\x00', 1)`, batchID)
	execute := func(args ...string) error {
		t.Helper()
		cmd := newRootCmd()
		cmd.SetArgs(args)
		var err error
		captureStderr(t, func() { err = cmd.Execute() })
		return err
	}
	requireVersion := func(want int) {
		t.Helper()
		var got int
		var dirty bool
		require.NoError(t, db.pool.QueryRow(ctx, "SELECT version, dirty FROM schema_migrations").Scan(&got, &dirty))
		require.Equal(t, want, got)
		require.False(t, dirty, "version %d is dirty", got)
	}
	pending := "1 async ingest batch is accepted with 202 and not ingested yet: batch_id=" +
		batchID.String() + " batch_key=not-ingested."

	for _, args := range [][]string{{"migrate", "up"}, {"serve"}} {
		err := execute(args...)
		require.Error(t, err, args)
		assert.Contains(t, err.Error(), pending+" The database stays at version 26.")
		assert.Contains(t, err.Error(), "re-queue its River job first")
		assert.NotContains(t, err.Error(), "migrate force")
		requireVersion(26)
	}

	require.NoError(t, execute("migrate", "force", "27"))
	err := execute("serve")
	require.Error(t, err)
	assert.Contains(t, err.Error(), pending+" Run `continua migrate force 26`, then start the previous release")
	var payloads int
	require.NoError(t, db.pool.QueryRow(ctx,
		"SELECT COUNT(*) FROM ingest_batch_payloads WHERE batch_id = $1", batchID).Scan(&payloads))
	assert.Equal(t, 1, payloads, "the refused upgrade keeps the payload")

	require.NoError(t, execute("migrate", "force", "26"))
	// The previous release ingests the batch: it marks the batch completed and deletes
	// the payload.
	exec(`UPDATE ingest_batches SET status = 'completed' WHERE id = $1`, batchID)
	exec(`DELETE FROM ingest_batch_payloads WHERE batch_id = $1`, batchID)

	require.NoError(t, runMigrationsUp())
	requirePlatformSchemaCurrent(t, db.databaseURL)
}

// Migration 27 checks again in SQL, for a batch accepted after the Go check. That
// leaves version 27 dirty, and the next start gives the same short error, which now
// starts with `migrate force 26` (#442).
func TestMigration27SQLBackstopRefusesWithoutTheMigrationSQL(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	setServeTestEnv(t, db.databaseURL)
	ctx := context.Background()
	var version int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version))
	require.NoError(t, runMigrationsDown(version-26))

	projectID, batchID := uuid.New(), uuid.New()
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO projects (id, name) VALUES ($1, 'backstop')`, []any{projectID}},
		{`INSERT INTO ingest_batches (id, project_id, batch_key, status) VALUES ($1, $2, 'late', 'queued')`,
			[]any{batchID, projectID}},
		{`INSERT INTO ingest_batch_payloads (batch_id, payload_bytes, byte_size) VALUES ($1, '\x00', 1)`,
			[]any{batchID}},
	} {
		_, err := db.pool.Exec(ctx, stmt.sql, stmt.args...)
		require.NoError(t, err)
	}

	// Run migration 27 without the Go check, the way a batch that arrives after the
	// check meets it.
	migrator, err := pg.NewPlatformMigrator(db.databaseURL)
	require.NoError(t, err)
	err = migrator.Up()
	closeMigrator(migrator)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "batch_id="+batchID.String()+" batch_key=late")

	cmd := newRootCmd()
	cmd.SetArgs([]string{"serve"})
	captureStderr(t, func() { err = cmd.Execute() })
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "apply platform migrations: 1 async ingest batch is accepted"),
		err.Error())
	assert.Contains(t, err.Error(), "Run `continua migrate force 26`, then start the previous release")
	assert.NotContains(t, err.Error(), "DROP TABLE")
}

// A wrong `migrate force 27` on a version 26 database marks migration 27 applied but
// keeps the version 26 schema, which later migrations and the 27 down migration do not
// expect. Serve refuses until `force 26` lets migration 27 run, with or without pending
// batches (#442).
func TestMigration27RefusesAForcedVersionThatSkippedIt(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	setServeTestEnv(t, db.databaseURL)
	ctx := context.Background()
	var version int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version))
	require.NoError(t, runMigrationsDown(version-26))
	execute := func(args ...string) error {
		t.Helper()
		cmd := newRootCmd()
		cmd.SetArgs(args)
		var err error
		captureStderr(t, func() { err = cmd.Execute() })
		return err
	}

	require.NoError(t, execute("migrate", "force", "27"))
	for _, args := range [][]string{{"migrate", "up"}, {"serve"}} {
		err := execute(args...)
		require.Error(t, err, args)
		assert.Equal(t, "apply platform migrations: the database is marked as version 27, but migration 27 "+
			"did not complete: the async ingest tables are still there. Run `continua migrate force 26`, then start again",
			err.Error())
	}

	require.NoError(t, execute("migrate", "force", "26"))
	require.NoError(t, runMigrationsUp())
	requirePlatformSchemaCurrent(t, db.databaseURL)
}

// An older server can accept a batch while the upgrade runs. Its transaction is still
// open when the Go check and the SQL check read the payload table, so neither sees the
// batch. Migration 27 locks both tables first: it waits for that transaction, sees the
// committed batch, and refuses. AcceptAsync writes the batch row, then the payload, and
// the upgrade can start before or between the two writes; neither order deadlocks.
// Without the lock, DROP TABLE waited for the commit and then dropped the acknowledged
// payload (#442).
func TestMigration27WaitsForAnOpenAsyncAcceptBeforeItChecks(t *testing.T) {
	for _, payloadBeforeUpgrade := range []bool{true, false} {
		t.Run(fmt.Sprintf("payload written before the upgrade starts=%t", payloadBeforeUpgrade), func(t *testing.T) {
			db := newIsolatedPlatformTestDatabase(t)
			t.Setenv("DATABASE_URL", db.databaseURL)
			ctx := context.Background()
			var version int
			require.NoError(t, db.pool.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version))
			require.NoError(t, runMigrationsDown(version-26))

			projectID, batchID := uuid.New(), uuid.New()
			_, err := db.pool.Exec(ctx, `INSERT INTO projects (id, name) VALUES ($1, 'open accept')`, projectID)
			require.NoError(t, err)
			accept, err := db.pool.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = accept.Rollback(ctx) }()
			_, err = accept.Exec(ctx,
				`INSERT INTO ingest_batches (id, project_id, batch_key, status) VALUES ($1, $2, 'in-flight', 'queued')`,
				batchID, projectID)
			require.NoError(t, err)
			writePayload := func() {
				t.Helper()
				_, err := accept.Exec(ctx,
					`INSERT INTO ingest_batch_payloads (batch_id, payload_bytes, byte_size) VALUES ($1, '\x00', 1)`,
					batchID)
				require.NoError(t, err)
			}
			if payloadBeforeUpgrade {
				writePayload()
			}

			migrated := make(chan error, 1)
			go func() { migrated <- pg.MigratePlatform(ctx, db.databaseURL) }()
			require.Eventually(t, func() bool {
				var waiting bool
				require.NoError(t, db.pool.QueryRow(ctx, `
					SELECT EXISTS (
					    SELECT 1 FROM pg_locks
					    WHERE NOT granted
					      AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
					      AND relation IN ('ingest_batches'::regclass, 'ingest_batch_payloads'::regclass)
					)`).Scan(&waiting))
				return waiting
			}, 10*time.Second, 10*time.Millisecond, "migration 27 never waited for the open transaction")
			if !payloadBeforeUpgrade {
				writePayload()
			}
			require.NoError(t, accept.Commit(ctx))

			select {
			case err = <-migrated:
			case <-time.After(30 * time.Second):
				t.Fatal("migration did not finish after the accept committed")
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "batch_id="+batchID.String()+" batch_key=in-flight")
			var payloads int
			require.NoError(t, db.pool.QueryRow(ctx,
				"SELECT COUNT(*) FROM ingest_batch_payloads WHERE batch_id = $1", batchID).Scan(&payloads))
			assert.Equal(t, 1, payloads, "the refused migration keeps the acknowledged payload")
		})
	}
}

// The self-hosting guide re-queues the batches that an older server stopped retrying
// (#310), so the previous release can ingest them before the upgrade. Its SQL revives a
// job that ran out of attempts, adds a job for a batch whose job River deleted, and
// leaves a batch with a live job or a failed batch alone. A second run adds nothing.
func TestMigration27GuideRequeuesStalledAsyncBatches(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	t.Setenv("DATABASE_URL", db.databaseURL)
	ctx := context.Background()
	var version int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version))
	require.NoError(t, runMigrationsDown(version-26))

	projectID := uuid.New()
	_, err := db.pool.Exec(ctx, `INSERT INTO projects (id, name) VALUES ($1, 'requeue')`, projectID)
	require.NoError(t, err)
	batch := func(key, status string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		_, err := db.pool.Exec(ctx,
			`INSERT INTO ingest_batches (id, project_id, batch_key, status) VALUES ($1, $2, $3, $4)`,
			id, projectID, key, status)
		require.NoError(t, err)
		_, err = db.pool.Exec(ctx,
			`INSERT INTO ingest_batch_payloads (batch_id, payload_bytes, byte_size) VALUES ($1, '\x00', 1)`, id)
		require.NoError(t, err)
		return id
	}
	job := func(batchID uuid.UUID, state string) {
		t.Helper()
		_, err := db.pool.Exec(ctx, `
			INSERT INTO river_job (kind, args, queue, attempt, max_attempts, state, finalized_at)
			VALUES ('ingest_batch', jsonb_build_object('batch_id', $1::uuid), 'ingest', 25, 25, $2::river_job_state,
			        CASE WHEN $2 IN ('discarded', 'cancelled', 'completed') THEN now() END)`,
			batchID, state)
		require.NoError(t, err)
	}
	discarded := batch("discarded", "queued")
	job(discarded, "discarded")
	deleted := batch("deleted", "queued")
	live := batch("live", "processing")
	job(live, "retryable")
	failed := batch("failed", "failed")

	for range 2 {
		_, err := db.pool.Exec(ctx, guideRequeueSQL(t))
		require.NoError(t, err)
	}

	jobs := func(batchID uuid.UUID) []string {
		return queryStrings(t, db.pool, `
			SELECT format('%s queue=%s attempt=%s max_attempts=%s', state, queue, attempt, max_attempts)
			FROM river_job WHERE kind = 'ingest_batch' AND args->>'batch_id' = $1 ORDER BY id`,
			batchID.String())
	}
	assert.Equal(t, []string{"available queue=ingest attempt=25 max_attempts=50"}, jobs(discarded))
	assert.Equal(t, []string{"available queue=ingest attempt=0 max_attempts=25"}, jobs(deleted))
	assert.Equal(t, []string{"retryable queue=ingest attempt=25 max_attempts=25"}, jobs(live))
	assert.Empty(t, jobs(failed))
}

// guideRequeueSQL returns the SQL block of the self-hosting guide's section on an
// upgrade with async batches still pending.
func guideRequeueSQL(t *testing.T) string {
	t.Helper()
	guide, err := os.ReadFile("../../docs-site/guides/self-hosting.mdx")
	require.NoError(t, err)
	_, section, found := strings.Cut(string(guide), "### Upgrade with async batches still pending")
	require.True(t, found, "the guide has no upgrade section")
	_, block, found := strings.Cut(section, "```sql\n")
	require.True(t, found, "the upgrade section has no SQL block")
	sql, _, found := strings.Cut(block, "```")
	require.True(t, found, "the SQL block does not end")
	return sql
}

// After 000027, ingest_batches holds only the keys of committed batches. A failed async
// batch stored nothing, so the migration frees its key and a resend is ingested, the
// same as after a 400 (#379). The async River jobs go, and other jobs stay.
func TestMigration27KeepsCommittedBatchKeysAndFreesFailedOnes(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	t.Setenv("DATABASE_URL", db.databaseURL)
	ctx := context.Background()
	var version int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version))
	require.NoError(t, runMigrationsDown(version-26))

	projectID, committedID, failedID := uuid.New(), uuid.New(), uuid.New()
	seed := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO projects (id, name) VALUES ($1, 'sync upgrade')`, []any{projectID}},
		{`INSERT INTO ingest_batches (id, project_id, batch_key, status)
		  VALUES ($1, $3, 'committed', 'completed'), ($2, $3, 'failed', 'failed')`,
			[]any{committedID, failedID, projectID}},
		{`INSERT INTO ingest_batch_payloads (batch_id, payload_bytes, byte_size) VALUES ($1, '\x00', 1)`,
			[]any{failedID}},
		{`INSERT INTO river_job (args, kind, max_attempts, queue) VALUES
		    ('{}', 'ingest_batch', 25, 'ingest'),
		    ('{}', 'ingest_payload_cleanup', 25, 'maintenance'),
		    ('{}', 'engine_retention_maintenance', 25, 'maintenance')`, nil},
	}
	for _, stmt := range seed {
		_, err := db.pool.Exec(ctx, stmt.sql, stmt.args...)
		require.NoError(t, err)
	}

	// 000028 drops the River tables, so check the jobs at version 27.
	require.NoError(t, withPlatformMigrator(func(m *migrate.Migrate) error { return m.Migrate(27) }))
	assert.Equal(t, []string{"engine_retention_maintenance"}, queryStrings(t, db.pool,
		"SELECT kind FROM river_job WHERE kind IN ('ingest_batch', 'ingest_payload_cleanup', 'engine_retention_maintenance')"))
	require.NoError(t, runMigrationsUp())

	assert.Equal(t, []string{"committed"}, queryStrings(t, db.pool,
		"SELECT batch_key FROM ingest_batches WHERE project_id = $1", projectID))
	assert.Equal(t, []string{""}, queryStrings(t, db.pool,
		"SELECT COALESCE(to_regclass('ingest_batch_payloads')::text, '')"))

	platformStore := pg.New(db.pool)
	service := ingest.NewService(platformStore, ingest.NewProcessor(platformStore))
	resent, err := service.Ingest(ctx, projectID,
		&ingest.IngestRequest{BatchKey: "committed", Traces: []ingest.TraceInput{{TraceID: "resent"}}})
	require.NoError(t, err)
	assert.Equal(t, &ingest.IngestResponse{Status: "duplicate", BatchKey: "committed", BatchID: committedID}, resent)
	retried, err := service.Ingest(ctx, projectID,
		&ingest.IngestRequest{BatchKey: "failed", Traces: []ingest.TraceInput{{TraceID: "retried"}}})
	require.NoError(t, err)
	assert.Equal(t, "ok", retried.Status)

	require.NoError(t, runMigrationsDown(version-26))
	assert.Equal(t, []string{"completed", "completed"}, queryStrings(t, db.pool,
		"SELECT status FROM ingest_batches WHERE project_id = $1", projectID))
	require.NoError(t, runMigrationsUp())
}

// 000028 drops the River tables, function and type (#443). A fresh migrate has none
// of them, an upgrade from 27 with a queued job drops them, and the down migration
// brings them back as 000003 created them.
func TestMigration28DropsRiverTables(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	t.Setenv("DATABASE_URL", db.databaseURL)
	ctx := context.Background()
	riverObjects := func() []string {
		t.Helper()
		return queryStrings(t, db.pool, `
			SELECT name FROM (
			    SELECT relname::text AS name FROM pg_class
			    WHERE relkind = 'r' AND relnamespace = current_schema()::regnamespace
			    UNION ALL
			    SELECT proname::text FROM pg_proc WHERE pronamespace = current_schema()::regnamespace
			    UNION ALL
			    SELECT typname::text FROM pg_type WHERE typtype = 'e' AND typnamespace = current_schema()::regnamespace
			) AS objects
			WHERE name LIKE 'river%'
			ORDER BY name`)
	}
	assert.Empty(t, riverObjects(), "a fresh migrate creates no River objects")

	var version int
	require.NoError(t, db.pool.QueryRow(ctx, "SELECT version FROM schema_migrations").Scan(&version))
	require.NoError(t, runMigrationsDown(version-27))
	assert.Equal(t, []string{
		"river_client", "river_client_queue", "river_job", "river_job_state", "river_job_state_in_bitmask",
		"river_leader", "river_migration", "river_queue",
	}, riverObjects())
	_, err := db.pool.Exec(ctx, `INSERT INTO river_job (args, kind, max_attempts, queue)
		VALUES ('{}', 'engine_retention_maintenance', 25, 'maintenance')`)
	require.NoError(t, err)

	require.NoError(t, runMigrationsUp())
	assert.Empty(t, riverObjects())
	requirePlatformSchemaCurrent(t, db.databaseURL)
}

// queryStrings returns the first column of every row that sql selects.
func queryStrings(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), sql, args...)
	require.NoError(t, err)
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return values
}

func projectsColumnExists(t *testing.T, pool *pgxpool.Pool, column string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, pool.QueryRow(context.Background(), `
		SELECT EXISTS (
		    SELECT 1 FROM information_schema.columns
		    WHERE table_schema = current_schema() AND table_name = 'projects' AND column_name = $1
		)
	`, column).Scan(&exists))
	return exists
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
		{
			name:    "non-loopback bind without a token",
			env:     map[string]string{"HOST": "0.0.0.0"},
			wantErr: "HOST=0.0.0.0 is not a loopback address: set CONTINUA_AUTH_TOKEN",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://continua:continua@localhost:5432/continua?sslmode=disable")
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			app := newServerApp(serveOptions{out: io.Discard})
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
	app := newServerApp(serveOptions{out: io.Discard}, fx.Populate(&handler))
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(ctx))
	t.Cleanup(func() { require.NoError(t, app.Stop(context.Background())) })

	requirePlatformSchemaCurrent(t, databaseURL)
	pool, err := pgxpool.New(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	var defaultProjects int
	require.NoError(t, pool.QueryRow(ctx, "SELECT COUNT(*) FROM projects WHERE name = 'default'").Scan(&defaultProjects))
	assert.Equal(t, 1, defaultProjects, "the first start must create the default project")

	assert.Equal(t, http.StatusOK, serveLoopbackRequest(handler, "/api/traces", "").Code)
	assert.False(t, engineSchemaExists(t, pool), "serve must not create the engine schema before the engine is used")

	// The web shell polls the engine health on every page load, so the poll must
	// not count as engine use.
	rec := serveLoopbackRequest(handler, "/v1/engine/health", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, engineHealthCounts{}, decodeEngineHealthCounts(t, rec), "no engine schema means nothing is running")
	assert.False(t, engineSchemaExists(t, pool), "the engine health poll must not create the engine schema")
	var migrationsTable bool
	require.NoError(t, pool.QueryRow(ctx,
		"SELECT to_regclass('public.engine_schema_migrations') IS NOT NULL").Scan(&migrationsTable))
	assert.False(t, migrationsTable, "the engine health poll must not run the engine migrations")

	rec = serveLoopbackRequest(handler, "/v1/engine/definitions", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, engineSchemaExists(t, pool), "the first other /v1/engine request must create the engine schema")

	var projectID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, "SELECT id FROM projects WHERE name = 'default'").Scan(&projectID))
	_, err = pool.Exec(ctx, `
		WITH instance AS (
			INSERT INTO engine.instances (id, project_id, instance_key, definition_name)
			VALUES (gen_random_uuid(), $1, 'health-after-schema', 'health-test')
			RETURNING id
		), run AS (
			SELECT gen_random_uuid() AS id
		)
		INSERT INTO engine.runs (
			id, project_id, instance_id, run_number, definition_version, status, ready_at, root_run_id, child_depth
		)
		SELECT run.id, $1, instance.id, 1, 'v1', 'queued', NOW() - INTERVAL '1 minute', run.id, 0
		FROM instance, run
	`, projectID)
	require.NoError(t, err)
	rec = serveLoopbackRequest(handler, "/v1/engine/health", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, engineHealthCounts{RunsReady: 1}, decodeEngineHealthCounts(t, rec),
		"once the schema exists the health poll must report the engine data")

	var restartHandler http.Handler
	restart := newServerApp(serveOptions{out: io.Discard}, fx.Populate(&restartHandler))
	require.NoError(t, restart.Err(), "a restart on a current database must start")
	require.NoError(t, restart.Start(ctx))
	rec = serveLoopbackRequest(restartHandler, "/v1/engine/health", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, engineHealthCounts{RunsReady: 1}, decodeEngineHealthCounts(t, rec),
		"a server must report the engine data of a schema that an earlier process created")
	require.NoError(t, restart.Stop(ctx))
	require.NoError(t, pool.QueryRow(ctx, "SELECT COUNT(*) FROM projects WHERE name = 'default'").Scan(&defaultProjects))
	assert.Equal(t, 1, defaultProjects, "a restart must keep the one default project")
}

// serve answers OTLP and the engine API with no setting and no preview header
// (#336). Until the first /v1/engine request it runs no engine goroutine and
// sends no engine query.
func TestServeRunsNoEngineWorkBeforeTheFirstEngineRequest(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	setServeTestEnv(t, db.databaseURL)
	ctx := context.Background()

	queries := &queryRecorder{}
	var handler http.Handler
	app := newServerApp(serveOptions{out: io.Discard},
		fx.Decorate(func(lc fx.Lifecycle, pool *pgxpool.Pool) (*pgxpool.Pool, error) {
			cfg := pool.Config()
			cfg.ConnConfig.Tracer = queries
			traced, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				return nil, err
			}
			lc.Append(fx.StopHook(traced.Close))
			return traced, nil
		}),
		fx.Populate(&handler),
	)
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(ctx))
	t.Cleanup(func() { require.NoError(t, app.Stop(context.Background())) })

	serve := func(method, target, contentType, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Host = "127.0.0.1"
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	otlpExport := `{"resourceSpans":[{"scopeSpans":[{"spans":[{
		"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b174","name":"root",
		"startTimeUnixNano":"1700000000000000000","endTimeUnixNano":"1700000001000000000"}]}]}]}`
	rec := serve(http.MethodPost, "/v1/traces", "application/json", otlpExport)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = serve(http.MethodGet, "/api/traces", "", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"total":1`, "the OTLP export must be stored")

	assert.Empty(t, queries.engineQueries(), "serve must send no engine query before the first /v1/engine request")
	assert.Empty(t, engineGoroutines(), "serve must start no engine goroutine")

	rec = serve(http.MethodGet, "/v1/engine/health", "", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = serve(http.MethodPost, "/v1/engine/projections/backfill", "application/json", `{}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotEmpty(t, queries.engineQueries(), "the recorder must see the engine queries of /v1/engine requests")
}

// queryRecorder is a pgx tracer that keeps the SQL of every query.
type queryRecorder struct {
	mu  sync.Mutex
	sql []string
}

func (r *queryRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sql = append(r.sql, data.SQL)
	return ctx
}

func (*queryRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// engineQueries returns the recorded queries that read or write the engine schema.
func (r *queryRecorder) engineQueries() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var engine []string
	for _, sql := range r.sql {
		if strings.Contains(sql, "engine.") {
			engine = append(engine, sql)
		}
	}
	return engine
}

// engineGoroutines returns the stacks of the goroutines that run engine code.
func engineGoroutines() []string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	var stacks []string
	for _, stack := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(stack, "github.com/continua-ai/continua/engine/") ||
			strings.Contains(stack, "github.com/continua-ai/continua/internal/engine/") ||
			strings.Contains(stack, "github.com/continua-ai/continua/internal/enginecontrol") {
			stacks = append(stacks, stack)
		}
	}
	return stacks
}

// With CONTINUA_AUTH_TOKEN set, serve may bind a non-loopback address, and every
// request but the health probe needs the token (#282).
func TestServeWithTokenRequiresBearer(t *testing.T) {
	db := newIsolatedPlatformTestDatabase(t)
	setServeTestEnv(t, db.databaseURL)
	t.Setenv("HOST", "0.0.0.0")
	t.Setenv("CONTINUA_AUTH_TOKEN", "serve-token")

	var handler http.Handler
	app := newServerApp(serveOptions{out: io.Discard}, fx.Populate(&handler))
	require.NoError(t, app.Err())

	assert.Equal(t, http.StatusOK, serveLoopbackRequest(handler, "/api/health", "").Code)
	assert.Equal(t, http.StatusUnauthorized, serveLoopbackRequest(handler, "/api/traces", "").Code)
	assert.Equal(t, http.StatusUnauthorized, serveLoopbackRequest(handler, "/api/traces", "wrong-token").Code)
	assert.Equal(t, http.StatusOK, serveLoopbackRequest(handler, "/api/traces", "serve-token").Code)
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
		go func() { errs <- newServerApp(serveOptions{out: io.Discard}).Err() }()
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

func TestServerURL(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		host string
		port string
		want string
	}{
		{host: "0.0.0.0", port: "8080", want: "http://localhost:8080"},
		{host: "::", port: "8080", want: "http://localhost:8080"},
		{host: "[::]", port: "8080", want: "http://localhost:8080"},
		{host: "127.0.0.1", port: "8080", want: "http://127.0.0.1:8080"},
		{host: "::1", port: "9000", want: "http://[::1]:9000"},
		{host: "[::1]", port: "9000", want: "http://[::1]:9000"},
		{host: "192.168.1.5", port: "80", want: "http://192.168.1.5:80"},
		{host: "nonexistent.invalid", port: "8080", want: "http://nonexistent.invalid:8080"},
	}

	for _, tc := range testCases {
		t.Run(tc.host, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, serverURL(tc.host, tc.port))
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

// setServeTestEnv points serve at databaseURL on a free loopback port.
func setServeTestEnv(t *testing.T, databaseURL string) {
	t.Helper()
	t.Setenv("DATABASE_URL", databaseURL)
	t.Setenv("HOST", "127.0.0.1")
	t.Setenv("PORT", "0")
	t.Setenv("CONTINUA_AUTH_TOKEN", "")
}

// serveLoopbackRequest sends a GET to target with Host 127.0.0.1, and with the
// bearer token when token is not empty.
func serveLoopbackRequest(handler http.Handler, target, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, http.NoBody)
	req.Host = "127.0.0.1"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// requirePlatformSchemaCurrent fails unless every platform migration is applied
// and the version is clean.
func requirePlatformSchemaCurrent(t *testing.T, databaseURL string) {
	t.Helper()
	migrator, err := pg.NewPlatformMigrator(databaseURL)
	require.NoError(t, err)
	defer closeMigrator(migrator)

	_, dirty, err := migrator.Version()
	require.NoError(t, err)
	require.False(t, dirty, "platform migration version is dirty")
	require.ErrorIs(t, migrator.Up(), migrate.ErrNoChange, "platform migrations are pending")
}

// engineHealthCounts is the part of an engine health response that the serve
// tests check.
type engineHealthCounts struct {
	RunsReady int64
	Workers   int
}

func decodeEngineHealthCounts(t *testing.T, rec *httptest.ResponseRecorder) engineHealthCounts {
	t.Helper()
	var body struct {
		Queues struct {
			RunsReady int64 `json:"runs_ready"`
		} `json:"queues"`
		Workers []json.RawMessage `json:"workers"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.NotNil(t, body.Workers, "workers must be a list")
	return engineHealthCounts{RunsReady: body.Queues.RunsReady, Workers: len(body.Workers)}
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
	require.NoError(t, pg.MigratePlatform(context.Background(), databaseURL))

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

	ctx := context.Background()
	baseDatabaseURL := testutil.DatabaseURL(t)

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
		  AND backend_type = 'client backend'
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
