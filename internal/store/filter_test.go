package store_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestValidateTraceFiltersRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		filter store.Filter
		want   string
	}{
		{store.Filter{Field: "color", Op: store.OpEq, Value: "red"}, `filters[0]: unknown field "color"`},
		{store.Filter{Field: store.FieldName, Op: store.OpGte, Value: "a"}, `filters[0]: field name takes the ops eq, ne, in, contains, exists, not "gte"`},
		{store.Filter{Field: store.FieldStatus, Op: store.OpContains, Value: "fail"}, `filters[0]: field status takes the ops eq, ne, in, not "contains"`},
		{store.Filter{Field: store.FieldStartTime, Op: store.OpEq, Value: "2026-12-01T09:00:00Z"}, `filters[0]: field start_time takes the ops gte, lte, not "eq"`},
		{store.Filter{Field: store.FieldTags, Op: store.OpEq, Value: "a"}, `filters[0]: field tags takes the ops contains, not "eq"`},
		{store.Filter{Field: store.FieldKind, Op: store.OpExists}, `filters[0]: field kind takes the ops eq, ne, in, not "exists"`},
		{store.Filter{Field: store.FieldDurationMs, Op: "between", Value: 1.0}, `filters[0]: field duration_ms takes the ops eq, ne, gte, lte, not "between"`},
		{store.Filter{Field: store.FieldStatus, Op: store.OpEq, Value: "bogus"}, "filters[0]: field status takes one of running, completed, failed"},
		{store.Filter{Field: store.FieldKind, Op: store.OpEq, Value: "LLM "}, "filters[0]: field kind takes one of llm, tool, chain, agent, retrieval, embedding, generation, evaluator, guardrail, custom"},
		{store.Filter{Field: store.FieldName, Op: store.OpEq, Value: 1.0}, "filters[0]: field name takes a string"},
		{store.Filter{Field: store.FieldDurationMs, Op: store.OpGte, Value: "5"}, "filters[0]: field duration_ms takes a whole number"},
		{store.Filter{Field: store.FieldDurationMs, Op: store.OpGte, Value: 1.5}, "filters[0]: field duration_ms takes a whole number"},
		{store.Filter{Field: store.FieldTokensIn, Op: store.OpGte, Value: 1e19}, "filters[0]: field tokens_in takes a whole number"},
		{store.Filter{Field: store.FieldTotalCost, Op: store.OpGte, Value: "0.5"}, "filters[0]: field total_cost takes a number"},
		{store.Filter{Field: store.FieldSessionID, Op: store.OpEq, Value: "sess-1"}, "filters[0]: field session_id takes a UUID"},
		{store.Filter{Field: store.FieldStartTime, Op: store.OpGte, Value: "yesterday"}, "filters[0]: field start_time takes an RFC 3339 time"},
		{store.Filter{Field: store.FieldUserID, Op: store.OpIn, Value: []any{}}, "filters[0]: in takes a non-empty list"},
		{store.Filter{Field: store.FieldUserID, Op: store.OpIn, Value: "alice"}, "filters[0]: in takes a non-empty list"},
		{store.Filter{Field: store.FieldUserID, Op: store.OpIn, Value: []any{"alice", 2.0}}, "filters[0]: field user_id takes a string"},
		{store.Filter{Field: store.FieldUserID, Op: store.OpExists, Value: "yes"}, "filters[0]: exists takes true or false"},
		{store.Filter{Field: store.FieldUserID, Op: store.OpIn, Value: slices.Repeat([]any{"a"}, 501)}, "filters[0]: in takes at most 500 values"},
		{store.Filter{Field: store.FieldName, Op: store.OpContains, Value: strings.Repeat("é", 1001)}, "filters[0]: the value of field name has more than 1000 characters"},
		{store.Filter{Field: store.FieldTags, Op: store.OpContains, Value: "a\x00b"}, "filters[0]: the value of field tags has a NUL character"},
		{store.Filter{Field: "trace_status", Op: store.OpEq, Value: "failed"}, `filters[0]: unknown field "trace_status"`},
	}
	for _, tt := range tests {
		_, err := store.ValidateTraceFilters([]store.Filter{tt.filter})
		var filterErr *store.FilterError
		require.ErrorAs(t, err, &filterErr, tt.want)
		assert.EqualError(t, err, tt.want)
	}

	_, err := store.ValidateTraceFilters([]store.Filter{
		{Field: store.FieldName, Op: store.OpEq, Value: "a"},
		{Field: store.FieldName, Op: store.OpLte, Value: "a"},
	})
	assert.EqualError(t, err, `filters[1]: field name takes the ops eq, ne, in, contains, exists, not "lte"`)

	_, err = store.ValidateTraceFilters(make([]store.Filter, 51))
	assert.EqualError(t, err, "filters[50]: a search takes at most 50 filters")
}

// In a span search a name that a trace and a span share is the span's, and trace_ before
// it gives the trace's.
func TestValidateSpanFilters(t *testing.T) {
	t.Parallel()
	for name, want := range map[store.FilterField]store.Condition{
		"status":       {Field: store.FieldStatus, OnSpan: true},
		"trace_status": {Field: store.FieldStatus},
		"kind":         {Field: store.FieldKind, OnSpan: true},
	} {
		value := map[store.FilterField]string{store.FieldStatus: "failed", store.FieldKind: "llm"}[want.Field]
		want.Op, want.Values = store.OpEq, []any{value}
		conditions, err := store.ValidateSpanFilters([]store.Filter{{Field: name, Op: store.OpEq, Value: value}})
		require.NoError(t, err)
		assert.Equal(t, []store.Condition{want}, conditions)
	}

	// Only the shared names take the prefix.
	for _, name := range []store.FilterField{"trace_user_id", "trace_kind", "trace_", "trace_trace_status"} {
		_, err := store.ValidateSpanFilters([]store.Filter{{Field: name, Op: store.OpEq, Value: "a"}})
		assert.EqualError(t, err, fmt.Sprintf("filters[0]: unknown field %q", name))
	}
	_, err := store.ValidateSpanFilters([]store.Filter{{Field: "trace_name", Op: store.OpGte, Value: "a"}})
	assert.EqualError(t, err, `filters[0]: field trace_name takes the ops eq, ne, in, contains, exists, not "gte"`)
}

func TestValidateTraceFiltersConverts(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	conditions, err := store.ValidateTraceFilters([]store.Filter{
		{Field: store.FieldStatus, Op: store.OpIn, Value: []any{"FAILED", "running"}},
		{Field: store.FieldDurationMs, Op: store.OpGte, Value: 1500.0},
		{Field: store.FieldStartTime, Op: store.OpLte, Value: "2026-12-01T14:30:00+05:30"},
		{Field: store.FieldSessionID, Op: store.OpEq, Value: sessionID.String()},
		{Field: store.FieldModel, Op: store.OpExists},
		{Field: store.FieldEngineRunID, Op: store.OpExists, Value: false},
	})
	require.NoError(t, err)
	assert.Equal(t, []store.Condition{
		{Field: store.FieldStatus, Op: store.OpIn, Values: []any{"failed", "running"}},
		{Field: store.FieldDurationMs, Op: store.OpGte, Values: []any{int64(1500)}},
		{Field: store.FieldStartTime, Op: store.OpLte, Values: conditions[2].Values},
		{Field: store.FieldSessionID, Op: store.OpEq, Values: []any{sessionID}},
		{Field: store.FieldModel, OnSpan: true, Op: store.OpExists, Set: true},
		{Field: store.FieldEngineRunID, Op: store.OpExists, Set: false},
	}, conditions)
	assert.True(t, conditions[2].Values[0].(time.Time).Equal(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)))
	assert.True(t, conditions[5].OnEngineRun())
}

// filterSeed is a project with four traces, newest first: e (an engine run), c
// (running, no spans), b (failed) and a (completed, in a session).
type filterSeed struct {
	scope                   store.Scope
	sessionID               uuid.UUID
	runID, parentID, rootID uuid.UUID
}

func seedFilterTraces(t *testing.T) (store.Store, filterSeed) {
	t.Helper()
	ctx := context.Background()
	s, exec := testutil.NewStoreAndExec(t)
	projectID := testutil.CreateProject(t, s).ID
	seed := filterSeed{scope: store.BoundScope(projectID), runID: uuid.New(), parentID: uuid.New(), rootID: uuid.New()}

	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		session, err := tx.UpsertSessionContext(ctx, projectID, "sess-1", store.SessionContextParams{})
		if err != nil {
			return err
		}
		seed.sessionID = session.ID
		traces := []*store.UpsertTraceParams{
			{
				TraceID: "a", Name: testutil.Ptr("Checkout Flow"), UserID: testutil.Ptr("alice"), SessionID: &session.ID,
				Environment: testutil.Ptr("prod"), Release: testutil.Ptr("v1"), Tags: []string{"red", "blue"},
				Status: "completed", StartTime: testutil.Ptr(t0), EndTime: testutil.Ptr(t0.Add(2 * time.Second)),
			},
			{
				TraceID: "b", Name: testutil.Ptr("refund"), UserID: testutil.Ptr("bob"), Environment: testutil.Ptr("staging"),
				Tags: []string{"blue"}, Status: "error", StartTime: testutil.Ptr(t0.Add(time.Minute)),
				EndTime: testutil.Ptr(t0.Add(time.Minute + 500*time.Millisecond)),
			},
			{TraceID: "c", Name: testutil.Ptr("search"), Status: "running", StartTime: testutil.Ptr(t0.Add(2 * time.Minute))},
			{TraceID: "e", Name: testutil.Ptr("wf"), Status: "running", StartTime: testutil.Ptr(t0.Add(3 * time.Minute))},
		}
		spans := map[string][]store.UpsertSpanParams{
			"a": {
				{
					SpanID: "s1", Name: "call model", Type: "llm", Status: "completed", Model: testutil.Ptr("gpt-x"),
					Provider: testutil.Ptr("openai"), PromptTokens: testutil.Ptr[int64](100),
					CompletionTokens: testutil.Ptr[int64](20), TotalCost: testutil.Ptr(0.5),
				},
				{SpanID: "s2", Name: "lookup", Type: "tool", Status: "completed"},
			},
			"b": {{SpanID: "s3", Name: "fetch", Type: "default", Status: "failed"}},
		}
		for _, params := range traces {
			params.ProjectID = projectID
			trace, err := tx.UpsertTrace(ctx, params)
			if err != nil {
				return err
			}
			for i := range spans[params.TraceID] {
				span := spans[params.TraceID][i]
				span.ProjectID, span.TraceID, span.Level, span.StartTime = projectID, trace.ID, "default", t0
				if err := tx.UpsertSpan(ctx, &span); err != nil {
					return err
				}
			}
			if err := tx.RollupTrace(ctx, trace.ID); err != nil {
				return err
			}
		}
		return nil
	}))
	// No store.Tx method writes the engine columns: the engine projection does.
	exec(`UPDATE traces SET engine_run_id = $1, engine_parent_run_id = $2, engine_root_run_id = $3,
			engine_instance_key = 'inst-1', engine_definition_name = 'order', engine_definition_version = 'v2',
			engine_run_status = 'waiting', engine_child_key = 'child-a', engine_child_depth = 1,
			engine_projection_state = 'up_to_date'
		WHERE project_id = $4 AND trace_id = 'e'`, seed.runID, seed.parentID, seed.rootID, projectID)
	return s, seed
}

// Each field with each op it takes, on the store that testutil.NewStore selects.
func TestStores_TypedFilters(t *testing.T) {
	s, seed := seedFilterTraces(t)
	ctx := context.Background()
	f := func(field store.FilterField, op store.FilterOp, value any) store.Filter {
		return store.Filter{Field: field, Op: op, Value: value}
	}
	at := func(d time.Duration) string { return t0.Add(d).Format(time.RFC3339) }

	tests := []struct {
		name    string
		filters []store.Filter
		want    []string
	}{
		{"status eq", []store.Filter{f(store.FieldStatus, store.OpEq, "COMPLETED")}, []string{"a"}},
		{"status ne", []store.Filter{f(store.FieldStatus, store.OpNe, "failed")}, []string{"e", "c", "a"}},
		{"status in", []store.Filter{f(store.FieldStatus, store.OpIn, []any{"running", "failed"})}, []string{"e", "c", "b"}},
		{"name eq", []store.Filter{f(store.FieldName, store.OpEq, "refund")}, []string{"b"}},
		{"name ne", []store.Filter{f(store.FieldName, store.OpNe, "refund")}, []string{"e", "c", "a"}},
		{"name in", []store.Filter{f(store.FieldName, store.OpIn, []any{"refund", "search"})}, []string{"c", "b"}},
		{"name contains folds case", []store.Filter{f(store.FieldName, store.OpContains, "CHECK")}, []string{"a"}},
		{"name contains % literally", []store.Filter{f(store.FieldName, store.OpContains, "%")}, []string{}},
		{"name exists", []store.Filter{f(store.FieldName, store.OpExists, nil)}, []string{"e", "c", "b", "a"}},
		{"user_id eq", []store.Filter{f(store.FieldUserID, store.OpEq, "alice")}, []string{"a"}},
		{"user_id ne keeps no value", []store.Filter{f(store.FieldUserID, store.OpNe, "alice")}, []string{"e", "c", "b"}},
		{"user_id in", []store.Filter{f(store.FieldUserID, store.OpIn, []any{"alice", "bob"})}, []string{"b", "a"}},
		{"user_id contains", []store.Filter{f(store.FieldUserID, store.OpContains, "li")}, []string{"a"}},
		{"user_id exists", []store.Filter{f(store.FieldUserID, store.OpExists, true)}, []string{"b", "a"}},
		{"user_id exists false", []store.Filter{f(store.FieldUserID, store.OpExists, false)}, []string{"e", "c"}},
		{"session_id eq", []store.Filter{f(store.FieldSessionID, store.OpEq, seed.sessionID.String())}, []string{"a"}},
		{"session_id ne", []store.Filter{f(store.FieldSessionID, store.OpNe, seed.sessionID.String())}, []string{"e", "c", "b"}},
		{"session_id in", []store.Filter{f(store.FieldSessionID, store.OpIn, []any{seed.sessionID.String(), uuid.NewString()})}, []string{"a"}},
		{"session_id exists false", []store.Filter{f(store.FieldSessionID, store.OpExists, false)}, []string{"e", "c", "b"}},
		{"environment eq", []store.Filter{f(store.FieldEnvironment, store.OpEq, "prod")}, []string{"a"}},
		{"environment contains", []store.Filter{f(store.FieldEnvironment, store.OpContains, "stag")}, []string{"b"}},
		{"environment exists false", []store.Filter{f(store.FieldEnvironment, store.OpExists, false)}, []string{"e", "c"}},
		{"engine_run_id exists", []store.Filter{f(store.FieldEngineRunID, store.OpExists, true)}, []string{"e"}},
		{"release eq", []store.Filter{f(store.FieldRelease, store.OpEq, "v1")}, []string{"a"}},
		{"release exists", []store.Filter{f(store.FieldRelease, store.OpExists, true)}, []string{"a"}},
		{"tags contains", []store.Filter{f(store.FieldTags, store.OpContains, "blue")}, []string{"b", "a"}},
		{"tags contains is a member, not a substring", []store.Filter{f(store.FieldTags, store.OpContains, "re")}, []string{}},
		{"start_time gte", []store.Filter{f(store.FieldStartTime, store.OpGte, at(time.Minute))}, []string{"e", "c", "b"}},
		{"start_time lte", []store.Filter{f(store.FieldStartTime, store.OpLte, at(time.Minute))}, []string{"b", "a"}},
		{"duration_ms eq", []store.Filter{f(store.FieldDurationMs, store.OpEq, 500.0)}, []string{"b"}},
		{"duration_ms ne keeps no value", []store.Filter{f(store.FieldDurationMs, store.OpNe, 500.0)}, []string{"e", "c", "a"}},
		{"duration_ms gte", []store.Filter{f(store.FieldDurationMs, store.OpGte, 1000.0)}, []string{"a"}},
		{"duration_ms lte", []store.Filter{f(store.FieldDurationMs, store.OpLte, 1000.0)}, []string{"b"}},
		{"total_cost gte", []store.Filter{f(store.FieldTotalCost, store.OpGte, 0.5)}, []string{"a"}},
		{"total_cost lte", []store.Filter{f(store.FieldTotalCost, store.OpLte, 0.1)}, []string{"e", "c", "b"}},
		{"total_cost eq", []store.Filter{f(store.FieldTotalCost, store.OpEq, 0.5)}, []string{"a"}},
		{"total_cost ne", []store.Filter{f(store.FieldTotalCost, store.OpNe, 0.5)}, []string{"e", "c", "b"}},
		{"tokens_in gte", []store.Filter{f(store.FieldTokensIn, store.OpGte, 100.0)}, []string{"a"}},
		{"tokens_in eq", []store.Filter{f(store.FieldTokensIn, store.OpEq, 0.0)}, []string{"e", "c", "b"}},
		{"tokens_out lte", []store.Filter{f(store.FieldTokensOut, store.OpLte, 19.0)}, []string{"e", "c", "b"}},
		{"tokens_out ne", []store.Filter{f(store.FieldTokensOut, store.OpNe, 20.0)}, []string{"e", "c", "b"}},
		{"error_count gte", []store.Filter{f(store.FieldErrorCount, store.OpGte, 1.0)}, []string{"b"}},
		{"error_count eq", []store.Filter{f(store.FieldErrorCount, store.OpEq, 0.0)}, []string{"e", "c", "a"}},
		{"kind eq", []store.Filter{f(store.FieldKind, store.OpEq, "llm")}, []string{"a"}},
		{"kind custom is every other type", []store.Filter{f(store.FieldKind, store.OpEq, "custom")}, []string{"b"}},
		{"kind ne", []store.Filter{f(store.FieldKind, store.OpNe, "llm")}, []string{"b", "a"}},
		{"kind in", []store.Filter{f(store.FieldKind, store.OpIn, []any{"tool", "agent"})}, []string{"a"}},
		{"model eq", []store.Filter{f(store.FieldModel, store.OpEq, "gpt-x")}, []string{"a"}},
		{"model contains", []store.Filter{f(store.FieldModel, store.OpContains, "GPT")}, []string{"a"}},
		{"model exists false", []store.Filter{f(store.FieldModel, store.OpExists, false)}, []string{"b", "a"}},
		{"provider in", []store.Filter{f(store.FieldProvider, store.OpIn, []any{"openai"})}, []string{"a"}},
		{"provider ne", []store.Filter{f(store.FieldProvider, store.OpNe, "openai")}, []string{"b", "a"}},
		// One span must pass all the span filters: no span of a is a tool with a model.
		{"span filters test one span", []store.Filter{f(store.FieldKind, store.OpEq, "tool"), f(store.FieldModel, store.OpExists, true)}, []string{}},
		{"trace and span filters", []store.Filter{f(store.FieldStatus, store.OpEq, "completed"), f(store.FieldKind, store.OpEq, "tool")}, []string{"a"}},
		{"environment ne", []store.Filter{f(store.FieldEnvironment, store.OpNe, "prod")}, []string{"e", "c", "b"}},
		{"environment in", []store.Filter{f(store.FieldEnvironment, store.OpIn, []any{"prod", "staging"})}, []string{"b", "a"}},
		{"release ne", []store.Filter{f(store.FieldRelease, store.OpNe, "v1")}, []string{"e", "c", "b"}},
		{"release in", []store.Filter{f(store.FieldRelease, store.OpIn, []any{"v1", "v2"})}, []string{"a"}},
		{"release contains", []store.Filter{f(store.FieldRelease, store.OpContains, "V")}, []string{"a"}},
		{"tokens_in ne", []store.Filter{f(store.FieldTokensIn, store.OpNe, 100.0)}, []string{"e", "c", "b"}},
		{"tokens_in lte", []store.Filter{f(store.FieldTokensIn, store.OpLte, 99.0)}, []string{"e", "c", "b"}},
		{"tokens_out eq", []store.Filter{f(store.FieldTokensOut, store.OpEq, 20.0)}, []string{"a"}},
		{"tokens_out gte", []store.Filter{f(store.FieldTokensOut, store.OpGte, 20.0)}, []string{"a"}},
		{"error_count ne", []store.Filter{f(store.FieldErrorCount, store.OpNe, 0.0)}, []string{"b"}},
		{"error_count lte", []store.Filter{f(store.FieldErrorCount, store.OpLte, 0.0)}, []string{"e", "c", "a"}},
		{"error_count above an int4", []store.Filter{f(store.FieldErrorCount, store.OpLte, 3e9)}, []string{"e", "c", "b", "a"}},
		{"engine_child_depth above an int4", []store.Filter{f(store.FieldEngineChildDepth, store.OpLte, 3e9)}, []string{"e"}},
		{"model ne", []store.Filter{f(store.FieldModel, store.OpNe, "gpt-x")}, []string{"b", "a"}},
		{"model in", []store.Filter{f(store.FieldModel, store.OpIn, []any{"gpt-x"})}, []string{"a"}},
		{"provider eq", []store.Filter{f(store.FieldProvider, store.OpEq, "openai")}, []string{"a"}},
		{"provider contains", []store.Filter{f(store.FieldProvider, store.OpContains, "OPEN")}, []string{"a"}},
		{"provider exists", []store.Filter{f(store.FieldProvider, store.OpExists, true)}, []string{"a"}},
		{"engine_child_depth eq", []store.Filter{f(store.FieldEngineChildDepth, store.OpEq, 1.0)}, []string{"e"}},
		{"engine_child_depth ne", []store.Filter{f(store.FieldEngineChildDepth, store.OpNe, 1.0)}, []string{}},
		{"engine_child_depth gte", []store.Filter{f(store.FieldEngineChildDepth, store.OpGte, 1.0)}, []string{"e"}},
		{"engine_child_depth lte", []store.Filter{f(store.FieldEngineChildDepth, store.OpLte, 0.0)}, []string{}},
	}
	// e is the only engine run, and an engine field keeps engine runs only, also for ne
	// and exists false: each op finds e or nothing.
	engineFields := []struct {
		field store.FilterField
		value string
		ops   []store.FilterOp // the ops besides eq, ne and in
	}{
		{store.FieldEngineRunID, seed.runID.String(), []store.FilterOp{store.OpExists}},
		{store.FieldEngineParentRunID, seed.parentID.String(), []store.FilterOp{store.OpExists}},
		{store.FieldEngineRootRunID, seed.rootID.String(), []store.FilterOp{store.OpExists}},
		{store.FieldEngineInstanceKey, "inst-1", []store.FilterOp{store.OpContains, store.OpExists}},
		{store.FieldEngineDefinitionName, "order", []store.FilterOp{store.OpContains, store.OpExists}},
		{store.FieldEngineDefinitionVersion, "v2", []store.FilterOp{store.OpContains, store.OpExists}},
		{store.FieldEngineChildKey, "child-a", []store.FilterOp{store.OpContains, store.OpExists}},
		{store.FieldEngineRunStatus, "waiting", nil},
		{store.FieldEngineProjectionState, "up_to_date", nil},
	}
	for _, ef := range engineFields {
		for _, op := range append([]store.FilterOp{store.OpEq, store.OpNe, store.OpIn}, ef.ops...) {
			value, want := any(ef.value), []string{"e"}
			switch op {
			case store.OpNe:
				want = []string{}
			case store.OpIn:
				value = []any{ef.value}
			case store.OpExists:
				value = false
				want = []string{}
			}
			tests = append(tests, struct {
				name    string
				filters []store.Filter
				want    []string
			}{string(ef.field) + " " + string(op), []store.Filter{f(ef.field, op, value)}, want})
		}
	}
	for _, tt := range tests {
		result, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: seed.scope, Filters: tt.filters, Limit: 10})
		require.NoError(t, err, tt.name)
		assert.Equal(t, tt.want, traceExternalIDs(result.Traces), tt.name)
		assert.Equal(t, int64(len(tt.want)), result.Total, tt.name)
	}

	result, err := s.ListTracesFiltered(ctx, store.TraceFilter{
		Scope: seed.scope, Query: "checkout", Filters: []store.Filter{f(store.FieldKind, store.OpEq, "llm")}, Limit: 10,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, traceExternalIDs(result.Traces), "query and filters")

	bad := []store.Filter{f(store.FieldName, store.OpGte, "a")}
	_, err = s.ListTracesFiltered(ctx, store.TraceFilter{Scope: seed.scope, Filters: bad, Limit: 10})
	var filterErr *store.FilterError
	require.ErrorAs(t, err, &filterErr)
	_, err = s.SearchSpans(ctx, store.SpanSearch{Scope: seed.scope, Query: "x", Filters: bad, Limit: 10})
	require.ErrorAs(t, err, &filterErr)
}

// The span search: the words of span names, status messages and span ids, a pasted
// part of a span id, and the filters.
func TestStores_SearchSpans(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)
	other := testutil.CreateProject(t, s).ID
	seedSpan := func(projectID uuid.UUID, traceID, status string, span store.UpsertSpanParams) {
		trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: traceID, Status: status})
		span.ProjectID, span.TraceID, span.Level = projectID, trace.ID, "default"
		testutil.UpsertSpan(t, s, &span)
	}
	seedSpan(projectID, "t1", "failed", store.UpsertSpanParams{
		SpanID: "pay-123", Name: "charge card", Type: "tool", Status: "failed",
		StatusMessage: testutil.Ptr("card declined by issuer"), StartTime: t0,
	})
	seedSpan(projectID, "t2", "completed", store.UpsertSpanParams{
		SpanID: "llm-1", Name: "card summary", Type: "llm", Status: "completed", Model: testutil.Ptr("gpt-x"),
		StartTime: t0.Add(time.Minute),
	})
	seedSpan(other, "t1", "failed", store.UpsertSpanParams{
		SpanID: "pay-123", Name: "charge card", Type: "tool", Status: "failed",
		StatusMessage: testutil.Ptr("card declined by issuer"), StartTime: t0,
	})

	search := func(query string, filters ...store.Filter) []store.SpanMatch {
		t.Helper()
		matches, err := s.SearchSpans(ctx, store.SpanSearch{Scope: scope, Query: query, Filters: filters, Limit: 10})
		require.NoError(t, err)
		return matches
	}
	spanIDs := func(matches []store.SpanMatch) []string {
		ids := make([]string, len(matches))
		for i := range matches {
			ids[i] = matches[i].SpanID
		}
		slices.Sort(ids)
		return ids
	}

	declined := search("Declined")
	require.Len(t, declined, 1)
	assert.Equal(t, "pay-123", declined[0].SpanID)
	assert.Equal(t, "tool", declined[0].Type)
	assert.Equal(t, "failed", declined[0].Status)
	assert.Equal(t, testutil.Ptr("card declined by issuer"), declined[0].StatusMessage)
	assert.True(t, declined[0].StartTime.Equal(t0))
	require.NotNil(t, declined[0].Snippet)
	assert.Contains(t, *declined[0].Snippet, "«declined»")

	assert.Equal(t, []string{"llm-1", "pay-123"}, spanIDs(search("card")), "a name")
	assert.Equal(t, []string{"pay-123"}, spanIDs(search("card issuer")), "every word")
	assert.Equal(t, []string{"pay-123"}, spanIDs(search("ay-12")), "a part of a span id")
	assert.Equal(t, []string{"llm-1"}, spanIDs(search("card", store.Filter{Field: store.FieldKind, Op: store.OpEq, Value: "llm"})), "a span filter")
	assert.Equal(t, []string{"pay-123"}, spanIDs(search("card", store.Filter{Field: "trace_status", Op: store.OpEq, Value: "failed"})), "a trace filter")
	assert.Empty(t, search("refund"))
	assert.Empty(t, search(" "), "a blank query finds no span")

	page, err := s.SearchSpans(ctx, store.SpanSearch{Scope: scope, Query: "card", Limit: 1, Offset: 1})
	require.NoError(t, err)
	assert.Len(t, page, 1)
}

// Each field that a trace and a span share, in a span search: the plain name tests the
// span, and the name with the prefix trace_ its trace. Every value of the span differs
// from the one of its trace.
func TestStores_SpanSearchFilters(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
		ProjectID: projectID, TraceID: "t", Name: testutil.Ptr("checkout"), UserID: testutil.Ptr("alice"), Status: "completed",
		StartTime: testutil.Ptr(t0), EndTime: testutil.Ptr(t0.Add(10 * time.Second)),
	})
	for i, span := range []store.UpsertSpanParams{
		{SpanID: "failed", Status: "failed", EndTime: testutil.Ptr(t0.Add(3 * time.Second)), PromptTokens: testutil.Ptr[int64](30), CompletionTokens: testutil.Ptr[int64](3), TotalCost: testutil.Ptr(0.3)},
		{SpanID: "completed", Status: "completed", EndTime: testutil.Ptr(t0.Add(4 * time.Second)), PromptTokens: testutil.Ptr[int64](70), CompletionTokens: testutil.Ptr[int64](7), TotalCost: testutil.Ptr(0.7)},
		{SpanID: "running", Status: "running"},
	} {
		span.ProjectID, span.TraceID, span.Type, span.Level = projectID, trace.ID, "tool", "default"
		span.Name, span.StartTime = "step "+span.SpanID, t0.Add(time.Duration(i+1)*time.Second)
		testutil.UpsertSpan(t, s, &span)
	}
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error { return tx.RollupTrace(ctx, trace.ID) }))

	all := []string{"running", "completed", "failed"} // newest first
	tests := []struct {
		field store.FilterField
		op    store.FilterOp
		value any
		want  []string
	}{
		{"status", store.OpEq, "failed", []string{"failed"}},
		{"status", store.OpEq, "running", []string{"running"}},
		{"trace_status", store.OpEq, "completed", all},
		{"trace_status", store.OpEq, "failed", nil},
		{"name", store.OpContains, "fail", []string{"failed"}},
		{"trace_name", store.OpEq, "checkout", all},
		{"start_time", store.OpGte, t0.Add(2 * time.Second).Format(time.RFC3339), []string{"running", "completed"}},
		{"trace_start_time", store.OpGte, t0.Add(2 * time.Second).Format(time.RFC3339), nil},
		{"duration_ms", store.OpEq, 2000.0, []string{"completed", "failed"}},
		{"trace_duration_ms", store.OpEq, 10000.0, all},
		{"total_cost", store.OpGte, 0.5, []string{"completed"}},
		{"trace_total_cost", store.OpGte, 1.0, all},
		{"tokens_in", store.OpLte, 30.0, []string{"failed"}},
		{"trace_tokens_in", store.OpEq, 100.0, all},
		{"tokens_out", store.OpEq, 7.0, []string{"completed"}},
		{"trace_tokens_out", store.OpEq, 10.0, all},
		{"user_id", store.OpEq, "alice", all},
	}
	for _, tt := range tests {
		matches, err := s.SearchSpans(ctx, store.SpanSearch{
			Scope: store.BoundScope(projectID), Query: "step", Limit: 10,
			Filters: []store.Filter{{Field: tt.field, Op: tt.op, Value: tt.value}},
		})
		require.NoError(t, err, tt.field)
		var got []string
		for i := range matches {
			got = append(got, matches[i].SpanID)
		}
		assert.Equal(t, tt.want, got, "%s %s %v", tt.field, tt.op, tt.value)
	}
}

// Both searches match a part of a word in a span's name and status message, without
// case. A CJK text has no spaces, so a word in it is always a part.
func TestStores_SearchMatchesPartOfAWord(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)
	trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: "t"})
	testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
		ProjectID: projectID, TraceID: trace.ID, SpanID: "s", Name: "查询订单状态", Type: "tool", Status: "failed",
		StatusMessage: testutil.Ptr("ReadTimeoutError: 100% of the reads timed out 请求超时了"), Level: "default", StartTime: t0,
	})
	for query, want := range map[string]int{
		"timeout": 1, "订单": 1, "超时": 1, "100% of": 1, "% of": 1, "0_ of": 0, "refund": 0,
	} {
		traces, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: scope, Query: query, Limit: 10})
		require.NoError(t, err)
		assert.Len(t, traces.Traces, want, "traces for %q", query)
		spans, err := s.SearchSpans(ctx, store.SpanSearch{Scope: scope, Query: query, Limit: 10})
		require.NoError(t, err)
		assert.Len(t, spans, want, "spans for %q", query)
	}
}

// After gives the traces that follow a trace, also when traces have the same start or
// none, and the total of every page.
func TestStores_TracesAfterAPosition(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	for i := range 6 {
		params := store.UpsertTraceParams{ProjectID: projectID, TraceID: fmt.Sprintf("t%d", i)}
		if i > 0 {
			params.StartTime = testutil.Ptr(t0.Add(time.Duration(i/3) * time.Second))
		}
		testutil.UpsertTrace(t, s, &params)
	}
	list := func(limit int32, after *store.TracePosition) store.TraceSearchResult {
		t.Helper()
		result, err := s.ListTracesFiltered(context.Background(), store.TraceFilter{
			Scope: store.BoundScope(projectID), Limit: limit, After: after,
		})
		require.NoError(t, err)
		return result
	}
	all := list(10, nil).Traces
	require.Len(t, all, 6)
	for i := range all {
		startedAt := all[i].ServerReceivedAt
		if all[i].StartTime != nil {
			startedAt = *all[i].StartTime
		}
		page := list(10, &store.TracePosition{StartedAt: startedAt, ID: all[i].ID})
		assert.Equal(t, traceExternalIDs(all[i+1:]), traceExternalIDs(page.Traces))
		assert.Equal(t, int64(6), page.Total)
	}
}

// The kind filter finds each span type under the kind that the API reports for it.
func TestStores_KindFilterMatchesSpanKind(t *testing.T) {
	s := testutil.NewStore(t)
	projectID := testutil.CreateProject(t, s).ID
	for _, spanType := range []string{
		"llm", "tool", "chain", "agent", "retrieval", "embedding", "generation", "evaluator", "guardrail", "default", "workflow",
	} {
		trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: projectID, TraceID: spanType})
		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: projectID, TraceID: trace.ID, SpanID: "s-" + spanType, Name: "step", Type: spanType,
			Status: "completed", Level: "default", StartTime: t0,
		})
		matches, err := s.SearchSpans(context.Background(), store.SpanSearch{
			Scope: store.BoundScope(projectID), Query: "s-" + spanType, Limit: 10,
			Filters: []store.Filter{{Field: store.FieldKind, Op: store.OpEq, Value: store.SpanKind(spanType)}},
		})
		require.NoError(t, err)
		assert.Len(t, matches, 1, spanType)
	}
}
