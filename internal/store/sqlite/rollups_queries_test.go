package sqlite_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/testutil"
)

// span is the part of a span row that RollupTrace reads.
type span struct {
	status           string
	promptTokens     *int64
	completionTokens *int64
	cost             *float64
}

// totals is what RollupTrace writes.
type totals struct {
	spans, tokensIn, tokensOut, errors int64
	cost                               float64
	durationMs                         *int64
}

func TestRollupTrace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, db := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	i64, cost := testutil.Ptr[int64], testutil.Ptr[float64]

	tests := []struct {
		name               string
		status             string
		startTime, endTime *int64
		spans              []span
		want               totals
	}{
		{
			name: "sums the spans", status: "completed", startTime: i64(t0), endTime: i64(t0 + 2_500_000),
			spans: []span{
				{"completed", i64(10), i64(5), cost(0.25)},
				{"failed", i64(1), nil, cost(0.5)},
				{"error", nil, i64(2), nil},
				{"running", nil, nil, nil},
			},
			want: totals{spans: 4, tokensIn: 11, tokensOut: 7, errors: 2, cost: 0.75, durationMs: i64(2500)},
		},
		{name: "no spans", status: "running", want: totals{}},
		// The cost sum is rounded to the 6 decimals of Postgres NUMERIC(12,6). The REAL
		// sum of 0.1 and 0.2 is 0.30000000000000004.
		{
			name: "rounds the cost sum", status: "completed",
			spans: []span{{"completed", nil, nil, cost(0.1)}, {"completed", nil, nil, cost(0.2)}},
			want:  totals{spans: 2, cost: 0.3},
		},
		{
			name: "rounds the sum, not each span (#373)", status: "completed",
			spans: []span{
				{"completed", nil, nil, cost(0.0000002)}, {"completed", nil, nil, cost(0.0000002)},
				{"completed", nil, nil, cost(0.0000002)}, {"completed", nil, nil, cost(0.0000002)},
				{"completed", nil, nil, cost(0.0000002)},
			},
			want: totals{spans: 5, cost: 0.000001},
		},
		{
			name: "a failed trace counts one error with no failed span", status: "failed",
			spans: []span{{"completed", nil, nil, nil}}, want: totals{spans: 1, errors: 1},
		},
		{name: "a cancelled trace with no spans", status: "cancelled", want: totals{errors: 1}},
		{
			name: "failed spans are the count for a failed trace", status: "error",
			spans: []span{{"failed", nil, nil, nil}, {"failed", nil, nil, nil}}, want: totals{spans: 2, errors: 2},
		},
		// Postgres assigns the numeric milliseconds to a bigint, which rounds half up.
		{name: "rounds half up", status: "completed", startTime: i64(t0), endTime: i64(t0 + 1500), want: totals{durationMs: i64(2)}},
		{name: "rounds down", status: "completed", startTime: i64(t0), endTime: i64(t0 + 1499), want: totals{durationMs: i64(1)}},
		// Records of other batches can set an end before the start (#382).
		{name: "an end before the start has no duration", status: "completed", startTime: i64(t0 + 1500), endTime: i64(t0), want: totals{}},
		{name: "no end keeps no duration", status: "running", startTime: i64(t0), want: totals{}},
	}
	for _, tt := range tests {
		params := traceParams(projectID, tt.name, t0)
		params.Status, params.StartTime, params.EndTime = tt.status, tt.startTime, tt.endTime
		trace := upsertTrace(t, q, params)
		for i, s := range tt.spans {
			_, err := db.ExecContext(ctx, `INSERT INTO spans (id, project_id, trace_id, span_id, name, status,
				prompt_tokens, completion_tokens, total_cost, start_time, server_received_at, created_at, updated_at)
				VALUES (?, ?, ?, ?, 'n', ?, ?, ?, ?, ?, ?, ?, ?)`,
				newID(), projectID, trace.ID, fmt.Sprint(i), s.status, s.promptTokens, s.completionTokens, s.cost, t0, t0, t0, t0)
			require.NoError(t, err, tt.name)
		}
		var before struct{ version, updatedAt int64 }
		require.NoError(t, db.QueryRowContext(ctx, "SELECT version, updated_at FROM traces WHERE id = ?", trace.ID).
			Scan(&before.version, &before.updatedAt))

		require.NoError(t, q.RollupTrace(ctx, trace.ID), tt.name)

		var got totals
		var version, updatedAt int64
		var duration sql.NullInt64
		require.NoError(t, db.QueryRowContext(ctx, `SELECT total_spans, total_tokens_in, total_tokens_out, error_count,
			total_cost, duration_ms, version, updated_at FROM traces WHERE id = ?`, trace.ID).
			Scan(&got.spans, &got.tokensIn, &got.tokensOut, &got.errors, &got.cost, &duration, &version, &updatedAt))
		if duration.Valid {
			got.durationMs = &duration.Int64
		}
		assert.Equal(t, tt.want, got, tt.name)
		assert.Equal(t, []int64{before.version, before.updatedAt}, []int64{version, updatedAt},
			"%s: the rollup leaves version and updated_at alone, as on Postgres", tt.name)
	}
}

// TestRollupTraceKeepsDuration checks that a trace with no end keeps a duration an
// earlier rollup wrote, and that the rollup reads only its own trace's spans.
func TestRollupTraceKeepsDuration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, db := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID
	trace := upsertTrace(t, q, traceParams(projectID, "t", t0))
	other := upsertTrace(t, q, traceParams(projectID, "other", t0))
	_, err := db.ExecContext(ctx, `INSERT INTO spans (id, project_id, trace_id, span_id, name, start_time, server_received_at, created_at, updated_at)
		VALUES (?, ?, ?, 's', 'n', 0, 0, 0, 0)`, newID(), projectID, other.ID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "UPDATE traces SET duration_ms = 7 WHERE id = ?", trace.ID)
	require.NoError(t, err)

	require.NoError(t, q.RollupTrace(ctx, trace.ID))
	var spans, duration int64
	require.NoError(t, db.QueryRowContext(ctx, "SELECT total_spans, duration_ms FROM traces WHERE id = ?", trace.ID).Scan(&spans, &duration))
	assert.Equal(t, []int64{0, 7}, []int64{spans, duration})
}

// TestSpanTriggersKeepTheSpanTotals checks the totals that the span triggers keep
// against the full re-aggregate, after each span write of an ingest that inserts spans,
// replays them, and changes their status, tokens and cost (#522).
func TestSpanTriggersKeepTheSpanTotals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, db := newQueries(t)
	projectID, trace := newTrace(t, q)
	i64, cost := testutil.Ptr[int64], testutil.Ptr[float64]
	write := func(spanID, status string, in, out *int64, spanCost *float64) platformsqlite.UpsertSpanParams {
		params := spanParams(projectID, trace.ID, spanID, t0)
		params.Status, params.PromptTokens, params.CompletionTokens, params.TotalCost = status, in, out, spanCost
		return params
	}
	readTotals := func() []any {
		var spans, in, out, failed int64
		var costSum float64
		require.NoError(t, db.QueryRowContext(ctx, `SELECT total_spans, total_tokens_in, total_tokens_out,
			span_cost_sum, failed_spans FROM traces WHERE id = ?`, trace.ID).Scan(&spans, &in, &out, &costSum, &failed))
		return []any{spans, in, out, costSum, failed}
	}

	writes := []struct {
		name   string
		params platformsqlite.UpsertSpanParams
		want   []any // total_spans, tokens in, tokens out, span_cost_sum, failed_spans
	}{
		{"insert a", write("a", "running", i64(10), i64(5), cost(0.25)), []any{int64(1), int64(10), int64(5), 0.25, int64(0)}},
		{"insert a failed b", write("b", "failed", nil, nil, cost(0.5)), []any{int64(2), int64(10), int64(5), 0.75, int64(1)}},
		{"a changes tokens and cost", write("a", "completed", i64(12), i64(6), cost(0.125)), []any{int64(2), int64(12), int64(6), 0.625, int64(1)}},
		// A failed span stays failed, and a write without a cost keeps the stored one.
		{"b stays failed", write("b", "completed", nil, nil, nil), []any{int64(2), int64(12), int64(6), 0.625, int64(1)}},
		{"insert c", write("c", "running", i64(1), nil, nil), []any{int64(3), int64(13), int64(6), 0.625, int64(1)}},
		{"c fails", write("c", "error", nil, nil, nil), []any{int64(3), int64(13), int64(6), 0.625, int64(2)}},
		{"replay a", write("a", "completed", i64(12), i64(6), cost(0.125)), []any{int64(3), int64(13), int64(6), 0.625, int64(2)}},
	}
	for _, w := range writes {
		upsertSpan(t, q, w.params)
		got := readTotals()
		assert.Equal(t, w.want, got, w.name)
		require.NoError(t, q.RecomputeTraceSpanTotals(ctx, trace.ID))
		assert.Equal(t, got, readTotals(), "%s: the triggers and the re-aggregate differ", w.name)
	}
}
