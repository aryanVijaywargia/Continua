package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/ai/redact"
	"github.com/continua-ai/continua/internal/store"
)

const (
	// rankDepth is how many of the best rows of a list a semantic or hybrid search ranks.
	rankDepth = 200
	// fusionK is the k of reciprocal rank fusion: a row scores the sum of 1/(k + rank) over
	// the lists. With 60, the usual value, a row in both lists is over one that only one
	// list has, unless that one is far better.
	fusionK = 60
)

// rankedSearch is a search in mode semantic or hybrid.
type rankedSearch[T any] struct {
	mode   SearchMode
	query  string
	limit  int32
	cursor *string
	// find returns the best rankDepth rows: by keyword with the query, or the nearest to
	// near.
	find func(ctx context.Context, query string, near []float32) ([]T, error)
	id   func(*T) uuid.UUID
}

// rankedPage is a page of a rankedSearch.
type rankedPage[T any] struct {
	rows     []T
	total    int
	next     *string
	coverage float64
}

// searchRanked runs the search. When it fails, it answers the request and returns false.
func searchRanked[T any](s *Server, w http.ResponseWriter, r *http.Request, projectID uuid.UUID, search *rankedSearch[T]) (rankedPage[T], bool) {
	var page rankedPage[T]
	offset, err := parseOffsetCursor(search.cursor)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cursor", err.Error())
		return page, false
	}
	if search.query == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "query is required in mode "+string(search.mode))
		return page, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	if redact.FromContext(ctx) != nil {
		if _, err := newRedactedSearch(search.query, nil); err != nil {
			writeSearchError(w, err, "Failed to search")
			return page, false
		}
	}
	near, coverage, err := s.embedQuery(ctx, projectID, search.query)
	if err != nil {
		writeAIError(w, r, err)
		return page, false
	}

	var lists [][]T
	if search.mode == Hybrid {
		byKeyword, err := search.find(ctx, search.query, nil)
		if err != nil {
			writeSearchError(w, err, "Failed to search by keyword")
			return page, false
		}
		lists = append(lists, byKeyword)
	}
	byMeaning, err := search.find(ctx, "", near)
	if err != nil {
		writeSearchError(w, err, "Failed to search the semantic index")
		return page, false
	}
	ranked := fuse(append(lists, byMeaning), search.id)

	start := min(int(offset), len(ranked))
	end := min(start+int(search.limit), len(ranked))
	page = rankedPage[T]{rows: ranked[start:end], total: len(ranked), coverage: coverage}
	if end < len(ranked) {
		page.next = offsetCursor(int32(end))
	}
	return page, true
}

// fuse merges lists, each with its best row first, by reciprocal rank fusion. Of a row in
// more than one list, it keeps the one of the first list. Equal scores keep the order of
// the lists.
func fuse[T any](lists [][]T, id func(*T) uuid.UUID) []T {
	scores := map[uuid.UUID]float64{}
	var merged []T
	for _, list := range lists {
		for i := range list {
			key := id(&list[i])
			if _, seen := scores[key]; !seen {
				merged = append(merged, list[i])
			}
			scores[key] += 1 / float64(fusionK+i+1)
		}
	}
	slices.SortStableFunc(merged, func(a, b T) int {
		switch scoreA, scoreB := scores[id(&a)], scores[id(&b)]; {
		case scoreA > scoreB:
			return -1
		case scoreA < scoreB:
			return 1
		default:
			return 0
		}
	})
	return merged
}

// errRemoteClient refuses a semantic search that would let another machine use the stored
// API key.
var errRemoteClient = errors.New("semantic search runs only for clients on this machine, or with CONTINUA_AUTH_TOKEN set: it uses the stored API key")

// embedQuery returns the vector of query, and how far the project's semantic index is.
func (s *Server) embedQuery(ctx context.Context, projectID uuid.UUID, query string) (near []float32, coverage float64, err error) {
	if _, ok := s.store.(store.VecStore); !ok {
		return nil, 0, store.ErrNoVecStore
	}
	if s.semanticIndex == nil {
		return nil, 0, fmt.Errorf("%w, of a server that runs without CONTINUA_AI_DISABLED", ai.ErrSemanticOff)
	}
	if remote, _ := ctx.Value(remoteClientKey{}).(bool); remote {
		return nil, 0, errRemoteClient
	}
	return s.semanticIndex().Query(ctx, projectID, query)
}

type remoteClientKey struct{}

// markRemoteClient marks the context of each request from another machine on a server
// without a bearer token, for embedQuery.
func markRemoteClient(server *Server) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			remote := server.authToken == "" && !fromLoopback(r)
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), remoteClientKey{}, remote)))
		})
	}
}

// searchTracesRanked answers SearchTraces in mode semantic or hybrid.
func (s *Server) searchTracesRanked(w http.ResponseWriter, r *http.Request, scope store.Scope, req *TraceSearchRequest) {
	filter := store.TraceFilter{
		Scope: scope, Query: strings.TrimSpace(deref(req.Query)), Filters: storeFilters(req.Filters), ByRank: true, Limit: rankDepth,
	}
	if _, err := filter.Validate(); err != nil {
		writeSearchError(w, err, "Failed to search traces")
		return
	}
	page, ok := searchRanked(s, w, r, scope.ProjectID(), &rankedSearch[store.TraceRead]{
		mode: *req.Mode, query: filter.Query, limit: normalizeLimit(req.Limit, defaultSearchLimit, maxSearchLimit), cursor: req.Cursor,
		find: func(ctx context.Context, query string, near []float32) ([]store.TraceRead, error) {
			list := filter
			list.Query, list.Near = query, near
			result, err := s.searchTraces(ctx, &list)
			return result.Traces, err
		},
		id: func(t *store.TraceRead) uuid.UUID { return t.ID },
	})
	if !ok {
		return
	}
	resp := TraceSearchResponse{Total: page.total, NextCursor: page.next, IndexCoverage: &page.coverage}
	resp.Traces = make([]TraceSearchHit, len(page.rows))
	for i := range page.rows {
		resp.Traces[i] = traceSearchHitToAPI(&page.rows[i])
	}
	writeJSON(w, http.StatusOK, resp)
}

// searchSpansRanked answers SearchSpans in mode semantic or hybrid.
func (s *Server) searchSpansRanked(w http.ResponseWriter, r *http.Request, scope store.Scope, req *SpanSearchRequest) {
	search := store.SpanSearch{Scope: scope, Query: strings.TrimSpace(req.Query), Filters: storeFilters(req.Filters), Limit: rankDepth}
	if _, err := search.Validate(); err != nil {
		writeSearchError(w, err, "Failed to search spans")
		return
	}
	page, ok := searchRanked(s, w, r, scope.ProjectID(), &rankedSearch[store.SpanMatch]{
		mode: *req.Mode, query: search.Query, limit: normalizeLimit(req.Limit, defaultSearchLimit, maxSearchLimit), cursor: req.Cursor,
		find: func(ctx context.Context, query string, near []float32) ([]store.SpanMatch, error) {
			list := search
			list.Query, list.Near = query, near
			return s.searchSpans(ctx, &list)
		},
		id: func(m *store.SpanMatch) uuid.UUID { return m.ID },
	})
	if !ok {
		return
	}
	resp := SpanSearchResponse{NextCursor: page.next, IndexCoverage: &page.coverage}
	resp.Spans = make([]SpanSearchHit, len(page.rows))
	for i := range page.rows {
		resp.Spans[i] = spanSearchHitToAPI(&page.rows[i])
	}
	writeJSON(w, http.StatusOK, resp)
}
