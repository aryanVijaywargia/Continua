package api

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/continua-ai/continua/internal/ai/redact"
	"github.com/continua-ai/continua/internal/digest"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store"
)

const (
	defaultPayloadWindowChars = 4000
	maxPayloadWindowChars     = 10000
	// maxPayloadWindowBytes keeps a window, with the fields around it, under the 24000
	// bytes of get_span's maxResultBytes. A tool result over that loses text that
	// next_offset then skips.
	maxPayloadWindowBytes = 23000
	maxJSONPathChars      = 500

	defaultFindLimit = int32(20)
	maxFindLimit     = int32(50)

	// searchTimeout bounds find and grep. A search looks at it between matches, so it
	// can end some seconds later.
	searchTimeout = 3 * time.Second

	// queryTimeout bounds a search or an aggregation over the traces or the spans of a
	// project. On 1,000,000 spans on SQLite, a word in each span with 50 filters took 8 s,
	// and the percentiles of all spans in as many groups 9 s.
	queryTimeout = 15 * time.Second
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
		ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
		defer cancel()
		result, err := s.searchTraces(ctx, &filter)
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

	runStatuses := s.openRunStatuses(r.Context(), traces)
	apiTraces := make([]Trace, len(traces))
	for i := range traces {
		apiTraces[i] = traceToAPI(&traces[i])
		apiTraces[i].RunStatus = runStatuses[traces[i].ID]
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
	if err := enumParamError("mode", req.Mode, Keyword, Semantic, Hybrid); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.Mode != nil && *req.Mode != Keyword {
		s.searchTracesRanked(w, r, scope, &req)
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

	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	result, err := s.searchTraces(ctx, &filter)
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

// SearchSpans finds spans by keyword or by meaning, with the filters of SearchTraces, or
// by keyword in their payload text.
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
	if err := enumParamError("mode", req.Mode, Keyword, Semantic, Hybrid); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	inPayloads := req.InPayloads != nil && *req.InPayloads
	if req.Mode != nil && *req.Mode != Keyword {
		if inPayloads {
			writeError(w, http.StatusBadRequest, "invalid_request", errPayloadMode.Error())
			return
		}
		s.searchSpansRanked(w, r, scope, &req)
		return
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "query is required")
		return
	}
	offset, err := parseOffsetCursor(req.Cursor)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cursor", err.Error())
		return
	}

	limit := normalizeLimit(req.Limit, defaultSearchLimit, maxSearchLimit)
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	// One span past the page tells whether another page follows.
	search := store.SpanSearch{
		Scope:      scope,
		Query:      query,
		Filters:    storeFilters(req.Filters),
		Limit:      limit + 1,
		Offset:     offset,
		InPayloads: inPayloads,
	}
	var resp SpanSearchResponse
	if inPayloads {
		coverage, err := s.preparePayloadSearch(ctx, &search)
		if err != nil {
			writeSearchError(w, err, "Failed to search spans")
			return
		}
		resp.IndexCoverage = &coverage
	}
	matches, err := s.searchSpans(ctx, &search)
	if len(matches) > int(limit) {
		matches = matches[:limit]
		resp.NextCursor = offsetCursor(offset + limit)
	}
	if err == nil && inPayloads {
		err = s.setPayloadSnippets(ctx, &search, matches)
	}
	if err != nil {
		writeSearchError(w, err, "Failed to search spans")
		return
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

// writeSearchError answers a search that the store rejected with 400, one that ran into
// queryTimeout with 422, and any other error with 500. The same search would run into the
// timeout again, so the answer is not a 503, which asks for a retry.
func writeSearchError(w http.ResponseWriter, err error, message string) {
	var filterErr *store.FilterError
	var traceFilterErr *store.TraceFilterValidationError
	switch {
	case errors.As(err, &filterErr):
		writeError(w, http.StatusBadRequest, "invalid_filter", filterErr.Error())
	case errors.As(err, &traceFilterErr), errors.Is(err, store.ErrInvalidQuery), errors.Is(err, store.ErrInvalidAggregation),
		errors.Is(err, errRedactedValue), errors.Is(err, errRedactedContains):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, store.ErrNoPayloadStore):
		writeError(w, http.StatusNotImplemented, "payload_search_unsupported", err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusUnprocessableEntity, "search_too_broad", fmt.Sprintf(
			"The search took longer than %s. Narrow it: use fewer or rarer words, such as an error name or an id.", queryTimeout))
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
	startedAt := time.UnixMicro(micros).UTC()
	// No trace starts before year 0, the first of RFC 3339. Postgres takes no time before
	// 4713 BC.
	if startedAt.Year() < 0 {
		return nil, errInvalidSearchCursor
	}
	traceID, err := uuid.Parse(id)
	if err != nil {
		return nil, errInvalidSearchCursor
	}
	return &store.TracePosition{StartedAt: startedAt, ID: traceID}, nil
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

	engineSummary, err := s.liveEngineSummary(r.Context(), &trace)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read engine summary")
		return
	}

	resp := traceDetailToAPIWithEngine(&trace, engineSummary)
	resp.RunStatus = s.openRunStatuses(r.Context(), []store.TraceRead{trace})[trace.ID]
	writeJSON(w, http.StatusOK, resp)
}

// openRunStatuses returns the status of the engine v2 run of each running trace that has one, by the id of
// the trace. The trace stays running while its run is open, also when its agent is gone (#910). A server
// without a journal, or one that cannot read it now, answers without the statuses.
func (s *Server) openRunStatuses(ctx context.Context, traces []store.TraceRead) map[uuid.UUID]*RunStatus {
	var ids []uuid.UUID
	for i := range traces {
		if t := &traces[i]; t.EngineRunID != nil && mapTraceStatus(t.Status) == string(TraceStatusRUNNING) {
			ids = append(ids, *t.EngineRunID)
		}
	}
	reads := s.journal
	if len(ids) == 0 || reads == nil && s.engine == nil {
		return nil
	}
	var err error
	if reads == nil {
		reads, err = s.engine.Journal(ctx)
	}
	var statuses map[uuid.UUID]journal.RunStatus
	if err == nil {
		statuses, err = reads.RunStatuses(ctx, ids)
	}
	if err != nil {
		slog.WarnContext(ctx, "trace_run_statuses_failed", "err", err)
		return nil
	}
	byTrace := make(map[uuid.UUID]*RunStatus, len(statuses))
	for i := range traces {
		if id := traces[i].EngineRunID; id != nil {
			if status, ok := statuses[*id]; ok {
				shown := RunStatus(status)
				byTrace[traces[i].ID] = &shown
			}
		}
	}
	return byTrace
}

// liveEngineSummary reads the trace's engine run from the engine when the trace's
// projected columns are behind it. It returns nil when the projection is enough.
func (s *Server) liveEngineSummary(ctx context.Context, trace *store.TraceRead) (*EngineRunSummary, error) {
	if s.engineControl == nil {
		return nil, nil
	}
	readLive, err := s.engineControl.shouldReadLiveTraceSummary(ctx, trace)
	if err != nil || !readLive {
		return nil, err
	}
	summary, err := s.engineControl.ReadRunSummary(ctx, store.BoundScope(trace.ProjectID), *trace.EngineRunID)
	if err != nil {
		return nil, err
	}
	mapped := engineRunSummaryToAPI(&summary)
	return &mapped, nil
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

	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	window, err := spanPayloadWindow(ctx, &payload, &params)
	if errors.Is(err, errInvalidPayloadWindow) {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read span payload")
		return
	}
	writeJSON(w, http.StatusOK, window)
}

// spanPayloadWindow returns the window of the span's payload text that params select.
// The text is the value at json_path in {input, output, metadata}, or that whole
// object, filtered by grep until ctx ends. With the redactor of ctx, the whole object is
// redacted first: the key before a value can say that it is a secret. An invalid parameter
// fails with errInvalidPayloadWindow.
func spanPayloadWindow(ctx context.Context, payload *store.SpanPayload, params *GetSpanPayloadParams) (*SpanPayload, error) {
	offset, maxChars := 0, defaultPayloadWindowChars
	if params.Offset != nil {
		offset = *params.Offset
	}
	if params.MaxChars != nil {
		maxChars = *params.MaxChars
	}
	if offset < 0 {
		return nil, fmt.Errorf("%w: offset must not be negative", errInvalidPayloadWindow)
	}
	if maxChars < 1 || maxChars > maxPayloadWindowChars {
		return nil, fmt.Errorf("%w: max_chars must be between 1 and %d", errInvalidPayloadWindow, maxPayloadWindowChars)
	}
	if utf8.RuneCountInString(deref(params.JsonPath)) > maxJSONPathChars {
		return nil, fmt.Errorf("%w: json_path is longer than %d characters", errInvalidPayloadWindow, maxJSONPathChars)
	}
	var grep *regexp.Regexp
	if params.Grep != nil {
		var err error
		if grep, err = digest.CompilePattern(*params.Grep); err != nil {
			return nil, fmt.Errorf("%w: grep: %w", errInvalidPayloadWindow, err)
		}
	}

	raw := payloadDocument(payload)
	clean := redact.FromContext(ctx)
	if clean != nil {
		raw = json.RawMessage(clean(string(raw)))
	}
	if params.JsonPath != nil {
		value, err := digest.ResolvePath(raw, *params.JsonPath)
		if err != nil {
			return nil, fmt.Errorf("%w: json_path: %w", errInvalidPayloadWindow, err)
		}
		raw = value
	}
	text, err := digest.PayloadText(raw)
	if err != nil {
		return nil, fmt.Errorf("render span payload: %w", err)
	}
	var incomplete *bool
	if grep != nil {
		lines, complete := digest.Grep(ctx, grep, text)
		text, incomplete = lines, boolPtr(!complete)
	}
	var placeholders [][]int
	if clean != nil {
		placeholders = redact.FindPlaceholders(text)
	}
	window := digest.WindowOf(text, placeholders, offset, maxChars, maxPayloadWindowBytes)
	return &SpanPayload{
		Text:       &window.Text,
		Offset:     &window.Offset,
		TotalChars: &window.TotalChars,
		NextOffset: window.NextOffset,
		Incomplete: incomplete,
	}, nil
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

	engineSummary, err := s.liveEngineSummary(r.Context(), &trace)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read engine summary")
		return
	}

	engine := traceDetailToAPIWithEngine(&trace, engineSummary).Engine
	in := digestInput(&trace, engine, spans, events, time.Now())
	in.Redact = redact.FromContext(r.Context())
	d := digest.Build(in)
	writeJSON(w, http.StatusOK, traceDigestToAPI(&trace, len(spans), d))
}

// FindInTrace returns the matches of a regular expression in the span names, status
// messages and payloads of one trace.
func (s *Server) FindInTrace(w http.ResponseWriter, r *http.Request, id openapi_types.UUID, params FindInTraceParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}

	pattern, err := digest.CompilePattern(params.Pattern)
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

	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	matches, complete, err := s.findInSpans(ctx, scope, spans, pattern, fields, limit+1)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to search span payloads")
		return
	}

	hasMore := len(matches) > limit
	if hasMore {
		matches = matches[:limit]
	}
	writeJSON(w, http.StatusOK, TraceFindResult{Matches: matches, HasMore: hasMore, Incomplete: !complete})
}

// findInSpans returns the first limit matches of pattern in fields of spans. It searches
// the text that the redactor of ctx, if any, returns. The search is not complete when ctx
// ends first or a field is too long to search to its end.
func (s *Server) findInSpans(
	ctx context.Context, scope store.Scope, spans []store.SpanSummary, pattern *regexp.Regexp, fields []TraceFindField, limit int,
) (matches []TraceFindMatch, complete bool, err error) {
	readsPayload := slices.ContainsFunc(fields, func(field TraceFindField) bool {
		return field != TraceFindFieldName && field != TraceFindFieldStatusMessage
	})
	clean := redact.FromContext(ctx)
	matches, complete = []TraceFindMatch{}, true
	for i := range spans {
		span := &spans[i]
		var payload store.SpanPayload
		if readsPayload {
			payload, err = s.store.GetSpanPayload(ctx, scope, span.TraceID, span.ID)
			if err != nil && ctx.Err() == nil {
				return nil, false, fmt.Errorf("get payload of span %s: %w", span.ID, err)
			}
		}
		for _, field := range fields {
			if ctx.Err() != nil {
				return matches, false, nil
			}
			text, err := spanFieldText(span, &payload, field, clean)
			if err != nil {
				return nil, false, fmt.Errorf("read %s of span %s: %w", field, span.ID, err)
			}
			var placeholders [][]int
			if clean != nil {
				placeholders = redact.FindPlaceholders(text)
			}
			found, searchedAll := digest.FindMatches(ctx, pattern, text, placeholders, limit-len(matches))
			complete = complete && searchedAll
			for _, match := range found {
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
			if len(matches) == limit {
				return matches, complete, nil
			}
		}
	}
	return matches, complete, nil
}

// spanFieldText returns the text of a field that find searches, redacted with clean unless
// it is nil. A payload field's text is the text that getSpanPayload returns with json_path
// set to the field.
func spanFieldText(
	span *store.SpanSummary, payload *store.SpanPayload, field TraceFindField, clean func(string) string,
) (string, error) {
	if clean == nil {
		clean = func(text string) string { return text }
	}
	var raw json.RawMessage
	switch field {
	case TraceFindFieldName:
		return clean(span.Name), nil
	case TraceFindFieldStatusMessage:
		return clean(deref(span.StatusMessage)), nil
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
	// In an array, a string is redacted as JSON too, as it is in getSpanPayload's object.
	list := clean("[" + string(raw) + "]")
	return digest.PayloadText(json.RawMessage(list[1 : len(list)-1]))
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
