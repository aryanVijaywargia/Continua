package store

import (
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/google/uuid"
)

// The structs in this file are what the store returns and accepts. They carry no
// database driver type, so a store on another database returns the same structs.
//
//   - Ids are uuid.UUID. A uuid.UUID binds as its text form and scans from text, so
//     it fits a TEXT id column as well as a Postgres uuid column.
//   - A nullable column is a pointer and reads as nil when NULL. A NOT NULL column is
//     a value.
//   - JSON columns are json.RawMessage and hold the stored document unchanged. nil
//     means SQL NULL; the JSON literal null is the 4 bytes "null".
//   - Costs are float64 in USD. Token counts are int64.

// Trace is one row of the traces table. Two columns stay inside the store:
// search_vector is Postgres full-text state, and name_source only steers the name
// merge of UpsertTrace.
type Trace struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	SessionID *uuid.UUID
	// TraceID is the external id the producer sent.
	TraceID     string
	Name        *string
	UserID      *string
	Tags        []string
	Environment *string
	Release     *string
	Metadata    json.RawMessage
	Input       json.RawMessage
	Output      json.RawMessage

	InputTruncated          *bool
	InputOriginalSizeBytes  *int64
	InputTruncationReason   *string
	OutputTruncated         *bool
	OutputOriginalSizeBytes *int64
	OutputTruncationReason  *string

	Status           string
	StartTime        *time.Time
	EndTime          *time.Time
	ServerReceivedAt time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Version          *int32

	// Totals over the trace's spans, written by the rollup.
	DurationMs     *int64
	TotalSpans     *int32
	TotalCost      *float64
	TotalTokensIn  int64
	TotalTokensOut int64
	ErrorCount     *int32

	// The engine run this trace projects. All nil on a trace that ingest wrote.
	EngineRunID                  *uuid.UUID
	EngineParentRunID            *uuid.UUID
	EngineRootRunID              *uuid.UUID
	EngineChildKey               *string
	EngineChildDepth             *int32
	EngineInstanceKey            *string
	EngineDefinitionName         *string
	EngineDefinitionVersion      *string
	EngineRunStatus              *string
	EngineCustomStatus           json.RawMessage
	EngineWaitState              json.RawMessage
	EnginePendingActivityTasks   *int64
	EnginePendingInboxItems      *int64
	EngineProjectionState        *string
	EngineLatestHistoryID        *int64
	EngineLastProjectedHistoryID *int64
	EngineProjectionUpdatedAt    *time.Time
}

// TraceRead is a trace with the external id of its session, as the trace reads return
// it. SessionExternalID is nil when the trace has no session.
type TraceRead struct {
	Trace
	SessionExternalID *string
}

// UpsertTraceParams is one trace record for Tx.UpsertTrace. A nil field keeps the
// stored value; db/platform/queries/traces.sql (UpsertTrace) holds the merge rules.
type UpsertTraceParams struct {
	ProjectID uuid.UUID
	SessionID *uuid.UUID
	TraceID   string
	Name      *string
	// NameSource ranks where Name came from, as ingest.TraceNameSource does: a lower
	// value is stronger.
	NameSource  int16
	UserID      *string
	Tags        []string
	Environment *string
	Release     *string
	Metadata    json.RawMessage

	Input                   json.RawMessage
	InputTruncated          *bool
	InputOriginalSizeBytes  *int64
	InputTruncationReason   *string
	Output                  json.RawMessage
	OutputTruncated         *bool
	OutputOriginalSizeBytes *int64
	OutputTruncationReason  *string

	Status    string
	StartTime *time.Time
	EndTime   *time.Time
}

// SpanSummary is a span without its payload columns (input, output, thinking,
// metadata), as ListSpanSummariesByTrace returns it. HasInput and HasOutput say whether
// the span has a payload; GetSpanPayload reads it.
type SpanSummary struct {
	ID uuid.UUID
	// TraceID is the internal id of the span's trace (traces.id).
	TraceID uuid.UUID
	// SpanID and ParentSpanID are the external ids the producer sent.
	SpanID        string
	ParentSpanID  *string
	Name          string
	Type          string
	Status        string
	StatusMessage *string
	StartTime     time.Time
	EndTime       *time.Time
	DurationMs    *int64
	CreatedAt     time.Time
	UpdatedAt     time.Time

	HasInput                bool
	InputTruncated          *bool
	InputOriginalSizeBytes  *int64
	InputTruncationReason   *string
	HasOutput               bool
	OutputTruncated         *bool
	OutputOriginalSizeBytes *int64
	OutputTruncationReason  *string

	Model            *string
	Provider         *string
	PromptTokens     *int64
	CompletionTokens *int64
	TotalCost        *float64
}

// SpanKind is the read API's kind of a span type: the type in upper case, and CUSTOM for
// the default type and for any type that ingest does not accept.
func SpanKind(spanType string) string {
	switch spanType {
	case "llm", "tool", "chain", "agent", "retrieval", "embedding", "generation", "evaluator", "guardrail":
		return strings.ToUpper(spanType)
	default:
		return "CUSTOM"
	}
}

// SpanPayload is the payload of one span. Each field is nil when the span has none.
type SpanPayload struct {
	Input    json.RawMessage
	Output   json.RawMessage
	Metadata json.RawMessage
}

// UpsertSpanParams is one span record for Tx.UpsertSpan. A nil field keeps the stored
// value; db/platform/queries/spans.sql (UpsertSpan) holds the merge rules.
type UpsertSpanParams struct {
	ProjectID uuid.UUID
	// TraceID is the internal id of the span's trace (traces.id).
	TraceID       uuid.UUID
	SpanID        string
	ParentSpanID  *string
	Name          string
	Type          string
	Status        string
	StatusMessage *string
	Level         string
	StartTime     time.Time
	EndTime       *time.Time

	Input                   json.RawMessage
	InputTruncated          *bool
	InputOriginalSizeBytes  *int64
	InputTruncationReason   *string
	Output                  json.RawMessage
	OutputTruncated         *bool
	OutputOriginalSizeBytes *int64
	OutputTruncationReason  *string
	Metadata                json.RawMessage

	Model            *string
	Provider         *string
	PromptTokens     *int64
	CompletionTokens *int64
	TotalTokens      *int64
	TotalCost        *float64
	Sequence         *int32
	Depth            *int32
}

// SpanEvent is one row of the span_events table: an explicit event a producer sent
// for a span.
type SpanEvent struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	// TraceID is the internal id of the event's trace (traces.id). SpanID is the
	// external id of its span.
	TraceID   uuid.UUID
	SpanID    string
	EventType string
	Level     string
	// EventTs is the time the producer sent. It is nil when the producer sent none;
	// readers then use ServerIngestedAt.
	EventTs           *time.Time
	ServerIngestedAt  time.Time
	Sequence          *int32
	Message           *string
	Payload           json.RawMessage
	Truncated         *bool
	OriginalSizeBytes *int64
	TruncationReason  *string
	IdempotencyKey    *string
	CreatedAt         time.Time
}

// InsertSpanEventParams is one event record for Tx.InsertSpanEvent.
type InsertSpanEventParams struct {
	ProjectID uuid.UUID
	// TraceID is the internal id of the event's trace (traces.id).
	TraceID           uuid.UUID
	SpanID            string
	EventType         string
	Level             string
	EventTs           *time.Time
	Sequence          *int32
	Message           *string
	Payload           json.RawMessage
	Truncated         *bool
	OriginalSizeBytes *int64
	TruncationReason  *string
	IdempotencyKey    *string
}

// Project is one row of the projects table.
type Project struct {
	ID        uuid.UUID
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
	// LastTraceAt is the sort key (start time, else server receive time) of the
	// project's newest trace. Only ListProjects sets it, and it is nil when the
	// project has no trace.
	LastTraceAt *time.Time
}

// Session is one row of the sessions table.
type Session struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	// ExternalID is the session id the producer sent.
	ExternalID string
	Name       *string
	UserID     *string
	Metadata   json.RawMessage
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// SessionWithCount is a session with the number of traces in it.
type SessionWithCount struct {
	Session
	TraceCount int64
}

// UpdateSessionParams sets the name and metadata of the session with id ID. The
// metadata replaces the stored metadata.
type UpdateSessionParams struct {
	ID       uuid.UUID
	Name     *string
	Metadata json.RawMessage
}

// SessionContextParams carries the session fields an ingestion adapter resolved for a
// trace, for Tx.UpsertSessionContext. Empty values must be passed as nil: they mean "the
// producer did not emit this". UserName is stored in the metadata under "user_name".
type SessionContextParams struct {
	Name     *string
	UserID   *string
	UserName *string
	Metadata map[string]any
}

// MetadataJSON encodes the session metadata that p carries: Metadata, with UserName
// under "user_name". It is always a JSON object.
func (p SessionContextParams) MetadataJSON() ([]byte, error) {
	metadata := maps.Clone(p.Metadata)
	if metadata == nil {
		metadata = map[string]any{}
	}
	if p.UserName != nil {
		metadata["user_name"] = *p.UserName
	}
	return json.Marshal(metadata)
}

// BatchClaim is the ingest batch that holds a batch key. Inserted is false when an
// earlier request claimed the key. PayloadHash is the hash that the claim stored with
// the batch; it is nil for a batch stored before ingest kept hashes (#379).
type BatchClaim struct {
	ID          uuid.UUID
	Inserted    bool
	PayloadHash *string
}
