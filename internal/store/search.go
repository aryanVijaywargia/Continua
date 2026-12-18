package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// TraceFilter defines filter options for trace search.
type TraceFilter struct {
	Scope                   Scope      // Resolved read scope: the one project the request reads
	Query                   string     // Full-text search query, at most MaxSearchText characters
	Filters                 []Filter   // Typed filters; the trace must pass every one
	Status                  string     // running, completed, failed
	StartTimeFrom           *time.Time // Filter traces starting at or after this time
	StartTimeTo             *time.Time // Filter traces starting at or before this time
	UserID                  string     // Filter by user_id
	SessionID               *uuid.UUID // Filter by session_id
	EngineRunID             *uuid.UUID // Filter by engine_run_id
	EngineInstanceKey       string     // Filter by engine_instance_key
	EngineDefinitionName    string     // Filter by engine_definition_name
	EngineDefinitionVersion string     // Filter by engine_definition_version
	EngineRunStatus         string     // Filter by engine_run_status
	EngineParentRunID       *uuid.UUID // Filter by engine_parent_run_id
	EngineRootRunID         *uuid.UUID // Filter by engine_root_run_id
	EngineChildKey          string     // Filter by engine_child_key
	EngineChildDepth        *int32     // Filter by engine_child_depth
	EngineProjectionState   string     // Filter by engine_projection_state
	EngineOnly              bool       // Filter to engine-backed traces
	HasErrors               *bool      // Filter to traces that failed or have failed spans
	MinDurationMs           *int64     // Filter by duration in milliseconds
	SortDir                 SortDirection
	Limit                   int32
	Offset                  int32

	// ByRank orders the traces that match the Query equally well (see
	// sqlite.ListTracesFiltered) by rank rather than newest first. The Postgres store
	// always orders them by rank.
	ByRank bool
	// Unranked orders the traces that match the Query as those of a filter without one, so
	// the order does not tell where the Query matched.
	Unranked bool
	// After keeps the traces that follow it when the order is newest first, which needs
	// no Query and no SortDir. TraceSearchResult.Total counts the others too.
	After *TracePosition
	// Near, which needs a VecStore, keeps the traces that have a vector, or a span with one,
	// and orders them by their nearest vector to this one. It needs no Query.
	Near []float32
}

// TraceSearchResult contains the results of a trace search.
type TraceSearchResult struct {
	Traces []TraceRead
	Total  int64
}

// CanBePartOfID reports whether a search query can be a part of the text of one trace's
// UUID: 8 to 36 hex digits and dashes. 8 is the length of the short ID that the trace
// list shows. A shorter hex query, such as "add" or "404", is in many ids by chance:
// every id has the same version digit, and UUIDv7 ids share a time prefix. The trace
// search matches the internal trace id only for such a query, and other queries keep
// their query plan (#654).
func CanBePartOfID(query string) bool {
	return len(query) >= 8 && len(query) <= 36 && strings.Trim(query, "0123456789abcdefABCDEF-") == ""
}

// TracePosition is the place of a trace in the newest-first order.
type TracePosition struct {
	// StartedAt is the trace's start, or the time the server received it.
	StartedAt time.Time
	ID        uuid.UUID
}

// ErrInvalidQuery reports a search query that is too long or has a NUL character.
var ErrInvalidQuery = errors.New("invalid query")

type TraceFilterValidationError struct {
	Field string
	Value string
}

func (e *TraceFilterValidationError) Error() string {
	return fmt.Sprintf("invalid %s %q", e.Field, e.Value)
}

// Validate returns the conditions of f.Filters. It fails with ErrInvalidQuery, with a
// *FilterError as ValidateTraceFilters does, and with a *TraceFilterValidationError when
// the filter names an engine run status or projection state that does not exist.
func (f *TraceFilter) Validate() ([]Condition, error) {
	if f.EngineRunStatus != "" && !slices.Contains(engineRunStatuses, strings.ToLower(strings.TrimSpace(f.EngineRunStatus))) {
		return nil, &TraceFilterValidationError{Field: "engine_run_status", Value: f.EngineRunStatus}
	}
	if f.EngineProjectionState != "" && !slices.Contains(engineProjectionStates, strings.TrimSpace(f.EngineProjectionState)) {
		return nil, &TraceFilterValidationError{Field: "engine_projection_state", Value: f.EngineProjectionState}
	}
	if err := checkSearchText(f.Query); err != nil {
		return nil, fmt.Errorf("%w: it %w", ErrInvalidQuery, err)
	}
	return ValidateTraceFilters(f.Filters)
}

// SpanSearch is a keyword search over spans: their names, status messages and span ids.
type SpanSearch struct {
	Scope Scope
	// Query is the keyword query, at most MaxSearchText characters. A blank query finds
	// no span.
	Query   string
	Filters []Filter // the span and its trace must pass every one
	Limit   int32
	Offset  int32
	// Near, which needs a VecStore, replaces the Query: it finds the spans that have a
	// vector, the nearest to this one first.
	Near []float32
	// Unranked orders the spans newest first, not by rank, so the order does not tell where
	// the Query matched.
	Unranked bool
	// InPayloads, which needs a PayloadStore, matches the words of the Query in the payload
	// text that PayloadStore.IndexPayloads stored, and nowhere else. The text has the form
	// that PayloadsRedacted names: an index of the other form finds no span.
	InPayloads       bool
	PayloadsRedacted bool
}

// Validate returns the conditions of s.Filters. It fails with ErrInvalidQuery, and with
// a *FilterError as ValidateSpanFilters does.
func (s *SpanSearch) Validate() ([]Condition, error) {
	if err := checkSearchText(s.Query); err != nil {
		return nil, fmt.Errorf("%w: it %w", ErrInvalidQuery, err)
	}
	if s.InPayloads && s.Near != nil {
		return nil, fmt.Errorf("%w: a search of payload text has no semantic mode", ErrInvalidQuery)
	}
	return ValidateSpanFilters(s.Filters)
}

// SpanMatch is a span that a SpanSearch found.
type SpanMatch struct {
	ID uuid.UUID
	// TraceID is the internal id of the span's trace (traces.id).
	TraceID       uuid.UUID
	SpanID        string // the external id the producer sent
	Name          string
	Type          string
	Status        string
	StatusMessage *string
	Model         *string
	Provider      *string
	StartTime     time.Time
	DurationMs    *int64
	// Snippet is the text that matched the query, with each matched word between « and
	// ». A span that only a substring matched has no marked word: SQLite gives it no
	// snippet, and Postgres its text without marks.
	Snippet *string
}
