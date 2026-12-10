package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/engine/pkg/sqlitespike"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/pkg/truncation"
)

// The sync ingest write path (internal/ingest Processor.ProcessBatch plus the
// service's batch claim, and the rollup job run inline instead of on River),
// ported to SQLite with hand-written SQL.

var errDuplicate = errors.New("duplicate batch")

type ingestStore struct {
	db        *sqlitespike.DB
	projectID string
	idV7      bool
	stmts     map[string]*sql.Stmt
}

const (
	qClaimBatch = `INSERT INTO ingest_batches (id, project_id, batch_key, status, server_received_at, processing_started_at, attempt_count, created_at)
		VALUES (?, ?, ?, 'processing', ?, ?, 1, ?) ON CONFLICT (project_id, batch_key) DO NOTHING RETURNING id`

	// UpsertSessionContext: first non-empty wins; metadata merges with the
	// stored keys winning (jsonb || becomes json_patch).
	qUpsertSession = `INSERT INTO sessions (id, project_id, external_id, name, user_id, metadata, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (project_id, external_id) DO UPDATE SET
			name = COALESCE(NULLIF(sessions.name, ''), NULLIF(excluded.name, '')),
			user_id = COALESCE(NULLIF(sessions.user_id, ''), NULLIF(excluded.user_id, '')),
			metadata = json_patch(COALESCE(excluded.metadata, '{}'), COALESCE(sessions.metadata, '{}')),
			updated_at = excluded.updated_at
		RETURNING id`

	// UpsertTrace with patch semantics. GREATEST/LEAST become the scalar
	// max()/min(), which return NULL when an argument is NULL, so the
	// COALESCE fallbacks keep the Postgres result.
	qUpsertTrace = `INSERT INTO traces (id, project_id, session_id, trace_id, name, user_id, tags, environment, release,
			metadata, input, output, status, start_time, end_time, server_received_at, created_at, updated_at)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?16, ?16)
		ON CONFLICT (project_id, trace_id) DO UPDATE SET
			session_id = COALESCE(excluded.session_id, traces.session_id),
			name = COALESCE(excluded.name, traces.name),
			user_id = COALESCE(excluded.user_id, traces.user_id),
			tags = CASE WHEN excluded.tags IS NOT NULL AND json_array_length(excluded.tags) > 0 THEN excluded.tags ELSE traces.tags END,
			environment = COALESCE(excluded.environment, traces.environment),
			release = COALESCE(excluded.release, traces.release),
			metadata = CASE WHEN excluded.metadata IS NOT NULL THEN json_patch(COALESCE(traces.metadata, '{}'), excluded.metadata) ELSE traces.metadata END,
			input = COALESCE(excluded.input, traces.input),
			output = COALESCE(excluded.output, traces.output),
			status = CASE WHEN traces.status IN ('failed', 'error') THEN traces.status
				WHEN excluded.status = 'running' THEN traces.status ELSE excluded.status END,
			start_time = COALESCE(min(traces.start_time, excluded.start_time), traces.start_time, excluded.start_time),
			end_time = COALESCE(max(traces.end_time, excluded.end_time), traces.end_time, excluded.end_time),
			updated_at = excluded.updated_at,
			version = traces.version + 1
		RETURNING id`

	qLookupTrace = `SELECT id FROM traces WHERE project_id = ? AND trace_id = ?`

	qUpsertSpan = `INSERT INTO spans (id, project_id, trace_id, span_id, parent_span_id, name, type, status, status_message, level,
			start_time, end_time, server_received_at, duration_ms,
			input, input_truncated, input_original_size_bytes, input_truncation_reason,
			output, output_truncated, output_original_size_bytes, output_truncation_reason,
			model, provider, prompt_tokens, completion_tokens, total_tokens, total_cost, metadata, sequence, depth,
			created_at, updated_at)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, (?12 - ?11) / 1000,
			?14, ?15, ?16, ?17, ?18, ?19, ?20, ?21, ?22, ?23, ?24, ?25, ?26, ?27, ?28, ?29, ?30, ?13, ?13)
		ON CONFLICT (trace_id, span_id) DO UPDATE SET
			parent_span_id = COALESCE(excluded.parent_span_id, spans.parent_span_id),
			name = COALESCE(excluded.name, spans.name),
			type = CASE WHEN excluded.type = 'default' THEN spans.type ELSE excluded.type END,
			status = CASE WHEN spans.status IN ('failed', 'error') THEN spans.status
				WHEN excluded.status = 'running' THEN spans.status ELSE excluded.status END,
			status_message = COALESCE(excluded.status_message, spans.status_message),
			level = CASE WHEN excluded.level = 'default' THEN spans.level ELSE excluded.level END,
			start_time = COALESCE(min(NULLIF(spans.start_time, 0), NULLIF(excluded.start_time, 0)), NULLIF(spans.start_time, 0), NULLIF(excluded.start_time, 0), spans.start_time),
			end_time = COALESCE(max(spans.end_time, excluded.end_time), spans.end_time, excluded.end_time),
			input = COALESCE(excluded.input, spans.input),
			input_truncated = CASE WHEN excluded.input IS NULL THEN spans.input_truncated ELSE excluded.input_truncated END,
			input_original_size_bytes = CASE WHEN excluded.input IS NULL THEN spans.input_original_size_bytes ELSE excluded.input_original_size_bytes END,
			input_truncation_reason = CASE WHEN excluded.input IS NULL THEN spans.input_truncation_reason ELSE excluded.input_truncation_reason END,
			output = COALESCE(excluded.output, spans.output),
			output_truncated = CASE WHEN excluded.output IS NULL THEN spans.output_truncated ELSE excluded.output_truncated END,
			output_original_size_bytes = CASE WHEN excluded.output IS NULL THEN spans.output_original_size_bytes ELSE excluded.output_original_size_bytes END,
			output_truncation_reason = CASE WHEN excluded.output IS NULL THEN spans.output_truncation_reason ELSE excluded.output_truncation_reason END,
			model = COALESCE(excluded.model, spans.model),
			provider = COALESCE(excluded.provider, spans.provider),
			prompt_tokens = COALESCE(excluded.prompt_tokens, spans.prompt_tokens),
			completion_tokens = COALESCE(excluded.completion_tokens, spans.completion_tokens),
			total_tokens = COALESCE(excluded.total_tokens, spans.total_tokens),
			total_cost = COALESCE(excluded.total_cost, spans.total_cost),
			metadata = CASE WHEN excluded.metadata IS NOT NULL THEN json_patch(COALESCE(spans.metadata, '{}'), excluded.metadata) ELSE spans.metadata END,
			sequence = COALESCE(excluded.sequence, spans.sequence),
			depth = COALESCE(excluded.depth, spans.depth),
			updated_at = excluded.updated_at,
			version = spans.version + 1`

	qInsertEvent = `INSERT INTO span_events (id, project_id, trace_id, span_id, event_type, level, event_ts, server_ingested_at,
			sequence, message, payload, truncated, original_size_bytes, truncation_reason, idempotency_key, created_at)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?8)
		ON CONFLICT (project_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`

	// ComputeTraceRollups + UpdateTraceRollups in one statement. FILTER
	// (WHERE ...) becomes SUM(CASE ...); GREATEST becomes max().
	qRollup = `UPDATE traces SET
			total_spans = r.total_spans, total_tokens_in = r.tokens_in, total_tokens_out = r.tokens_out,
			total_cost = r.total_cost,
			error_count = max(r.span_errors, CASE WHEN traces.status IN ('failed', 'error', 'cancelled') THEN 1 ELSE 0 END),
			duration_ms = CASE WHEN traces.end_time IS NOT NULL AND traces.start_time IS NOT NULL
				THEN (traces.end_time - traces.start_time) / 1000 ELSE traces.duration_ms END,
			updated_at = ?2
		FROM (SELECT COUNT(*) AS total_spans, COALESCE(SUM(prompt_tokens), 0) AS tokens_in,
				COALESCE(SUM(completion_tokens), 0) AS tokens_out, COALESCE(SUM(total_cost), 0) AS total_cost,
				COALESCE(SUM(CASE WHEN status IN ('failed', 'error') THEN 1 ELSE 0 END), 0) AS span_errors
			FROM spans WHERE trace_id = ?1) AS r
		WHERE traces.id = ?1`

	qCompleteBatch = `UPDATE ingest_batches SET status = 'completed', processing_completed_at = ?, trace_count = ?, span_count = ?,
		event_count = ?, accepted_count = ?, rejected_count = 0 WHERE id = ?`
)

func newIngestStore(ctx context.Context, db *sqlitespike.DB, projectID string, idV7 bool) (*ingestStore, error) {
	s := &ingestStore{db: db, projectID: projectID, idV7: idV7, stmts: map[string]*sql.Stmt{}}
	for _, q := range []string{qClaimBatch, qUpsertSession, qUpsertTrace, qLookupTrace, qUpsertSpan, qInsertEvent, qRollup, qCompleteBatch} {
		stmt, err := db.W.PrepareContext(ctx, q)
		if err != nil {
			return nil, fmt.Errorf("prepare %.60s: %w", q, err)
		}
		s.stmts[q] = stmt
	}
	return s, nil
}

func (s *ingestStore) exec(ctx context.Context, tx *sql.Tx, q string, args ...any) (sql.Result, error) {
	return tx.StmtContext(ctx, s.stmts[q]).ExecContext(ctx, args...)
}

func (s *ingestStore) queryRow(ctx context.Context, tx *sql.Tx, q string, args ...any) *sql.Row {
	return tx.StmtContext(ctx, s.stmts[q]).QueryRowContext(ctx, args...)
}

func us(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMicro()
}

// payload mirrors ingest.processPayload: marshal, ensure JSON, truncate.
func payload(data any) (text any, truncated bool, origSize, reason any) {
	if data == nil {
		return nil, false, nil, nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		raw = []byte(`{"error":"failed to serialize","type":"unknown"}`)
	}
	raw, _ = truncation.EnsureJSON(raw)
	result := truncation.TruncateWithLimit(raw, truncation.DefaultMaxBytes)
	if !result.Truncated {
		return string(result.Data), false, nil, nil
	}
	return string(result.Data), true, result.OriginalSizeBytes, string(result.Reason)
}

func orDefault(v *string, def string) string {
	if v == nil {
		return def
	}
	return *v
}

// newID returns a row id: UUIDv7 (time ordered, appends at the end of the
// id index) when idV7 is set, else a random UUIDv4 as on Postgres.
func (s *ingestStore) newID() string {
	if s.idV7 {
		return uuid.Must(uuid.NewV7()).String()
	}
	return uuid.NewString()
}

type spanArgs []any

// Ingest runs one sync batch. Payload marshaling and truncation run before
// the write transaction, so the single write lock is held only for SQL.
func (s *ingestStore) Ingest(ctx context.Context, req *ingest.IngestRequest) (*ingest.IngestResponse, error) {
	resp := &ingest.IngestResponse{Status: string(ingest.IngestStatusOK), BatchKey: req.BatchKey}

	// Sessions, then traces, each in external id order (the Postgres lock
	// order; here it only keeps the write order stable).
	sessionOrder := make([]int, 0, len(req.Traces))
	for i := range req.Traces {
		if req.Traces[i].SessionID != nil && *req.Traces[i].SessionID != "" {
			sessionOrder = append(sessionOrder, i)
		}
	}
	slices.SortStableFunc(sessionOrder, func(a, b int) int { return cmp.Compare(*req.Traces[a].SessionID, *req.Traces[b].SessionID) })
	sessionArgs := make([][]any, len(req.Traces))
	for _, i := range sessionOrder {
		t := &req.Traces[i]
		var meta any
		if t.SessionContext.Metadata != nil {
			raw, _ := json.Marshal(t.SessionContext.Metadata)
			meta = string(raw)
		}
		sessionArgs[i] = []any{s.newID(), s.projectID, *t.SessionID, t.SessionContext.Name, t.SessionContext.UserID, meta}
	}
	traceOrder := make([]int, len(req.Traces))
	for i := range traceOrder {
		traceOrder[i] = i
	}
	slices.SortStableFunc(traceOrder, func(a, b int) int { return cmp.Compare(req.Traces[a].TraceID, req.Traces[b].TraceID) })
	traceArgs := make([][]any, len(req.Traces))
	for i := range req.Traces {
		t := &req.Traces[i]
		var meta, tags any
		if t.Metadata != nil {
			raw, _ := json.Marshal(t.Metadata)
			meta = string(raw)
		}
		if t.Tags != nil {
			raw, _ := json.Marshal(t.Tags)
			tags = string(raw)
		}
		input, _, _, _ := payload(t.Input)
		output, _, _, _ := payload(t.Output)
		traceArgs[i] = []any{s.newID(), s.projectID, nil, t.TraceID, t.Name, t.UserID, tags, t.Environment, t.Release,
			meta, input, output, orDefault(t.Status, "running"), us(t.StartTime), us(t.EndTime)}
	}
	spans := make([]spanArgs, len(req.Spans))
	for i := range req.Spans {
		sp := &req.Spans[i]
		var meta any
		if sp.Metadata != nil {
			meta, _, _, _ = payload(sp.Metadata)
		}
		in, inTrunc, inSize, inReason := payload(sp.Input)
		out, outTrunc, outSize, outReason := payload(sp.Output)
		start := sp.StartTime
		if start.IsZero() {
			start = time.Now()
		}
		// Index 2 (trace uuid) and 12 (now) are set inside the transaction.
		spans[i] = spanArgs{s.newID(), s.projectID, nil, sp.SpanID, sp.ParentSpanID, sp.Name,
			orDefault(sp.Type, "default"), orDefault(sp.Status, "running"), sp.StatusMessage, orDefault(sp.Level, "default"),
			start.UnixMicro(), us(sp.EndTime), nil,
			in, inTrunc, inSize, inReason, out, outTrunc, outSize, outReason,
			sp.Model, sp.Provider, sp.PromptTokens, sp.CompletionTokens, sp.TotalTokens, sp.TotalCost, meta, sp.Sequence, sp.Depth}
	}
	events := make([][]any, len(req.Events))
	for i := range req.Events {
		ev := &req.Events[i]
		var data any
		if ev.Payload != nil {
			data = ev.Payload
		}
		p, trunc, size, reason := payload(data)
		// Index 2 (trace uuid) and 7 (now) are set inside the transaction.
		events[i] = []any{s.newID(), s.projectID, nil, ev.SpanID, orDefault(ev.EventType, "log"), orDefault(ev.Level, "info"),
			us(ev.EventTs), nil, ev.Sequence, ev.Message, p, trunc, size, reason, ev.IdempotencyKey}
	}

	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		now := time.Now().UnixMicro()
		var claimed string
		if err := s.queryRow(ctx, tx, qClaimBatch, s.newID(), s.projectID, req.BatchKey, now, now, now).Scan(&claimed); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errDuplicate
			}
			return fmt.Errorf("claim batch: %w", err)
		}
		sessionIDs := make([]any, len(req.Traces))
		for _, i := range sessionOrder {
			var id string
			if err := s.queryRow(ctx, tx, qUpsertSession, append(sessionArgs[i], now, now)...).Scan(&id); err != nil {
				return fmt.Errorf("upsert session: %w", err)
			}
			sessionIDs[i] = id
		}
		traceUUIDs := map[string]string{}
		for _, i := range traceOrder {
			args := traceArgs[i]
			args[2] = sessionIDs[i]
			var id string
			if err := s.queryRow(ctx, tx, qUpsertTrace, append(args, now)...).Scan(&id); err != nil {
				return fmt.Errorf("upsert trace %s: %w", req.Traces[i].TraceID, err)
			}
			traceUUIDs[req.Traces[i].TraceID] = id
		}
		resolve := func(traceID string) (string, error) {
			if id, ok := traceUUIDs[traceID]; ok {
				return id, nil
			}
			var id string
			if err := s.queryRow(ctx, tx, qLookupTrace, s.projectID, traceID).Scan(&id); err != nil {
				return "", fmt.Errorf("unknown trace reference %s: %w", traceID, err)
			}
			traceUUIDs[traceID] = id
			return id, nil
		}
		for i, args := range spans {
			traceUUID, err := resolve(req.Spans[i].TraceID)
			if err != nil {
				return err
			}
			args[2], args[12] = traceUUID, now
			if _, err := s.exec(ctx, tx, qUpsertSpan, args...); err != nil {
				return fmt.Errorf("upsert span %s: %w", req.Spans[i].SpanID, err)
			}
		}
		var inserted int32
		for i, args := range events {
			traceUUID, err := resolve(req.Events[i].TraceID)
			if err != nil {
				return err
			}
			args[2], args[7] = traceUUID, now
			res, err := s.exec(ctx, tx, qInsertEvent, args...)
			if err != nil {
				return fmt.Errorf("insert event: %w", err)
			}
			if n, _ := res.RowsAffected(); n == 1 {
				inserted++
			}
		}
		for _, id := range traceUUIDs {
			if _, err := s.exec(ctx, tx, qRollup, id, now); err != nil {
				return fmt.Errorf("rollup: %w", err)
			}
		}
		resp.TraceCount, resp.SpanCount, resp.EventCount = int32(len(req.Traces)), int32(len(req.Spans)), inserted
		resp.AcceptedCount = resp.TraceCount + resp.SpanCount + inserted
		_, err := s.exec(ctx, tx, qCompleteBatch, now, resp.TraceCount, resp.SpanCount, inserted, resp.AcceptedCount, claimed)
		return err
	})
	if errors.Is(err, errDuplicate) {
		resp.Status = string(ingest.IngestStatusDuplicate)
		return resp, nil
	}
	return resp, err
}
