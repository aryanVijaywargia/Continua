package maintenance

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platformdb "github.com/continua-ai/continua/db/gen/go/platform"
	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	publichistory "github.com/continua-ai/continua/engine/pkg/history"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestRetention_Stage1OnlyPurgesProjectionDetail(t *testing.T) {
	fixture := newRetentionFixture(t)
	completedAt := retentionFixtureCompletedAt()

	record := fixture.seedCompletedRun(t, completedAt, "up_to_date")
	retention := newRetention(fixture.store, enginecontrol.NewService(fixture.store), 24*time.Hour, 0)

	require.NoError(t, retention.run(fixture.ctx))

	assertTraceProjectionState(t, fixture, record.trace.ID, "summary_only")
	assertSpanCounts(t, fixture, record.trace.ID, 1, 0)
	assertHistoryCount(t, fixture, record.run.ID, 1)
}

func TestRetention_BothStagesPromoteToJournalExpiredAndSkipExistingJournalExpired(t *testing.T) {
	fixture := newRetentionFixture(t)
	completedAt := retentionFixtureCompletedAt()

	promoted := fixture.seedCompletedRun(t, completedAt, "up_to_date")
	skipped := fixture.seedCompletedRun(t, completedAt.Add(-time.Minute), "journal_expired")
	retention := newRetention(fixture.store, enginecontrol.NewService(fixture.store), 24*time.Hour, 48*time.Hour)

	require.NoError(t, retention.run(fixture.ctx))

	assertTraceProjectionState(t, fixture, promoted.trace.ID, "journal_expired")
	assertSpanCounts(t, fixture, promoted.trace.ID, 1, 0)
	assertHistoryCount(t, fixture, promoted.run.ID, 0)

	assertTraceProjectionState(t, fixture, skipped.trace.ID, "journal_expired")
	assertSpanCounts(t, fixture, skipped.trace.ID, 2, 1)
	assertHistoryCount(t, fixture, skipped.run.ID, 1)
}

func TestRetention_AdvisoryLockStaysBoundToHeldConnection(t *testing.T) {
	fixture := newRetentionFixture(t)
	retention := newRetention(fixture.store, enginecontrol.NewService(fixture.store), 24*time.Hour, 0)

	lockConn, err := fixture.store.Pool().Acquire(fixture.ctx)
	require.NoError(t, err)
	defer lockConn.Release()

	locked, err := retention.tryAdvisoryLock(fixture.ctx, lockConn)
	require.NoError(t, err)
	require.True(t, locked)

	var secondSessionLocked bool
	err = fixture.store.Pool().QueryRow(fixture.ctx, "SELECT pg_try_advisory_lock($1)", retentionAdvisoryLockKey).Scan(&secondSessionLocked)
	require.NoError(t, err)
	assert.False(t, secondSessionLocked)

	retention.unlockAdvisoryLock(fixture.ctx, lockConn)

	err = fixture.store.Pool().QueryRow(fixture.ctx, "SELECT pg_try_advisory_lock($1)", retentionAdvisoryLockKey).Scan(&secondSessionLocked)
	require.NoError(t, err)
	assert.True(t, secondSessionLocked)

	var unlocked bool
	err = fixture.store.Pool().QueryRow(fixture.ctx, "SELECT pg_advisory_unlock($1)", retentionAdvisoryLockKey).Scan(&unlocked)
	require.NoError(t, err)
	assert.True(t, unlocked)
}

func TestRetention_RestartAfterProjectionPurgePromotesToJournalExpiredOnce(t *testing.T) {
	fixture := newRetentionFixture(t)
	completedAt := retentionFixtureCompletedAt()
	record := fixture.seedCompletedRun(t, completedAt, "up_to_date")

	control := enginecontrol.NewService(fixture.store)
	_, err := control.PurgeRun(
		fixture.ctx,
		record.run.ProjectID,
		record.run.ID,
		enginecontrol.PurgeModeProjectionOnly,
	)
	require.NoError(t, err)

	assertTraceProjectionState(t, fixture, record.trace.ID, "summary_only")
	assertSpanCounts(t, fixture, record.trace.ID, 1, 0)
	assertHistoryCount(t, fixture, record.run.ID, 1)

	retention := newRetention(fixture.store, control, 24*time.Hour, 48*time.Hour)

	require.NoError(t, retention.run(fixture.ctx))

	assertTraceProjectionState(t, fixture, record.trace.ID, "journal_expired")
	assertSpanCounts(t, fixture, record.trace.ID, 1, 0)
	assertHistoryCount(t, fixture, record.run.ID, 0)

	require.NoError(t, retention.run(fixture.ctx))

	assertTraceProjectionState(t, fixture, record.trace.ID, "journal_expired")
	assertSpanCounts(t, fixture, record.trace.ID, 1, 0)
	assertHistoryCount(t, fixture, record.run.ID, 0)
}

// One run purges every run that the windows cover, a batch at a time.
func TestRetention_PurgesEveryCandidateInBatches(t *testing.T) {
	fixture := newRetentionFixture(t)
	completedAt := retentionFixtureCompletedAt()
	records := fixture.seedCompletedRuns(t, completedAt, 3)

	retention := newRetention(fixture.store, enginecontrol.NewService(fixture.store), 24*time.Hour, 48*time.Hour)
	retention.batchSize = 2
	require.NoError(t, retention.run(fixture.ctx))

	for _, record := range records {
		assert.Equal(t, "journal_expired spans=1 events=0 history=0", retentionEndState(t, fixture, record))
	}
}

// A run that stops after its first purge commits keeps that purge, and the next
// run finishes the work: the runs end the same as the runs of one full run.
func TestRetention_RunStoppedMidwayThenRerunMatchesAFullRun(t *testing.T) {
	fixture := newRetentionFixture(t)
	completedAt := retentionFixtureCompletedAt()
	control := enginecontrol.NewService(fixture.store)

	full := fixture.seedCompletedRuns(t, completedAt, 3)
	require.NoError(t, newRetention(fixture.store, control, 24*time.Hour, 48*time.Hour).run(fixture.ctx))

	stopped := fixture.seedCompletedRuns(t, completedAt.Add(-time.Hour), 3)
	ctx, cancel := context.WithCancel(fixture.ctx)
	defer cancel()
	poolConfig := fixture.store.Pool().Config()
	poolConfig.ConnConfig.Tracer = &cancelAfterFirstCommit{cancel: cancel}
	tracedPool, err := pgxpool.NewWithConfig(fixture.ctx, poolConfig)
	require.NoError(t, err)
	defer tracedPool.Close()
	tracedStore := store.New(tracedPool)
	err = newRetention(tracedStore, enginecontrol.NewService(tracedStore), 24*time.Hour, 48*time.Hour).run(ctx)
	require.ErrorIs(t, err, context.Canceled)

	states := make([]string, len(stopped))
	for i, record := range stopped {
		states[i] = retentionEndState(t, fixture, record)
	}
	assert.Equal(t, []string{
		"summary_only spans=1 events=0 history=1",
		"up_to_date spans=2 events=1 history=1",
		"up_to_date spans=2 events=1 history=1",
	}, states, "the stopped run keeps its first purge and makes no other")

	require.NoError(t, newRetention(fixture.store, control, 24*time.Hour, 48*time.Hour).run(fixture.ctx))
	for i := range stopped {
		assert.Equal(t, retentionEndState(t, fixture, full[i]), retentionEndState(t, fixture, stopped[i]))
	}
}

// cancelAfterFirstCommit is a pgx tracer that cancels a context once the first
// transaction commits.
type cancelAfterFirstCommit struct {
	cancel context.CancelFunc
}

func (*cancelAfterFirstCommit) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (c *cancelAfterFirstCommit) TraceQueryEnd(_ context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if data.Err == nil && data.CommandTag.String() == "COMMIT" {
		c.cancel()
	}
}

type retentionFixture struct {
	ctx       context.Context
	store     *store.Store
	engine    *enginedb.Queries
	projectID uuid.UUID
}

type retentionRecord struct {
	trace platformdb.Trace
	run   enginedb.EngineRun
}

func newRetentionFixture(t *testing.T) *retentionFixture {
	t.Helper()

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	cleanupRetentionFixtureData(ctx, t, s)

	return &retentionFixture{
		ctx:       ctx,
		store:     s,
		engine:    enginedb.New(pool),
		projectID: testutil.CreateTestProject(t, ctx, s.Queries()),
	}
}

func retentionFixtureCompletedAt() time.Time {
	return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Round(time.Microsecond)
}

func cleanupRetentionFixtureData(ctx context.Context, t *testing.T, s *store.Store) {
	t.Helper()

	_, err := s.Pool().Exec(ctx, `
		DELETE FROM traces
		WHERE engine_instance_key LIKE 'retention-instance-%'
	`)
	require.NoError(t, err)
}

// seedCompletedRuns seeds count up_to_date runs that completed a minute apart,
// oldest first.
func (f *retentionFixture) seedCompletedRuns(t *testing.T, completedAt time.Time, count int) []retentionRecord {
	t.Helper()

	records := make([]retentionRecord, count)
	for i := range records {
		records[i] = f.seedCompletedRun(t, completedAt.Add(time.Duration(i)*time.Minute), "up_to_date")
	}
	return records
}

func (f *retentionFixture) seedCompletedRun(
	t *testing.T,
	completedAt time.Time,
	projectionState string,
) retentionRecord {
	t.Helper()

	instanceKey := "retention-instance-" + uuid.NewString()[:8]
	traceExternalID := "engine:" + uuid.NewString()

	instance, err := f.engine.CreateInstance(f.ctx, enginedb.CreateInstanceParams{
		ProjectID:      f.projectID,
		InstanceKey:    instanceKey,
		DefinitionName: "checkout",
	})
	require.NoError(t, err)

	run, err := f.engine.CreateRun(f.ctx, enginedb.CreateRunParams{
		ProjectID:         f.projectID,
		InstanceID:        instance.ID,
		RunNumber:         1,
		DefinitionVersion: "v1",
		ReadyAt:           completedAt.Add(-time.Hour),
	})
	require.NoError(t, err)

	startedPayload, err := publichistory.MarshalPayload(publichistory.WorkflowStartedPayload{
		DefinitionName:    "checkout",
		DefinitionVersion: "v1",
		InstanceKey:       instanceKey,
		Input:             []byte(`{"cart_id":"retention"}`),
	})
	require.NoError(t, err)
	history, err := f.engine.AppendHistory(f.ctx, enginedb.AppendHistoryParams{
		ProjectID:  f.projectID,
		InstanceID: instance.ID,
		RunID:      run.ID,
		SequenceNo: 1,
		EventType:  publichistory.EventWorkflowStarted,
		Payload:    startedPayload,
	})
	require.NoError(t, err)

	_, err = f.store.Pool().Exec(f.ctx, `
		UPDATE engine.runs
		SET status = 'completed',
		    waiting_for = NULL,
		    result = '{"ok":true}',
		    completed_at = $2,
		    updated_at = $2
		WHERE id = $1
	`, run.ID, completedAt)
	require.NoError(t, err)
	_, err = f.store.Pool().Exec(f.ctx, `
		UPDATE engine.instances
		SET status = 'completed',
		    updated_at = $2
		WHERE id = $1
	`, instance.ID, completedAt)
	require.NoError(t, err)

	trace, err := f.store.Queries().UpsertTrace(f.ctx, platformdb.UpsertTraceParams{
		ProjectID: f.projectID,
		TraceID:   traceExternalID,
		Name:      testutil.StrPtr("Retention Trace"),
		Status:    "completed",
		StartTime: testutil.PgtypeTimestamptz(completedAt.Add(-time.Hour)),
		EndTime:   testutil.PgtypeTimestamptz(completedAt),
		Output:    []byte(`{"ok":true}`),
	})
	require.NoError(t, err)

	_, err = f.store.Pool().Exec(f.ctx, `
		UPDATE traces
		SET engine_run_id = $2,
		    engine_instance_key = $3,
		    engine_run_status = 'completed',
		    engine_definition_name = 'checkout',
		    engine_definition_version = 'v1',
		    engine_projection_state = $4,
		    engine_latest_history_id = $5,
		    engine_last_projected_history_id = $5,
		    engine_projection_updated_at = $6,
		    updated_at = $6
		WHERE id = $1
	`, trace.ID, run.ID, instanceKey, projectionState, history.ID, completedAt)
	require.NoError(t, err)

	_, err = f.store.Queries().CreateSpan(f.ctx, platformdb.CreateSpanParams{
		ProjectID: f.projectID,
		TraceID:   trace.ID,
		SpanID:    "engine:root:" + run.ID.String(),
		Name:      "Retention Trace",
		Type:      "chain",
		Status:    "completed",
		Level:     "default",
		StartTime: completedAt.Add(-time.Hour),
		EndTime:   testutil.PgtypeTimestamptz(completedAt),
		Depth:     testutil.Int32Ptr(0),
	})
	require.NoError(t, err)
	_, err = f.store.Queries().CreateSpan(f.ctx, platformdb.CreateSpanParams{
		ProjectID:    f.projectID,
		TraceID:      trace.ID,
		SpanID:       "engine:activity:" + run.ID.String() + ":ship-order",
		ParentSpanID: testutil.StrPtr("engine:root:" + run.ID.String()),
		Name:         "ship-order",
		Type:         "tool",
		Status:       "completed",
		Level:        "default",
		StartTime:    completedAt.Add(-30 * time.Minute),
		EndTime:      testutil.PgtypeTimestamptz(completedAt.Add(-20 * time.Minute)),
		Depth:        testutil.Int32Ptr(1),
	})
	require.NoError(t, err)
	_, err = f.store.Queries().InsertSpanEvent(f.ctx, platformdb.InsertSpanEventParams{
		ProjectID: f.projectID,
		TraceID:   trace.ID,
		SpanID:    "engine:root:" + run.ID.String(),
		EventType: "custom",
		Level:     "info",
		EventTs:   testutil.PgtypeTimestamptz(completedAt.Add(-10 * time.Minute)),
		Message:   testutil.StrPtr("retained detail"),
		Payload:   []byte(`{"detail":true}`),
	})
	require.NoError(t, err)

	return retentionRecord{trace: trace, run: run}
}

func assertTraceProjectionState(t *testing.T, fixture *retentionFixture, traceID uuid.UUID, want string) {
	t.Helper()

	var state string
	err := fixture.store.Pool().QueryRow(fixture.ctx, `
		SELECT engine_projection_state
		FROM traces
		WHERE id = $1
	`, traceID).Scan(&state)
	require.NoError(t, err)
	assert.Equal(t, want, state)
}

func assertSpanCounts(t *testing.T, fixture *retentionFixture, traceID uuid.UUID, wantSpans int, wantEvents int) {
	t.Helper()

	var spanCount int
	err := fixture.store.Pool().QueryRow(fixture.ctx, `
		SELECT COUNT(*)
		FROM spans
		WHERE trace_id = $1
	`, traceID).Scan(&spanCount)
	require.NoError(t, err)
	assert.Equal(t, wantSpans, spanCount)

	var eventCount int
	err = fixture.store.Pool().QueryRow(fixture.ctx, `
		SELECT COUNT(*)
		FROM span_events
		WHERE trace_id = $1
	`, traceID).Scan(&eventCount)
	require.NoError(t, err)
	assert.Equal(t, wantEvents, eventCount)
}

func assertHistoryCount(t *testing.T, fixture *retentionFixture, runID uuid.UUID, want int) {
	t.Helper()

	rows, err := fixture.engine.GetHistoryByRun(fixture.ctx, runID)
	require.NoError(t, err)
	assert.Len(t, rows, want)
}

// retentionEndState describes what is left of a run: its projection state and
// its span, span event and history counts.
func retentionEndState(t *testing.T, fixture *retentionFixture, record retentionRecord) string {
	t.Helper()

	var state string
	var spans, events, history int
	require.NoError(t, fixture.store.Pool().QueryRow(fixture.ctx, `
		SELECT t.engine_projection_state,
		       (SELECT COUNT(*) FROM spans WHERE trace_id = t.id),
		       (SELECT COUNT(*) FROM span_events WHERE trace_id = t.id),
		       (SELECT COUNT(*) FROM engine.history WHERE run_id = $2)
		FROM traces AS t
		WHERE t.id = $1
	`, record.trace.ID, record.run.ID).Scan(&state, &spans, &events, &history))
	return fmt.Sprintf("%s spans=%d events=%d history=%d", state, spans, events, history)
}
