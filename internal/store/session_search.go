package store

// SessionSortBy controls session list sorting. Any value but SessionSortByTraceCount
// sorts by creation time.
type SessionSortBy string

const (
	SessionSortByCreatedAt  SessionSortBy = "created_at"
	SessionSortByTraceCount SessionSortBy = "trace_count"
)

// SessionFilter defines filter and sorting options for session listing.
type SessionFilter struct {
	Scope   Scope // Resolved read scope: the one project the request reads
	Query   string
	UserID  string
	SortBy  SessionSortBy
	SortDir SortDirection
	Limit   int32
	Offset  int32
}

// SessionSearchResult contains session rows and the filtered total.
type SessionSearchResult struct {
	Sessions []SessionWithCount
	Total    int64
}
