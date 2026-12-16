package api

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"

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
			var filterErr *store.TraceFilterValidationError
			if errors.As(err, &filterErr) {
				writeError(w, http.StatusBadRequest, "invalid_request", filterErr.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to search traces")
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
	offset, ok := searchCursorOffset(w, req.Cursor)
	if !ok {
		return
	}

	result, err := s.store.ListTracesFiltered(r.Context(), store.TraceFilter{
		Scope:   scope,
		Query:   deref(req.Query),
		Filters: storeFilters(req.Filters),
		Limit:   normalizeLimit(req.Limit, defaultSearchLimit, maxSearchLimit),
		Offset:  offset,
	})
	if err != nil {
		writeSearchError(w, err, "Failed to search traces")
		return
	}

	resp := TraceSearchResponse{Traces: make([]TraceSearchHit, len(result.Traces)), Total: int(result.Total)}
	for i := range result.Traces {
		resp.Traces[i] = traceSearchHitToAPI(&result.Traces[i])
	}
	if next := offset + int32(len(result.Traces)); int64(next) < result.Total {
		resp.NextCursor = encodeSearchCursor(next)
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
	offset, ok := searchCursorOffset(w, req.Cursor)
	if !ok {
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
		resp.NextCursor = encodeSearchCursor(offset + limit)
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

// writeSearchError answers a filter the store rejected with 400, and any other error
// with 500.
func writeSearchError(w http.ResponseWriter, err error, message string) {
	var filterErr *store.FilterError
	if errors.As(err, &filterErr) {
		writeError(w, http.StatusBadRequest, "invalid_filter", filterErr.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "internal_error", message)
}

// encodeSearchCursor returns the cursor of the search page that starts at offset. A
// client treats it as opaque, so the encoding can change.
func encodeSearchCursor(offset int32) *string {
	cursor := base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(int(offset))))
	return &cursor
}

// searchCursorOffset returns the offset of the page that cursor names: 0 for no cursor.
// It answers 400 for a cursor that encodeSearchCursor did not write.
func searchCursorOffset(w http.ResponseWriter, cursor *string) (int32, bool) {
	if cursor == nil || *cursor == "" {
		return 0, true
	}
	raw, err := base64.RawURLEncoding.DecodeString(*cursor)
	if err == nil {
		offset, err := strconv.ParseInt(string(raw), 10, 32)
		if err == nil && offset >= 0 {
			return int32(offset), true
		}
	}
	writeError(w, http.StatusBadRequest, "invalid_cursor", "Invalid cursor")
	return 0, false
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
