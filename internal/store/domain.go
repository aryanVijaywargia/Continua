package store

import (
	"encoding/json"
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
	TraceID          string
	Name             *string
	UserID           *string
	Tags             []string
	Environment      *string
	Release          *string
	Metadata         json.RawMessage
	Input            json.RawMessage
	Output           json.RawMessage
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
	Input       json.RawMessage
	Output      json.RawMessage
	Status      string
	StartTime   *time.Time
	EndTime     *time.Time
}
