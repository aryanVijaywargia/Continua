package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// ListSessionsFiltered implements store.Store. A search query matches, as a substring,
// a session's id, external id, name or user id, with the case of ASCII letters folded.
// The results come in this order: an equal id, external id, then user id; then those
// fields that start with the query, in the same order; then the other matches; newest
// first in each group.
//
//nolint:gocritic // hugeParam: store.Store takes SessionFilter by value.
func (s *Store) ListSessionsFiltered(ctx context.Context, filter store.SessionFilter) (store.SessionSearchResult, error) {
	result := store.SessionSearchResult{}
	where := []string{"s.project_id = @project_id"}
	args := []any{sql.Named("project_id", filter.Scope.ProjectID())}

	query := strings.TrimSpace(filter.Query)
	if query != "" {
		where = append(where, `(s.id LIKE @pattern ESCAPE '\' OR s.external_id LIKE @pattern ESCAPE '\'
			OR s.name LIKE @pattern ESCAPE '\' OR s.user_id LIKE @pattern ESCAPE '\')`)
		args = append(args,
			sql.Named("pattern", containsPattern(query)),
			sql.Named("query", query),
			sql.Named("prefix", likeEscaper.Replace(query)+"%"))
	}
	if filter.UserID != "" {
		where = append(where, "s.user_id = @user_id")
		args = append(args, sql.Named("user_id", filter.UserID))
	}
	whereClause := strings.Join(where, " AND ")

	if err := s.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions s WHERE "+whereClause, args...).Scan(&result.Total); err != nil {
		return result, fmt.Errorf("count sessions: %w", err)
	}

	rows, err := s.read.QueryContext(ctx, `
		SELECT s.id, s.project_id, s.external_id, s.name, s.user_id, s.metadata, s.created_at, s.updated_at,
		       (SELECT COUNT(*) FROM traces t WHERE t.session_id = s.id AND t.project_id = s.project_id) AS trace_count
		FROM sessions s
		WHERE `+whereClause+`
		ORDER BY `+sessionOrderBy(&filter, query != "" && !filter.Unranked)+`
		LIMIT @limit OFFSET @offset`,
		append(args, sql.Named("limit", filter.Limit), sql.Named("offset", filter.Offset))...)
	if err != nil {
		return result, fmt.Errorf("query sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row platformsqlite.Session
		var traceCount int64
		if err := rows.Scan(&row.ID, &row.ProjectID, &row.ExternalID, &row.Name, &row.UserID, &row.Metadata,
			&row.CreatedAt, &row.UpdatedAt, &traceCount); err != nil {
			return result, fmt.Errorf("scan session: %w", err)
		}
		result.Sessions = append(result.Sessions, store.SessionWithCount{Session: sessionFromRow(&row), TraceCount: traceCount})
	}
	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("iterate sessions: %w", err)
	}
	return result, nil
}

func sessionOrderBy(filter *store.SessionFilter, ranked bool) string {
	if ranked {
		return `CASE
			WHEN s.id = @query COLLATE NOCASE THEN 0
			WHEN s.external_id = @query COLLATE NOCASE THEN 1
			WHEN s.user_id = @query COLLATE NOCASE THEN 2
			WHEN s.id LIKE @prefix ESCAPE '\' THEN 3
			WHEN s.external_id LIKE @prefix ESCAPE '\' THEN 4
			WHEN s.user_id LIKE @prefix ESCAPE '\' THEN 5
			ELSE 6
		END, s.created_at DESC, s.id DESC`
	}
	direction := "DESC"
	if filter.SortDir == store.SortDirectionAsc {
		direction = "ASC"
	}
	if filter.SortBy == store.SessionSortByTraceCount {
		return "trace_count " + direction + ", s.created_at DESC, s.id DESC"
	}
	return fmt.Sprintf("s.created_at %[1]s, s.id %[1]s", direction)
}
