package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/pkg/truncation"
)

const defaultDependencyRetryWindow = 15 * time.Minute

// Processor owns the shared trace/span/event write path used by both sync and async ingest.
type Processor struct {
	store                 *store.Store
	dependencyRetryWindow time.Duration
}

// ProcessedBatch is the shared processing result for sync and async ingestion.
type ProcessedBatch struct {
	TraceCount    int32
	SpanCount     int32
	EventCount    int32
	AcceptedCount int32
	RejectedCount int32
}

// NewProcessor creates a shared ingest processor from configuration.
func NewProcessor(s *store.Store, cfg *config.Config) *Processor {
	window := defaultDependencyRetryWindow
	if cfg != nil && cfg.Ingest.DependencyRetryWindow > 0 {
		window = cfg.Ingest.DependencyRetryWindow
	}

	return &Processor{
		store:                 s,
		dependencyRetryWindow: window,
	}
}

// DependencyRetryWindow returns the configured retry window for dependency-not-ready batches.
func (p *Processor) DependencyRetryWindow() time.Duration {
	return p.dependencyRetryWindow
}

// Validate performs request-shape validation that should fail fast at acceptance time.
func (p *Processor) Validate(req *IngestRequest) error {
	if req.BatchKey == "" {
		return &ValidationError{Errors: []string{"batch_key is required"}}
	}

	validationErrors := p.validateBatch(req)
	if len(validationErrors) > 0 {
		return &ValidationError{Errors: validationErrors}
	}

	return nil
}

// ProcessBatch executes the shared trace/span/event write path inside the caller's transaction.
func (p *Processor) ProcessBatch(
	ctx context.Context,
	tx *store.Tx,
	projectID uuid.UUID,
	req *IngestRequest,
) (*ProcessedBatch, error) {
	// Every row lock this batch takes is on a session or a trace, or is reached through
	// a trace it already holds: the span trigger bumps the parent trace's version, span
	// and event inserts key on the trace, and the rollup updates it. Locking sessions,
	// then every referenced trace, each sorted by external id, before any span or event
	// write gives all concurrent batches one global lock order, so they queue instead of
	// deadlocking.
	sessionIDs, err := p.upsertSessions(ctx, tx, projectID, req.Traces)
	if err != nil {
		return nil, err
	}

	traceMap, err := p.lockTraces(ctx, tx, projectID, req, sessionIDs)
	if err != nil {
		return nil, err
	}

	for i := range req.Spans {
		span := &req.Spans[i]
		if err := p.upsertSpan(ctx, tx, projectID, traceMap[span.TraceID], span); err != nil {
			return nil, fmt.Errorf("failed to upsert span %s: %w", span.SpanID, err)
		}
	}

	actualEventInserts := int32(0)
	for i := range req.Events {
		event := &req.Events[i]
		inserted, err := p.insertEvent(ctx, tx, projectID, traceMap[event.TraceID], event)
		if err != nil {
			return nil, fmt.Errorf("failed to insert event for span %s: %w", event.SpanID, err)
		}
		if inserted {
			actualEventInserts++
		}
	}

	// The totals commit with the spans, so a batch that is acknowledged is counted. The
	// batch already holds every trace lock, so no rollup waits on another writer, and a
	// later writer to the trace waits for this commit and then counts these spans too.
	// Events change no total, so a trace that got only events keeps its row as it is.
	rollups := make(map[string]struct{}, len(req.Traces)+len(req.Spans))
	for i := range req.Traces {
		rollups[req.Traces[i].TraceID] = struct{}{}
	}
	for i := range req.Spans {
		rollups[req.Spans[i].TraceID] = struct{}{}
	}
	for externalID := range rollups {
		if err := tx.RollupTrace(ctx, traceMap[externalID]); err != nil {
			return nil, fmt.Errorf("failed to roll up trace %s: %w", externalID, err)
		}
	}

	traceCount := int32(len(req.Traces))
	spanCount := int32(len(req.Spans))
	acceptedCount := traceCount + spanCount + actualEventInserts

	return &ProcessedBatch{
		TraceCount:    traceCount,
		SpanCount:     spanCount,
		EventCount:    actualEventInserts,
		AcceptedCount: acceptedCount,
		RejectedCount: 0,
	}, nil
}

// upsertSessions materializes the session of every trace that names one and returns the
// session UUID for each trace index. Traces are visited stably sorted by session id, so
// session row locks follow one global order while each session still merges its traces'
// context in request order.
//
// A trace keeps the first session it is filed under: the stored one, else the first one
// the batch names for it. A record that names another session is left out here, so its
// session is not created and lists with no traces. The stored sessions are read without
// a lock; a batch that files the trace in between only leaves that empty session behind,
// and upsertTrace still keeps the first session.
func (p *Processor) upsertSessions(
	ctx context.Context,
	tx *store.Tx,
	projectID uuid.UUID,
	traces []TraceInput,
) ([]pgtype.UUID, error) {
	order := make([]int, 0, len(traces))
	for i := range traces {
		if traces[i].SessionID != nil && *traces[i].SessionID != "" {
			order = append(order, i)
		}
	}
	traceIDs := make([]string, 0, len(order))
	for _, i := range order {
		traceIDs = append(traceIDs, traces[i].TraceID)
	}
	firstSession, err := tx.TraceSessionExternalIDs(ctx, projectID, traceIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to read the sessions of the batch's traces: %w", err)
	}
	order = slices.DeleteFunc(order, func(i int) bool {
		trace := &traces[i]
		kept, ok := firstSession[trace.TraceID]
		if !ok {
			firstSession[trace.TraceID] = *trace.SessionID
			return false
		}
		if kept == *trace.SessionID {
			return false
		}
		warnSessionKept(ctx, projectID, trace.TraceID, kept, *trace.SessionID)
		return true
	})
	slices.SortStableFunc(order, func(a, b int) int {
		return strings.Compare(*traces[a].SessionID, *traces[b].SessionID)
	})

	sessionIDs := make([]pgtype.UUID, len(traces))
	for _, i := range order {
		trace := &traces[i]
		session, err := tx.UpsertSessionContext(ctx, projectID, *trace.SessionID, store.SessionContextParams{
			Name:     trace.SessionContext.Name,
			UserID:   trace.SessionContext.UserID,
			UserName: trace.SessionContext.UserName,
			Metadata: trace.SessionContext.Metadata,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to upsert trace %s: resolve session: %w", trace.TraceID, err)
		}
		sessionIDs[i] = pgtype.UUID{Bytes: session.ID, Valid: true}
	}
	return sessionIDs, nil
}

// lockTraces upserts or row-locks every trace the batch references, sorted by external
// trace id, and maps each external id to its internal UUID. A trace referenced only by
// spans or events must already exist; otherwise the batch is not ready yet.
func (p *Processor) lockTraces(
	ctx context.Context,
	tx *store.Tx,
	projectID uuid.UUID,
	req *IngestRequest,
	sessionIDs []pgtype.UUID,
) (map[string]uuid.UUID, error) {
	inputs := make(map[string][]int, len(req.Traces))
	externalIDs := make([]string, 0, len(req.Traces)+len(req.Spans)+len(req.Events))
	for i := range req.Traces {
		inputs[req.Traces[i].TraceID] = append(inputs[req.Traces[i].TraceID], i)
		externalIDs = append(externalIDs, req.Traces[i].TraceID)
	}
	for i := range req.Spans {
		externalIDs = append(externalIDs, req.Spans[i].TraceID)
	}
	for i := range req.Events {
		externalIDs = append(externalIDs, req.Events[i].TraceID)
	}
	slices.Sort(externalIDs)
	externalIDs = slices.Compact(externalIDs)

	traceMap := make(map[string]uuid.UUID, len(externalIDs))
	for _, traceID := range externalIDs {
		if indices := inputs[traceID]; len(indices) > 0 {
			for _, i := range indices {
				internalID, err := p.upsertTrace(ctx, tx, projectID, &req.Traces[i], sessionIDs[i])
				if err != nil {
					return nil, fmt.Errorf("failed to upsert trace %s: %w", traceID, err)
				}
				traceMap[traceID] = internalID
			}
			continue
		}

		internalID, err := tx.LockTraceUUID(ctx, projectID, traceID)
		if err != nil {
			if store.IsNotFound(err) {
				return nil, &DependencyNotReadyError{
					Message: fmt.Sprintf("unknown trace reference: %s", traceID),
				}
			}
			return nil, fmt.Errorf("failed to lookup trace %s: %w", traceID, err)
		}
		traceMap[traceID] = internalID
	}
	return traceMap, nil
}

func (p *Processor) validateBatch(req *IngestRequest) []string {
	var errs []string
	if strings.ContainsRune(req.BatchKey, 0) {
		errs = append(errs, "batch_key contains a NUL character")
	}
	errs = appendIdentityError(errs, "", "batch_key", &req.BatchKey)
	for i := range req.Traces {
		errs = append(errs, validateTrace(fmt.Sprintf("trace[%d]", i), &req.Traces[i])...)
	}
	for i := range req.Spans {
		errs = append(errs, validateSpan(fmt.Sprintf("span[%d]", i), &req.Spans[i])...)
	}
	for i := range req.Events {
		errs = append(errs, validateEvent(fmt.Sprintf("event[%d]", i), &req.Events[i])...)
	}
	return errs
}

// The accepted values of the ingest enums in contracts/openapi/openapi.yaml.
var (
	ingestStatuses    = []string{"running", "completed", "failed"}
	ingestSpanTypes   = []string{"default", "llm", "tool", "agent", "chain", "retrieval", "embedding", "generation", "evaluator", "guardrail"}
	ingestSpanLevels  = []string{"debug", "default", "warning", "error"}
	ingestEventLevels = []string{"debug", "info", "warning", "error"}
)

// An ingest timestamp must fall in this window. Earlier values come from an unset
// client clock. Later ones can pass year 9999 once read back in the server's zone,
// and time.Time cannot encode that as JSON, so every read of the record would fail.
var (
	minIngestTime = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	maxIngestTime = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
)

// maxSpanCost is the largest value spans.total_cost, a NUMERIC(12,6), can hold.
const maxSpanCost = 999999.999999

// MaxTokenCount caps one span's token count. The trace rollup sums its spans' counts
// into a bigint, and two counts near MaxInt64 overflowed it (#503).
const MaxTokenCount = 1_000_000_000_000

// MaxIdentityBytes bounds every id and key that lands in a btree-indexed column. A
// Postgres btree tuple caps out at 2704 bytes, and past that the write failed the
// whole batch with "index row size ... exceeds btree version 4 maximum".
const MaxIdentityBytes = 512

func validateTrace(label string, trace *TraceInput) []string {
	var errs []string
	if strings.TrimSpace(trace.TraceID) == "" {
		errs = append(errs, label+" missing required field: trace_id")
	}
	errs = appendIdentityError(errs, label, "trace_id", &trace.TraceID)
	errs = appendIdentityError(errs, label, "session_id", trace.SessionID)
	errs = appendIdentityError(errs, label, "session.user_id", trace.SessionContext.UserID)
	errs = appendEnumError(errs, label, "status", trace.Status, ingestStatuses)
	errs = appendTimeError(errs, label, "start_time", trace.StartTime)
	errs = appendTimeError(errs, label, "end_time", trace.EndTime)
	return appendNULError(errs, label, trace)
}

func validateSpan(label string, span *SpanInput) []string {
	var errs []string
	if strings.TrimSpace(span.TraceID) == "" {
		errs = append(errs, label+" missing required field: trace_id")
	}
	if strings.TrimSpace(span.SpanID) == "" {
		errs = append(errs, label+" missing required field: span_id")
	}
	errs = appendIdentityError(errs, label, "trace_id", &span.TraceID)
	errs = appendIdentityError(errs, label, "span_id", &span.SpanID)
	errs = appendIdentityError(errs, label, "parent_span_id", span.ParentSpanID)
	if span.Name == "" {
		errs = append(errs, label+" missing required field: name")
	}
	if span.StartTime.IsZero() {
		errs = append(errs, label+" missing required field: start_time")
	} else {
		errs = appendTimeError(errs, label, "start_time", &span.StartTime)
	}
	errs = appendTimeError(errs, label, "end_time", span.EndTime)
	if span.EndTime != nil && span.EndTime.Before(span.StartTime) {
		errs = append(errs, label+" end_time is before start_time")
	}
	errs = appendEnumError(errs, label, "type", span.Type, ingestSpanTypes)
	errs = appendEnumError(errs, label, "status", span.Status, ingestStatuses)
	errs = appendEnumError(errs, label, "level", span.Level, ingestSpanLevels)
	if span.TotalTokens != nil && span.PromptTokens == nil && span.CompletionTokens == nil {
		errs = append(errs, label+" unsupported token format: total_tokens without prompt_tokens/completion_tokens")
	}
	for _, count := range []struct {
		field string
		value *int64
	}{
		{"prompt_tokens", span.PromptTokens},
		{"completion_tokens", span.CompletionTokens},
		{"total_tokens", span.TotalTokens},
	} {
		if count.value != nil && (*count.value < 0 || *count.value > MaxTokenCount) {
			errs = append(errs, fmt.Sprintf("%s %s out of range: %d is not between 0 and %d", label, count.field, *count.value, MaxTokenCount))
		}
	}
	if span.TotalCost != nil && math.Abs(*span.TotalCost) > maxSpanCost {
		errs = append(errs, fmt.Sprintf("%s total_cost out of range: %v exceeds %v", label, *span.TotalCost, maxSpanCost))
	}
	return appendNULError(errs, label, span)
}

func validateEvent(label string, event *EventInput) []string {
	var errs []string
	if strings.TrimSpace(event.TraceID) == "" {
		errs = append(errs, label+" missing required field: trace_id")
	}
	if strings.TrimSpace(event.SpanID) == "" {
		errs = append(errs, label+" missing required field: span_id")
	}
	errs = appendIdentityError(errs, label, "trace_id", &event.TraceID)
	errs = appendIdentityError(errs, label, "span_id", &event.SpanID)
	errs = appendIdentityError(errs, label, "idempotency_key", event.IdempotencyKey)
	if event.EventType != nil && !isValidIngestEventType(*event.EventType) {
		errs = append(errs, fmt.Sprintf("%s invalid event_type: %s", label, *event.EventType))
	}
	errs = appendEnumError(errs, label, "level", event.Level, ingestEventLevels)
	errs = appendTimeError(errs, label, "event_ts", event.EventTs)
	warnForMissingSemanticPayloadFields(event)
	return appendNULError(errs, label, event)
}

func appendEnumError(errs []string, label, field string, value *string, allowed []string) []string {
	if value != nil && !slices.Contains(allowed, *value) {
		errs = append(errs, fmt.Sprintf("%s invalid %s: %s", label, field, *value))
	}
	return errs
}

// appendIdentityError rejects an id longer than MaxIdentityBytes. label is empty for a
// batch-level field.
func appendIdentityError(errs []string, label, field string, value *string) []string {
	if value != nil && len(*value) > MaxIdentityBytes {
		errs = append(errs, fmt.Sprintf("%s is %d bytes, the limit is %d",
			strings.TrimSpace(label+" "+field), len(*value), MaxIdentityBytes))
	}
	return errs
}

func appendTimeError(errs []string, label, field string, value *time.Time) []string {
	if value != nil && (value.Before(minIngestTime) || !value.Before(maxIngestTime)) {
		errs = append(errs, fmt.Sprintf("%s %s out of range: %s is not between %s and %s", label, field,
			value.Format(time.RFC3339), minIngestTime.Format(time.DateOnly), maxIngestTime.Format(time.DateOnly)))
	}
	return errs
}

// appendNULError rejects a record with a NUL character in any of its strings, payload
// keys and values included: Postgres stores one in neither text nor jsonb.
func appendNULError(errs []string, label string, record any) []string {
	if containsNUL(reflect.ValueOf(record)) {
		errs = append(errs, label+" contains a NUL character, which cannot be stored")
	}
	return errs
}

func containsNUL(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.String:
		return strings.ContainsRune(v.String(), 0)
	case reflect.Pointer, reflect.Interface:
		return !v.IsNil() && containsNUL(v.Elem())
	case reflect.Slice:
		for i := range v.Len() {
			if containsNUL(v.Index(i)) {
				return true
			}
		}
	case reflect.Map:
		for iter := v.MapRange(); iter.Next(); {
			if containsNUL(iter.Key()) || containsNUL(iter.Value()) {
				return true
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() && containsNUL(v.Field(i)) {
				return true
			}
		}
	}
	return false
}

func isValidIngestEventType(eventType string) bool {
	if eventType == "" {
		return false
	}

	_, blocked := syntheticTimelineOnlyEventTypes[eventType]
	return !blocked
}

var syntheticTimelineOnlyEventTypes = map[string]struct{}{
	// keep in sync with synthetic timeline event types in contracts/openapi/openapi.yaml and internal/api/timeline.go
	"span_started":   {},
	"span_completed": {},
	"span_failed":    {},
}

func warnForMissingSemanticPayloadFields(event *EventInput) {
	eventType := defaultString(event.EventType, "log")

	switch eventType {
	case "state_change":
		if !hasSemanticStringField(event.Payload, "key") {
			log.Printf(
				"[WARN] ingest state_change event missing semantic payload field 'key' for trace %s span %s",
				event.TraceID,
				event.SpanID,
			)
		}
	case "decision":
		missingQuestion := !hasSemanticStringField(event.Payload, "question")
		missingChosen := !hasSemanticStringField(event.Payload, "chosen")
		if missingQuestion || missingChosen {
			log.Printf(
				"[WARN] ingest decision event missing semantic payload fields for trace %s span %s (question=%t chosen=%t)",
				event.TraceID,
				event.SpanID,
				missingQuestion,
				missingChosen,
			)
		}
	}
}

func hasSemanticStringField(payload map[string]any, field string) bool {
	if payload == nil {
		return false
	}

	value, ok := payload[field]
	if !ok {
		return false
	}

	text, ok := value.(string)
	return ok && text != ""
}

func (p *Processor) upsertTrace(
	ctx context.Context,
	tx *store.Tx,
	projectID uuid.UUID,
	input *TraceInput,
	sessionID pgtype.UUID,
) (uuid.UUID, error) {
	var metadata []byte
	if input.Metadata != nil {
		metadata, _ = json.Marshal(input.Metadata)
	}

	inputData, _, _, _ := processPayload(input.Input, truncation.DefaultMaxBytes)
	outputData, _, _, _ := processPayload(input.Output, truncation.DefaultMaxBytes)

	var startTime, endTime pgtype.Timestamptz
	if input.StartTime != nil {
		startTime = pgtype.Timestamptz{Time: *input.StartTime, Valid: true}
	}
	if input.EndTime != nil {
		endTime = pgtype.Timestamptz{Time: *input.EndTime, Valid: true}
	}

	trace, err := tx.UpsertTrace(ctx, &platform.UpsertTraceParams{
		ProjectID:   projectID,
		SessionID:   sessionID,
		TraceID:     input.TraceID,
		Name:        input.Name,
		NameSource:  int16(input.NameSource),
		UserID:      input.UserID,
		Tags:        input.Tags,
		Environment: input.Environment,
		Release:     input.Release,
		Metadata:    metadata,
		Input:       inputData,
		Output:      outputData,
		Status:      defaultString(input.Status, "running"),
		StartTime:   startTime,
		EndTime:     endTime,
	})
	if err != nil {
		return uuid.Nil, err
	}

	// Reached only when another batch filed the trace after upsertSessions read it.
	if sessionID.Valid && trace.SessionID != sessionID {
		kept, err := tx.GetSession(ctx, trace.SessionID.Bytes)
		if err != nil {
			return uuid.Nil, fmt.Errorf("resolve kept session: %w", err)
		}
		warnSessionKept(ctx, projectID, input.TraceID, kept.ExternalID, *input.SessionID)
	}

	return trace.ID, nil
}

func warnSessionKept(ctx context.Context, projectID uuid.UUID, traceID, kept, rejected string) {
	slog.WarnContext(ctx, "trace_session_kept",
		"project_id", projectID,
		"trace_id", traceID,
		"kept_session_id", kept,
		"rejected_session_id", rejected,
	)
}

func (p *Processor) upsertSpan(ctx context.Context, tx *store.Tx, projectID, traceUUID uuid.UUID, input *SpanInput) error {
	// Metadata goes through the same bounded path as input/output. It used to be
	// marshaled raw with the error discarded, so an unmarshalable value (an OTLP NaN
	// attribute) silently nulled the whole column and an adapter that copies a shared
	// block onto every span could write unbounded jsonb in one transaction.
	var metadata []byte
	if input.Metadata != nil {
		metadata, _, _, _ = processPayload(input.Metadata, truncation.DefaultMaxBytes)
	}

	inputData, inputTruncated, inputOrigSize, inputTruncReason := processPayload(input.Input, truncation.DefaultMaxBytes)
	outputData, outputTruncated, outputOrigSize, outputTruncReason := processPayload(input.Output, truncation.DefaultMaxBytes)

	var endTime pgtype.Timestamptz
	if input.EndTime != nil {
		endTime = pgtype.Timestamptz{Time: *input.EndTime, Valid: true}
	}

	var totalCost pgtype.Numeric
	if input.TotalCost != nil {
		totalCost.Valid = true
		_ = totalCost.Scan(fmt.Sprintf("%f", *input.TotalCost))
	}

	spanType := defaultString(input.Type, "default")
	status := defaultString(input.Status, "running")
	level := defaultString(input.Level, "default")
	startTime := input.StartTime
	if startTime.IsZero() {
		startTime = time.Now()
	}

	_, err := tx.UpsertSpan(ctx, &platform.UpsertSpanParams{
		ProjectID:               projectID,
		TraceID:                 traceUUID,
		SpanID:                  input.SpanID,
		ParentSpanID:            input.ParentSpanID,
		Name:                    input.Name,
		Type:                    spanType,
		Status:                  status,
		StatusMessage:           input.StatusMessage,
		Level:                   level,
		StartTime:               startTime,
		EndTime:                 endTime,
		Input:                   inputData,
		InputTruncated:          &inputTruncated,
		InputOriginalSizeBytes:  inputOrigSize,
		InputTruncationReason:   inputTruncReason,
		Output:                  outputData,
		OutputTruncated:         &outputTruncated,
		OutputOriginalSizeBytes: outputOrigSize,
		OutputTruncationReason:  outputTruncReason,
		Model:                   input.Model,
		Provider:                input.Provider,
		PromptTokens:            input.PromptTokens,
		CompletionTokens:        input.CompletionTokens,
		TotalTokens:             input.TotalTokens,
		TotalCost:               totalCost,
		Metadata:                metadata,
		Sequence:                input.Sequence,
		Depth:                   input.Depth,
	})

	return err
}

func (p *Processor) insertEvent(ctx context.Context, tx *store.Tx, projectID, traceUUID uuid.UUID, input *EventInput) (bool, error) {
	var eventTs pgtype.Timestamptz
	if input.EventTs != nil {
		eventTs = pgtype.Timestamptz{Time: *input.EventTs, Valid: true}
	}

	eventType := defaultString(input.EventType, "log")
	level := defaultString(input.Level, "info")
	payloadData, truncated, origSize, truncReason := processEventPayload(eventType, input, truncation.DefaultMaxBytes)

	id, err := tx.InsertSpanEvent(ctx, &platform.InsertSpanEventParams{
		ProjectID:         projectID,
		TraceID:           traceUUID,
		SpanID:            input.SpanID,
		EventType:         eventType,
		Level:             level,
		EventTs:           eventTs,
		Sequence:          input.Sequence,
		Message:           input.Message,
		Payload:           payloadData,
		Truncated:         &truncated,
		OriginalSizeBytes: origSize,
		TruncationReason:  truncReason,
		IdempotencyKey:    input.IdempotencyKey,
	})
	if err != nil {
		return false, err
	}
	return id != uuid.Nil, nil
}

// processPayload processes an input payload, ensuring it's valid JSON
// and truncating if necessary.
//
//nolint:unparam // maxBytes is configurable for testing and future flexibility
func processPayload(data any, maxBytes int) (jsonData []byte, truncated bool, origSize *int64, reason *string) {
	if data == nil {
		return nil, false, nil, nil
	}

	jsonBytes := marshalPayloadData(data)

	if maxBytes <= 0 {
		maxBytes = truncation.DefaultMaxBytes
	}

	result := truncation.TruncateWithLimit(jsonBytes, maxBytes)

	if !result.Truncated {
		return result.Data, false, nil, nil
	}

	reasonStr := string(result.Reason)
	return result.Data, true, &result.OriginalSizeBytes, &reasonStr
}

func marshalPayloadData(data any) []byte {
	jsonBytes, err := json.Marshal(data)
	if err != nil {
		wrapped := map[string]string{"error": "failed to serialize", "type": "unknown"}
		jsonBytes, _ = json.Marshal(wrapped)
	}

	jsonBytes, _ = truncation.EnsureJSON(jsonBytes)
	return jsonBytes
}

// defaultString returns the value if non-nil, otherwise returns the default.
func defaultString(val *string, def string) string {
	if val == nil {
		return def
	}
	return *val
}
