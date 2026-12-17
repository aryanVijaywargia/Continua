package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/continua-ai/continua/internal/store"
)

// QueryAnalytics counts and measures the traces or the spans of a time range in groups.
//
//nolint:gocritic // Signature is generated from the OpenAPI contract.
func (s *Server) QueryAnalytics(w http.ResponseWriter, r *http.Request, _ QueryAnalyticsParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}
	var req AnalyticsQueryRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	limit := normalizeLimit(req.Limit, defaultPageLimit, maxPageLimit)
	query := store.Aggregation{
		Scope:   scope,
		Entity:  store.Entity(req.Entity),
		Filters: storeFilters(req.Filters),
		// The stores keep microseconds.
		From: req.StartTimeFrom.UTC().Truncate(time.Microsecond),
		To:   req.StartTimeTo.UTC().Truncate(time.Microsecond),
		// One group past the limit tells whether there are more.
		Limit: limit + 1,
	}
	for _, m := range req.Measures {
		query.Measures = append(query.Measures, store.Measure(m))
	}
	for _, d := range derefSlice(req.GroupBy) {
		query.GroupBy = append(query.GroupBy, store.Dimension(d))
	}
	if req.OrderBy != nil {
		query.OrderBy = store.Measure(*req.OrderBy)
	} else if len(query.Measures) > 0 {
		query.OrderBy = query.Measures[0]
	}

	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	groups, err := s.store.Aggregate(ctx, &query)
	if errors.Is(err, context.DeadlineExceeded) {
		writeError(w, http.StatusUnprocessableEntity, "query_too_broad", fmt.Sprintf(
			"The query took longer than %s. Narrow it: use a shorter time range, or leave out the percentiles.", queryTimeout))
		return
	}
	if err != nil {
		writeSearchError(w, err, "Failed to query analytics")
		return
	}

	resp := AnalyticsQueryResponse{StartTimeFrom: query.From, StartTimeTo: query.To}
	if len(groups) > int(limit) {
		groups = groups[:limit]
		resp.GroupsTruncated = true
	}
	resp.Groups = make([]AnalyticsGroup, len(groups))
	for i := range groups {
		resp.Groups[i] = analyticsGroupToAPI(&groups[i])
	}
	writeJSON(w, http.StatusOK, resp)
}

func analyticsGroupToAPI(g *store.AggregateGroup) AnalyticsGroup {
	group := AnalyticsGroup{
		Status:        g.Status,
		Name:          g.Name,
		Kind:          g.Kind,
		Model:         g.Model,
		Provider:      g.Provider,
		Count:         g.Count,
		SumCostUsd:    g.SumCostUSD,
		SumTokens:     g.SumTokens,
		AvgDurationMs: g.AvgDurationMs,
		P50DurationMs: g.P50DurationMs,
		P95DurationMs: g.P95DurationMs,
		ErrorRate:     g.ErrorRate,
	}
	if g.Day != nil {
		group.Day = &openapi_types.Date{Time: g.Day.UTC()}
	}
	if g.Hour != nil {
		hour := g.Hour.UTC()
		group.Hour = &hour
	}
	return group
}
