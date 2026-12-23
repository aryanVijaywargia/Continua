package pg_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// Every trace read returns the same domain struct, with each column converted from
// its Postgres type: the sqlc reads and the handwritten search scan. Ingest does not
// write the engine columns, so this test sets them itself, on Postgres
// only; internal/store/stores_test.go reads the ingest columns on both stores.
func TestTraceReads_ConvertEveryColumn(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	session, err := q.CreateSession(ctx, platform.CreateSessionParams{ProjectID: projectID, ExternalID: "conv-columns"})
	require.NoError(t, err)

	start := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)
	end := start.Add(90 * time.Second)
	runID, parentRunID, rootRunID := uuid.New(), uuid.New(), uuid.New()
	traceID := uuid.New()
	_, err = pool.Exec(ctx, `
		INSERT INTO traces (
			id, project_id, session_id, trace_id, name, user_id, tags, environment, release, metadata, input, output,
			status, start_time, end_time, engine_run_id, engine_instance_key, engine_run_status, engine_custom_status,
			engine_wait_state, engine_pending_activity_tasks, engine_pending_inbox_items, engine_definition_name,
			engine_definition_version, engine_parent_run_id, engine_root_run_id, engine_child_key, engine_child_depth,
			engine_projection_state, engine_latest_history_id, engine_last_projected_history_id, engine_projection_updated_at
		) VALUES (
			$1, $2, $3, 'trace-columns', 'checkout', 'user-1', '{prod,v2}', 'production', 'v1.2.3',
			'{"source":"sdk"}', '{"order":1}', 'null', 'failed', $4, $5, $6, 'instance-1', 'failed', '{"step":"pay"}',
			'{"kind":"timer"}', 3, 4, 'checkout', 'v1', $7, $8, 'charge-card', 2, 'up_to_date', 7, 6, $5
		)`, traceID, projectID, session.ID, start, end, runID, parentRunID, rootRunID)
	require.NoError(t, err)
	_, err = q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID:        projectID,
		TraceID:          traceID,
		SpanID:           "span-1",
		Name:             "charge",
		Type:             "llm",
		Status:           "failed",
		Level:            "default",
		StartTime:        start,
		PromptTokens:     testutil.Int64Ptr(10),
		CompletionTokens: testutil.Int64Ptr(20),
		TotalCost:        testutil.PgtypeNumericFromFloat64(0.25),
	})
	require.NoError(t, err)
	require.NoError(t, q.RollupTrace(ctx, traceID))

	got, err := s.GetTrace(ctx, store.BoundScope(projectID), traceID)
	require.NoError(t, err)

	assert.Equal(t, traceID, got.ID)
	assert.Equal(t, projectID, got.ProjectID)
	assert.Equal(t, &session.ID, got.SessionID)
	assert.Equal(t, &session.ExternalID, got.SessionExternalID)
	assert.Equal(t, "trace-columns", got.TraceID)
	assert.Equal(t, testutil.StrPtr("checkout"), got.Name)
	assert.Equal(t, testutil.StrPtr("user-1"), got.UserID)
	assert.Equal(t, []string{"prod", "v2"}, got.Tags)
	assert.Equal(t, testutil.StrPtr("production"), got.Environment)
	assert.Equal(t, testutil.StrPtr("v1.2.3"), got.Release)
	assert.JSONEq(t, `{"source":"sdk"}`, string(got.Metadata))
	assert.JSONEq(t, `{"order":1}`, string(got.Input))
	assert.Equal(t, "null", string(got.Output), "a JSON null document is not SQL NULL")
	assert.Equal(t, "failed", got.Status)
	require.NotNil(t, got.StartTime)
	assert.True(t, got.StartTime.Equal(start))
	require.NotNil(t, got.EndTime)
	assert.True(t, got.EndTime.Equal(end))
	assert.False(t, got.ServerReceivedAt.IsZero())
	assert.False(t, got.CreatedAt.IsZero())
	assert.False(t, got.UpdatedAt.IsZero())
	assert.NotNil(t, got.Version)

	assert.Equal(t, testutil.Int64Ptr(90_000), got.DurationMs)
	assert.Equal(t, testutil.Int32Ptr(1), got.TotalSpans)
	assert.Equal(t, testutil.Ptr(0.25), got.TotalCost)
	assert.Equal(t, int64(10), got.TotalTokensIn)
	assert.Equal(t, int64(20), got.TotalTokensOut)
	assert.Equal(t, testutil.Int32Ptr(1), got.ErrorCount)

	assert.Equal(t, &runID, got.EngineRunID)
	assert.Equal(t, &parentRunID, got.EngineParentRunID)
	assert.Equal(t, &rootRunID, got.EngineRootRunID)
	assert.Equal(t, testutil.StrPtr("charge-card"), got.EngineChildKey)
	assert.Equal(t, testutil.Int32Ptr(2), got.EngineChildDepth)
	assert.Equal(t, testutil.StrPtr("instance-1"), got.EngineInstanceKey)
	assert.Equal(t, testutil.StrPtr("checkout"), got.EngineDefinitionName)
	assert.Equal(t, testutil.StrPtr("v1"), got.EngineDefinitionVersion)
	assert.Equal(t, testutil.StrPtr("failed"), got.EngineRunStatus)
	assert.JSONEq(t, `{"step":"pay"}`, string(got.EngineCustomStatus))
	assert.JSONEq(t, `{"kind":"timer"}`, string(got.EngineWaitState))
	assert.Equal(t, testutil.Int64Ptr(3), got.EnginePendingActivityTasks)
	assert.Equal(t, testutil.Int64Ptr(4), got.EnginePendingInboxItems)
	assert.Equal(t, testutil.StrPtr("up_to_date"), got.EngineProjectionState)
	assert.Equal(t, testutil.Int64Ptr(7), got.EngineLatestHistoryID)
	assert.Equal(t, testutil.Int64Ptr(6), got.EngineLastProjectedHistoryID)
	require.NotNil(t, got.EngineProjectionUpdatedAt)
	assert.True(t, got.EngineProjectionUpdatedAt.Equal(end))

	listed, err := s.ListTraces(ctx, store.BoundScope(projectID), 10, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, got, listed[0])

	bySession, err := s.ListTracesBySession(ctx, store.BoundScope(projectID), session.ID, 10, 0, store.SortDirectionAsc)
	require.NoError(t, err)
	require.Len(t, bySession, 1)
	assert.Equal(t, got, bySession[0])

	filtered, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: store.BoundScope(projectID), EngineOnly: true, Limit: 10})
	require.NoError(t, err)
	require.Len(t, filtered.Traces, 1)
	assert.Equal(t, got, filtered.Traces[0])
}
