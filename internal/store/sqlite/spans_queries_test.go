package sqlite_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// zeroTime is Go's zero time in microseconds, the start time that UpsertSpan treats as
// no start time.
var zeroTime = time.Time{}.UnixMicro()

// spanParams is a span with only the required fields and the ingest defaults, started
// at t0 and written at now.
func spanParams(projectID, traceID uuid.UUID, spanID string, now int64) platformsqlite.UpsertSpanParams {
	return platformsqlite.UpsertSpanParams{
		ID: newID(), ProjectID: projectID, TraceID: traceID, SpanID: spanID, Name: "n",
		Type: "default", Status: "running", Level: "default", StartTime: t0, Now: now,
	}
}

func upsertSpan(t *testing.T, q *platformsqlite.Queries, params platformsqlite.UpsertSpanParams) platformsqlite.Span {
	t.Helper()
	span, err := q.UpsertSpan(context.Background(), params)
	require.NoError(t, err)
	return span
}

// newTrace returns a project and a trace in it.
func newTrace(t *testing.T, q *platformsqlite.Queries) (projectID uuid.UUID, trace platformsqlite.Trace) {
	t.Helper()
	projectID = createProject(t, q, "p", t0).ID
	return projectID, upsertTrace(t, q, traceParams(projectID, "t", t0))
}

func TestUpsertSpanInserts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID, trace := newTrace(t, q)
	i64 := testutil.Ptr[int64]

	// #552: a span sent in one record gets its duration on the insert.
	tests := []struct {
		name               string
		startTime          int64
		endTime            *int64
		wantDurationMs     *int64
		wantTraceUpdatedAt int64
	}{
		{"start and end", t0, i64(t0 + 2_000_000), i64(2000), t0 + 1},
		{"rounds half away from zero", t0, i64(t0 + 1500), i64(2), t0 + 2},
		{"no end", t0, nil, nil, t0 + 3},
		{"zero start time", zeroTime, i64(t0), nil, t0 + 4},
	}
	for i, tt := range tests {
		params := spanParams(projectID, trace.ID, tt.name, t0+int64(i)+1)
		params.StartTime, params.EndTime = tt.startTime, tt.endTime
		params.Input, params.InputTruncated, params.Metadata = testutil.Ptr(`"in"`), i64(0), testutil.Ptr(`{"k":1}`)

		span := upsertSpan(t, q, params)
		assert.Equal(t, platformsqlite.Span{
			ID: params.ID, ProjectID: projectID, TraceID: trace.ID, SpanID: tt.name, Name: "n",
			Type: "default", Status: "running", Level: "default", StartTime: tt.startTime, EndTime: tt.endTime,
			ServerReceivedAt: params.Now, DurationMs: tt.wantDurationMs, Input: params.Input, InputTruncated: i64(0),
			Metadata: params.Metadata,
			Version:  i64(1), CreatedAt: params.Now, UpdatedAt: params.Now,
		}, span, tt.name)

		// The span triggers bump the trace's version and updated_at.
		stored, err := q.GetTraceByExternalID(ctx, platformsqlite.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: "t"})
		require.NoError(t, err)
		assert.Equal(t, []int64{int64(2 + i), tt.wantTraceUpdatedAt}, []int64{*stored.Version, stored.UpdatedAt}, tt.name)
	}
}

// TestUpsertSpanMerges covers each merge rule of UpsertSpan but the times and the
// metadata: the first upsert stores a span, the second merges into it, and field reads
// the column the rule is about.
func TestUpsertSpanMerges(t *testing.T) {
	t.Parallel()
	q, _ := newQueries(t)
	projectID, trace := newTrace(t, q)
	type params = platformsqlite.UpsertSpanParams
	str, i64 := testutil.Ptr[string], testutil.Ptr[int64]
	withInput := func(input, reason string, truncated int64) func(*params) {
		return func(p *params) {
			p.Input, p.InputTruncated, p.InputOriginalSizeBytes, p.InputTruncationReason = &input, &truncated, i64(99), &reason
		}
	}
	setStatus := func(s string) func(*params) { return func(p *params) { p.Status = s } }

	tests := []struct {
		name          string
		stored, patch func(*params)
		field         func(platformsqlite.Span) any
		want          any
	}{
		{
			"a parent fills no parent", func(*params) {}, func(p *params) { p.ParentSpanID = str("root") },
			func(s platformsqlite.Span) any { return *s.ParentSpanID }, "root",
		},
		{
			"no parent keeps the parent", func(p *params) { p.ParentSpanID = str("root") }, func(*params) {},
			func(s platformsqlite.Span) any { return *s.ParentSpanID }, "root",
		},
		{
			"a name replaces", func(p *params) { p.Name = "old" }, func(p *params) { p.Name = "new" },
			func(s platformsqlite.Span) any { return s.Name }, "new",
		},
		{
			"the default type keeps the type", func(p *params) { p.Type = "llm" }, func(*params) {},
			func(s platformsqlite.Span) any { return s.Type }, "llm",
		},
		{
			"a type replaces", func(p *params) { p.Type = "llm" }, func(p *params) { p.Type = "tool" },
			func(s platformsqlite.Span) any { return s.Type }, "tool",
		},
		{
			"the default level keeps the level", func(p *params) { p.Level = "warning" }, func(*params) {},
			func(s platformsqlite.Span) any { return s.Level }, "warning",
		},
		{
			"a level replaces", func(p *params) { p.Level = "warning" }, func(p *params) { p.Level = "error" },
			func(s platformsqlite.Span) any { return s.Level }, "error",
		},
		{"a failed span stays failed", setStatus("failed"), setStatus("completed"), spanStatus, "failed"},
		{"an error span stays error", setStatus("error"), setStatus("ok"), spanStatus, "error"},
		{"running does not reopen a span", setStatus("completed"), setStatus("running"), spanStatus, "completed"},
		{"a status settles a running span", setStatus("running"), setStatus("completed"), spanStatus, "completed"},
		{
			"no payload keeps the payload and its truncation", withInput(`"big"`, "size_limit", 1), func(*params) {},
			func(s platformsqlite.Span) any {
				return []any{*s.Input, *s.InputTruncated, *s.InputOriginalSizeBytes, *s.InputTruncationReason}
			},
			[]any{`"big"`, int64(1), int64(99), "size_limit"},
		},
		{
			"a payload replaces the payload and its truncation", withInput(`"big"`, "size_limit", 1),
			func(p *params) { p.Input, p.InputTruncated = str(`"small"`), i64(0) },
			func(s platformsqlite.Span) any {
				return []any{*s.Input, *s.InputTruncated, s.InputOriginalSizeBytes, s.InputTruncationReason}
			},
			[]any{`"small"`, int64(0), (*int64)(nil), (*string)(nil)},
		},
		{
			"an output replaces the output and its truncation",
			func(p *params) {
				p.Output, p.OutputTruncated, p.OutputTruncationReason = str(`1`), i64(1), str("size_limit")
			},
			func(p *params) { p.Output, p.OutputTruncated = str(`2`), i64(0) },
			func(s platformsqlite.Span) any { return []any{*s.Output, *s.OutputTruncated, s.OutputTruncationReason} },
			[]any{`2`, int64(0), (*string)(nil)},
		},
		{
			"values replace",
			func(p *params) {
				p.StatusMessage, p.Model, p.Provider, p.PromptTokens = str("m1"), str("a"), str("x"), i64(1)
				p.CompletionTokens, p.TotalTokens, p.TotalCost, p.Sequence, p.Depth = i64(2), i64(3), testutil.Ptr(0.5), i64(4), i64(5)
			},
			func(p *params) {
				p.StatusMessage, p.Model, p.Provider, p.PromptTokens = str("m2"), str("b"), str("y"), i64(10)
				p.CompletionTokens, p.TotalTokens, p.TotalCost, p.Sequence, p.Depth = i64(20), i64(30), testutil.Ptr(0.25), i64(40), i64(50)
			},
			valuesOf, []any{"m2", "b", "y", int64(10), int64(20), int64(30), 0.25, int64(40), int64(50)},
		},
		{
			"no value keeps the value",
			func(p *params) {
				p.StatusMessage, p.Model, p.Provider, p.PromptTokens = str("m1"), str("a"), str("x"), i64(1)
				p.CompletionTokens, p.TotalTokens, p.TotalCost, p.Sequence, p.Depth = i64(2), i64(3), testutil.Ptr(0.5), i64(4), i64(5)
			},
			func(*params) {},
			valuesOf, []any{"m1", "a", "x", int64(1), int64(2), int64(3), 0.5, int64(4), int64(5)},
		},
	}
	for _, tt := range tests {
		stored := spanParams(projectID, trace.ID, tt.name, t0)
		tt.stored(&stored)
		before := upsertSpan(t, q, stored)
		patch := spanParams(projectID, trace.ID, tt.name, t0+1)
		tt.patch(&patch)
		after := upsertSpan(t, q, patch)

		assert.Equal(t, tt.want, tt.field(after), tt.name)
		// The second upsert updates the stored row: same id and insert times, a new
		// updated_at and the next version.
		assert.Equal(t, []any{before.ID, t0, t0, t0 + 1, int64(2)},
			[]any{after.ID, after.CreatedAt, after.ServerReceivedAt, after.UpdatedAt, *after.Version}, tt.name)
	}

	// A write with an earlier clock keeps the later updated_at.
	earlier := upsertSpan(t, q, spanParams(projectID, trace.ID, "a name replaces", t0-10))
	assert.Equal(t, []int64{t0 + 1, 3}, []int64{earlier.UpdatedAt, *earlier.Version})
}

func spanStatus(s platformsqlite.Span) any { return s.Status }

func valuesOf(s platformsqlite.Span) any {
	return []any{
		*s.StatusMessage, *s.Model, *s.Provider, *s.PromptTokens, *s.CompletionTokens,
		*s.TotalTokens, *s.TotalCost, *s.Sequence, *s.Depth,
	}
}

// TestUpsertSpanMergesTimes covers the earliest start, the latest end, and the duration
// between them. A zero start time (Go's zero time) counts as no start time.
func TestUpsertSpanMergesTimes(t *testing.T) {
	t.Parallel()
	q, _ := newQueries(t)
	projectID, trace := newTrace(t, q)
	i64 := testutil.Ptr[int64]
	type times struct {
		start int64
		end   *int64
	}

	tests := []struct {
		name          string
		stored, patch times
		wantStart     int64
		wantEnd       *int64
		wantDuration  *int64
	}{
		{"the earliest start and the latest end", times{t0, i64(t0 + 3000)}, times{t0 - 2000, i64(t0 + 1000)}, t0 - 2000, i64(t0 + 3000), i64(5)},
		{"an end record settles the duration", times{t0, nil}, times{t0 + 9000, i64(t0 + 1500)}, t0, i64(t0 + 1500), i64(2)},
		{"a late start record keeps the end", times{t0, i64(t0 + 4000)}, times{t0, nil}, t0, i64(t0 + 4000), i64(4)},
		{"no end keeps no duration", times{t0, nil}, times{t0 - 1000, nil}, t0 - 1000, nil, nil},
		{"a zero start keeps the start", times{t0, i64(t0 + 1000)}, times{zeroTime, i64(t0 + 2000)}, t0, i64(t0 + 2000), i64(2)},
		{"a start replaces a zero start", times{zeroTime, i64(t0 + 1000)}, times{t0, nil}, t0, i64(t0 + 1000), i64(1)},
		{"two zero starts keep no duration", times{zeroTime, i64(t0)}, times{zeroTime, i64(t0 + 1000)}, zeroTime, i64(t0 + 1000), nil},
	}
	for _, tt := range tests {
		stored := spanParams(projectID, trace.ID, tt.name, t0)
		stored.StartTime, stored.EndTime = tt.stored.start, tt.stored.end
		upsertSpan(t, q, stored)
		patch := spanParams(projectID, trace.ID, tt.name, t0+1)
		patch.StartTime, patch.EndTime = tt.patch.start, tt.patch.end

		got := upsertSpan(t, q, patch)
		assert.Equal(t, []any{tt.wantStart, tt.wantEnd, tt.wantDuration}, []any{got.StartTime, got.EndTime, got.DurationMs}, tt.name)
	}
}

// TestUpsertSpanMergesMetadata checks that the merge is shallow, that the incoming
// keys win, and that a stored NULL merges as {} (#552).
func TestUpsertSpanMergesMetadata(t *testing.T) {
	t.Parallel()
	q, _ := newQueries(t)
	projectID, trace := newTrace(t, q)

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
			testutil.Ptr(`{"f":false,"big":12345678901234567890,"k\"q":"v"}`),
			testutil.Ptr(`{"t":true,"f":false,"big":12345678901234567890,"k\"q":"v"}`),
		},
		{"a truncated payload merges as an object", testutil.Ptr(`{"a":1}`), testutil.Ptr(`{"_truncated":true}`), testutil.Ptr(`{"a":1,"_truncated":true}`)},
		{"no metadata keeps the metadata", testutil.Ptr(`{"a":1}`), nil, testutil.Ptr(`{"a":1}`)},
		{"no metadata keeps NULL", nil, nil, nil},
		{"metadata fills a stored NULL (#552)", nil, testutil.Ptr(`{"a":1}`), testutil.Ptr(`{"a":1}`)},
	}
	for _, tt := range tests {
		stored := spanParams(projectID, trace.ID, tt.name, t0)
		stored.Metadata = tt.stored
		upsertSpan(t, q, stored)
		patch := spanParams(projectID, trace.ID, tt.name, t0+1)
		patch.Metadata = tt.in

		got := upsertSpan(t, q, patch)
		if tt.wantMetadata == nil {
			assert.Nil(t, got.Metadata, tt.name)
			continue
		}
		require.NotNil(t, got.Metadata, tt.name)
		assertJSONEqual(t, *tt.wantMetadata, *got.Metadata)
	}
}

func TestSpanReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID, trace := newTrace(t, q)
	otherID := createProject(t, q, "o", t0).ID

	// The list order is the start time, then sequence with NULL last.
	write := func(spanID string, startTime int64, sequence *int64, input, output *string) platformsqlite.Span {
		params := spanParams(projectID, trace.ID, spanID, t0)
		params.StartTime, params.Sequence, params.Input, params.Output = startTime, sequence, input, output
		params.Metadata = testutil.Ptr(`{"span":"` + spanID + `"}`)
		return upsertSpan(t, q, params)
	}
	late := write("late", t0+2, nil, nil, nil)
	noSequence := write("no-sequence", t0+1, nil, testutil.Ptr(`"in"`), nil)
	first := write("first", t0+1, testutil.Ptr(int64(1)), nil, testutil.Ptr(`"out"`))

	summaries, err := q.ListSpanSummariesByTrace(ctx, platformsqlite.ListSpanSummariesByTraceParams{TraceID: trace.ID, ProjectID: projectID})
	require.NoError(t, err)
	type listed struct {
		id                  uuid.UUID
		hasInput, hasOutput bool
	}
	got := make([]listed, len(summaries))
	for i, row := range summaries {
		got[i] = listed{row.ID, row.HasInput, row.HasOutput}
	}
	assert.Equal(t, []listed{{first.ID, false, true}, {noSequence.ID, true, false}, {late.ID, false, false}}, got)
	none, err := q.ListSpanSummariesByTrace(ctx, platformsqlite.ListSpanSummariesByTraceParams{TraceID: trace.ID, ProjectID: otherID})
	require.NoError(t, err)
	assert.Empty(t, none)

	payload, err := q.GetSpanPayload(ctx, platformsqlite.GetSpanPayloadParams{ID: noSequence.ID, TraceID: trace.ID, ProjectID: projectID})
	require.NoError(t, err)
	assert.Equal(t, platformsqlite.GetSpanPayloadRow{Input: testutil.Ptr(`"in"`), Metadata: testutil.Ptr(`{"span":"no-sequence"}`)}, payload)
	for _, wrong := range []platformsqlite.GetSpanPayloadParams{
		{ID: noSequence.ID, TraceID: newID(), ProjectID: projectID},
		{ID: noSequence.ID, TraceID: trace.ID, ProjectID: otherID},
	} {
		_, err = q.GetSpanPayload(ctx, wrong)
		assert.ErrorIs(t, err, sql.ErrNoRows)
	}
}

func TestCreateSpan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID, trace := newTrace(t, q)
	params := platformsqlite.CreateSpanParams{
		ID: newID(), ProjectID: projectID, TraceID: trace.ID, SpanID: "engine-root", Name: "wf", Type: "chain",
		Status: "running", Level: "default", StartTime: t0, Input: testutil.Ptr(`{"x":1}`), Depth: testutil.Ptr(int64(0)),
		ServerReceivedAt: t0, CreatedAt: t0, UpdatedAt: t0 + 1,
	}

	span, err := q.CreateSpan(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, platformsqlite.Span{
		ID: params.ID, ProjectID: projectID, TraceID: trace.ID, SpanID: "engine-root", Name: "wf", Type: "chain",
		Status: "running", Level: "default", StartTime: t0, ServerReceivedAt: t0, Input: params.Input, Depth: params.Depth,
		Version: testutil.Ptr(int64(1)), CreatedAt: t0, UpdatedAt: t0 + 1,
	}, span)
	_, err = q.CreateSpan(ctx, params)
	assertUniqueViolation(t, err)

	stored, err := q.GetTraceByExternalID(ctx, platformsqlite.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: "t"})
	require.NoError(t, err)
	assert.Equal(t, []int64{2, t0 + 1}, []int64{*stored.Version, stored.UpdatedAt}, "the insert trigger bumps the trace")
}
