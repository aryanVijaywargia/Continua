package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
)

// writeJSON encodes v before it writes the status, so a value that cannot be encoded
// (a time past year 9999) becomes a 500 instead of a success status with no body.
func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	encodeJSON(w, status, v, true)
}

// writeVerbatimJSON is writeJSON for an answer with a json.RawMessage that a client shows as
// text: it does not change <, > and & in it to escapes.
func writeVerbatimJSON(w http.ResponseWriter, status int, v any) {
	encodeJSON(w, status, v, false)
}

func encodeJSON(w http.ResponseWriter, status int, v any, escapeHTML bool) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(escapeHTML)
	if err := encoder.Encode(v); err != nil {
		slog.Error("encode JSON response", "status", status, "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to encode the response")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = body.WriteTo(w)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	resp := Error{
		Code:    code,
		Message: message,
	}
	writeJSON(w, status, resp)
}

func writeEngineError(w http.ResponseWriter, err error, fallbackMessage string) {
	var apiErr *engineAPIError
	if errors.As(err, &apiErr) {
		writeError(w, apiErr.HTTPStatus, apiErr.Code, apiErr.Message)
		return
	}
	var sharedErr *enginecontrol.APIError
	if errors.As(err, &sharedErr) {
		writeError(w, sharedErr.HTTPStatus, sharedErr.Code, sharedErr.Message)
		return
	}

	writeError(w, http.StatusInternalServerError, "internal_error", fallbackMessage)
}

func notifyEngineChannel(ctx context.Context, db enginedb.DBTX, channel string) error {
	_, err := db.Exec(ctx, "SELECT pg_notify($1, '')", channel)
	return err
}

func decodeJSONRequest(w http.ResponseWriter, r *http.Request, dest any) bool {
	if err := json.NewDecoder(r.Body).Decode(dest); isMaxBytesError(err) {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "The request body is too large")
		return false
	} else if timeErr := (*time.ParseError)(nil); errors.As(err, &timeErr) {
		writeError(w, http.StatusBadRequest, "invalid_json", fmt.Sprintf("%q is not an RFC 3339 time, such as 2026-12-01T00:00:00Z", timeErr.Value))
		return false
	} else if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "Failed to parse request body: "+err.Error())
		return false
	}
	return true
}

func decodeOptionalJSONRequest(w http.ResponseWriter, r *http.Request, dest any) bool {
	if r.Body == nil || r.ContentLength == 0 {
		return true
	}

	if err := json.NewDecoder(r.Body).Decode(dest); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "Failed to parse request body: "+err.Error())
		return false
	}
	return true
}

// write413Error writes a 413 error response in the spec-compliant format.
// Per spec: {"error": "batch exceeds 5MB limit"}
func write413Error(w http.ResponseWriter, message string) {
	resp := struct {
		Error string `json:"error"`
	}{
		Error: message,
	}
	writeJSON(w, http.StatusRequestEntityTooLarge, resp)
}

// isMaxBytesError checks if the error is from MaxBytesReader exceeding the limit.
func isMaxBytesError(err error) bool {
	if err == nil {
		return false
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return true
	}
	return strings.Contains(err.Error(), "request body too large")
}

func normalizePagination(limitParam, offsetParam *int) (limit, offset int32) {
	limit = normalizeLimit(limitParam, defaultPageLimit, maxPageLimit)
	offset = 0

	if offsetParam != nil {
		offset = int32(*offsetParam)
	}
	if offset < 0 {
		offset = 0
	}

	return limit, offset
}

func normalizeLimit(limitParam *int, defaultLimit, maxLimit int32) int32 {
	limit := defaultLimit
	if limitParam != nil {
		limit = int32(*limitParam)
	}
	if limit < 1 {
		limit = 1
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	return limit
}

// requestProjectID returns the project middleware.ResolveProject stored for the
// request. The router runs ResolveProject before every handler that calls this,
// so a missing project is a server bug and answers 500.
func requestProjectID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	projectID, ok := middleware.GetProjectID(r.Context())
	if !ok {
		slog.ErrorContext(r.Context(), "handler reached without a resolved project", "path", r.URL.Path)
		writeError(w, http.StatusInternalServerError, "internal_error", "Missing project context")
		return uuid.Nil, false
	}
	return projectID, true
}

// scopeFromRequest returns the read scope of the request's project.
func scopeFromRequest(w http.ResponseWriter, r *http.Request) (store.Scope, bool) {
	projectID, ok := requestProjectID(w, r)
	if !ok {
		return store.Scope{}, false
	}
	return store.BoundScope(projectID), true
}

// enumParamError reports a query parameter that holds a value the contract's enum does
// not list. The generated binding takes any string for an enum, so an unknown value was
// ignored (#382).
func enumParamError[T ~string](name string, value *T, allowed ...T) error {
	if value == nil || slices.Contains(allowed, *value) {
		return nil
	}
	values := make([]string, len(allowed))
	for i, v := range allowed {
		values[i] = string(v)
	}
	return fmt.Errorf("invalid %s %q: want one of %s", name, *value, strings.Join(values, ", "))
}

// writeParamError answers a parameter that the generated binding cannot read, such as a
// malformed UUID or time, with the JSON error. The binding's default was a text/plain
// body (#382).
func writeParamError(w http.ResponseWriter, _ *http.Request, err error) {
	writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
}

func traceSortDirectionFromParams(params *ListTracesParams) store.SortDirection {
	if params.SortDir != nil && *params.SortDir == ListTracesParamsSortDirAsc {
		return store.SortDirectionAsc
	}
	return store.SortDirectionDesc
}

func traceFilterFromParams(scope store.Scope, params *ListTracesParams, limit, offset int32) store.TraceFilter {
	filter := store.TraceFilter{
		Scope:   scope,
		SortDir: traceSortDirectionFromParams(params),
		Limit:   limit,
		Offset:  offset,
	}

	if params.Q != nil {
		filter.Query = strings.TrimSpace(*params.Q)
	}
	if params.Status != nil {
		filter.Status = string(*params.Status)
	}
	if params.StartTimeFrom != nil {
		filter.StartTimeFrom = params.StartTimeFrom
	}
	if params.StartTimeTo != nil {
		filter.StartTimeTo = params.StartTimeTo
	}
	if params.UserId != nil {
		filter.UserID = *params.UserId
	}
	if params.EngineInstanceKey != nil {
		filter.EngineInstanceKey = *params.EngineInstanceKey
	}
	if params.EngineRunId != nil {
		id := *params.EngineRunId
		filter.EngineRunID = &id
	}
	if params.EngineDefinitionName != nil {
		filter.EngineDefinitionName = *params.EngineDefinitionName
	}
	if params.EngineDefinitionVersion != nil {
		filter.EngineDefinitionVersion = *params.EngineDefinitionVersion
	}
	if params.EngineRunStatus != nil {
		filter.EngineRunStatus = string(*params.EngineRunStatus)
	}
	if params.EngineParentRunId != nil {
		id := *params.EngineParentRunId
		filter.EngineParentRunID = &id
	}
	if params.EngineRootRunId != nil {
		id := *params.EngineRootRunId
		filter.EngineRootRunID = &id
	}
	if params.EngineChildKey != nil {
		filter.EngineChildKey = *params.EngineChildKey
	}
	if params.EngineChildDepth != nil {
		depth := int32(*params.EngineChildDepth)
		filter.EngineChildDepth = &depth
	}
	if params.EngineProjectionState != nil {
		filter.EngineProjectionState = string(*params.EngineProjectionState)
	}
	if params.EngineOnly != nil {
		filter.EngineOnly = *params.EngineOnly
	}
	if params.SessionId != nil {
		id := *params.SessionId
		filter.SessionID = &id
	}
	if params.HasErrors != nil {
		filter.HasErrors = params.HasErrors
	}
	if params.MinDurationMs != nil {
		filter.MinDurationMs = params.MinDurationMs
	}

	return filter
}

func traceHasSearchQuery(filter *store.TraceFilter) bool {
	return strings.TrimSpace(filter.Query) != ""
}

func traceNeedsDynamicQuery(filter *store.TraceFilter) bool {
	return traceHasSearchQuery(filter) ||
		filter.Status != "" ||
		filter.StartTimeFrom != nil ||
		filter.StartTimeTo != nil ||
		filter.UserID != "" ||
		filter.EngineInstanceKey != "" ||
		filter.EngineRunID != nil ||
		filter.EngineDefinitionName != "" ||
		filter.EngineDefinitionVersion != "" ||
		filter.EngineRunStatus != "" ||
		filter.EngineParentRunID != nil ||
		filter.EngineRootRunID != nil ||
		filter.EngineChildKey != "" ||
		filter.EngineChildDepth != nil ||
		filter.EngineProjectionState != "" ||
		filter.EngineOnly ||
		filter.HasErrors != nil ||
		filter.MinDurationMs != nil
}

func sessionSortFromParams(params *ListSessionsParams) (store.SessionSortBy, store.SortDirection) {
	sortBy := store.SessionSortByCreatedAt
	if params.SortBy != nil && *params.SortBy == TraceCount {
		sortBy = store.SessionSortByTraceCount
	}
	if params.SortDir != nil && *params.SortDir == ListSessionsParamsSortDirAsc {
		return sortBy, store.SortDirectionAsc
	}
	return sortBy, store.SortDirectionDesc
}

func sessionFilterFromParams(scope store.Scope, params *ListSessionsParams, limit, offset int32) store.SessionFilter {
	sortBy, sortDir := sessionSortFromParams(params)
	filter := store.SessionFilter{
		Scope:   scope,
		SortBy:  sortBy,
		SortDir: sortDir,
		Limit:   limit,
		Offset:  offset,
	}

	if params.Q != nil {
		filter.Query = *params.Q
	}
	if params.UserId != nil {
		filter.UserID = *params.UserId
	}

	return filter
}

func sessionNeedsDynamicQuery(filter *store.SessionFilter) bool {
	return strings.TrimSpace(filter.Query) != "" ||
		filter.UserID != "" ||
		filter.SortBy != store.SessionSortByCreatedAt ||
		filter.SortDir != store.SortDirectionDesc
}

func apiIngestResponse(result *ingest.IngestResponse) IngestResponse {
	resp := IngestResponse{
		Status:        IngestResponseStatus(result.Status),
		BatchKey:      result.BatchKey,
		BatchId:       &result.BatchID,
		TraceCount:    &result.TraceCount,
		SpanCount:     &result.SpanCount,
		EventCount:    &result.EventCount,
		AcceptedCount: &result.AcceptedCount,
		RejectedCount: &result.RejectedCount,
	}
	if len(result.Errors) > 0 {
		resp.Errors = &result.Errors
	}

	return resp
}

func (s *Server) getScopedTrace(
	ctx context.Context,
	w http.ResponseWriter,
	scope store.Scope,
	traceID uuid.UUID,
) (store.TraceRead, bool) {
	trace, err := s.store.GetTrace(ctx, scope, traceID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Trace not found")
		return store.TraceRead{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to get trace")
		return store.TraceRead{}, false
	}

	return trace, true
}
