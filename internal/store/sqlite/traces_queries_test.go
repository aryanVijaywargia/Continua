package sqlite_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/testutil"
)

// traceParams is a trace with only the required fields, written at now.
func traceParams(projectID uuid.UUID, traceID string, now int64) platformsqlite.UpsertTraceParams {
	return platformsqlite.UpsertTraceParams{
		ID: newID(), ProjectID: projectID, TraceID: traceID, Status: "running", Now: now,
	}
}

func upsertTrace(t *testing.T, q *platformsqlite.Queries, params platformsqlite.UpsertTraceParams) platformsqlite.Trace {
	t.Helper()
	trace, err := q.UpsertTrace(context.Background(), params)
	require.NoError(t, err)
	return trace
}

func TestUpsertTraceInserts(t *testing.T) {
	t.Parallel()
	q, _ := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	sessionID := createSession(t, q, projectID, "s", t0).ID
	params := platformsqlite.UpsertTraceParams{
		ID: newID(), ProjectID: projectID, SessionID: &sessionID, TraceID: "t", Name: testutil.Ptr("n"),
		UserID: testutil.Ptr("u"), Tags: testutil.Ptr(`["a"]`), Environment: testutil.Ptr("e"),
		Release: testutil.Ptr("r"), Metadata: testutil.Ptr(`{"k":1}`), Input: testutil.Ptr(`"in"`),
		Output: testutil.Ptr(`"out"`), Status: "completed", StartTime: testutil.Ptr(t0 - 5),
		EndTime: testutil.Ptr(t0 - 1), NameSource: 1, Now: t0,
	}

	assert.Equal(t, platformsqlite.Trace{
		ID: params.ID, ProjectID: projectID, SessionID: &sessionID, TraceID: "t", Name: params.Name,
		NameSource: 1, UserID: params.UserID, Tags: params.Tags, Environment: params.Environment,
		Release: params.Release, Metadata: params.Metadata, Input: params.Input, Output: params.Output,
		Status: "completed", StartTime: params.StartTime, EndTime: params.EndTime,
		ServerReceivedAt: t0, CreatedAt: t0, UpdatedAt: t0, Version: testutil.Ptr(int64(1)),
		TotalSpans: testutil.Ptr(int64(0)), TotalCost: testutil.Ptr(0.0), ErrorCount: testutil.Ptr(int64(0)),
	}, upsertTrace(t, q, params))

	// A write with an earlier clock keeps the later updated_at, as the span triggers do.
	again := traceParams(projectID, "t", t0-10)
	got := upsertTrace(t, q, again)
	assert.Equal(t, []any{t0, int64(2)}, []any{got.UpdatedAt, *got.Version})
}

// TestUpsertTraceMerges covers each merge rule of UpsertTrace: the first upsert stores
// a trace, the second merges into it, and field reads the column the rule is about.
func TestUpsertTraceMerges(t *testing.T) {
	t.Parallel()
	q, _ := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	first, second := createSession(t, q, projectID, "first", t0).ID, createSession(t, q, projectID, "second", t0).ID
	type params = platformsqlite.UpsertTraceParams
	named := func(name string, source int64) func(*params) {
		return func(p *params) { p.Name, p.NameSource = &name, source }
	}
	str := testutil.Ptr[string]
	at := testutil.Ptr[int64]

	tests := []struct {
		name          string
		stored, patch func(*params)
		field         func(platformsqlite.Trace) any
		want          any
	}{
		{
			"a session files a trace that has none", func(*params) {}, func(p *params) { p.SessionID = &second },
			func(tr platformsqlite.Trace) any { return tr.SessionID }, &second,
		},
		{
			"a trace keeps its first session", func(p *params) { p.SessionID = &first }, func(p *params) { p.SessionID = &second },
			func(tr platformsqlite.Trace) any { return tr.SessionID }, &first,
		},
		{"a name fills no name", func(*params) {}, named("root span", 2), nameOf, "root span/2"},
		{"a stronger derived name replaces", named("fallback", 2), named("workflow", 1), nameOf, "workflow/1"},
		{"a weaker derived name does not", named("workflow", 1), named("fallback", 2), nameOf, "workflow/1"},
		{"a producer name replaces any", named("workflow", 1), named("producer", 0), nameOf, "producer/0"},
		{"a derived name does not replace a producer name", named("producer", 0), named("workflow", 1), nameOf, "producer/0"},
		{"no name keeps the name", named("producer", 0), func(*params) {}, nameOf, "producer/0"},
		{
			"a value replaces", func(p *params) { p.UserID = str("old") }, func(p *params) { p.UserID = str("new") },
			func(tr platformsqlite.Trace) any { return *tr.UserID }, "new",
		},
		{
			"no value keeps the value", func(p *params) { p.Environment, p.Release, p.Input, p.Output = str("e"), str("r"), str("1"), str("2") },
			func(*params) {},
			func(tr platformsqlite.Trace) any {
				return []string{*tr.Environment, *tr.Release, *tr.Input, *tr.Output}
			},
			[]string{"e", "r", "1", "2"},
		},
		{
			"tags replace", func(p *params) { p.Tags = str(`["a"]`) }, func(p *params) { p.Tags = str(`["b"]`) },
			func(tr platformsqlite.Trace) any { return *tr.Tags }, `["b"]`,
		},
		{
			"empty tags keep the tags", func(p *params) { p.Tags = str(`["a"]`) }, func(p *params) { p.Tags = str(`[]`) },
			func(tr platformsqlite.Trace) any { return *tr.Tags }, `["a"]`,
		},
		{
			"no tags keep the tags", func(p *params) { p.Tags = str(`["a"]`) }, func(*params) {},
			func(tr platformsqlite.Trace) any { return *tr.Tags }, `["a"]`,
		},
		{"a failed trace stays failed", status("failed"), status("completed"), statusOf, "failed"},
		{"an error trace stays error", status("error"), status("ok"), statusOf, "error"},
		{"running does not reopen a trace", status("completed"), status("running"), statusOf, "completed"},
		{"a status settles a running trace", status("running"), status("completed"), statusOf, "completed"},
		{
			"the earliest start wins", func(p *params) { p.StartTime = at(t0 + 5) }, func(p *params) { p.StartTime = at(t0 + 2) },
			func(tr platformsqlite.Trace) any { return *tr.StartTime }, t0 + 2,
		},
		{
			"a start fills no start", func(*params) {}, func(p *params) { p.StartTime = at(t0 + 2) },
			func(tr platformsqlite.Trace) any { return *tr.StartTime }, t0 + 2,
		},
		{
			"no start keeps the start", func(p *params) { p.StartTime = at(t0 + 5) }, func(*params) {},
			func(tr platformsqlite.Trace) any { return *tr.StartTime }, t0 + 5,
		},
		{
			"the latest end wins", func(p *params) { p.EndTime = at(t0 + 5) }, func(p *params) { p.EndTime = at(t0 + 2) },
			func(tr platformsqlite.Trace) any { return *tr.EndTime }, t0 + 5,
		},
		{
			"an end fills no end", func(*params) {}, func(p *params) { p.EndTime = at(t0 + 2) },
			func(tr platformsqlite.Trace) any { return *tr.EndTime }, t0 + 2,
		},
		{
			"no end keeps the end", func(p *params) { p.EndTime = at(t0 + 5) }, func(*params) {},
			func(tr platformsqlite.Trace) any { return *tr.EndTime }, t0 + 5,
		},
	}
	for _, tt := range tests {
		stored := traceParams(projectID, tt.name, t0)
		tt.stored(&stored)
		before := upsertTrace(t, q, stored)
		patch := traceParams(projectID, tt.name, t0+1)
		tt.patch(&patch)
		after := upsertTrace(t, q, patch)

		assert.Equal(t, tt.want, tt.field(after), tt.name)
		// The second upsert updates the stored row: same id and insert times, a new
		// updated_at and the next version.
		assert.Equal(t, []any{before.ID, t0, t0, t0 + 1, int64(2)},
			[]any{after.ID, after.CreatedAt, after.ServerReceivedAt, after.UpdatedAt, *after.Version}, tt.name)
	}
}

func nameOf(tr platformsqlite.Trace) any {
	if tr.Name == nil {
		return nil
	}
	return fmt.Sprintf("%s/%d", *tr.Name, tr.NameSource)
}

func statusOf(tr platformsqlite.Trace) any { return tr.Status }

func status(s string) func(*platformsqlite.UpsertTraceParams) {
	return func(p *platformsqlite.UpsertTraceParams) { p.Status = s }
}

// TestUpsertTraceMergesMetadata checks that the merge gives what Postgres gives for
// `stored || incoming`, except for a stored NULL, which Postgres keeps (see traces.sql).
func TestUpsertTraceMergesMetadata(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, db := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID

	tests := []struct {
		name         string
		stored, in   *string
		wantMetadata *string
	}{
		{
			"the incoming keys win, with the whole value", testutil.Ptr(`{"a":1,"o":{"x":1}}`),
			testutil.Ptr(`{"o":{"y":2},"b":null}`), testutil.Ptr(`{"a":1,"o":{"y":2},"b":null}`),
		},
		{
			"values keep their JSON text", testutil.Ptr(`{"t":true}`),
			testutil.Ptr(`{"f":false,"big":12345678901234567890,"x":0.30000000000000004}`),
			testutil.Ptr(`{"t":true,"f":false,"big":12345678901234567890,"x":0.30000000000000004}`),
		},
		{"no metadata keeps the metadata", testutil.Ptr(`{"a":1}`), nil, testutil.Ptr(`{"a":1}`)},
		{"no metadata keeps NULL", nil, nil, nil},
		{"metadata fills a stored NULL", nil, testutil.Ptr(`{"a":1}`), testutil.Ptr(`{"a":1}`)},
	}
	for _, tt := range tests {
		stored := traceParams(projectID, tt.name, t0)
		stored.Metadata = tt.stored
		upsertTrace(t, q, stored)
		patch := traceParams(projectID, tt.name, t0+1)
		patch.Metadata = tt.in

		got := upsertTrace(t, q, patch)
		if tt.wantMetadata == nil {
			assert.Nil(t, got.Metadata, tt.name)
			continue
		}
		require.NotNil(t, got.Metadata, tt.name)
		assertJSONEqual(t, *tt.wantMetadata, *got.Metadata)
	}

	// The merge result passes the metadata CHECK (json_valid).
	var invalid int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM traces WHERE NOT json_valid(metadata)").Scan(&invalid))
	assert.Zero(t, invalid)
}

func TestTraceReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	otherID := createProject(t, q, "o", t0).ID
	session := createSession(t, q, projectID, "s", t0)

	// The list order is COALESCE(start_time, server_received_at), then id. b and c tie
	// on it, and c has the larger id: uuid.NewV7 is monotonic within a process.
	write := func(traceID string, startTime *int64, now int64, sessionID *uuid.UUID) platformsqlite.Trace {
		params := traceParams(projectID, traceID, now)
		params.StartTime, params.SessionID = startTime, sessionID
		return upsertTrace(t, q, params)
	}
	a := write("a", testutil.Ptr(t0+10), t0+100, &session.ID)
	b := write("b", nil, t0+20, nil)
	c := write("c", testutil.Ptr(t0+20), t0+200, &session.ID)
	elsewhere := traceParams(otherID, "a", t0)
	upsertTrace(t, q, elsewhere)
	sessionName := &session.ExternalID

	got, err := q.GetTrace(ctx, platformsqlite.GetTraceParams{ID: a.ID, ProjectID: projectID})
	require.NoError(t, err)
	assert.Equal(t, platformsqlite.GetTraceRow{Trace: a, SessionExternalID: sessionName}, got)
	got, err = q.GetTrace(ctx, platformsqlite.GetTraceParams{ID: b.ID, ProjectID: projectID})
	require.NoError(t, err)
	assert.Equal(t, platformsqlite.GetTraceRow{Trace: b}, got, "a trace with no session has no session external id")
	_, err = q.GetTrace(ctx, platformsqlite.GetTraceParams{ID: a.ID, ProjectID: otherID})
	assert.ErrorIs(t, err, sql.ErrNoRows, "another project's scope does not read the trace")

	byExternalID, err := q.GetTraceByExternalID(ctx, platformsqlite.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: "c"})
	require.NoError(t, err)
	assert.Equal(t, c, byExternalID)
	id, err := q.LockTraceUUID(ctx, platformsqlite.LockTraceUUIDParams{ProjectID: projectID, TraceID: "b"})
	require.NoError(t, err)
	assert.Equal(t, b.ID, id)
	_, err = q.LockTraceUUID(ctx, platformsqlite.LockTraceUUIDParams{ProjectID: projectID, TraceID: "missing"})
	assert.ErrorIs(t, err, sql.ErrNoRows)

	desc := []platformsqlite.ListTracesRow{{Trace: c, SessionExternalID: sessionName}, {Trace: b}, {Trace: a, SessionExternalID: sessionName}}
	pages := []struct{ limit, offset int64 }{{10, 0}, {2, 0}, {2, 2}, {10, 3}}
	for _, page := range pages {
		want := desc[min(page.offset, 3):min(page.offset+page.limit, 3)]
		list, err := q.ListTraces(ctx, platformsqlite.ListTracesParams{ProjectID: projectID, Limit: page.limit, Offset: page.offset})
		require.NoError(t, err)
		assert.Equal(t, want, list, "desc %+v", page)

		asc, err := q.ListTracesAsc(ctx, platformsqlite.ListTracesAscParams{ProjectID: projectID, Limit: page.limit, Offset: page.offset})
		require.NoError(t, err)
		assert.Equal(t, reversed(desc)[min(page.offset, 3):min(page.offset+page.limit, 3)], ascRows(asc), "asc %+v", page)
	}

	bySession, err := q.ListTracesBySession(ctx, platformsqlite.ListTracesBySessionParams{
		SessionID: &session.ID, ProjectID: projectID, Limit: 10,
	})
	require.NoError(t, err)
	assert.Equal(t, []platformsqlite.ListTracesBySessionRow{
		{Trace: c, SessionExternalID: sessionName}, {Trace: a, SessionExternalID: sessionName},
	}, bySession)
	bySessionAsc, err := q.ListTracesBySessionAsc(ctx, platformsqlite.ListTracesBySessionAscParams{
		SessionID: &session.ID, ProjectID: projectID, Limit: 1, Offset: 1,
	})
	require.NoError(t, err)
	assert.Equal(t, []platformsqlite.ListTracesBySessionAscRow{{Trace: c, SessionExternalID: sessionName}}, bySessionAsc)
	none, err := q.ListTracesBySession(ctx, platformsqlite.ListTracesBySessionParams{
		SessionID: &session.ID, ProjectID: otherID, Limit: 10,
	})
	require.NoError(t, err)
	assert.Empty(t, none)

	count, err := q.CountTraces(ctx, projectID)
	require.NoError(t, err)
	assert.Equal(t, int64(3), count)
	count, err = q.CountTracesBySession(ctx, platformsqlite.CountTracesBySessionParams{SessionID: &session.ID, ProjectID: projectID})
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)
}

func reversed(rows []platformsqlite.ListTracesRow) []platformsqlite.ListTracesRow {
	out := make([]platformsqlite.ListTracesRow, len(rows))
	for i, row := range rows {
		out[len(rows)-1-i] = row
	}
	return out
}

func ascRows(rows []platformsqlite.ListTracesAscRow) []platformsqlite.ListTracesRow {
	out := make([]platformsqlite.ListTracesRow, len(rows))
	for i, row := range rows {
		out[i] = platformsqlite.ListTracesRow(row)
	}
	return out
}

func TestListTraceSessionExternalIDs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	otherID := createProject(t, q, "o", t0).ID
	for _, p := range []uuid.UUID{projectID, otherID} {
		session := createSession(t, q, p, "s-"+p.String()[:4], t0)
		for _, traceID := range []string{"filed", "also-filed"} {
			params := traceParams(p, traceID, t0)
			params.SessionID = &session.ID
			upsertTrace(t, q, params)
		}
		upsertTrace(t, q, traceParams(p, "unfiled", t0))
	}
	want := "s-" + projectID.String()[:4]

	tests := []struct {
		name     string
		traceIDs []string
		want     []platformsqlite.ListTraceSessionExternalIDsRow
	}{
		{"filed traces only", []string{"filed", "unfiled", "missing", "also-filed"}, []platformsqlite.ListTraceSessionExternalIDsRow{
			{TraceID: "also-filed", SessionExternalID: want}, {TraceID: "filed", SessionExternalID: want},
		}},
		{"one id", []string{"filed"}, []platformsqlite.ListTraceSessionExternalIDsRow{{TraceID: "filed", SessionExternalID: want}}},
		{"no id", nil, []platformsqlite.ListTraceSessionExternalIDsRow{}},
	}
	for _, tt := range tests {
		rows, err := q.ListTraceSessionExternalIDs(ctx, platformsqlite.ListTraceSessionExternalIDsParams{
			ProjectID: projectID, TraceIds: tt.traceIDs,
		})
		require.NoError(t, err, tt.name)
		assert.ElementsMatch(t, tt.want, rows, tt.name)
	}
}

func TestEngineTraceShell(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	sessionID := createSession(t, q, projectID, "s", t0).ID
	runID, rootID := newID(), newID()
	params := platformsqlite.CreateEngineTraceShellParams{
		ID: newID(), ProjectID: projectID, SessionID: &sessionID, TraceID: "engine-run:" + runID.String(),
		Name: testutil.Ptr("wf"), Tags: testutil.Ptr(`[]`), Metadata: testutil.Ptr(`{}`), Input: testutil.Ptr(`{"x":1}`),
		Status: "running", StartTime: testutil.Ptr(t0), EngineRunID: &runID, EngineInstanceKey: testutil.Ptr("k"),
		EngineRunStatus: testutil.Ptr("queued"), EnginePendingActivityTasks: testutil.Ptr(int64(0)),
		EnginePendingInboxItems: testutil.Ptr(int64(0)), EngineDefinitionName: testutil.Ptr("def"),
		EngineDefinitionVersion: testutil.Ptr("v1"), EngineRootRunID: &rootID, EngineChildDepth: testutil.Ptr(int64(0)),
		EngineProjectionState: testutil.Ptr("up_to_date"), EngineLatestHistoryID: testutil.Ptr(int64(1)),
		EngineLastProjectedHistoryID: testutil.Ptr(int64(1)), EngineProjectionUpdatedAt: testutil.Ptr(t0),
		ServerReceivedAt: t0, CreatedAt: t0, UpdatedAt: t0,
	}
	shell, err := q.CreateEngineTraceShell(ctx, params)
	require.NoError(t, err)
	want := platformsqlite.Trace{
		ID: params.ID, ProjectID: projectID, SessionID: &sessionID, TraceID: params.TraceID, Name: params.Name,
		Tags: params.Tags, Metadata: params.Metadata, Input: params.Input, Status: "running", StartTime: params.StartTime,
		ServerReceivedAt: t0, CreatedAt: t0, UpdatedAt: t0, Version: testutil.Ptr(int64(1)),
		TotalSpans: testutil.Ptr(int64(0)), TotalCost: testutil.Ptr(0.0), ErrorCount: testutil.Ptr(int64(0)),
		InputTruncated: testutil.Ptr(int64(0)), OutputTruncated: testutil.Ptr(int64(0)),
		EngineRunID: &runID, EngineRootRunID: &rootID, EngineChildDepth: params.EngineChildDepth,
		EngineInstanceKey: params.EngineInstanceKey, EngineDefinitionName: params.EngineDefinitionName,
		EngineDefinitionVersion: params.EngineDefinitionVersion, EngineRunStatus: params.EngineRunStatus,
		EnginePendingActivityTasks: params.EnginePendingActivityTasks, EnginePendingInboxItems: params.EnginePendingInboxItems,
		EngineProjectionState: params.EngineProjectionState, EngineLatestHistoryID: params.EngineLatestHistoryID,
		EngineLastProjectedHistoryID: params.EngineLastProjectedHistoryID, EngineProjectionUpdatedAt: params.EngineProjectionUpdatedAt,
	}
	assert.Equal(t, want, shell)

	updated, err := q.UpdateEngineTraceSummary(ctx, platformsqlite.UpdateEngineTraceSummaryParams{
		EngineRunID: &runID, EngineRunStatus: testutil.Ptr("waiting"), EngineCustomStatus: testutil.Ptr(`"busy"`),
		EngineWaitState: testutil.Ptr(`{"timer":1}`), EnginePendingActivityTasks: testutil.Ptr(int64(2)), UpdatedAt: t0 + 3,
	})
	require.NoError(t, err)
	want.EngineRunStatus, want.EngineCustomStatus, want.EngineWaitState = testutil.Ptr("waiting"), testutil.Ptr(`"busy"`), testutil.Ptr(`{"timer":1}`)
	want.EnginePendingActivityTasks, want.EnginePendingInboxItems = testutil.Ptr(int64(2)), nil
	want.UpdatedAt, want.Version = t0+3, testutil.Ptr(int64(2))
	assert.Equal(t, want, updated, "the summary fields are set as given, NULL included")

	earlier, err := q.UpdateEngineTraceSummary(ctx, platformsqlite.UpdateEngineTraceSummaryParams{EngineRunID: &runID, UpdatedAt: t0})
	require.NoError(t, err)
	assert.Equal(t, []any{t0 + 3, int64(3)}, []any{earlier.UpdatedAt, *earlier.Version}, "updated_at does not move back")

	unknown := newID()
	_, err = q.UpdateEngineTraceSummary(ctx, platformsqlite.UpdateEngineTraceSummaryParams{EngineRunID: &unknown, UpdatedAt: t0})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}
