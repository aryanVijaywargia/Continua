package pg_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// The engine filters of ListTracesFiltered. Only the Postgres store writes the engine
// columns (the engine projection), so the test sets them with SQL and runs on Postgres
// only.
func TestSearch_FilterByEngineMetadata(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := pg.New(pool)
	projectID := testutil.CreateProject(t, s).ID

	engineTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "engine-trace",
		Name:      testutil.StrPtr("engine trace"),
	})
	otherEngineTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "engine-trace-other",
		Name:      testutil.StrPtr("other engine trace"),
	})
	completedEngineTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "engine-trace-completed",
		Name:      testutil.StrPtr("completed engine trace"),
	})
	nonEngineTrace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   "non-engine-trace",
		Name:      testutil.StrPtr("non engine trace"),
	})

	engineRunID := uuid.New()
	engineParentRunID := uuid.New()
	engineRootRunID := uuid.New()
	otherRunID := uuid.New()
	completedRunID := uuid.New()

	_, err := pool.Exec(ctx, `
		UPDATE traces
		SET engine_run_id = $2,
		    engine_instance_key = 'instance-checkout',
		    engine_definition_name = 'checkout',
		    engine_definition_version = 'v1',
		    engine_run_status = 'waiting',
		    engine_parent_run_id = $3,
		    engine_root_run_id = $4,
		    engine_child_key = 'charge-card',
		    engine_child_depth = 2,
		    engine_projection_state = 'catching_up',
		    engine_projection_updated_at = NOW()
		WHERE id = $1
	`, engineTrace.ID, engineRunID, engineParentRunID, engineRootRunID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		UPDATE traces
		SET engine_run_id = $2,
		    engine_instance_key = 'instance-billing',
		    engine_definition_name = 'billing',
		    engine_definition_version = 'v2',
		    engine_run_status = 'suspended',
		    engine_root_run_id = $2,
		    engine_child_depth = 0,
		    engine_projection_state = 'up_to_date',
		    engine_projection_updated_at = NOW()
		WHERE id = $1
	`, otherEngineTrace.ID, otherRunID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		UPDATE traces
		SET engine_run_id = $2,
		    engine_instance_key = 'instance-fulfillment',
		    engine_definition_name = 'fulfillment',
		    engine_definition_version = 'v3',
		    engine_run_status = 'completed',
		    engine_root_run_id = $2,
		    engine_child_depth = 0,
		    engine_projection_state = 'up_to_date',
		    engine_projection_updated_at = NOW()
		WHERE id = $1
	`, completedEngineTrace.ID, completedRunID)
	require.NoError(t, err)

	byInstance, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:             store.BoundScope(projectID),
		EngineInstanceKey: "instance-checkout",
		Limit:             10,
	})
	require.NoError(t, err)
	require.Len(t, byInstance.Traces, 1)
	assert.Equal(t, engineTrace.ID, byInstance.Traces[0].ID)

	byDefinition, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:                store.BoundScope(projectID),
		EngineDefinitionName: "checkout",
		Limit:                10,
	})
	require.NoError(t, err)
	require.Len(t, byDefinition.Traces, 1)
	assert.Equal(t, engineTrace.ID, byDefinition.Traces[0].ID)

	byRunID, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:       store.BoundScope(projectID),
		EngineRunID: &engineRunID,
		Limit:       10,
	})
	require.NoError(t, err)
	require.Len(t, byRunID.Traces, 1)
	assert.Equal(t, engineTrace.ID, byRunID.Traces[0].ID)
	assert.Equal(t, &engineParentRunID, byRunID.Traces[0].EngineParentRunID)
	assert.Equal(t, &engineRootRunID, byRunID.Traces[0].EngineRootRunID)
	require.NotNil(t, byRunID.Traces[0].EngineChildKey)
	assert.Equal(t, "charge-card", *byRunID.Traces[0].EngineChildKey)
	require.NotNil(t, byRunID.Traces[0].EngineChildDepth)
	assert.EqualValues(t, 2, *byRunID.Traces[0].EngineChildDepth)

	byDefinitionVersion, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:                   store.BoundScope(projectID),
		EngineDefinitionVersion: "v1",
		Limit:                   10,
	})
	require.NoError(t, err)
	require.Len(t, byDefinitionVersion.Traces, 1)
	assert.Equal(t, engineTrace.ID, byDefinitionVersion.Traces[0].ID)

	byRunStatus, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:           store.BoundScope(projectID),
		EngineRunStatus: "waiting",
		Limit:           10,
	})
	require.NoError(t, err)
	require.Len(t, byRunStatus.Traces, 1)
	assert.Equal(t, engineTrace.ID, byRunStatus.Traces[0].ID)

	bySuspendedRunStatus, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:           store.BoundScope(projectID),
		EngineRunStatus: "suspended",
		Limit:           10,
	})
	require.NoError(t, err)
	require.Len(t, bySuspendedRunStatus.Traces, 1)
	assert.Equal(t, otherEngineTrace.ID, bySuspendedRunStatus.Traces[0].ID)

	byParentRunID, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:             store.BoundScope(projectID),
		EngineParentRunID: &engineParentRunID,
		Limit:             10,
	})
	require.NoError(t, err)
	require.Len(t, byParentRunID.Traces, 1)
	assert.Equal(t, engineTrace.ID, byParentRunID.Traces[0].ID)

	byRootRunID, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:           store.BoundScope(projectID),
		EngineRootRunID: &engineRootRunID,
		Limit:           10,
	})
	require.NoError(t, err)
	require.Len(t, byRootRunID.Traces, 1)
	assert.Equal(t, engineTrace.ID, byRootRunID.Traces[0].ID)

	byChildKey, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:          store.BoundScope(projectID),
		EngineChildKey: "charge-card",
		Limit:          10,
	})
	require.NoError(t, err)
	require.Len(t, byChildKey.Traces, 1)
	assert.Equal(t, engineTrace.ID, byChildKey.Traces[0].ID)

	childDepth := int32(2)
	byChildDepth, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:            store.BoundScope(projectID),
		EngineChildDepth: &childDepth,
		Limit:            10,
	})
	require.NoError(t, err)
	require.Len(t, byChildDepth.Traces, 1)
	assert.Equal(t, engineTrace.ID, byChildDepth.Traces[0].ID)

	byProjectionState, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:                 store.BoundScope(projectID),
		EngineProjectionState: "catching_up",
		Limit:                 10,
	})
	require.NoError(t, err)
	require.Len(t, byProjectionState.Traces, 1)
	assert.Equal(t, engineTrace.ID, byProjectionState.Traces[0].ID)

	combined, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:                   store.BoundScope(projectID),
		EngineDefinitionName:    "checkout",
		EngineDefinitionVersion: "v1",
		EngineRunStatus:         "waiting",
		EngineParentRunID:       &engineParentRunID,
		EngineChildKey:          "charge-card",
		EngineProjectionState:   "catching_up",
		Limit:                   10,
	})
	require.NoError(t, err)
	require.Len(t, combined.Traces, 1)
	assert.Equal(t, engineTrace.ID, combined.Traces[0].ID)

	engineOnly, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:      store.BoundScope(projectID),
		EngineOnly: true,
		Limit:      2,
	})
	require.NoError(t, err)
	assert.Len(t, engineOnly.Traces, 2)
	assert.Equal(t, int64(3), engineOnly.Total)
	for _, trace := range engineOnly.Traces {
		assert.NotNil(t, trace.EngineRunID)
		assert.NotEqual(t, nonEngineTrace.ID, trace.ID)
	}

	engineOnlyWaiting, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:           store.BoundScope(projectID),
		EngineOnly:      true,
		EngineRunStatus: "waiting",
		Limit:           10,
	})
	require.NoError(t, err)
	require.Len(t, engineOnlyWaiting.Traces, 1)
	assert.Equal(t, int64(1), engineOnlyWaiting.Total)
	assert.Equal(t, engineTrace.ID, engineOnlyWaiting.Traces[0].ID)

	allTraces, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope: store.BoundScope(projectID),
		Limit: 10,
	})
	require.NoError(t, err)
	assert.Len(t, allTraces.Traces, 4)
	assert.Equal(t, int64(4), allTraces.Total)

	engineOnlyFalse, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope:      store.BoundScope(projectID),
		EngineOnly: false,
		Limit:      10,
	})
	require.NoError(t, err)
	assert.Len(t, engineOnlyFalse.Traces, 4)
	assert.Equal(t, int64(4), engineOnlyFalse.Total)

	engineFilteredIDs := []uuid.UUID{byInstance.Traces[0].ID, combined.Traces[0].ID}
	assert.NotContains(t, engineFilteredIDs, nonEngineTrace.ID)
}

// The Postgres store has no index of payload text, and says so (#624).
func TestSearchSpansInPayloadsIsUnsupported(t *testing.T) {
	s := pg.New(testutil.TestDB(t))
	projectID := testutil.CreateProject(t, s).ID
	_, err := s.SearchSpans(context.Background(), store.SpanSearch{
		Scope: store.BoundScope(projectID), Query: "refund", Limit: 10, InPayloads: true,
	})
	require.ErrorIs(t, err, store.ErrNoPayloadStore)
	_, isPayloadStore := any(s).(store.PayloadStore)
	assert.False(t, isPayloadStore)
}
