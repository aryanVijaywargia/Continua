package ingest_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

// traceTotals is the rollup state of one trace row.
type traceTotals struct {
	Spans      int32
	Errors     int32
	TokensIn   int64
	TokensOut  int64
	Cost       float64
	DurationMs int64
}

func readTraceTotals(t *testing.T, q *platform.Queries, projectID uuid.UUID, traceID string) traceTotals {
	t.Helper()

	trace, err := q.GetTraceByExternalID(context.Background(), platform.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: traceID})
	require.NoError(t, err)
	require.NotNil(t, trace.TotalSpans)
	require.NotNil(t, trace.ErrorCount)
	cost, err := trace.TotalCost.Float64Value()
	require.NoError(t, err)
	var durationMs int64
	if trace.DurationMs != nil {
		durationMs = *trace.DurationMs
	}
	return traceTotals{
		Spans:      *trace.TotalSpans,
		Errors:     *trace.ErrorCount,
		TokensIn:   trace.TotalTokensIn,
		TokensOut:  trace.TotalTokensOut,
		Cost:       cost.Float64,
		DurationMs: durationMs,
	}
}

// Trace totals used to come from a River job that ran after the ingest commit, so a
// trace could show stale totals indefinitely (#309). Ingest now writes them in its own
// transaction: they are current the moment Ingest returns, with no worker (#441).
func TestIngest_TraceTotalsAreCurrentWhenIngestReturns(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	projectID := testutil.CreateTestProject(t, ctx, s.Queries())
	traceID := "trace-" + uuid.NewString()[:8]
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)

	span := func(spanID, status string, from, to time.Duration, in, out int64, cost float64) ingest.SpanInput {
		span := ingest.SpanInput{TraceID: traceID, SpanID: spanID, Name: "llm", Status: &status, StartTime: start.Add(from)}
		if status != "running" {
			span.EndTime = testutil.Ptr(start.Add(to))
			span.PromptTokens, span.CompletionTokens, span.TotalCost = &in, &out, &cost
		}
		return span
	}
	traceRecord := func(end time.Duration) []ingest.TraceInput {
		return []ingest.TraceInput{{TraceID: traceID, StartTime: &start, EndTime: testutil.Ptr(start.Add(end))}}
	}

	steps := []struct {
		name string
		req  ingest.IngestRequest
		want traceTotals
	}{
		{
			name: "trace record with a running span",
			req:  ingest.IngestRequest{Traces: traceRecord(2 * time.Second), Spans: []ingest.SpanInput{span("a", "running", time.Second, 0, 0, 0, 0)}},
			want: traceTotals{Spans: 1, DurationMs: 2000},
		},
		{
			name: "span a ends with tokens and cost",
			req:  ingest.IngestRequest{Spans: []ingest.SpanInput{span("a", "completed", time.Second, 2*time.Second, 10, 5, 0.01)}},
			want: traceTotals{Spans: 1, TokensIn: 10, TokensOut: 5, Cost: 0.01, DurationMs: 2000},
		},
		{
			name: "late failed span that started first",
			req:  ingest.IngestRequest{Spans: []ingest.SpanInput{span("b", "failed", 0, 4*time.Second, 20, 10, 0.02)}},
			want: traceTotals{Spans: 2, Errors: 1, TokensIn: 30, TokensOut: 15, Cost: 0.03, DurationMs: 2000},
		},
		{
			name: "late trace record extends the end",
			req:  ingest.IngestRequest{Traces: traceRecord(5 * time.Second)},
			want: traceTotals{Spans: 2, Errors: 1, TokensIn: 30, TokensOut: 15, Cost: 0.03, DurationMs: 5000},
		},
		{
			name: "stale start record of span a",
			req:  ingest.IngestRequest{Spans: []ingest.SpanInput{span("a", "running", time.Second, 0, 0, 0, 0)}},
			want: traceTotals{Spans: 2, Errors: 1, TokensIn: 30, TokensOut: 15, Cost: 0.03, DurationMs: 5000},
		},
		{
			name: "both spans resent under a new batch key",
			req: ingest.IngestRequest{Spans: []ingest.SpanInput{
				span("a", "completed", time.Second, 2*time.Second, 10, 5, 0.01),
				span("b", "failed", 0, 4*time.Second, 20, 10, 0.02),
			}},
			want: traceTotals{Spans: 2, Errors: 1, TokensIn: 30, TokensOut: 15, Cost: 0.03, DurationMs: 5000},
		},
	}

	for i, step := range steps {
		req := step.req
		req.BatchKey = fmt.Sprintf("%s-%d", traceID, i)
		resp, err := svc.Ingest(ctx, projectID, &req)
		require.NoError(t, err, step.name)
		require.Equal(t, string(ingest.IngestStatusOK), resp.Status, step.name)
		assert.Equal(t, step.want, readTraceTotals(t, s.Queries(), projectID, traceID), step.name)
	}

	resent := steps[2].req
	resent.BatchKey = traceID + "-2"
	resp, err := svc.Ingest(ctx, projectID, &resent)
	require.NoError(t, err)
	assert.Equal(t, string(ingest.IngestStatusDuplicate), resp.Status)
	assert.Equal(t, steps[len(steps)-1].want, readTraceTotals(t, s.Queries(), projectID, traceID), "a resent batch key changes nothing")
}

// One span's cost fits spans.total_cost, a NUMERIC(12,6), but the sum of a trace's spans
// need not. The rollup runs in the ingest transaction, so an overflow there would fail
// the whole batch.
func TestIngest_TraceCostSumCanPassOneSpansLimit(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	projectID := testutil.CreateTestProject(t, ctx, s.Queries())
	traceID := "trace-" + uuid.NewString()[:8]
	cost := 600000.0

	_, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: traceID,
		Traces:   []ingest.TraceInput{{TraceID: traceID}},
		Spans: []ingest.SpanInput{
			{TraceID: traceID, SpanID: "a", Name: "llm", StartTime: time.Now().UTC(), TotalCost: &cost},
			{TraceID: traceID, SpanID: "b", Name: "llm", StartTime: time.Now().UTC(), TotalCost: &cost},
		},
	})
	require.NoError(t, err)

	assert.Equal(t, 2*cost, readTraceTotals(t, s.Queries(), projectID, traceID).Cost)
}

// An event changes no trace total, so a batch of only events does not rewrite the
// trace row: the batch keeps its row lock on the trace and nothing more.
func TestIngest_EventOnlyBatchDoesNotRewriteTheTrace(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	projectID := testutil.CreateTestProject(t, ctx, s.Queries())
	traceID := "trace-" + uuid.NewString()[:8]
	in, out := int64(10), int64(5)

	_, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: traceID + "-span",
		Traces:   []ingest.TraceInput{{TraceID: traceID}},
		Spans:    []ingest.SpanInput{{TraceID: traceID, SpanID: "a", Name: "llm", StartTime: time.Now().UTC(), PromptTokens: &in, CompletionTokens: &out}},
	})
	require.NoError(t, err)
	readRowVersion := func() string {
		var xmin string
		require.NoError(t, pool.QueryRow(ctx,
			"SELECT xmin::text FROM traces WHERE project_id = $1 AND trace_id = $2", projectID, traceID).Scan(&xmin))
		return xmin
	}
	before := readRowVersion()

	_, err = svc.Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: traceID + "-events",
		Events:   []ingest.EventInput{{TraceID: traceID, SpanID: "a", Message: testutil.Ptr("tool call")}},
	})
	require.NoError(t, err)

	assert.Equal(t, before, readRowVersion())
	assert.Equal(t, traceTotals{Spans: 1, TokensIn: 10, TokensOut: 5}, readTraceTotals(t, s.Queries(), projectID, traceID))
}

// A failed trace counts at least one error even when none of its spans failed, so
// error_count agrees with the trace status (#376).
func TestIngest_FailedTraceCountsAnError(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	projectID := testutil.CreateTestProject(t, ctx, s.Queries())

	tests := []struct {
		name         string
		traceStatus  string
		spanStatuses []string
		want         int32
	}{
		{"failed trace without a failed span", "failed", []string{"completed"}, 1},
		{"failed trace without spans", "failed", nil, 1},
		{"failed trace with two failed spans", "failed", []string{"failed", "failed"}, 2},
		{"completed trace with an error span", "completed", []string{"completed", "failed"}, 1},
		{"completed trace without a failed span", "completed", []string{"completed"}, 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			traceID := "trace-" + uuid.NewString()[:8]
			req := ingest.IngestRequest{
				BatchKey: traceID,
				Traces:   []ingest.TraceInput{{TraceID: traceID, Status: &tc.traceStatus}},
			}
			for i, status := range tc.spanStatuses {
				req.Spans = append(req.Spans, ingest.SpanInput{
					TraceID: traceID, SpanID: fmt.Sprintf("span-%d", i), Name: "op", Status: &status, StartTime: time.Now().UTC(),
				})
			}
			_, err := svc.Ingest(ctx, projectID, &req)
			require.NoError(t, err)

			assert.Equal(t, tc.want, readTraceTotals(t, s.Queries(), projectID, traceID).Errors)
		})
	}
}

// The #309 repro: quick ingests into one trace, back to back or at once, left the totals
// at an early value until some later ingest touched the trace again.
func TestIngest_QuickIngestsIntoOneTraceKeepEveryTotal(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	projectID := testutil.CreateTestProject(t, ctx, s.Queries())
	tokens := func(n int64) *int64 { return &n }

	t.Run("sequential", func(t *testing.T) {
		traceID := "trace-" + uuid.NewString()[:8]
		for i, status := range []string{"completed", "failed", "completed"} {
			req := ingest.IngestRequest{
				BatchKey: fmt.Sprintf("%s-%d", traceID, i),
				Spans: []ingest.SpanInput{{
					TraceID: traceID, SpanID: fmt.Sprintf("span-%d", i), Name: "llm", Status: &status,
					StartTime: time.Now().UTC(), PromptTokens: tokens(10),
				}},
			}
			if i == 0 {
				req.Traces = []ingest.TraceInput{{TraceID: traceID}}
			}
			_, err := svc.Ingest(ctx, projectID, &req)
			require.NoError(t, err)
		}

		assert.Equal(t, traceTotals{Spans: 3, Errors: 1, TokensIn: 30}, readTraceTotals(t, s.Queries(), projectID, traceID))
	})

	t.Run("concurrent batches across shared traces", func(t *testing.T) {
		const batches, traces = 40, 5
		traceIDs := make([]string, traces)
		seed := ingest.IngestRequest{BatchKey: "seed-" + uuid.NewString()}
		for i := range traceIDs {
			traceIDs[i] = "trace-" + uuid.NewString()[:8]
			seed.Traces = append(seed.Traces, ingest.TraceInput{TraceID: traceIDs[i]})
		}
		_, err := svc.Ingest(ctx, projectID, &seed)
		require.NoError(t, err)

		var wg sync.WaitGroup
		for b := range batches {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := ingest.IngestRequest{BatchKey: fmt.Sprintf("concurrent-%s-%d", traceIDs[0], b)}
				for _, traceID := range traceIDs {
					req.Spans = append(req.Spans, ingest.SpanInput{
						TraceID: traceID, SpanID: fmt.Sprintf("span-%d", b), Name: "llm",
						StartTime: time.Now().UTC(), PromptTokens: tokens(1), CompletionTokens: tokens(2),
					})
				}
				_, err := svc.Ingest(ctx, projectID, &req)
				assert.NoError(t, err)
			}()
		}
		wg.Wait()

		for _, traceID := range traceIDs {
			assert.Equal(t, traceTotals{Spans: batches, TokensIn: batches, TokensOut: 2 * batches}, readTraceTotals(t, s.Queries(), projectID, traceID), traceID)
		}
	})
}

// =============================================================================
// Ingestion Service Tests
// =============================================================================
// Tests for add-ingestion-pipeline/specs/ingestion/spec.md

func TestIngest_CreateNewTrace(t *testing.T) {
	// Scenario: Create new trace
	// GIVEN a trace with trace_id: "trace-001" does not exist
	// WHEN an ingest request contains that trace
	// THEN a new trace is created with an internal UUID
	// AND the external trace_id is stored for lookup

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	externalTraceID := "trace-new-" + uuid.New().String()[:8]

	trace, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   externalTraceID,
		Name:      testutil.StrPtr("New Trace"),
	})
	require.NoError(t, err)

	// Should have both internal UUID and external trace_id
	assert.NotEqual(t, uuid.Nil, trace.ID, "should have internal UUID")
	assert.Equal(t, externalTraceID, trace.TraceID, "should have external trace_id")
}

func TestIngest_UpdateExistingTrace(t *testing.T) {
	// Scenario: Update existing trace
	// GIVEN a trace with trace_id: "trace-001" exists with name: "Old Name"
	// WHEN an ingest request contains the same trace_id with name: "New Name"
	// THEN the trace name is updated to "New Name"
	// AND other fields not provided are preserved

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-update-" + uuid.New().String()[:8]

	// Create initial trace
	oldName := "Old Name"
	userID := "user-123"
	_, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   traceID,
		Name:      &oldName,
		UserID:    &userID,
	})
	require.NoError(t, err)

	// Update with new name, no user_id
	newName := "New Name"
	updated, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   traceID,
		Name:      &newName,
		// UserID not provided - should be preserved
	})
	require.NoError(t, err)

	assert.Equal(t, "New Name", *updated.Name, "name should be updated")
	assert.Equal(t, "user-123", *updated.UserID, "user_id should be preserved")
}

func TestIngest_ErrorStatusPreserved(t *testing.T) {
	// Scenario: Error status preserved
	// GIVEN a trace exists with status: "error"
	// WHEN an update attempts to set status: "ok"
	// THEN the status remains "error" (never downgraded)

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-status-" + uuid.New().String()[:8]

	// Create trace with error status
	_, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   traceID,
		Name:      testutil.StrPtr("Error Trace"),
		Status:    "error",
	})
	require.NoError(t, err)

	// Try to update to "ok"
	updated, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   traceID,
		Status:    "ok",
	})
	require.NoError(t, err)

	// Status should remain "error"
	assert.Equal(t, "error", updated.Status, "error status should not be downgraded")
}

func TestIngest_SpanWithTraceUUID(t *testing.T) {
	// Scenario: Create span for existing trace
	// GIVEN a trace with trace_id exists
	// WHEN an ingest request contains a span for that trace
	// THEN the span is created with trace reference

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-span-test-" + uuid.New().String()[:8]

	// Create trace
	trace, err := q.UpsertTrace(ctx, platform.UpsertTraceParams{
		ProjectID: projectID,
		TraceID:   traceID,
		Name:      testutil.StrPtr("Span Test Trace"),
	})
	require.NoError(t, err)

	// Create span using trace.ID (uuid.UUID)
	span, err := q.UpsertSpan(ctx, platform.UpsertSpanParams{
		ProjectID: projectID,
		TraceID:   trace.ID,
		SpanID:    "span-001",
		Name:      "Test Span",
	})
	require.NoError(t, err)

	assert.Equal(t, trace.ID, span.TraceID, "span should reference trace by UUID")
	assert.Equal(t, "span-001", span.SpanID)
}

func TestIngest_DuplicateEventIgnored(t *testing.T) {
	// Scenario: Duplicate event silently ignored
	// GIVEN an event with idempotency_key already exists
	// WHEN an ingest request contains the same idempotency_key
	// THEN the duplicate is silently ignored (no error)
	// AND the response does not count it as accepted (#380)

	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-event-" + uuid.New().String()[:8]
	idempotencyKey := "event-key-" + uuid.New().String()
	event := func(key *string) ingest.EventInput {
		return ingest.EventInput{TraceID: traceID, SpanID: "span-001", IdempotencyKey: key}
	}

	first, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: traceID + "-1",
		Traces:   []ingest.TraceInput{{TraceID: traceID}},
		Events:   []ingest.EventInput{event(&idempotencyKey), event(&idempotencyKey), event(nil)},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), first.EventCount)
	assert.Equal(t, int32(3), first.AcceptedCount, "one trace and two stored events")

	resent, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: traceID + "-2",
		Events:   []ingest.EventInput{event(&idempotencyKey)},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(0), resent.EventCount)
	assert.Equal(t, int32(0), resent.AcceptedCount)

	trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: traceID})
	require.NoError(t, err)
	events, err := q.ListSpanEventsByTrace(ctx, platform.ListSpanEventsByTraceParams{
		TraceID:         trace.ID,
		ProjectFilterID: testutil.PgtypeUUID(projectID),
	})
	require.NoError(t, err)
	assert.Len(t, events, 2)
}
