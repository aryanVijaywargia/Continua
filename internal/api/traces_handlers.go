package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/continua-ai/continua/internal/digest"
	"github.com/continua-ai/continua/internal/store"
)

const (
	defaultPayloadWindowChars = 4000
	maxPayloadWindowChars     = 10000

	defaultFindLimit = int32(20)
	maxFindLimit     = int32(50)
)

// errInvalidPayloadWindow marks a getSpanPayload window parameter that the client
// must correct.
var errInvalidPayloadWindow = errors.New("invalid payload window")

var allFindFields = []TraceFindField{
	TraceFindFieldName, TraceFindFieldStatusMessage, TraceFindFieldInput, TraceFindFieldOutput, TraceFindFieldMetadata,
}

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

// GetSpanPayload returns the input, output, and metadata payloads of one span, or
// with a window parameter, a window of their text.
func (s *Server) GetSpanPayload(w http.ResponseWriter, r *http.Request, id, spanUUID openapi_types.UUID, params GetSpanPayloadParams) {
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

	if params.Offset == nil && params.MaxChars == nil && params.JsonPath == nil && params.Grep == nil {
		writeJSON(w, http.StatusOK, spanPayloadToAPI(&payload))
		return
	}

	window, err := spanPayloadWindow(&payload, &params)
	if errors.Is(err, errInvalidPayloadWindow) {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read span payload")
		return
	}
	writeJSON(w, http.StatusOK, SpanPayload{
		Text:       &window.Text,
		Offset:     &window.Offset,
		TotalChars: &window.TotalChars,
		NextOffset: window.NextOffset,
	})
}

// spanPayloadWindow returns the window of the span's payload text that params select.
// The text is the value at json_path in {input, output, metadata}, or that whole
// object, filtered by grep. An invalid parameter fails with errInvalidPayloadWindow.
func spanPayloadWindow(payload *store.SpanPayload, params *GetSpanPayloadParams) (digest.Window, error) {
	offset, maxChars := 0, defaultPayloadWindowChars
	if params.Offset != nil {
		offset = *params.Offset
	}
	if params.MaxChars != nil {
		maxChars = *params.MaxChars
	}
	if offset < 0 {
		return digest.Window{}, fmt.Errorf("%w: offset must not be negative", errInvalidPayloadWindow)
	}
	if maxChars < 1 || maxChars > maxPayloadWindowChars {
		return digest.Window{}, fmt.Errorf("%w: max_chars must be between 1 and %d", errInvalidPayloadWindow, maxPayloadWindowChars)
	}
	var grep *regexp.Regexp
	if params.Grep != nil {
		var err error
		if grep, err = regexp.Compile("(?m)" + *params.Grep); err != nil {
			return digest.Window{}, fmt.Errorf("%w: grep: %w", errInvalidPayloadWindow, err)
		}
	}

	raw := payloadDocument(payload)
	if params.JsonPath != nil {
		value, err := digest.ResolvePath(raw, *params.JsonPath)
		if err != nil {
			return digest.Window{}, fmt.Errorf("%w: json_path: %w", errInvalidPayloadWindow, err)
		}
		raw = value
	}
	text, err := digest.PayloadText(raw)
	if err != nil {
		return digest.Window{}, fmt.Errorf("render span payload: %w", err)
	}
	if grep != nil {
		text = digest.Grep(text, grep)
	}
	return digest.WindowOf(text, offset, maxChars), nil
}

// payloadDocument joins the stored payloads of a span into one JSON object, with the
// keys input, output and metadata.
func payloadDocument(payload *store.SpanPayload) json.RawMessage {
	var members []string
	for _, member := range []struct {
		key string
		raw json.RawMessage
	}{{"input", payload.Input}, {"output", payload.Output}, {"metadata", payload.Metadata}} {
		if len(member.raw) > 0 {
			members = append(members, fmt.Sprintf("%q:%s", member.key, member.raw))
		}
	}
	return json.RawMessage("{" + strings.Join(members, ",") + "}")
}

// GetTraceDigest returns a compact outline of one trace.
func (s *Server) GetTraceDigest(w http.ResponseWriter, r *http.Request, id openapi_types.UUID, _ GetTraceDigestParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}

	trace, ok := s.getScopedTrace(r.Context(), w, scope, id)
	if !ok {
		return
	}

	spans, err := s.store.ListSpanSummariesByTrace(r.Context(), scope, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list spans")
		return
	}
	events, err := s.store.ListSpanEventsByTrace(r.Context(), scope, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list timeline events")
		return
	}

	d := digest.Build(digestInput(&trace, spans, events, time.Now()))
	writeJSON(w, http.StatusOK, traceDigestToAPI(&trace, len(spans), d))
}

// FindInTrace returns the matches of a regular expression in the span names, status
// messages and payloads of one trace.
func (s *Server) FindInTrace(w http.ResponseWriter, r *http.Request, id openapi_types.UUID, params FindInTraceParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}

	pattern, err := regexp.Compile(params.Pattern)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Invalid pattern: "+err.Error())
		return
	}
	fields := allFindFields
	if params.Fields != nil {
		fields = *params.Fields
		for _, field := range fields {
			if err := enumParamError("fields", &field, allFindFields...); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
		}
	}
	limit := int(normalizeLimit(params.Limit, defaultFindLimit, maxFindLimit))

	if _, ok := s.getScopedTrace(r.Context(), w, scope, id); !ok {
		return
	}
	spans, err := s.store.ListSpanSummariesByTrace(r.Context(), scope, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list spans")
		return
	}

	matches := make([]TraceFindMatch, 0)
	for i := range spans {
		found, err := s.findInSpan(r.Context(), scope, &spans[i], pattern, fields, limit+1-len(matches))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to search span payloads")
			return
		}
		if matches = append(matches, found...); len(matches) > limit {
			break
		}
	}

	hasMore := len(matches) > limit
	if hasMore {
		matches = matches[:limit]
	}
	writeJSON(w, http.StatusOK, TraceFindResult{Matches: matches, HasMore: hasMore})
}

// findInSpan returns the first limit matches of pattern in fields of one span.
func (s *Server) findInSpan(
	ctx context.Context, scope store.Scope, span *store.SpanSummary, pattern *regexp.Regexp, fields []TraceFindField, limit int,
) ([]TraceFindMatch, error) {
	var payload store.SpanPayload
	readsPayload := func(field TraceFindField) bool {
		return field != TraceFindFieldName && field != TraceFindFieldStatusMessage
	}
	if slices.ContainsFunc(fields, readsPayload) {
		var err error
		if payload, err = s.store.GetSpanPayload(ctx, scope, span.TraceID, span.ID); err != nil {
			return nil, fmt.Errorf("get payload of span %s: %w", span.ID, err)
		}
	}

	var matches []TraceFindMatch
	for _, field := range fields {
		text, err := spanFieldText(span, &payload, field)
		if err != nil {
			return nil, fmt.Errorf("read %s of span %s: %w", field, span.ID, err)
		}
		for _, match := range digest.FindMatches(pattern, text, limit-len(matches)) {
			matches = append(matches, TraceFindMatch{
				TraceId:  span.TraceID,
				SpanId:   span.SpanID,
				SpanUuid: span.ID,
				SpanName: span.Name,
				Field:    field,
				Offset:   match.Offset,
				Snippet:  match.Snippet,
			})
		}
	}
	return matches, nil
}

// spanFieldText returns the text of a field that find searches. A payload field's text
// is the text that getSpanPayload returns with json_path set to the field.
func spanFieldText(span *store.SpanSummary, payload *store.SpanPayload, field TraceFindField) (string, error) {
	var raw json.RawMessage
	switch field {
	case TraceFindFieldName:
		return span.Name, nil
	case TraceFindFieldStatusMessage:
		return deref(span.StatusMessage), nil
	case TraceFindFieldInput:
		raw = payload.Input
	case TraceFindFieldOutput:
		raw = payload.Output
	case TraceFindFieldMetadata:
		raw = payload.Metadata
	}
	if len(raw) == 0 {
		return "", nil
	}
	return digest.PayloadText(raw)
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
