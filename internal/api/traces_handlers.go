package api

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/continua-ai/continua/internal/store"
)

// ListTraces returns a paginated list of traces with optional filtering.
//
//nolint:gocritic // Signature is generated from the OpenAPI contract.
func (s *Server) ListTraces(w http.ResponseWriter, r *http.Request, params ListTracesParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}
	if err := cmp.Or(
		enumParamError("sort_by", params.SortBy, StartedAt),
		enumParamError("sort_dir", params.SortDir, ListTracesParamsSortDirAsc, ListTracesParamsSortDirDesc),
		enumParamError("status", params.Status,
			ListTracesParamsStatusRunning, ListTracesParamsStatusCompleted, ListTracesParamsStatusFailed),
	); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	limit, offset := normalizePagination(params.Limit, params.Offset)

	var traces []store.TraceRead
	var total int64
	var err error

	filter := traceFilterFromParams(scope, &params, limit, offset)
	switch {
	case traceNeedsDynamicQuery(&filter):
		result, err := s.store.ListTracesFiltered(r.Context(), filter)
		if err != nil {
			writeSearchError(w, err, "Failed to search traces")
			return
		}
		traces = result.Traces
		total = result.Total
	case filter.SessionID != nil:
		traces, err = s.store.ListTracesBySession(r.Context(), scope, *filter.SessionID, limit, offset, filter.SortDir)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list traces")
			return
		}
		total, err = s.store.CountTracesBySession(r.Context(), scope, *filter.SessionID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to count traces")
			return
		}
	default:
		traces, err = s.store.ListTraces(r.Context(), scope, limit, offset, filter.SortDir)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list traces")
			return
		}
		total, err = s.store.CountTraces(r.Context(), scope)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to count traces")
			return
		}
	}

	if err := s.normalizeTraceProjectionStates(r.Context(), traces); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list traces")
		return
	}

	apiTraces := make([]Trace, len(traces))
	for i := range traces {
		apiTraces[i] = traceToAPI(&traces[i])
	}

	resp := TraceList{
		Traces: apiTraces,
		Total:  int(total),
	}
	writeJSON(w, http.StatusOK, resp)
}

// SearchTraces finds traces with typed filters and an optional keyword query.
//
//nolint:gocritic // Signature is generated from the OpenAPI contract.
func (s *Server) SearchTraces(w http.ResponseWriter, r *http.Request, _ SearchTracesParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}
	var req TraceSearchRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	limit := normalizeLimit(req.Limit, defaultSearchLimit, maxSearchLimit)
	// One trace past the page tells whether another page follows.
	filter := store.TraceFilter{
		Scope:   scope,
		Query:   strings.TrimSpace(deref(req.Query)),
		Filters: storeFilters(req.Filters),
		ByRank:  true,
		Limit:   limit + 1,
	}
	// Without a query the order does not change, so the next page starts after the last
	// trace of this one, also when new traces arrive between the two requests. A rank
	// changes with each new trace, so with a query a page starts at an offset.
	var err error
	if filter.Query == "" {
		filter.After, err = parsePositionCursor(req.Cursor)
	} else {
		filter.Offset, err = parseOffsetCursor(req.Cursor)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cursor", err.Error())
		return
	}

	result, err := s.store.ListTracesFiltered(r.Context(), filter)
	if err != nil {
		writeSearchError(w, err, "Failed to search traces")
		return
	}

	resp := TraceSearchResponse{Total: int(result.Total)}
	if len(result.Traces) > int(limit) {
		result.Traces = result.Traces[:limit]
		if filter.Query == "" {
			resp.NextCursor = positionCursor(&result.Traces[limit-1])
		} else {
			resp.NextCursor = offsetCursor(filter.Offset + limit)
		}
	}
	resp.Traces = make([]TraceSearchHit, len(result.Traces))
	for i := range result.Traces {
		resp.Traces[i] = traceSearchHitToAPI(&result.Traces[i])
	}
	writeJSON(w, http.StatusOK, resp)
}

// SearchSpans finds spans by keyword, with the filters of SearchTraces.
//
//nolint:gocritic // Signature is generated from the OpenAPI contract.
func (s *Server) SearchSpans(w http.ResponseWriter, r *http.Request, _ SearchSpansParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}
	var req SpanSearchRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "query is required")
		return
	}
	offset, err := parseOffsetCursor(req.Cursor)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cursor", err.Error())
		return
	}

	limit := normalizeLimit(req.Limit, defaultSearchLimit, maxSearchLimit)
	// One span past the page tells whether another page follows.
	matches, err := s.store.SearchSpans(r.Context(), store.SpanSearch{
		Scope:   scope,
		Query:   req.Query,
		Filters: storeFilters(req.Filters),
		Limit:   limit + 1,
		Offset:  offset,
	})
	if err != nil {
		writeSearchError(w, err, "Failed to search spans")
		return
	}

	var resp SpanSearchResponse
	if len(matches) > int(limit) {
		matches = matches[:limit]
		resp.NextCursor = offsetCursor(offset + limit)
	}
	resp.Spans = make([]SpanSearchHit, len(matches))
	for i := range matches {
		resp.Spans[i] = spanSearchHitToAPI(&matches[i])
	}
	writeJSON(w, http.StatusOK, resp)
}

// storeFilters converts the filters of a search request.
func storeFilters(filters *[]SearchFilter) []store.Filter {
	converted := make([]store.Filter, len(derefSlice(filters)))
	for i, f := range derefSlice(filters) {
		converted[i] = store.Filter{Field: store.FilterField(f.Field), Op: store.FilterOp(f.Op), Value: f.Value}
	}
	return converted
}

// writeSearchError answers a search that the store rejected with 400, and any other error
// with 500.
func writeSearchError(w http.ResponseWriter, err error, message string) {
	var filterErr *store.FilterError
	var traceFilterErr *store.TraceFilterValidationError
	switch {
	case errors.As(err, &filterErr):
		writeError(w, http.StatusBadRequest, "invalid_filter", filterErr.Error())
	case errors.As(err, &traceFilterErr), errors.Is(err, store.ErrInvalidQuery):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", message)
	}
}

// A search cursor is base64url text, opaque to a client: the offset of the next page, or
// the start in microseconds and the id of the last trace of the page.

var errInvalidSearchCursor = errors.New("invalid cursor")

func offsetCursor(offset int32) *string {
	return encodeSearchCursor(strconv.Itoa(int(offset)))
}

func positionCursor(last *store.TraceRead) *string {
	return encodeSearchCursor(strconv.FormatInt(traceStartedAt(last).UnixMicro(), 10) + "/" + last.ID.String())
}

func encodeSearchCursor(text string) *string {
	cursor := base64.RawURLEncoding.EncodeToString([]byte(text))
	return &cursor
}

// parseOffsetCursor returns the offset of an offsetCursor: 0 for no cursor.
func parseOffsetCursor(cursor *string) (int32, error) {
	if deref(cursor) == "" {
		return 0, nil
	}
	text, err := base64.RawURLEncoding.DecodeString(*cursor)
	if err != nil {
		return 0, errInvalidSearchCursor
	}
	offset, err := strconv.ParseUint(string(text), 10, 31)
	if err != nil {
		return 0, errInvalidSearchCursor
	}
	return int32(offset), nil
}

// parsePositionCursor returns the trace of a positionCursor: nil for no cursor.
func parsePositionCursor(cursor *string) (*store.TracePosition, error) {
	if deref(cursor) == "" {
		return nil, nil
	}
	text, err := base64.RawURLEncoding.DecodeString(*cursor)
	if err != nil {
		return nil, errInvalidSearchCursor
	}
	start, id, _ := strings.Cut(string(text), "/")
	micros, err := strconv.ParseInt(start, 10, 64)
	if err != nil {
		return nil, errInvalidSearchCursor
	}
	traceID, err := uuid.Parse(id)
	if err != nil {
		return nil, errInvalidSearchCursor
	}
	return &store.TracePosition{StartedAt: time.UnixMicro(micros), ID: traceID}, nil
}

// GetTrace returns a trace by ID.
func (s *Server) GetTrace(w http.ResponseWriter, r *http.Request, id openapi_types.UUID, _ GetTraceParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}

	trace, ok := s.getScopedTrace(r.Context(), w, scope, id)
	if !ok {
		return
	}

	var engineSummary *EngineRunSummary
	if s.engineControl != nil {
		readLiveEngineSummary, err := s.engineControl.shouldReadLiveTraceSummary(r.Context(), &trace)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read engine summary")
			return
		}

		if readLiveEngineSummary {
			summary, err := s.engineControl.ReadRunSummary(
				r.Context(),
				store.BoundScope(trace.ProjectID),
				*trace.EngineRunID,
			)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read engine summary")
				return
			}

			mapped := engineRunSummaryToAPI(&summary)
			engineSummary = &mapped
		}
	}

	resp := traceDetailToAPIWithEngine(&trace, engineSummary)
	writeJSON(w, http.StatusOK, resp)
}

// ListSpansByTrace returns spans for a trace.
func (s *Server) ListSpansByTrace(w http.ResponseWriter, r *http.Request, id openapi_types.UUID, _ ListSpansByTraceParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}

	if _, ok := s.getScopedTrace(r.Context(), w, scope, id); !ok {
		return
	}

	spans, err := s.store.ListSpanSummariesByTrace(r.Context(), scope, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list spans")
		return
	}

	apiSpans := make([]Span, len(spans))
	for i := range spans {
		apiSpans[i] = spanToAPI(&spans[i])
	}

	resp := SpanList{
		Spans: apiSpans,
	}
	writeJSON(w, http.StatusOK, resp)
}

// GetSpanPayload returns the input, output, and metadata payloads of one span.
func (s *Server) GetSpanPayload(w http.ResponseWriter, r *http.Request, id, spanUUID openapi_types.UUID, _ GetSpanPayloadParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}

	if _, ok := s.getScopedTrace(r.Context(), w, scope, id); !ok {
		return
	}

	payload, err := s.store.GetSpanPayload(r.Context(), scope, id, spanUUID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Span not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to get span payload")
		return
	}

	writeJSON(w, http.StatusOK, spanPayloadToAPI(&payload))
}

// GetTraceEvents returns merged explicit and synthetic timeline events for a trace.
func (s *Server) GetTraceEvents(w http.ResponseWriter, r *http.Request, id openapi_types.UUID, params GetTraceEventsParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}

	trace, ok := s.getScopedTrace(r.Context(), w, scope, id)
	if !ok {
		return
	}

	if err := s.normalizeTraceProjectionState(r.Context(), &trace); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list timeline events")
		return
	}

	explicitEvents, err := s.store.ListSpanEventsByTrace(r.Context(), scope, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list timeline events")
		return
	}

	spans, err := s.store.ListSpanSummariesByTrace(r.Context(), scope, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list spans")
		return
	}

	entries := buildTimelineEntries(explicitEvents, spans)
	limit := int(normalizeLimit(params.Limit, defaultTimelineLimit, maxTimelineLimit))

	page, err := paginateTimelineEntries(entries, params.After, limit)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cursor", "Invalid cursor")
		return
	}

	apiEvents := make([]TimelineEvent, len(page.page))
	for i := range page.page {
		apiEvents[i] = page.page[i].event
	}

	resp := TimelineResponse{
		Engine:      engineTimelineMetadataFromTrace(&trace),
		Events:      apiEvents,
		HasMore:     page.hasMore,
		TraceStatus: mapTimelineTraceStatus(trace.Status),
	}
	if page.nextCursor != nil {
		resp.NextCursor = page.nextCursor
	}
	if page.pollCursor != nil {
		resp.PollCursor = page.pollCursor
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) normalizeTraceProjectionStates(ctx context.Context, traces []store.TraceRead) error {
	if s.engineControl == nil {
		return nil
	}
	for i := range traces {
		if err := s.normalizeTraceProjectionState(ctx, &traces[i]); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) normalizeTraceProjectionState(ctx context.Context, trace *store.TraceRead) error {
	if s.engineControl == nil || trace == nil || trace.EngineRunID == nil {
		return nil
	}

	projectionState, err := s.engineControl.projectionStateForTrace(ctx, trace)
	if err != nil {
		return err
	}
	trace.EngineProjectionState = &projectionState
	return nil
}
