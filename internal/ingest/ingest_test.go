package ingest_test

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/schema"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
	"github.com/continua-ai/continua/internal/testutil"
	"github.com/continua-ai/continua/pkg/truncation"
)

func newTestService(s store.Store) *ingest.Service {
	return ingest.NewService(s, ingest.NewProcessor(s))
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
	s := testutil.NewStore(t)
	ctx := context.Background()
	svc := newTestService(s)
	projectID := testutil.CreateProject(t, s).ID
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

	events, err := s.ListSpanEventsByTrace(ctx, store.BoundScope(projectID), testutil.TraceByExternalID(t, s, projectID, traceID).ID)
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.ElementsMatch(
		t,
		[]string{stateChangeType, decisionType},
		[]string{events[0].EventType, events[1].EventType},
	)
}

func TestIngest_WarnsForMissingSemanticEventFieldsButStillAccepts(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	svc := newTestService(s)
	projectID := testutil.CreateProject(t, s).ID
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

	events, err := s.ListSpanEventsByTrace(ctx, store.BoundScope(projectID), testutil.TraceByExternalID(t, s, projectID, traceID).ID)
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
		// A trace record that ended before it started gave the trace a negative
		// duration_ms; spans already had this check (#382).
		{
			name:    "trace that ends before it starts",
			req:     ingest.IngestRequest{Traces: []ingest.TraceInput{{TraceID: "t", StartTime: &start, EndTime: testutil.Ptr(start.Add(-time.Second))}}},
			wantErr: "trace[0] end_time is before start_time",
		},
		// A negative cost lowered the trace's total cost (#382).
		{
			name:    "negative span total_cost",
			req:     ingest.IngestRequest{Spans: span(func(s *ingest.SpanInput) { s.TotalCost = testutil.Ptr(-0.01) })},
			wantErr: "span[0] total_cost out of range: -0.01 is not between 0 and 999999.999999",
		},
		// An event_type outside the contract's enum was stored and read back as custom,
		// where an unknown span type or status is rejected (#382).
		{
			name:    "unknown event_type",
			req:     ingest.IngestRequest{Events: []ingest.EventInput{{TraceID: "t", SpanID: "s", EventType: testutil.StrPtr("party")}}},
			wantErr: "event[0] invalid event_type: party",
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
	s := testutil.NewStore(t)
	ctx := context.Background()
	svc := newTestService(s)
	projectID := testutil.CreateProject(t, s).ID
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

	trace := testutil.TraceByExternalID(t, s, projectID, traceID)
	assert.Equal(t, &sessionKey, trace.SessionExternalID, "the trace is linked to the session")
}

func TestIngest_UUIDLookingSessionKeyIsTreatedAsExternalID(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	svc := newTestService(s)
	projectID := testutil.CreateProject(t, s).ID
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

	trace := testutil.TraceByExternalID(t, s, projectID, traceID)
	assert.Equal(t, &sessionKey, trace.SessionExternalID, "the trace is linked to the session")
}

// A later batch that names another session used to move the trace there, leaving the
// first session listing nothing. The first session a trace gets is the one it keeps.
func TestIngest_TraceKeepsItsFirstSession(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	svc := newTestService(s)
	projectID := testutil.CreateProject(t, s).ID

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

			trace := testutil.TraceByExternalID(t, s, projectID, traceID)
			assert.Equal(t, cmp.Or(tt.firstSession, &laterSession), trace.SessionExternalID)

			spans, err := s.ListSpanSummariesByTrace(ctx, store.BoundScope(projectID), trace.ID)
			require.NoError(t, err)
			assert.Len(t, spans, 2, "spans from both batches land on the trace")

			if !tt.wantWarning {
				assert.Empty(t, logs.String())
				return
			}
			assertSessionKeptWarning(t, logs.Bytes(), projectID, traceID, *tt.firstSession, laterSession)
			assert.Zero(t, countSessions(t, s, projectID, laterSession),
				"the rejected session is not created, so it does not list with 0 traces")
		})
	}
}

func TestIngest_FirstSessionInOneBatchWins(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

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

	assert.Equal(t, &first, testutil.TraceByExternalID(t, s, projectID, traceID).SessionExternalID)
	assert.Zero(t, countSessions(t, s, projectID, second))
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

func countSessions(t *testing.T, s store.Store, projectID uuid.UUID, externalID string) int {
	t.Helper()
	result, err := s.ListSessionsFiltered(context.Background(), store.SessionFilter{
		Scope: store.BoundScope(projectID), Query: externalID, Limit: 100,
	})
	require.NoError(t, err)
	n := 0
	for _, session := range result.Sessions {
		if session.ExternalID == externalID {
			n++
		}
	}
	return n
}

// spanByExternalID reads the span spanID of the trace with the external id traceID.
func spanByExternalID(t *testing.T, s store.Store, projectID uuid.UUID, traceID, spanID string) store.SpanSummary {
	t.Helper()
	trace := testutil.TraceByExternalID(t, s, projectID, traceID)
	spans, err := s.ListSpanSummariesByTrace(context.Background(), store.BoundScope(projectID), trace.ID)
	require.NoError(t, err)
	for _, span := range spans {
		if span.SpanID == spanID {
			return span
		}
	}
	t.Fatalf("trace %q has no span %q", traceID, spanID)
	return store.SpanSummary{}
}

// A record that does not restate a span's settled fields must not revert them: a late
// start record or a status-less patch keeps the status, kind, level, and input
// truncation state, and failed stays sticky (#318).
func TestIngest_LateSpanRecordKeepsSettledFields(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	svc := newTestService(s)
	projectID := testutil.CreateProject(t, s).ID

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

			// No store read returns a span's level. The store tests pin that a default
			// level keeps the stored one.
			span := spanByExternalID(t, s, projectID, traceID, "s")
			assert.Equal(t, tc.wantStatus, span.Status)
			assert.Equal(t, "llm", span.Type)
			require.NotNil(t, span.InputTruncated)
			assert.True(t, *span.InputTruncated)
			assert.NotNil(t, span.InputOriginalSizeBytes)
			assert.NotNil(t, span.EndTime)
		})
	}
}

func TestIngest_SpanPayloadPatchReplacesTruncationState(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	svc := newTestService(s)
	projectID := testutil.CreateProject(t, s).ID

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

	span := spanByExternalID(t, s, projectID, traceID, "s")
	require.NotNil(t, span.InputTruncated)
	assert.False(t, *span.InputTruncated)
	assert.Nil(t, span.InputOriginalSizeBytes)
	assert.Nil(t, span.InputTruncationReason)
}

// A trace that has settled is not reopened by a late start record, and failed stays
// sticky; a supplied terminal status still applies (#371).
func TestIngest_LateTraceRecordKeepsSettledStatus(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	svc := newTestService(s)
	projectID := testutil.CreateProject(t, s).ID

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

			assert.Equal(t, tc.want, testutil.TraceByExternalID(t, s, projectID, traceID).Status)
		})
	}
}

// A batch that a server stored before ingest kept payload hashes (SQLite schema 0002,
// Postgres migration 000029) has no hash to compare. A resend of its batch_key stays a
// duplicate whatever it holds, as before: nothing tells a changed batch from the same
// one (#379).
func TestIngest_BatchStoredBeforePayloadHashesStaysADuplicate(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	require.NoError(t, err)
	initSQL, err := fs.ReadFile(schema.Platform, "0001_init.sql")
	require.NoError(t, err)
	require.NoError(t, sqlite.Migrate(ctx, db, "platform", fstest.MapFS{"0001_init.sql": {Data: initSQL}}))
	projectID := uuid.New()
	_, err = db.ExecContext(ctx, "INSERT INTO projects (id, name, created_at, updated_at) VALUES (?, 'before', 0, 0)", projectID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx,
		"INSERT INTO ingest_batches (id, project_id, batch_key, created_at) VALUES (?, ?, 'stored-before', 0)", uuid.New(), projectID)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	s, err := sqlite.Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	resp, err := newTestService(s).Ingest(ctx, projectID, &ingest.IngestRequest{
		BatchKey: "stored-before", Traces: []ingest.TraceInput{{TraceID: "trace-1"}},
	})
	require.NoError(t, err)
	assert.Equal(t, string(ingest.IngestStatusDuplicate), resp.Status)
}

// The batch hash used to keep each time's zone offset, so a resend that wrote the same
// instants with another offset (+01:00 for Z) was a 409 batch_key_conflict.
func TestIngest_ResendWithOtherZoneOffsetsIsADuplicate(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	svc := newTestService(s)
	projectID := testutil.CreateProject(t, s).ID
	start := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)
	batch := func(zone *time.Location) *ingest.IngestRequest {
		at := func(d time.Duration) time.Time { return start.Add(d).In(zone) }
		return &ingest.IngestRequest{
			BatchKey: "zone-offsets",
			Traces:   []ingest.TraceInput{{TraceID: "t", StartTime: testutil.Ptr(at(0)), EndTime: testutil.Ptr(at(time.Second))}},
			Spans: []ingest.SpanInput{{
				TraceID: "t", SpanID: "s", Name: "op", StartTime: at(0), EndTime: testutil.Ptr(at(time.Second)),
			}},
			Events: []ingest.EventInput{{TraceID: "t", SpanID: "s", EventTs: testutil.Ptr(at(time.Millisecond))}},
		}
	}

	first, err := svc.Ingest(ctx, projectID, batch(time.UTC))
	require.NoError(t, err)
	require.Equal(t, string(ingest.IngestStatusOK), first.Status)

	resent, err := svc.Ingest(ctx, projectID, batch(time.FixedZone("UTC+1", 3600)))
	require.NoError(t, err)
	assert.Equal(t, string(ingest.IngestStatusDuplicate), resent.Status)
	assert.Equal(t, first.BatchID, resent.BatchID)
}
