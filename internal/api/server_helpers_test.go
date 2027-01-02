package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/store"
)

func TestNormalizePagination_Defaults(t *testing.T) {
	limit, offset := normalizePagination(nil, nil)

	if limit != defaultPageLimit {
		t.Fatalf("expected default limit %d, got %d", defaultPageLimit, limit)
	}
	if offset != 0 {
		t.Fatalf("expected default offset 0, got %d", offset)
	}
}

func TestNormalizePagination_ClampsBounds(t *testing.T) {
	tooLarge := 1_000_000
	negative := -42

	limit, offset := normalizePagination(&tooLarge, &negative)

	if limit != maxPageLimit {
		t.Fatalf("expected capped limit %d, got %d", maxPageLimit, limit)
	}
	if offset != 0 {
		t.Fatalf("expected clamped offset 0, got %d", offset)
	}
}

func TestNormalizePagination_ClampsNonPositiveLimit(t *testing.T) {
	zero := 0
	neg := -1

	limitZero, _ := normalizePagination(&zero, nil)
	if limitZero != 1 {
		t.Fatalf("expected limit 1 for zero input, got %d", limitZero)
	}

	limitNeg, _ := normalizePagination(&neg, nil)
	if limitNeg != 1 {
		t.Fatalf("expected limit 1 for negative input, got %d", limitNeg)
	}
}

func TestTraceFilterFromParams_EngineOnlyUsesDynamicQuery(t *testing.T) {
	engineOnly := true

	filter := traceFilterFromParams(store.BoundScope(uuid.New()), &ListTracesParams{
		EngineOnly: &engineOnly,
	}, 50, 0)

	if !filter.EngineOnly {
		t.Fatal("expected engine_only to map into the store filter")
	}
	if !traceNeedsDynamicQuery(&filter) {
		t.Fatal("expected engine_only=true to use the dynamic trace query")
	}
}

func TestTraceFilterFromParams_EngineOnlyFalseIsDefaultPath(t *testing.T) {
	engineOnly := false

	filter := traceFilterFromParams(store.BoundScope(uuid.New()), &ListTracesParams{
		EngineOnly: &engineOnly,
	}, 50, 0)

	if filter.EngineOnly {
		t.Fatal("expected engine_only=false to leave the store filter disabled")
	}
	if traceNeedsDynamicQuery(&filter) {
		t.Fatal("expected engine_only=false alone to preserve the default trace query path")
	}
}

func TestScopeFromRequest_ResolvedProjectBindsScope(t *testing.T) {
	projectID := uuid.New()
	req := httptest.NewRequest(http.MethodGet, "/api/traces", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.ProjectIDKey, projectID))
	rec := httptest.NewRecorder()

	scope, ok := scopeFromRequest(rec, req)
	if !ok {
		t.Fatal("expected scope resolution to succeed")
	}
	if got := scope.ProjectID(); got != projectID {
		t.Fatalf("expected project %s, got %s", projectID, got)
	}
}

// Only a routing bug reaches a handler without middleware.ResolveProject. The
// handler then answers 500 instead of reading across projects.
func TestScopeFromRequest_MissingProjectIsInternalError(t *testing.T) {
	rec := httptest.NewRecorder()

	if _, ok := scopeFromRequest(rec, httptest.NewRequest(http.MethodGet, "/api/traces", nil)); ok {
		t.Fatal("expected scope resolution to fail without a project")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
	}
}

// A value that cannot be encoded must surface as a 500, not as a 200 with an empty
// body. A far-future timestamp read back in a positive-offset zone is such a value (#370).
func TestWriteJSON_EncodeFailureReturns500(t *testing.T) {
	rec := httptest.NewRecorder()

	writeJSON(rec, http.StatusOK, map[string]time.Time{"start": time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)})

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d with body %q", rec.Code, rec.Body.String())
	}
	var body Error
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	if body.Code != "internal_error" {
		t.Fatalf("expected internal_error, got %q", body.Code)
	}
}
