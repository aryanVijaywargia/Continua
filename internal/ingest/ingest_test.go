package ingest_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/jobs"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
	"github.com/continua-ai/continua/pkg/truncation"
)

func newTestService(s *store.Store) *ingest.Service {
	return ingest.NewService(s, nil, ingest.NewProcessor(s, nil), nil)
}

func newAsyncTestService(t *testing.T, s *store.Store) *ingest.Service {
	t.Helper()

	client, err := jobs.NewClient(testutil.TestDB(t), s, ingest.NewProcessor(s, nil), enginecontrol.NewService(s), nil)
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = client.Stop(context.Background())
	})

	return ingest.NewService(s, client, ingest.NewProcessor(s, nil), nil)
}

func TestIngest_RejectsMissingBatchKey(t *testing.T) {
	svc := newTestService(nil)

	resp, err := svc.Ingest(context.Background(), uuid.New(), &ingest.IngestRequest{})
	require.Nil(t, resp)
	require.Error(t, err)

	var vErr *ingest.ValidationError
	require.ErrorAs(t, err, &vErr)
	assert.Contains(t, vErr.Errors, "batch_key is required")
}

func TestIngest_RejectsInvalidBatchBeforeDBAccess(t *testing.T) {
	svc := newTestService(nil)

	resp, err := svc.Ingest(context.Background(), uuid.New(), &ingest.IngestRequest{
		BatchKey: "batch-1",
		Traces: []ingest.TraceInput{
			{TraceID: ""},
		},
		Spans: []ingest.SpanInput{
			{
				TraceID:   "",
				SpanID:    "",
				Name:      "",
				StartTime: time.Time{},
			},
		},
		Events: []ingest.EventInput{
			{
				TraceID: "",
				SpanID:  "",
			},
		},
	})

	require.Nil(t, resp)
	require.Error(t, err)

	var vErr *ingest.ValidationError
	require.ErrorAs(t, err, &vErr)
	assert.Contains(t, vErr.Errors, "trace[0] missing required field: trace_id")
	assert.Contains(t, vErr.Errors, "span[0] missing required field: trace_id")
	assert.Contains(t, vErr.Errors, "span[0] missing required field: span_id")
	assert.Contains(t, vErr.Errors, "span[0] missing required field: name")
	assert.Contains(t, vErr.Errors, "span[0] missing required field: start_time")
	assert.Contains(t, vErr.Errors, "event[0] missing required field: trace_id")
	assert.Contains(t, vErr.Errors, "event[0] missing required field: span_id")
}

func TestIngest_RejectsTotalTokensOnlySpan(t *testing.T) {
	svc := newTestService(nil)

	total := int64(123)
	resp, err := svc.Ingest(context.Background(), uuid.New(), &ingest.IngestRequest{
		BatchKey: "batch-1",
		Spans: []ingest.SpanInput{
			{
				TraceID:     "trace-1",
				SpanID:      "span-1",
				Name:        "span",
				StartTime:   time.Now(),
				TotalTokens: &total,
			},
		},
	})

	require.Nil(t, resp)
	require.Error(t, err)

	var vErr *ingest.ValidationError
	require.ErrorAs(t, err, &vErr)
	require.NotEmpty(t, vErr.Errors)
	assert.Contains(t, vErr.Errors[0], "unsupported token format")
}

// A span that ends before it starts used to be stored as completed with a negative
// duration (#387).
func TestIngest_RejectsSpanThatEndsBeforeItStarts(t *testing.T) {
	svc := newTestService(nil)

	start := time.Now()
	end := start.Add(-time.Second)
	resp, err := svc.Ingest(context.Background(), uuid.New(), &ingest.IngestRequest{
		BatchKey: "batch-1",
		Spans: []ingest.SpanInput{
			{
				TraceID:   "trace-1",
				SpanID:    "span-1",
				Name:      "span",
				StartTime: start,
				EndTime:   &end,
			},
		},
	})

	require.Nil(t, resp)
	var vErr *ingest.ValidationError
	require.ErrorAs(t, err, &vErr)
	assert.Contains(t, vErr.Errors, "span[0] end_time is before start_time")
}

func TestIngest_RejectsSyntheticTimelineEventTypes(t *testing.T) {
	svc := newTestService(nil)

	eventType := "span_started"
	resp, err := svc.Ingest(context.Background(), uuid.New(), &ingest.IngestRequest{
		BatchKey: "batch-1",
		Events: []ingest.EventInput{
			{
				TraceID:   "trace-1",
				SpanID:    "span-1",
				EventType: &eventType,
			},
		},
	})

	require.Nil(t, resp)
	require.Error(t, err)

	var vErr *ingest.ValidationError
	require.ErrorAs(t, err, &vErr)
	assert.Contains(t, vErr.Errors, "event[0] invalid event_type: span_started")
}

func TestIngest_AcceptsSemanticEventTypes(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.NewString()[:8]
	start := time.Now().UTC()
	stateChangeType := "state_change"
	decisionType := "decision"

	resp, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: "batch-" + uuid.NewString()[:8],
		Traces: []ingest.TraceInput{
			{
				TraceID:   traceID,
				Name:      testutil.StrPtr("semantic trace"),
				StartTime: &start,
			},
		},
		Spans: []ingest.SpanInput{
			{
				TraceID:   traceID,
				SpanID:    "span-1",
				Name:      "semantic span",
				StartTime: start,
			},
		},
		Events: []ingest.EventInput{
			{
				TraceID:   traceID,
				SpanID:    "span-1",
				EventType: &stateChangeType,
				Payload: map[string]any{
					"key":       "status",
					"old_value": "pending",
					"new_value": "running",
				},
			},
			{
				TraceID:   traceID,
				SpanID:    "span-1",
				EventType: &decisionType,
				Payload: map[string]any{
					"question": "route request?",
					"chosen":   "fast-path",
				},
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, int32(2), resp.EventCount)

	trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)

	events, err := q.ListSpanEventsByTrace(ctx, platform.ListSpanEventsByTraceParams{
		TraceID:         trace.ID,
		ProjectFilterID: testutil.PgtypeUUID(projectID),
	})
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.ElementsMatch(
		t,
		[]string{stateChangeType, decisionType},
		[]string{events[0].EventType, events[1].EventType},
	)
}

func TestIngest_WarnsForMissingSemanticEventFieldsButStillAccepts(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.NewString()[:8]
	start := time.Now().UTC()
	stateChangeType := "state_change"
	decisionType := "decision"

	var logBuffer bytes.Buffer
	originalWriter := log.Writer()
	originalFlags := log.Flags()
	log.SetOutput(&logBuffer)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(originalWriter)
		log.SetFlags(originalFlags)
	})

	resp, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: "batch-" + uuid.NewString()[:8],
		Traces: []ingest.TraceInput{
			{
				TraceID:   traceID,
				Name:      testutil.StrPtr("warning trace"),
				StartTime: &start,
			},
		},
		Spans: []ingest.SpanInput{
			{
				TraceID:   traceID,
				SpanID:    "span-1",
				Name:      "warning span",
				StartTime: start,
			},
		},
		Events: []ingest.EventInput{
			{
				TraceID:   traceID,
				SpanID:    "span-1",
				EventType: &stateChangeType,
				Payload: map[string]any{
					"old_value": "pending",
					"new_value": "running",
				},
			},
			{
				TraceID:   traceID,
				SpanID:    "span-1",
				EventType: &decisionType,
				Payload: map[string]any{
					"question": "route request?",
				},
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, int32(2), resp.EventCount)

	trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)

	events, err := q.ListSpanEventsByTrace(ctx, platform.ListSpanEventsByTraceParams{
		TraceID:         trace.ID,
		ProjectFilterID: testutil.PgtypeUUID(projectID),
	})
	require.NoError(t, err)
	require.Len(t, events, 2)

	logOutput := logBuffer.String()
	assert.Contains(t, logOutput, "[WARN] ingest state_change event missing semantic payload field 'key'")
	assert.Contains(t, logOutput, "[WARN] ingest decision event missing semantic payload fields")
}

func TestIngest_RejectsInvalidEventLevel(t *testing.T) {
	svc := newTestService(nil)

	level := "verbose"
	resp, err := svc.Ingest(context.Background(), uuid.New(), &ingest.IngestRequest{
		BatchKey: "batch-1",
		Events: []ingest.EventInput{
			{
				TraceID: "trace-1",
				SpanID:  "span-1",
				Level:   &level,
			},
		},
	})

	require.Nil(t, resp)
	require.Error(t, err)

	var vErr *ingest.ValidationError
	require.ErrorAs(t, err, &vErr)
	assert.Contains(t, vErr.Errors, "event[0] invalid level: verbose")
}

// Values the store cannot hold or the API cannot serve back are rejected before any
// write, so they fail as a 400 instead of a 500 or an unreadable record.
func TestIngest_RejectsUnstorableValues(t *testing.T) {
	svc := newTestService(nil)
	start := time.Now().UTC()
	farFuture := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	beforeEpoch := time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC)
	longID := strings.Repeat("x", ingest.MaxIdentityBytes+1)
	span := func(edit func(*ingest.SpanInput)) []ingest.SpanInput {
		s := ingest.SpanInput{TraceID: "t", SpanID: "s", Name: "op", StartTime: start}
		edit(&s)
		return []ingest.SpanInput{s}
	}

	tests := []struct {
		name    string
		req     ingest.IngestRequest
		wantErr string
	}{
		{
			name:    "far-future trace start_time",
			req:     ingest.IngestRequest{Traces: []ingest.TraceInput{{TraceID: "t", StartTime: &farFuture}}},
			wantErr: "trace[0] start_time out of range",
		},
		{
			name:    "far-future span end_time",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.EndTime = &farFuture })},
			wantErr: "span[0] end_time out of range",
		},
		{
			name:    "event_ts before the epoch",
			req:     ingest.IngestRequest{Events: []ingest.EventInput{{TraceID: "t", SpanID: "s", EventTs: &beforeEpoch}}},
			wantErr: "event[0] event_ts out of range",
		},
		{
			name:    "unknown trace status",
			req:     ingest.IngestRequest{Traces: []ingest.TraceInput{{TraceID: "t", Status: testutil.StrPtr("banana")}}},
			wantErr: "trace[0] invalid status: banana",
		},
		{
			name:    "unknown span status",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.Status = testutil.StrPtr("banana") })},
			wantErr: "span[0] invalid status: banana",
		},
		{
			name:    "unknown span type",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.Type = testutil.StrPtr("weird") })},
			wantErr: "span[0] invalid type: weird",
		},
		{
			name:    "unknown span level",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.Level = testutil.StrPtr("loud") })},
			wantErr: "span[0] invalid level: loud",
		},
		{
			name:    "whitespace-only trace_id",
			req:     ingest.IngestRequest{Traces: []ingest.TraceInput{{TraceID: "   "}}},
			wantErr: "trace[0] missing required field: trace_id",
		},
		{
			name:    "NUL in a trace name",
			req:     ingest.IngestRequest{Traces: []ingest.TraceInput{{TraceID: "t", Name: testutil.StrPtr("a\x00b")}}},
			wantErr: "trace[0] contains a NUL character",
		},
		{
			name: "NUL in a nested span payload",
			req: ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) {
				s.Output = map[string]any{"stdout": []any{"ok", "bin\x00ary"}}
			})},
			wantErr: "span[0] contains a NUL character",
		},
		{
			name: "NUL in an event payload key",
			req: ingest.IngestRequest{Events: []ingest.EventInput{{
				TraceID: "t", SpanID: "s", Payload: map[string]any{"k\x00": 1},
			}}},
			wantErr: "event[0] contains a NUL character",
		},
		{
			name:    "span total_cost past NUMERIC(12,6)",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.TotalCost = testutil.Ptr(1e6) })},
			wantErr: "span[0] total_cost out of range",
		},
		// A negative count lowered the trace totals, and two counts near MaxInt64
		// overflowed the bigint rollup sum (#503).
		{
			name:    "negative prompt_tokens",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.PromptTokens = testutil.Int64Ptr(-1) })},
			wantErr: "span[0] prompt_tokens out of range: -1",
		},
		{
			name:    "completion_tokens near MaxInt64",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.CompletionTokens = testutil.Int64Ptr(math.MaxInt64) })},
			wantErr: "span[0] completion_tokens out of range",
		},
		{
			name: "total_tokens past MaxTokenCount",
			req: ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) {
				s.PromptTokens, s.TotalTokens = testutil.Int64Ptr(1), testutil.Int64Ptr(ingest.MaxTokenCount+1)
			})},
			wantErr: "span[0] total_tokens out of range",
		},
		// Each id below lands in a btree-indexed column, and a Postgres btree tuple caps
		// out at 2704 bytes: past that the write failed the whole batch with a 500.
		{
			name:    "long batch_key",
			req:     ingest.IngestRequest{BatchKey: longID},
			wantErr: "batch_key is 513 bytes, the limit is 512",
		},
		{
			name:    "long trace_id",
			req:     ingest.IngestRequest{Traces: []ingest.TraceInput{{TraceID: longID}}},
			wantErr: "trace[0] trace_id is 513 bytes, the limit is 512",
		},
		{
			name:    "long session_id",
			req:     ingest.IngestRequest{Traces: []ingest.TraceInput{{TraceID: "t", SessionID: &longID}}},
			wantErr: "trace[0] session_id is 513 bytes, the limit is 512",
		},
		{
			name: "long session.user_id",
			req: ingest.IngestRequest{Traces: []ingest.TraceInput{{
				TraceID: "t", SessionID: testutil.StrPtr("s"), SessionContext: ingest.SessionContextInput{UserID: &longID},
			}}},
			wantErr: "trace[0] session.user_id is 513 bytes, the limit is 512",
		},
		{
			name:    "long span trace_id",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.TraceID = longID })},
			wantErr: "span[0] trace_id is 513 bytes, the limit is 512",
		},
		{
			name:    "long span_id",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.SpanID = longID })},
			wantErr: "span[0] span_id is 513 bytes, the limit is 512",
		},
		{
			name:    "long parent_span_id",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.ParentSpanID = &longID })},
			wantErr: "span[0] parent_span_id is 513 bytes, the limit is 512",
		},
		{
			name:    "long event span_id",
			req:     ingest.IngestRequest{Events: []ingest.EventInput{{TraceID: "t", SpanID: longID}}},
			wantErr: "event[0] span_id is 513 bytes, the limit is 512",
		},
		{
			name:    "long event idempotency_key",
			req:     ingest.IngestRequest{Events: []ingest.EventInput{{TraceID: "t", SpanID: "s", IdempotencyKey: &longID}}},
			wantErr: "event[0] idempotency_key is 513 bytes, the limit is 512",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := tc.req
			req.BatchKey = cmp.Or(req.BatchKey, "batch-1")
			resp, err := svc.Ingest(context.Background(), uuid.New(), &req)
			require.Nil(t, resp)

			var vErr *ingest.ValidationError
			require.ErrorAs(t, err, &vErr)
			require.Len(t, vErr.Errors, 1, "errors: %v", vErr.Errors)
			assert.Contains(t, vErr.Errors[0], tc.wantErr)
		})
	}
}

func TestIngest_AcceptsNonUUIDSessionKey(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.NewString()[:8]
	sessionKey := "checkout-flow-42"

	resp, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: "batch-" + uuid.NewString()[:8],
		Traces: []ingest.TraceInput{
			{
				TraceID:   traceID,
				SessionID: &sessionKey,
				Name:      testutil.StrPtr("session key trace"),
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)

	trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)
	require.True(t, trace.SessionID.Valid, "trace should be linked to session")

	session, err := q.GetSession(ctx, trace.SessionID.Bytes)
	require.NoError(t, err)
	assert.Equal(t, sessionKey, session.ExternalID)
}

func TestIngest_UUIDLookingSessionKeyIsTreatedAsExternalID(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	traceID := "trace-" + uuid.NewString()[:8]
	sessionKey := uuid.NewString()

	resp, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: "batch-" + uuid.NewString()[:8],
		Traces: []ingest.TraceInput{
			{
				TraceID:   traceID,
				SessionID: &sessionKey,
				Name:      testutil.StrPtr("uuid-looking session key trace"),
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)

	trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{
		ProjectID: projectID,
		TraceID:   traceID,
	})
	require.NoError(t, err)
	require.True(t, trace.SessionID.Valid, "trace should be linked to session")

	session, err := q.GetSession(ctx, trace.SessionID.Bytes)
	require.NoError(t, err)
	assert.Equal(t, sessionKey, session.ExternalID)
}

// A later batch that names another session used to move the trace there, leaving the
// first session listing nothing. The first session a trace gets is the one it keeps.
func TestIngest_TraceKeepsItsFirstSession(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	q := s.Queries()
	projectID := testutil.CreateTestProject(t, ctx, q)

	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	tests := []struct {
		name         string
		firstSession *string
		wantWarning  bool
	}{
		{name: "a different session is rejected", firstSession: testutil.StrPtr("first-" + uuid.NewString()[:8]), wantWarning: true},
		{name: "a trace with no session takes the first one named", firstSession: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs.Reset()
			traceID := "trace-" + uuid.NewString()[:8]
			laterSession := "later-" + uuid.NewString()[:8]
			ingestTrace := func(sessionID *string, spanID string) {
				t.Helper()
				_, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
					BatchKey: "batch-" + uuid.NewString()[:8],
					Traces:   []ingest.TraceInput{{TraceID: traceID, SessionID: sessionID}},
					Spans: []ingest.SpanInput{{
						TraceID: traceID, SpanID: spanID, Name: spanID, StartTime: time.Now(),
					}},
				})
				require.NoError(t, err)
			}

			ingestTrace(tt.firstSession, "span-1")
			ingestTrace(&laterSession, "span-2")

			trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: traceID})
			require.NoError(t, err)
			require.True(t, trace.SessionID.Valid)
			session, err := q.GetSession(ctx, trace.SessionID.Bytes)
			require.NoError(t, err)
			assert.Equal(t, *cmp.Or(tt.firstSession, &laterSession), session.ExternalID)

			spans, err := q.ListSpansByTrace(ctx, platform.ListSpansByTraceParams{TraceID: trace.ID})
			require.NoError(t, err)
			assert.Len(t, spans, 2, "spans from both batches land on the trace")

			if !tt.wantWarning {
				assert.Empty(t, logs.String())
				return
			}
			assertSessionKeptWarning(t, logs.Bytes(), projectID, traceID, *tt.firstSession, laterSession)
			assert.Zero(t, countSessions(t, pool, projectID, laterSession),
				"the rejected session is not created, so it does not list with 0 traces")
		})
	}
}

func TestIngest_FirstSessionInOneBatchWins(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	q := s.Queries()
	projectID := testutil.CreateTestProject(t, ctx, q)

	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	traceID := "trace-" + uuid.NewString()[:8]
	// The rejected session sorts first, so the session upserts do not visit the traces
	// in request order.
	first, second := "z-first-"+uuid.NewString()[:8], "a-second-"+uuid.NewString()[:8]
	_, err := newTestService(s).Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: "batch-" + uuid.NewString()[:8],
		Traces: []ingest.TraceInput{
			{TraceID: traceID, SessionID: &first},
			{TraceID: traceID, SessionID: &second},
		},
	})
	require.NoError(t, err)

	trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: traceID})
	require.NoError(t, err)
	session, err := q.GetSession(ctx, trace.SessionID.Bytes)
	require.NoError(t, err)
	assert.Equal(t, first, session.ExternalID)
	assert.Zero(t, countSessions(t, pool, projectID, second))
	assertSessionKeptWarning(t, logs.Bytes(), projectID, traceID, first, second)
}

func assertSessionKeptWarning(t *testing.T, logs []byte, projectID uuid.UUID, traceID, kept, rejected string) {
	t.Helper()
	var record map[string]any
	require.NoError(t, json.Unmarshal(logs, &record), "logs: %s", logs)
	assert.Equal(t, "WARN", record["level"])
	assert.Equal(t, "trace_session_kept", record["msg"])
	assert.Equal(t, projectID.String(), record["project_id"])
	assert.Equal(t, traceID, record["trace_id"])
	assert.Equal(t, kept, record["kept_session_id"])
	assert.Equal(t, rejected, record["rejected_session_id"])
}

func countSessions(t *testing.T, pool *pgxpool.Pool, projectID uuid.UUID, externalID string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(),
		"SELECT count(*) FROM sessions WHERE project_id = $1 AND external_id = $2", projectID, externalID).Scan(&n))
	return n
}

func TestAcceptAsync_StoresPayloadAndReturnsAccepted(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newAsyncTestService(t, s)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	rawPayload := []byte(`{"batch_key":"batch-async","traces":[]}`)

	resp, err := svc.AcceptAsync(ctx, projectID, &ingest.IngestRequest{
		BatchKey: "batch-async",
	}, rawPayload)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "accepted", resp.Status)
	assert.NotEqual(t, uuid.Nil, resp.BatchID)

	batch, err := s.GetBatch(ctx, resp.BatchID)
	require.NoError(t, err)
	assert.Equal(t, "queued", batch.Status)

	payload, err := s.GetBatchPayload(ctx, resp.BatchID)
	require.NoError(t, err)
	assert.Equal(t, int32(len(rawPayload)), payload.ByteSize)

	decoded, err := ingest.DecompressPayload(payload.PayloadBytes)
	require.NoError(t, err)
	assert.Equal(t, rawPayload, decoded)
}

func TestAcceptAsync_DuplicateReturnsExistingBatchID(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newAsyncTestService(t, s)
	q := s.Queries()

	projectID := testutil.CreateTestProject(t, ctx, q)
	req := &ingest.IngestRequest{BatchKey: "batch-dup-async"}
	rawPayload := []byte(`{"batch_key":"batch-dup-async"}`)

	first, err := svc.AcceptAsync(ctx, projectID, req, rawPayload)
	require.NoError(t, err)

	second, err := svc.AcceptAsync(ctx, projectID, req, rawPayload)
	require.NoError(t, err)

	assert.Equal(t, "duplicate", second.Status)
	assert.Equal(t, first.BatchID, second.BatchID)

	payload, err := s.GetBatchPayload(ctx, first.BatchID)
	require.NoError(t, err)
	decoded, err := ingest.DecompressPayload(payload.PayloadBytes)
	require.NoError(t, err)
	assert.Equal(t, rawPayload, decoded)
}

// A record that does not restate a span's settled fields must not revert them: a late
// start record or a status-less patch keeps the status, kind, level, and input
// truncation state, and failed stays sticky (#318).
func TestIngest_LateSpanRecordKeepsSettledFields(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	q := s.Queries()
	projectID := testutil.CreateTestProject(t, ctx, q)

	start := time.Now().UTC().Add(-time.Minute)
	end := start.Add(time.Second)

	tests := []struct {
		name        string
		firstStatus string
		late        ingest.SpanInput
		wantStatus  string
	}{
		{
			name:        "late start record",
			firstStatus: "completed",
			late:        ingest.SpanInput{Status: testutil.StrPtr("running")},
			wantStatus:  "completed",
		},
		{
			name:        "status-less output patch",
			firstStatus: "completed",
			late:        ingest.SpanInput{Output: map[string]any{"late": true}},
			wantStatus:  "completed",
		},
		{
			name:        "completed record after failure",
			firstStatus: "failed",
			late:        ingest.SpanInput{Status: testutil.StrPtr("completed"), EndTime: &end},
			wantStatus:  "failed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			traceID := "trace-" + uuid.NewString()[:8]
			_, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
				BatchKey: traceID + "-end",
				Traces:   []ingest.TraceInput{{TraceID: traceID}},
				Spans: []ingest.SpanInput{{
					TraceID:   traceID,
					SpanID:    "s",
					Name:      "op",
					Type:      testutil.StrPtr("llm"),
					Level:     testutil.StrPtr("warning"),
					Status:    &tc.firstStatus,
					StartTime: start,
					EndTime:   &end,
					Input:     strings.Repeat("x", truncation.DefaultMaxBytes+1),
				}},
			})
			require.NoError(t, err)

			late := tc.late
			late.TraceID, late.SpanID, late.Name, late.StartTime = traceID, "s", "op", start
			_, err = svc.Ingest(ctx, projectID, &ingest.IngestRequest{
				BatchKey: traceID + "-late",
				Spans:    []ingest.SpanInput{late},
			})
			require.NoError(t, err)

			trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: traceID})
			require.NoError(t, err)
			span, err := q.GetSpanByExternalID(ctx, platform.GetSpanByExternalIDParams{TraceID: trace.ID, SpanID: "s"})
			require.NoError(t, err)

			assert.Equal(t, tc.wantStatus, span.Status)
			assert.Equal(t, "llm", span.Type)
			assert.Equal(t, "warning", span.Level)
			require.NotNil(t, span.InputTruncated)
			assert.True(t, *span.InputTruncated)
			assert.NotNil(t, span.InputOriginalSizeBytes)
			assert.True(t, span.EndTime.Valid)
		})
	}
}

func TestIngest_SpanPayloadPatchReplacesTruncationState(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	q := s.Queries()
	projectID := testutil.CreateTestProject(t, ctx, q)

	traceID := "trace-" + uuid.NewString()[:8]
	start := time.Now().UTC()
	for i, input := range []any{strings.Repeat("x", truncation.DefaultMaxBytes+1), "small"} {
		req := &ingest.IngestRequest{
			BatchKey: fmt.Sprintf("%s-%d", traceID, i),
			Spans:    []ingest.SpanInput{{TraceID: traceID, SpanID: "s", Name: "op", StartTime: start, Input: input}},
		}
		if i == 0 {
			req.Traces = []ingest.TraceInput{{TraceID: traceID}}
		}
		_, err := svc.Ingest(ctx, projectID, req)
		require.NoError(t, err)
	}

	trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: traceID})
	require.NoError(t, err)
	span, err := q.GetSpanByExternalID(ctx, platform.GetSpanByExternalIDParams{TraceID: trace.ID, SpanID: "s"})
	require.NoError(t, err)

	require.NotNil(t, span.InputTruncated)
	assert.False(t, *span.InputTruncated)
	assert.Nil(t, span.InputOriginalSizeBytes)
	assert.Nil(t, span.InputTruncationReason)
}

// A trace that has settled is not reopened by a late start record, and failed stays
// sticky; a supplied terminal status still applies (#371).
func TestIngest_LateTraceRecordKeepsSettledStatus(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	svc := newTestService(s)
	q := s.Queries()
	projectID := testutil.CreateTestProject(t, ctx, q)

	tests := []struct {
		name        string
		first, late *string
		want        string
	}{
		{"late start record", testutil.StrPtr("completed"), testutil.StrPtr("running"), "completed"},
		{"status-less record", testutil.StrPtr("completed"), nil, "completed"},
		{"completed after failure", testutil.StrPtr("failed"), testutil.StrPtr("completed"), "failed"},
		{"failure after completion", testutil.StrPtr("completed"), testutil.StrPtr("failed"), "failed"},
		{"completion of a running trace", testutil.StrPtr("running"), testutil.StrPtr("completed"), "completed"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			traceID := "trace-" + uuid.NewString()[:8]
			for i, status := range []*string{tc.first, tc.late} {
				_, err := svc.Ingest(ctx, projectID, &ingest.IngestRequest{
					BatchKey: fmt.Sprintf("%s-%d", traceID, i),
					Traces:   []ingest.TraceInput{{TraceID: traceID, Status: status}},
				})
				require.NoError(t, err)
			}

			trace, err := q.GetTraceByExternalID(ctx, platform.GetTraceByExternalIDParams{ProjectID: projectID, TraceID: traceID})
			require.NoError(t, err)
			assert.Equal(t, tc.want, trace.Status)
		})
	}
}
