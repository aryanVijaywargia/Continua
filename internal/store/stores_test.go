package store_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// The tests in this file are the store.Store contract. They run on the store that
// testutil.NewStore selects, and CI runs them on both (#451, #452).

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// A name that another project has gives ErrProjectNameTaken, on create and on rename.
func TestStores_ProjectWritesReportTakenName(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	taken := testutil.CreateProject(t, s).Name

	_, err := s.CreateProject(ctx, taken)
	require.ErrorIs(t, err, store.ErrProjectNameTaken)

	other := testutil.CreateProject(t, s)
	_, err = s.UpdateProject(ctx, other.ID, taken)
	require.ErrorIs(t, err, store.ErrProjectNameTaken)
}

// GetProjectByName finds a project by its name, and creates none for a new name.
func TestStores_GetProjectByName(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	project := testutil.CreateProject(t, s)

	found, err := s.GetProjectByName(ctx, project.Name)
	require.NoError(t, err)
	assert.Equal(t, project.ID, found.ID)

	missing := testutil.UniqueID("missing-project")
	_, err = s.GetProjectByName(ctx, missing)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = s.GetProjectByName(ctx, missing)
	require.ErrorIs(t, err, store.ErrNotFound, "a lookup must not create the project")
}

// Parallel first requests for a new project name must create one project, and every
// caller must get it back.
func TestStores_GetOrCreateProjectByNameCreatesOneProjectUnderConcurrency(t *testing.T) {
	const callers = 16
	s := testutil.NewStore(t)
	if pgStore, ok := s.(*pg.Store); ok {
		s = pg.New(connectedPool(t, pgStore.Pool(), callers))
	}
	ctx := context.Background()
	name := testutil.UniqueID("parallel-project")

	ids := make([]uuid.UUID, callers)
	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			<-start
			project, err := s.GetOrCreateProjectByName(ctx, name)
			ids[i], errs[i] = project.ID, err
		})
	}
	close(start)
	wg.Wait()

	for i := range callers {
		require.NoError(t, errs[i])
		assert.Equal(t, ids[0], ids[i], "caller %d got another project", i)
	}
	again, err := s.GetOrCreateProjectByName(ctx, name)
	require.NoError(t, err)
	assert.Equal(t, ids[0], again.ID)
}

// connectedPool returns a pool on the database of base that already holds size open
// connections, so that size callers reach Postgres at the same time instead of queueing
// behind connection setup.
func connectedPool(t *testing.T, base *pgxpool.Pool, size int32) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(base.Config().ConnString())
	require.NoError(t, err)
	cfg.MaxConns = size
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	conns := make([]*pgxpool.Conn, size)
	for i := range conns {
		conns[i], err = pool.Acquire(ctx)
		require.NoError(t, err)
	}
	for _, conn := range conns {
		conn.Release()
	}
	return pool
}

// TryLock has one holder until unlock, and a second unlock does nothing.
func TestStores_TryLockHasOneHolder(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	key := int64(uuid.New().ID())

	unlock, locked, err := s.TryLock(ctx, key)
	require.NoError(t, err)
	require.True(t, locked)
	_, lockedAgain, err := s.TryLock(ctx, key)
	require.NoError(t, err)
	assert.False(t, lockedAgain, "a second holder must not get the lock")

	unlock()
	unlock()
	relock, locked, err := s.TryLock(ctx, key)
	require.NoError(t, err)
	require.True(t, locked, "unlock must free the lock")
	relock()
}

// seeded is what seedTrace wrote.
type seeded struct {
	session              store.Session
	traceID, rootSpanID  uuid.UUID
	traceExternalID      string
	start, end, rootEnds time.Time
}

// seedTrace writes, as ingest does, a session with a completed trace of a root span and
// a failed child span with an event.
func seedTrace(t *testing.T, s store.Store, projectID uuid.UUID) seeded {
	t.Helper()
	ctx := context.Background()
	seed := seeded{traceExternalID: testutil.UniqueID("trace"), start: t0, end: t0.Add(2500 * time.Millisecond)}
	seed.rootEnds = t0.Add(time.Second)
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		var err error
		seed.session, err = tx.UpsertSessionContext(ctx, projectID, "checkout-42", store.SessionContextParams{
			Name:     testutil.Ptr("Checkout"),
			UserID:   testutil.Ptr("user-7"),
			UserName: testutil.Ptr("Ada"),
			Metadata: map[string]any{"plan": "pro"},
		})
		if err != nil {
			return err
		}
		trace, err := tx.UpsertTrace(ctx, &store.UpsertTraceParams{
			ProjectID: projectID, SessionID: &seed.session.ID, TraceID: seed.traceExternalID,
			Name: testutil.Ptr("checkout"), UserID: testutil.Ptr("user-7"), Tags: []string{"a", "b"},
			Metadata: json.RawMessage(`{"k":"v"}`), Input: json.RawMessage(`{"q":1}`),
			Status: "completed", StartTime: &seed.start, EndTime: &seed.end,
		})
		if err != nil {
			return err
		}
		seed.traceID = trace.ID
		for _, span := range []store.UpsertSpanParams{
			{
				SpanID: "root", Name: "plan", Type: "llm", Status: "completed", StartTime: t0, EndTime: &seed.rootEnds,
				Input: json.RawMessage(`{"prompt":"hi"}`), Model: testutil.Ptr("m-1"),
				PromptTokens: testutil.Ptr[int64](10), CompletionTokens: testutil.Ptr[int64](5), TotalCost: testutil.Ptr(0.25),
			},
			{
				SpanID: "child", ParentSpanID: testutil.Ptr("root"), Name: "tool", Type: "tool", Status: "failed",
				StartTime: t0.Add(time.Second), TotalCost: testutil.Ptr(0.5),
			},
		} {
			span.ProjectID, span.TraceID, span.Level = projectID, trace.ID, "default"
			if err := tx.UpsertSpan(ctx, &span); err != nil {
				return err
			}
		}
		if _, err := tx.InsertSpanEvent(ctx, &store.InsertSpanEventParams{
			ProjectID: projectID, TraceID: trace.ID, SpanID: "child", EventType: "error", Level: "error",
			EventTs: &seed.end, Message: testutil.Ptr("boom"), Payload: json.RawMessage(`{"code":7}`),
		}); err != nil {
			return err
		}
		return tx.RollupTrace(ctx, trace.ID)
	}))
	spans, err := s.ListSpanSummariesByTrace(ctx, store.BoundScope(projectID), seed.traceID)
	require.NoError(t, err)
	require.Len(t, spans, 2)
	seed.rootSpanID = spans[0].ID
	return seed
}

// What ingest writes reads back through every read, in its own project only.
func TestStores_WrittenRowsReadBackInTheirProjectOnly(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID, otherID := testutil.CreateProject(t, s).ID, testutil.CreateProject(t, s).ID
	seed := seedTrace(t, s, projectID)
	other := seedTrace(t, s, otherID)
	scope := store.BoundScope(projectID)

	trace, err := s.GetTrace(ctx, scope, seed.traceID)
	require.NoError(t, err)
	assert.Equal(t, seed.traceExternalID, trace.TraceID)
	assert.Equal(t, testutil.Ptr("checkout-42"), trace.SessionExternalID)
	assert.Equal(t, []string{"a", "b"}, trace.Tags)
	assert.JSONEq(t, `{"k":"v"}`, string(trace.Metadata))
	assert.True(t, seed.start.Equal(*trace.StartTime))
	assert.Equal(t, testutil.Ptr[int32](2), trace.TotalSpans)
	assert.Equal(t, int64(10), trace.TotalTokensIn)
	assert.Equal(t, int64(5), trace.TotalTokensOut)
	assert.Equal(t, testutil.Ptr(0.75), trace.TotalCost)
	assert.Equal(t, testutil.Ptr[int32](1), trace.ErrorCount)
	assert.Equal(t, testutil.Ptr[int64](2500), trace.DurationMs)

	traces, err := s.ListTraces(ctx, scope, 10, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{seed.traceID}, traceIDs(traces))
	traces, err = s.ListTracesBySession(ctx, scope, seed.session.ID, 10, 0, store.SortDirectionAsc)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{seed.traceID}, traceIDs(traces))
	// Both projects have a trace and a session that match the query, so a count that
	// left the scope would show.
	filtered, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: scope, Query: "checkout", Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{seed.traceID}, traceIDs(filtered.Traces))
	assert.Equal(t, int64(1), filtered.Total)
	count, err := s.CountTraces(ctx, scope)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)

	spans, err := s.ListSpanSummariesByTrace(ctx, scope, seed.traceID)
	require.NoError(t, err)
	assert.Equal(t, []string{"root", "child"}, []string{spans[0].SpanID, spans[1].SpanID})
	assert.True(t, spans[0].HasInput)
	payload, err := s.GetSpanPayload(ctx, scope, seed.traceID, seed.rootSpanID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"prompt":"hi"}`, string(payload.Input))
	events, err := s.ListSpanEventsByTrace(ctx, scope, seed.traceID)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.JSONEq(t, `{"code":7}`, string(events[0].Payload))

	session, err := s.GetSessionWithTraceCount(ctx, scope, seed.session.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), session.TraceCount)
	assert.JSONEq(t, `{"plan":"pro","user_name":"Ada"}`, string(session.Metadata))
	sessions, err := s.ListSessionsWithTraceCount(ctx, scope, 10, 0)
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{seed.session.ID}, sessionIDs(sessions))
	assert.Equal(t, int64(1), sessions[0].TraceCount)
	sessionResult, err := s.ListSessionsFiltered(ctx, store.SessionFilter{Scope: scope, Query: "checkout", Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{seed.session.ID}, sessionIDs(sessionResult.Sessions))
	assert.Equal(t, int64(1), sessionResult.Sessions[0].TraceCount)
	assert.Equal(t, int64(1), sessionResult.Total)

	summary, err := s.GetSessionNarrativeSummary(ctx, projectID, seed.session.ID)
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 1, 10, 5}, []int64{summary.TotalTraceCount, summary.CompletedTraceCount, summary.TotalTokensIn, summary.TotalTokensOut})
	assert.Equal(t, testutil.Ptr(0.75), summary.TotalCostUsd)
	compared, err := s.GetSessionCompareTraces(ctx, projectID, seed.session.ID, seed.traceID, seed.traceID)
	require.NoError(t, err)
	assert.Equal(t, testutil.Ptr[int64](2500), compared.Baseline.DurationMs)
	assert.Equal(t, testutil.Ptr(1), compared.Baseline.ErrorCount)
	assert.Equal(t, testutil.Ptr[float32](0.75), compared.Baseline.TotalCostUsd)

	// The other project's rows are not in this scope.
	_, err = s.GetTrace(ctx, scope, other.traceID)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = s.GetSpanPayload(ctx, scope, other.traceID, other.rootSpanID)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = s.GetSessionWithTraceCount(ctx, scope, other.session.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = s.GetSessionNarrativeSummary(ctx, projectID, other.session.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = s.GetSessionCompareTraces(ctx, projectID, other.session.ID, other.traceID, other.traceID)
	require.ErrorIs(t, err, store.ErrNotFound)
	spans, err = s.ListSpanSummariesByTrace(ctx, scope, other.traceID)
	require.NoError(t, err)
	assert.Empty(t, spans)
	events, err = s.ListSpanEventsByTrace(ctx, scope, other.traceID)
	require.NoError(t, err)
	assert.Empty(t, events)
	traces, err = s.ListTracesBySession(ctx, scope, other.session.ID, 10, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	assert.Empty(t, traces)
	count, err = s.CountTracesBySession(ctx, scope, other.session.ID)
	require.NoError(t, err)
	assert.Zero(t, count)
	count, err = s.CountSessions(ctx, scope)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
}

// traceSeed is a trace of the search tests, started at t0 plus offset.
type traceSeed struct {
	traceID, name, user, status string
	offset, duration            time.Duration // no end time when duration is 0
	inSession                   bool
	spanName                    string
}

var searchTraces = []traceSeed{
	{traceID: "t5", name: "checkout cart", user: "erin", status: "completed", offset: -time.Minute, duration: 10 * time.Millisecond},
	{traceID: "checkout-flow", name: "Checkout Flow", user: "alice", status: "completed", duration: 5 * time.Second, inSession: true},
	{traceID: "refund", name: "refund 50%", user: "bob", status: "failed", offset: time.Minute, duration: 100 * time.Millisecond},
	{traceID: "xzy-search", name: "search", user: "carol", status: "running", offset: 2 * time.Minute, spanName: "checkout helper"},
	{traceID: "x_y", name: "500 items", user: "dave", status: "ok", offset: 3 * time.Minute, duration: time.Minute},
}

// The trace search: filters, and a query matched as an escaped substring and ranked
// by where it matches (#381).
func TestStores_ListTracesFiltered(t *testing.T) {
	s, exec := testutil.NewStoreAndExec(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)
	var sessionID uuid.UUID
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		session, err := tx.UpsertSessionContext(ctx, projectID, "sess-alpha", store.SessionContextParams{})
		sessionID = session.ID
		if err != nil {
			return err
		}
		for _, seed := range searchTraces {
			params := &store.UpsertTraceParams{
				ProjectID: projectID, TraceID: seed.traceID, Name: &seed.name, UserID: &seed.user,
				Status: seed.status, StartTime: testutil.Ptr(t0.Add(seed.offset)),
			}
			if seed.duration > 0 {
				params.EndTime = testutil.Ptr(t0.Add(seed.offset + seed.duration))
			}
			if seed.inSession {
				params.SessionID = &sessionID
			}
			trace, err := tx.UpsertTrace(ctx, params)
			if err != nil {
				return err
			}
			if seed.spanName != "" {
				if err := tx.UpsertSpan(ctx, &store.UpsertSpanParams{
					ProjectID: projectID, TraceID: trace.ID, SpanID: "s", Name: seed.spanName,
					Type: "default", Status: "running", Level: "default", StartTime: t0,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	}))
	runID := uuid.New()
	exec("UPDATE traces SET engine_run_id = $1 WHERE trace_id = 'refund' AND project_id = $2", runID.String(), projectID.String())

	tests := []struct {
		name   string
		filter store.TraceFilter
		want   []string
	}{
		{"newest first", store.TraceFilter{}, []string{"x_y", "xzy-search", "refund", "checkout-flow", "t5"}},
		{"oldest first", store.TraceFilter{SortDir: store.SortDirectionAsc}, []string{"t5", "checkout-flow", "refund", "xzy-search", "x_y"}},
		{"a blank query is no query", store.TraceFilter{Query: " \t"}, []string{"x_y", "xzy-search", "refund", "checkout-flow", "t5"}},
		// A trace that matches through a span only ranks after the traces that match
		// themselves, though it is the newest.
		{"a trace match outranks a span match", store.TraceFilter{Query: "CHECKOUT"}, []string{"checkout-flow", "t5", "xzy-search"}},
		{"user id", store.TraceFilter{Query: "carol"}, []string{"xzy-search"}},
		{"session external id", store.TraceFilter{Query: "sess-alpha"}, []string{"checkout-flow"}},
		{"% matches only itself", store.TraceFilter{Query: "50%"}, []string{"refund"}},
		{"_ matches only itself", store.TraceFilter{Query: "x_y"}, []string{"x_y"}},
		{"completed includes ok", store.TraceFilter{Status: "completed"}, []string{"x_y", "checkout-flow", "t5"}},
		{"status is case-insensitive", store.TraceFilter{Status: "FAILED"}, []string{"refund"}},
		{"running", store.TraceFilter{Status: "running"}, []string{"xzy-search"}},
		{"has errors", store.TraceFilter{HasErrors: testutil.Ptr(true)}, []string{"refund"}},
		{"a running trace lasts until now", store.TraceFilter{MinDurationMs: testutil.Ptr[int64](1000)}, []string{"x_y", "xzy-search", "checkout-flow"}},
		{
			"start time range",
			store.TraceFilter{StartTimeFrom: testutil.Ptr(t0.Add(time.Minute)), StartTimeTo: testutil.Ptr(t0.Add(2 * time.Minute))},
			[]string{"xzy-search", "refund"},
		},
		{"user filter", store.TraceFilter{UserID: "alice"}, []string{"checkout-flow"}},
		{"session filter", store.TraceFilter{SessionID: &sessionID}, []string{"checkout-flow"}},
		{"engine runs only", store.TraceFilter{EngineOnly: true}, []string{"refund"}},
		{"engine run", store.TraceFilter{EngineRunID: &runID}, []string{"refund"}},
		{"another engine run", store.TraceFilter{EngineRunID: testutil.Ptr(uuid.New())}, []string{}},
		{"query and filter", store.TraceFilter{Query: "checkout", Status: "completed"}, []string{"checkout-flow", "t5"}},
	}
	for _, tt := range tests {
		tt.filter.Scope, tt.filter.Limit = scope, 10
		result, err := s.ListTracesFiltered(ctx, tt.filter)
		require.NoError(t, err, tt.name)
		assert.Equal(t, tt.want, traceExternalIDs(result.Traces), tt.name)
		assert.Equal(t, int64(len(tt.want)), result.Total, tt.name)
	}

	page, err := s.ListTracesFiltered(ctx, store.TraceFilter{Scope: scope, Limit: 2, Offset: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"xzy-search", "refund"}, traceExternalIDs(page.Traces))
	assert.Equal(t, int64(5), page.Total)
}

// The session search: sort orders, filters, and a query matched as an escaped
// substring and ranked by where it matches (#381).
func TestStores_ListSessionsFiltered(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID
	scope := store.BoundScope(projectID)
	// One transaction per session, so that each is created after the one before.
	ids := map[string]uuid.UUID{}
	for _, seed := range []struct{ externalID, userID string }{
		{"alpha-1", "u-1"}, {"beta", "alpha"}, {"alpha", "u-3"}, {"x_y", "u-4"}, {"xzy", "u-5"},
	} {
		require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
			session, err := tx.UpsertSessionContext(ctx, projectID, seed.externalID, store.SessionContextParams{UserID: &seed.userID})
			ids[seed.externalID] = session.ID
			return err
		}))
	}
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		for i, externalID := range []string{"alpha-1", "alpha-1", "alpha"} {
			if _, err := tx.UpsertTrace(ctx, &store.UpsertTraceParams{
				ProjectID: projectID, SessionID: testutil.Ptr(ids[externalID]), TraceID: string(rune('a' + i)), Status: "running",
			}); err != nil {
				return err
			}
		}
		return nil
	}))

	tests := []struct {
		name   string
		filter store.SessionFilter
		want   []string
	}{
		{"newest first", store.SessionFilter{}, []string{"xzy", "x_y", "alpha", "beta", "alpha-1"}},
		{"oldest first", store.SessionFilter{SortDir: store.SortDirectionAsc}, []string{"alpha-1", "beta", "alpha", "x_y", "xzy"}},
		{"most traces first", store.SessionFilter{SortBy: store.SessionSortByTraceCount}, []string{"alpha-1", "alpha", "xzy", "x_y", "beta"}},
		{
			"fewest traces first, then newest", store.SessionFilter{SortBy: store.SessionSortByTraceCount, SortDir: store.SortDirectionAsc},
			[]string{"xzy", "x_y", "beta", "alpha", "alpha-1"},
		},
		// An equal external id, then an equal user id, then an external id that starts
		// with the query.
		{"ranked by where the query matches", store.SessionFilter{Query: "ALPHA"}, []string{"alpha", "beta", "alpha-1"}},
		{"the session id", store.SessionFilter{Query: ids["beta"].String()}, []string{"beta"}},
		{"_ matches only itself", store.SessionFilter{Query: "x_y"}, []string{"x_y"}},
		{"user filter", store.SessionFilter{UserID: "alpha"}, []string{"beta"}},
	}
	for _, tt := range tests {
		tt.filter.Scope, tt.filter.Limit = scope, 10
		result, err := s.ListSessionsFiltered(ctx, tt.filter)
		require.NoError(t, err, tt.name)
		assert.Equal(t, tt.want, sessionExternalIDs(result.Sessions), tt.name)
		assert.Equal(t, int64(len(tt.want)), result.Total, tt.name)
	}

	page, err := s.ListSessionsFiltered(ctx, store.SessionFilter{Scope: scope, Limit: 2, Offset: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"x_y", "alpha"}, sessionExternalIDs(page.Sessions))
	assert.Equal(t, int64(5), page.Total)
}

func traceIDs(traces []store.TraceRead) []uuid.UUID {
	ids := make([]uuid.UUID, len(traces))
	for i := range traces {
		ids[i] = traces[i].ID
	}
	return ids
}

func traceExternalIDs(traces []store.TraceRead) []string {
	ids := make([]string, len(traces))
	for i := range traces {
		ids[i] = traces[i].TraceID
	}
	return ids
}

func sessionIDs(sessions []store.SessionWithCount) []uuid.UUID {
	ids := make([]uuid.UUID, len(sessions))
	for i := range sessions {
		ids[i] = sessions[i].ID
	}
	return ids
}

func sessionExternalIDs(sessions []store.SessionWithCount) []string {
	ids := make([]string, len(sessions))
	for i := range sessions {
		ids[i] = sessions[i].ExternalID
	}
	return ids
}

// ListProjects sets LastTraceAt to the start time of the project's newest trace, and
// leaves it nil for a project with no trace (#704).
func TestStores_ListProjectsReportsLastTraceAt(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	empty := testutil.CreateProject(t, s)
	withTrace := testutil.CreateProject(t, s)
	seedTrace(t, s, withTrace.ID)
	later := t0.Add(time.Hour)
	upsertTrace(t, s, withTrace.ID, &later)
	upsertTrace(t, s, withTrace.ID, &t0)
	// A trace with no start time sorts by the time the server received it.
	noStart := testutil.CreateProject(t, s)
	beforeReceive := time.Now().Add(-time.Second)
	upsertTrace(t, s, noStart.ID, nil)

	projects, err := s.ListProjects(ctx, 500, 0)
	require.NoError(t, err)
	byID := make(map[uuid.UUID]store.Project, len(projects))
	for _, project := range projects {
		byID[project.ID] = project
	}
	require.Contains(t, byID, empty.ID)
	assert.Nil(t, byID[empty.ID].LastTraceAt)
	require.NotNil(t, byID[withTrace.ID].LastTraceAt)
	assert.True(t, later.Equal(*byID[withTrace.ID].LastTraceAt), "got %v", byID[withTrace.ID].LastTraceAt)
	require.NotNil(t, byID[noStart.ID].LastTraceAt)
	assert.True(t, byID[noStart.ID].LastTraceAt.After(beforeReceive), "got %v", byID[noStart.ID].LastTraceAt)
}

// upsertTrace writes a completed trace with the start time, as ingest does.
func upsertTrace(t *testing.T, s store.Store, projectID uuid.UUID, start *time.Time) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		_, err := tx.UpsertTrace(ctx, &store.UpsertTraceParams{
			ProjectID: projectID, TraceID: testutil.UniqueID("trace"), Status: "completed", StartTime: start,
		})
		return err
	}))
}
