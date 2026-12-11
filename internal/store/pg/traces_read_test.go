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
// its Postgres type: the sqlc reads and the handwritten search scan. Only the Postgres
// store writes the engine columns (the engine projection), so this test runs on
// Postgres only; internal/store/stores_test.go reads the ingest columns on both stores.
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
	shell, err := q.CreateEngineTraceShell(ctx, platform.CreateEngineTraceShellParams{
		ProjectID:                    projectID,
		SessionID:                    testutil.PgtypeUUID(session.ID),
		TraceID:                      "trace-columns",
		Name:                         testutil.StrPtr("checkout"),
		UserID:                       testutil.StrPtr("user-1"),
		Tags:                         []string{"prod", "v2"},
		Environment:                  testutil.StrPtr("production"),
		Release:                      testutil.StrPtr("v1.2.3"),
		Metadata:                     []byte(`{"source":"sdk"}`),
		Input:                        []byte(`{"order":1}`),
		Output:                       []byte(`null`),
		Status:                       "failed",
		StartTime:                    testutil.PgtypeTimestamptz(start),
		EndTime:                      testutil.PgtypeTimestamptz(end),
		EngineRunID:                  testutil.PgtypeUUID(runID),
		EngineInstanceKey:            testutil.StrPtr("instance-1"),
		EngineRunStatus:              testutil.StrPtr("failed"),
		EngineCustomStatus:           []byte(`{"step":"pay"}`),
		EngineWaitState:              []byte(`{"kind":"timer"}`),
		EnginePendingActivityTasks:   testutil.Int64Ptr(3),
		EnginePendingInboxItems:      testutil.Int64Ptr(4),
		EngineDefinitionName:         testutil.StrPtr("checkout"),
		EngineDefinitionVersion:      testutil.StrPtr("v1"),
		EngineParentRunID:            testutil.PgtypeUUID(parentRunID),
		EngineRootRunID:              testutil.PgtypeUUID(rootRunID),
		EngineChildKey:               testutil.StrPtr("charge-card"),
		EngineChildDepth:             testutil.Int32Ptr(2),
		EngineProjectionState:        testutil.StrPtr("up_to_date"),
		EngineLatestHistoryID:        testutil.Int64Ptr(7),
		EngineLastProjectedHistoryID: testutil.Int64Ptr(6),
		EngineProjectionUpdatedAt:    testutil.PgtypeTimestamptz(end),
	})
	require.NoError(t, err)
	_, err = q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID:        projectID,
		TraceID:          shell.ID,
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
	require.NoError(t, q.RollupTrace(ctx, shell.ID))

	got, err := s.GetTrace(ctx, store.BoundScope(projectID), shell.ID)
	require.NoError(t, err)

	assert.Equal(t, shell.ID, got.ID)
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
